package repositories

import (
	"context"
	"strings"

	"fuzhan/internal/utils"
	"time"

	"fuzhan/internal/models"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// sqlTrimSlashes 生成"去除首尾斜杠"的跨库 SQL 表达式（SQLite / MySQL / PostgreSQL 通用）。
//
// 三库没有公共的两参数 TRIM：SQLite 只支持 TRIM(x, y)、MySQL 只支持 TRIM(BOTH y FROM x)、
// PostgreSQL 两者皆可，因此统一改用 SUBSTR + LENGTH 组合（三库均支持）：先去前导 '/'，
// 再去尾随 '/'。仅处理首尾各一个斜杠——本系统写入的路径不会出现连续斜杠。
// 注意：MySQL 的 LENGTH 按字节计数，多字节路径且带尾随斜杠时尾随斜杠不会被去除（此类数据不会出现）。
func sqlTrimSlashes(col string) string {
	lead := "CASE WHEN SUBSTR(" + col + ", 1, 1) = '/' THEN SUBSTR(" + col + ", 2) ELSE " + col + " END"
	return "SUBSTR(" + lead + ", 1, LENGTH(" + lead + ") - CASE WHEN SUBSTR(" + lead + ", LENGTH(" + lead + "), 1) = '/' THEN 1 ELSE 0 END)"
}

// ApplyExistingFileFilter 为 operation_records 查询追加"文件仍然存在"过滤：
// 公共文件（upload_type 为 regular 或空）的上传/下载记录，仅当索引表
// file_records_public 中仍存在对应的 active 记录时返回（文件被删除后不再出现
// 于最近上传/下载/热门下载等页面）；search 与 delete 记录（文件删除后本就
// 不再存在，需要保留审计痕迹）以及 temp/private 记录不过滤，
// 分别由各自页面独立管理。
//
// 性能约束：两个关联分支必须写成相互独立、各自可被索引定位的 EXISTS，
// 不能合并进同一个 EXISTS 内部用 OR 连接。若合并，SQLite 无法为 OR 两侧
// 分别选索引，只能退化为按 status='active' 扫描 file_records_public 的全部
// 活动行，并对 operation_records 的每一行重复一遍（O(记录数 × 活动文件数)），
// 使最近上传/下载、热门下载、排行榜等接口随文件数增长而线性劣化。
// 拆分后：身份分支走 INTEGER PRIMARY KEY(rowid) 等值查找，路径分支走
// (root_name, status) 索引前缀，单条记录只需常数级查找。
//
// 第一个 EXISTS 按文件身份(file_record_id)关联：移动/重命名后 ID 不变；
// 第二个 EXISTS 供未关联身份的历史记录回退到根目录 + 路径快照匹配。
// 身份列统一用 COALESCE(file_record_id, 0)：老版本升级时该列由 AutoMigrate 追加，
// 存量行取值为 NULL 而非 0，若直接写 >0 / =0 两个分支，NULL 行的比较结果为 NULL，
// 整行会被静默过滤掉（表现为热门/最近列表的下载次数少于文件列表的 download_count）。
// 语句内不写 SQL 注释，避免依赖各方言的注释解析差异。
//
// 跨库兼容：字符串拼接统一用 CONCAT（SQLite 3.44+ / MySQL / PostgreSQL 均支持），
// 不用 `||`（MySQL 默认按逻辑 OR 解析）；路径比较不用两参数 TRIM（三库无公共形式），
// 改用 sqlTrimSlashes 去除首尾斜杠后比较。表名取自模型，避免硬编码。
func ApplyExistingFileFilter(q *gorm.DB) *gorm.DB {
	opTable := models.OperationRecord{}.TableName()
	frpTable := models.FileRecordPublic{}.TableName()
	repl := strings.NewReplacer(
		"{op}", opTable,
		"{frp}", frpTable,
		"{op_fp}", sqlTrimSlashes(opTable+".file_path"),
		"{frp_fp}", sqlTrimSlashes("frp.file_path"),
	)
	return q.Where(repl.Replace(`(
		{op}.action = 'search'
		OR {op}.action = 'delete'
		OR {op}.upload_type NOT IN ('regular', '')
		OR (COALESCE({op}.file_record_id, 0) > 0 AND EXISTS (
			SELECT 1 FROM {frp} frp
			WHERE frp.id = COALESCE({op}.file_record_id, 0)
			  AND frp.status = 'active'
			  AND frp.deleted_at IS NULL
		))
		OR (COALESCE({op}.file_record_id, 0) = 0 AND EXISTS (
			SELECT 1 FROM {frp} frp
			WHERE frp.status = 'active'
			  AND frp.deleted_at IS NULL
			  AND frp.root_name = {op}.root_name
			  AND (
				({op}.full_path IS NOT NULL AND {op}.full_path != ''
					AND (frp.full_path = {op}.full_path
						 OR frp.full_path = CONCAT('/', {op}.full_path)))
				OR ({op}.full_path IS NULL OR {op}.full_path = ''
					AND frp.file_name = {op}.file_name
					AND {frp_fp} = {op_fp})
			  )
		))
	)`))
}

// SessionRepository 会话仓库
type SessionRepository struct {
	db *gorm.DB
}

// NewSessionRepository 创建会话仓库实例
func NewSessionRepository(db *gorm.DB) *SessionRepository {
	return &SessionRepository{db: db}
}

// Create 创建上传会话
func (r *SessionRepository) Create(session *models.UploadSession) error {
	return r.db.Create(session).Error
}

// GetByID 根据ID获取会话
func (r *SessionRepository) GetByID(id uint) (*models.UploadSession, error) {
	var session models.UploadSession
	err := r.db.First(&session, id).Error
	if err != nil {
		return nil, err
	}
	return &session, nil
}

// Update 更新会话
func (r *SessionRepository) Update(session *models.UploadSession) error {
	return r.db.Save(session).Error
}

// UpdateStatus 更新会话状态
func (r *SessionRepository) UpdateStatus(id uint, status models.UploadStatus) error {
	return r.db.Model(&models.UploadSession{}).Where("id = ?", id).Update("status", status).Error
}

// UpdateStatusBatch 批量更新会话状态（清理过期会话时替代逐条更新）。
func (r *SessionRepository) UpdateStatusBatch(ids []uint, status models.UploadStatus) error {
	if len(ids) == 0 {
		return nil
	}
	return r.db.Model(&models.UploadSession{}).Where("id IN ?", ids).Update("status", status).Error
}

// DeleteBatch 批量删除会话记录。
func (r *SessionRepository) DeleteBatch(ids []uint) error {
	if len(ids) == 0 {
		return nil
	}
	return r.db.Where("id IN ?", ids).Delete(&models.UploadSession{}).Error
}

// RefreshExpiredAt 刷新会话过期时间（有交互则延期24小时）
func (r *SessionRepository) RefreshExpiredAt(id uint) error {
	newExpiredAt := utils.Now().Add(24 * time.Hour)
	return r.db.Model(&models.UploadSession{}).Where("id = ?", id).Update("expired_at", newExpiredAt).Error
}

// Delete 删除会话
func (r *SessionRepository) Delete(id uint) error {
	return r.db.Delete(&models.UploadSession{}, id).Error
}

// ListByUser 根据用户ID查询上传会话（非临时/非私有，即公共上传）
func (r *SessionRepository) ListByUser(userID string, page, pageSize int) ([]models.UploadSession, int64, error) {
	var sessions []models.UploadSession
	query := r.db.Model(&models.UploadSession{}).
		Where("target_type = ? OR target_type = ?", models.TargetTypeRegular, "").
		Where("user_id = ?", userID)

	var total int64
	if err := query.Count(&total).Error; err != nil {
		return nil, 0, err
	}

	err := query.Order("created_at DESC").Offset((page - 1) * pageSize).Limit(pageSize).Find(&sessions).Error
	return sessions, total, err
}

// ListByUserAndType 根据用户ID和存储类型查询上传会话
func (r *SessionRepository) ListByUserAndType(userID string, targetType models.TargetType, page, pageSize int) ([]models.UploadSession, int64, error) {
	var sessions []models.UploadSession
	query := r.db.Model(&models.UploadSession{}).
		Where("target_type = ?", targetType).
		Where("user_id = ?", userID)

	var total int64
	if err := query.Count(&total).Error; err != nil {
		return nil, 0, err
	}

	err := query.Order("created_at DESC").Offset((page - 1) * pageSize).Limit(pageSize).Find(&sessions).Error
	return sessions, total, err
}

// ChunkRepository 分片仓库
type ChunkRepository struct {
	db *gorm.DB
}

// NewChunkRepository 创建分片仓库实例
func NewChunkRepository(db *gorm.DB) *ChunkRepository {
	return &ChunkRepository{db: db}
}

// Create 创建分片记录
func (r *ChunkRepository) Create(chunk *models.UploadedChunk) error {
	return r.db.Create(chunk).Error
}

// GetUploadedIndexes 获取已上传的分片索引
func (r *ChunkRepository) GetUploadedIndexes(sessionID uint) ([]int, error) {
	var chunks []models.UploadedChunk
	err := r.db.Where("session_id = ?", sessionID).Order("chunk_index ASC").Find(&chunks).Error
	if err != nil {
		return nil, err
	}
	indexes := make([]int, len(chunks))
	for i, c := range chunks {
		indexes[i] = c.ChunkIndex
	}
	return indexes, nil
}

// DeleteBySessionID 删除会话的所有分片记录
func (r *ChunkRepository) DeleteBySessionID(sessionID uint) error {
	return r.db.Where("session_id = ?", sessionID).Delete(&models.UploadedChunk{}).Error
}

// DeleteBySessionIDs 批量删除多个会话的分片记录。
func (r *ChunkRepository) DeleteBySessionIDs(sessionIDs []uint) error {
	if len(sessionIDs) == 0 {
		return nil
	}
	return r.db.Where("session_id IN ?", sessionIDs).Delete(&models.UploadedChunk{}).Error
}

// RecordRepository 上传记录仓库
type RecordRepository struct {
	db *gorm.DB
}

// NewRecordRepository 创建上传记录仓库实例
func NewRecordRepository(db *gorm.DB) *RecordRepository {
	return &RecordRepository{db: db}
}

// Create 创建上传记录
func (r *RecordRepository) Create(record *models.OperationRecord) error {
	return r.db.Create(record).Error
}

// CreateBatch 批量创建操作记录（单事务分片写入，降低高写流量下的逐条 insert 开销）
func (r *RecordRepository) CreateBatch(records []*models.OperationRecord) error {
	if len(records) == 0 {
		return nil
	}
	return r.db.CreateInBatches(records, 200).Error
}

// ResolvePublicFileID 按路径反查公共文件索引记录 ID（仅 active）。
// fullPath 允许带或不带前导斜杠，两种格式都能命中。
func (r *RecordRepository) ResolvePublicFileID(rootName, fullPath string) (uint, error) {
	if rootName == "" || fullPath == "" {
		return 0, nil
	}
	// 兼容历史记录 full_path 有无前缀两种写法
	var candidates []string
	if strings.HasPrefix(fullPath, "/") {
		candidates = []string{fullPath, strings.TrimPrefix(fullPath, "/")}
	} else {
		candidates = []string{fullPath, "/" + fullPath}
	}
	var ids []uint
	err := r.db.Model(&models.FileRecordPublic{}).
		Where("root_name = ? AND status = ? AND deleted_at IS NULL", rootName, models.FileStatusActive).
		Where("full_path IN ?", candidates).
		Order("id ASC").Limit(1).Pluck("id", &ids).Error
	if err != nil {
		return 0, err
	}
	if len(ids) == 0 {
		return 0, nil
	}
	return ids[0], nil
}

// UpdateFileRecordID 更新操作记录关联的文件索引记录 ID
func (r *RecordRepository) UpdateFileRecordID(recordID, fileRecordID uint) error {
	return r.db.Model(&models.OperationRecord{}).Where("id = ?", recordID).
		Update("file_record_id", fileRecordID).Error
}

// AttachCurrentPaths 将操作记录中的路径替换为对应文件索引记录的当前路径。
// 文件移动/重命名后 file_record_id 不变，据此可取得最新位置。
func (r *RecordRepository) AttachCurrentPaths(ctx context.Context, records []models.OperationRecord) []models.OperationRecord {
	if len(records) == 0 {
		return records
	}
	var ids []uint
	for i := range records {
		if records[i].FileRecordID > 0 {
			ids = append(ids, records[i].FileRecordID)
		}
	}
	if len(ids) == 0 {
		return records
	}
	var fres []models.FileRecordPublic
	if err := r.db.WithContext(ctx).Where("id IN ? AND status = ? AND deleted_at IS NULL", ids, models.FileStatusActive).
		Find(&fres).Error; err != nil {
		return records
	}
	byID := make(map[uint]models.FileRecordPublic, len(fres))
	for _, f := range fres {
		byID[f.ID] = f
	}
	for i := range records {
		f, ok := byID[records[i].FileRecordID]
		if !ok {
			continue
		}
		records[i].FileName = f.FileName
		records[i].FilePath = f.FilePath
		records[i].FullPath = f.FullPath
		records[i].RootName = f.RootName
		records[i].Notes = f.Notes
		if f.FileSize > 0 {
			records[i].FileSize = f.FileSize
		}
	}
	return records
}

// GetByID 根据ID获取记录
func (r *RecordRepository) GetByID(id uint) (*models.OperationRecord, error) {
	var record models.OperationRecord
	err := r.db.First(&record, id).Error
	if err != nil {
		return nil, err
	}
	return &record, nil
}

// ListByUserID 获取用户的所有记录
func (r *RecordRepository) ListByUserID(userID string, page, pageSize int) ([]models.OperationRecord, int64, error) {
	var records []models.OperationRecord
	var total int64

	query := r.db.Model(&models.OperationRecord{}).Where("user_id = ?", userID)
	query.Count(&total)

	offset := (page - 1) * pageSize
	err := query.Order("created_at DESC").Offset(offset).Limit(pageSize).Find(&records).Error
	return records, total, err
}

// ListByIP 获取IP的所有记录
func (r *RecordRepository) ListByIP(clientIP string, page, pageSize int) ([]models.OperationRecord, int64, error) {
	var records []models.OperationRecord
	var total int64

	query := r.db.Model(&models.OperationRecord{}).Where("client_ip = ?", clientIP)
	query.Count(&total)

	offset := (page - 1) * pageSize
	err := query.Order("created_at DESC").Offset(offset).Limit(pageSize).Find(&records).Error
	return records, total, err
}

// ListByUserIDOrIP 获取用户ID或IP相关的操作记录（个人操作记录）
// 同时按 user_id 与 client_ip 匹配：私有上传记录 UserID=用户UUID，
// 公开上传/下载记录仅带 ClientIP（UserID 为空），故需两者取并集。
// filter 中的空值/零值字段不参与过滤。
func (r *RecordRepository) ListByUserIDOrIP(userID, clientIP string, filter RecordFilter, page, pageSize int) ([]models.OperationRecord, int64, error) {
	var records []models.OperationRecord
	var total int64

	// 括号包裹 OR 条件，避免与后续 AND 条件产生优先级歧义
	query := r.db.Model(&models.OperationRecord{}).Where("(user_id = ? OR client_ip = ?)", userID, clientIP)
	if filter.Action != "" {
		query = query.Where("action = ?", filter.Action)
	}
	if filter.SourceType != "" {
		// 历史记录 source_type 可能为空值，按公共来源处理（与统计口径一致）
		if filter.SourceType == models.SourceTypePublic {
			query = query.Where("(source_type = ? OR source_type = '')", filter.SourceType)
		} else {
			query = query.Where("source_type = ?", filter.SourceType)
		}
	}
	if filter.Status != "" {
		query = query.Where("status = ?", filter.Status)
	}
	if filter.Keyword != "" {
		kw := "%" + filter.Keyword + "%"
		query = query.Where("(file_name LIKE ? OR file_path LIKE ? OR full_path LIKE ? OR search_query LIKE ?)", kw, kw, kw, kw)
	}
	if !filter.StartTime.IsZero() {
		query = query.Where("created_at >= ?", filter.StartTime)
	}
	if !filter.EndTime.IsZero() {
		query = query.Where("created_at <= ?", filter.EndTime)
	}
	query.Count(&total)

	offset := (page - 1) * pageSize
	err := query.Order("created_at DESC").Offset(offset).Limit(pageSize).Find(&records).Error
	return records, total, err
}

// ListRecent 获取最近的记录
func (r *RecordRepository) ListRecent(clientIP string, limit int) ([]models.OperationRecord, error) {
	var records []models.OperationRecord
	query := r.db.Where("client_ip = ?", clientIP)
	query = ApplyExistingFileFilter(query)
	err := query.Order("created_at DESC").Limit(limit).Find(&records).Error
	records = r.AttachCurrentPaths(context.Background(), records)
	return records, err
}

// ListRecentAll 获取最近的记录（不限IP，用于管理界面/首页轮播）
// action 参数可指定特定操作类型，如 "upload", "download", "search"，为空则返回所有类型；
// channel 为空表示不筛选渠道，"web" 等为精确匹配，"unknown" 匹配历史未回填渠道的存量记录。
func (r *RecordRepository) ListRecentAll(limit int, action, channel string) ([]models.OperationRecord, error) {
	var records []models.OperationRecord
	query := r.db.Model(&models.OperationRecord{})
	if action != "" {
		query = query.Where("action = ?", action)
	}
	if channel != "" {
		if channel == "unknown" {
			query = query.Where("(channel = '' OR channel IS NULL)")
		} else {
			query = query.Where("channel = ?", channel)
		}
	}
	query = ApplyExistingFileFilter(query)
	err := query.Order("created_at DESC").Limit(limit).Find(&records).Error
	records = r.AttachCurrentPaths(context.Background(), records)
	return records, err
}

// ListRecentAllPaginated 获取最近的记录（分页版，不限IP）
// 返回记录列表和总记录数
// 去重维度：已建立身份关联的记录（file_record_id > 0）按 file_id 分组，仅保留最后一次写入的记录，
// 即使移动/重命名后历史快照路径不同也不会重复；未关联的记录（历史数据/临时等）回退到
// 根目录+路径+文件名分组；search 记录按关键词分组。去重在 SQL 层完成，避免分页重复。
func (r *RecordRepository) ListRecentAllPaginated(page, pageSize int, action, channel string) ([]models.OperationRecord, int64, error) {
	offset := (page - 1) * pageSize

	// 分组键：search 记录不关联文件身份，按关键词去重（相同关键词只保留最新一次）；
	// 其他记录（upload/download）已关联的按 file_id，未关联的按路径快照。
	// 拼接统一用 CONCAT（三库通用）：不用 `||`（MySQL 按逻辑 OR 解析），
	// 也不用 CAST(... AS TEXT)（MySQL 不接受 TEXT，且 CONCAT 已隐式转字符串）。
	dedupGroupKey := `(CASE WHEN file_record_id > 0
		THEN CONCAT('f', file_record_id)
		ELSE CONCAT('p', COALESCE(root_name,''), COALESCE(file_path,''), COALESCE(file_name,''))
		END)`
	if action == "search" {
		dedupGroupKey = `COALESCE(search_query, '')`
	}

	// 查询条件（列表与计数共用）：使用 Model 以自动带上 deleted_at IS NULL，
	// 避免被软删除的记录既计入总数又取不到整行。
	applyFilters := func(q *gorm.DB) *gorm.DB {
		if action != "" {
			q = q.Where("action IN ?", ExpandRecordActions(action))
		}
		if channel != "" {
			// 渠道筛选：历史存量记录 channel 为空（未回填），按「未知渠道」单独筛选
			if channel == "unknown" {
				q = q.Where("(channel = '' OR channel IS NULL)")
			} else {
				q = q.Where("channel = ?", channel)
			}
		}
		if action == "delete" {
			// 管理端「最近删除」仅展示公共来源，私有/临时删除记录归个人操作记录页
			q = q.Where("(source_type = ? OR source_type = '')", models.SourceTypePublic)
		}
		return ApplyExistingFileFilter(q)
	}

	// 总数为去重后的不同文件数（GORM 的 Distinct().Count() 会被降级为 COUNT(*)，
	// 因此用子查询统计 DISTINCT 行数）
	distinctSub := applyFilters(r.db.Model(&models.OperationRecord{}).Select(dedupGroupKey))
	var total int64
	if err := r.db.Table("(?) AS d", distinctSub.Distinct()).Count(&total).Error; err != nil {
		return nil, 0, err
	}

	// 每组取一条记录：按分组键 GROUP BY 求每组最大 id，再回连主表取整行，
	// 不使用窗口函数（MySQL 5.7 不支持 ROW_NUMBER）。id 随写入递增，等价于保留最后一次写入。
	// 分组键是 CASE 表达式，GORM 的 Group() 会给标识符加引号，故用 Raw 列直接写入表达式。
	latestSub := applyFilters(r.db.Model(&models.OperationRecord{})).
		Select("MAX(id) AS __latest_id").
		Clauses(clause.GroupBy{Columns: []clause.Column{{Name: dedupGroupKey, Raw: true}}})

	opTable := models.OperationRecord{}.TableName()
	var records []models.OperationRecord
	err := r.db.Model(&models.OperationRecord{}).
		Select(opTable+".*").
		Joins("JOIN (?) AS latest ON latest.__latest_id = "+opTable+".id", latestSub).
		Order(opTable + ".created_at DESC, " + opTable + ".id DESC").
		Offset(offset).Limit(pageSize).
		Find(&records).Error
	records = r.AttachCurrentPaths(context.Background(), records)
	return records, total, err
}

// Delete 删除记录
func (r *RecordRepository) Delete(id uint) error {
	return r.db.Delete(&models.OperationRecord{}, id).Error
}

// GetAll 获取所有记录（用于统计）
func (r *RecordRepository) GetAll() ([]models.OperationRecord, error) {
	var records []models.OperationRecord
	err := r.db.Order("created_at DESC").Find(&records).Error
	return records, err
}

// GetRecent 获取最近的记录（不限IP）
func (r *RecordRepository) GetRecent(ctx context.Context, limit int) ([]models.OperationRecord, error) {
	var records []models.OperationRecord
	query := r.db.WithContext(ctx).Where("action IN ?", []string{"upload", "download"})
	query = ApplyExistingFileFilter(query)
	err := query.Order("created_at DESC").Limit(limit).Find(&records).Error
	records = r.AttachCurrentPaths(ctx, records)
	return records, err
}

// GetRecentSearches 获取最近的搜索记录（仅 web 渠道：面向 Web「最近」页，不混入 FTP/WebDAV/OpenAPI）
func (r *RecordRepository) GetRecentSearches(ctx context.Context, limit int) ([]models.OperationRecord, error) {
	var records []models.OperationRecord
	err := r.db.WithContext(ctx).
		Where("action = ? AND channel = ? AND search_query IS NOT NULL AND search_query != ''", "search", models.ChannelWeb).
		Order("created_at DESC").Limit(limit).Find(&records).Error
	return records, err
}

// downloadRecordActions 下载类记录的操作类型集合。
// 公开下载（download）与按哈希下载（download-by-hash）在统计口径上同属"下载"，
// 删除/清空/列表都必须按同一集合处理；否则"清空下载记录"会残留哈希下载记录，
// 对应文件的下载次数也就无法回退到 0。
var downloadRecordActions = []string{"download", "download-by-hash"}

// ExpandRecordActions 把界面/接口上的记录类型展开为实际落库的 action 集合。
// 目前仅 "download" 需要展开（含 download-by-hash），其余类型原样返回。
func ExpandRecordActions(action string) []string {
	if action == "download" {
		return downloadRecordActions
	}
	return []string{action}
}

// DeleteByIDAndAction 按 ID 且限定操作类型删除单条操作记录
// 返回删除的记录数（0 表示记录不存在或类型不匹配）
func (r *RecordRepository) DeleteByIDAndAction(id uint, action string) (int64, error) {
	result := r.db.Where("id = ? AND action IN ?", id, ExpandRecordActions(action)).
		Delete(&models.OperationRecord{})
	return result.RowsAffected, result.Error
}

// CollectRecountTargets 收集即将被删除的记录所影响的计数重算目标，必须在删除之前调用
// （记录删除后无法再反查）。paths 为公共文件完整路径集合，用于重算 file_records_public.download_count；
// tempIDs 为临时文件 ID 集合，用于重算 temp_files.download_count。
// action 先经 ExpandRecordActions 展开（"download" 含 download-by-hash）；
// id > 0 时只收集该条记录，否则收集该类型命中的全部记录。仅收集未软删除的记录。
// 只有下载类记录会影响计数，其余类型（upload/search/preview）直接返回空。
func (r *RecordRepository) CollectRecountTargets(action string, id uint) (paths []string, tempIDs []uint, err error) {
	if !isDownloadAction(action) {
		return nil, nil, nil
	}

	where := "deleted_at IS NULL AND action IN (?)"
	args := []interface{}{ExpandRecordActions(action)}
	if id > 0 {
		where += " AND id = ?"
		args = append(args, id)
	}

	// dl_event=1 即公开下载事件（含 source_type 判定），据此排除临时/私有下载的路径，
	// 避免把 /temp/<code> 之类的路径带进公共文件重算。
	// 表名取自模型 TableName()，避免硬编码；条件已参数化（IN ? 由 GORM 展开为占位符列表）。
	opTable := models.OperationRecord{}.TableName()
	pathArgs := append(append([]interface{}{}, args...), 1)
	if err = r.db.Raw("SELECT DISTINCT full_path FROM "+opTable+" WHERE "+where+" AND dl_event = ?", pathArgs...).
		Scan(&paths).Error; err != nil {
		return nil, nil, err
	}

	tempArgs := append(append([]interface{}{}, args...), models.SourceTypeTemp)
	if err = r.db.Raw("SELECT DISTINCT source_id FROM "+opTable+" WHERE "+where+
		" AND source_type = ? AND source_id > 0", tempArgs...).Scan(&tempIDs).Error; err != nil {
		return nil, nil, err
	}
	return paths, tempIDs, nil
}

// isDownloadAction 判断记录类型是否属于"下载"（download 与 download-by-hash 同属下载）。
func isDownloadAction(action string) bool {
	return action == "download" || action == "download-by-hash"
}

// DeleteByFile 文件/目录删除时级联清理对应的上传/下载操作记录。
// rootName: 根目录名；relPath: 相对路径（以 / 开头）；isDir: 是否为目录；
// recordIDs: 被删除的索引记录 ID（覆盖移动/重命名后保留旧路径快照的记录）。
func (r *RecordRepository) DeleteByFile(rootName, relPath string, isDir bool, recordIDs []uint) (int64, error) {
	q := r.db.Model(&models.OperationRecord{}).
		Where("action IN ?", []string{"upload", "download", "download-by-hash"})
	if isDir {
		prefix := "/" + rootName + "/" + strings.Trim(relPath, "/") + "/"
		if len(recordIDs) > 0 {
			q = q.Where(r.db.Where("file_record_id IN ?", recordIDs).
				Or(r.db.Where("file_record_id = 0 AND root_name = ? AND full_path LIKE ?", rootName, prefix)))
		} else {
			q = q.Where("root_name = ? AND full_path LIKE ?", rootName, prefix)
		}
	} else {
		full := "/" + rootName + "/" + strings.TrimPrefix(relPath, "/")
		if len(recordIDs) > 0 {
			q = q.Where(r.db.Where("file_record_id IN ?", recordIDs).
				Or(r.db.Where("file_record_id = 0 AND root_name = ? AND full_path = ?", rootName, full)))
		} else {
			q = q.Where("root_name = ? AND full_path = ?", rootName, full)
		}
	}
	result := q.Delete(&models.OperationRecord{})
	return result.RowsAffected, result.Error
}

// DeleteByAction 删除指定操作类型的所有记录
// action 有效值: "search", "upload", "download", "preview"；先经 ExpandRecordActions 展开
// （"download" 含 download-by-hash），与列表、计数重算保持同一口径。
// 返回删除的记录数
func (r *RecordRepository) DeleteByAction(action string) (int64, error) {
	result := r.db.Where("action IN ?", ExpandRecordActions(action)).Delete(&models.OperationRecord{})
	return result.RowsAffected, result.Error
}
