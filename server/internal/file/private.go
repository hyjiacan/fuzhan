package file

import (
	"fmt"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"fuzhan/internal/accessguard"
	configPkg "fuzhan/internal/appconfig"
	"fuzhan/internal/middleware"
	"fuzhan/internal/models"
	"fuzhan/internal/services"
	"fuzhan/internal/utils"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// PrivateStorageHandlers 私有存储相关处理器
type PrivateStorageHandlers struct{}

// NewPrivateStorageHandlers 创建私有存储处理器实例
func NewPrivateStorageHandlers() *PrivateStorageHandlers {
	return &PrivateStorageHandlers{}
}

// getUserUUID 从 gin context 获取用户 UUID
func (h *PrivateStorageHandlers) getUserUUID(c *gin.Context) (string, error) {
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

// isValidShareCode 检查是否为有效的32位十六进制分享码
func isValidShareCode(code string) bool {
	if code == "" || len(code) != 32 {
		return false
	}
	for _, cc := range code {
		if !((cc >= '0' && cc <= '9') || (cc >= 'A' && cc <= 'F') || (cc >= 'a' && cc <= 'f')) {
			return false
		}
	}
	return true
}

// List 私有文件列表
func (h *PrivateStorageHandlers) List(c *gin.Context) {
	userID, err := h.getUserUUID(c)
	if err != nil {
		utils.HandleUnauthorized(c, "用户未认证")
		return
	}

	path := strings.Trim(c.Param("path"), "/")

	files, subdirs, err := ListPrivateDirectory(configPkg.GlobalConfig.Storage.Private.Path, userID, path)
	if err != nil {
		utils.Error("获取文件列表失败", utils.Err(err))
		utils.HandleInternalServerError(c, "获取文件列表失败")
		return
	}

	items := make([]gin.H, 0, len(files))
	for _, f := range files {
		items = append(items, gin.H{
			"filename":    f.FileName,
			"file_size":   f.FileSize,
			"upload_time": f.CreatedAt,
			"owner":       f.OwnerID,
			"code":        f.ShareCode,
		})
	}

	userUsed := GetUserUsedQuota(configPkg.GlobalConfig.Storage.Private.Path, userID)

	utils.HandleSuccess(c, http.StatusOK, "", gin.H{
		"files":   items,
		"subdirs": subdirs,
		"quota":   map[string]interface{}{"user": configPkg.GlobalConfig.Storage.Private.PerUserQuota},
		"used":    userUsed,
	})
}

// resolveShareCodeRecord 按分享码反查私有文件活跃记录
func resolveShareCodeRecord(db *gorm.DB, code string, upper bool) (*models.FileRecordPrivate, error) {
	if upper {
		code = strings.ToUpper(code)
	}
	var rec models.FileRecordPrivate
	if err := db.Where("share_code = ? AND status = ?", code, models.FileStatusActive).First(&rec).Error; err != nil {
		return nil, err
	}
	return &rec, nil
}

// privateFileRealPath 由索引记录计算物理文件路径（带越界校验）
func privateFileRealPath(basePath, userID string, rec *models.FileRecordPrivate) (string, error) {
	userDir := GetPrivateUserPath(basePath, userID)
	rel := strings.TrimPrefix(rec.FilePath, "/")
	p := filepath.Join(userDir, rel)
	abs, err := filepath.Abs(p)
	if err != nil {
		return "", fmt.Errorf("路径解析失败")
	}
	absRoot, err := filepath.Abs(userDir)
	if err != nil {
		return "", fmt.Errorf("根路径解析失败")
	}
	if !strings.HasPrefix(abs, absRoot+string(filepath.Separator)) {
		return "", fmt.Errorf("路径越权")
	}
	return p, nil
}

// Delete 删除私有文件（按分享码反查）
func (h *PrivateStorageHandlers) Delete(c *gin.Context) {
	userID, err := h.getUserUUID(c)
	if err != nil {
		utils.HandleUnauthorized(c, "用户未认证")
		return
	}

	code := c.Param("code")
	if !isValidShareCode(code) {
		utils.HandleBadRequest(c, "无效的分享码格式", nil)
		return
	}

	db := configPkg.GetDB()
	if db == nil {
		utils.HandleInternalServerError(c, "数据库未就绪")
		return
	}
	rec, err := resolveShareCodeRecord(db, code, true)
	if err != nil {
		middleware.LogOperation(c, "private.delete", code, fmt.Errorf("文件不存在"))
		utils.HandleNotFound(c, "文件不存在")
		return
	}
	if rec.OwnerID != userID {
		utils.HandleForbidden(c, "无权限删除此文件")
		return
	}

	basePath := configPkg.GlobalConfig.Storage.Private.Path
	p, err := privateFileRealPath(basePath, rec.OwnerID, rec)
	if err != nil {
		utils.HandleForbidden(c, "无权操作此文件")
		return
	}

	if err := os.Remove(p); err != nil && !os.IsNotExist(err) {
		utils.HandleInternalServerError(c, "删除文件失败")
		return
	}
	// 若父目录为空则清理，保留用户根目录
	if dir := filepath.Dir(p); dir != GetPrivateUserPath(basePath, rec.OwnerID) {
		_ = os.Remove(dir)
	}

	if err := db.Delete(rec).Error; err != nil {
		utils.Error("删除私有文件记录失败", utils.Err(err))
	}

	// 写入删除操作记录（私有来源，按文件记录 ID 关联）
	op := &models.OperationRecord{
		FileName:   truncateStr(rec.FileName, 255),
		FileSize:   rec.FileSize,
		FilePath:   truncateStr(rec.FilePath, 512),
		FullPath:   truncateStr(rec.FullPath, 1024),
		RootName:   privateRootName,
		ClientIP:   truncateStr(utils.GetClientIP(c), 45),
		UserID:     userID,
		SourceType: models.SourceTypePrivate,
		SourceID:   rec.ID,
		UploadType: models.TargetTypePrivate,
		Channel:    models.ChannelWeb,
	}
	if !services.SubmitDeleteRecord(op) {
		if err := db.Create(op).Error; err != nil {
			utils.Warn("写入私有文件删除记录失败", utils.String("code", code), utils.Err(err))
		}
	}

	middleware.LogOperation(c, "private.delete", code, nil)
	utils.HandleSuccess(c, http.StatusOK, "", nil)
}

// Download 分享下载（按分享码反查，免认证）
func (h *PrivateStorageHandlers) Download(c *gin.Context) {
	// 下载访问限流：per-IP 频率限制 + 失败计数锁定，防在线枚举爆破
	ip := utils.GetClientIP(c)
	if !accessguard.Acquire(accessguard.SCOPE_SHARE, ip) {
		// 仅在尚未锁定时记录限流拦截，避免已锁定 IP 高频探活刷爆操作记录
		if !accessguard.IsLocked(accessguard.SCOPE_SHARE, ip) {
			recordShareDownload(ip, "", "", 0, models.RecordStatusFailed, "限流拦截", 0)
		}
		utils.HandleErrorCompat(c, http.StatusTooManyRequests, "请求过于频繁，请稍后再试", nil)
		return
	}

	code := c.Param("code")
	if !isValidShareCode(code) {
		accessguard.Fail(accessguard.SCOPE_SHARE, ip)
		recordShareDownload(ip, code, "", 0, models.RecordStatusFailed, "无效分享码格式", 0)
		utils.HandleBadRequest(c, "无效的分享码格式", nil)
		return
	}

	db := configPkg.GetDB()
	if db == nil {
		utils.HandleInternalServerError(c, "服务暂不可用")
		return
	}
	rec, err := resolveShareCodeRecord(db, code, true)
	if err != nil {
		accessguard.Fail(accessguard.SCOPE_SHARE, ip)
		recordShareDownload(ip, code, "", 0, models.RecordStatusFailed, "文件不存在", 0)
		utils.HandleNotFound(c, "文件不存在")
		return
	}

	basePath := configPkg.GlobalConfig.Storage.Private.Path
	p, err := privateFileRealPath(basePath, rec.OwnerID, rec)
	if err != nil {
		accessguard.Fail(accessguard.SCOPE_SHARE, ip)
		recordShareDownload(ip, rec.FileName, rec.FullPath, rec.FileSize, models.RecordStatusFailed, "文件不存在", rec.ID)
		utils.HandleNotFound(c, "文件不存在")
		return
	}

	file, err := os.Open(p)
	if err != nil {
		recordShareDownload(ip, rec.FileName, rec.FullPath, rec.FileSize, models.RecordStatusFailed, "无法打开文件", rec.ID)
		utils.HandleInternalServerError(c, "无法打开文件")
		return
	}
	defer file.Close()

	fi, err := file.Stat()
	if err != nil {
		recordShareDownload(ip, rec.FileName, rec.FullPath, rec.FileSize, models.RecordStatusFailed, "无法读取文件信息", rec.ID)
		utils.HandleInternalServerError(c, "无法读取文件信息")
		return
	}

	// 预览请求（preview=true）：内联返回供图片/PDF/文本预览，不写下载记录
	if c.Query("preview") == "true" {
		c.Header("Cache-Control", "private, max-age=3600")
		// 危险类型（HTML/SVG/XML/JS 等）强制降级为附件下载 + text/plain，
		// 防存储型 XSS 借私有分享的预览渠道投放（与公开下载侧语义一致）
		unsafePreview := utils.ApplyUnsafePreviewFallback(c.Writer.Header(), rec.FileName)
		// 按扩展名推断 Content-Type 以便浏览器内联渲染（未识别时交由浏览器处理）
		if !unsafePreview {
			if ct := mime.TypeByExtension(filepath.Ext(rec.FileName)); ct != "" {
				c.Header("Content-Type", ct)
			}
		}
		// 使用 http.ServeContent 发送文件：自动支持 Range/206 断点续传，
		// 输出 Accept-Ranges/Content-Range 头，非法区间返回 416。
		http.ServeContent(c.Writer, c.Request, rec.FileName, fi.ModTime(), file)
		return
	}

	// RFC 5987/RFC 6266 安全编码文件名
	safeFilename := url.PathEscape(rec.FileName)
	c.Header("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"; filename*=UTF-8''%s`, rec.FileName, safeFilename))
	contentType := "application/octet-stream"
	if mt := utils.GetDownloadContentType(filepath.Ext(rec.FileName)); mt != "" {
		contentType = mt
	}
	c.Header("Content-Type", contentType)
	middleware.LogOperation(c, "private.download", rec.FileName, nil)
	// 按续传语义过滤下载记录：断点续传/分段延续（Range 起始偏移 > 0 或尾部区间）、
	// 非 GET 请求（如 HEAD 探活）不写入成功下载记录，与公开下载的
	// IsNewDownloadRequest 判定保持一致，避免一次下载被拆成多条记录。
	if services.IsNewDownloadRequest(c.Request) {
		recordShareDownload(ip, rec.FileName, rec.FullPath, rec.FileSize, models.RecordStatusSuccess, "", rec.ID)
	}
	// 使用 http.ServeContent 发送文件：自动支持 Range/206 断点续传，
	// 输出 Accept-Ranges/Content-Range 头，非法区间返回 416。
	http.ServeContent(c.Writer, c.Request, rec.FileName, fi.ModTime(), file)
}

// recordShareDownload 记录一条私有分享下载（成功或失败）到操作记录表
func recordShareDownload(ip, fileName, fullPath string, fileSize int64, status, failReason string, sourceID uint) {
	op := &models.OperationRecord{
		FileName:   truncateStr(fileName, 255),
		FilePath:   truncateStr(fullPath, 512),
		FullPath:   truncateStr(fullPath, 1024),
		RootName:   privateRootName,
		FileSize:   fileSize,
		ClientIP:   truncateStr(ip, 45),
		Status:     status,
		FailReason: truncateStr(failReason, 255),
		SourceType: models.SourceTypePrivate,
		SourceID:   sourceID,
		UploadType: models.TargetTypePrivate,
		Channel:    models.ChannelWeb,
		UploadTime: utils.Now(),
		CreatedAt:  utils.Now(),
	}
	if !services.SubmitDownloadRecord(op) {
		if db := configPkg.GetDB(); db != nil {
			db.Create(op)
		}
	}
}

// truncateStr 按 rune 截断字符串到 maxLen
func truncateStr(s string, maxLen int) string {
	runes := []rune(s)
	if len(runes) <= maxLen {
		return s
	}
	return string(runes[:maxLen])
}
