package file

import (
	"context"
	"net/http"
	"path"
	"strconv"
	"strings"

	"fuzhan/internal/appconfig"
	"fuzhan/internal/constants"
	"fuzhan/internal/filedir"
	"fuzhan/internal/middleware"
	"fuzhan/internal/models"
	"fuzhan/internal/services"
	"fuzhan/internal/utils"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// FileHandlers 文件相关处理器
type FileHandlers struct {
	BaseHandler *BaseHandler
	FileService *services.FileService
	DB          *gorm.DB
}

// NewFileHandlers 创建文件处理器实例
func NewFileHandlers(baseHandler *BaseHandler, fileService *services.FileService, db *gorm.DB) *FileHandlers {
	return &FileHandlers{
		BaseHandler: baseHandler,
		FileService: fileService,
		DB:          db,
	}
}

// syncIndexMove 移动/重命名成功后同步索引表。同根目录内通过 MoveFile 复用原
// 记录 ID（保证操作记录的 file_record_id 身份关联不因移动失效）；跨根目录则
// 旧位置软删 + 新位置重新建索引。
func (fh *FileHandlers) syncIndexMove(oldRoot, oldRel, newRoot, newRel string) {
	if fh.BaseHandler == nil || fh.BaseHandler.IndexSvc == nil {
		return
	}
	isvc := fh.BaseHandler.IndexSvc
	if oldRoot == newRoot {
		if err := isvc.MoveFile(oldRoot, oldRel, newRel); err != nil {
			utils.Warn("移动文件后同步索引失败",
				utils.String("from", oldRoot+"/"+oldRel),
				utils.String("to", newRoot+"/"+newRel), utils.Err(err))
		}
		return
	}
	if err := isvc.RemoveFile(oldRoot, oldRel); err != nil {
		utils.Warn("跨根移动软删旧索引失败", utils.String("path", oldRoot+"/"+oldRel), utils.Err(err))
	}
	if err := isvc.SyncFile(newRoot, newRel); err != nil {
		utils.Warn("跨根移动重建索引失败", utils.String("path", newRoot+"/"+newRel), utils.Err(err))
	}
}

// FileRecordInfo DB 查询返回的文件信息结构
// Path 字段是带前导 / 的完整路径 (rootName + 相对路径)，与 FullPath 一致
// 保留此字段名以兼容旧版前端，但实际内容是完整路径
type FileRecordInfo struct {
	Name          string `json:"name"`
	Type          string `json:"type"`
	Path          string `json:"path"`
	FullPath      string `json:"full_path"`
	ModifiedTime  string `json:"modified_time"`
	Size          int64  `json:"size"`
	Notes         string `json:"notes"`
	Xxh3Hash      string `json:"xxh3_hash,omitempty"`
	HashStatus    string `json:"hash_status,omitempty"`
	RecordID      uint   `json:"record_id,omitempty"`
	IsDir         bool   `json:"is_dir"`
	RootName      string `json:"root_name"`
	DownloadCount int64  `json:"download_count"`
	// DependencyCount 该文件相关的依赖条数（上游 + 下游）
	DependencyCount int64 `json:"dependency_count"`
	// CanManage 三种操作中任一可执行即为 true（兼容旧前端）
	CanManage  bool   `json:"can_manage"`
	CanRename  bool   `json:"can_rename"`            // 当前请求者能否重命名
	CanMove    bool   `json:"can_move"`              // 当前请求者能否移动
	CanDelete  bool   `json:"can_delete"`            // 当前请求者能否删除
	UploaderIP string `json:"uploader_ip,omitempty"` // 上传者IP，仅管理员请求时返回
}

// ListDirectories 列出目录内容（基于数据库查询）
// GET /api/v1/web/files/list/*path
func (fh *FileHandlers) ListDirectories(c *gin.Context) {
	path := strings.ReplaceAll(c.Param("path"), "\\", "/")
	path = strings.Trim(path, "/")
	ctx := c.Request.Context()

	// 根目录：返回所有激活的根目录列表
	if path == "" {
		rootNames := fh.getRootNameList()
		var result []FileRecordInfo
		for _, rn := range rootNames {
			// 根目录无索引记录，直接读取存储 stat 获取修改时间
			modifiedTime := ""
			if st, ok := fh.BaseHandler.storageFor(rn); ok {
				if info, err := st.Stat(c.Request.Context(), ""); err == nil {
					modifiedTime = info.ModTime.Format("2006-01-02T15:04:05")
				}
			}
			result = append(result, FileRecordInfo{
				Name:         rn,
				Type:         "directory",
				Path:         rn,
				FullPath:     rn,
				ModifiedTime: modifiedTime,
				RootName:     rn,
				IsDir:        true,
			})
		}
		utils.HandleSuccess(c, http.StatusOK, "", result)
		return
	}

	// 解析路径：第一部分为 root name
	parts := strings.SplitN(path, "/", 2)
	rootName := parts[0]
	if _, exists := appconfig.RootNames[rootName]; !exists {
		utils.HandleNotFound(c, "指定的目录不存在: "+rootName)
		return
	}

	if len(parts) == 1 {
		// 列出根目录下的直接子项
		files, err := fh.listDirectChildren(ctx, rootName, "", utils.GetClientIP(c), fh.requesterIsAdmin(c))
		if err != nil {
			utils.HandleError(c, http.StatusInternalServerError, 500, "数据库查询失败", err.Error())
			return
		}
		utils.HandleSuccess(c, http.StatusOK, "", files)
		return
	}

	// 列出子目录下的直接子项
	prefix := parts[1]
	files, err := fh.listDirectChildren(ctx, rootName, prefix, utils.GetClientIP(c), fh.requesterIsAdmin(c))
	if err != nil {
		utils.HandleError(c, http.StatusInternalServerError, 500, "数据库查询失败", err.Error())
		return
	}
	if len(files) == 0 {
		// 目录为空：先检查文件系统确认目录真实存在（空目录可能没有索引记录）
		if fh.directoryExistsOnDisk(rootName, prefix) {
			utils.HandleSuccess(c, http.StatusOK, "", files)
			return
		}
		// 文件系统不存在时，回退检查索引记录（可能是尚未扫描到的目录）
		var count int64
		fh.DB.WithContext(ctx).Model(&models.FileRecordPublic{}).
			Where("root_name = ? AND file_path = ? AND status = ?",
				rootName, prefix, models.FileStatusActive).
			Count(&count)
		if count == 0 {
			utils.HandleNotFound(c, "指定的目录不存在: "+rootName+"/"+prefix)
			return
		}
		// 有索引记录但无子项，返回空列表
	}
	utils.HandleSuccess(c, http.StatusOK, "", files)
}

// normalizeAdminDirPath 规范化管理端传入的公开目录路径（统一分隔符、去掉首尾 /）。
// 返回不带前导 / 的相对形式；空路径或包含 .. 时返回 ok=false。
func normalizeAdminDirPath(raw string) (string, bool) {
	p := strings.TrimSpace(strings.ReplaceAll(raw, "\\", "/"))
	p = strings.Trim(p, "/")
	if p == "" || strings.Contains(p, "..") {
		return "", false
	}
	return p, true
}

// publicPathExists 判断公开路径在存储后端是否存在（根目录视为始终存在）。
func (fh *FileHandlers) publicPathExists(fullPath string) bool {
	rootName, relPath := splitPath(fullPath)
	if rootName == "" || fh.BaseHandler == nil {
		return false
	}
	st, ok := fh.BaseHandler.storageFor(rootName)
	if !ok {
		return false
	}
	clean := strings.Trim(relPath, "/")
	if clean == "" {
		return true
	}
	_, err := st.Stat(context.Background(), clean)
	return err == nil
}

// syncDirectoryChain 为新建目录及其各级父目录补齐索引记录，
// 保证空目录能在「文件管理」与目录选择弹框中立即出现。
func (fh *FileHandlers) syncDirectoryChain(rootName, relPath string) {
	if fh.BaseHandler == nil || fh.BaseHandler.IndexSvc == nil {
		return
	}
	clean := strings.Trim(relPath, "/")
	if clean == "" {
		return
	}
	prefix := ""
	for _, seg := range strings.Split(clean, "/") {
		prefix += "/" + seg
		if err := fh.BaseHandler.IndexSvc.SyncFile(rootName, prefix); err != nil {
			utils.Warn("创建目录后同步索引失败",
				utils.String("root", rootName), utils.String("path", prefix), utils.Err(err))
		}
	}
}

// directoryIndexed 判断公开目录是否已有活跃索引记录（列表与目录选择均以数据库为准）。
func (fh *FileHandlers) directoryIndexed(rootName, relPath string) bool {
	if fh.DB == nil {
		return false
	}
	var count int64
	fh.DB.Model(&models.FileRecordPublic{}).
		Where("root_name = ? AND file_path = ? AND is_dir = ? AND status = ?",
			rootName, relPath, true, models.FileStatusActive).
		Count(&count)
	return count > 0
}

// CreateDirectoriesHandler 批量创建公开目录（管理员），支持任意层级。
// POST /api/v1/web/admin/files/mkdir，body: {"paths": ["/docs/a/b"]}
func (fh *FileHandlers) CreateDirectoriesHandler(c *gin.Context) {
	var req models.CreateDirectoriesRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		utils.HandleBadRequest(c, "请求参数格式错误: 需要提供 paths 数组（1-100 个）", nil)
		return
	}

	created := make([]string, 0, len(req.Paths))
	existed := make([]string, 0, len(req.Paths))
	failed := make([]gin.H, 0)
	seen := make(map[string]struct{}, len(req.Paths))
	for _, raw := range req.Paths {
		p, ok := normalizeAdminDirPath(raw)
		if !ok {
			failed = append(failed, gin.H{"path": raw, "message": "目录路径非法"})
			continue
		}
		fullPath := "/" + p
		if _, dup := seen[fullPath]; dup {
			continue
		}
		seen[fullPath] = struct{}{}

		isCreated, err := fh.FileService.CreateDirectory(fullPath)
		if err != nil {
			middleware.LogOperation(c, "file.mkdir", fullPath, err)
			failed = append(failed, gin.H{"path": fullPath, "message": err.Error()})
			continue
		}
		middleware.LogOperation(c, "file.mkdir", fullPath, nil)
		if isCreated {
			created = append(created, fullPath)
			rootName, relPath := splitPath(fullPath)
			fh.syncDirectoryChain(rootName, relPath)
		} else {
			existed = append(existed, fullPath)
		}
	}

	message := "目录创建成功"
	if len(failed) > 0 {
		message = "部分目录创建失败"
	}
	utils.HandleSuccess(c, http.StatusOK, message, gin.H{
		"created": created,
		"existed": existed,
		"failed":  failed,
	})
}

// CheckDirectoriesHandler 批量检查公开目录是否存在（管理员）。
// POST /api/v1/web/admin/files/check-dirs，body: {"paths": ["/docs/a"]}
func (fh *FileHandlers) CheckDirectoriesHandler(c *gin.Context) {
	var req models.CheckDirectoriesRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		utils.HandleBadRequest(c, "请求参数格式错误: 需要提供 paths 数组（1-100 个）", nil)
		return
	}

	missing := make([]string, 0, len(req.Paths))
	seen := make(map[string]struct{}, len(req.Paths))
	for _, raw := range req.Paths {
		p, ok := normalizeAdminDirPath(raw)
		if !ok {
			utils.HandleBadRequest(c, "目录路径非法: "+raw, nil)
			return
		}
		fullPath := "/" + p
		if _, dup := seen[fullPath]; dup {
			continue
		}
		seen[fullPath] = struct{}{}
		if !fh.publicPathExists(fullPath) {
			missing = append(missing, fullPath)
		}
	}
	utils.HandleSuccess(c, http.StatusOK, "", gin.H{"missing": missing})
}

// DirStatsHandler 统计若干目录下的子目录与文件数量、总大小。
// 移动目录会递归影响其下所有条目，前端据此在移动前提示用户影响范围。
// POST /api/v1/web/admin/files/dir-stats
func (fh *FileHandlers) DirStatsHandler(c *gin.Context) {
	var req models.DirStatsRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		utils.HandleBadRequest(c, "请求参数格式错误: 需要提供 paths 数组（1-500 个）", nil)
		return
	}

	var dirCount, fileCount, totalSize int64
	for _, raw := range req.Paths {
		p, ok := normalizeAdminDirPath(raw)
		if !ok {
			utils.HandleBadRequest(c, "目录路径非法: "+raw, nil)
			return
		}
		rootName, relPath := splitPath("/" + p)
		if rootName == "" || strings.Trim(relPath, "/") == "" {
			utils.HandleBadRequest(c, "目录路径非法: "+raw, nil)
			return
		}
		// 只统计目录内部条目，目录自身不计入
		prefix := "/" + strings.Trim(relPath, "/") + "/"
		var stat struct {
			DirCount  int64
			FileCount int64
			TotalSize int64
		}
		err := fh.DB.Model(&models.FileRecordPublic{}).
			Select("COALESCE(SUM(CASE WHEN is_dir THEN 1 ELSE 0 END), 0) AS dir_count, " +
				"COALESCE(SUM(CASE WHEN is_dir THEN 0 ELSE 1 END), 0) AS file_count, " +
				"COALESCE(SUM(CASE WHEN is_dir THEN 0 ELSE file_size END), 0) AS total_size").
			Where("root_name = ? AND status = ? AND file_path LIKE ?", rootName, models.FileStatusActive, prefix+"%").
			Scan(&stat).Error
		if err != nil {
			utils.HandleInternalServerError(c, "统计目录内容失败")
			return
		}
		dirCount += stat.DirCount
		fileCount += stat.FileCount
		totalSize += stat.TotalSize
	}

	utils.HandleSuccess(c, http.StatusOK, "", gin.H{
		"dir_count":  dirCount,
		"file_count": fileCount,
		"total_size": totalSize,
	})
}

// directoryExistsOnDisk 检查目录在存储上是否存在（带路径越界防护）
func (fh *FileHandlers) directoryExistsOnDisk(rootName, prefix string) bool {
	st, ok := fh.BaseHandler.storageFor(rootName)
	if !ok {
		return false
	}
	cleanPrefix := strings.Trim(prefix, "/")
	if strings.Contains(cleanPrefix, "..") {
		return false
	}
	info, err := st.Stat(context.Background(), cleanPrefix)
	return err == nil && info.IsDir
}

// getRootNameList 获取配置的根目录名称列表
func (fh *FileHandlers) getRootNameList() []string {
	var names []string
	for name := range appconfig.RootNames {
		names = append(names, name)
	}
	return names
}

// listDirectChildren 列出指定目录下的直接子项（文件和子目录）
// prefix 为空时列出根级直接子项；isAdmin 为 true 时所有条目均可管理
func (fh *FileHandlers) listDirectChildren(ctx context.Context, rootName, prefix, requesterIP string, isAdmin bool) ([]FileRecordInfo, error) {
	var records []models.FileRecordPublic
	if err := fh.directChildrenQuery(ctx, rootName, prefix).
		Order("is_dir DESC, file_name ASC").Find(&records).Error; err != nil {
		return nil, err
	}

	// 依赖条数：单次聚合统计本目录所有文件，失败不影响列表返回
	depCounts, err := fh.loadDependencyCounts(ctx, rootName, prefix)
	if err != nil {
		utils.Warn("统计文件依赖数量失败",
			utils.String("root", rootName), utils.String("path", prefix), utils.Err(err))
	}

	// 可管理：管理员，或该目录开启了对应操作豁免，或上传者IP与当前请求者IP一致
	dirRenameAllowed := appconfig.PublicDirRenameAllowed(rootName)
	dirMoveAllowed := appconfig.PublicDirMoveAllowed(rootName)
	dirDeleteAllowed := appconfig.PublicDirDeleteAllowed(rootName)
	result := make([]FileRecordInfo, 0, len(records))
	for _, r := range records {
		fileType := "file"
		if r.IsDir {
			fileType = "directory"
		}
		modifiedTime := ""
		if !r.ModTime.IsZero() {
			modifiedTime = r.ModTime.Format("2006-01-02T15:04:05")
		}
		uploaderIP := ""
		if isAdmin {
			// 上传者IP仅对管理员返回，避免公开浏览时泄露
			uploaderIP = r.UploaderIP
		}
		ownedByRequester := !isAdmin && requesterIP != "" && r.UploaderIP != "" && r.UploaderIP == requesterIP
		canRename := !r.IsDir && (isAdmin || ownedByRequester || dirRenameAllowed)
		canMove := !r.IsDir && (isAdmin || ownedByRequester || dirMoveAllowed)
		// 目录删除仅管理员可执行（递归破坏性操作，不适用文件级豁免）
		canDelete := isAdmin || (!r.IsDir && (ownedByRequester || dirDeleteAllowed))
		result = append(result, FileRecordInfo{
			Name:            r.FileName,
			Type:            fileType,
			Path:            r.FullPath,
			FullPath:        r.FullPath,
			ModifiedTime:    modifiedTime,
			Size:            r.FileSize,
			Notes:           r.Notes,
			Xxh3Hash:        r.Xxh3Hash,
			HashStatus:      r.HashStatus,
			RecordID:        r.ID,
			IsDir:           r.IsDir,
			RootName:        r.RootName,
			DownloadCount:   r.DownloadCount,
			DependencyCount: depCounts[r.ID],
			CanManage:       canRename || canMove || canDelete,
			CanRename:       canRename,
			CanMove:         canMove,
			CanDelete:       canDelete,
			UploaderIP:      uploaderIP,
		})
	}
	return result, nil
}

// ListDownloadRecords 分页查询某个文件的下载明细。
// GET /api/v1/web/admin/files/download-records?path=/rootName/relPath&record_id=1&page=1&page_size=20
// 过滤口径与"下载次数"列完全一致：dl_counted = 1 且未软删除；同时按文件身份
// （file_record_id）与路径快照（full_path）取并集，使移动/重命名前后的记录都能查到。
func (fh *FileHandlers) ListDownloadRecords(c *gin.Context) {
	fullPath := strings.Trim(c.Query("path"), "/")
	if fullPath != "" {
		fullPath = "/" + fullPath
	}
	recordID, _ := strconv.ParseUint(c.Query("record_id"), 10, 64)
	if fullPath == "" && recordID == 0 {
		utils.HandleBadRequest(c, "缺少文件路径或记录 ID", nil)
		return
	}

	page := 1
	if v, err := strconv.Atoi(c.Query("page")); err == nil && v > 0 {
		page = v
	}
	pageSize := 20
	if v, err := strconv.Atoi(c.Query("page_size")); err == nil && v > 0 {
		pageSize = v
	}
	if pageSize > 200 {
		pageSize = 200
	}

	applyFilters := func(q *gorm.DB) *gorm.DB {
		q = q.Where("dl_counted = ? AND deleted_at IS NULL", 1)
		switch {
		case recordID > 0 && fullPath != "":
			return q.Where("(file_record_id = ? OR full_path = ?)", uint(recordID), fullPath)
		case recordID > 0:
			return q.Where("file_record_id = ?", uint(recordID))
		default:
			return q.Where("full_path = ?", fullPath)
		}
	}

	var total int64
	if err := applyFilters(fh.DB.Model(&models.OperationRecord{})).Count(&total).Error; err != nil {
		utils.HandleError(c, http.StatusInternalServerError, 500, "查询下载记录失败", err.Error())
		return
	}

	var records []models.OperationRecord
	if err := applyFilters(fh.DB.Model(&models.OperationRecord{})).
		Order("created_at DESC, id DESC").
		Offset((page - 1) * pageSize).Limit(pageSize).
		Find(&records).Error; err != nil {
		utils.HandleError(c, http.StatusInternalServerError, 500, "查询下载记录失败", err.Error())
		return
	}

	utils.HandleSuccess(c, http.StatusOK, "", gin.H{
		"items": records,
		"pagination": gin.H{
			"page":      page,
			"page_size": pageSize,
			"total":     total,
		},
	})
}

// directChildrenQuery 构造"某目录直接子项"的基础查询。
// 列表查询与依赖计数子查询共用同一筛选口径，避免两处条件漂移导致计数与列表不一致。
func (fh *FileHandlers) directChildrenQuery(ctx context.Context, rootName, prefix string) *gorm.DB {
	query := fh.DB.WithContext(ctx).Model(&models.FileRecordPublic{}).
		Where("root_name = ? AND status = ?", rootName, models.FileStatusActive)

	if prefix == "" {
		// 根级：文件路径不包含额外 "/"（只有前导 /）
		// 示例：/file.txt 匹配，/dir/file.txt 不匹配
		query = query.Where("file_path NOT LIKE ?", "/%/%")
	} else {
		// 子目录：路径以 /prefix/ 开头，但不包含更深层级
		// 示例：prefix=subdir，/subdir/file.txt 匹配，/subdir/nested/file.txt 不匹配
		cleanPrefix := strings.TrimRight(prefix, "/")
		query = query.Where(
			"file_path LIKE ? AND file_path NOT LIKE ?",
			"/"+cleanPrefix+"/%", "/"+cleanPrefix+"/%/%",
		)
	}
	return query
}

// loadDependencyCounts 统计目录内每个文件的依赖条数（上游 + 下游各一次聚合）。
// 计数口径与依赖树（buildUpstreamTree/buildDownstream）一致：只要对端记录存在且
// 未被软删除就计入，不看 status——依赖树仅判断 TargetFile/SourceFile 是否为 nil，
// 索引里 status=deleted 但记录仍在的文件照样会展示。
func (fh *FileHandlers) loadDependencyCounts(ctx context.Context, rootName, prefix string) (map[uint]int64, error) {
	if fh.DB == nil {
		return nil, nil
	}

	type countRow struct {
		ID  uint
		Cnt int64
	}

	// 目录内直接子项的记录 ID，条件与列表查询完全一致
	dirIDs := func() *gorm.DB {
		return fh.directChildrenQuery(ctx, rootName, prefix).Select("id")
	}

	counts := make(map[uint]int64)
	appendCounts := func(rows []countRow) {
		for _, row := range rows {
			counts[row.ID] += row.Cnt
		}
	}

	// 上游：该文件依赖了谁
	var upstream []countRow
	if err := fh.DB.WithContext(ctx).Model(&models.FileDependency{}).
		Select("file_record_id AS id, COUNT(*) AS cnt").
		Where("file_record_id IN (?)", dirIDs()).
		Where("EXISTS (?)", fh.DB.WithContext(ctx).Model(&models.FileRecordPublic{}).
			Select("1").
			Where("file_records_public.id = file_dependencies.depends_on_id")).
		Group("file_record_id").
		Scan(&upstream).Error; err != nil {
		return nil, err
	}
	appendCounts(upstream)

	// 下游：谁依赖了该文件
	var downstream []countRow
	if err := fh.DB.WithContext(ctx).Model(&models.FileDependency{}).
		Select("depends_on_id AS id, COUNT(*) AS cnt").
		Where("depends_on_id IN (?)", dirIDs()).
		Where("EXISTS (?)", fh.DB.WithContext(ctx).Model(&models.FileRecordPublic{}).
			Select("1").
			Where("file_records_public.id = file_dependencies.file_record_id")).
		Group("depends_on_id").
		Scan(&downstream).Error; err != nil {
		return nil, err
	}
	appendCounts(downstream)

	return counts, nil
}

// requesterIsAdmin 判断请求者是否为管理员
func (fh *FileHandlers) requesterIsAdmin(c *gin.Context) bool {
	role, _ := c.Get(string(constants.ContextKeyRole))
	return role == "admin"
}

// manageOp 公共目录目录级豁免的操作类型
type manageOp string

const (
	manageOpRename manageOp = "rename"
	manageOpMove   manageOp = "move"
	manageOpDelete manageOp = "delete"
)

// publicDirOpAllowed 查询该公共目录是否对 op 开启了任意用户豁免
func publicDirOpAllowed(rootName string, op manageOp) bool {
	switch op {
	case manageOpRename:
		return appconfig.PublicDirRenameAllowed(rootName)
	case manageOpMove:
		return appconfig.PublicDirMoveAllowed(rootName)
	case manageOpDelete:
		return appconfig.PublicDirDeleteAllowed(rootName)
	}
	return false
}

// canManagePublic 判断请求者是否有权对某公开文件执行 op（管理员，或上传者IP一致，
// 或该目录配置了对应操作的任意用户豁免开关）
// fullPath 为带 rootName 的完整路径，如 "documents/report.pdf"
func (fh *FileHandlers) canManagePublic(c *gin.Context, fullPath string, op manageOp) bool {
	if fh.requesterIsAdmin(c) {
		return true
	}
	rootName, relPath := splitPath(fullPath)
	if rootName == "" {
		return false
	}
	// 目录级豁免：该目录允许任意用户执行对应操作
	if publicDirOpAllowed(rootName, op) {
		return true
	}
	ip := utils.GetClientIP(c)
	if ip == "" {
		return false
	}
	var rec models.FileRecordPublic
	if err := fh.DB.Where("root_name = ? AND file_path = ? AND status = ?",
		rootName, relPath, models.FileStatusActive).First(&rec).Error; err != nil {
		return false
	}
	return rec.UploaderIP != "" && rec.UploaderIP == ip
}

// RenamePublicFileHandler 重命名公开文件（管理员，或上传者IP一致）
func (fh *FileHandlers) RenamePublicFileHandler(c *gin.Context) {
	var req struct {
		Path    string `json:"path"`
		NewName string `json:"new_name"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		utils.HandleBadRequest(c, "请求数据格式错误", err.Error())
		return
	}
	if req.Path == "" || req.NewName == "" {
		utils.HandleBadRequest(c, "路径和新文件名不能为空", nil)
		return
	}

	if !fh.canManagePublic(c, req.Path, manageOpRename) {
		utils.HandleErrorCompat(c, http.StatusForbidden, "无权操作（仅文件上传者或管理员可管理）", nil)
		return
	}

	// 非管理员改扩展名会绕过全局扩展名白名单（可上传 .pdf 再改成 .exe），因此按新建文件口径校验
	if !fh.requesterIsAdmin(c) && !filedir.IsFileAllowed(req.NewName) {
		utils.HandleBadRequest(c, "该文件类型不被允许", nil)
		return
	}

	if err := fh.FileService.RenameFile(req.Path, req.NewName); err != nil {
		middleware.LogOperation(c, "file.rename", req.Path+" -> "+req.NewName, err)
		utils.HandleBadRequest(c, err.Error(), nil)
		return
	}
	middleware.LogOperation(c, "file.rename", req.Path+" -> "+req.NewName, nil)
	if rootName, rel := splitPath(req.Path); rootName != "" {
		fh.syncIndexMove(rootName, rel, rootName, path.Join(path.Dir(rel), req.NewName))
	}
	utils.HandleSuccess(c, http.StatusOK, "重命名成功", nil)
}

// MoveFileHandler 移动文件处理器（管理员，或上传者IP一致）
func (fh *FileHandlers) MoveFileHandler(c *gin.Context) {
	var req models.MoveFileRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		utils.HandleBadRequest(c, "请求参数格式错误", err.Error())
		return
	}

	if !fh.canManagePublic(c, req.Path, manageOpMove) {
		utils.HandleErrorCompat(c, http.StatusForbidden, "无权操作（仅文件上传者或管理员可管理）", nil)
		return
	}

	// 判断源路径是否为目录：目录移动会改变整棵子树路径，仅管理员可执行；
	// 目录也没有扩展名，不适用文件类型白名单
	isDir := false
	if srcRoot, srcRel := splitPath(req.Path); srcRoot != "" {
		if st, ok := fh.BaseHandler.storageFor(srcRoot); ok {
			if info, err := st.Stat(c.Request.Context(), strings.TrimPrefix(srcRel, "/")); err == nil {
				isDir = info.IsDir
			}
		}
	}
	if isDir && !fh.requesterIsAdmin(c) {
		utils.HandleErrorCompat(c, http.StatusForbidden, "无权操作（目录移动仅管理员可执行）", nil)
		return
	}

	// 同上：非管理员可通过"移动到新文件名"绕过扩展名白名单
	if !isDir && !fh.requesterIsAdmin(c) && !strings.HasSuffix(req.TargetPath, "/") &&
		!filedir.IsFileAllowed(path.Base(req.TargetPath)) {
		utils.HandleBadRequest(c, "该文件类型不被允许", nil)
		return
	}

	// 非管理员不能借"移动"把文件写进禁止上传的目标目录
	if !fh.requesterIsAdmin(c) {
		if dstRoot, _ := splitPath(req.TargetPath); dstRoot == "" ||
			!appconfig.PublicDirUploadAllowed(dstRoot) {
			utils.HandleErrorCompat(c, http.StatusForbidden, "目标目录不允许写入", nil)
			return
		}
	}

	// 执行移动
	if err := fh.FileService.MoveFile(req.Path, req.TargetPath); err != nil {
		middleware.LogOperation(c, "file.move", req.Path+" -> "+req.TargetPath, err)
		utils.HandleBadRequest(c, err.Error(), nil)
		return
	}

	middleware.LogOperation(c, "file.move", req.Path+" -> "+req.TargetPath, nil)
	oldRoot, oldRel := splitPath(req.Path)
	newRoot, newRel := splitPath(req.TargetPath)
	if oldRoot != "" && newRoot != "" {
		fh.syncIndexMove(oldRoot, oldRel, newRoot, newRel)
		// 移动到新子目录时目标父目录由存储层 Rename/copy 时创建（磁盘上已存在，
		// 但索引表没有目录记录，列表按数据库查询会漏掉它）。这里补齐目标父目录链
		// 的索引，刷新后即可看到新目录，无需等待 watcher 或手动扫描。
		if parent := path.Dir(newRel); parent != "" && parent != "/" && parent != "." {
			if !fh.directoryIndexed(newRoot, parent) {
				fh.syncDirectoryChain(newRoot, parent)
			}
		}
	}
	utils.HandleSuccess(c, http.StatusOK, "移动成功", nil)
}

// DeleteFileHandler 删除文件处理器（管理员，或上传者IP一致）
func (fh *FileHandlers) DeleteFileHandler(c *gin.Context) {
	var req models.DeleteFileRequest
	if err := c.ShouldBindQuery(&req); err != nil {
		utils.HandleBadRequest(c, "请求参数格式错误", err.Error())
		return
	}

	if !fh.canManagePublic(c, req.Path, manageOpDelete) {
		utils.HandleErrorCompat(c, http.StatusForbidden, "无权操作（仅文件上传者或管理员可管理）", nil)
		return
	}

	rootName, relPath := splitPath(req.Path)

	// 在删除前判断是否为目录并取得文件大小（删除后 Stat 会失败）
	isDir := false
	statOK := false
	var fileSize int64
	if rootName != "" {
		if st, ok := fh.BaseHandler.storageFor(rootName); ok {
			rel := strings.TrimPrefix(relPath, "/")
			if info, err := st.Stat(c.Request.Context(), rel); err == nil {
				statOK = true
				isDir = info.IsDir
				if !isDir {
					fileSize = info.Size
				}
			}
		}
	}

	// 目录删除是递归性的破坏操作，只允许管理员执行：目录级 allow_delete 豁免与
	// 上传者IP匹配只覆盖单个文件，避免任意用户借公开接口删掉整棵目录。
	// Stat 失败时无法确认目标类型，非管理员一律拒绝（宁可误拒也不误删目录）。
	if !fh.requesterIsAdmin(c) && (!statOK || isDir) {
		utils.HandleErrorCompat(c, http.StatusForbidden, "无权操作（目录删除仅管理员可执行）", nil)
		return
	}

	// 执行删除
	if err := fh.FileService.DeleteFile(req.Path); err != nil {
		middleware.LogOperation(c, "file.delete", req.Path, err)
		utils.HandleBadRequest(c, err.Error(), nil)
		return
	}

	// 删除成功后写入删除操作记录（先于级联清理，保证删除动作本身可审计）
	if rootName != "" {
		fh.recordPublicDelete(c, rootName, relPath, fileSize)
	}

	// 删除成功后硬删除索引记录
	if rootName != "" {
		var records []models.FileRecordPublic
		var queryErr error
		if isDir {
			// 目录删除：清理该目录下所有索引记录（前缀匹配）
			prefix := strings.TrimPrefix(relPath, "/") + "/"
			queryErr = fh.DB.Where("root_name = ? AND file_path LIKE ? AND status = ?",
				rootName, "/"+prefix+"%", models.FileStatusActive).Find(&records).Error
		} else {
			// 文件删除：精确匹配
			queryErr = fh.DB.Where("root_name = ? AND file_path = ? AND status = ?",
				rootName, relPath, models.FileStatusActive).Find(&records).Error
		}
		if queryErr != nil {
			utils.Warn("查找索引记录失败",
				utils.String("root", rootName),
				utils.String("path", relPath),
				utils.Err(queryErr))
		} else {
			// 收集被删除的索引记录 ID，用于级联清理操作记录（覆盖移动/重命名后的旧路径快照）
			recordIDs := make([]uint, 0, len(records))
			for _, rec := range records {
				recordIDs = append(recordIDs, rec.ID)
				if err := fh.BaseHandler.IndexSvc.DeleteRecord(rec.ID); err != nil {
					utils.Warn("硬删除索引记录失败",
						utils.Int("id", int(rec.ID)),
						utils.String("root", rootName),
						utils.String("path", relPath),
						utils.Err(err))
				}
			}
			// 级联删除对应的上传/下载操作记录（保留查询优化为当前路径匹配）
			if fh.BaseHandler.RecordRepo != nil {
				if cnt, err := fh.BaseHandler.RecordRepo.DeleteByFile(rootName, relPath, isDir, recordIDs); err != nil {
					utils.Warn("删除文件对应操作记录失败",
						utils.String("root", rootName),
						utils.String("path", relPath),
						utils.Err(err))
				} else if cnt > 0 {
					utils.Info("已清理文件删除后的操作记录",
						utils.String("root", rootName),
						utils.String("path", relPath),
						utils.Int64("count", cnt))
				}
			}
		}
	}

	middleware.LogOperation(c, "file.delete", req.Path, nil)
	utils.HandleSuccess(c, http.StatusOK, "删除成功", nil)
}

// recordPublicDelete 写入一条公开文件的删除操作记录。
// 与上传记录一致，公开操作以客户端 IP 作为归属（user_id 存 IP），
// 便于个人操作记录按 user_id/client_ip 匹配。
func (fh *FileHandlers) recordPublicDelete(c *gin.Context, rootName, relPath string, fileSize int64) {
	name := path.Base(strings.TrimSuffix(relPath, "/"))
	if name == "." || name == "/" || name == "" {
		name = rootName
	}
	ip := utils.GetClientIP(c)
	rec := &models.OperationRecord{
		FileName:   name,
		FileSize:   fileSize,
		FilePath:   relPath,
		FullPath:   "/" + rootName + relPath,
		RootName:   rootName,
		ClientIP:   ip,
		UserID:     ip,
		SourceType: models.SourceTypePublic,
		UploadType: models.TargetTypeRegular,
		Channel:    models.ChannelWeb,
	}
	if services.SubmitDeleteRecord(rec) {
		return
	}
	if err := fh.DB.Create(rec).Error; err != nil {
		utils.Warn("写入删除操作记录失败",
			utils.String("root", rootName),
			utils.String("path", relPath),
			utils.Err(err))
	}
}

// splitPath 将完整路径拆分为 rootName 和相对路径
// 输入: "/rootName/subdir/file.txt" → 返回: "rootName", "/subdir/file.txt"
func splitPath(fullPath string) (rootName, relPath string) {
	p := strings.Trim(fullPath, "/")
	parts := strings.SplitN(p, "/", 2)
	if len(parts) == 0 || parts[0] == "" {
		return "", ""
	}
	rootName = parts[0]
	if len(parts) > 1 {
		relPath = "/" + parts[1]
	}
	return
}
