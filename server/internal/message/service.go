// Package message 提供系统消息中心：统一收纳系统告警、安全事件与用户侧事务消息。
//
// 消息分两类受众：
//   - admin：系统类消息（存储告警、高危安全事件），所有管理员共享同一条已读状态；
//   - user：个人消息（URL 下载任务结果、配额拒绝、账号变动），按 user_id 隔离，仅本人可见。
//
// 写入支持聚合：DedupKey 非空且窗口期内出现同键消息时合并为一条（累加 Count、
// 刷新 LastSeenAt 并重新置为未读），避免告警风暴把消息列表刷爆。
package message

import (
	"errors"
	"sync"
	"time"

	"fuzhan/internal/models"
	"fuzhan/internal/utils"
	"fuzhan/internal/webhook"

	"gorm.io/gorm"
)

// 默认配置值（配置项缺失时使用）。
const (
	DefaultDedupWindowMinutes = 5
	DefaultRetentionDays      = 90
)

// Scope 消息可见范围。
type Scope struct {
	Audience string
	UserID   string
}

// AdminScope 管理员（系统类消息）范围。
func AdminScope() Scope {
	return Scope{Audience: models.MessageAudienceAdmin}
}

// UserScope 指定登录用户的个人消息范围。
func UserScope(userID string) Scope {
	return Scope{Audience: models.MessageAudienceUser, UserID: userID}
}

// Query 消息列表查询条件。
type Query struct {
	Page       int
	PageSize   int
	Category   string
	UnreadOnly bool
}

// Summary 未读汇总。
type Summary struct {
	Unread     int64            `json:"unread"`
	ByCategory map[string]int64 `json:"by_category"`
}

// Service 消息中心读写服务。
type Service struct {
	db          *gorm.DB
	dedupWindow time.Duration
	retention   time.Duration
}

// NewService 创建消息服务。dedupWindow/retention 为 0 时使用默认值。
func NewService(db *gorm.DB, dedupWindow, retention time.Duration) *Service {
	if dedupWindow <= 0 {
		dedupWindow = DefaultDedupWindowMinutes * time.Minute
	}
	if retention <= 0 {
		retention = DefaultRetentionDays * 24 * time.Hour
	}
	return &Service{db: db, dedupWindow: dedupWindow, retention: retention}
}

// publishConfig 发布选项内部状态。
type publishConfig struct {
	skipWebhook bool
}

// PublishOption 发布选项。
type PublishOption func(*publishConfig)

// WithoutWebhook 跳过 message.created Webhook 派发。
// 触发方已有专属事件（如 storage.alert、security.event）时使用，避免同一事件重复推送。
func WithoutWebhook() PublishOption {
	return func(c *publishConfig) { c.skipWebhook = true }
}

// Publish 写入一条消息。返回 created 表示是否新建（false 表示命中聚合窗口被合并）。
func (s *Service) Publish(msg *models.Message, opts ...PublishOption) (bool, error) {
	if msg == nil {
		return false, nil
	}
	cfg := publishConfig{}
	for _, opt := range opts {
		opt(&cfg)
	}

	now := utils.Now()
	if msg.CreatedAt.IsZero() {
		msg.CreatedAt = now
	}
	msg.LastSeenAt = now
	if msg.Count <= 0 {
		msg.Count = 1
	}
	if msg.Level == "" {
		msg.Level = models.MessageLevelInfo
	}
	if msg.Audience == "" {
		msg.Audience = models.MessageAudienceAdmin
	}

	if msg.DedupKey != "" {
		var existing models.Message
		err := s.db.Where("dedup_key = ? AND audience = ? AND user_id = ? AND last_seen_at >= ?",
			msg.DedupKey, msg.Audience, msg.UserID, now.Add(-s.dedupWindow)).
			Order("last_seen_at DESC").First(&existing).Error
		if err == nil {
			updates := map[string]interface{}{
				"count":        existing.Count + 1,
				"last_seen_at": now,
				"title":        msg.Title,
				"content":      msg.Content,
				"level":        msg.Level,
				"link":         msg.Link,
				"is_read":      false,
				"updated_at":   now,
			}
			if err := s.db.Model(&models.Message{}).Where("id = ?", existing.ID).Updates(updates).Error; err != nil {
				return false, err
			}
			return false, nil
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return false, err
		}
	}

	if err := s.db.Create(msg).Error; err != nil {
		return false, err
	}

	if !cfg.skipWebhook && webhook.Enabled() {
		webhook.Dispatch(webhook.EventMessage, "message", map[string]interface{}{
			"id":       msg.ID,
			"category": msg.Category,
			"level":    msg.Level,
			"audience": msg.Audience,
			"title":    msg.Title,
			"content":  msg.Content,
			"link":     msg.Link,
		})
	}
	return true, nil
}

// applyScope 为查询附加可见范围过滤。
func applyScope(db *gorm.DB, scope Scope) *gorm.DB {
	if scope.Audience == models.MessageAudienceAdmin {
		return db.Where("audience = ?", models.MessageAudienceAdmin)
	}
	return db.Where("audience = ? AND user_id = ?", models.MessageAudienceUser, scope.UserID)
}

// List 分页查询消息，并返回未读汇总。
func (s *Service) List(scope Scope, q Query) ([]models.Message, int64, Summary, error) {
	summary, err := s.UnreadCount(scope)
	if err != nil {
		return nil, 0, Summary{}, err
	}

	base := applyScope(s.db.Model(&models.Message{}), scope)
	if q.Category != "" {
		base = base.Where("category = ?", q.Category)
	}
	if q.UnreadOnly {
		base = base.Where("is_read = ?", false)
	}

	var total int64
	if err := base.Count(&total).Error; err != nil {
		return nil, 0, summary, err
	}

	page := q.Page
	if page < 1 {
		page = 1
	}
	pageSize := q.PageSize
	if pageSize <= 0 {
		pageSize = 20
	}
	if pageSize > 100 {
		pageSize = 100
	}

	var items []models.Message
	if err := base.Order("last_seen_at DESC, id DESC").
		Offset((page - 1) * pageSize).Limit(pageSize).
		Find(&items).Error; err != nil {
		return nil, 0, summary, err
	}
	return items, total, summary, nil
}

// UnreadCount 统计当前范围下的未读数量（总数 + 按分类）。
func (s *Service) UnreadCount(scope Scope) (Summary, error) {
	summary := Summary{ByCategory: map[string]int64{}}
	base := applyScope(s.db.Model(&models.Message{}), scope).Where("is_read = ?", false)

	var total int64
	if err := base.Count(&total).Error; err != nil {
		return summary, err
	}
	summary.Unread = total

	type categoryCount struct {
		Category string
		Total    int64
	}
	var rows []categoryCount
	if err := base.Select("category, COUNT(*) AS total").Group("category").Scan(&rows).Error; err != nil {
		return summary, err
	}
	for _, row := range rows {
		summary.ByCategory[row.Category] = row.Total
	}
	return summary, nil
}

// MarkRead 标记消息为已读。all 为 true 时按范围（可再按 category 收窄）全部标记。
func (s *Service) MarkRead(scope Scope, ids []uint, all bool, category string) error {
	query := applyScope(s.db.Model(&models.Message{}), scope)
	if all {
		query = query.Where("is_read = ?", false)
		if category != "" {
			query = query.Where("category = ?", category)
		}
		return query.Update("is_read", true).Error
	}
	if len(ids) == 0 {
		return nil
	}
	// 仅允许标记本范围内的消息；id 越权时不会命中任何行。
	return query.Where("id IN ?", ids).Update("is_read", true).Error
}

// MergeAnonymous 将匿名（未登录）期间产生的个人消息归属到登录用户。
func (s *Service) MergeAnonymous(anonymousID, userID string) error {
	if anonymousID == "" || userID == "" || anonymousID == userID {
		return nil
	}
	return s.db.Model(&models.Message{}).
		Where("audience = ? AND user_id = ?", models.MessageAudienceUser, anonymousID).
		Update("user_id", userID).Error
}

// Cleanup 清理超过保留期的消息，返回删除条数。
func (s *Service) Cleanup() (int64, error) {
	deadline := utils.Now().Add(-s.retention)
	res := s.db.Where("last_seen_at < ?", deadline).Delete(&models.Message{})
	return res.RowsAffected, res.Error
}

// Retention 返回消息保留期。
func (s *Service) Retention() time.Duration {
	return s.retention
}

var (
	defaultServiceMu sync.RWMutex
	defaultService   *Service
)

// SetDefaultService 注入进程级默认消息服务（启动阶段调用一次）。
func SetDefaultService(svc *Service) {
	defaultServiceMu.Lock()
	defaultService = svc
	defaultServiceMu.Unlock()
}

// PublishDefault 使用进程级默认服务发布消息。
// 未初始化（如单元测试或服务已停止）时静默跳过，调用方无需关心消息中心是否可用。
func PublishDefault(msg *models.Message, opts ...PublishOption) {
	svc := getDefaultService()
	if svc == nil {
		return
	}
	if _, err := svc.Publish(msg, opts...); err != nil {
		utils.Warn("写入系统消息失败", utils.String("category", msg.Category), utils.Err(err))
	}
}

// getDefaultService 读取进程级默认消息服务（可能为 nil）。
func getDefaultService() *Service {
	defaultServiceMu.RLock()
	defer defaultServiceMu.RUnlock()
	return defaultService
}
