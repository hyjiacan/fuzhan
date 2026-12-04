package models

import (
	"time"

	"gorm.io/gorm"

	"fuzhan/internal/appmeta"
)

// ReferrerVisit 外部引流来源统计（页面访问级）。
//
// 口径：
//   - 只统计「外部系统」引流——引用页 host 非空且不等于本站 host；
//     站内跳转与直接访问（无 referrer）一律不入库，避免把自家页面算成引流。
//   - 粒度 = IP + UTC 日期 + 来源站点，同一来源站点同一天同一 IP 只保留一行并累加 Hits，
//     因此表规模有界（站点数 × 日活 IP 数），不会随页面浏览量线性膨胀。
type ReferrerVisit struct {
	ID        uint      `gorm:"primaryKey" json:"id"`
	VisitDate string    `gorm:"size:10;not null;default:''" json:"visit_date"` // UTC 日期 YYYY-MM-DD
	Host      string    `gorm:"size:255;not null;default:''" json:"host"`      // 来源站点域名（小写，不含端口）
	IP        string    `gorm:"size:45;not null;default:''" json:"ip"`         // 访客 IP
	Path      string    `gorm:"size:512" json:"path"`                          // 落地路径（站内页面路径）
	Hits      int64     `gorm:"not null;default:0" json:"hits"`                // 该来源在该日的访问次数
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// TableName 指定表名
func (ReferrerVisit) TableName() string {
	return "referrer_visits"
}

// indexMetaKeyReferrerVisits 索引定义的 meta 版本键
const indexMetaKeyReferrerVisits = "indexes.referrer_visits"

// EnsureReferrerVisitIndexes 创建引流统计表索引（命名格式：idx__{table}__{col1}_{col2}_...）。
// 幂等：索引定义变化时必须递增版本 token，否则整体跳过。
func EnsureReferrerVisitIndexes(db *gorm.DB) {
	appmeta.RunOnce(db, indexMetaKeyReferrerVisits, indexMetaTokenIndexesV2, func() error {
		// 去重：同一天同一来源站点同一 IP 只有一行，重复上报命中后累加 hits
		createIndexIfMissing(db, &ReferrerVisit{}, "idx__referrer_visits__date_host_ip", true, "visit_date", "host", "ip")
		// 统计：按日期范围过滤 + 按 host 聚合
		createIndexIfMissing(db, &ReferrerVisit{}, "idx__referrer_visits__date_host", false, "visit_date", "host")
		return nil
	})
}
