package services

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"gorm.io/gorm"

	"fuzhan/internal/appconfig"
	"fuzhan/internal/models"
	"fuzhan/internal/search"
	"fuzhan/internal/utils"
)

// fileNameSearcher 文件名召回能力（*search.SearchIndex 实现；测试可注入桩）。
type fileNameSearcher interface {
	SearchFileIDs(ctx context.Context, keywords []string, limit int) ([]uint, error)
}

// SearchService 搜索服务（基于数据库索引表 + 文件名检索索引）
type SearchService struct {
	db *gorm.DB
	// index 文件名检索索引（Bluge）。未开启 index.segmenter 时为 nil，
	// 此时搜索退回数据库 LIKE 全量匹配。
	index fileNameSearcher

	// hashMu 保护 hashCache。加载期间持锁，使并发未命中只触发一次全量查询。
	hashMu    sync.Mutex
	hashCache map[string]*hashMapCacheEntry
}

// hashMapCacheTTL 哈希映射缓存的最长有效期：水位不变时也最多沿用 60s，
// 用于覆盖不改变 last_synced_at 的变更（如哈希回填）。
const hashMapCacheTTL = 60 * time.Second

// hashMapCacheEntry 单个根目录的哈希映射缓存。
type hashMapCacheEntry struct {
	updatedAt time.Time
	watermark string
	data      map[string]string
}

// NewSearchService 创建搜索服务实例
func NewSearchService(db *gorm.DB) *SearchService {
	return &SearchService{db: db}
}

// SetSearchIndex 注入文件名检索索引；传 nil 表示关闭索引召回（搜索退回数据库 LIKE）。
func (s *SearchService) SetSearchIndex(idx *search.SearchIndex) {
	if idx == nil {
		s.index = nil
		return
	}
	s.index = idx
}

// GetPublicFileIDByPath 按路径反查公共文件索引记录 ID（active），用于下载记录
// 建立与文件的身份关联（file_record_id），移动/重命名后依然有效。
func (s *SearchService) GetPublicFileIDByPath(rootName, fullPath string) (uint, error) {
	if s.db == nil || rootName == "" || fullPath == "" {
		return 0, nil
	}
	var candidates []string
	if strings.HasPrefix(fullPath, "/") {
		candidates = []string{fullPath, strings.TrimPrefix(fullPath, "/")}
	} else {
		candidates = []string{fullPath, "/" + fullPath}
	}
	var ids []uint
	err := s.db.Model(&models.FileRecordPublic{}).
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

// SearchFiles 同步搜索文件，一次性返回所有结果（不再使用 SSE 流式）。
// 支持使用空格分隔多个关键词（AND 逻辑），最后一个关键词可使用 .xxx 指定扩展名。
func (s *SearchService) SearchFiles(query string, rootDirs []appconfig.DirectoryConfig, timeout time.Duration) ([]appconfig.FileInfo, error) {
	if query == "" {
		return nil, nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	// 获取 rootNames
	rootNameSet := make(map[string]string, len(rootDirs))
	for _, dir := range rootDirs {
		name := dir.Path
		if idx := strings.LastIndexAny(name, "/\\"); idx >= 0 {
			name = name[idx+1:]
		}
		rootNameSet[name] = dir.Path
	}

	// 多关键词 AND 搜索，空格分隔
	keywords := strings.Fields(query)
	if len(keywords) == 0 {
		return nil, nil
	}

	// 提取扩展名过滤条件（最后一个关键词以 . 开头或包含 .）
	var extFilter string
	lastIdx := len(keywords) - 1
	lastKw := keywords[lastIdx]
	if strings.HasPrefix(lastKw, ".") {
		// 纯扩展名过滤，如 ".pdf"
		extFilter = strings.ToLower(lastKw[1:])
		keywords = keywords[:lastIdx]
	} else if strings.Contains(lastKw, ".") {
		// 关键词包含扩展名，如 "file.txt"
		parts := strings.SplitN(lastKw, ".", 2)
		keywords[lastIdx] = parts[0]
		extFilter = strings.ToLower(parts[1])
	}

	utils.Info("开始文件搜索",
		utils.String("query", query),
		utils.Int("keywords", len(keywords)),
		utils.Int("roots", len(rootNameSet)),
		utils.String("extFilter", extFilter))

	startTime := utils.Now()
	const maxResults = 1000

	// 合并所有根目录为单次查询，避免为每个 root 各自深分页反复全表扫描（原实现
	// 多 goroutine + OFFSET 在 SQLite 下单写锁下反而加剧锁竞争）。
	roots := make([]string, 0, len(rootNameSet))
	for rn := range rootNameSet {
		roots = append(roots, rn)
	}

	// baseQuery 携带所有两路召回共用的过滤条件（活跃、根目录、扩展名）。
	baseQuery := func() *gorm.DB {
		tx := s.db.WithContext(ctx).Model(&models.FileRecordPublic{}).
			Where("status = 'active'")
		if len(roots) > 0 {
			tx = tx.Where("root_name IN ?", roots)
		}
		if extFilter != "" {
			tx = tx.Where("file_name LIKE ?", "%."+extFilter)
		}
		return tx
	}

	var merged []models.FileRecordPublic
	seen := make(map[uint]struct{}, maxResults)

	if s.index == nil {
		// 检索索引未开启：保持原「文件名 + 备注」单次 LIKE 查询作为兜底。
		tx := baseQuery()
		for _, kw := range keywords {
			tx = tx.Where("(file_name LIKE ? OR notes LIKE ?)", "%"+kw+"%", "%"+kw+"%")
		}
		if err := tx.Order("id DESC").Limit(maxResults).Find(&merged).Error; err != nil {
			utils.Warn("数据库搜索查询失败", utils.Err(err))
			return nil, fmt.Errorf("数据库搜索查询失败: %w", err)
		}
		for _, r := range merged {
			seen[r.ID] = struct{}{}
		}
	} else {
		// 文件名召回：检索索引按相关度返回 ID，再回查数据库补齐展示字段并应用过滤条件。
		nameIDs, idxErr := s.index.SearchFileIDs(ctx, keywords, maxResults)
		if idxErr != nil {
			utils.Warn("检索索引查询失败，文件名结果缺失", utils.Err(idxErr))
		}
		if len(nameIDs) > 0 {
			var fetched []models.FileRecordPublic
			if err := baseQuery().Where("id IN ?", nameIDs).Find(&fetched).Error; err != nil {
				utils.Warn("按检索结果回查索引记录失败", utils.Err(err))
			} else {
				byID := make(map[uint]models.FileRecordPublic, len(fetched))
				for _, rec := range fetched {
					byID[rec.ID] = rec
				}
				// 保持 Bluge 的相关度顺序，丢弃已删除/换根/扩展名不符的记录
				for _, id := range nameIDs {
					rec, ok := byID[id]
					if !ok {
						continue
					}
					if _, dup := seen[id]; dup {
						continue
					}
					seen[id] = struct{}{}
					merged = append(merged, rec)
				}
			}
		}

		// 备注召回：只查 notes（文件名已由检索索引负责），按路径升序追加去重。
		tx := baseQuery()
		for _, kw := range keywords {
			tx = tx.Where("notes LIKE ?", "%"+kw+"%")
		}
		var noteRecords []models.FileRecordPublic
		if err := tx.Order("id DESC").Limit(maxResults).Find(&noteRecords).Error; err != nil {
			utils.Warn("备注搜索查询失败", utils.Err(err))
		} else {
			sort.Slice(noteRecords, func(i, j int) bool {
				return noteRecords[i].FullPath < noteRecords[j].FullPath
			})
			for _, rec := range noteRecords {
				if len(merged) >= maxResults {
					break
				}
				if _, dup := seen[rec.ID]; dup {
					continue
				}
				seen[rec.ID] = struct{}{}
				merged = append(merged, rec)
			}
		}
	}

	// 依赖条数：单次批量聚合，失败不影响搜索结果返回
	ids := make([]uint, 0, len(merged))
	for _, record := range merged {
		ids = append(ids, record.ID)
	}
	depCounts, err := s.LoadDependencyCounts(ids)
	if err != nil {
		utils.Warn("统计搜索结果依赖数量失败", utils.Err(err))
	}

	results := make([]appconfig.FileInfo, 0, len(merged))
	for _, record := range merged {
		fileType := "file"
		if record.IsDir {
			fileType = "directory"
		}
		results = append(results, appconfig.FileInfo{
			Name:            record.FileName,
			Type:            fileType,
			Path:            record.FullPath,
			ModifiedTime:    record.ModTime.Format("2006-01-02T15:04:05"),
			Size:            record.FileSize,
			RootName:        record.RootName,
			Xxh3Hash:        record.Xxh3Hash,
			Notes:           record.Notes,
			DownloadCount:   record.DownloadCount,
			RecordID:        record.ID,
			DependencyCount: depCounts[record.ID],
		})
	}

	utils.Info("文件搜索完成",
		utils.String("query", query),
		utils.Bool("bluge", s.index != nil),
		utils.Int("results", len(results)),
		utils.String("duration", time.Since(startTime).String()))

	return results, nil
}

// Close 关闭搜索服务（释放资源）
func (s *SearchService) Close() error {
	return nil
}

// depCountBatchSize 依赖计数按 ID 分块的大小。
// 规避 SQLite 等方言的占位符数量上限（老版本 999），同时避免生成过长的 SQL。
const depCountBatchSize = 500

// LoadDependencyCounts 批量统计一组文件记录的依赖条数（上游 + 下游）。
//
// 口径与依赖树一致：只要对端记录存在且未被软删除就计入，不看 status
// （依赖树仅判断 TargetFile/SourceFile 是否为 nil，status=deleted 但记录仍在的照常展示）。
// 传入空列表时直接返回空映射，不产生查询。
func (s *SearchService) LoadDependencyCounts(ids []uint) (map[uint]int64, error) {
	if s.db == nil || len(ids) == 0 {
		return map[uint]int64{}, nil
	}

	type countRow struct {
		ID  uint
		Cnt int64
	}

	counts := make(map[uint]int64, len(ids))
	for start := 0; start < len(ids); start += depCountBatchSize {
		end := start + depCountBatchSize
		if end > len(ids) {
			end = len(ids)
		}
		batch := ids[start:end]

		// 上游：该文件依赖了谁
		var upstream []countRow
		if err := s.db.Model(&models.FileDependency{}).
			Select("file_record_id AS id, COUNT(*) AS cnt").
			Where("file_record_id IN ?", batch).
			Where("EXISTS (?)", s.db.Model(&models.FileRecordPublic{}).
				Select("1").
				Where("file_records_public.id = file_dependencies.depends_on_id")).
			Group("file_record_id").
			Scan(&upstream).Error; err != nil {
			return nil, err
		}

		// 下游：谁依赖了该文件
		var downstream []countRow
		if err := s.db.Model(&models.FileDependency{}).
			Select("depends_on_id AS id, COUNT(*) AS cnt").
			Where("depends_on_id IN ?", batch).
			Where("EXISTS (?)", s.db.Model(&models.FileRecordPublic{}).
				Select("1").
				Where("file_records_public.id = file_dependencies.file_record_id")).
			Group("depends_on_id").
			Scan(&downstream).Error; err != nil {
			return nil, err
		}

		for _, row := range upstream {
			counts[row.ID] += row.Cnt
		}
		for _, row := range downstream {
			counts[row.ID] += row.Cnt
		}
	}

	return counts, nil
}

// GetFileHashByPath 根据文件路径查询 xxh3 哈希值
func (s *SearchService) GetFileHashByPath(fullPath string) (string, error) {
	var record models.FileRecordPublic
	err := s.db.Model(&models.FileRecordPublic{}).
		Where("full_path = ? AND status = 'active'", fullPath).
		Select("xxh3_hash").
		First(&record).Error
	if err != nil {
		return "", err
	}
	return record.Xxh3Hash, nil
}

// LoadHashMap 加载指定根目录下所有文件的 xxh3 哈希映射（fullPath -> hash）。
//
// 进程内按 root_name 缓存：水位（MAX(last_synced_at)）变化立即重载；水位不变时
// 最多沿用 hashMapCacheTTL（60s），覆盖哈希回填、删除等不改变水位的变更。
// 返回的 map 由缓存持有，调用方只读，不得修改。
func (s *SearchService) LoadHashMap(rootName string) (map[string]string, error) {
	if s.db == nil || rootName == "" {
		return map[string]string{}, nil
	}

	s.hashMu.Lock()
	defer s.hashMu.Unlock()

	watermark, err := s.loadHashMapWatermark(rootName)
	if err != nil {
		// 水位查询失败不阻断主流程：退化为每次都全量加载
		utils.Warn("查询哈希映射水位失败", utils.String("root", rootName), utils.Err(err))
		return s.queryHashMap(rootName)
	}
	if entry := s.hashCache[rootName]; entry != nil &&
		entry.watermark == watermark && utils.Now().Sub(entry.updatedAt) < hashMapCacheTTL {
		return entry.data, nil
	}

	data, err := s.queryHashMap(rootName)
	if err != nil {
		return nil, err
	}
	if s.hashCache == nil {
		s.hashCache = make(map[string]*hashMapCacheEntry)
	}
	s.hashCache[rootName] = &hashMapCacheEntry{
		updatedAt: utils.Now(),
		watermark: watermark,
		data:      data,
	}
	return data, nil
}

// loadHashMapWatermark 返回根目录下活跃记录的最大同步时间（无记录时为空串）。
// 该值随新增/变更文件推进，用作哈希映射缓存的水位。
// 以字符串形式接收：各驱动的日期时间值统一由 sql 包渲染，避免跨库解析差异。
func (s *SearchService) loadHashMapWatermark(rootName string) (string, error) {
	var watermark sql.NullString
	row := s.db.Model(&models.FileRecordPublic{}).
		Select("MAX(last_synced_at)").
		Where("root_name = ? AND status = ?", rootName, models.FileStatusActive).
		Row()
	if err := row.Scan(&watermark); err != nil {
		return "", err
	}
	return watermark.String, nil
}

// queryHashMap 从数据库全量读取根目录下的路径 → 哈希映射。
func (s *SearchService) queryHashMap(rootName string) (map[string]string, error) {
	var records []struct {
		FullPath string
		Xxh3Hash string
	}
	err := s.db.Model(&models.FileRecordPublic{}).
		Where("root_name = ? AND status = 'active' AND xxh3_hash != ''", rootName).
		Select("full_path, xxh3_hash").
		Find(&records).Error
	if err != nil {
		return nil, err
	}
	hashMap := make(map[string]string, len(records))
	for _, r := range records {
		hashMap[filepath.ToSlash(r.FullPath)] = r.Xxh3Hash
	}
	return hashMap, nil
}

// LoadDirectoryNotes 返回指定根目录下、某子目录的直接子项的备注映射。
// prefix 为根内相对路径（不含前导斜杠），空表示根级；返回的键为归一化的
// URL 相对路径（"/"+file_path，file_path 根级可能不带前导 /）。
func (s *SearchService) LoadDirectoryNotes(rootName, prefix string) map[string]string {
	if s.db == nil || rootName == "" {
		return nil
	}
	tx := s.db.Model(&models.FileRecordPublic{}).
		Where("root_name = ? AND status = ?", rootName, models.FileStatusActive)
	if prefix == "" {
		// 根级：文件路径不含额外 "/"（只有前导 / 或没有）
		tx = tx.Where("file_path NOT LIKE ?", "/%/%")
	} else {
		cleanPrefix := strings.TrimRight(prefix, "/")
		tx = tx.Where("file_path LIKE ? AND file_path NOT LIKE ?",
			"/"+cleanPrefix+"/%", "/"+cleanPrefix+"/%/%")
	}
	var rows []struct {
		FilePath string
		Notes    string
	}
	if err := tx.Select("file_path, notes").Find(&rows).Error; err != nil {
		utils.Warn("加载目录备注失败", utils.String("root", rootName), utils.Err(err))
		return nil
	}
	m := make(map[string]string, len(rows))
	for _, r := range rows {
		key := "/" + strings.TrimLeft(r.FilePath, "/")
		m[key] = r.Notes
	}
	return m
}

// FindFilePathByHash 根据 xxh3 哈希值查找文件路径
func (s *SearchService) FindFilePathByHash(hash string) (string, string, error) {
	var record models.FileRecordPublic
	err := s.db.Model(&models.FileRecordPublic{}).
		Where("xxh3_hash = ? AND status = 'active' AND is_dir = ?", hash, false).
		Select("full_path, root_name").
		First(&record).Error
	if err != nil {
		return "", "", err
	}
	return record.FullPath, record.RootName, nil
}

// Validate 验证搜索服务配置
func (s *SearchService) Validate() error {
	if s.db == nil {
		return fmt.Errorf("search service: database is nil")
	}
	return nil
}
