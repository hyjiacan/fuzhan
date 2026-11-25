package services

import (
	"testing"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"

	"fuzhan/internal/models"
)

func setupBackfillTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatalf("打开内存数据库失败: %v", err)
	}
	if err := db.AutoMigrate(&models.OperationRecord{}); err != nil {
		t.Fatalf("自动迁移失败: %v", err)
	}
	return db
}

// TestBackfillBatchHelpers 校验分批回填的签名/来源/计数结果与旧版全表更新一致，
// 并覆盖幂等性（第二次执行不应再影响行数）。
func TestBackfillBatchHelpers(t *testing.T) {
	db := setupBackfillTestDB(t)

	records := []models.OperationRecord{
		{Action: "download", SourceType: models.SourceTypePublic, Status: models.RecordStatusSuccess, FullPath: "/a", RootName: "root"},
		{Action: "download", SourceType: models.SourceTypePublic, Status: models.RecordStatusFailed, FullPath: "/b", RootName: "root"},
		{Action: "upload", SourceType: models.SourceTypePublic, Status: models.RecordStatusSuccess, FullPath: "/c", RootName: "root"},
	}
	if err := db.Create(&records).Error; err != nil {
		t.Fatalf("写入测试记录失败: %v", err)
	}
	// 模拟定义列之前写入的历史数据：签名与来源均为空
	if err := db.Exec("UPDATE operation_records SET dl_event = 0, dl_ok = 0, dl_counted = 0, source_type = ''").Error; err != nil {
		t.Fatalf("重置历史列失败: %v", err)
	}

	BackfillDownloadSignature(db)
	BackfillOperationRecordSource(db)

	var rows []models.OperationRecord
	if err := db.Order("id ASC").Find(&rows).Error; err != nil {
		t.Fatalf("查询回填结果失败: %v", err)
	}
	if len(rows) != 3 {
		t.Fatalf("记录数不符: %d", len(rows))
	}
	wantEvent := []int{1, 1, 0}
	wantOk := []int{1, 0, 1}
	wantSource := []string{models.SourceTypePublic, models.SourceTypePublic, ""}
	for i, r := range rows {
		if r.DlEvent != wantEvent[i] || r.DlOk != wantOk[i] {
			t.Errorf("第 %d 条签名不符: dl_event=%d dl_ok=%d，期望 %d/%d", i, r.DlEvent, r.DlOk, wantEvent[i], wantOk[i])
		}
		if r.SourceType != wantSource[i] {
			t.Errorf("第 %d 条来源不符: %q，期望 %q", i, r.SourceType, wantSource[i])
		}
	}

	if affected := BackfillDownloadCounted(db); affected != 1 {
		t.Errorf("下载计数回填行数应为 1，实际 %d", affected)
	}
	if again := BackfillDownloadCounted(db); again != 0 {
		t.Errorf("重复回填应幂等（0 行），实际 %d", again)
	}
}
