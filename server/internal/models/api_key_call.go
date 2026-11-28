package models

import (
	"time"

	"gorm.io/gorm"

	"fuzhan/internal/appmeta"
)

// indexMetaKeyApiKeyCallLogs API Key 调用审计表索引版本门控键
const indexMetaKeyApiKeyCallLogs = "indexes.api_key_call_logs"

// API Key 调用审计结果
const (
	// ApiKeyCallResultSuccess 调用成功（HTTP 状态码 < 400）
	ApiKeyCallResultSuccess = "success"
	// ApiKeyCallResultDenied 调用被拒绝（鉴权失败、scope/路径/来源 IP 不通过等）
	ApiKeyCallResultDenied = "denied"
)

// ApiKeyCallLog API Key 调用审计明细
//
// 每次以 API Key 身份访问 Open API / MCP 都记录一条，含被拒绝的请求。
// Key 被删除后历史审计仍保留（key_id/key_name 为写入时快照）。
type ApiKeyCallLog struct {
	ID         uint      `gorm:"primaryKey" json:"id"`
	ApiKeyID   uint      `json:"api_key_id"`            // 关联 api_keys.id；鉴权失败（未识别 Key）时为 0
	KeyID      string    `gorm:"size:32" json:"key_id"` // Key 公开标识（8 位 hex）
	KeyName    string    `gorm:"size:128" json:"key_name"`
	UserID     uint      `json:"user_id"`                   // Key 所属用户
	Method     string    `gorm:"size:16" json:"method"`     // HTTP 方法
	Path       string    `gorm:"size:512" json:"path"`      // 请求路径
	Query      string    `gorm:"size:512" json:"query"`     // 查询串（不含敏感凭证）
	ClientIP   string    `gorm:"size:64" json:"client_ip"`  // 来源 IP
	StatusCode int       `json:"status_code"`               // HTTP 状态码
	DurationMs int64     `json:"duration_ms"`               // 耗时（毫秒）
	Result     string    `gorm:"size:16" json:"result"`     // success / denied
	Reason     string    `gorm:"size:255" json:"reason"`    // 拒绝原因（仅 denied）
	RequestID  string    `gorm:"size:64" json:"request_id"` // 请求 ID，便于与日志关联
	CreatedAt  time.Time `json:"created_at"`
}

// TableName 指定表名
func (ApiKeyCallLog) TableName() string {
	return "api_key_call_logs"
}

// EnsureApiKeyCallLogIndexes 创建 API Key 调用审计表索引（命名格式：idx__{table}__{col1}_{col2}_...）
// 幂等：仅在索引缺失时创建；索引定义变化时必须递增版本号。
func EnsureApiKeyCallLogIndexes(db *gorm.DB) {
	appmeta.RunOnce(db, indexMetaKeyApiKeyCallLogs, indexMetaTokenIndexesV2, func() error {
		// 按 Key 倒序查看调用流水：WHERE key_id = ? ORDER BY created_at DESC
		createIndexIfMissing(db, &ApiKeyCallLog{}, "idx__api_key_call_logs__key_id_created_at", false, "key_id", "created_at")
		// 保留期清理与全局倒序查看：WHERE created_at < ? / ORDER BY created_at DESC
		createIndexIfMissing(db, &ApiKeyCallLog{}, "idx__api_key_call_logs__created_at", false, "created_at")
		return nil
	})
}
