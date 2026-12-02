package repositories

import (
	"time"

	"fuzhan/internal/models"
	"gorm.io/gorm"
)

// SecurityEventFilter 安全事件列表查询过滤条件（全部按 AND 组合，空字段不参与过滤）
type SecurityEventFilter struct {
	Severity   string
	EventType  string
	ClientIP   string
	Identity   string
	Result     string
	Guard      string
	Q          string    // 关键字：命中 reason / target / path / request_id
	UnreadOnly bool      // 仅未读
	From       time.Time // 开始时间（含）
	To         time.Time // 结束时间（不含）
}

// SecurityEventMerged 合并行的最新状态（绝对值覆盖，避免 SQL 内表达式跨方言差异）
type SecurityEventMerged struct {
	ID          uint
	RepeatCount int64
	LastSeenAt  time.Time
	RequestID   string
}

// SecurityEventStore 安全事件存储接口
type SecurityEventStore interface {
	Create(ev *models.SecurityEvent) error
	CreateBatch(evs []*models.SecurityEvent) error
	List(filter SecurityEventFilter, page, pageSize int) ([]models.SecurityEvent, int64, error)
	// UnreadSummary 未读统计：总数、高危数及最近未读事件
	UnreadSummary(limit int) (total, high int64, recent []models.SecurityEvent, err error)
	MarkRead(ids []uint) (int64, error)
	MarkAllRead() (int64, error)
	// CountBySeverity 各严重级别计数（用于看板统计）
	CountBySeverity() (total, high, medium, low int64, err error)
	// EventsInRange 取时间范围内的事件（用于日趋势/序列分析与 TOP 聚合）
	EventsInRange(from, to time.Time, severities []string) ([]models.SecurityEvent, error)
	// UpdateMerged 覆盖式更新合并行的次数/末次时间（同窗口内的相同事件累加到同一行）
	UpdateMerged(updates []SecurityEventMerged) error
	// AccumulateByDedupKey 按合并键累加重复次数（插入撞上唯一约束时的回退路径）
	AccumulateByDedupKey(key string, addCount int64, lastSeen time.Time, requestID string) error
	// LookupMerged 按合并键批量读取已存在的行（回退累加后接管为合并更新）
	LookupMerged(keys []string) ([]models.SecurityEvent, error)
}

// securityEventScope 查询基座（列出/统计共用）
type securityEventScope struct {
	db *gorm.DB
}

func (s *securityEventScope) applyFilter(q *gorm.DB, f SecurityEventFilter) *gorm.DB {
	if f.Severity != "" {
		q = q.Where("severity = ?", f.Severity)
	}
	if f.EventType != "" {
		q = q.Where("event_type = ?", f.EventType)
	}
	if f.ClientIP != "" {
		q = q.Where("client_ip = ?", f.ClientIP)
	}
	if f.Identity != "" {
		q = q.Where("identity = ?", f.Identity)
	}
	if f.Result != "" {
		q = q.Where("result = ?", f.Result)
	}
	if f.Guard != "" {
		q = q.Where("guard = ?", f.Guard)
	}
	if f.UnreadOnly {
		// read 是 MySQL 保留字，必须交由 ORM 加引号，不能手写 "read = ?"
		q = q.Where(map[string]interface{}{"read": false})
	}
	if !f.From.IsZero() {
		q = q.Where("created_at >= ?", f.From)
	}
	if !f.To.IsZero() {
		q = q.Where("created_at < ?", f.To)
	}
	if f.Q != "" {
		kw := "%" + f.Q + "%"
		q = q.Where("(reason LIKE ? OR target LIKE ? OR path LIKE ? OR request_id LIKE ?)", kw, kw, kw, kw)
	}
	return q
}

// SecurityEventRepository 基于 GORM 的安全事件仓库
type SecurityEventRepository struct {
	db *gorm.DB
	securityEventScope
}

// NewSecurityEventRepository 创建安全事件仓库
func NewSecurityEventRepository(db *gorm.DB) *SecurityEventRepository {
	return &SecurityEventRepository{db: db, securityEventScope: securityEventScope{db: db}}
}

// Create 创建一条安全事件
func (r *SecurityEventRepository) Create(ev *models.SecurityEvent) error {
	if ev.CreatedAt.IsZero() {
		ev.CreatedAt = time.Now().UTC()
	}
	ev.NormalizeMerge()
	return r.db.Create(ev).Error
}

// CreateBatch 批量创建（单事务分片写入，降低高写流量下的逐条 insert 开销）
func (r *SecurityEventRepository) CreateBatch(evs []*models.SecurityEvent) error {
	if len(evs) == 0 {
		return nil
	}
	now := time.Now().UTC()
	for i := range evs {
		if evs[i].CreatedAt.IsZero() {
			evs[i].CreatedAt = now
		}
		evs[i].NormalizeMerge()
	}
	return r.db.CreateInBatches(evs, 200).Error
}

// UpdateMerged 覆盖式更新合并行：同一窗口内重复出现的相同事件累加到同一行，
// 避免攻击/扫描爆发时把安全事件表写爆。新事件到来时重新置为未读。
func (r *SecurityEventRepository) UpdateMerged(updates []SecurityEventMerged) error {
	if len(updates) == 0 {
		return nil
	}
	return r.db.Transaction(func(tx *gorm.DB) error {
		for _, u := range updates {
			if u.ID == 0 {
				continue
			}
			if err := tx.Model(&models.SecurityEvent{}).Where("id = ?", u.ID).
				Updates(map[string]interface{}{
					"repeat_count": u.RepeatCount,
					"last_seen_at": u.LastSeenAt,
					"request_id":   u.RequestID,
					"read":         false,
				}).Error; err != nil {
				return err
			}
		}
		return nil
	})
}

// AccumulateByDedupKey 按合并键累加重复次数（插入撞唯一约束时的回退路径）
func (r *SecurityEventRepository) AccumulateByDedupKey(key string, addCount int64, lastSeen time.Time, requestID string) error {
	if key == "" {
		return nil
	}
	if addCount <= 0 {
		addCount = 1
	}
	return r.db.Model(&models.SecurityEvent{}).Where("dedup_key = ?", key).
		Updates(map[string]interface{}{
			"repeat_count": gorm.Expr("repeat_count + ?", addCount),
			"last_seen_at": lastSeen,
			"request_id":   requestID,
			"read":         false,
		}).Error
}

// LookupMerged 按合并键批量读取已存在的合并行（只取合并状态所需列）
func (r *SecurityEventRepository) LookupMerged(keys []string) ([]models.SecurityEvent, error) {
	if len(keys) == 0 {
		return nil, nil
	}
	list := make([]models.SecurityEvent, 0, len(keys))
	err := r.db.Model(&models.SecurityEvent{}).
		Select("id", "dedup_key", "repeat_count", "last_seen_at", "request_id", "created_at").
		Where("dedup_key IN ?", keys).
		Find(&list).Error
	return list, err
}

// List 分页查询安全事件
func (r *SecurityEventRepository) List(filter SecurityEventFilter, page, pageSize int) ([]models.SecurityEvent, int64, error) {
	if page < 1 {
		page = 1
	}
	if pageSize < 1 || pageSize > 100 {
		pageSize = 20
	}

	var total int64
	q := r.applyFilter(r.db.Model(&models.SecurityEvent{}), filter)
	if err := q.Count(&total).Error; err != nil {
		return nil, 0, err
	}

	var list []models.SecurityEvent
	err := r.applyFilter(r.db.Model(&models.SecurityEvent{}), filter).
		Order("created_at DESC, id DESC").
		Offset((page - 1) * pageSize).
		Limit(pageSize).
		Find(&list).Error
	return list, total, err
}

// UnreadSummary 统计未读事件总数与高危未读数，并返回最近未读事件。
// 计数按 repeat_count 加权（一行可能代表窗口内的多次相同事件）。
func (r *SecurityEventRepository) UnreadSummary(limit int) (total, high int64, recent []models.SecurityEvent, err error) {
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	// read 是 MySQL 保留字，必须交由 ORM 加引号
	unread := func() *gorm.DB {
		return r.db.Model(&models.SecurityEvent{}).Where(map[string]interface{}{"read": false})
	}
	if err = unread().Select("COALESCE(SUM(repeat_count), 0)").Scan(&total).Error; err != nil {
		return
	}
	if err = unread().Where("severity = ?", models.SeverityHigh).
		Select("COALESCE(SUM(repeat_count), 0)").Scan(&high).Error; err != nil {
		return
	}
	err = unread().Order("created_at DESC, id DESC").Limit(limit).Find(&recent).Error
	return
}

// MarkRead 将指定事件标记为已读
func (r *SecurityEventRepository) MarkRead(ids []uint) (int64, error) {
	if len(ids) == 0 {
		return 0, nil
	}
	// read 是 MySQL 保留字，列名交给 ORM 加引号
	res := r.db.Model(&models.SecurityEvent{}).Where("id IN ?", ids).
		Updates(map[string]interface{}{"read": true})
	return res.RowsAffected, res.Error
}

// MarkAllRead 清空未读标记
func (r *SecurityEventRepository) MarkAllRead() (int64, error) {
	res := r.db.Model(&models.SecurityEvent{}).
		Where(map[string]interface{}{"read": false}).
		Updates(map[string]interface{}{"read": true})
	return res.RowsAffected, res.Error
}

// CountBySeverity 各严重级别事件总数（按 repeat_count 加权，合并前后口径一致）
func (r *SecurityEventRepository) CountBySeverity() (total, high, medium, low int64, err error) {
	if err = r.db.Model(&models.SecurityEvent{}).
		Select("COALESCE(SUM(repeat_count), 0)").Scan(&total).Error; err != nil {
		return
	}
	rows := []struct {
		Severity string
		N        int64
	}{}
	if err = r.db.Model(&models.SecurityEvent{}).
		Select("severity, COALESCE(SUM(repeat_count), 0) as n").
		Group("severity").
		Find(&rows).Error; err != nil {
		return
	}
	for _, row := range rows {
		switch row.Severity {
		case models.SeverityHigh:
			high = row.N
		case models.SeverityMedium:
			medium = row.N
		case models.SeverityLow:
			low = row.N
		}
	}
	return
}

// EventsInRange 取时间范围（可为空）内指定级别的全部事件
func (r *SecurityEventRepository) EventsInRange(from, to time.Time, severities []string) ([]models.SecurityEvent, error) {
	q := r.db.Model(&models.SecurityEvent{})
	if len(severities) > 0 {
		q = q.Where("severity IN ?", severities)
	}
	if !from.IsZero() {
		q = q.Where("created_at >= ?", from)
	}
	if !to.IsZero() {
		q = q.Where("created_at < ?", to)
	}
	var list []models.SecurityEvent
	err := q.Order("created_at DESC, id DESC").Find(&list).Error
	return list, err
}
