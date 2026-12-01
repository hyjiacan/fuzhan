package file

import (
	"crypto/md5"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"hash"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"fuzhan/internal/appconfig"
	"fuzhan/internal/middleware"
	"fuzhan/internal/models"
	"fuzhan/internal/utils"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

// UploadFromURLRequest URL上传请求
type UploadFromURLRequest struct {
	URL         string `json:"url" binding:"required"`
	Filename    string `json:"filename"`
	Path        string `json:"path"` // 目标目录：regular 为 /rootName[/subdir]，temp/private 为子目录
	StorageType string `json:"storage_type"`
	Dir         string `json:"-"`
	RootName    string `json:"-"`
}

const (
	storageTypeRegular = "regular"
	storageTypeTemp    = "temp"
	storageTypePrivate = "private"
)

// UploadFromURL 从URL上传文件（异步，返回 taskId 供前端轮询进度）
func (h *UploadSessionHandler) UploadFromURL(c *gin.Context) {
	// URL 上传总开关：关闭时拒绝新建任务，避免前端隐藏入口后仍可经 API 提交
	if !appconfig.GlobalConfig.Upload.URLUpload.Enabled {
		utils.HandleErrorCompat(c, http.StatusForbidden, "URL 上传功能未启用", nil)
		return
	}

	var req UploadFromURLRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		utils.HandleBadRequest(c, "请求数据格式错误: "+err.Error(), nil)
		return
	}

	if req.StorageType == "" || req.StorageType == storageTypeRegular {
		rootName, dir, pathErr := splitUploadTargetPath(req.Path)
		if pathErr != nil {
			utils.HandleBadRequest(c, pathErr.Error(), nil)
			return
		}
		req.RootName, req.Dir = rootName, dir
	} else {
		req.Dir = strings.TrimSpace(strings.ReplaceAll(req.Path, "\\", "/"))
	}

	// 检查公共目录上传开关（regular 和空 TargetType 视为公共上传）
	if (req.StorageType == "" || req.StorageType == storageTypeRegular) && !appconfig.GlobalConfig.Upload.Enabled {
		utils.HandleErrorCompat(c, http.StatusForbidden, "公共目录上传已关闭", nil)
		return
	}

	urlCfg := utils.URLUploadConfig{
		Enabled:         appconfig.GlobalConfig.Upload.URLUpload.Enabled,
		AllowedIPRanges: appconfig.GlobalConfig.Upload.URLUpload.AllowedIPRanges,
	}

	isFTP := strings.HasPrefix(req.URL, "ftp://") || strings.HasPrefix(req.URL, "ftps://")
	if isFTP {
		// FTP/FTPS URL 也需要进行 SSRF 安全检查（提取主机部分验证 IP）
		if parsedURL, parseErr := url.Parse(req.URL); parseErr == nil && parsedURL.Host != "" {
			ftpHost := parsedURL.Host
			if hostOnly, _, portErr := net.SplitHostPort(ftpHost); portErr == nil {
				ftpHost = hostOnly
			}
			if err := utils.IsURLSafe("http://"+ftpHost+"/", urlCfg); err != nil {
				utils.HandleErrorCompat(c, http.StatusBadRequest, "FTP URL安全验证失败: "+err.Error(), nil)
				return
			}
		}
	} else {
		if err := utils.IsURLSafe(req.URL, urlCfg); err != nil {
			utils.HandleErrorCompat(c, http.StatusBadRequest, "URL安全验证失败: "+err.Error(), nil)
			return
		}
	}

	var err error

	filename, fileSize, etag, resumeSupported, resumeURL, probeErr := probeRemoteFileInfo(req.URL, urlCfg, req.Filename)
	if probeErr != nil {
		utils.HandleErrorCompat(c, http.StatusBadGateway, probeErr.Error(), nil)
		return
	}

	targetType := models.TargetTypeRegular
	switch req.StorageType {
	case storageTypeTemp:
		targetType = models.TargetTypeTemp
	case storageTypePrivate:
		targetType = models.TargetTypePrivate
	}

	clientIP := utils.GetClientIP(c)
	var targetPath, uploadingPath string
	var sessionTargetPath string

	if targetType == models.TargetTypeTemp {
		sessionTargetPath = req.Dir
		targetPath, uploadingPath, err = h.buildTempTargetPath(filename, clientIP, req.Dir)
		if err != nil {
			utils.HandleBadRequest(c, err.Error(), nil)
			return
		}
	} else {
		if req.RootName == "" {
			utils.HandleBadRequest(c, "缺少根目录名称", nil)
			return
		}
		// 按目录检查：与普通上传一致，禁止向不允许上传的共享目录发 URL 上传
		if !appconfig.PublicDirUploadAllowed(req.RootName) {
			utils.HandleErrorCompat(c, http.StatusForbidden, "该共享目录不允许上传文件", nil)
			return
		}
		session := &models.UploadSession{
			FileName:  filename,
			FileSize:  fileSize,
			ChunkSize: h.chunkSize,
			// 溢出安全: fileSize>0 已校验, 用 (fileSize-1)/chunkSize+1 求向上取整, 避免 fileSize+chunkSize-1 整数溢出为负数
			TotalChunks: int((fileSize-1)/h.chunkSize + 1),
			Status:      models.UploadStatusInProgress,
			TargetType:  targetType,
			TargetPath:  req.Dir,
			TargetRoot:  req.RootName,
			UserID:      clientIP,
			ExpiredAt:   utils.Now().Add(24 * time.Hour),
		}

		targetPath, uploadingPath, err = h.buildTargetPath(session)
		if err != nil {
			utils.HandleBadRequest(c, err.Error(), nil)
			return
		}
		sessionTargetPath = session.TargetPath
	}

	// 目标已存在：目录开启任意覆盖时放行（下载完成后覆盖），否则直接拒绝
	if _, err := os.Stat(targetPath); err == nil && !appconfig.PublicDirOverwriteAllowed(req.RootName) {
		utils.HandleErrorCompat(c, http.StatusConflict, "目标文件已存在", nil)
		return
	}

	taskID := uuid.New().String()
	anonID := c.GetHeader("X-Anonymous-ID")
	var userIDPtr *string
	if uid, exists := c.Get("userUUID"); exists {
		if s, ok := uid.(string); ok && s != "" {
			userIDPtr = &s
		}
	}
	urlTask := &models.URLDownloadTask{
		ID:              taskID,
		URL:             req.URL,
		FileName:        filename,
		FileSize:        fileSize,
		StorageType:     models.URLDownloadStorageType(targetType),
		RootName:        req.RootName,
		Status:          models.URLDownloadStatusPending, // 入队等待，由后台队列按全局并行上限调度
		TargetPath:      targetPath,
		TempFilePath:    uploadingPath, // 记录上传中的临时路径，供队列执行/中断对账/取消时清理
		ClientIP:        clientIP,
		SessionDir:      sessionTargetPath,
		QueuedAt:        utils.Now(), // 入队时间：调度按此排序，重试时刷新以排到队尾
		Notified:        false,
		UserID:          userIDPtr,
		ETag:            etag,
		ResumeSupported: resumeSupported,
		ResumeURL:       resumeURL,
	}
	if anonID != "" {
		urlTask.AnonymousID = &anonID
	}
	if err := h.urlTaskRepo.Create(urlTask); err != nil {
		utils.Error("创建URL上传任务记录失败", utils.Err(err))
		utils.HandleErrorCompat(c, http.StatusInternalServerError, "创建上传任务失败", nil)
		return
	}

	utils.HandleSuccess(c, http.StatusOK, "", gin.H{
		"task_id":   taskID,
		"task_type": "url",
		"file_name": filename,
		"file_size": fileSize,
		"status":    models.URLDownloadStatusPending,
	})

	// 任务已持久化入队，与当前请求/浏览器解耦；唤醒后台调度器按全局并行上限执行
	if h.dispatcher != nil {
		h.dispatcher.Notify()
	}
}

// probeRemoteFileInfo 对远端 URL 执行探测，返回文件名/大小/ETag/是否支持续传/最终 URL。
// 支持 http/https（HEAD，含 DNS 重绑定防护）与 ftp/ftps。preferredName 非空时直接采用该文件名。
func probeRemoteFileInfo(downloadURL string, urlCfg utils.URLUploadConfig, preferredName string) (filename string, fileSize int64, etag string, resumeSupported bool, resumeURL string, err error) {
	isFTP := strings.HasPrefix(downloadURL, "ftp://") || strings.HasPrefix(downloadURL, "ftps://")
	if isFTP {
		info, ftpErr := GetFTPFileInfo(downloadURL)
		if ftpErr != nil {
			return "", 0, "", false, "", fmt.Errorf("获取 FTP 文件信息失败: %w", ftpErr)
		}
		return info.FileName, info.FileSize, "", false, downloadURL, nil
	}

	client := createSSRFProtectedHTTPClient(30*time.Second, urlCfg)
	headReq, headErr := http.NewRequest("HEAD", downloadURL, nil)
	if headErr != nil {
		return "", 0, "", false, "", fmt.Errorf("创建请求失败: %w", headErr)
	}
	headResp, headDoErr := client.Do(headReq)
	if headDoErr != nil {
		return "", 0, "", false, "", fmt.Errorf("获取文件信息失败: %w", headDoErr)
	}
	defer headResp.Body.Close()

	if headResp.StatusCode != http.StatusOK {
		return "", 0, "", false, "", fmt.Errorf("无法访问远程文件，状态码: %d", headResp.StatusCode)
	}

	filename = preferredName
	if filename == "" {
		if cd := headResp.Header.Get("Content-Disposition"); cd != "" {
			// 优先取 filename*= (RFC 5987)
			reStar := regexp.MustCompile(`filename\*\s*=\s*([^;\n]+)`)
			if m := reStar.FindStringSubmatch(cd); m != nil {
				v := strings.TrimSpace(m[1])
				if _, after, ok := strings.Cut(v, "''"); ok {
					if decoded, err := url.QueryUnescape(after); err == nil {
						filename = decoded
					}
				}
			}

			// 回退到普通 filename=
			if filename == "" {
				re := regexp.MustCompile(`filename[^;=\n]*=(?:'([^';\n]+)'|"([^";\n]+)"|([^;"\n]+))`)
				if matches := re.FindStringSubmatch(cd); matches != nil {
					for i := 1; i <= 3; i++ {
						if matches[i] != "" {
							filename = matches[i]
							break
						}
					}
				}
			}
		}
		if filename == "" {
			filename = filepath.Base(downloadURL)
		}
	}
	if filename == "" || filename == "/" || filename == "." {
		filename = "downloaded_file"
	}

	fileSize = headResp.ContentLength
	if fileSize <= 0 {
		return "", 0, "", false, "", fmt.Errorf("无法获取远程文件大小")
	}
	if strings.Contains(headResp.Header.Get("Content-Type"), "text/html") {
		return "", 0, "", false, "", fmt.Errorf("远程 URL 返回 HTML 页面，不是有效文件")
	}

	etag = headResp.Header.Get("ETag")
	resumeSupported = strings.Contains(headResp.Header.Get("Accept-Ranges"), "bytes")
	resumeURL = headResp.Request.URL.String()
	return filename, fileSize, etag, resumeSupported, resumeURL, nil
}

// URLProbeRequest 批量探测请求
type URLProbeRequest struct {
	URLs        []string `json:"urls" binding:"required"`
	Path        string   `json:"path"` // 目标目录：regular 为 /rootName[/subdir]，temp/private 为子目录
	StorageType string   `json:"storage_type"`
	Dir         string   `json:"-"`
	RootName    string   `json:"-"`
}

// ProbeURLs 批量探测 URL：串行 HEAD 取文件名/大小，并检查目标文件是否已存在、
// 该 URL 是否已成功上传过（全局范围）。供前端添加条目时即时提示与文件名编辑。
func (h *UploadSessionHandler) ProbeURLs(c *gin.Context) {
	// URL 上传总开关：关闭时不允许探测，与提交入口口径保持一致
	if !appconfig.GlobalConfig.Upload.URLUpload.Enabled {
		utils.HandleErrorCompat(c, http.StatusForbidden, "URL 上传功能未启用", nil)
		return
	}

	var req URLProbeRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		utils.HandleBadRequest(c, "请求数据格式错误: "+err.Error(), nil)
		return
	}
	if req.StorageType == "" || req.StorageType == storageTypeRegular {
		rootName, dir, pathErr := splitUploadTargetPath(req.Path)
		if pathErr != nil {
			utils.HandleBadRequest(c, pathErr.Error(), nil)
			return
		}
		req.RootName, req.Dir = rootName, dir
	} else {
		req.Dir = strings.TrimSpace(strings.ReplaceAll(req.Path, "\\", "/"))
	}
	if len(req.URLs) == 0 {
		utils.HandleBadRequest(c, "请至少提供一个 URL", nil)
		return
	}
	if len(req.URLs) > 100 {
		utils.HandleBadRequest(c, "单次最多探测 100 个 URL", nil)
		return
	}

	urlCfg := utils.URLUploadConfig{
		Enabled:         appconfig.GlobalConfig.Upload.URLUpload.Enabled,
		AllowedIPRanges: appconfig.GlobalConfig.Upload.URLUpload.AllowedIPRanges,
	}
	clientIP := utils.GetClientIP(c)

	targetType := models.TargetTypeRegular
	switch req.StorageType {
	case storageTypeTemp:
		targetType = models.TargetTypeTemp
	case storageTypePrivate:
		targetType = models.TargetTypePrivate
	}

	items := make([]gin.H, 0, len(req.URLs))
	// 串行探测：逐个 HEAD，避免对远端造成瞬时压力
	for _, raw := range req.URLs {
		item := gin.H{"url": raw}
		downloadURL := strings.TrimSpace(raw)
		if downloadURL == "" {
			item["error"] = "空 URL"
			items = append(items, item)
			continue
		}

		isFTP := strings.HasPrefix(downloadURL, "ftp://") || strings.HasPrefix(downloadURL, "ftps://")
		isHTTP := strings.HasPrefix(downloadURL, "http://") || strings.HasPrefix(downloadURL, "https://")
		if !isHTTP && !isFTP {
			item["error"] = "不支持的 URL 协议，仅支持 http/https/ftp/ftps"
			items = append(items, item)
			continue
		}

		if isFTP {
			if parsedURL, parseErr := url.Parse(downloadURL); parseErr == nil && parsedURL.Host != "" {
				ftpHost := parsedURL.Host
				if hostOnly, _, portErr := net.SplitHostPort(ftpHost); portErr == nil {
					ftpHost = hostOnly
				}
				if err := utils.IsURLSafe("http://"+ftpHost+"/", urlCfg); err != nil {
					item["error"] = "FTP URL安全验证失败: " + err.Error()
					items = append(items, item)
					continue
				}
			}
		} else if err := utils.IsURLSafe(downloadURL, urlCfg); err != nil {
			item["error"] = "URL安全验证失败: " + err.Error()
			items = append(items, item)
			continue
		}

		filename, fileSize, _, _, _, probeErr := probeRemoteFileInfo(downloadURL, urlCfg, "")
		if probeErr != nil {
			item["error"] = probeErr.Error()
			items = append(items, item)
			continue
		}
		item["file_name"] = filename
		item["file_size"] = fileSize

		if targetPath := h.probeTargetPath(targetType, filename, clientIP, req.Dir, req.RootName); targetPath != "" {
			_, statErr := os.Stat(targetPath)
			item["target_exists"] = statErr == nil
		}

		if exists, histErr := h.urlTaskRepo.ExistsCompletedByURL(downloadURL); histErr == nil {
			item["already_uploaded"] = exists
		} else {
			item["already_uploaded"] = false
		}
		items = append(items, item)
	}

	utils.HandleSuccess(c, http.StatusOK, "", gin.H{"items": items})
}

// probeTargetPath 计算探测时的目标文件路径（仅用于存在性检查，不落库）。
func (h *UploadSessionHandler) probeTargetPath(targetType models.TargetType, filename, clientIP, dir, rootName string) string {
	if targetType == models.TargetTypeTemp {
		targetPath, _, err := h.buildTempTargetPath(filename, clientIP, dir)
		if err != nil {
			return ""
		}
		return targetPath
	}
	if rootName == "" {
		return ""
	}
	session := &models.UploadSession{
		FileName:   filename,
		TargetType: targetType,
		TargetPath: dir,
		TargetRoot: rootName,
	}
	targetPath, _, err := h.buildTargetPath(session)
	if err != nil {
		return ""
	}
	return targetPath
}

// GetURLTask 获取 URL 下载任务进度
func (h *UploadSessionHandler) GetURLTask(c *gin.Context) {
	taskID := c.Param("id")
	if taskID == "" {
		utils.HandleBadRequest(c, "无效的任务ID", nil)
		return
	}

	task, err := h.urlTaskRepo.GetByID(taskID)
	if err != nil {
		utils.HandleNotFound(c, "任务不存在")
		return
	}

	if !h.checkTaskOwnership(c, task) {
		utils.HandleErrorCompat(c, http.StatusForbidden, "无权查看此任务", nil)
		return
	}

	utils.HandleSuccess(c, http.StatusOK, "", gin.H{
		"task": gin.H{
			"id":               task.ID,
			"file_name":        task.FileName,
			"file_size":        task.FileSize,
			"downloaded_bytes": task.DownloadedBytes,
			"status":           task.Status,
			"error_message":    task.ErrorMessage,
			"retry_count":      task.RetryCount,
			"created_at":       task.CreatedAt,
			"completed_at":     task.CompletedAt,
		},
	})
}

// URL 任务 SSE 推送参数
const (
	urlTaskStreamInterval    = time.Second
	urlTaskStreamHeartbeat   = 15 * time.Second
	urlTaskStreamBackfillAge = 2 * time.Second
)

// StreamURLTasks 以 SSE 推送当前用户的 URL 下载任务进度变化。
// 建连即推送一帧活跃/近期任务，此后每秒只推送状态有变化的任务；
// 原 GET /uploads/url-task/:taskId 轮询接口保留，供前端降级使用。
func (h *UploadSessionHandler) StreamURLTasks(c *gin.Context) {
	var userID, anonymousID *string
	if uid, exists := c.Get("userUUID"); exists {
		if s, ok := uid.(string); ok && s != "" {
			userID = &s
		}
	}
	anonID := c.GetHeader("X-Anonymous-ID")
	if anonID != "" {
		anonymousID = &anonID
	}
	if (userID == nil || *userID == "") && (anonymousID == nil || *anonymousID == "") {
		utils.HandleBadRequest(c, "缺少任务归属标识", nil)
		return
	}

	c.Header("Content-Type", "text/event-stream; charset=utf-8")
	c.Header("Cache-Control", "no-cache, no-transform")
	c.Header("Connection", "keep-alive")
	c.Header("X-Accel-Buffering", "no")
	c.Status(http.StatusOK)

	flusher, ok := c.Writer.(http.Flusher)
	if !ok {
		return
	}

	since := utils.Now().Add(-urlTaskStreamBackfillAge)
	sent := make(map[string]string)

	push := func() bool {
		tasks, err := h.urlTaskRepo.ListActiveOrUpdatedByUser(userID, anonymousID, since)
		if err != nil {
			// 查询失败不中断连接，下个周期重试
			return true
		}
		changed := make([]gin.H, 0, len(tasks))
		for _, task := range tasks {
			item := urlTaskStreamItem(task)
			raw, merr := json.Marshal(item)
			if merr != nil {
				continue
			}
			key := string(raw)
			if prev, exists := sent[task.ID]; exists && prev == key {
				continue
			}
			sent[task.ID] = key
			changed = append(changed, item)
		}
		if len(changed) == 0 {
			return true
		}
		return writeURLTaskFrame(c, flusher, changed)
	}

	if !push() {
		return
	}

	ticker := time.NewTicker(urlTaskStreamInterval)
	defer ticker.Stop()
	heartbeat := time.NewTicker(urlTaskStreamHeartbeat)
	defer heartbeat.Stop()

	for {
		select {
		case <-c.Request.Context().Done():
			return
		case <-heartbeat.C:
			if _, err := fmt.Fprint(c.Writer, ": keep-alive\n\n"); err != nil {
				return
			}
			flusher.Flush()
		case <-ticker.C:
			if !push() {
				return
			}
		}
	}
}

// urlTaskStreamItem 组装单条任务推送数据（字段与 GetURLTask 保持一致）
func urlTaskStreamItem(task models.URLDownloadTask) gin.H {
	return gin.H{
		"id":               task.ID,
		"file_name":        task.FileName,
		"file_size":        task.FileSize,
		"downloaded_bytes": task.DownloadedBytes,
		"status":           task.Status,
		"error_message":    task.ErrorMessage,
		"retry_count":      task.RetryCount,
		"created_at":       task.CreatedAt,
		"completed_at":     task.CompletedAt,
	}
}

// writeURLTaskFrame 写入一帧任务增量，返回 false 表示连接已断开
func writeURLTaskFrame(c *gin.Context, flusher http.Flusher, tasks []gin.H) bool {
	payload, err := json.Marshal(gin.H{"tasks": tasks})
	if err != nil {
		return false
	}
	if _, err := fmt.Fprintf(c.Writer, "data: %s\n\n", payload); err != nil {
		return false
	}
	flusher.Flush()
	return true
}

// CancelURLTask 取消 URL 下载任务
func (h *UploadSessionHandler) CancelURLTask(c *gin.Context) {
	taskID := c.Param("id")
	if taskID == "" {
		utils.HandleBadRequest(c, "无效的任务ID", nil)
		return
	}

	task, err := h.urlTaskRepo.GetByID(taskID)
	if err != nil {
		utils.HandleNotFound(c, "任务不存在")
		return
	}

	if !h.checkTaskOwnership(c, task) {
		utils.HandleErrorCompat(c, http.StatusForbidden, "无权操作此任务", nil)
		return
	}

	if task.Status != models.URLDownloadStatusPending && task.Status != models.URLDownloadStatusDownloading {
		utils.HandleErrorCompat(c, http.StatusBadRequest, "只能取消进行中的任务", nil)
		return
	}

	// 先中断进行中的下载（若在跑），再置为已取消；状态带守卫，避免被 worker 的终态写入覆盖
	running := false
	if h.dispatcher != nil {
		running = h.dispatcher.CancelTask(taskID)
	}
	if _, err := h.urlTaskRepo.UpdateStatusFrom(taskID,
		[]models.URLDownloadStatus{models.URLDownloadStatusPending, models.URLDownloadStatusDownloading},
		models.URLDownloadStatusCancelled, "用户取消"); err != nil {
		utils.HandleErrorCompat(c, http.StatusInternalServerError, "取消失败", nil)
		return
	}

	// 仅当任务未被 worker 执行时才由请求方清理临时文件，避免与 worker 写文件竞争；
	// 正在执行的任务由 worker 感知取消后自行清理。
	if !running && task.TempFilePath != "" {
		os.Remove(task.TempFilePath)
	}

	middleware.LogOperation(c, "upload.url.cancel", taskID, nil)
	utils.HandleSuccess(c, http.StatusOK, "任务已取消", nil)
}

// checkTaskOwnership 检查当前用户是否拥有该任务
func (h *UploadSessionHandler) checkTaskOwnership(c *gin.Context, task *models.URLDownloadTask) bool {
	if uid, exists := c.Get("userUUID"); exists {
		if s, ok := uid.(string); ok && s != "" && task.UserID != nil && *task.UserID == s {
			return true
		}
	}
	anonID := c.GetHeader("X-Anonymous-ID")
	if anonID != "" && task.AnonymousID != nil && *task.AnonymousID == anonID {
		return true
	}
	return false
}

// ListURLTasks 列出当前用户的 URL 下载任务
func (h *UploadSessionHandler) ListURLTasks(c *gin.Context) {
	storageType := c.Query("type")
	q := utils.ParsePagination(c, 50, 100)
	page, pageSize := q.Page, q.PageSize

	var userID, anonymousID *string
	if uid, exists := c.Get("userUUID"); exists {
		if s, ok := uid.(string); ok && s != "" {
			userID = &s
		}
	}
	anonID := c.GetHeader("X-Anonymous-ID")
	if anonID != "" {
		anonymousID = &anonID
	}

	mappedType := ""
	switch storageType {
	case "public":
		mappedType = string(models.URLDownloadStorageRegular)
	case "temp":
		mappedType = string(models.URLDownloadStorageTemp)
	case "private":
		mappedType = string(models.URLDownloadStoragePrivate)
	}

	tasks, total, err := h.urlTaskRepo.ListByUser(userID, anonymousID, mappedType, page, pageSize)
	if err != nil {
		utils.HandleErrorCompat(c, http.StatusInternalServerError, "查询失败", nil)
		return
	}

	result := make([]gin.H, 0, len(tasks))
	for _, t := range tasks {
		result = append(result, gin.H{
			"id":               t.ID,
			"file_name":        t.FileName,
			"file_size":        t.FileSize,
			"downloaded_bytes": t.DownloadedBytes,
			"status":           t.Status,
			"error_message":    t.ErrorMessage,
			"retry_count":      t.RetryCount,
			"created_at":       t.CreatedAt,
			"completed_at":     t.CompletedAt,
			"storage_type":     t.StorageType,
		})
	}

	utils.HandleSuccess(c, http.StatusOK, "", gin.H{
		"tasks": result,
		"total": total,
	})
}

// RetryURLTask 重试失败或已取消的 URL 下载任务
func (h *UploadSessionHandler) RetryURLTask(c *gin.Context) {
	taskID := c.Param("id")
	if taskID == "" {
		utils.HandleBadRequest(c, "无效的任务ID", nil)
		return
	}

	task, err := h.urlTaskRepo.GetByID(taskID)
	if err != nil {
		utils.HandleNotFound(c, "任务不存在")
		return
	}

	if !h.checkTaskOwnership(c, task) {
		utils.HandleErrorCompat(c, http.StatusForbidden, "无权操作此任务", nil)
		return
	}

	if task.Status != models.URLDownloadStatusFailed && task.Status != models.URLDownloadStatusCancelled {
		utils.HandleErrorCompat(c, http.StatusBadRequest, "只能重试失败或已取消的任务", nil)
		return
	}

	if err := h.urlTaskRepo.ResetToPending(taskID); err != nil {
		utils.HandleErrorCompat(c, http.StatusInternalServerError, "重试失败", nil)
		return
	}

	// 安全清理可能残留的目标文件：仅当目标确由本任务上传者创建时才删除，
	// 避免误删共享目录中他人的同名文件（否则重试会因"目标已存在"失败，但不会造成破坏）
	h.removeTargetIfOwned(task)

	// 重新入队，由后台队列调度执行；断点续传由 worker 依据 TempFilePath 自动处理
	if h.dispatcher != nil {
		h.dispatcher.Notify()
	}

	middleware.LogOperation(c, "upload.url.retry", taskID, nil)
	utils.HandleSuccess(c, http.StatusOK, "任务已重试", nil)
}

// removeTargetIfOwned 在重试前安全清理目标文件：
// 临时目录按客户端 IP 隔离，可安全删除；公共目录则仅当索引记录的上传者 IP 与本任务一致时才删除，
// 无法确认归属时一律跳过（宁可让重试以"目标已存在"失败，也不误删他人文件）。
func (h *UploadSessionHandler) removeTargetIfOwned(task *models.URLDownloadTask) {
	if task.TargetPath == "" {
		return
	}
	if task.StorageType == models.URLDownloadStorageTemp {
		if err := os.Remove(task.TargetPath); err != nil && !os.IsNotExist(err) {
			utils.Warn("清理URL上传残留目标文件失败",
				utils.String("path", task.TargetPath), utils.Err(err))
		}
		return
	}
	if task.RootName == "" || task.ClientIP == "" {
		return
	}
	rootPath := appconfig.RootNames[task.RootName]
	if rootPath == "" {
		return
	}
	rel, err := filepath.Rel(rootPath, task.TargetPath)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return
	}
	relPath := "/" + filepath.ToSlash(rel)
	var owner string
	if err := h.db.Model(&models.FileRecordPublic{}).
		Where("root_name = ? AND file_path = ?", task.RootName, relPath).
		Pluck("uploader_ip", &owner).Error; err != nil {
		utils.Warn("查询目标文件归属失败，跳过清理",
			utils.String("path", task.TargetPath), utils.Err(err))
		return
	}
	if owner == "" || owner != task.ClientIP {
		utils.Warn("重试跳过删除目标文件（非本任务上传者创建，避免误删）",
			utils.String("path", task.TargetPath),
			utils.String("taskId", task.ID))
		return
	}
	if err := os.Remove(task.TargetPath); err != nil && !os.IsNotExist(err) {
		utils.Warn("清理URL上传残留目标文件失败",
			utils.String("path", task.TargetPath), utils.Err(err))
	}
}

// DeleteURLTask 删除 URL 下载任务
func (h *UploadSessionHandler) DeleteURLTask(c *gin.Context) {
	taskID := c.Param("id")
	if taskID == "" {
		utils.HandleBadRequest(c, "无效的任务ID", nil)
		return
	}

	task, err := h.urlTaskRepo.GetByID(taskID)
	if err != nil {
		utils.HandleNotFound(c, "任务不存在")
		return
	}

	if !h.checkTaskOwnership(c, task) {
		utils.HandleErrorCompat(c, http.StatusForbidden, "无权操作此任务", nil)
		return
	}

	// 先中断进行中的下载，避免删除记录后 worker 仍继续写入产生孤儿文件
	if h.dispatcher != nil {
		h.dispatcher.CancelTask(taskID)
	}
	if err := h.urlTaskRepo.Delete(taskID); err != nil {
		utils.HandleErrorCompat(c, http.StatusInternalServerError, "删除失败", nil)
		return
	}

	middleware.LogOperation(c, "upload.url.delete", taskID, nil)
	utils.HandleSuccess(c, http.StatusOK, "任务已删除", nil)
}

// AdminListURLTasks 管理员获取全部用户的 URL 下载任务列表（不受任务归属限制）
func (h *UploadSessionHandler) AdminListURLTasks(c *gin.Context) {
	q := utils.ParsePagination(c, 20, 100)
	page, pageSize := q.Page, q.PageSize
	status := c.Query("status")
	var tasks []models.URLDownloadTask
	var total int64
	var err error
	if status != "" {
		tasks, total, err = h.urlTaskRepo.ListByStatus(status, page, pageSize)
	} else {
		tasks, total, err = h.urlTaskRepo.ListAll(page, pageSize)
	}
	if err != nil {
		utils.HandleErrorCompat(c, http.StatusInternalServerError, "查询任务列表失败: "+err.Error(), nil)
		return
	}
	utils.HandleSuccess(c, http.StatusOK, "", utils.PageResult(tasks, total, q))
}

// AdminRetryURLTask 管理员重试失败的 URL 下载任务（仅 failed 状态，不校验任务归属）
func (h *UploadSessionHandler) AdminRetryURLTask(c *gin.Context) {
	id := c.Param("id")
	if id == "" {
		utils.HandleBadRequest(c, "任务ID不能为空", nil)
		return
	}
	task, err := h.urlTaskRepo.GetByID(id)
	if err != nil {
		utils.HandleNotFound(c, "任务不存在")
		return
	}
	if task.Status != models.URLDownloadStatusFailed {
		utils.HandleBadRequest(c, "只有失败状态的任务可以重试", nil)
		return
	}
	if task.TempFilePath != "" {
		if err := os.Remove(task.TempFilePath); err != nil && !os.IsNotExist(err) {
			utils.Warn("清理临时文件失败", utils.String("path", task.TempFilePath), utils.Err(err))
		}
	}
	if err := h.urlTaskRepo.ResetToPending(id); err != nil {
		utils.HandleErrorCompat(c, http.StatusInternalServerError, "重置任务失败: "+err.Error(), nil)
		return
	}
	// 唤醒后台调度器，避免依赖兜底定时器导致最多 1s 延迟
	if h.dispatcher != nil {
		h.dispatcher.Notify()
	}
	utils.HandleSuccess(c, http.StatusOK, "任务已重置，等待重新下载", nil)
}

// AdminDeleteURLTask 管理员删除 URL 下载任务（不校验任务归属）
func (h *UploadSessionHandler) AdminDeleteURLTask(c *gin.Context) {
	id := c.Param("id")
	if id == "" {
		utils.HandleBadRequest(c, "任务ID不能为空", nil)
		return
	}
	task, err := h.urlTaskRepo.GetByID(id)
	if err != nil {
		utils.HandleNotFound(c, "任务不存在")
		return
	}
	// 先中断执行中的任务，避免删除记录后 worker 继续写入产生孤儿文件
	if h.dispatcher != nil {
		h.dispatcher.CancelTask(id)
	}
	if task.TempFilePath != "" {
		if err := os.Remove(task.TempFilePath); err != nil && !os.IsNotExist(err) {
			utils.Warn("删除临时文件失败", utils.String("path", task.TempFilePath), utils.Err(err))
		}
	}
	// TargetPath 已是绝对路径，直接删除
	if task.StorageType == models.URLDownloadStorageTemp && task.TargetPath != "" {
		if err := os.Remove(task.TargetPath); err != nil && !os.IsNotExist(err) {
			utils.Warn("删除目标文件失败", utils.String("path", task.TargetPath), utils.Err(err))
		}
	}
	if err := h.urlTaskRepo.Delete(id); err != nil {
		utils.HandleErrorCompat(c, http.StatusInternalServerError, "删除任务失败: "+err.Error(), nil)
		return
	}
	utils.HandleSuccess(c, http.StatusOK, "任务已删除", nil)
}

// URLTaskChecksumRequest 计算校验值请求：algorithms 为 md5/sha1/sha256 的任意子集
type URLTaskChecksumRequest struct {
	Algorithms []string `json:"algorithms" binding:"required"`
}

// supportedChecksumAlgorithms 支持的校验算法白名单
var supportedChecksumAlgorithms = map[string]func() hash.Hash{
	"md5":    md5.New,
	"sha1":   sha1.New,
	"sha256": sha256.New,
}

// ComputeURLTaskChecksum 计算已完成 URL 上传任务的校验值（md5/sha1/sha256，可多选）。
// 文件已落盘在服务器，按所选算法单次流式读取计算；结果仅返回给调用方，不落库。
func (h *UploadSessionHandler) ComputeURLTaskChecksum(c *gin.Context) {
	taskID := c.Param("id")
	if taskID == "" {
		utils.HandleBadRequest(c, "无效的任务ID", nil)
		return
	}

	var req URLTaskChecksumRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		utils.HandleBadRequest(c, "请求数据格式错误: "+err.Error(), nil)
		return
	}
	if len(req.Algorithms) == 0 {
		utils.HandleBadRequest(c, "请至少选择一种校验算法", nil)
		return
	}

	// 先校验任务归属，再做算法白名单校验，避免未授权调用方通过错误信息区分算法是否受支持
	task, err := h.urlTaskRepo.GetByID(taskID)
	if err != nil {
		utils.HandleNotFound(c, "任务不存在")
		return
	}
	if !h.checkTaskOwnership(c, task) {
		utils.HandleErrorCompat(c, http.StatusForbidden, "无权操作此任务", nil)
		return
	}

	// 校验算法白名单并按去重后的顺序构造哈希器
	hashers := make(map[string]hash.Hash, len(req.Algorithms))
	writers := make([]io.Writer, 0, len(req.Algorithms))
	for _, algo := range req.Algorithms {
		name := strings.ToLower(strings.TrimSpace(algo))
		if _, exists := hashers[name]; exists {
			continue
		}
		newHash, ok := supportedChecksumAlgorithms[name]
		if !ok {
			utils.HandleBadRequest(c, "不支持的校验算法: "+algo, nil)
			return
		}
		h := newHash()
		hashers[name] = h
		writers = append(writers, h)
	}

	if task.Status != models.URLDownloadStatusCompleted {
		utils.HandleErrorCompat(c, http.StatusBadRequest, "仅已完成的任务可计算校验值", nil)
		return
	}
	if task.TargetPath == "" {
		utils.HandleErrorCompat(c, http.StatusBadRequest, "任务缺少目标文件路径", nil)
		return
	}

	file, err := os.Open(task.TargetPath)
	if err != nil {
		utils.HandleErrorCompat(c, http.StatusNotFound, "目标文件不存在或不可读", nil)
		return
	}
	defer file.Close()

	if _, err := io.Copy(io.MultiWriter(writers...), file); err != nil {
		utils.HandleErrorCompat(c, http.StatusInternalServerError, "计算校验值失败: "+err.Error(), nil)
		return
	}

	checksums := make(map[string]string, len(hashers))
	for name, h := range hashers {
		checksums[name] = hex.EncodeToString(h.Sum(nil))
	}

	middleware.LogOperation(c, "upload.url.checksum", taskID, nil)
	utils.HandleSuccess(c, http.StatusOK, "", gin.H{"checksums": checksums})
}
