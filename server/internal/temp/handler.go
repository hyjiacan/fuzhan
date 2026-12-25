package temp

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"fuzhan/internal/accessguard"
	configPkg "fuzhan/internal/appconfig"
	"fuzhan/internal/index"
	"fuzhan/internal/middleware"
	"fuzhan/internal/models"
	"fuzhan/internal/services"
	"fuzhan/internal/utils"
)

// Handler 临时文件处理器
type Handler struct {
	db          *gorm.DB
	config      configPkg.TempConfig
	tempService *services.TempFileService
	indexSvc    *index.Service
	// uploadSvc 携带临时落盘与收尾策略的统一分片上传服务
	uploadSvc *services.UploadSessionService
}

// NewHandler 创建临时文件处理器
func NewHandler(db *gorm.DB, config configPkg.TempConfig, tempService *services.TempFileService, indexSvc *index.Service) *Handler {
	return &Handler{
		db: db, config: config, tempService: tempService, indexSvc: indexSvc,
		uploadSvc: services.NewUploadSessionServiceWithPolicies(
			db, configPkg.GlobalConfig.Upload.ChunkSize, indexSvc,
			NewStorage(config.Path),
			NewFinalizer(db, indexSvc, config.Path, config.DefaultExpireDays),
			models.TargetTypeTemp,
		),
	}
}

// getClientIP 获取客户端IP
func (h *Handler) getClientIP(c *gin.Context) string {
	return utils.GetClientIP(c)
}

// isPathWithinRoot 判断 target 是否在 root 目录范围内（按边界校验，而非字符串前缀）。
// 用于临时文件/分片上传目录的越权防护，避免前缀相同但实际越界（如 /data/temp 与 /data/temp_other）的情况。
func isPathWithinRoot(root, target string) bool {
	absRoot, err1 := filepath.Abs(root)
	absTarget, err2 := filepath.Abs(target)
	if err1 != nil || err2 != nil {
		return false
	}
	rel, err := filepath.Rel(absRoot, absTarget)
	if err != nil {
		return false
	}
	if rel == "." {
		return true
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// hexCodePattern 32位十六进制访问码正则（128bit 熵，防在线枚举）
var hexCodePattern = regexp.MustCompile(`^[0-9a-fA-F]{32}$`)

// isValidHexCode 检查是否为有效的32位十六进制访问码
func isValidHexCode(code string) bool {
	return hexCodePattern.MatchString(code)
}

// validateCode 校验分享码格式
func validateCode(code string) bool {
	return code != "" && len(code) == 32 && isValidHexCode(code)
}

// checkSessionIP 校验上传会话绑定的创建者 IP 与当前请求 IP 一致，防止凭 uploadId 窃取会话
func (h *Handler) checkSessionIP(c *gin.Context, sessionIP string) bool {
	if sessionIP == "" {
		return true
	}
	return sessionIP == h.getClientIP(c)
}

// ListHandler 处理临时文件列表
func (h *Handler) ListHandler(c *gin.Context) {
	if !h.config.Enabled {
		utils.HandleBadRequest(c, "临时文件功能已禁用", nil)
		return
	}

	downloadCode := c.Query("download_code")
	if downloadCode != "" && !validateCode(downloadCode) {
		utils.HandleBadRequest(c, "无效的下载码格式", nil)
		return
	}

	ip := h.getClientIP(c)
	dirPath := c.Param("path")

	result, err := h.tempService.List(ip, downloadCode, dirPath)
	if err != nil {
		utils.HandleInternalServerError(c, "获取文件列表失败")
		return
	}

	utils.HandleSuccess(c, http.StatusOK, "", models.TempListResponse{
		Files:   result.Files,
		Subdirs: result.Subdirs,
		Quota:   result.Quota,
	})
}

// QuotaHandler 处理配额查询
func (h *Handler) QuotaHandler(c *gin.Context) {
	if !h.config.Enabled {
		utils.HandleBadRequest(c, "临时文件功能已禁用", nil)
		return
	}

	ip := h.getClientIP(c)
	used, err := h.tempService.GetQuotaUsage(ip)
	if err != nil {
		utils.HandleInternalServerError(c, "获取配额信息失败")
		return
	}

	limit, _ := configPkg.ParseQuotaString(h.config.Quota.PerIP)
	utils.HandleSuccess(c, http.StatusOK, "", models.TempQuotaInfo{
		Used:  used,
		Limit: limit,
	})
}

// ClientIPHandler 处理获取客户端IP
func (h *Handler) ClientIPHandler(c *gin.Context) {
	ip := h.getClientIP(c)
	utils.HandleSuccess(c, http.StatusOK, "", gin.H{
		"ip": ip,
	})
}

// InfoHandler 处理获取文件信息
func (h *Handler) InfoHandler(c *gin.Context) {
	if !h.config.Enabled {
		utils.HandleBadRequest(c, "临时文件功能已禁用", nil)
		return
	}

	code := c.Param("code")
	if !validateCode(code) {
		utils.HandleBadRequest(c, "无效的访问码格式", nil)
		return
	}

	tempFile, err := h.tempService.GetByCode(code)
	if err != nil {
		if err == gorm.ErrRecordNotFound {
			utils.HandleNotFound(c, "文件不存在")
		} else {
			utils.HandleInternalServerError(c, "获取文件信息失败")
		}
		return
	}

	if utils.Now().After(tempFile.ExpiredAt) {
		utils.HandleErrorCompat(c, http.StatusGone, "文件已过期", nil)
		return
	}

	utils.HandleSuccess(c, http.StatusOK, "", tempFile.ToResponse())
}

// DownloadHandler 处理文件下载
func (h *Handler) DownloadHandler(c *gin.Context) {
	if !h.config.Enabled {
		utils.HandleBadRequest(c, "临时文件功能已禁用", nil)
		return
	}

	// 下载访问限流：per-IP 频率限制 + 失败计数锁定，防在线枚举爆破
	ip := utils.GetClientIP(c)
	if !accessguard.Acquire(accessguard.SCOPE_TEMP, ip) {
		// 仅在尚未锁定时记录限流拦截，避免已锁定 IP 高频探活刷爆操作记录
		if !accessguard.IsLocked(accessguard.SCOPE_TEMP, ip) {
			recordTempDownload(ip, "", "", "", 0, 0, models.RecordStatusFailed, "限流拦截")
		}
		utils.HandleErrorCompat(c, http.StatusTooManyRequests, "请求过于频繁，请稍后再试", nil)
		return
	}

	code := c.Param("code")
	if !validateCode(code) {
		accessguard.Fail(accessguard.SCOPE_TEMP, ip)
		recordTempDownload(ip, code, code, "/temp/"+code, 0, 0, models.RecordStatusFailed, "无效访问码格式")
		utils.HandleBadRequest(c, "无效的访问码格式", nil)
		return
	}

	tempFile, err := h.tempService.DownloadFile(code)
	if err != nil {
		accessguard.Fail(accessguard.SCOPE_TEMP, ip)
		reason := "下载失败"
		if strings.Contains(err.Error(), "已过期") {
			reason = "已过期"
		} else if strings.Contains(err.Error(), "已被下载") {
			reason = "已被下载"
		} else if strings.Contains(err.Error(), "不存在") {
			reason = "不存在"
		}
		recordTempDownload(ip, code, code, "/temp/"+code, 0, 0, models.RecordStatusFailed, reason)
		if strings.Contains(err.Error(), "已过期") {
			utils.HandleErrorCompat(c, http.StatusGone, err.Error(), nil)
		} else if strings.Contains(err.Error(), "已被下载") {
			utils.HandleErrorCompat(c, http.StatusGone, err.Error(), nil)
		} else if strings.Contains(err.Error(), "不存在") {
			utils.HandleNotFound(c, err.Error())
		} else {
			utils.HandleInternalServerError(c, err.Error())
		}
		return
	}

	// 打开文件
	file, err := os.Open(tempFile.FilePath)
	if err != nil {
		recordTempDownload(ip, code, tempFile.Filename, "/temp/"+code, tempFile.FileSize, tempFile.ID, models.RecordStatusFailed, "无法打开文件")
		utils.HandleInternalServerError(c, "无法打开文件")
		return
	}
	defer file.Close()

	fi, err := file.Stat()
	if err != nil {
		recordTempDownload(ip, code, tempFile.Filename, "/temp/"+code, tempFile.FileSize, tempFile.ID, models.RecordStatusFailed, "无法读取文件信息")
		utils.HandleInternalServerError(c, "无法读取文件信息")
		return
	}

	// 预览请求（preview=true）：内联返回供图片/PDF/文本预览，
	// 不触发下载即删、不计入下载次数、不写下载记录
	if c.Query("preview") == "true" {
		c.Header("Cache-Control", "private, max-age=3600")
		// 危险类型（HTML/SVG/XML/JS 等）强制降级为附件下载 + text/plain，
		// 防存储型 XSS 借临时分享的预览渠道投放（与公开下载侧语义一致）
		utils.ApplyUnsafePreviewFallback(c.Writer.Header(), tempFile.Filename)
		// 不显式设置 Content-Type，交由 ServeContent 按文件名扩展名推断，保证图片/PDF 可内联渲染；
		// 不安全扩展名已被上方兜底强制为 text/plain（ServeContent 不会覆盖已设置的 Content-Type）
		http.ServeContent(c.Writer, c.Request, tempFile.Filename, fi.ModTime(), file)
		return
	}

	// 设置下载响应头 - RFC 5987安全编码
	safeFilename := url.PathEscape(tempFile.Filename)
	c.Header("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"; filename*=UTF-8''%s`, tempFile.Filename, safeFilename))
	contentType := "application/octet-stream"
	if mt := utils.GetDownloadContentType(filepath.Ext(tempFile.Filename)); mt != "" {
		contentType = mt
	}
	c.Header("Content-Type", contentType)

	// 使用 http.ServeContent 发送文件：自动支持 Range/206 断点续传与 sendfile
	// 零拷贝，替代裸 io.Copy；Length 与 Last-Modified 由 ServeContent 依文件信息生成。
	http.ServeContent(c.Writer, c.Request, tempFile.Filename, fi.ModTime(), file)
	middleware.LogOperation(c, "temp.download", tempFile.Filename, nil)
	recordTempDownload(ip, code, tempFile.Filename, "/temp/"+code, tempFile.FileSize, tempFile.ID, models.RecordStatusSuccess, "")

	// 下载后处理
	h.tempService.MarkDownloaded(tempFile, h.config.DeleteOnDownload)
}

// recordTempDownload 记录一条临时文件下载（成功或失败）到操作记录表
func recordTempDownload(ip, code, fileName, fullPath string, fileSize int64, sourceID uint, status, reason string) {
	op := &models.OperationRecord{
		FileName:   truncateStr(fileName, 255),
		FilePath:   truncateStr(code, 512),
		FullPath:   truncateStr(fullPath, 1024),
		RootName:   "temp",
		FileSize:   fileSize,
		ClientIP:   truncateStr(ip, 45),
		Status:     status,
		FailReason: truncateStr(reason, 255),
		SourceType: models.SourceTypeTemp,
		SourceID:   sourceID,
		UploadType: models.TargetTypeTemp,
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

// UpdateNotesHandler 处理更新临时文件备注（仅上传者本人 IP 可改）
func (h *Handler) UpdateNotesHandler(c *gin.Context) {
	if !h.config.Enabled {
		utils.HandleBadRequest(c, "临时文件功能已禁用", nil)
		return
	}

	code := c.Param("code")
	if !validateCode(code) {
		utils.HandleBadRequest(c, "无效的访问码格式", nil)
		return
	}

	var req struct {
		Notes string `json:"notes"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		utils.Warn("临时文件备注参数错误",
			utils.String("code", code),
			utils.String("client_ip", h.getClientIP(c)),
			utils.Err(err))
		utils.HandleBadRequest(c, "参数错误", err)
		return
	}

	notes := strings.TrimSpace(req.Notes)
	// 与 temp_files.notes 列长度保持一致（按字符计）
	if len([]rune(notes)) > 4096 {
		utils.HandleBadRequest(c, "备注长度不能超过 4096 个字符", nil)
		return
	}

	if _, err := h.tempService.UpdateNotes(code, h.getClientIP(c), notes); err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			utils.HandleNotFound(c, "文件不存在或无权限修改")
			return
		}
		utils.Error("更新临时文件备注失败", utils.String("code", code), utils.Err(err))
		utils.HandleInternalServerError(c, "更新备注失败")
		return
	}

	middleware.LogOperation(c, "temp.notes.update", code, nil)
	utils.HandleSuccess(c, http.StatusOK, "", nil)
}

// ExtendExpiryHandler 处理临时文件延期：仅上传者本人（同 IP）、且未过期的文件可延期
func (h *Handler) ExtendExpiryHandler(c *gin.Context) {
	if !h.config.Enabled {
		utils.HandleBadRequest(c, "临时文件功能已禁用", nil)
		return
	}

	code := c.Param("code")
	if !validateCode(code) {
		utils.HandleBadRequest(c, "无效的访问码格式", nil)
		return
	}

	var req struct {
		Days int `json:"days"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		utils.HandleBadRequest(c, "参数错误", err)
		return
	}
	if req.Days < 1 || req.Days > maxTempExpireDays {
		utils.HandleBadRequest(c, fmt.Sprintf("延期天数需在 1~%d 天之间", maxTempExpireDays), nil)
		return
	}

	tempFile, err := h.tempService.ExtendExpiry(code, h.getClientIP(c), req.Days)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			utils.HandleNotFound(c, "文件不存在或无权限延期")
			return
		}
		if strings.Contains(err.Error(), "已过期") {
			utils.HandleErrorCompat(c, http.StatusGone, err.Error(), nil)
			return
		}
		utils.Error("临时文件延期失败", utils.String("code", code), utils.Err(err))
		utils.HandleInternalServerError(c, "延期失败")
		return
	}

	middleware.LogOperation(c, "temp.extend", code, nil)
	utils.HandleSuccess(c, http.StatusOK, "", gin.H{"expired_at": tempFile.ExpiredAt})
}

// DeleteHandler 处理删除文件
func (h *Handler) DeleteHandler(c *gin.Context) {
	if !h.config.Enabled {
		utils.HandleBadRequest(c, "临时文件功能已禁用", nil)
		return
	}

	code := c.Param("code")
	if !validateCode(code) {
		utils.HandleBadRequest(c, "无效的访问码格式", nil)
		return
	}

	ip := h.getClientIP(c)
	// 删除前先取文件信息，供删除操作记录使用（删除后记录已不存在）
	tempFile, infoErr := h.tempService.GetByCode(code)
	if err := h.tempService.Delete(code, ip); err != nil {
		utils.HandleNotFound(c, err.Error())
		return
	}

	if infoErr == nil && tempFile != nil {
		op := &models.OperationRecord{
			FileName:   truncateStr(tempFile.Filename, 255),
			FilePath:   truncateStr(code, 512),
			FullPath:   truncateStr("/temp/"+code, 1024),
			RootName:   "temp",
			FileSize:   tempFile.FileSize,
			ClientIP:   truncateStr(ip, 45),
			SourceType: models.SourceTypeTemp,
			SourceID:   tempFile.ID,
			UploadType: models.TargetTypeTemp,
			Channel:    models.ChannelWeb,
		}
		if !services.SubmitDeleteRecord(op) {
			if db := configPkg.GetDB(); db != nil {
				db.Create(op)
			}
		}
	}

	middleware.LogOperation(c, "temp.delete", code, nil)
	utils.HandleSuccess(c, http.StatusOK, "", nil)
}

// CleanupExpiredFiles 清理过期文件（供定时任务调用）
func (h *Handler) CleanupExpiredFiles() int {
	if !h.config.Enabled {
		return 0
	}

	count, err := h.tempService.CleanupExpired()
	if err != nil {
		utils.Error("清理过期临时文件失败", utils.Err(err))
		return 0
	}

	if count > 0 {
		utils.Info("已清理过期临时文件", utils.Int("count", count))
	}
	return count
}
