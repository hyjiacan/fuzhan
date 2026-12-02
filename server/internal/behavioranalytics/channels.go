package behavioranalytics

import (
	"time"

	"fuzhan/internal/models"
)

// 渠道分析：在「统一分析」之外，按接入渠道（web/ftp/webdav/openapi）拆分操作行为，
// 并为各渠道给出其真正关注的指标：
//   - web：搜索/预览→下载转化、热门搜索关键词、热门下载文件
//   - ftp：上传/下载量与传输字节、活跃账号、失败原因
//   - webdav：同步行为（上传/下载/删除/目录操作量）、活跃用户、失败原因
//   - openapi：API Key 调用量、拒绝率、平均耗时、Top Key
// 数据来源：operation_records 与 api_key_call_logs（Key 调用审计）。
// 历史存量记录 channel 为空，统一归入 unknown 桶单独展示，不混入任何真实渠道。

// ChannelOverview 统一分析：区间内全渠道汇总
type ChannelOverview struct {
	TotalOps       int64 `json:"total_ops"`
	TotalDownloads int64 `json:"total_downloads"`
	TotalUploads   int64 `json:"total_uploads"`
	UniqueIPs      int64 `json:"unique_ips"`
	UniqueUsers    int64 `json:"unique_users"`
	TotalBytes     int64 `json:"total_bytes"`
	Failed         int64 `json:"failed"`
	ActiveChannels int64 `json:"active_channels"`
}

// ChannelCard 单个渠道的分析卡片
type ChannelCard struct {
	Channel string `json:"channel"`
	// 通用操作指标（各渠道都统计，便于横向对比）
	Ops       int64 `json:"ops"`
	Downloads int64 `json:"downloads"`
	Uploads   int64 `json:"uploads"`
	Searches  int64 `json:"searches"`
	Previews  int64 `json:"previews"`
	Deletes   int64 `json:"deletes"`
	Mkdirs    int64 `json:"mkdirs"`
	Renames   int64 `json:"renames"`
	UniqueIPs int64 `json:"unique_ips"`
	Users     int64 `json:"users"`
	Bytes     int64 `json:"bytes"`
	Failed    int64 `json:"failed"`

	// web 专属：转化率（下载次数 / 搜索或预览次数）
	SearchToDownload  float64 `json:"search_to_download"`
	PreviewToDownload float64 `json:"preview_to_download"`

	// openapi 专属：API Key 调用质量
	ApiCalls         int64   `json:"api_calls"`
	ApiDenied        int64   `json:"api_denied"`
	ApiDeniedRate    float64 `json:"api_denied_rate"`
	ApiAvgDurationMs float64 `json:"api_avg_duration_ms"`

	// 主明细列表（含义随渠道而定）：web=热门下载文件、ftp=活跃账号、webdav=活跃用户、openapi=Top Key
	TopItems     []SourceStat `json:"top_items"`
	TopItemLabel string       `json:"top_item_label"`
	// TopKeywords 仅 web：热门搜索关键词
	TopKeywords []SourceStat `json:"top_keywords,omitempty"`
	// Failures 该渠道失败原因分布
	Failures []FailureStat `json:"failures,omitempty"`
}

// ChannelAnalyticsResult 渠道分析结果
type ChannelAnalyticsResult struct {
	Overview ChannelOverview `json:"overview"`
	Channels []ChannelCard   `json:"channels"`
}

// channelOrder 渠道展示顺序（unknown 固定最后）
var channelOrder = []string{
	models.ChannelWeb,
	models.ChannelFTP,
	models.ChannelWebDAV,
	models.ChannelOpenAPI,
	"unknown",
}

// channelItemLimit 每个渠道的明细条目上限
const channelItemLimit = 8

// downloadActions 计入「下载次数」的操作类型
var downloadActions = []string{"download", "download-by-hash"}

// transferActions 计入传输体积的操作类型
var transferActions = []string{"upload", "download", "download-by-hash"}

// ChannelAnalytics 获取区间内的统一汇总与分渠道指标
func (s *Service) ChannelAnalytics(from, to time.Time) (*ChannelAnalyticsResult, error) {
	from, to = normalizeRange(from, to)

	v, err := s.cached(cacheKey("channels", from, to), func() (interface{}, error) {
		agg, err := s.channelAggregates(from, to)
		if err != nil {
			return nil, err
		}
		fails, err := s.channelFailures(from, to)
		if err != nil {
			return nil, err
		}
		// Key 调用审计独立于 operation_records：即使没有 openapi 操作记录，
		// 只要区间内存在 Key 调用，也应展示 openapi 渠道卡片（其核心指标来自调用审计）。
		apiAgg, err := s.apiKeyCallAggregate(from, to)
		if err != nil {
			return nil, err
		}
		if _, ok := agg[models.ChannelOpenAPI]; !ok && apiAgg.Calls > 0 {
			agg[models.ChannelOpenAPI] = &channelAggRow{}
		}
		cards := make([]ChannelCard, 0, len(agg))
		overview := ChannelOverview{}
		for _, ch := range channelOrder {
			a, ok := agg[ch]
			if !ok {
				continue
			}
			card := ChannelCard{
				Channel:   ch,
				Ops:       a.Ops,
				Downloads: a.Downloads,
				Uploads:   a.Uploads,
				Searches:  a.Searches,
				Previews:  a.Previews,
				Deletes:   a.Deletes,
				Mkdirs:    a.Mkdirs,
				Renames:   a.Renames,
				UniqueIPs: a.UniqueIPs,
				Users:     a.UniqueUsers,
				Bytes:     a.Bytes,
				Failed:    a.Failed,
				Failures:  fails[ch],
			}
			if a.Searches > 0 {
				card.SearchToDownload = float64(a.Downloads) / float64(a.Searches)
			}
			if a.Previews > 0 {
				card.PreviewToDownload = float64(a.Downloads) / float64(a.Previews)
			}
			if ch == models.ChannelOpenAPI {
				card.ApiCalls = apiAgg.Calls
				card.ApiDenied = apiAgg.Denied
				card.ApiAvgDurationMs = apiAgg.AvgMs
				if apiAgg.Calls > 0 {
					card.ApiDeniedRate = float64(apiAgg.Denied) / float64(apiAgg.Calls)
				}
			}
			if err := s.fillChannelDetail(&card, from, to); err != nil {
				return nil, err
			}
			cards = append(cards, card)

			overview.TotalOps += a.Ops
			overview.TotalDownloads += a.Downloads
			overview.TotalUploads += a.Uploads
			overview.UniqueIPs += a.UniqueIPs // 各渠道去重值相加（渠道间可能重叠），仅作规模参考
			overview.UniqueUsers += a.UniqueUsers
			overview.TotalBytes += a.Bytes
			overview.Failed += a.Failed
		}
		overview.ActiveChannels = int64(len(cards))

		return &ChannelAnalyticsResult{Overview: overview, Channels: cards}, nil
	})
	if err != nil {
		return nil, err
	}
	return v.(*ChannelAnalyticsResult), nil
}

// channelAggRow 按渠道聚合的单行结果（列别名 ch 避免与真实列 channel 在 GROUP BY 中歧义）
type channelAggRow struct {
	Ch          string
	Ops         int64
	Downloads   int64
	Uploads     int64
	Searches    int64
	Previews    int64
	Deletes     int64
	Mkdirs      int64
	Renames     int64
	UniqueIPs   int64
	UniqueUsers int64
	Bytes       int64
	Failed      int64
}

// channelAggregates 单趟按渠道聚合各类操作量、去重来源与体积。
func (s *Service) channelAggregates(from, to time.Time) (map[string]*channelAggRow, error) {
	chExpr := "COALESCE(NULLIF(channel, ''), 'unknown')"
	var rows []channelAggRow
	err := s.db.Model(&models.OperationRecord{}).
		Select(chExpr+" AS ch, "+
			"COUNT(*) AS ops, "+
			"SUM(CASE WHEN action IN ? THEN 1 ELSE 0 END) AS downloads, "+
			"SUM(CASE WHEN action = ? THEN 1 ELSE 0 END) AS uploads, "+
			"SUM(CASE WHEN action = ? THEN 1 ELSE 0 END) AS searches, "+
			"SUM(CASE WHEN action = ? THEN 1 ELSE 0 END) AS previews, "+
			"SUM(CASE WHEN action = ? THEN 1 ELSE 0 END) AS deletes, "+
			"SUM(CASE WHEN action = ? THEN 1 ELSE 0 END) AS mkdirs, "+
			"SUM(CASE WHEN action = ? THEN 1 ELSE 0 END) AS renames, "+
			"COUNT(DISTINCT CASE WHEN client_ip <> '' THEN client_ip END) AS unique_ips, "+
			"COUNT(DISTINCT CASE WHEN user_id <> '' THEN user_id END) AS unique_users, "+
			"COALESCE(SUM(CASE WHEN action IN ? THEN file_size ELSE 0 END), 0) AS bytes, "+
			"SUM(CASE WHEN status = ? THEN 1 ELSE 0 END) AS failed",
			downloadActions, "upload", "search", "preview", "delete", "mkdir", "rename",
			transferActions, models.RecordStatusFailed).
		Where("deleted_at IS NULL AND created_at >= ? AND created_at < ?", from, to).
		Group(chExpr).
		Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	result := make(map[string]*channelAggRow, len(rows))
	for i := range rows {
		result[rows[i].Ch] = &rows[i]
	}
	return result, nil
}

// channelFailRow 渠道失败原因聚合行
type channelFailRow struct {
	Ch     string
	Reason string
	Count  int64
	IPs    int64
}

// channelFailures 单趟按（渠道, 失败原因）聚合，再按渠道归组截断。
func (s *Service) channelFailures(from, to time.Time) (map[string][]FailureStat, error) {
	chExpr := "COALESCE(NULLIF(channel, ''), 'unknown')"
	var rows []channelFailRow
	err := s.db.Model(&models.OperationRecord{}).
		Select(chExpr+" AS ch, COALESCE(NULLIF(fail_reason, ''), '未知') AS reason, "+
			"COUNT(*) AS count, COUNT(DISTINCT client_ip) AS ips").
		Where("deleted_at IS NULL AND status = ? AND created_at >= ? AND created_at < ?",
			models.RecordStatusFailed, from, to).
		Group(chExpr + ", reason").
		Order("count DESC").
		Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	result := make(map[string][]FailureStat)
	for _, r := range rows {
		list := result[r.Ch]
		if len(list) >= channelItemLimit {
			continue
		}
		result[r.Ch] = append(list, FailureStat{Reason: r.Reason, Count: r.Count, IPs: r.IPs})
	}
	return result, nil
}

// fillChannelDetail 按渠道填充其专属明细（仅对有操作的渠道执行，最多 2 条附加查询）。
func (s *Service) fillChannelDetail(card *ChannelCard, from, to time.Time) error {
	switch card.Channel {
	case models.ChannelWeb:
		card.TopItemLabel = "热门下载文件"
		items, err := s.channelTopFiles(from, to)
		if err != nil {
			return err
		}
		card.TopItems = items
		keywords, err := s.channelTopKeywords(from, to)
		if err != nil {
			return err
		}
		card.TopKeywords = keywords
	case models.ChannelFTP:
		card.TopItemLabel = "活跃账号"
		items, err := s.channelTopUsers(from, to, models.ChannelFTP)
		if err != nil {
			return err
		}
		card.TopItems = items
	case models.ChannelWebDAV:
		card.TopItemLabel = "活跃用户"
		items, err := s.channelTopUsers(from, to, models.ChannelWebDAV)
		if err != nil {
			return err
		}
		card.TopItems = items
	case models.ChannelOpenAPI:
		card.TopItemLabel = "Top API Key"
		items, err := s.channelTopAPIKeys(from, to)
		if err != nil {
			return err
		}
		card.TopItems = items
	}
	return nil
}

// keyCountRow 通用 {key, count} 聚合行（列别名用 item_key，避免与 MySQL 保留字 key 冲突）
type keyCountRow struct {
	ItemKey string
	Count   int64
}

// keyCountRowsToStats 把聚合行转为统一明细结构
func keyCountRowsToStats(rows []keyCountRow) []SourceStat {
	result := make([]SourceStat, 0, len(rows))
	for _, r := range rows {
		result = append(result, SourceStat{Key: r.ItemKey, Count: r.Count})
	}
	return result
}

// channelTopFiles web 渠道热门下载文件（按完整路径收敛，展示文件名）
func (s *Service) channelTopFiles(from, to time.Time) ([]SourceStat, error) {
	var rows []keyCountRow
	err := s.db.Model(&models.OperationRecord{}).
		Select("MAX(file_name) AS item_key, COUNT(*) AS count").
		Where("deleted_at IS NULL AND channel = ? AND action IN ? AND created_at >= ? AND created_at < ?",
			models.ChannelWeb, downloadActions, from, to).
		Group("full_path").
		Order("count DESC").
		Limit(channelItemLimit).
		Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	return keyCountRowsToStats(rows), nil
}

// channelTopKeywords web 渠道热门搜索关键词
func (s *Service) channelTopKeywords(from, to time.Time) ([]SourceStat, error) {
	var rows []keyCountRow
	err := s.db.Model(&models.OperationRecord{}).
		Select("search_word AS item_key, COUNT(*) AS count").
		Where("deleted_at IS NULL AND channel = ? AND action = ? AND search_word <> '' AND created_at >= ? AND created_at < ?",
			models.ChannelWeb, "search", from, to).
		Group("search_word").
		Order("count DESC").
		Limit(channelItemLimit).
		Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	return keyCountRowsToStats(rows), nil
}

// channelTopUsers 指定渠道的活跃用户（按 user_id 聚合，忽略空值）
func (s *Service) channelTopUsers(from, to time.Time, channel string) ([]SourceStat, error) {
	var rows []keyCountRow
	err := s.db.Model(&models.OperationRecord{}).
		Select("user_id AS item_key, COUNT(*) AS count").
		Where("deleted_at IS NULL AND channel = ? AND user_id <> '' AND created_at >= ? AND created_at < ?",
			channel, from, to).
		Group("user_id").
		Order("count DESC").
		Limit(channelItemLimit).
		Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	return keyCountRowsToStats(rows), nil
}

// apiKeyCallSummary API Key 调用汇总
type apiKeyCallSummary struct {
	Calls  int64
	Denied int64
	AvgMs  float64
}

// apiKeyCallAggregate 区间内 API Key 调用质量汇总
// apiKeyCallAggregate 汇总区间内的 Key 调用质量。
// 调用审计行可能合并了窗口内的多次相同调用，计数与耗时均按 repeat_count 加权。
func (s *Service) apiKeyCallAggregate(from, to time.Time) (*apiKeyCallSummary, error) {
	var r apiKeyCallSummary
	err := s.db.Model(&models.ApiKeyCallLog{}).
		Select("COALESCE(SUM(repeat_count), 0) AS calls, "+
			"COALESCE(SUM(CASE WHEN result = ? THEN repeat_count ELSE 0 END), 0) AS denied, "+
			"COALESCE(SUM(duration_ms * repeat_count) / NULLIF(SUM(repeat_count), 0), 0) AS avg_ms", models.ApiKeyCallResultDenied).
		Where("created_at >= ? AND created_at < ?", from, to).
		Scan(&r).Error
	if err != nil {
		return nil, err
	}
	return &r, nil
}

// apiKeyTopRow Top Key 聚合行（Count=调用次数，FileCount=其中被拒绝次数）
type apiKeyTopRow struct {
	ItemKey   string
	Count     int64
	FileCount int64
}

// channelTopAPIKeys openapi 渠道 Top Key
// channelTopAPIKeys openapi 渠道 Top Key（按 repeat_count 加权）
func (s *Service) channelTopAPIKeys(from, to time.Time) ([]SourceStat, error) {
	var rows []apiKeyTopRow
	err := s.db.Model(&models.ApiKeyCallLog{}).
		Select("COALESCE(NULLIF(key_name, ''), NULLIF(key_id, ''), '未知') AS item_key, "+
			"COALESCE(SUM(repeat_count), 0) AS count, "+
			"COALESCE(SUM(CASE WHEN result = ? THEN repeat_count ELSE 0 END), 0) AS file_count", models.ApiKeyCallResultDenied).
		Where("created_at >= ? AND created_at < ?", from, to).
		Group("item_key").
		Order("count DESC").
		Limit(channelItemLimit).
		Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	result := make([]SourceStat, 0, len(rows))
	for _, r := range rows {
		result = append(result, SourceStat{Key: r.ItemKey, Count: r.Count, FileCount: r.FileCount})
	}
	return result, nil
}
