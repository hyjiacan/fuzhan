package services

import (
	"testing"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"

	"fuzhan/internal/appmeta"
	"fuzhan/internal/models"
)

func setupBackfillTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatalf("打开内存数据库失败: %v", err)
	}
	if err := db.AutoMigrate(&models.OperationRecord{}, &appmeta.AppMeta{}); err != nil {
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

// TestBackfillSearchWord 校验搜索关键词小写列的回填口径与 appmeta 门控。
func TestBackfillSearchWord(t *testing.T) {
	db := setupBackfillTestDB(t)

	records := []models.OperationRecord{
		{Action: "search", SearchQuery: "Golang"},
		{Action: "search", SearchQuery: "财报"},
		{Action: "download", SearchQuery: "Ignored"},
	}
	if err := db.Create(&records).Error; err != nil {
		t.Fatalf("写入测试记录失败: %v", err)
	}
	// 模拟定义列之前写入的历史数据：物化列为空
	if err := db.Exec("UPDATE operation_records SET search_word = NULL").Error; err != nil {
		t.Fatalf("重置历史列失败: %v", err)
	}

	BackfillSearchWord(db)

	var rows []models.OperationRecord
	if err := db.Order("id ASC").Find(&rows).Error; err != nil {
		t.Fatalf("查询回填结果失败: %v", err)
	}
	// 仅 action=search 参与回填，其余保持空值
	want := []string{"golang", "财报", ""}
	for i, r := range rows {
		if r.SearchWord != want[i] {
			t.Errorf("第 %d 条 search_word 不符: %q，期望 %q", i, r.SearchWord, want[i])
		}
	}

	// appmeta 已记录完成标记：再次清空后调用不应重复回填
	if err := db.Exec("UPDATE operation_records SET search_word = NULL").Error; err != nil {
		t.Fatalf("重置历史列失败: %v", err)
	}
	BackfillSearchWord(db)
	var filled int64
	if err := db.Model(&models.OperationRecord{}).Where("search_word IS NOT NULL AND search_word <> ''").Count(&filled).Error; err != nil {
		t.Fatalf("统计回填结果失败: %v", err)
	}
	if filled != 0 {
		t.Errorf("门控后不应再次回填，实际非空行数 %d", filled)
	}
}
