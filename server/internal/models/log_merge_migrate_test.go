package models

import (
	"database/sql"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
)

// TestLogMergeAutoMigrateKeepsLegacyRows 升级兼容性：存量库（无合并列）加列后
// 历史行必须能正常读取（repeat_count 回填 1、last_seen_at 为空），且唯一索引可以建成。
func TestLogMergeAutoMigrateKeepsLegacyRows(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatalf("打开测试库失败: %v", err)
	}
	// 模拟升级前的旧表结构（不含 dedup_key / repeat_count / last_seen_at）
	if err := db.Exec(`CREATE TABLE api_key_call_logs (
		id integer primary key autoincrement,
		api_key_id integer, key_id varchar(32), key_name varchar(128), user_id integer,
		method varchar(16), path varchar(512), query varchar(512), client_ip varchar(64),
		status_code integer, duration_ms integer, result varchar(16), reason varchar(255),
		request_id varchar(64), created_at datetime)`).Error; err != nil {
		t.Fatalf("建旧表失败: %v", err)
	}
	if err := db.Exec(`INSERT INTO api_key_call_logs (key_id, path, result) VALUES ('aabbccdd','/x','success')`).Error; err != nil {
		t.Fatalf("写入存量行失败: %v", err)
	}

	if err := db.AutoMigrate(&ApiKeyCallLog{}); err != nil {
		t.Fatalf("自动迁移失败: %v", err)
	}
	EnsureApiKeyCallLogIndexes(db)

	var rows []ApiKeyCallLog
	if err := db.Find(&rows).Error; err != nil {
		t.Fatalf("读取存量行失败: %v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("存量行数应为 1，实际 %d", len(rows))
	}
	if rows[0].RepeatCount != 1 {
		t.Fatalf("存量行 repeat_count 应回填为 1，实际 %d", rows[0].RepeatCount)
	}
	if !rows[0].LastSeenAt.IsZero() {
		t.Fatalf("存量行 last_seen_at 应为空，实际 %v", rows[0].LastSeenAt)
	}

	// 存量行 dedup_key 为 NULL，唯一索引允许多个 NULL；新行按合并键可正常插入
	newRec := func() *ApiKeyCallLog {
		rec := &ApiKeyCallLog{KeyID: "aabbccdd", Path: "/x", CreatedAt: time.Now().UTC()}
		rec.NormalizeMerge()
		return rec
	}
	first := newRec()
	if err := db.Create(first).Error; err != nil {
		t.Fatalf("写入合并行失败: %v", err)
	}
	if first.DedupKey == "" {
		t.Fatal("合并键不应为空")
	}
	if err := db.Create(newRec()).Error; err == nil {
		t.Fatal("同一合并键重复插入应被唯一索引拒绝")
	}

	// 空值扫描兜底：last_seen_at 为 NULL 的行也可以写入后回读
	var got ApiKeyCallLog
	if err := db.Where("id = ?", rows[0].ID).Take(&got).Error; err != nil {
		t.Fatalf("回读存量行失败: %v", err)
	}
	var nullCheck sql.NullTime
	if err := db.Raw("SELECT last_seen_at FROM api_key_call_logs WHERE id = ?", rows[0].ID).Scan(&nullCheck).Error; err != nil {
		t.Fatalf("校验存量行 last_seen_at 失败: %v", err)
	}
	if nullCheck.Valid {
		t.Fatalf("存量行 last_seen_at 应为 NULL，实际 %v", nullCheck.Time)
	}
}
