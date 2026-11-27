package models

import "time"

// 消息受众：admin 为系统类消息（仅管理员可见），user 为用户本人相关消息。
const (
	MessageAudienceAdmin = "admin"
	MessageAudienceUser  = "user"
)

// 消息级别
const (
	MessageLevelInfo     = "info"
	MessageLevelWarning  = "warning"
	MessageLevelCritical = "critical"
)

// 消息分类
const (
	MessageCategoryStorageAlert = "storage_alert" // 存储使用率告警
	MessageCategorySecurity     = "security"      // 高危安全事件
	MessageCategoryURLDownload  = "url_download"  // URL 下载任务结果
	MessageCategoryQuota        = "quota"         // 配额相关
	MessageCategoryAccount      = "account"       // 账号变动
)

// Message 消息中心的统一消息记录。
// 广播消息（Audience=admin）由所有管理员共享同一条已读状态；
// 个人消息（Audience=user）按 UserID 隔离，仅本人可见。
// DedupKey 非空时，窗口期内的同键消息聚合为一条（Count 累加、刷新 LastSeenAt），避免告警风暴刷屏。
type Message struct {
	ID       uint   `gorm:"primaryKey" json:"id"`
	Category string `gorm:"size:32;not null;index:idx__messages__category_created_at,priority:1" json:"category"`
	Level    string `gorm:"size:16;not null;default:info" json:"level"`
	Audience string `gorm:"size:16;not null;default:admin;index:idx__messages__audience_user_read_created_at,priority:1" json:"audience"`
	UserID   string `gorm:"column:user_id;size:36;not null;default:'';index:idx__messages__audience_user_read_created_at,priority:2" json:"user_id,omitempty"`
	Title    string `gorm:"size:255;not null" json:"title"`
	Content  string `gorm:"type:text" json:"content"`
	Link     string `gorm:"size:512" json:"link,omitempty"`
	// DedupKey 聚合键；为空表示不聚合
	DedupKey   string    `gorm:"column:dedup_key;size:255;not null;default:'';index:idx__messages__dedup_key_last_seen_at,priority:1" json:"-"`
	Count      int       `gorm:"not null;default:1" json:"count"`
	LastSeenAt time.Time `gorm:"column:last_seen_at;index:idx__messages__dedup_key_last_seen_at,priority:2" json:"last_seen_at"`
	Read       bool      `gorm:"column:is_read;not null;default:false;index:idx__messages__audience_user_read_created_at,priority:3" json:"read"`
	CreatedAt  time.Time `gorm:"index:idx__messages__audience_user_read_created_at,priority:4;index:idx__messages__category_created_at,priority:2" json:"created_at"`
	UpdatedAt  time.Time `json:"updated_at"`
}

// TableName 指定表名
func (Message) TableName() string {
	return "messages"
}
