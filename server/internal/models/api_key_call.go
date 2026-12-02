package models

import (
	"strconv"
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
//
// 高频调用不再逐条落库：同一合并窗口（models.LogDedupWindow）内签名一致的调用
// 合并为一行，repeat_count 记录真实调用次数，created_at 为首见时间、last_seen_at 为末次时间。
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
	DurationMs int64     `json:"duration_ms"`               // 耗时（毫秒，多次合并后为平均值）
	Result     string    `gorm:"size:16" json:"result"`     // success / denied
	Reason     string    `gorm:"size:255" json:"reason"`    // 拒绝原因（仅 denied）
	RequestID  string    `gorm:"size:64" json:"request_id"` // 请求 ID，便于与日志关联（合并后为末次请求）
	// DedupKey 合并键（签名 + 窗口序号的 SHA-1，40 位十六进制），唯一索引。
	// 历史存量行为 NULL（列可空），不参与合并。
	DedupKey string `gorm:"size:64" json:"-"`
	// RepeatCount 本行代表的实际调用次数（>=1）
	RepeatCount int64 `gorm:"not null;default:1" json:"repeat_count"`
	// LastSeenAt 本行代表的最后一次调用时间（>= created_at）
	LastSeenAt time.Time `json:"last_seen_at"`
	CreatedAt  time.Time `json:"created_at"`
}

// TableName 指定表名
func (ApiKeyCallLog) TableName() string {
	return "api_key_call_logs"
}

// NormalizeMerge 补齐合并相关字段（写库前调用，幂等）。
// 无论记录来自实时提交还是应急文件回灌，都会在落库前重算合并键，
// 保证同一窗口内的相同调用落在同一个键上。
func (l *ApiKeyCallLog) NormalizeMerge() {
	if l.CreatedAt.IsZero() {
		l.CreatedAt = time.Now().UTC()
	}
	if l.RepeatCount <= 0 {
		l.RepeatCount = 1
	}
	if l.LastSeenAt.IsZero() {
		l.LastSeenAt = l.CreatedAt
	}
	l.DedupKey = logDedupKey([]string{
		strconv.FormatUint(uint64(l.ApiKeyID), 10),
		l.KeyID,
		l.KeyName,
		strconv.FormatUint(uint64(l.UserID), 10),
		l.Method,
		l.Path,
		l.Query,
		l.ClientIP,
		strconv.Itoa(l.StatusCode),
		l.Result,
		l.Reason,
	}, l.CreatedAt)
}

// EnsureApiKeyCallLogIndexes 创建 API Key 调用审计表索引（命名格式：idx__{table}__{col1}_{col2}_...）
// 幂等：仅在索引缺失时创建；索引定义变化时必须递增版本号。
func EnsureApiKeyCallLogIndexes(db *gorm.DB) {
	appmeta.RunOnce(db, indexMetaKeyApiKeyCallLogs, indexMetaTokenIndexesV8, func() error {
		// 按 Key 倒序查看调用流水：WHERE key_id = ? ORDER BY created_at DESC
		createIndexIfMissing(db, &ApiKeyCallLog{}, "idx__api_key_call_logs__key_id_created_at", false, "key_id", "created_at")
		// 保留期清理与全局倒序查看：WHERE created_at < ? / ORDER BY created_at DESC
		createIndexIfMissing(db, &ApiKeyCallLog{}, "idx__api_key_call_logs__created_at", false, "created_at")
		// 重复合并：同一窗口内的相同调用按合并键落成一行（唯一约束保证不会重复插入）
		createIndexIfMissing(db, &ApiKeyCallLog{}, "idx__api_key_call_logs__dedup_key", true, "dedup_key")
		return nil
	})
}
