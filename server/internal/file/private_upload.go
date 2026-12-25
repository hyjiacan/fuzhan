package file

import (
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"

	"fuzhan/internal/appconfig"
	"fuzhan/internal/index"
	"fuzhan/internal/models"
	"fuzhan/internal/repositories"
	"fuzhan/internal/services"
	"fuzhan/internal/utils"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// PrivateUploadHandler 私有存储上传处理器。
// 只负责 HTTP 层与授权/配额校验，分片上传的编排统一委托
// 携带私有落盘与收尾策略的 UploadSessionService。
type PrivateUploadHandler struct {
	service     *services.UploadSessionService
	db          *gorm.DB
	privatePath string
}

// NewPrivateUploadHandler 创建私有存储上传处理器。
func NewPrivateUploadHandler(db *gorm.DB, chunkSize int64, privateStoragePath string, indexSvc *index.Service) *PrivateUploadHandler {
	return &PrivateUploadHandler{
		service: services.NewUploadSessionServiceWithPolicies(
			db, chunkSize, indexSvc,
			NewPrivateStorage(privateStoragePath),
			NewPrivateFinalizer(db, indexSvc),
			models.TargetTypePrivate,
		),
		db:          db,
		privatePath: privateStoragePath,
	}
}

// CleanupExpiredSessions 清理过期的私有上传会话（统一会话表，供定时任务调用）
func (h *PrivateUploadHandler) CleanupExpiredSessions() int {
	n, err := h.service.CleanupExpired()
	if err != nil {
		utils.Error("清理过期私有上传会话失败", utils.Err(err))
		return 0
	}
	if n > 0 {
		utils.Info("已清理过期私有上传会话", utils.Int("count", n))
	}
	return n
}

func (h *PrivateUploadHandler) getUserUUID(c *gin.Context) (string, error) {
	uuidInterface, exists := c.Get("userUUID")
	if !exists {
		return "", fmt.Errorf("用户未认证")
	}
	uuid, ok := uuidInterface.(string)
	if !ok || uuid == "" {
		return "", fmt.Errorf("无效的用户UUID")
	}
	return uuid, nil
}

func (h *PrivateUploadHandler) getSessionRepo() *repositories.SessionRepository {
	return repositories.NewSessionRepository(h.db)
}

// 私有上传会话校验的错误分类：
// 参数问题（缺少/非法 upload_id）返回 400，会话不存在或不属于当前用户统一 404，
// 避免把「参数错了」误报成「会话不存在」而掩盖前端传参问题。
var (
	errInvalidSessionID = errors.New("无效的会话ID")
	errSessionNotFound  = errors.New("会话不存在")
)

// handleSessionErr 按错误分类映射会话校验失败：参数错误 400，其余 404
func handleSessionErr(c *gin.Context, err error) {
	if errors.Is(err, errInvalidSessionID) {
		utils.HandleBadRequest(c, err.Error(), nil)
		return
	}
	utils.HandleNotFound(c, err.Error())
}

// getAndVerifySession 解析会话ID并校验归属（只能操作本人会话）
func (h *PrivateUploadHandler) getAndVerifySession(c *gin.Context, userID string) (*models.UploadSession, error) {
	var uploadIDStr string
	switch {
	case c.Param("id") != "":
		uploadIDStr = c.Param("id")
	case c.PostForm("upload_id") != "":
		uploadIDStr = c.PostForm("upload_id")
	default:
		// JSON body 中的 upload_id 与公共上传一致，约定为数字
		var body struct {
			UploadID uint64 `json:"upload_id"`
		}
		if err := c.ShouldBindJSON(&body); err == nil && body.UploadID > 0 {
			uploadIDStr = strconv.FormatUint(body.UploadID, 10)
		}
	}
	if uploadIDStr == "" {
		return nil, errInvalidSessionID
	}

	uploadID, err := strconv.ParseUint(uploadIDStr, 10, 64)
	if err != nil {
		return nil, errInvalidSessionID
	}

	session, err := h.getSessionRepo().GetByID(uint(uploadID))
	if err != nil {
		return nil, errSessionNotFound
	}
	if session.UserID != userID {
		return nil, errSessionNotFound
	}
	return session, nil
}

// CreateSession 创建私有文件上传会话
func (h *PrivateUploadHandler) CreateSession(c *gin.Context) {
	userID, err := h.getUserUUID(c)
	if err != nil {
		utils.HandleUnauthorized(c, err.Error())
		return
	}

	var req struct {
		Filename string `json:"filename" binding:"required"`
		FileSize int64  `json:"file_size" binding:"required,min=1"`
		Path     string `json:"path"` // 目标目录（可选，相对私有根目录）
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		utils.HandleBadRequest(c, "请求数据格式错误: "+err.Error(), nil)
		return
	}

	if err := services.CheckDiskSpace(h.privatePath, req.FileSize); err != nil {
		utils.HandleBadRequest(c, err.Error(), nil)
		return
	}

	quota := appconfig.GlobalConfig.Storage.Private.PerUserQuota
	if quota > 0 {
		used, err := h.getUserUsedSpace(userID)
		if err == nil && used+req.FileSize > quota {
			utils.HandleBadRequest(c, fmt.Sprintf("超出用户配额限制（已用：%d 字节，配额：%d 字节）", used, quota), nil)
			return
		}
	}

	// path 是"相对私有根目录"的子目录，与 Web/OpenAPI 一致允许带前导 /（如 /sub/dir），
	// 这里先归一化再做越界校验，避免统一风格写法的客户端被 400 拒绝。
	dir := strings.TrimPrefix(strings.TrimSpace(strings.ReplaceAll(req.Path, "\\", "/")), "/")
	if dir != "" {
		cleanDir := filepath.Clean(filepath.FromSlash(dir))
		if cleanDir == "." || cleanDir == ".." || strings.HasPrefix(cleanDir, ".."+string(filepath.Separator)) ||
			filepath.IsAbs(cleanDir) || strings.Contains(cleanDir, ".."+string(filepath.Separator)) {
			utils.HandleBadRequest(c, "不允许的路径", nil)
			return
		}
		dir = filepath.ToSlash(cleanDir)
	}

	cs, err := h.service.CreateSession(&services.CreateSessionReq{
		Filename:   req.Filename,
		FileSize:   req.FileSize,
		Dir:        dir,
		RootName:   userID,
		TargetType: models.TargetTypePrivate,
		UserID:     userID,
		ClientIP:   utils.GetRealIP(c.Request),
	})
	if err != nil {
		utils.HandleErrorCompat(c, http.StatusInternalServerError, err.Error(), nil)
		return
	}

	utils.HandleSuccess(c, http.StatusCreated, "会话创建成功", gin.H{
		"upload_id":    cs.ID,
		"chunk_size":   cs.ChunkSize,
		"total_chunks": cs.TotalChunks,
		"expired_at":   cs.ExpiredAt,
	})
}

// GetSession 获取私有会话状态
func (h *PrivateUploadHandler) GetSession(c *gin.Context) {
	userID, err := h.getUserUUID(c)
	if err != nil {
		utils.HandleUnauthorized(c, err.Error())
		return
	}
	session, err := h.getAndVerifySession(c, userID)
	if err != nil {
		handleSessionErr(c, err)
		return
	}

	status, err := h.service.GetStatus(session.ID)
	if err != nil {
		utils.HandleNotFound(c, err.Error())
		return
	}

	utils.HandleSuccess(c, http.StatusOK, "", gin.H{"session": status})
}

// ResumeSession 续传私有会话
func (h *PrivateUploadHandler) ResumeSession(c *gin.Context) {
	userID, err := h.getUserUUID(c)
	if err != nil {
		utils.HandleUnauthorized(c, err.Error())
		return
	}
	session, err := h.getAndVerifySession(c, userID)
	if err != nil {
		handleSessionErr(c, err)
		return
	}
	if session.Status == models.UploadStatusCompleted || session.Status == models.UploadStatusCancelled {
		utils.HandleBadRequest(c, "会话已完成或已取消", nil)
		return
	}

	status, err := h.service.Resume(session.ID)
	if err != nil {
		utils.HandleErrorCompat(c, http.StatusInternalServerError, err.Error(), nil)
		return
	}

	utils.HandleSuccess(c, http.StatusOK, "会话已恢复", gin.H{
		"upload_id":        status.ID,
		"uploaded_indexes": status.UploadedIndexes,
		"expired_at":       status.ExpiredAt,
	})
}

// CancelSession 取消私有会话
func (h *PrivateUploadHandler) CancelSession(c *gin.Context) {
	userID, err := h.getUserUUID(c)
	if err != nil {
		utils.HandleUnauthorized(c, err.Error())
		return
	}
	if _, err := h.getAndVerifySession(c, userID); err != nil {
		handleSessionErr(c, err)
		return
	}

	uploadID, _ := strconv.ParseUint(c.Param("id"), 10, 64)
	if err := h.service.Cancel(uint(uploadID)); err != nil {
		utils.HandleNotFound(c, err.Error())
		return
	}
	utils.HandleSuccess(c, http.StatusOK, "会话已取消", nil)
}

// UploadChunk 上传私有分片
func (h *PrivateUploadHandler) UploadChunk(c *gin.Context) {
	userID, err := h.getUserUUID(c)
	if err != nil {
		utils.HandleUnauthorized(c, err.Error())
		return
	}

	uploadIDStr := c.PostForm("upload_id")
	chunkIndexStr := c.PostForm("chunk_index")
	checksum := c.PostForm("checksum")

	uploadID, err := strconv.ParseUint(uploadIDStr, 10, 64)
	if err != nil {
		utils.HandleBadRequest(c, "无效的会话ID", nil)
		return
	}
	// 校验会话归属（只能上传本人会话）
	if _, err := h.getAndVerifySession(c, userID); err != nil {
		handleSessionErr(c, err)
		return
	}

	file, err := c.FormFile("chunk")
	if err != nil {
		utils.HandleBadRequest(c, "未找到分片文件", nil)
		return
	}
	srcFile, err := file.Open()
	if err != nil {
		utils.HandleInternalServerError(c, "打开分片文件失败")
		return
	}

	if err := h.service.UploadChunk(&services.UploadChunkReq{
		UploadID:   uint(uploadID),
		ChunkIndex: int(mustAtoi(chunkIndexStr)),
		ChunkData:  srcFile,
		ChunkSize:  file.Size,
		Checksum:   checksum,
	}); err != nil {
		utils.HandleErrorCompat(c, http.StatusBadRequest, err.Error(), nil)
		return
	}

	utils.HandleSuccess(c, http.StatusOK, "分片上传成功", gin.H{"chunk_index": chunkIndexStr})
}

// FinalizeSession 完成私有上传
func (h *PrivateUploadHandler) FinalizeSession(c *gin.Context) {
	userID, err := h.getUserUUID(c)
	if err != nil {
		utils.HandleUnauthorized(c, err.Error())
		return
	}
	session, err := h.getAndVerifySession(c, userID)
	if err != nil {
		handleSessionErr(c, err)
		return
	}
	if session.Status == models.UploadStatusCompleted {
		utils.HandleBadRequest(c, "会话已完成", nil)
		return
	}

	result, err := h.service.Finalize(session.ID, false)
	if err != nil {
		if errors.Is(err, services.ErrFileExists) {
			utils.HandleErrorCompat(c, http.StatusConflict, "同名文件已存在，请使用其他名称", nil)
			return
		}
		utils.HandleErrorCompat(c, http.StatusBadRequest, err.Error(), nil)
		return
	}

	utils.HandleSuccess(c, http.StatusOK, "上传完成", gin.H{
		"code":      result.ShareCode,
		"filename":  session.FileName,
		"file_size": session.FileSize,
	})
}

// QuotaHandler 处理私有存储配额查询
func (h *PrivateUploadHandler) QuotaHandler(c *gin.Context) {
	userID, err := h.getUserUUID(c)
	if err != nil {
		utils.HandleUnauthorized(c, "请先登录")
		return
	}

	used, err := h.getUserUsedSpace(userID)
	if err != nil {
		utils.HandleInternalServerError(c, "获取空间使用情况失败")
		return
	}

	utils.HandleSuccess(c, http.StatusOK, "", gin.H{
		"used":  used,
		"quota": appconfig.GlobalConfig.Storage.Private.PerUserQuota,
	})
}

// getUserUsedSpace 获取用户已使用的空间（从 file_records_private 查询）
func (h *PrivateUploadHandler) getUserUsedSpace(userID string) (int64, error) {
	var total int64
	err := h.db.Table(models.FileRecordPrivate{}.TableName()).
		Where("owner_id = ? AND status = ? AND is_dir = ?",
			userID, models.FileStatusActive, false).
		Select("COALESCE(SUM(file_size), 0)").
		Scan(&total).Error
	return total, err
}

// mustAtoi 宽容解析整数（失败返回 -1，由 service 侧再次校验分片索引范围）
func mustAtoi(s string) int {
	n, err := strconv.Atoi(s)
	if err != nil {
		return -1
	}
	return n
}
