package temp

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	configPkg "fuzhan/internal/appconfig"
	"fuzhan/internal/constants"
	"fuzhan/internal/middleware"
	"fuzhan/internal/models"
	"fuzhan/internal/repositories"
	"fuzhan/internal/services"
	"fuzhan/internal/utils"

	"github.com/gin-gonic/gin"
)

// currentUserUUID 取当前登录用户 UUID（临时上传为可选鉴权，匿名上传返回空串）。
func currentUserUUID(c *gin.Context) string {
	v, ok := c.Get(string(constants.ContextKeyUserUUID))
	if !ok {
		return ""
	}
	uuid, _ := v.(string)
	return uuid
}

// 临时上传会话校验的错误分类：
// 参数问题（缺少/非法 upload_id）返回 400，会话不存在/类型不符返回 404，IP 不匹配返回 403。
// 早期实现把参数错误也归到 404「缺少上传ID」，会掩盖前端传参问题（如 JSON 数字被绑到 string）。
var (
	errInvalidTempUploadID = errors.New("无效的会话ID")
	errTempSessionNotFound = errors.New("会话不存在")
)

// verifyTempSession 解析会话ID并校验归属：仅限临时类型且绑定创建者 IP，
// 防止凭自增ID越权访问他人上传会话。
// 失败时统一在此记录 Warn：这类 4xx 不会写入 app.log（HandleNotFound 走 Debug），
// 若不在入口留下日志，前端只会看到泛化失败而无从排查。
func (h *Handler) verifyTempSession(c *gin.Context, uploadIDStr string) (*models.UploadSession, error) {
	clientIP := h.getClientIP(c)
	if uploadIDStr == "" {
		utils.Warn("临时文件上传会话校验失败", utils.String("reason", "缺少上传ID"), utils.String("client_ip", clientIP))
		return nil, errInvalidTempUploadID
	}
	id, err := strconv.ParseUint(uploadIDStr, 10, 64)
	if err != nil {
		utils.Warn("临时文件上传会话校验失败", utils.String("reason", "无效的会话ID"),
			utils.String("upload_id", uploadIDStr), utils.String("client_ip", clientIP))
		return nil, errInvalidTempUploadID
	}
	session, err := repositories.NewSessionRepository(h.db).GetByID(uint(id))
	if err != nil {
		utils.Warn("临时文件上传会话校验失败", utils.String("reason", "会话不存在"),
			utils.String("upload_id", uploadIDStr), utils.String("client_ip", clientIP), utils.Err(err))
		return nil, errTempSessionNotFound
	}
	if session.TargetType != models.TargetTypeTemp {
		utils.Warn("临时文件上传会话校验失败", utils.String("reason", "会话类型不符"),
			utils.String("upload_id", uploadIDStr), utils.String("target_type", string(session.TargetType)),
			utils.String("client_ip", clientIP))
		return nil, errTempSessionNotFound
	}
	if !h.checkSessionIP(c, session.ClientIP) {
		utils.Warn("临时文件上传会话校验失败", utils.String("reason", "IP与创建会话时不一致"),
			utils.String("upload_id", uploadIDStr), utils.String("session_ip", session.ClientIP),
			utils.String("client_ip", clientIP))
		return nil, os.ErrPermission
	}
	return session, nil
}

// handleTempSessionErr 统一映射会话校验错误：参数错误 400、越权 403、会话不存在 404。
func handleTempSessionErr(c *gin.Context, err error) {
	switch {
	case errors.Is(err, os.ErrPermission):
		utils.HandleForbidden(c, "无权访问该上传会话")
	case errors.Is(err, errInvalidTempUploadID):
		utils.HandleBadRequest(c, err.Error(), nil)
	default:
		utils.HandleNotFound(c, err.Error())
	}
}

// CreateTempSessionHandler 处理创建临时文件上传会话
func (h *Handler) CreateTempSessionHandler(c *gin.Context) {
	if !h.config.Enabled {
		utils.HandleBadRequest(c, "临时文件功能已禁用", nil)
		return
	}

	var req struct {
		Filename         string `json:"filename" binding:"required"`
		FileSize         int64  `json:"file_size" binding:"required"`
		Path             string `json:"path"` // 目标子目录（可选）
		DeleteOnDownload bool   `json:"delete_on_download"`
		ExtendOnDownload bool   `json:"extend_on_download"` // 下载后按最后下载时间顺延有效期（单文件开关）
		ExpireDays       int    `json:"expire_days"`        // 产物有效期天数（0 = 使用全局默认）
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		utils.Warn("临时文件上传参数错误",
			utils.String("client_ip", h.getClientIP(c)),
			utils.String("filename", req.Filename),
			utils.Int64("file_size", req.FileSize),
			utils.Err(err))
		utils.HandleBadRequest(c, "参数错误", err)
		return
	}

	if req.ExpireDays < 0 || req.ExpireDays > maxTempExpireDays {
		utils.Warn("临时文件上传有效期非法",
			utils.String("client_ip", h.getClientIP(c)),
			utils.String("filename", req.Filename),
			utils.Int("expire_days", req.ExpireDays))
		utils.HandleBadRequest(c, fmt.Sprintf("有效期需在 1~%d 天之间", maxTempExpireDays), nil)
		return
	}

	dir := strings.TrimSpace(strings.ReplaceAll(req.Path, "\\", "/"))

	ip := h.getClientIP(c)

	// 检查磁盘空间
	if err := services.CheckDiskSpace(h.config.Path, req.FileSize); err != nil {
		utils.Warn("临时文件上传磁盘空间不足",
			utils.String("client_ip", ip),
			utils.String("filename", req.Filename),
			utils.Int64("file_size", req.FileSize),
			utils.Err(err))
		utils.HandleBadRequest(c, err.Error(), nil)
		return
	}

	// 检查配额
	used, _ := h.tempService.GetQuotaUsage(ip)
	quotaPerIP, _ := configPkg.ParseQuotaString(h.config.Quota.PerIP)
	if quotaPerIP > 0 {
		if used+req.FileSize > quotaPerIP {
			utils.Warn("临时文件上传超出IP配额",
				utils.String("client_ip", ip),
				utils.String("filename", req.Filename),
				utils.Int64("file_size", req.FileSize),
				utils.Int64("used", used),
				utils.Int64("quota", quotaPerIP))
			utils.HandleBadRequest(c, fmt.Sprintf("超出IP配额限制（已用：%d 字节，配额：%d 字节）",
				used, quotaPerIP), nil)
			return
		}
	}

	// 验证 Dir 路径安全性
	if dir != "" {
		cleanDir := filepath.Clean(dir)
		target := filepath.Join(h.config.Path, cleanDir)
		if !isPathWithinRoot(h.config.Path, target) {
			utils.Warn("临时文件上传目录非法",
				utils.String("client_ip", ip),
				utils.String("path", dir),
				utils.String("target", target))
			utils.HandleBadRequest(c, "不允许的路径", nil)
			return
		}
	}

	// 生成访问码（128bit 熵，作为分享/下载凭证与最终文件名来源）
	code, err := generateTempCode()
	if err != nil {
		utils.Error("生成访问码失败", utils.Err(err))
		utils.HandleInternalServerError(c, "生成访问码失败")
		return
	}

	cs, err := h.uploadSvc.CreateSession(&services.CreateSessionReq{
		Filename:         req.Filename,
		FileSize:         req.FileSize,
		Dir:              dir,
		RootName:         "temp",
		TargetType:       models.TargetTypeTemp,
		UserID:           currentUserUUID(c),
		ClientIP:         ip,
		Code:             code,
		DeleteOnDownload: req.DeleteOnDownload,
		ExtendOnDownload: req.ExtendOnDownload,
		ExpireDays:       req.ExpireDays,
	})
	if err != nil {
		utils.Error("创建临时文件上传会话失败",
			utils.String("client_ip", ip),
			utils.String("filename", req.Filename),
			utils.Int64("file_size", req.FileSize),
			utils.Err(err))
		utils.HandleErrorCompat(c, http.StatusInternalServerError, err.Error(), nil)
		return
	}

	utils.HandleSuccess(c, http.StatusCreated, "", gin.H{
		"upload_id":    cs.ID,
		"code":         code,
		"total_chunks": cs.TotalChunks,
		"chunk_size":   cs.ChunkSize,
		"expired_at":   cs.ExpiredAt,
	})
}

// GetTempSessionHandler 处理获取临时文件上传会话状态
func (h *Handler) GetTempSessionHandler(c *gin.Context) {
	if !h.config.Enabled {
		utils.HandleBadRequest(c, "临时文件功能已禁用", nil)
		return
	}

	session, err := h.verifyTempSession(c, c.Param("id"))
	if err != nil {
		handleTempSessionErr(c, err)
		return
	}

	status, err := h.uploadSvc.GetStatus(session.ID)
	if err != nil {
		utils.Warn("临时文件上传会话状态查询失败",
			utils.Int("upload_id", int(session.ID)),
			utils.String("client_ip", h.getClientIP(c)),
			utils.Err(err))
		utils.HandleNotFound(c, err.Error())
		return
	}

	uploadedSize := int64(len(status.UploadedIndexes)) * status.ChunkSize
	if uploadedSize > status.FileSize {
		uploadedSize = status.FileSize
	}

	utils.HandleSuccess(c, http.StatusOK, "", gin.H{
		"session": gin.H{
			"upload_id":        status.ID,
			"code":             session.Code,
			"filename":         status.FileName,
			"file_size":        status.FileSize,
			"total_chunks":     status.TotalChunks,
			"chunk_size":       status.ChunkSize,
			"uploaded_size":    uploadedSize,
			"uploaded_indexes": status.UploadedIndexes,
			"expired_at":       status.ExpiredAt,
		},
	})
}

// UploadTempChunkHandler 处理上传临时文件分片
func (h *Handler) UploadTempChunkHandler(c *gin.Context) {
	if !h.config.Enabled {
		utils.HandleBadRequest(c, "临时文件功能已禁用", nil)
		return
	}

	uploadID := c.PostForm("upload_id")
	chunkIndexStr := c.PostForm("chunk_index")
	checksum := c.PostForm("checksum")

	if uploadID == "" || chunkIndexStr == "" {
		utils.Warn("临时文件上传分片参数缺失",
			utils.String("upload_id", uploadID),
			utils.String("chunk_index", chunkIndexStr),
			utils.String("client_ip", h.getClientIP(c)))
		utils.HandleBadRequest(c, "缺少必要参数", nil)
		return
	}

	session, err := h.verifyTempSession(c, uploadID)
	if err != nil {
		handleTempSessionErr(c, err)
		return
	}

	chunkIndex, err := strconv.Atoi(chunkIndexStr)
	if err != nil {
		utils.Warn("临时文件上传分片索引非法",
			utils.String("upload_id", uploadID),
			utils.String("chunk_index", chunkIndexStr),
			utils.String("client_ip", h.getClientIP(c)))
		utils.HandleBadRequest(c, "无效的分片索引", nil)
		return
	}

	// 幂等：分片已上传时直接返回成功，避免重试触发唯一索引冲突
	indexes, _ := repositories.NewChunkRepository(h.db).GetUploadedIndexes(session.ID)
	for _, i := range indexes {
		if i == chunkIndex {
			utils.HandleSuccess(c, http.StatusOK, "", gin.H{"chunk_index": chunkIndex, "checksum": checksum})
			return
		}
	}

	file, err := c.FormFile("chunk")
	if err != nil {
		utils.Warn("临时文件上传缺少分片数据",
			utils.String("upload_id", uploadID),
			utils.Int("chunk_index", chunkIndex),
			utils.String("client_ip", h.getClientIP(c)),
			utils.Err(err))
		utils.HandleBadRequest(c, "获取分片文件失败", nil)
		return
	}
	src, err := file.Open()
	if err != nil {
		utils.Warn("临时文件上传打开分片失败",
			utils.String("upload_id", uploadID),
			utils.Int("chunk_index", chunkIndex),
			utils.String("client_ip", h.getClientIP(c)),
			utils.Err(err))
		utils.HandleBadRequest(c, "打开分片文件失败", nil)
		return
	}
	defer src.Close()

	if err := h.uploadSvc.UploadChunk(&services.UploadChunkReq{
		UploadID:   session.ID,
		ChunkIndex: chunkIndex,
		ChunkData:  src,
		ChunkSize:  file.Size,
		Checksum:   checksum,
	}); err != nil {
		utils.Warn("临时文件上传分片失败",
			utils.String("upload_id", uploadID),
			utils.Int("chunk_index", chunkIndex),
			utils.Int64("chunk_size", file.Size),
			utils.String("client_ip", h.getClientIP(c)),
			utils.Err(err))
		utils.HandleErrorCompat(c, http.StatusBadRequest, err.Error(), nil)
		return
	}

	utils.HandleSuccess(c, http.StatusOK, "", gin.H{"chunk_index": chunkIndex, "checksum": checksum})
}

// ResumeTempSessionHandler 处理恢复临时文件上传会话
func (h *Handler) ResumeTempSessionHandler(c *gin.Context) {
	if !h.config.Enabled {
		utils.HandleBadRequest(c, "临时文件功能已禁用", nil)
		return
	}

	session, err := h.verifyTempSession(c, c.Param("id"))
	if err != nil {
		handleTempSessionErr(c, err)
		return
	}

	status, err := h.uploadSvc.Resume(session.ID)
	if err != nil {
		utils.Warn("临时文件上传会话恢复失败",
			utils.Int("upload_id", int(session.ID)),
			utils.String("client_ip", h.getClientIP(c)),
			utils.Err(err))
		utils.HandleErrorCompat(c, http.StatusInternalServerError, err.Error(), nil)
		return
	}

	uploadedSize := int64(len(status.UploadedIndexes)) * status.ChunkSize
	if uploadedSize > status.FileSize {
		uploadedSize = status.FileSize
	}

	utils.HandleSuccess(c, http.StatusOK, "会话已恢复", gin.H{
		"upload_id":        status.ID,
		"uploaded_indexes": status.UploadedIndexes,
		"uploaded_size":    uploadedSize,
		"total_chunks":     status.TotalChunks,
		"chunk_size":       status.ChunkSize,
		"expired_at":       status.ExpiredAt,
	})
}

// CancelTempSessionHandler 处理取消临时文件上传会话
func (h *Handler) CancelTempSessionHandler(c *gin.Context) {
	if !h.config.Enabled {
		utils.HandleBadRequest(c, "临时文件功能已禁用", nil)
		return
	}

	session, err := h.verifyTempSession(c, c.Param("id"))
	if err != nil {
		handleTempSessionErr(c, err)
		return
	}

	if err := h.uploadSvc.Cancel(session.ID); err != nil {
		utils.HandleNotFound(c, err.Error())
		return
	}

	middleware.LogOperation(c, "temp.upload.session.cancel", c.Param("id"), nil)
	utils.HandleSuccess(c, http.StatusOK, "会话已取消", nil)
}

// readTempUploadID 解析 finalize 请求的上传会话ID。
// 与公共上传保持一致：upload_id 约定为 JSON 数字（createSession 原样回传 uint）。
// 历史实现把该字段绑定到 string，数字反序列化失败后被静默忽略，
// 最终误报成「缺少上传ID」，这里改为严格按数字解析并显式返回参数错误。
func readTempUploadID(c *gin.Context) (string, error) {
	var req struct {
		UploadID uint64 `json:"upload_id" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		return "", err
	}
	return strconv.FormatUint(req.UploadID, 10), nil
}

// FinalizeTempUploadHandler 处理完成临时文件上传
func (h *Handler) FinalizeTempUploadHandler(c *gin.Context) {
	if !h.config.Enabled {
		utils.HandleBadRequest(c, "临时文件功能已禁用", nil)
		return
	}

	uploadID, err := readTempUploadID(c)
	if err != nil {
		utils.Warn("临时文件上传参数错误",
			utils.String("client_ip", h.getClientIP(c)),
			utils.Err(err))
		utils.HandleBadRequest(c, "无效的上传ID", nil)
		return
	}

	session, err := h.verifyTempSession(c, uploadID)
	if err != nil {
		handleTempSessionErr(c, err)
		return
	}

	result, err := h.uploadSvc.Finalize(session.ID, false)
	if err != nil {
		if errors.Is(err, services.ErrFileExists) {
			utils.Warn("临时文件上传合并失败", utils.String("reason", "目标文件已存在"),
				utils.String("upload_id", uploadID), utils.String("client_ip", h.getClientIP(c)))
			utils.HandleErrorCompat(c, http.StatusConflict, "目标文件已存在", nil)
			return
		}
		utils.Error("临时文件上传合并失败",
			utils.String("upload_id", uploadID),
			utils.String("filename", session.FileName),
			utils.String("client_ip", h.getClientIP(c)),
			utils.Err(err))
		utils.HandleErrorCompat(c, http.StatusInternalServerError, err.Error(), nil)
		return
	}

	expireDays := resolveTempExpireDays(session.ExpireDays, h.config.DefaultExpireDays)
	expiredAt := utils.Now().Add(time.Duration(expireDays) * 24 * time.Hour)

	utils.HandleSuccess(c, http.StatusCreated, "", gin.H{
		"code":         result.ShareCode,
		"filename":     result.FileName,
		"file_size":    session.FileSize,
		"expired_at":   expiredAt,
		"download_url": fmt.Sprintf("/api/v1/web/temp/%s/download", result.ShareCode),
	})
}

// CleanupTempSessions 清理过期的临时上传会话（统一会话表，供定时任务调用）
func (h *Handler) CleanupTempSessions() int {
	if !h.config.Enabled {
		return 0
	}

	n, err := h.uploadSvc.CleanupExpired()
	if err != nil {
		utils.Error("清理过期临时上传会话失败", utils.Err(err))
		return 0
	}
	if n > 0 {
		utils.Info("已清理过期临时上传会话", utils.Int("count", n))
	}
	return n
}
