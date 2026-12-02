package services

import (
	"context"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"fuzhan/internal/appconfig"
	"fuzhan/internal/models"
	"fuzhan/internal/repositories"
	"fuzhan/internal/utils"
	"gorm.io/gorm"
)

// StorageStats 存储统计
type StorageStats struct {
	TotalSpace int64         `json:"total_space"`
	UsedSpace  int64         `json:"used_space"`
	FreeSpace  int64         `json:"free_space"`
	Roots      []RootStorage `json:"roots"`
	Temp       TempUsage     `json:"temp"`
	Private    PrivateUsage  `json:"private"`
	// Stale 为 true 表示本次返回的是上一次缓存结果（已过期，后台正在刷新），
	// 调用方可用于提示"数据可能略有延迟"。
	Stale bool `json:"stale,omitempty"`
}

// RootStorage 根目录存储
type RootStorage struct {
	Name  string `json:"name"`
	Path  string `json:"path"`
	Total int64  `json:"total"`
	Quota int64  `json:"quota"`
	Used  int64  `json:"used"`
	Free  int64  `json:"free"`
}

// TempUsage 临时文件使用量
type TempUsage struct {
	QuotaPerIP int64            `json:"quota_per_ip"`
	UsedByIP   map[string]int64 `json:"used_by_ip"`
}

// PrivateUsage 私有存储使用量
type PrivateUsage struct {
	UsedByUser map[string]int64 `json:"used_by_user"`
}

// AccessStats 访问统计
type AccessStats struct {
	TotalRequests int64 `json:"total_requests"`
	ActiveUsers   int64 `json:"active_users"`
	OnlineIPs     int64 `json:"online_ips"`
}

// accessStatsTTL 访问统计缓存有效期：看板按分钟轮询，60s 内复用同一份结果，
// 避免每次轮询都对 operation_records 做一次全表 Count + 两次 COUNT(DISTINCT)。
const accessStatsTTL = 60 * time.Second

// KeywordStat 关键词统计
type KeywordStat struct {
	Word  string `json:"word"`
	Count int    `json:"count"`
}

// RecentKeyword 最近关键词
type RecentKeyword struct {
	Word string    `json:"word"`
	Time time.Time `json:"time"`
}

// Rankings 排行榜
type Rankings struct {
	RecentUploads   []FileRank `json:"recent_uploads"`
	RecentDownloads []FileRank `json:"recent_downloads"`
}

// FileRank 文件排行
type FileRank struct {
	Filename string    `json:"filename"`
	Time     time.Time `json:"time,omitempty"`
	Count    int       `json:"count,omitempty"`
}

// HotDownloadStat 热门下载统计
type HotDownloadStat struct {
	FileName   string    `json:"file_name"`
	FilePath   string    `json:"path"`
	FullPath   string    `json:"full_path"`
	RootName   string    `json:"root_name"`
	FileSize   int64     `json:"file_size"`
	UploadTime time.Time `json:"upload_time"`
	Count      int       `json:"count"`
	Notes      string    `json:"notes"`
}

// HotDownloadResult 热门下载结果
type HotDownloadResult struct {
	Records  []HotDownloadStat `json:"records"`
	Total    int               `json:"total"`
	Page     int               `json:"page"`
	PageSize int               `json:"page_size"`
}

// MonitorService 监控服务
type MonitorService struct {
	recordRepo repositories.AuditStore
	db         *gorm.DB

	// 存储统计缓存：GetStorageStats 会对全部根目录做整盘 filepath.Walk。
	// 采用「5 分钟 TTL + 过期后先返回旧值并异步刷新」的策略，避免管理面板刷新时请求阻塞在磁盘遍历上。
	storageMu         sync.Mutex
	storageCache      *StorageStats
	storageAt         time.Time
	storageTTL        time.Duration
	storageRefreshing bool

	// 访问统计缓存：{at, total, users, ips} 三值合并为一条 60s TTL 记录。
	// 刷新在同一把锁内完成，避免并发轮询叠加多次全表 Count。
	accessMu  sync.Mutex
	accessVal *AccessStats
	accessAt  time.Time
}

// NewMonitorService 创建监控服务
func NewMonitorService(recordRepo repositories.AuditStore, db *gorm.DB) *MonitorService {
	return &MonitorService{
		recordRepo: recordRepo,
		db:         db,
		storageTTL: 5 * time.Minute,
	}
}

// GetHotDownloads 获取热门下载文件（仅 web 渠道口径）
//
// 直接读取索引表冗余列 file_records_public.download_count_web，与 operation_records 的规模解耦：
// 该列由下载入口在每次「web 渠道新下载」时递增（公开来源、成功、非断点续传/分段延续），
// 与行为分析的 dl_counted=1 且 channel=web 的计数口径一致，因此榜单不再需要按记录做两遍全量聚合，
// 也不会被 FTP/WebDAV/OpenAPI 渠道的下载量影响。
// 仅返回活跃、非目录且 web 下载次数 > 0 的文件；历史无关联记录（file_record_id=0）不再计入，
// 榜单只反映已建立索引身份的文件（口径变更见上游方案 §9 实施记录）。
// 排序按 download_count_web 降序、id 升序，保证分页稳定（不重复、不漏项）。
func (s *MonitorService) GetHotDownloads(ctx context.Context, page, pageSize int) (*HotDownloadResult, error) {
	base := func() *gorm.DB {
		return s.db.WithContext(ctx).Model(&models.FileRecordPublic{}).
			Where("status = ? AND is_dir = ? AND download_count_web > 0", models.FileStatusActive, false)
	}

	var total int64
	if err := base().Count(&total).Error; err != nil {
		return nil, err
	}

	var records []models.FileRecordPublic
	offset := (page - 1) * pageSize
	if err := base().
		Order("download_count_web DESC").
		Order("id ASC").
		Limit(pageSize).Offset(offset).
		Find(&records).Error; err != nil {
		return nil, err
	}

	result := make([]HotDownloadStat, 0, len(records))
	for _, rec := range records {
		result = append(result, hotStatFromRecord(rec, int(rec.DownloadCountWeb)))
	}
	return &HotDownloadResult{Records: result, Total: int(total), Page: page, PageSize: pageSize}, nil
}

// hotStatFromRecord 用索引表（当前权威路径/名称/备注/上传时间）覆盖统计行。
func hotStatFromRecord(rec models.FileRecordPublic, count int) HotDownloadStat {
	return HotDownloadStat{
		FileName:   rec.FileName,
		FilePath:   rec.FilePath,
		FullPath:   rec.FullPath,
		RootName:   rec.RootName,
		FileSize:   rec.FileSize,
		UploadTime: rec.CreatedAt,
		Count:      count,
		Notes:      rec.Notes,
	}
}

// GetStorageStats 获取存储统计。
// 缓存命中直接返回；缓存过期时先返回旧值（stale=true）并触发一次后台刷新，
// 请求路径不再同步等待整盘 Walk；仅冷启动（无任何缓存）时才同步计算一次。
func (s *MonitorService) GetStorageStats(ctx context.Context) (*StorageStats, error) {
	s.storageMu.Lock()
	if s.storageCache != nil && time.Since(s.storageAt) < s.storageTTL {
		stats := s.storageCache
		s.storageMu.Unlock()
		return stats, nil
	}
	if s.storageCache != nil {
		stale := *s.storageCache
		stale.Stale = true
		if !s.storageRefreshing {
			s.storageRefreshing = true
			go func() {
				// 后台刷新不复用请求 ctx：请求返回后 ctx 会被取消，统计需要独立完成
				fresh := s.computeStorageStats(context.Background())
				s.storageMu.Lock()
				s.storageRefreshing = false
				s.storageCache = fresh
				s.storageAt = utils.Now()
				s.storageMu.Unlock()
			}()
		}
		s.storageMu.Unlock()
		return &stale, nil
	}
	s.storageMu.Unlock()

	fresh := s.computeStorageStats(ctx)
	s.storageMu.Lock()
	s.storageCache = fresh
	s.storageAt = utils.Now()
	s.storageMu.Unlock()
	return fresh, nil
}

// computeStorageStats 执行一次完整存储统计（磁盘 Walk + 临时/私有用量）。
// 每次都构造全新的 map/slice，调用方可安全返回旧缓存值而不受刷新影响。
func (s *MonitorService) computeStorageStats(ctx context.Context) *StorageStats {
	stats := &StorageStats{
		Roots:   []RootStorage{},
		Temp:    TempUsage{UsedByIP: make(map[string]int64)},
		Private: PrivateUsage{UsedByUser: make(map[string]int64)},
	}

	var mu sync.Mutex
	var wg sync.WaitGroup

	type rootInfo struct {
		name      string
		path      string
		quota     int64
		used      int64
		diskTotal int64
	}

	rootCh := make(chan rootInfo, len(appconfig.GlobalConfig.Storage.Public.RootDirs))

	for _, rootDirConfig := range appconfig.GlobalConfig.Storage.Public.RootDirs {
		wg.Add(1)
		go func(rootPath string, quota int64) {
			defer wg.Done()

			walkCtx, walkCancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer walkCancel()

			var used int64
			filepath.Walk(rootPath, func(path string, info os.FileInfo, err error) error {
				select {
				case <-walkCtx.Done():
					return walkCtx.Err()
				default:
				}
				if err != nil {
					utils.Warn("遍历目录时出错", utils.String("path", path), utils.Err(err))
					return nil
				}
				if !info.IsDir() {
					used += info.Size()
				}
				return nil
			})

			diskTotal, _, _ := GetDiskSpace(rootPath)

			dirName := ""
			for name, path := range appconfig.RootNames {
				if path == rootPath {
					dirName = name
					break
				}
			}
			if dirName == "" {
				dirName = filepath.Base(rootPath)
			}

			rootCh <- rootInfo{
				name:      dirName,
				path:      rootPath,
				quota:     quota,
				used:      used,
				diskTotal: diskTotal,
			}
		}(rootDirConfig.Path, rootDirConfig.Quota)
	}

	wg.Add(1)
	go func() {
		defer wg.Done()
		if appconfig.GlobalConfig.Storage.Temp.Enabled {
			type usageByIP struct {
				ClientIP string
				Total    int64
			}
			var results []usageByIP
			s.db.WithContext(ctx).Model(&models.TempFile{}).
				Select("client_ip, COALESCE(SUM(file_size), 0) AS total").
				Group("client_ip").
				Scan(&results)
			mu.Lock()
			for _, r := range results {
				if r.ClientIP != "" {
					stats.Temp.UsedByIP[r.ClientIP] = r.Total
				}
			}
			mu.Unlock()
		}
	}()

	wg.Add(1)
	go func() {
		defer wg.Done()
		if !appconfig.GlobalConfig.Storage.Private.Enabled || appconfig.GlobalConfig.Storage.Private.Path == "" {
			return
		}
		usersDir := filepath.Join(appconfig.GlobalConfig.Storage.Private.Path, "users")
		userEntries, err := os.ReadDir(usersDir)
		if err != nil {
			return
		}
		// 私有用户目录可能很多：限制并发 4 个并列 Walk，并整体绑定 30s 超时，
		// 避免慢盘/网络盘把统计拖成分钟级长尾。
		walkCtx, walkCancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer walkCancel()
		sem := make(chan struct{}, 4)
		var userWg sync.WaitGroup
	walkLoop:
		for _, userEntry := range userEntries {
			if !userEntry.IsDir() {
				continue
			}
			userID := userEntry.Name()
			userDir := filepath.Join(usersDir, userID)
			select {
			case sem <- struct{}{}:
			case <-walkCtx.Done():
				break walkLoop
			}
			userWg.Add(1)
			go func(userID, userDir string) {
				defer userWg.Done()
				defer func() { <-sem }()
				var used int64
				_ = filepath.Walk(userDir, func(path string, info os.FileInfo, err error) error {
					if walkCtx.Err() != nil {
						return walkCtx.Err()
					}
					if err == nil && info != nil && !info.IsDir() {
						used += info.Size()
					}
					return nil
				})
				if used > 0 {
					mu.Lock()
					stats.Private.UsedByUser[userID] += used
					mu.Unlock()
				}
			}(userID, userDir)
		}
		userWg.Wait()
	}()

	wg.Wait()
	close(rootCh)

	for info := range rootCh {
		free := info.diskTotal - info.used
		if info.quota > 0 && info.diskTotal > 0 {
			free = info.quota - info.used
			if free < 0 {
				free = 0
			}
		}

		stats.Roots = append(stats.Roots, RootStorage{
			Name:  info.name,
			Path:  info.path,
			Total: info.diskTotal,
			Quota: info.quota,
			Used:  info.used,
			Free:  free,
		})

		stats.UsedSpace += info.used
		stats.TotalSpace += info.diskTotal
	}

	if appconfig.GlobalConfig.Storage.Temp.Quota.PerIP != "" {
		stats.Temp.QuotaPerIP, _ = appconfig.ParseQuotaString(appconfig.GlobalConfig.Storage.Temp.Quota.PerIP)
	} else {
		stats.Temp.QuotaPerIP = 1 << 30
	}

	stats.FreeSpace = stats.TotalSpace - stats.UsedSpace

	return stats
}

// GetAccessStats 获取访问统计
//
// 三项均为聚合值（全表 Count + 两次 COUNT(DISTINCT)），按 60s TTL 合并缓存：
// 「总请求数」为全表语义，允许最多滞后 60s。
// 活跃用户/在线 IP 的 Distinct 查询本身已带时间窗（近 7 天 / 近 5 分钟），
// 配合 (created_at, user_id)、(created_at, client_ip) 覆盖索引做区间扫描，避免回表。
func (s *MonitorService) GetAccessStats(ctx context.Context) (*AccessStats, error) {
	s.accessMu.Lock()
	defer s.accessMu.Unlock()

	now := utils.Now()
	if s.accessVal != nil && now.Sub(s.accessAt) < accessStatsTTL {
		cached := *s.accessVal
		return &cached, nil
	}

	// 总请求数（全表）
	var total int64
	if err := s.db.WithContext(ctx).Model(&models.OperationRecord{}).Count(&total).Error; err != nil {
		return nil, err
	}

	sevenDaysAgo := now.AddDate(0, 0, -7)
	fiveMinutesAgo := now.Add(-5 * time.Minute)

	// 活跃用户数（过去7天有操作的非管理员用户）
	// 管理员子查询用 GORM 构造（表名取自模型），不硬编码表名。
	var activeUsers int64
	adminIDs := s.db.WithContext(ctx).Model(&models.User{}).Select("uuid").Where("role = ?", "admin")
	err := s.db.WithContext(ctx).Model(&models.OperationRecord{}).
		Where("created_at > ? AND user_id != ''", sevenDaysAgo).
		Where("user_id NOT IN (?)", adminIDs).
		Distinct("user_id").Count(&activeUsers).Error
	if err != nil {
		return nil, err
	}

	// 在线 IP 数（过去5分钟有操作的）
	var onlineIPs int64
	err = s.db.WithContext(ctx).Model(&models.OperationRecord{}).
		Where("created_at > ? AND client_ip != ''", fiveMinutesAgo).
		Distinct("client_ip").Count(&onlineIPs).Error
	if err != nil {
		return nil, err
	}

	// 全部查询成功后才写入缓存：失败结果不缓存，避免瞬时错误被固化 60s。
	s.accessVal = &AccessStats{TotalRequests: total, ActiveUsers: activeUsers, OnlineIPs: onlineIPs}
	s.accessAt = now
	stats := *s.accessVal
	return &stats, nil
}

// 热门搜索关键词的统计窗口与条数上限。
// 搜索记录按请求逐条落库，若不加时间窗口就只能统计"最近 N 条记录"里的词频，
// 热点词一旦滑出窗口就消失，且计数与真实搜索量无关；这里改为按近 N 天聚合。
const (
	keywordWindowDays = 7
	keywordMaxLimit   = 50
)

// GetKeywords 获取热门搜索关键词（近 keywordWindowDays 天，按出现次数降序）
// 计数相同的词按关键词升序排列，保证结果稳定。
func (s *MonitorService) GetKeywords(ctx context.Context, limit int) ([]KeywordStat, error) {
	if limit <= 0 {
		limit = 10
	}
	if limit > keywordMaxLimit {
		limit = keywordMaxLimit
	}

	type keywordRow struct {
		Word  string
		Count int64
	}
	var rows []keywordRow
	// 按物化的小写列 search_word 分组：新写入由 OperationRecord.BeforeCreate 赋值，
	// 存量由启动回填 BackfillSearchWord 补齐。
	// 这样既能保证三库的分组口径一致（MySQL 大小写不敏感、SQLite/PostgreSQL 敏感），
	// 又避免 GROUP BY LOWER(search_query) 因函数包裹导致索引失效。
	err := s.db.WithContext(ctx).Model(&models.OperationRecord{}).
		Select("search_word AS word, COUNT(*) AS count").
		Where("action = ? AND channel = ? AND search_word IS NOT NULL AND search_word <> ''", "search", models.ChannelWeb).
		Where("created_at >= ?", utils.Now().AddDate(0, 0, -keywordWindowDays)).
		Group("search_word").
		Order("COUNT(*) DESC").
		Order("search_word ASC").
		Limit(limit).
		Scan(&rows).Error
	if err != nil {
		return nil, err
	}

	result := make([]KeywordStat, 0, len(rows))
	for _, r := range rows {
		result = append(result, KeywordStat{Word: r.Word, Count: int(r.Count)})
	}
	return result, nil
}

// GetRecentKeywords 获取最近关键词
func (s *MonitorService) GetRecentKeywords(ctx context.Context) ([]RecentKeyword, error) {
	recent, err := s.recordRepo.GetRecentSearches(ctx, 20)
	if err != nil {
		recent = []models.OperationRecord{}
	}

	result := make([]RecentKeyword, 0, len(recent))
	seen := make(map[string]bool)
	for _, r := range recent {
		if r.SearchQuery != "" && !seen[r.SearchQuery] {
			seen[r.SearchQuery] = true
			result = append(result, RecentKeyword{
				Word: r.SearchQuery,
				Time: r.CreatedAt,
			})
		}
	}

	return result, nil
}

// GetRankings 获取排行榜
func (s *MonitorService) GetRankings(ctx context.Context, limit int) (*Rankings, error) {
	records, err := s.recordRepo.GetRecent(ctx, limit*5)
	if err != nil {
		records = []models.OperationRecord{}
	}

	rankings := &Rankings{
		RecentUploads:   make([]FileRank, 0),
		RecentDownloads: make([]FileRank, 0),
	}

	for _, r := range records {
		if r.Action == "upload" {
			rankings.RecentUploads = append(rankings.RecentUploads, FileRank{
				Filename: r.FileName,
				Time:     r.CreatedAt,
			})
		} else if r.Action == "download" {
			rankings.RecentDownloads = append(rankings.RecentDownloads, FileRank{
				Filename: r.FileName,
				Time:     r.CreatedAt,
				Count:    1,
			})
		}
	}

	sort.Slice(rankings.RecentUploads, func(i, j int) bool {
		return rankings.RecentUploads[i].Time.After(rankings.RecentUploads[j].Time)
	})
	sort.Slice(rankings.RecentDownloads, func(i, j int) bool {
		return rankings.RecentDownloads[i].Time.After(rankings.RecentDownloads[j].Time)
	})

	if len(rankings.RecentUploads) > limit {
		rankings.RecentUploads = rankings.RecentUploads[:limit]
	}
	if len(rankings.RecentDownloads) > limit {
		rankings.RecentDownloads = rankings.RecentDownloads[:limit]
	}

	return rankings, nil
}
