package services

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"path"
	"path/filepath"
	"strconv"
	"strings"

	"fuzhan/internal/appconfig"
	"fuzhan/internal/downloadticket"
	"fuzhan/internal/models"
	"fuzhan/internal/storage"
	"fuzhan/internal/utils"
)

// storageContext 内部使用的上下文（对象存储流式读取需要 context）
var storageContext = context.Background()

// recordDownload 记录下载操作。优先走全局有界记录器（有界 async），
// 未初始化时回退为同步写入，避免漏记。
func recordDownload(repo RecordRepository, record *models.OperationRecord) {
	if !SubmitRecord(record) {
		if err := repo.Create(record); err != nil {
			utils.Error("记录下载操作失败", utils.String("file", record.FileName), utils.Err(err))
		}
	}
}

// RecordRepository 接口用于记录下载
type RecordRepository interface {
	Create(record *models.OperationRecord) error
	// CreateBatch 批量创建操作记录（供全局有界记录器攒批提交）
	CreateBatch(records []*models.OperationRecord) error
}

// isHashPath 判断路径是否为单段 xxh3 64位哈希（16位十六进制字符串）
func isHashPath(path string) bool {
	// 路径不能为空，不能包含目录分隔符
	if path == "" || strings.Contains(path, "/") {
		return false
	}
	// xxh3 64位哈希为 16 位十六进制字符串
	if len(path) != 16 {
		return false
	}
	for _, c := range path {
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return true
}

// DownloadService 下载服务
type DownloadService struct {
	recordRepo    RecordRepository
	searchService *SearchService
	// publicStorages 公开多根目录的存储后端映射（rootName → Storage）
	publicStorages map[string]storage.Storage
}

// NewDownloadServiceWithRepo 创建带记录功能的下载服务
func NewDownloadServiceWithRepo(repo RecordRepository, searchService *SearchService, publicStorages map[string]storage.Storage) *DownloadService {
	return &DownloadService{
		recordRepo:     repo,
		searchService:  searchService,
		publicStorages: publicStorages,
	}
}

// storageFor 获取指定公开根目录对应的存储后端；未注册时回退本地语义（按物理根路径）
func (ds *DownloadService) storageFor(rootName string) (storage.Storage, string, bool) {
	if st, ok := ds.publicStorages[rootName]; ok {
		return st, "", true
	}
	rootPath, exists := appconfig.RootNames[rootName]
	if !exists {
		return nil, "", false
	}
	return storage.NewLocalStorage(rootPath), rootPath, true
}

// attachFileID 为操作记录关联公共文件索引 ID，移动/重命名后仍可通过身份反查当前路径
func (ds *DownloadService) attachFileID(rec *models.OperationRecord, rootName, fullPath string) {
	if ds.searchService == nil {
		return
	}
	fid, err := ds.searchService.GetPublicFileIDByPath(rootName, fullPath)
	if err != nil {
		utils.Warn("下载记录关联文件ID失败", utils.String("fullPath", fullPath), utils.Err(err))
		return
	}
	rec.FileRecordID = fid
}

// ResolveResource 解析下载 URL 路径对应的文件身份（端点种类 + 根目录 + 相对路径 + 大小 + 修改时间）。
// 供票据签发与下载校验共用，保证「签发的绑定对象」与「实际读取的文件」用同一套规则计算。
// 支持普通下载、管理页下载、hash 形式路径；文件不存在或路径非法时返回错误。
func (ds *DownloadService) ResolveResource(rawPath string) (downloadticket.ResourceKey, error) {
	var key downloadticket.ResourceKey

	kind, rest, ok := downloadticket.SplitRequestPath(rawPath)
	if !ok {
		return key, fmt.Errorf("无效的下载路径")
	}
	// 前端传入的可能是编码态路径；PathUnescape 保留字面 "+"（不像 QueryUnescape 会转空格）
	if decoded, err := url.PathUnescape(rest); err == nil {
		rest = decoded
	}
	rest = strings.TrimSpace(rest)
	if rest == "" {
		return key, fmt.Errorf("下载路径为空")
	}

	var rootName, relPath string
	if isHashPath(rest) {
		if ds.searchService == nil {
			return key, fmt.Errorf("哈希解析服务不可用")
		}
		fullPath, root, err := ds.searchService.FindFilePathByHash(rest)
		if err != nil {
			return key, err
		}
		rootName = root
		relPath = strings.TrimPrefix(fullPath, "/"+rootName)
	} else {
		parts := strings.SplitN(rest, "/", 2)
		if len(parts) < 2 {
			return key, fmt.Errorf("路径格式错误")
		}
		rootName = parts[0]
		relPath = parts[1]
	}

	relPath = downloadticket.NormalizeRel(relPath)
	if relPath == "" || relPath == ".." || strings.HasPrefix(relPath, "../") {
		return key, fmt.Errorf("路径越权")
	}
	st, _, ok := ds.storageFor(rootName)
	if !ok {
		return key, fmt.Errorf("根目录不存在")
	}
	info, err := st.Stat(storageContext, relPath)
	if err != nil || info.IsDir {
		return key, fmt.Errorf("文件不存在")
	}

	return downloadticket.ResourceKey{
		Kind:  kind,
		Root:  rootName,
		Rel:   relPath,
		Size:  info.Size,
		Mtime: info.ModTime.Unix(),
	}, nil
}

// matchTicket 若请求携带下载票据，则校验票据绑定的文件身份与本次实际读取的文件一致。
// 不一致（换文件、换端点、同名重传、用途不符）直接 403，并跳过后续记录/输出。
func matchTicket(r *http.Request, kind, rootName, relPath string, info storage.StatInfo, isPreview bool) bool {
	payload := downloadticket.FromContext(r.Context())
	if payload == nil {
		return true
	}
	key := downloadticket.ResourceKey{
		Kind:  kind,
		Root:  rootName,
		Rel:   downloadticket.NormalizeRel(relPath),
		Size:  info.Size,
		Mtime: info.ModTime.Unix(),
	}
	return payload.Match(key, isPreview)
}

// truncate 截断字符串到 maxLen 个字符（默认按 rune 截，避免拆散中文），用于防止越界列长度。
func truncate(s string, maxLen int) string {
	s = strings.TrimSpace(s)
	runes := []rune(s)
	if len(runes) <= maxLen {
		return s
	}
	return string(runes[:maxLen])
}

// recordDownloadFailure 记录一次失败的下载尝试（行为分析失败/异常维度）。
// 失败的尝试同样复用 recordDownload 的全局有界记录器 + 同步回退写入。
func (ds *DownloadService) recordDownloadFailure(fileName, subPath, rootName, fullPath, ip, userAgent, reason string) {
	if ds.recordRepo == nil {
		return
	}
	rec := &models.OperationRecord{
		Action:     "download",
		FileName:   truncate(fileName, 255),
		FilePath:   truncate(subPath, 512),
		FullPath:   truncate(fullPath, 1024),
		RootName:   truncate(rootName, 64),
		FileSize:   0,
		ClientIP:   truncate(ip, 45),
		UserAgent:  userAgent,
		CreatedAt:  utils.Now(),
		Status:     models.RecordStatusFailed,
		FailReason: truncate(reason, 255),
		SourceType: models.SourceTypePublic,
		Channel:    models.ChannelWeb,
	}
	recordDownload(ds.recordRepo, rec)
}

// IsNewDownloadRequest 判断请求是否代表一次新的下载（而非续传/分段延续）：
// - 不带 Range 头的完整请求（浏览器普通下载、curl/wget 等）
// - 带 Range 头但起始偏移为 0 的请求（Chrome 并行下载、aria2/IDM 等多连接下载器的首段）
// 带 Range 且起始偏移 > 0 的请求是断点续传或分段延续，不计入下载次数
func IsNewDownloadRequest(r *http.Request) bool {
	if r.Method != http.MethodGet {
		return false
	}
	rangeHeader := r.Header.Get("Range")
	if rangeHeader == "" {
		return true
	}
	// 解析 Range: bytes=<start>-<end>，仅当起始偏移为 0 时视为新下载
	spec := strings.TrimPrefix(rangeHeader, "bytes=")
	if spec == rangeHeader {
		return false
	}
	if idx := strings.Index(spec, ","); idx >= 0 {
		spec = spec[:idx]
	}
	startStr, _, _ := strings.Cut(spec, "-")
	startStr = strings.TrimSpace(startStr)
	if startStr == "" {
		// 形如 bytes=-500 表示取末尾 500 字节，不是新下载
		return false
	}
	start, err := strconv.ParseInt(startStr, 10, 64)
	if err != nil {
		return false
	}
	return start == 0
}

// DownloadByHash 根据 xxh3 哈希下载文件
func (ds *DownloadService) DownloadByHash(w http.ResponseWriter, r *http.Request) {
	utils.PrintRequestInfo(r)
	ip := utils.GetRealIP(r)

	// 获取 hash 从路径: /api/v1/web/download/<hash> 或 /download/<hash>
	hash := strings.TrimPrefix(r.URL.Path, "/api/v1/web/download/")
	hash = strings.TrimPrefix(hash, "/download/")
	hash = strings.TrimSpace(hash)

	if hash == "" {
		utils.Warn("下载请求缺少哈希值")
		ds.recordDownloadFailure(hash, hash, "", "", ip, r.UserAgent(), "哈希值不能为空")
		utils.EncodeResponse(w, nil, "哈希值不能为空", http.StatusBadRequest)
		return
	}

	// 通过哈希查找文件路径
	fullPath, rootName, err := ds.searchService.FindFilePathByHash(hash)
	if err != nil {
		utils.Warn("未找到对应文件", utils.String("hash", hash), utils.Err(err))
		ds.recordDownloadFailure(hash, "", rootName, "", ip, r.UserAgent(), "未找到对应文件")
		utils.EncodeResponse(w, nil, "未找到对应文件", http.StatusNotFound)
		return
	}

	// 获取根目录对应的存储后端
	st, _, ok := ds.storageFor(rootName)
	if !ok {
		utils.Warn("根目录不存在", utils.String("rootName", rootName))
		ds.recordDownloadFailure(filepath.Base(fullPath), fullPath, rootName, "/"+rootName+fullPath, ip, r.UserAgent(), "根目录不存在")
		utils.EncodeResponse(w, nil, "根目录不存在", http.StatusBadRequest)
		return
	}

	// 逻辑路径（存储内部相对路径，不含根目录前缀）
	relPath := strings.TrimPrefix(strings.TrimPrefix(fullPath, "/"+rootName), "/")

	info, err := st.Stat(storageContext, relPath)
	if err != nil || info.IsDir {
		utils.Warn("指定文件不存在", utils.String("path", fullPath))
		ds.recordDownloadFailure(filepath.Base(fullPath), fullPath, rootName, fullPath, ip, r.UserAgent(), "文件不存在")
		utils.EncodeResponse(w, nil, "指定的文件不存在", http.StatusBadRequest)
		return
	}

	// 判定是否为预览请求（图片/PDF 内联预览走同一接口并带 preview=true）
	isPreview := r.URL.Query().Get("preview") == "true"

	// 票据绑定校验：携带票据时必须与本次实际读取的文件完全一致（端点/根目录/路径/大小/修改时间/用途）
	kind, _, _ := downloadticket.SplitRequestPath(r.URL.Path)
	if !matchTicket(r, kind, rootName, relPath, info, isPreview) {
		utils.Warn("下载票据与文件不匹配", utils.String("path", relPath))
		utils.EncodeResponse(w, nil, "下载票据无效或与文件不匹配", http.StatusForbidden)
		return
	}

	// counted 表示这次请求是否计入下载次数：非预览且为新下载（排除断点续传/分段延续）。
	// 记录与计数必须使用同一判定，否则记录集无法唯一推导计数值（删除记录后重算会失真）。
	counted := !isPreview && IsNewDownloadRequest(r)

	// 记录操作（非阻塞，仅记录 GET 请求）。预览请求记为 "preview" 操作，
	// 不写入下载记录，也不会进入下载计数/行为分析（见 OperationRecord.BeforeCreate）
	if ds.recordRepo != nil && r.Method == http.MethodGet {
		// fullPath 已是 "/根目录/子路径" 完整路径（FindFilePathByHash 返回索引表的 full_path），
		// 直接落库；此前再拼一次 "/根目录/" 会造成重复前缀，使记录与索引表 full_path 无法对应。
		rec := &models.OperationRecord{
			Action:     "download-by-hash",
			FileName:   filepath.Base(fullPath),
			FilePath:   path.Dir(strings.TrimPrefix(fullPath, "/"+rootName)),
			FullPath:   fullPath,
			FileSize:   info.Size,
			RootName:   rootName,
			ClientIP:   ip,
			UserAgent:  r.UserAgent(),
			CreatedAt:  utils.Now(),
			SourceType: models.SourceTypePublic,
			Channel:    models.ChannelWeb,
		}
		if isPreview {
			rec.Action = "preview"
		}
		if counted {
			rec.DlCounted = 1
		}
		ds.attachFileID(rec, rootName, rec.FullPath)
		rec.SourceID = rec.FileRecordID
		recordDownload(ds.recordRepo, rec)
	}

	// 公共文件下载次数累加（真实下载时，不含预览；仅统计新下载请求，忽略续传/分段延续）。
	// 异步攒批落库，不阻塞下载响应（次下载不再同步 UPDATE 索引表）。
	if counted {
		SubmitDownloadCountIncrement(fullPath, models.ChannelWeb)
	}

	// 文件名（用于 Content-Disposition 与 MIME 推断）
	fileName := info.Name
	if fileName == "" {
		fileName = filepath.Base(fullPath)
	}

	if !isPreview {
		// 仅在下载请求时设置 Content-Disposition（RFC 5987 文件名编码）
		safeFilename := url.QueryEscape(fileName)
		w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"; filename*=UTF-8''%s`, fileName, safeFilename))
		// 用户配置的下载 MIME 优先；未配置则交由存储 Layer 按扩展名自动推断 Content-Type
		if mt := utils.GetDownloadContentType(filepath.Ext(fileName)); mt != "" {
			w.Header().Set("Content-Type", mt)
		}
		// 下载文件的缓存策略：可缓存 30 天
		w.Header().Set("Cache-Control", "public, max-age=2592000, immutable")
	} else {
		// 预览请求的缓存策略：可缓存 1 小时
		w.Header().Set("Cache-Control", "public, max-age=3600")
		// 危险类型（HTML/SVG/XML/JS 等可在同源执行脚本）强制按纯文本内联，
		// 与 SecurityHeadersMiddleware 的 sandbox CSP 形成双重兜底。
		if utils.IsUnsafePreviewExtension(filepath.Ext(fileName)) {
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		}
	}

	// 由存储后端流式输出文件（本地经 http.ServeContent，对象存储流式 + Range 支持）
	if err := st.ServeContent(storageContext, w, r, fileName, relPath); err != nil {
		utils.Warn("下载文件失败", utils.String("path", fullPath), utils.Err(err))
	}
}

// DownloadFile 下载文件
func (ds *DownloadService) DownloadFile(w http.ResponseWriter, r *http.Request) {
	ds.downloadFile(w, r, true)
}

// AdminDownloadFile 管理页面下载文件（不记录历史）
func (ds *DownloadService) AdminDownloadFile(w http.ResponseWriter, r *http.Request) {
	ds.downloadFile(w, r, false)
}

func (ds *DownloadService) downloadFile(w http.ResponseWriter, r *http.Request, record bool) {
	utils.PrintRequestInfo(r)
	ip := utils.GetRealIP(r)

	// 路径格式: /api/v1/web/download/根目录名/子路径
	// 管理页面路径格式: /api/v1/web/admin/download/根目录名/子路径
	// 别名路径格式: /download/根目录名/子路径
	filename := strings.TrimPrefix(r.URL.Path, "/api/v1/web/admin/download/")
	filename = strings.TrimPrefix(filename, "/api/v1/web/download/")
	filename = strings.TrimPrefix(filename, "/download/")
	// 说明：net/http 已对 r.URL.Path 完成百分号解码（%2B→+、%25→%、UTF-8→中文）。
	// 因此这里不再二次解码，否则文件名含字面 "+" 或用后再被 QueryUnescape 转成空格出错。

	// 检测是否为按哈希下载: 路径为单段且是 16 位十六进制字符串（xxh3 64位）
	if isHashPath(filename) {
		ds.DownloadByHash(w, r)
		return
	}

	parts := strings.SplitN(filename, "/", 2)
	if len(parts) < 2 {
		utils.Warn("指定路径格式不正确，应为 '根目录名/子路径'", utils.String("path", filename))
		if record {
			ds.recordDownloadFailure(filepath.Base(filename), filename, "", filename, ip, r.UserAgent(), "路径格式错误")
		}
		utils.EncodeResponse(w, nil, "路径格式错误", http.StatusBadRequest)
		return
	}
	rootName := parts[0]
	subPath := parts[1]

	// 获取根目录对应的存储后端
	st, _, ok := ds.storageFor(rootName)
	if !ok {
		utils.Warn("指定的根目录名不存在", utils.String("root_name", rootName))
		if record {
			ds.recordDownloadFailure(filepath.Base(subPath), subPath, rootName, "/"+rootName+"/"+strings.TrimPrefix(subPath, "/"), ip, r.UserAgent(), "目录不存在")
		}
		utils.EncodeResponse(w, nil, "指定的目录不存在", http.StatusBadRequest)
		return
	}

	// 先验证路径安全性，再生成存储内部逻辑路径
	// 清理子路径中的潜在路径遍历字符
	cleanSubPath := filepath.Clean(subPath)
	if cleanSubPath == ".." || strings.HasPrefix(cleanSubPath, ".."+string(filepath.Separator)) {
		utils.Warn("检测到路径越权尝试", utils.String("path", subPath))
		if record {
			ds.recordDownloadFailure(filepath.Base(subPath), subPath, rootName, "/"+rootName+"/"+strings.TrimPrefix(subPath, "/"), ip, r.UserAgent(), "路径越权")
		}
		utils.EncodeResponse(w, nil, "路径越权", http.StatusBadRequest)
		return
	}
	// 经 filepath.Clean 后的 Windows 分隔符统一为正斜杠，作为存储逻辑相对路径
	relPath := strings.ReplaceAll(cleanSubPath, "\\", "/")
	if strings.HasPrefix(relPath, "/") {
		relPath = strings.TrimPrefix(relPath, "/")
	}

	info, err := st.Stat(storageContext, relPath)
	if err != nil || info.IsDir {
		utils.Warn("指定路径不存在", utils.String("path", subPath))
		if record {
			ds.recordDownloadFailure(filepath.Base(subPath), subPath, rootName, "/"+rootName+"/"+strings.TrimPrefix(subPath, "/"), ip, r.UserAgent(), "文件不存在")
		}
		utils.EncodeResponse(w, nil, "指定的文件不存在", http.StatusBadRequest)
		return
	}

	// 判定是否为预览请求（图片/PDF 内联预览走同一接口并带 preview=true）
	isPreview := r.URL.Query().Get("preview") == "true"

	// 票据绑定校验（与普通下载共用同一套规则）
	kind, _, _ := downloadticket.SplitRequestPath(r.URL.Path)
	if !matchTicket(r, kind, rootName, relPath, info, isPreview) {
		utils.Warn("下载票据与文件不匹配", utils.String("path", relPath))
		utils.EncodeResponse(w, nil, "下载票据无效或与文件不匹配", http.StatusForbidden)
		return
	}

	// 下载次数的完整路径键：与索引表 file_records_public.full_path 一致
	fullPath := "/" + rootName + "/" + strings.TrimPrefix(subPath, "/")
	// counted 表示这次请求是否计入下载次数：管理页下载不计入、预览不计入、续传/分段延续不计入。
	// 记录与计数使用同一判定，保证「下载次数」可由记录集唯一推导（删除记录后可精确回退）。
	counted := record && !isPreview && IsNewDownloadRequest(r)

	// 记录操作（非阻塞，仅记录 GET 请求）。预览请求记为 "preview" 操作，
	// 不写入下载记录，也不会进入下载计数/行为分析（见 OperationRecord.BeforeCreate）
	if record && ds.recordRepo != nil && r.Method == http.MethodGet {
		rec := &models.OperationRecord{
			Action:     "download",
			FileName:   info.Name,
			FilePath:   subPath,
			FullPath:   fullPath,
			FileSize:   info.Size,
			RootName:   rootName,
			ClientIP:   ip,
			UserAgent:  r.UserAgent(),
			CreatedAt:  utils.Now(),
			SourceType: models.SourceTypePublic,
			Channel:    models.ChannelWeb,
		}
		if isPreview {
			rec.Action = "preview"
		}
		if counted {
			rec.DlCounted = 1
		}
		ds.attachFileID(rec, rootName, rec.FullPath)
		rec.SourceID = rec.FileRecordID
		recordDownload(ds.recordRepo, rec)
	}

	// 公共文件下载次数累加（真实下载时，不含预览；仅统计新下载请求，忽略续传/分段延续）。
	// 异步攒批落库，不阻塞下载响应（次下载不再同步 UPDATE 索引表）。
	if counted {
		SubmitDownloadCountIncrement(fullPath, models.ChannelWeb)
	}
	// 用于 Content-Disposition 与 MIME 推断的文件名
	fileName := info.Name
	if fileName == "" {
		fileName = filepath.Base(subPath)
	}
	if !isPreview {
		// 仅在下载请求时设置 Content-Disposition（RFC 5987 文件名编码）
		safeFilename := url.QueryEscape(fileName)
		w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"; filename*=UTF-8''%s`, fileName, safeFilename))
		// 用户配置的下载 MIME 优先；未配置则交由存储 Layer 按扩展名自动推断 Content-Type
		if mt := utils.GetDownloadContentType(filepath.Ext(fileName)); mt != "" {
			w.Header().Set("Content-Type", mt)
		}
		// 下载文件的缓存策略：可缓存 30 天
		w.Header().Set("Cache-Control", "public, max-age=2592000, immutable")
	} else {
		// 预览请求的缓存策略：可缓存 1 小时
		w.Header().Set("Cache-Control", "public, max-age=3600")
		// 危险类型（HTML/SVG/XML/JS 等可在同源执行脚本）强制按纯文本内联，
		// 与 SecurityHeadersMiddleware 的 sandbox CSP 形成双重兜底。
		if utils.IsUnsafePreviewExtension(filepath.Ext(fileName)) {
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		}
	}

	// 由存储后端流式输出文件（本地经 http.ServeContent，对象存储流式 + Range 支持）
	if err := st.ServeContent(storageContext, w, r, fileName, relPath); err != nil {
		utils.Warn("下载文件失败", utils.String("path", fullPath), utils.Err(err))
	}
}

// Close 关闭下载服务
func (ds *DownloadService) Close() error {
	return nil
}

// Validate 验证下载服务配置
func (ds *DownloadService) Validate() error {
	return nil
}
