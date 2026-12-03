package models

import (
	"strconv"
	"time"

	"gorm.io/gorm"

	"fuzhan/internal/appmeta"
)

// 安全事件严重级别
const (
	SeverityHigh   = "high"   // 高危：需管理员关注（暴破锁定、路径穿越、越权绕过等）
	SeverityMedium = "medium" // 中危：可疑但不一定恶意（单次 401/403/登录失败）
	SeverityLow    = "low"    // 低危：常规限流触发等
)

// 安全事件类型（event_type 取值）
const (
	EventAuthFailedLogin     = "auth.failed_login"     // 登录/注册失败达阈值（聚合）或管理员账号认证失败
	EventAuthLocked          = "auth.locked"           // 登录/注册失败达阈值被锁定（暴破缓解）
	EventAuthSpraying        = "auth.spraying"         // 同一 IP 多账号 / 同一账号多 IP 集中失败（喷洒/撞库）
	EventAuthSuspiciousLogin = "auth.suspicious_login" // 多次失败后从不同来源成功登录（疑似凭证撞库成功）
	EventAuthUnauthorized    = "auth.unauthorized"     // 越过认证边界的 401（管理接口/写操作/WebDAV 等）
	EventAccessForbidden     = "access.forbidden"      // 越权/禁止访问（403）
	EventRateLimited         = "rate.limited"          // 触发频率限制（429）
	EventCodeBruteForce      = "code.bruteforce"       // 无效分享/临时码/口令枚举达阈值被锁定
	EventDDoSSuspected       = "ddos.suspected"        // 疑似 DDoS/高频请求（已对该 IP 限流拦截）
)

// 命中的防护机制（guard 取值）
const (
	GuardAuth        = "auth"        // 认证/授权
	GuardAccessguard = "accessguard" // 访问防护（下载共享/临时码限流锁定）
	GuardWebDAV      = "webdav"      // WebDAV
	GuardFTP         = "ftp"         // FTP
	GuardDDoS        = "ddos"        // 高频/DDoS 检测
	GuardOpenAPI     = "openapi"     // 开放 API
	GuardMCP         = "mcp"         // MCP 服务
)

// SecurityEvent 安全事件记录
// 记录所有被识别为攻击/越权/异常的请求，支撑管理员或运维人员安全分析。
// 字段按 OWASP 日志指南设计，保证足够细、可关联、可追责。
//
// 攻击/扫描场景下同质事件会成片爆发：同一合并窗口（models.LogDedupWindow）内
// 签名一致的事件合并为一行，repeat_count 记录真实发生次数。
type SecurityEvent struct {
	ID         uint      `gorm:"primaryKey" json:"id"`
	EventType  string    `gorm:"size:64;not null" json:"event_type"`             // 事件类型，见 Event* 常量
	Severity   string    `gorm:"size:16;not null;default:low" json:"severity"`   // 严重级别 high/medium/low
	ClientIP   string    `gorm:"size:45;index" json:"client_ip"`                 // 源 IP
	Identity   string    `gorm:"size:64" json:"identity"`                        // 操作者身份（用户名 或 anonymous）
	Operation  string    `gorm:"size:64" json:"operation"`                       // 操作名称（如 auth.login、file.download）
	Target     string    `gorm:"size:512" json:"target"`                         // 操作对象（路径/分享码/用户名）
	HTTPMethod string    `gorm:"size:16" json:"http_method"`                     // HTTP 方法
	Path       string    `gorm:"size:1024" json:"path"`                          // 请求路径+查询串
	UserAgent  string    `gorm:"size:512" json:"user_agent"`                     // 客户端 UA
	StatusCode int       `gorm:"default:0" json:"status_code"`                   // HTTP 状态码
	Result     string    `gorm:"size:16;not null;default:failure" json:"result"` // success/failure
	Reason     string    `gorm:"size:512" json:"reason"`                         // 事件详情/错误描述
	RequestID  string    `gorm:"size:64;index" json:"request_id"`                // 关联同一波攻击的请求 ID（合并后为末次）
	Guard      string    `gorm:"size:64" json:"guard"`                           // 命中的防护机制
	Read       bool      `gorm:"not null;default:false;index" json:"read"`       // 管理员是否已读（评估提醒未读）
	// DedupKey 合并键（签名 + 窗口序号的 SHA-1，40 位十六进制），唯一索引。
	// 历史存量行为 NULL（列可空），不参与合并。
	DedupKey string `gorm:"size:64" json:"-"`
	// RepeatCount 本行代表的实际发生次数（>=1）
	RepeatCount int64 `gorm:"not null;default:1" json:"repeat_count"`
	// LastSeenAt 本行代表的最后一次发生时间（>= created_at）
	LastSeenAt time.Time `json:"last_seen_at"`
	CreatedAt  time.Time `gorm:"index" json:"created_at"` // 事件首见时间（UTC）
}

// TableName 指定表名
func (SecurityEvent) TableName() string {
	return "security_events"
}

// NormalizeMerge 补齐合并相关字段（写库前调用，幂等）。
// 无论记录来自实时提交还是应急文件回灌，都会在落库前重算合并键。
func (e *SecurityEvent) NormalizeMerge() {
	if e.CreatedAt.IsZero() {
		e.CreatedAt = time.Now().UTC()
	}
	if e.RepeatCount <= 0 {
		e.RepeatCount = 1
	}
	if e.LastSeenAt.IsZero() {
		e.LastSeenAt = e.CreatedAt
	}
	e.DedupKey = logDedupKey([]string{
		e.EventType,
		e.Severity,
		e.ClientIP,
		e.Identity,
		e.Operation,
		e.Target,
		e.HTTPMethod,
		e.Path,
		strconv.Itoa(e.StatusCode),
		e.Result,
		e.Reason,
		e.Guard,
	}, e.CreatedAt)
}

// EnsureSecurityEventIndexes 创建安全事件表索引（命名格式：idx__{table}__{col1}_{col2}_...）
// 幂等：仅在索引缺失时创建，交由 GORM Migrator 判定并跨库引用标识符。
// 通过 appmeta 版本门控：索引定义未变化时整体跳过；修改索引定义时必须递增版本号。
func EnsureSecurityEventIndexes(db *gorm.DB) {
	appmeta.RunOnce(db, indexMetaKeySecurityEvents, indexMetaTokenIndexesV8, func() error {
		// 未读高危事件查询：WHERE read=false AND severity=... ORDER BY created_at DESC
		createIndexIfMissing(db, &SecurityEvent{}, "idx__security_events__read_severity_created", false, "read", "severity", "created_at")
		// 重复合并：同一窗口内的相同事件按合并键落成一行（唯一约束保证不会重复插入）
		createIndexIfMissing(db, &SecurityEvent{}, "idx__security_events__dedup_key", true, "dedup_key")
		return nil
	})
}
