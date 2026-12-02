package openapi

import (
	"path/filepath"
	"testing"
	"time"

	"fuzhan/internal/appmeta"
	"fuzhan/internal/models"
	"fuzhan/internal/repositories"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
)

// newAuditTestWriter 构造一个落 SQLite 的审计写入器（不启动后台 worker，直接驱动 writeBatch）
func newAuditTestWriter(t *testing.T) (*ApiKeyAuditWriter, *gorm.DB) {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "audit.db")), &gorm.Config{})
	if err != nil {
		t.Fatalf("打开测试库失败: %v", err)
	}
	if err := db.AutoMigrate(&models.ApiKeyCallLog{}, &appmeta.AppMeta{}); err != nil {
		t.Fatalf("建表失败: %v", err)
	}
	models.EnsureApiKeyCallLogIndexes(db)
	w := NewApiKeyAuditWriter(repositories.NewApiKeyCallRepository(db), 1, 16)
	t.Cleanup(func() {
		w.Stop()
		if sqlDB, derr := db.DB(); derr == nil {
			_ = sqlDB.Close()
		}
	})
	return w, db
}

func auditRec(path string, at time.Time, durationMs int64, requestID string) *models.ApiKeyCallLog {
	return &models.ApiKeyCallLog{
		ApiKeyID:   1,
		KeyID:      "aabbccdd",
		KeyName:    "test",
		UserID:     1,
		Method:     "GET",
		Path:       path,
		ClientIP:   "10.0.0.1",
		StatusCode: 200,
		DurationMs: durationMs,
		Result:     models.ApiKeyCallResultSuccess,
		RequestID:  requestID,
		CreatedAt:  at,
	}
}

// TestApiKeyAuditWriteBatchMergesRepeatedCalls 同一窗口内的相同调用应累加到一行，而不是逐条落库
func TestApiKeyAuditWriteBatchMergesRepeatedCalls(t *testing.T) {
	w, db := newAuditTestWriter(t)

	base := time.Now().UTC()
	for i := 0; i < 3; i++ {
		if err := w.writeBatch([]*models.ApiKeyCallLog{
			auditRec("/api/v1/open/files/list", base.Add(time.Duration(i)*time.Millisecond), 10*int64(i+1), "req"),
		}); err != nil {
			t.Fatalf("第 %d 次写入失败: %v", i+1, err)
		}
	}

	var rows []models.ApiKeyCallLog
	if err := db.Order("id").Find(&rows).Error; err != nil {
		t.Fatalf("查询失败: %v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("同窗口内 3 次相同调用应合并为 1 行，实际 %d 行", len(rows))
	}
	if rows[0].RepeatCount != 3 {
		t.Fatalf("重复次数应为 3，实际 %d", rows[0].RepeatCount)
	}
	if rows[0].DurationMs != 20 {
		t.Fatalf("耗时应为三次的平均值 20ms，实际 %dms", rows[0].DurationMs)
	}
	if !rows[0].LastSeenAt.Equal(base.Add(2 * time.Millisecond)) {
		t.Fatalf("末次时间应为最后一次调用时间，实际 %v", rows[0].LastSeenAt)
	}
}

// TestWriteBatch_回退累加成功不返回错误 进程重启后缓存为空、同窗口行已存在时，
// 插入会撞唯一约束改走回退累加；回退成功后这批记录已落库，本批不能再返回错误，
// 否则应急文件会被保留并重复回灌，把 repeat_count 重复累加。
func TestWriteBatch_回退累加成功不返回错误(t *testing.T) {
	w, db := newAuditTestWriter(t)
	base := time.Now().UTC()

	// 1) 直接落一行，模拟「行已存在」而写入器缓存为空
	existing := auditRec("/api/v1/open/files/list", base, 10, "req-old")
	if err := w.repo.CreateBatch([]*models.ApiKeyCallLog{existing}); err != nil {
		t.Fatalf("预置合并行失败: %v", err)
	}
	if n := w.cache.Len(); n != 0 {
		t.Fatalf("预置行后写入器缓存应为空，实际 %d 条", n)
	}

	// 2) 写入同签名记录：插入必然撞唯一约束，走回退累加
	rec := auditRec("/api/v1/open/files/list", base.Add(time.Millisecond), 30, "req-new")
	if err := w.writeBatch([]*models.ApiKeyCallLog{rec}); err != nil {
		t.Fatalf("回退累加成功时不应返回错误，实际: %v", err)
	}

	// 3) 仍是一行，且重复次数为两条之和
	var rows []models.ApiKeyCallLog
	if err := db.Order("id").Find(&rows).Error; err != nil {
		t.Fatalf("查询失败: %v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("应仍为 1 行合并记录，实际 %d 行", len(rows))
	}
	if rows[0].RepeatCount != 2 {
		t.Fatalf("重复次数应为两条之和 2，实际 %d", rows[0].RepeatCount)
	}
}

// TestApiKeyAuditWriteBatchSeparatesDifferentSignatures 不同调用或不同窗口应各占一行
func TestApiKeyAuditWriteBatchSeparatesDifferentSignatures(t *testing.T) {
	w, db := newAuditTestWriter(t)

	base := time.Now().UTC()
	batch := []*models.ApiKeyCallLog{
		auditRec("/api/v1/open/files/list", base, 5, "r1"),
		auditRec("/api/v1/open/files/list", base.Add(time.Millisecond), 5, "r2"),
		auditRec("/api/v1/open/files/search", base, 5, "r3"),
		auditRec("/api/v1/open/files/list", base.Add(models.LogDedupWindow), 5, "r4"),
	}
	if err := w.writeBatch(batch); err != nil {
		t.Fatalf("写入失败: %v", err)
	}

	var rows []models.ApiKeyCallLog
	if err := db.Order("id").Find(&rows).Error; err != nil {
		t.Fatalf("查询失败: %v", err)
	}
	// 期望：list+窗口1（2 次合并）、search+窗口1、list+窗口2
	if len(rows) != 3 {
		t.Fatalf("应落 3 行，实际 %d 行", len(rows))
	}
	if rows[0].RepeatCount != 2 {
		t.Fatalf("同窗口的两条 list 调用应合并为 2 次，实际 %d", rows[0].RepeatCount)
	}
}
