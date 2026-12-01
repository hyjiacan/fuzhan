package models

import (
	"time"

	"gorm.io/gorm"

	"fuzhan/internal/appmeta"
)

// 客户端降级/卡顿埋点的事件类型（event 取值）
const (
	LiteFallbackEventShown     = "prompt_shown"     // 降级/卡顿提示已展示
	LiteFallbackEventAutoJump  = "auto_jump"        // 按用户偏好自动跳转
	LiteFallbackEventSwitch    = "switch_confirmed" // 用户手动确认切换
	LiteFallbackEventDismissed = "dismissed"        // 用户在卡顿弹框中选「暂不」
	LiteFallbackEventStay      = "stay"             // 用户在守卫提示层选「留在完整版」
	LiteFallbackEventRetry     = "retry"            // 用户选择刷新重试
	LiteFallbackEventPref      = "pref_changed"     // 用户勾选/取消「下次自动跳转」
)

// LiteFallbackEvent 客户端降级/卡顿埋点。
// 用于量化「跳转简洁模式」提示的触发频次、用户接受率与卡顿判定的误报水平：
// shown 为分母，switch_confirmed/dismissed 构成用户决策分布，auto_jump 为已授权自动跳转。
// 同一会话（session_id）的同类事件只记一次（唯一索引 + OnConflict DoNothing），
// 因此计数口径是「会话次数」而非「页面加载次数」。
type LiteFallbackEvent struct {
	ID           uint      `gorm:"primaryKey" json:"id"`
	SessionID    string    `gorm:"size:64;not null;default:''" json:"session_id"` // 匿名会话标识（前端 sessionStorage）
	Reason       string    `gorm:"size:32;not null;default:''" json:"reason"`     // 降级原因 code：cap/nomodule/ua/asset/chunk/runtime/timeout/jank
	Kind         string    `gorm:"size:16" json:"kind"`                           // 原因分类：浏览器兼容 / 资源加载 / 性能
	Event        string    `gorm:"size:24;not null;default:''" json:"event"`      // 事件类型，见 LiteFallbackEvent* 常量
	Confidence   string    `gorm:"size:8" json:"confidence"`                      // 卡顿判定置信度：high/medium（其它原因为空）
	BlockCount   int       `gorm:"not null;default:0" json:"block_count"`         // 卡顿判定：窗口内阻塞次数
	BlockMaxMs   int       `gorm:"not null;default:0" json:"block_max_ms"`        // 卡顿判定：单次最长阻塞（毫秒）
	BlockTotalMs int       `gorm:"not null;default:0" json:"block_total_ms"`      // 卡顿判定：累计阻塞（毫秒）
	Detail       string    `gorm:"size:512" json:"detail"`                        // 具体证据：缺失 API 列表 / 加载失败的资源 / 判定依据
	AutoJump     bool      `gorm:"not null;default:false" json:"auto_jump"`       // 本次事件发生时是否处于「自动跳转」状态
	Pref         string    `gorm:"size:8" json:"pref"`                            // 发生时的自动跳转偏好：yes/no/空
	ClientIP     string    `gorm:"size:45" json:"client_ip"`                      // 源 IP
	UserAgent    string    `gorm:"size:512" json:"user_agent"`                    // 客户端 UA
	CreatedAt    time.Time `gorm:"index" json:"created_at"`                       // 事件时间（UTC）
}

// TableName 指定表名
func (LiteFallbackEvent) TableName() string {
	return "lite_fallback_events"
}

// indexMetaKeyLiteFallbackEvents 索引定义的 meta 版本键
const indexMetaKeyLiteFallbackEvents = "indexes.lite_fallback_events"

// EnsureLiteFallbackEventIndexes 创建降级埋点表索引（命名格式：idx__{table}__{col1}_{col2}_...）。
// 幂等：索引定义变化时必须递增版本 token，否则整体跳过。
func EnsureLiteFallbackEventIndexes(db *gorm.DB) {
	appmeta.RunOnce(db, indexMetaKeyLiteFallbackEvents, indexMetaTokenIndexesV2, func() error {
		// 统计按时间范围过滤 + 按 (reason, event) 分组
		createIndexIfMissing(db, &LiteFallbackEvent{}, "idx__lite_fallback_events__created_reason_event", false, "created_at", "reason", "event")
		// 去重：同一会话的同类事件只保留一条（前端重复上报/刷新重发不会放大计数）
		createIndexIfMissing(db, &LiteFallbackEvent{}, "idx__lite_fallback_events__session_reason_event", true, "session_id", "reason", "event")
		return nil
	})
}
