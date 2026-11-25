package services

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"fuzhan/internal/models"
	"fuzhan/internal/utils"
)

// newAccessStatsTestDB 构建含 operation_records / users 的临时库
func newAccessStatsTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "test.db")), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		t.Fatalf("打开测试库失败: %v", err)
	}
	if err := db.AutoMigrate(&models.OperationRecord{}, &models.User{}); err != nil {
		t.Fatalf("迁移失败: %v", err)
	}
	t.Cleanup(func() {
		if s, err := db.DB(); err == nil {
			_ = s.Close()
		}
	})
	return db
}

// TestAccessStatsCacheTTL 验证访问统计三值合并缓存：TTL 内命中旧值，过期后重新聚合。
func TestAccessStatsCacheTTL(t *testing.T) {
	db := newAccessStatsTestDB(t)
	svc := NewMonitorService(nil, db)
	ctx := context.Background()

	now := utils.Now()
	records := []models.OperationRecord{
		{Action: "upload", FileName: "a.txt", UserID: "user1", ClientIP: "10.0.0.1", CreatedAt: now},
		{Action: "download", FileName: "b.txt", UserID: "user2", ClientIP: "10.0.0.2", CreatedAt: now},
	}
	for i := range records {
		if err := db.Create(&records[i]).Error; err != nil {
			t.Fatalf("写入记录失败: %v", err)
		}
	}

	first, err := svc.GetAccessStats(ctx)
	if err != nil {
		t.Fatalf("首次统计失败: %v", err)
	}
	if first.TotalRequests != 2 || first.ActiveUsers != 2 || first.OnlineIPs != 2 {
		t.Fatalf("首次统计不符: %+v", first)
	}

	// 新增记录后，TTL 内仍应返回缓存值。
	if err := db.Create(&models.OperationRecord{
		Action: "upload", FileName: "c.txt", UserID: "user3", ClientIP: "10.0.0.3", CreatedAt: utils.Now(),
	}).Error; err != nil {
		t.Fatalf("写入记录失败: %v", err)
	}
	cached, err := svc.GetAccessStats(ctx)
	if err != nil {
		t.Fatalf("缓存命中统计失败: %v", err)
	}
	if cached.TotalRequests != 2 || cached.ActiveUsers != 2 || cached.OnlineIPs != 2 {
		t.Fatalf("TTL 内应返回缓存值，实际: %+v", cached)
	}

	// 把缓存时间拨到 TTL 之前，重新聚合。
	svc.accessAt = utils.Now().Add(-accessStatsTTL - time.Second)
	fresh, err := svc.GetAccessStats(ctx)
	if err != nil {
		t.Fatalf("过期后统计失败: %v", err)
	}
	if fresh.TotalRequests != 3 || fresh.ActiveUsers != 3 || fresh.OnlineIPs != 3 {
		t.Fatalf("过期后应重新聚合，实际: %+v", fresh)
	}
}
