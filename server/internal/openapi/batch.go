package openapi

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"fuzhan/internal/middleware"
	"fuzhan/internal/models"
	"fuzhan/internal/repositories"
	"fuzhan/internal/storage"
	"fuzhan/internal/utils"
	"fuzhan/pkg/response"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// 批量能力的内置上限：避免单次请求触发过多存储写操作或返回超大响应。
const (
	defaultExportLimit  = 5000   // files/export 缺省导出条数
	maxExportLimit      = 50000  // files/export 单次最大导出条数
	maxBatchItems       = 500    // 批量写接口单次最大条目数
	maxBatchNotesRunes  = 4096   // 备注最大字符数（与 Web 端一致）
	maxStatsScanLimit   = 20000  // files/stats 扩展名分布的最大扫描行数
	maxStatsExtBuckets  = 50     // files/stats 扩展名分布的返回条目上限
	maxStatsTopFilesNum = 100    // files/stats 大文件/最近文件的最大条数

	statsCacheTTL        = 60 * time.Second // files/stats 结果缓存时长
	statsCacheMaxEntries = 128              // 缓存条目上限，超出后整体清空
)

// statsCacheEntry files/stats 的进程内缓存项。
// 聚合结果对秒级新鲜度不敏感，缓存可显著降低高频轮询的重复全量聚合。
type statsCacheEntry struct {
	expiresAt time.Time
	data      gin.H
}

// loadStatsCache 读取未过期的统计缓存。
func (h *Handler) loadStatsCache(key string) (gin.H, bool) {
	h.statsMu.Lock()
	defer h.statsMu.Unlock()
	entry, ok := h.statsCache[key]
	if !ok {
		return nil, false
	}
	if time.Now().After(entry.expiresAt) {
		delete(h.statsCache, key)
		return nil, false
	}
	return entry.data, true
}

// storeStatsCache 写入统计缓存；条目数达到上限时整体清空，避免路径维度无界增长。
func (h *Handler) storeStatsCache(key string, data gin.H) {
	h.statsMu.Lock()
	defer h.statsMu.Unlock()
	if h.statsCache == nil || len(h.statsCache) >= statsCacheMaxEntries {
		h.statsCache = make(map[string]statsCacheEntry, statsCacheMaxEntries)
	}
	h.statsCache[key] = statsCacheEntry{expiresAt: time.Now().Add(statsCacheTTL), data: data}
}

// statsCacheKey 组合缓存键：路径 + top + 允许路径集合（不同 API Key 的可见范围不同）。
func statsCacheKey(cleanPath string, top int64, allowed []string) string {
	return cleanPath + "\x00" + strconv.FormatInt(top, 10) + "\x00" + strings.Join(allowed, "\x01")
}

// publicScopeQuery 返回一个查询构造器：每次调用都生成全新的 *gorm.DB，
// 避免 GORM 链式语句被复用后条件/排序/分页互相污染。
// cleanPath 为 "/" 时覆盖所有已配置根目录，否则覆盖该目录自身及其全部后代。
// 路径不在允许范围内时直接写 403 并返回 ok=false。
// 列表、导出、统计共用此函数，避免路径过滤语义在多个接口间分叉。
func (h *Handler) publicScopeQuery(c *gin.Context, cleanPath string) (func() *gorm.DB, bool) {
	allowedPaths := allowedPathEntries(c)
	if !pathRelatedToAllowed(allowedPaths, cleanPath) {
		response.HandleCustomError(c, http.StatusForbidden, response.CodeForbidden,
			"API Key 无权访问该路径: "+cleanPath)
		return nil, false
	}

	parts := splitPath(cleanPath)
	rootName := ""
	subPath := ""
	if cleanPath != "/" && len(parts) > 0 {
		rootName = parts[0]
		subPath = filepath.ToSlash("/" + strings.Join(parts[1:], "/"))
	}
	rootNames := h.getRootNameList()

	builder := func() *gorm.DB {
		dbQuery := applyAllowedPathFilter(
			h.db.Model(&models.FileRecordPublic{}).Where("status = ?", models.FileStatusActive),
			allowedPaths)
		switch {
		case cleanPath == "/":
			dbQuery = dbQuery.Where("root_name IN (?)", rootNames)
		case subPath == "/":
			dbQuery = dbQuery.Where("root_name = ?", rootName)
		default:
			dbQuery = dbQuery.Where("root_name = ? AND (file_path = ? OR file_path LIKE ? ESCAPE '\\')",
				rootName, subPath, escapeLike(subPath)+"/%")
		}
		return dbQuery
	}
	return builder, true
}

// ExportFiles GET /api/v1/open/files/export
// 一次性导出目录下全部后代的元数据（不分页），供 AI/脚本做批量整理与分类。
// 返回 total 与 truncated：超出 limit 时只返回前 limit 条并置 truncated=true。
func (h *Handler) ExportFiles(c *gin.Context) {
	cleanPath := "/"
	if raw := strings.TrimSpace(c.Query("path")); raw != "" {
		var err error
		if cleanPath, err = normalizeOpenAPIPath(raw); err != nil {
			response.HandleBadRequest(c, "path 参数非法: "+err.Error(), nil)
			return
		}
	}
	limit, ok := optionalIntQuery(c, "limit", defaultExportLimit, 1, maxExportLimit)
	if !ok {
		return
	}

	query, ok := h.publicScopeQuery(c, cleanPath)
	if !ok {
		return
	}
	// 绑定请求上下文：由路由层的 RequestTimeout 提供 deadline，客户端断开时也能及时取消。
	ctx := c.Request.Context()

	// total 用于告知调用方是否被 limit 截断，必须保留；Count 只读索引，内存恒定。
	var total int64
	if err := query().WithContext(ctx).Count(&total).Error; err != nil {
		response.HandleInternalServerError(c, "查询文件总数失败: "+err.Error())
		return
	}

	// 逐行读取并以 JSON 流写出：避免把最多 50000 条记录一次性 Find 进内存、
	// 再拼 []gin.H 整体序列化（峰值内存与导出条数解耦）。
	rows, err := query().WithContext(ctx).
		Select("id, file_name, full_path, root_name, file_path, file_size, is_dir, mod_time, xxh3_hash, notes, download_count").
		Order("root_name ASC, file_path ASC").Limit(int(limit)).Rows()
	if err != nil {
		response.HandleInternalServerError(c, "导出文件元数据失败: "+err.Error())
		return
	}
	defer rows.Close()

	pathJSON, _ := json.Marshal(cleanPath)
	c.Header("Content-Type", "application/json; charset=utf-8")
	c.Status(http.StatusOK)
	w := c.Writer
	_, _ = w.WriteString(`{"success":true,"code":0,"message":"","data":{"path":`)
	_, _ = w.Write(pathJSON)
	_, _ = w.WriteString(`,"files":[`)

	enc := json.NewEncoder(w)
	returned := 0
	for rows.Next() {
		var r models.FileRecordPublic
		if err := h.db.WithContext(ctx).ScanRows(rows, &r); err != nil {
			utils.Warn("导出文件元数据时读取行失败", utils.Err(err))
			break
		}
		if returned > 0 {
			_, _ = w.WriteString(",")
		}
		if err := enc.Encode(gin.H{
			"id":             r.ID,
			"name":           r.FileName,
			"path":           r.FullPath,
			"full_path":      r.FullPath,
			"root":           r.RootName,
			"file_path":      r.FilePath,
			"size":           r.FileSize,
			"is_dir":         r.IsDir,
			"mod_time":       r.ModTime,
			"xxh3_hash":      r.Xxh3Hash,
			"notes":          r.Notes,
			"download_count": r.DownloadCount,
		}); err != nil {
			// 客户端断开或写入失败，直接结束（此时响应可能不完整，但连接已不可用）。
			return
		}
		returned++
	}
	if err := rows.Err(); err != nil {
		utils.Warn("导出文件元数据时遍历行失败", utils.Err(err))
	}

	_, _ = w.WriteString(`],"total":` + strconv.FormatInt(total, 10) +
		`,"returned":` + strconv.Itoa(returned) +
		`,"truncated":` + strconv.FormatBool(total > int64(returned)) +
		`,"limit":` + strconv.FormatInt(limit, 10) + `}}`)
}

// StatsFiles GET /api/v1/open/files/stats
// 汇总目录规模：文件/目录数量、总大小、扩展名分布与前 N 大文件/最近修改文件。
func (h *Handler) StatsFiles(c *gin.Context) {
	cleanPath := "/"
	if raw := strings.TrimSpace(c.Query("path")); raw != "" {
		var err error
		if cleanPath, err = normalizeOpenAPIPath(raw); err != nil {
			response.HandleBadRequest(c, "path 参数非法: "+err.Error(), nil)
			return
		}
	}
	top, ok := optionalIntQuery(c, "top", 10, 1, maxStatsTopFilesNum)
	if !ok {
		return
	}

	query, ok := h.publicScopeQuery(c, cleanPath)
	if !ok {
		return
	}

	// 聚合结果短时缓存：同一路径 + top + 可见范围在 60s 内直接复用，避免高频轮询重复全量统计。
	cacheKey := statsCacheKey(cleanPath, top, allowedPathEntries(c))
	if data, hit := h.loadStatsCache(cacheKey); hit {
		response.HandleSuccess(c, http.StatusOK, "", data)
		return
	}
	ctx := c.Request.Context()

	var agg struct {
		Total     int64
		FileCount int64
		DirCount  int64
		TotalSize int64
	}
	if err := query().WithContext(ctx).Select(
		"COUNT(*) AS total, " +
			"SUM(CASE WHEN is_dir THEN 0 ELSE 1 END) AS file_count, " +
			"SUM(CASE WHEN is_dir THEN 1 ELSE 0 END) AS dir_count, " +
			"COALESCE(SUM(file_size), 0) AS total_size").Scan(&agg).Error; err != nil {
		response.HandleInternalServerError(c, "统计目录规模失败: "+err.Error())
		return
	}

	// 扩展名分布：只取文件名与大小两列，在内存里聚合；超过扫描上限时标记 partial。
	type nameSize struct {
		FileName string
		FileSize int64
	}
	var rows []nameSize
	if err := query().WithContext(ctx).Where("is_dir = ?", false).
		Select("file_name, file_size").Order("id ASC").
		Limit(maxStatsScanLimit + 1).Find(&rows).Error; err != nil {
		response.HandleInternalServerError(c, "统计扩展名分布失败: "+err.Error())
		return
	}
	partial := len(rows) > maxStatsScanLimit
	if partial {
		rows = rows[:maxStatsScanLimit]
	}

	type extBucket struct {
		Ext   string `json:"ext"`
		Count int64  `json:"count"`
		Size  int64  `json:"size"`
	}
	buckets := make(map[string]*extBucket, 32)
	for _, r := range rows {
		key := fileExtKey(r.FileName)
		b := buckets[key]
		if b == nil {
			b = &extBucket{Ext: key}
			buckets[key] = b
		}
		b.Count++
		b.Size += r.FileSize
	}
	extStats := make([]extBucket, 0, len(buckets))
	for _, b := range buckets {
		extStats = append(extStats, *b)
	}
	sort.Slice(extStats, func(i, j int) bool {
		if extStats[i].Count != extStats[j].Count {
			return extStats[i].Count > extStats[j].Count
		}
		return extStats[i].Ext < extStats[j].Ext
	})
	if len(extStats) > maxStatsExtBuckets {
		extStats = extStats[:maxStatsExtBuckets]
	}

	var largest []models.FileRecordPublic
	if err := query().WithContext(ctx).Where("is_dir = ?", false).
		Order("file_size DESC").Limit(int(top)).Find(&largest).Error; err != nil {
		response.HandleInternalServerError(c, "统计大文件失败: "+err.Error())
		return
	}
	var recent []models.FileRecordPublic
	if err := query().WithContext(ctx).Where("is_dir = ?", false).
		Order("mod_time DESC").Limit(int(top)).Find(&recent).Error; err != nil {
		response.HandleInternalServerError(c, "统计最近修改文件失败: "+err.Error())
		return
	}

	toBrief := func(records []models.FileRecordPublic) []gin.H {
		out := make([]gin.H, 0, len(records))
		for _, r := range records {
			out = append(out, gin.H{
				"name":     r.FileName,
				"path":     r.FullPath,
				"root":     r.RootName,
				"size":     r.FileSize,
				"mod_time": r.ModTime,
			})
		}
		return out
	}

	data := gin.H{
		"path":             cleanPath,
		"total_count":      agg.Total,
		"file_count":       agg.FileCount,
		"dir_count":        agg.DirCount,
		"total_size":       agg.TotalSize,
		"ext_distribution": extStats,
		"ext_partial":      partial,
		"largest_files":    toBrief(largest),
		"recent_files":     toBrief(recent),
	}
	h.storeStatsCache(cacheKey, data)
	response.HandleSuccess(c, http.StatusOK, "", data)
}

// fileExtKey 归一化文件扩展名：小写、去点；无扩展名统一归为「(无扩展名)」。
func fileExtKey(name string) string {
	ext := strings.ToLower(strings.TrimPrefix(filepath.Ext(name), "."))
	if ext == "" {
		return "(无扩展名)"
	}
	return ext
}

// ==================== 批量写：移动 / 删除 / 备注 ====================

// BatchMoveRequest 批量移动请求
type BatchMoveRequest struct {
	// Paths 待移动的文件完整路径列表（1-500 个），形如 /rootName/path/to/file
	Paths []string `json:"paths" binding:"required,min=1,max=500"`
	// TargetDir 目标目录，形如 /rootName/category；文件名保持不变
	TargetDir string `json:"target_dir" binding:"required"`
	// DryRun 仅返回执行计划，不做任何写操作
	DryRun bool `json:"dry_run"`
}

// BatchMove POST /api/v1/open/files/batch/move
// 批量把文件移动到目标目录（保持文件名），每一条独立成功/失败，互不回滚。
func (h *Handler) BatchMove(c *gin.Context) {
	var req BatchMoveRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.HandleBadRequest(c, "请求数据格式错误: 需要 paths（1-500 个）与 target_dir", nil)
		return
	}
	paths, msg := normalizeBatchPaths(req.Paths)
	if msg != "" {
		response.HandleBadRequest(c, msg, nil)
		return
	}
	targetDir, err := normalizeOpenAPIPath(req.TargetDir)
	if err != nil {
		response.HandleBadRequest(c, "target_dir 参数非法: "+err.Error(), nil)
		return
	}
	if len(splitPath(targetDir)) < 1 {
		response.HandleBadRequest(c, "target_dir 格式错误: 需要 /rootName[/subdir]", nil)
		return
	}
	if h.fileSvc == nil {
		response.HandleInternalServerError(c, "文件服务不可用")
		return
	}
	// 目标目录必须在允许范围内；源路径逐条校验（越界记为该项失败，不中断整批）。
	if !requirePathAllowed(c, targetDir) {
		return
	}
	allowed := allowedPathEntries(c)
	ctx := c.Request.Context()

	items := make([]gin.H, 0, len(paths))
	succeeded, failed := 0, 0
	for _, raw := range paths {
		item := gin.H{"from": raw, "ok": false}
		src, err := normalizeOpenAPIPath(raw)
		if err != nil {
			item["error"] = "路径非法: " + err.Error()
			failed++
			items = append(items, item)
			continue
		}
		if len(splitPath(src)) < 2 {
			item["error"] = "路径格式错误: 需要 /rootName/path/to/file"
			failed++
			items = append(items, item)
			continue
		}
		if !pathWithinAllowed(allowed, src) {
			item["error"] = "API Key 无权操作该路径"
			failed++
			items = append(items, item)
			continue
		}
		dst := strings.TrimSuffix(targetDir, "/") + "/" + filepath.Base(src)
		item["to"] = dst
		if dst == src {
			item["error"] = "源路径与目标路径相同"
			failed++
			items = append(items, item)
			continue
		}
		if !pathWithinAllowed(allowed, dst) {
			item["error"] = "API Key 无权写入目标路径"
			failed++
			items = append(items, item)
			continue
		}

		// 只读探测：确认源类型与目标是否已被占用（dry_run 同样需要，便于预判冲突）。
		srcRoot, srcRel := splitRootPath(src)
		srcSt, ok := h.storageFor(srcRoot)
		if !ok {
			item["error"] = "根目录不存在: " + srcRoot
			failed++
			items = append(items, item)
			continue
		}
		info, err := srcSt.Stat(ctx, strings.TrimPrefix(srcRel, "/"))
		if err != nil {
			if storage.IsNotExist(err) {
				item["error"] = "文件不存在"
			} else {
				item["error"] = "无法访问源文件"
			}
			failed++
			items = append(items, item)
			continue
		}
		item["is_dir"] = info.IsDir
		item["size"] = info.Size
		if info.IsDir {
			item["error"] = "不支持移动目录"
			failed++
			items = append(items, item)
			continue
		}
		if dstRoot, dstRel := splitRootPath(dst); dstRoot != "" {
			if dstSt, ok := h.storageFor(dstRoot); ok {
				if _, err := dstSt.Stat(ctx, strings.TrimPrefix(dstRel, "/")); err == nil {
					item["conflict"] = true
					if req.DryRun {
						item["error"] = "目标文件已存在"
						failed++
						items = append(items, item)
						continue
					}
				}
			}
		}

		if req.DryRun {
			item["ok"] = true
			succeeded++
			items = append(items, item)
			continue
		}
		if err := h.fileSvc.MoveFile(src, dst); err != nil {
			item["error"] = err.Error()
			failed++
			items = append(items, item)
			continue
		}
		if srcRoot, srcRel := splitRootPath(src); srcRoot != "" {
			if dstRoot, dstRel := splitRootPath(dst); dstRoot != "" {
				h.syncIndexMove(srcRoot, srcRel, dstRoot, dstRel)
			}
		}
		item["ok"] = true
		succeeded++
		items = append(items, item)
	}

	if !req.DryRun && succeeded > 0 {
		middleware.LogOperation(c, "file.batch_move", targetDir, nil)
	}
	response.HandleSuccess(c, http.StatusOK, "", gin.H{
		"dry_run":    req.DryRun,
		"target_dir": targetDir,
		"total":      len(paths),
		"succeeded":  succeeded,
		"failed":     failed,
		"items":      items,
	})
}

// BatchDeleteRequest 批量删除请求
type BatchDeleteRequest struct {
	// Paths 待删除的完整路径列表（1-500 个），文件与目录均可
	Paths []string `json:"paths" binding:"required,min=1,max=500"`
	// DryRun 仅返回将被删除的对象与风险信息，不执行删除
	DryRun bool `json:"dry_run"`
}

// BatchDelete POST /api/v1/open/files/batch/delete
// 批量删除文件/目录（目录递归删除），每一条独立成功/失败，互不回滚。
func (h *Handler) BatchDelete(c *gin.Context) {
	var req BatchDeleteRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.HandleBadRequest(c, "请求数据格式错误: 需要 paths（1-500 个）", nil)
		return
	}
	paths, msg := normalizeBatchPaths(req.Paths)
	if msg != "" {
		response.HandleBadRequest(c, msg, nil)
		return
	}
	if h.fileSvc == nil {
		response.HandleInternalServerError(c, "文件服务不可用")
		return
	}
	allowed := allowedPathEntries(c)
	ctx := c.Request.Context()

	items := make([]gin.H, 0, len(paths))
	succeeded, failed := 0, 0
	for _, raw := range paths {
		item := gin.H{"path": raw, "ok": false}
		target, err := normalizeOpenAPIPath(raw)
		if err != nil {
			item["error"] = "路径非法: " + err.Error()
			failed++
			items = append(items, item)
			continue
		}
		rootName, relPath := splitRootPath(target)
		if rootName == "" || relPath == "" {
			item["error"] = "路径格式错误: 需要 /rootName/path/to/file"
			failed++
			items = append(items, item)
			continue
		}
		if !pathWithinAllowed(allowed, target) {
			item["error"] = "API Key 无权操作该路径"
			failed++
			items = append(items, item)
			continue
		}

		st, ok := h.storageFor(rootName)
		if !ok {
			item["error"] = "根目录不存在: " + rootName
			failed++
			items = append(items, item)
			continue
		}
		info, err := st.Stat(ctx, strings.TrimPrefix(relPath, "/"))
		if err != nil {
			if storage.IsNotExist(err) {
				item["error"] = "文件或目录不存在"
			} else {
				item["error"] = "检查目标失败"
			}
			failed++
			items = append(items, item)
			continue
		}
		item["is_dir"] = info.IsDir
		item["size"] = info.Size

		// 文件与目录删除权限分开：与单条删除接口保持一致。
		if info.IsDir {
			if !hasContextScope(c, models.ScopeFilesDeleteDir) {
				item["error"] = "权限不足：删除目录需要 scope: " + models.ScopeFilesDeleteDir
				failed++
				items = append(items, item)
				continue
			}
			// 目录额外给出索引中的子项数量，供 dry_run 评估影响面。
			var children int64
			prefix := strings.TrimPrefix(relPath, "/") + "/"
			if err := h.db.WithContext(ctx).Model(&models.FileRecordPublic{}).
				Where("root_name = ? AND file_path LIKE ? ESCAPE '\\' AND status = ?",
					rootName, escapeLike(prefix)+"%", models.FileStatusActive).
				Count(&children).Error; err == nil {
				item["child_count"] = children
			}
		} else if !hasContextScope(c, models.ScopeFilesDelete) {
			item["error"] = "权限不足：删除文件需要 scope: " + models.ScopeFilesDelete
			failed++
			items = append(items, item)
			continue
		}

		if req.DryRun {
			item["ok"] = true
			succeeded++
			items = append(items, item)
			continue
		}
		if err := h.fileSvc.DeleteFile(target); err != nil {
			item["error"] = err.Error()
			failed++
			items = append(items, item)
			continue
		}
		h.purgePublicRecords(rootName, relPath, info.IsDir)
		item["ok"] = true
		succeeded++
		items = append(items, item)
	}

	if !req.DryRun && succeeded > 0 {
		middleware.LogOperation(c, "file.batch_delete", fmt.Sprintf("%d 个对象", succeeded), nil)
	}
	response.HandleSuccess(c, http.StatusOK, "", gin.H{
		"dry_run":   req.DryRun,
		"total":     len(paths),
		"succeeded": succeeded,
		"failed":    failed,
		"items":     items,
	})
}

// BatchNotesRequest 批量写备注请求
type BatchNotesRequest struct {
	// Paths 待更新备注的完整路径列表（1-500 个）
	Paths []string `json:"paths" binding:"required,min=1,max=500"`
	// Notes 备注内容；mode=replace 时可为空（清空备注）
	Notes string `json:"notes"`
	// Mode replace（默认，覆盖）或 append（追加，以换行分隔）
	Mode string `json:"mode" binding:"omitempty,oneof=replace append"`
	// DryRun 仅校验路径与备注合法性，不写库
	DryRun bool `json:"dry_run"`
}

// BatchNotes POST /api/v1/open/files/batch/notes
// 批量写入文件备注，可用作分类标签。每一条独立成功/失败，互不回滚。
func (h *Handler) BatchNotes(c *gin.Context) {
	var req BatchNotesRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.HandleBadRequest(c, "请求数据格式错误: 需要 paths（1-500 个），mode 仅支持 replace / append", nil)
		return
	}
	paths, msg := normalizeBatchPaths(req.Paths)
	if msg != "" {
		response.HandleBadRequest(c, msg, nil)
		return
	}
	mode := strings.TrimSpace(req.Mode)
	if mode == "" {
		mode = "replace"
	}
	notes := req.Notes
	if utf8.RuneCountInString(notes) > maxBatchNotesRunes {
		response.HandleBadRequest(c, fmt.Sprintf("notes 长度不能超过 %d 个字符", maxBatchNotesRunes), nil)
		return
	}
	if h.indexSvc == nil {
		response.HandleInternalServerError(c, "索引服务不可用")
		return
	}
	allowed := allowedPathEntries(c)
	ctx := c.Request.Context()

	items := make([]gin.H, 0, len(paths))
	succeeded, failed := 0, 0
	for _, raw := range paths {
		item := gin.H{"path": raw, "ok": false}
		target, err := normalizeOpenAPIPath(raw)
		if err != nil {
			item["error"] = "路径非法: " + err.Error()
			failed++
			items = append(items, item)
			continue
		}
		rootName, relPath := splitRootPath(target)
		if rootName == "" || relPath == "" {
			item["error"] = "路径格式错误: 需要 /rootName/path/to/file"
			failed++
			items = append(items, item)
			continue
		}
		if !pathWithinAllowed(allowed, target) {
			item["error"] = "API Key 无权操作该路径"
			failed++
			items = append(items, item)
			continue
		}

		var record models.FileRecordPublic
		if err := h.db.WithContext(ctx).Where("root_name = ? AND file_path = ? AND status = ?",
			rootName, relPath, models.FileStatusActive).First(&record).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				item["error"] = "文件记录不存在"
			} else {
				item["error"] = "查询文件记录失败"
			}
			failed++
			items = append(items, item)
			continue
		}

		value := notes
		if mode == "append" && notes != "" {
			if record.Notes == "" {
				value = notes
			} else {
				value = record.Notes + "\n" + notes
			}
			if utf8.RuneCountInString(value) > maxBatchNotesRunes {
				item["error"] = fmt.Sprintf("追加后备注超过 %d 个字符", maxBatchNotesRunes)
				failed++
				items = append(items, item)
				continue
			}
		}
		if req.DryRun {
			item["ok"] = true
			succeeded++
			items = append(items, item)
			continue
		}
		if err := h.indexSvc.UpdateNotes(record.ID, value); err != nil {
			item["error"] = err.Error()
			failed++
			items = append(items, item)
			continue
		}
		item["ok"] = true
		succeeded++
		items = append(items, item)
	}

	if !req.DryRun && succeeded > 0 {
		middleware.LogOperation(c, "file.batch_notes", fmt.Sprintf("%d 个对象", succeeded), nil)
	}
	response.HandleSuccess(c, http.StatusOK, "", gin.H{
		"dry_run":   req.DryRun,
		"mode":      mode,
		"total":     len(paths),
		"succeeded": succeeded,
		"failed":    failed,
		"items":     items,
	})
}

// purgePublicRecords 清理被删除对象在公开索引中的记录，并级联清理操作记录。
// 单条删除与批量删除共用，保证两条路径的索引/审计清理语义一致。
func (h *Handler) purgePublicRecords(rootName, relPath string, isDir bool) {
	if h.indexSvc == nil {
		return
	}
	var records []models.FileRecordPublic
	var queryErr error
	if isDir {
		prefix := strings.TrimPrefix(relPath, "/") + "/"
		queryErr = h.db.Where("root_name = ? AND (file_path = ? OR file_path LIKE ?) AND status = ?",
			rootName, relPath, "/"+escapeLike(prefix)+"%", models.FileStatusActive).Find(&records).Error
	} else {
		queryErr = h.db.Where("root_name = ? AND file_path = ? AND status = ?",
			rootName, relPath, models.FileStatusActive).Find(&records).Error
	}
	if queryErr != nil {
		utils.Warn("删除后查找索引记录失败",
			utils.String("root", rootName), utils.String("path", relPath), utils.Err(queryErr))
		return
	}

	recordIDs := make([]uint, 0, len(records))
	for _, rec := range records {
		recordIDs = append(recordIDs, rec.ID)
		if err := h.indexSvc.DeleteRecord(rec.ID); err != nil {
			utils.Warn("删除索引记录失败",
				utils.Int("id", int(rec.ID)),
				utils.String("root", rootName),
				utils.String("path", rec.FilePath),
				utils.Err(err))
		}
	}
	// 与 Web 端删除保持一致：级联清理该文件/目录的上传、下载操作记录
	if removed, err := repositories.NewRecordRepository(h.db).
		DeleteByFile(rootName, relPath, isDir, recordIDs); err != nil {
		utils.Warn("删除后清理操作记录失败",
			utils.String("root", rootName), utils.String("path", relPath), utils.Err(err))
	} else if removed > 0 {
		utils.Info("删除已清理操作记录",
			utils.Int("count", int(removed)),
			utils.String("root", rootName), utils.String("path", relPath))
	}
}

// normalizeBatchPaths 清洗批量路径列表：去空白、去重、校验数量上限。
// 返回非空错误描述时由调用方返回 400。
func normalizeBatchPaths(raw []string) ([]string, string) {
	seen := make(map[string]struct{}, len(raw))
	out := make([]string, 0, len(raw))
	for _, p := range raw {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		if _, dup := seen[p]; dup {
			continue
		}
		seen[p] = struct{}{}
		out = append(out, p)
	}
	if len(out) == 0 {
		return nil, "paths 不能为空"
	}
	if len(out) > maxBatchItems {
		return nil, fmt.Sprintf("paths 单次最多 %d 个", maxBatchItems)
	}
	return out, ""
}
