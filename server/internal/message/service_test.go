package message

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"fuzhan/internal/models"
)

// newTestDB 构建仅含 messages 表的临时库。
func newTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	dir := t.TempDir()
	db, err := gorm.Open(sqlite.Open(filepath.Join(dir, "test.db")), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		t.Fatalf("打开测试库失败: %v", err)
	}
	if err := db.AutoMigrate(&models.Message{}); err != nil {
		t.Fatalf("迁移失败: %v", err)
	}
	t.Cleanup(func() {
		if s, err := db.DB(); err == nil {
			_ = s.Close()
		}
	})
	return db
}

// TestPublishDedupWindow 同 DedupKey 在窗口期内应聚合为一条并累加次数。
func TestPublishDedupWindow(t *testing.T) {
	db := newTestDB(t)
	svc := NewService(db, 5*time.Minute, 90*24*time.Hour)

	msg := func(title string) *models.Message {
		return &models.Message{
			Category: models.MessageCategoryStorageAlert,
			Level:    models.MessageLevelWarning,
			Audience: models.MessageAudienceAdmin,
			Title:    title,
			DedupKey: "storage_alert:files",
		}
	}

	if created, err := svc.Publish(msg("第一次")); err != nil || !created {
		t.Fatalf("首次发布应新建: created=%v err=%v", created, err)
	}
	if created, err := svc.Publish(msg("第二次")); err != nil || created {
		t.Fatalf("窗口内应聚合而非新建: created=%v err=%v", created, err)
	}

	var items []models.Message
	if err := db.Find(&items).Error; err != nil {
		t.Fatalf("查询失败: %v", err)
	}
	if len(items) != 1 {
		t.Fatalf("期望聚合为 1 条，实际 %d 条", len(items))
	}
	if items[0].Count != 2 {
		t.Fatalf("期望次数 2，实际 %d", items[0].Count)
	}
	if items[0].Title != "第二次" {
		t.Fatalf("期望标题被最新内容覆盖，实际 %q", items[0].Title)
	}
}

// TestListScopeIsolation 管理员与不同用户之间消息互不可见。
func TestListScopeIsolation(t *testing.T) {
	db := newTestDB(t)
	svc := NewService(db, 0, 0)

	mustPublish(t, svc, &models.Message{
		Category: models.MessageCategorySecurity,
		Audience: models.MessageAudienceAdmin,
		Title:    "管理员消息",
	})
	mustPublish(t, svc, &models.Message{
		Category: models.MessageCategoryURLDownload,
		Audience: models.MessageAudienceUser,
		UserID:   "user-a",
		Title:    "A 的消息",
	})
	mustPublish(t, svc, &models.Message{
		Category: models.MessageCategoryURLDownload,
		Audience: models.MessageAudienceUser,
		UserID:   "user-b",
		Title:    "B 的消息",
	})

	adminItems, adminTotal, adminSummary, err := svc.List(AdminScope(), Query{Page: 1, PageSize: 20})
	if err != nil {
		t.Fatalf("管理员查询失败: %v", err)
	}
	if adminTotal != 1 || len(adminItems) != 1 {
		t.Fatalf("管理员应只看到 1 条，实际 total=%d len=%d", adminTotal, len(adminItems))
	}
	if adminSummary.Unread != 1 {
		t.Fatalf("管理员未读应为 1，实际 %d", adminSummary.Unread)
	}

	aItems, aTotal, _, err := svc.List(UserScope("user-a"), Query{Page: 1, PageSize: 20})
	if err != nil {
		t.Fatalf("用户 A 查询失败: %v", err)
	}
	if aTotal != 1 || len(aItems) != 1 || aItems[0].UserID != "user-a" {
		t.Fatalf("用户 A 应只看到自己的 1 条，实际 total=%d len=%d", aTotal, len(aItems))
	}

	// 用户 A 尝试标记用户 B 的消息（越权）不应生效
	bItems, _, _, err := svc.List(UserScope("user-b"), Query{Page: 1, PageSize: 20})
	if err != nil {
		t.Fatalf("用户 B 查询失败: %v", err)
	}
	if len(bItems) != 1 {
		t.Fatalf("用户 B 应有 1 条，实际 %d", len(bItems))
	}
	if err := svc.MarkRead(UserScope("user-a"), []uint{bItems[0].ID}, false, ""); err != nil {
		t.Fatalf("越权标记不应报错: %v", err)
	}
	var reloaded models.Message
	if err := db.First(&reloaded, bItems[0].ID).Error; err != nil {
		t.Fatalf("回查失败: %v", err)
	}
	if reloaded.Read {
		t.Fatal("越权标记不应改变他人消息的已读状态")
	}
}

// TestMarkAllReadByCategory 标记全部已读支持按分类收窄。
func TestMarkAllReadByCategory(t *testing.T) {
	db := newTestDB(t)
	svc := NewService(db, 0, 0)

	mustPublish(t, svc, &models.Message{
		Category: models.MessageCategoryStorageAlert,
		Audience: models.MessageAudienceAdmin,
		Title:    "存储告警",
	})
	mustPublish(t, svc, &models.Message{
		Category: models.MessageCategorySecurity,
		Audience: models.MessageAudienceAdmin,
		Title:    "安全事件",
	})

	if err := svc.MarkRead(AdminScope(), nil, true, models.MessageCategoryStorageAlert); err != nil {
		t.Fatalf("标记失败: %v", err)
	}

	summary, err := svc.UnreadCount(AdminScope())
	if err != nil {
		t.Fatalf("统计失败: %v", err)
	}
	if summary.Unread != 1 {
		t.Fatalf("未读应为 1，实际 %d", summary.Unread)
	}
	if _, ok := summary.ByCategory[models.MessageCategoryStorageAlert]; ok {
		t.Fatal("存储告警应已全部标记为已读")
	}
	if summary.ByCategory[models.MessageCategorySecurity] != 1 {
		t.Fatalf("安全事件未读应为 1，实际 %d", summary.ByCategory[models.MessageCategorySecurity])
	}
}

// TestMergeAnonymous 匿名期间的消息应归属到登录用户。
func TestMergeAnonymous(t *testing.T) {
	db := newTestDB(t)
	svc := NewService(db, 0, 0)

	mustPublish(t, svc, &models.Message{
		Category: models.MessageCategoryURLDownload,
		Audience: models.MessageAudienceUser,
		UserID:   "anonymous-1",
		Title:    "匿名下载完成",
	})

	if err := svc.MergeAnonymous("anonymous-1", "user-merged"); err != nil {
		t.Fatalf("合并失败: %v", err)
	}

	items, total, _, err := svc.List(UserScope("user-merged"), Query{Page: 1, PageSize: 20})
	if err != nil {
		t.Fatalf("查询失败: %v", err)
	}
	if total != 1 || len(items) != 1 {
		t.Fatalf("合并后应可见 1 条，实际 total=%d len=%d", total, len(items))
	}
	// 空参数静默返回
	if err := svc.MergeAnonymous("", "user-merged"); err != nil {
		t.Fatalf("空匿名标识不应报错: %v", err)
	}
}

// TestCleanup 超过保留期的消息应被删除。
func TestCleanup(t *testing.T) {
	db := newTestDB(t)
	svc := NewService(db, 0, 24*time.Hour)

	old := &models.Message{
		Category: models.MessageCategorySecurity,
		Audience: models.MessageAudienceAdmin,
		Title:    "过期消息",
	}
	mustPublish(t, svc, old)
	// 把 last_seen_at 改到 3 天前
	if err := db.Model(&models.Message{}).Where("id = ?", old.ID).
		Update("last_seen_at", time.Now().Add(-72*time.Hour)).Error; err != nil {
		t.Fatalf("改时间失败: %v", err)
	}

	fresh := &models.Message{
		Category: models.MessageCategorySecurity,
		Audience: models.MessageAudienceAdmin,
		Title:    "新消息",
	}
	mustPublish(t, svc, fresh)

	deleted, err := svc.Cleanup()
	if err != nil {
		t.Fatalf("清理失败: %v", err)
	}
	if deleted != 1 {
		t.Fatalf("应删除 1 条，实际 %d", deleted)
	}

	var remain []models.Message
	if err := db.Find(&remain).Error; err != nil {
		t.Fatalf("查询失败: %v", err)
	}
	if len(remain) != 1 || remain[0].Title != "新消息" {
		t.Fatalf("应只保留新消息，实际 %d 条", len(remain))
	}
}

func mustPublish(t *testing.T, svc *Service, msg *models.Message) {
	t.Helper()
	if _, err := svc.Publish(msg); err != nil {
		t.Fatalf("发布消息失败: %v", err)
	}
}
