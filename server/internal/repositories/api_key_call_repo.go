package repositories

import (
	"time"

	"fuzhan/internal/models"
	"gorm.io/gorm"
)

// ApiKeyCallFilter API Key 调用审计列表过滤条件（全部按 AND 组合，空字段不参与过滤）
type ApiKeyCallFilter struct {
	KeyID    string
	UserID   uint
	Result   string // success / denied
	ClientIP string
	Method   string
	Q        string    // 关键字：命中 path / reason
	From     time.Time // 开始时间（含）
	To       time.Time // 结束时间（不含）
}

// ApiKeyCallKeyStat 按 Key 维度的调用聚合
type ApiKeyCallKeyStat struct {
	KeyID   string  `json:"key_id"`
	KeyName string  `json:"key_name"`
	Total   int64   `json:"total"`
	Denied  int64   `json:"denied"`
	AvgMs   float64 `json:"avg_ms"`
}

// ApiKeyCallSeriesPoint 时间分桶的调用量（Label 为 UTC 的 YYYY-MM-DDTHH:00:00 或 YYYY-MM-DD）
type ApiKeyCallSeriesPoint struct {
	Label  string `json:"label"`
	Total  int64  `json:"total"`
	Denied int64  `json:"denied"`
}

// ApiKeyCallAggregate 调用审计聚合结果
type ApiKeyCallAggregate struct {
	Total    int64                   `json:"total"`
	Success  int64                   `json:"success"`
	Denied   int64                   `json:"denied"`
	AvgMs    float64                 `json:"avg_ms"`
	ByKey    []ApiKeyCallKeyStat     `json:"by_key"`
	Series   []ApiKeyCallSeriesPoint `json:"series"`
	KeyCount int64                   `json:"key_count"`
}

// ApiKeyCallMerged 合并行的最新状态。
// 采用绝对值覆盖（而不是 SQL 内自增表达式）：三种方言对 SET 表达式求值顺序不一致，
// 由调用方在内存中算好再写入，语义最稳定。
type ApiKeyCallMerged struct {
	ID          uint
	RepeatCount int64
	DurationMs  int64
	LastSeenAt  time.Time
	RequestID   string
}

// ApiKeyCallStore API Key 调用审计存储接口
type ApiKeyCallStore interface {
	CreateBatch(logs []*models.ApiKeyCallLog) error
	List(filter ApiKeyCallFilter, page, pageSize int) ([]models.ApiKeyCallLog, int64, error)
	// Aggregate 按 Key 与时间桶聚合（单次查询下推到 SQL，不把明细读入内存）
	Aggregate(filter ApiKeyCallFilter, granularity string, topN int) (*ApiKeyCallAggregate, error)
	// PurgeBefore 删除 created_at 早于 before 的记录，返回删除条数（保留期清理）
	PurgeBefore(before time.Time) (int64, error)
	// UpdateMerged 覆盖式更新合并行的次数/平均耗时/末次时间（重复调用累加到同一行）
	UpdateMerged(updates []ApiKeyCallMerged) error
	// AccumulateByDedupKey 按合并键累加重复次数（插入撞上唯一约束时的回退路径）
	AccumulateByDedupKey(key string, addCount int64, lastSeen time.Time, requestID string) error
	// LookupMerged 按合并键批量读取已存在的行（回退累加后接管为合并更新）
	LookupMerged(keys []string) ([]models.ApiKeyCallLog, error)
}

// ApiKeyCallRepository 基于 GORM 的 API Key 调用审计仓库
type ApiKeyCallRepository struct {
	db *gorm.DB
}

// NewApiKeyCallRepository 创建 API Key 调用审计仓库
func NewApiKeyCallRepository(db *gorm.DB) *ApiKeyCallRepository {
	return &ApiKeyCallRepository{db: db}
}

// CreateBatch 批量写入调用审计（单事务分片提交，降低逐条 insert 的写放大）
func (r *ApiKeyCallRepository) CreateBatch(logs []*models.ApiKeyCallLog) error {
	if len(logs) == 0 {
		return nil
	}
	now := time.Now().UTC()
	for i := range logs {
		if logs[i].CreatedAt.IsZero() {
			logs[i].CreatedAt = now
		}
		logs[i].NormalizeMerge()
	}
	return r.db.CreateInBatches(logs, 200).Error
}

func (r *ApiKeyCallRepository) applyFilter(q *gorm.DB, f ApiKeyCallFilter) *gorm.DB {
	if f.KeyID != "" {
		q = q.Where("key_id = ?", f.KeyID)
	}
	if f.UserID > 0 {
		q = q.Where("user_id = ?", f.UserID)
	}
	if f.Result != "" {
		q = q.Where("result = ?", f.Result)
	}
	if f.ClientIP != "" {
		q = q.Where("client_ip = ?", f.ClientIP)
	}
	if f.Method != "" {
		q = q.Where("method = ?", f.Method)
	}
	if !f.From.IsZero() {
		q = q.Where("created_at >= ?", f.From)
	}
	if !f.To.IsZero() {
		q = q.Where("created_at < ?", f.To)
	}
	if f.Q != "" {
		kw := "%" + f.Q + "%"
		q = q.Where("(path LIKE ? OR reason LIKE ? OR key_name LIKE ?)", kw, kw, kw)
	}
	return q
}

// List 分页查询调用审计（按时间倒序）
func (r *ApiKeyCallRepository) List(filter ApiKeyCallFilter, page, pageSize int) ([]models.ApiKeyCallLog, int64, error) {
	if page < 1 {
		page = 1
	}
	if pageSize < 1 || pageSize > 100 {
		pageSize = 20
	}

	var total int64
	if err := r.applyFilter(r.db.Model(&models.ApiKeyCallLog{}), filter).Count(&total).Error; err != nil {
		return nil, 0, err
	}

	list := make([]models.ApiKeyCallLog, 0, pageSize)
	err := r.applyFilter(r.db.Model(&models.ApiKeyCallLog{}), filter).
		Order("created_at DESC, id DESC").
		Offset((page - 1) * pageSize).
		Limit(pageSize).
		Find(&list).Error
	return list, total, err
}

// PurgeBefore 删除保留期之外的审计记录
func (r *ApiKeyCallRepository) PurgeBefore(before time.Time) (int64, error) {
	res := r.db.Where("created_at < ?", before).Delete(&models.ApiKeyCallLog{})
	return res.RowsAffected, res.Error
}

// UpdateMerged 覆盖式更新合并行：同一窗口内重复出现的相同调用累加到同一行，
// 把「每请求一条 insert」压缩为「每窗口一行 + 每秒一次 update」。
func (r *ApiKeyCallRepository) UpdateMerged(updates []ApiKeyCallMerged) error {
	if len(updates) == 0 {
		return nil
	}
	return r.db.Transaction(func(tx *gorm.DB) error {
		for _, u := range updates {
			if u.ID == 0 {
				continue
			}
			if err := tx.Model(&models.ApiKeyCallLog{}).Where("id = ?", u.ID).
				Updates(map[string]interface{}{
					"repeat_count": u.RepeatCount,
					"duration_ms":  u.DurationMs,
					"last_seen_at": u.LastSeenAt,
					"request_id":   u.RequestID,
				}).Error; err != nil {
				return err
			}
		}
		return nil
	})
}

// AccumulateByDedupKey 按合并键累加重复次数。
// 只在批量插入失败（同窗口的行已存在，撞唯一约束）时作为回退路径使用：
// 单列自增表达式不涉及同语句内互相引用，跨方言语义一致。
func (r *ApiKeyCallRepository) AccumulateByDedupKey(key string, addCount int64, lastSeen time.Time, requestID string) error {
	if key == "" {
		return nil
	}
	if addCount <= 0 {
		addCount = 1
	}
	return r.db.Model(&models.ApiKeyCallLog{}).Where("dedup_key = ?", key).
		Updates(map[string]interface{}{
			"repeat_count": gorm.Expr("repeat_count + ?", addCount),
			"last_seen_at": lastSeen,
			"request_id":   requestID,
		}).Error
}

// LookupMerged 按合并键批量读取已存在的合并行（只取合并状态所需列）
func (r *ApiKeyCallRepository) LookupMerged(keys []string) ([]models.ApiKeyCallLog, error) {
	if len(keys) == 0 {
		return nil, nil
	}
	list := make([]models.ApiKeyCallLog, 0, len(keys))
	err := r.db.Model(&models.ApiKeyCallLog{}).
		Select("id", "dedup_key", "repeat_count", "duration_ms", "last_seen_at", "request_id", "created_at").
		Where("dedup_key IN ?", keys).
		Find(&list).Error
	return list, err
}

// maxSeriesPoints 聚合序列点数上限，避免超长时间范围 + 小时粒度返回过多点
const maxSeriesPoints = 720

// bucketExpr 返回把 created_at 按 UTC 分桶为小时/天的 SQL 表达式（三种方言适配）
func bucketExpr(db *gorm.DB, granularity string) string {
	col := "created_at"
	hourly := granularity != "day"
	switch db.Dialector.Name() {
	case "sqlite":
		if hourly {
			return "strftime('%Y-%m-%dT%H:00:00', " + col + ")"
		}
		return "strftime('%Y-%m-%d', " + col + ")"
	case "postgres":
		if hourly {
			return "to_char(" + col + " AT TIME ZONE 'UTC', 'YYYY-MM-DD\"T\"HH24:00:00')"
		}
		return "to_char(" + col + " AT TIME ZONE 'UTC', 'YYYY-MM-DD')"
	default: // mysql / mariadb
		if hourly {
			return "DATE_FORMAT(" + col + ", '%Y-%m-%dT%H:00:00')"
		}
		return "DATE_FORMAT(" + col + ", '%Y-%m-%d')"
	}
}

// aggregateRow 单行聚合结果的扫描载体（SUM 统一走 COALESCE 避免 COUNT=0 时的 NULL）
type aggregateRow struct {
	Total  int64 `gorm:"column:total"`
	Denied int64 `gorm:"column:denied"`
	SumMs  int64 `gorm:"column:sum_ms"`
}

// Aggregate 按 Key 与时间桶聚合调用审计。
// 聚合全部下推到 SQL，只回传汇总行，不把区间内明细读入内存。
func (r *ApiKeyCallRepository) Aggregate(filter ApiKeyCallFilter, granularity string, topN int) (*ApiKeyCallAggregate, error) {
	if topN <= 0 || topN > 100 {
		topN = 20
	}
	out := &ApiKeyCallAggregate{
		ByKey:  make([]ApiKeyCallKeyStat, 0, topN),
		Series: make([]ApiKeyCallSeriesPoint, 0, 48),
	}

	// 一行可能代表多次相同调用（repeat_count），所有计数与耗时都按重复次数加权，
	// 保证合并前后的调用量、拒绝率与平均耗时口径一致。
	const callCount = "COALESCE(SUM(repeat_count), 0)"
	const deniedSum = "COALESCE(SUM(CASE WHEN result = 'denied' THEN repeat_count ELSE 0 END), 0)"
	const sumMs = "COALESCE(SUM(duration_ms * repeat_count), 0)"

	// 1) 总量：调用数、拒绝数、总耗时（平均耗时才用 float，避免各库 AVG 返回类型不一致）
	var total aggregateRow
	if err := r.applyFilter(r.db.Model(&models.ApiKeyCallLog{}), filter).
		Select(callCount + " AS total, " + deniedSum + " AS denied, " + sumMs + " AS sum_ms").
		Scan(&total).Error; err != nil {
		return nil, err
	}
	out.Total = total.Total
	out.Denied = total.Denied
	out.Success = total.Total - total.Denied
	if total.Total > 0 {
		out.AvgMs = float64(total.SumMs) / float64(total.Total)
	}

	// 2) 去重 Key 数（含 Key 已被删除的历史数据）
	if err := r.applyFilter(r.db.Model(&models.ApiKeyCallLog{}), filter).
		Select("COUNT(DISTINCT key_id) AS total").
		Scan(&total).Error; err != nil {
		return nil, err
	}
	out.KeyCount = total.Total

	// 3) 按 Key 聚合（Top N，按调用量倒序）
	type keyRow struct {
		KeyID   string `gorm:"column:key_id"`
		KeyName string `gorm:"column:key_name"`
		Total   int64  `gorm:"column:total"`
		Denied  int64  `gorm:"column:denied"`
		SumMs   int64  `gorm:"column:sum_ms"`
	}
	keyRows := make([]keyRow, 0, topN)
	if err := r.applyFilter(r.db.Model(&models.ApiKeyCallLog{}), filter).
		Select("key_id, MAX(key_name) AS key_name, " + callCount + " AS total, " + deniedSum + " AS denied, " + sumMs + " AS sum_ms").
		Group("key_id").
		Order("total DESC").
		Limit(topN).
		Scan(&keyRows).Error; err != nil {
		return nil, err
	}
	for _, row := range keyRows {
		stat := ApiKeyCallKeyStat{
			KeyID:   row.KeyID,
			KeyName: row.KeyName,
			Total:   row.Total,
			Denied:  row.Denied,
		}
		if row.Total > 0 {
			stat.AvgMs = float64(row.SumMs) / float64(row.Total)
		}
		out.ByKey = append(out.ByKey, stat)
	}

	// 4) 时间序列：按小时/天分桶。
	// 分桶表达式放进 GROUP BY（输出别名在 PostgreSQL 的 GROUP BY 中不可用），
	// ORDER BY 用序号；先取最近的点再反转为时间正序，避免超长区间截断掉最新数据。
	expr := bucketExpr(r.db, granularity)
	seriesRows := make([]ApiKeyCallSeriesPoint, 0, 48)
	if err := r.applyFilter(r.db.Model(&models.ApiKeyCallLog{}), filter).
		Select(expr + " AS label, " + callCount + " AS total, " + deniedSum + " AS denied").
		Group(expr).
		Order("1 DESC").
		Limit(maxSeriesPoints).
		Scan(&seriesRows).Error; err != nil {
		return nil, err
	}
	for i, j := 0, len(seriesRows)-1; i < j; i, j = i+1, j-1 {
		seriesRows[i], seriesRows[j] = seriesRows[j], seriesRows[i]
	}
	out.Series = seriesRows
	return out, nil
}
