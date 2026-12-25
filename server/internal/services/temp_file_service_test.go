package services

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"fuzhan/internal/models"
	"fuzhan/internal/utils"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
)

// newTempFileTestService 构造临时文件服务的测试实例（内存库）
func newTempFileTestService(t *testing.T) (*TempFileService, *gorm.DB) {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatalf("打开测试数据库失败: %v", err)
	}
	if err := db.AutoMigrate(&models.TempFile{}); err != nil {
		t.Fatalf("迁移测试表失败: %v", err)
	}
	svc := NewTempFileServiceWithConfig(db, TempServiceConfig{DefaultExpireDays: 7})
	return svc, db
}

// createTempFileRecord 写入一条临时文件记录；
// expireIn 为相对当前时间的过期偏移，extend 表示该文件是否开启「下载后自动延期」
func createTempFileRecord(t *testing.T, db *gorm.DB, ip string, expireDays int, expireIn time.Duration, extend bool) *models.TempFile {
	t.Helper()
	now := utils.Now()
	f := &models.TempFile{
		Code:             strings.Repeat("a", 32),
		Filename:         "报告.pdf",
		FileSize:         10,
		FilePath:         filepath.Join(t.TempDir(), "报告.pdf"),
		ClientIP:         ip,
		ExpireDays:       expireDays,
		ExtendOnDownload: extend,
		ExpiredAt:        now.Add(expireIn),
		CreatedAt:        now,
	}
	if err := db.Create(f).Error; err != nil {
		t.Fatalf("写入临时文件记录失败: %v", err)
	}
	return f
}

// TestTempRenewOnDownloadSlidingWindow 验证开启自动延期的文件按「下载时间 + 文件有效期天数」重算，并记录最后下载时间。
func TestTempRenewOnDownloadSlidingWindow(t *testing.T) {
	svc, db := newTempFileTestService(t)
	file := createTempFileRecord(t, db, "1.1.1.1", 7, time.Hour, true)

	svc.MarkDownloaded(file, false)

	var got models.TempFile
	if err := db.First(&got, file.ID).Error; err != nil {
		t.Fatalf("读取记录失败: %v", err)
	}
	if got.DownloadCount != 1 {
		t.Errorf("下载次数 = %d, want 1", got.DownloadCount)
	}
	if got.LastDownloadAt == nil {
		t.Fatalf("最后下载时间应被记录")
	}
	want := utils.Now().Add(7 * 24 * time.Hour)
	if diff := got.ExpiredAt.Sub(want); diff > time.Minute || diff < -time.Minute {
		t.Errorf("顺延后过期时间 = %v, want 约 %v", got.ExpiredAt, want)
	}
}

// TestTempRenewOnDownloadRequiresExpireDays 验证未记录有效期天数的历史文件不做顺延。
func TestTempRenewOnDownloadRequiresExpireDays(t *testing.T) {
	svc, db := newTempFileTestService(t)
	file := createTempFileRecord(t, db, "1.1.1.1", 0, time.Hour, true)
	before := file.ExpiredAt

	svc.MarkDownloaded(file, false)

	var got models.TempFile
	if err := db.First(&got, file.ID).Error; err != nil {
		t.Fatalf("读取记录失败: %v", err)
	}
	if !got.ExpiredAt.Equal(before) {
		t.Errorf("有效期天数为 0 时不应顺延: %v -> %v", before, got.ExpiredAt)
	}
}

// TestTempRenewOnDownloadDisabled 验证文件未开启自动延期时过期时间不变，但下载次数与最后下载时间仍更新。
func TestTempRenewOnDownloadDisabled(t *testing.T) {
	svc, db := newTempFileTestService(t)
	file := createTempFileRecord(t, db, "1.1.1.1", 7, time.Hour, false)
	before := file.ExpiredAt

	svc.MarkDownloaded(file, false)

	var got models.TempFile
	if err := db.First(&got, file.ID).Error; err != nil {
		t.Fatalf("读取记录失败: %v", err)
	}
	if !got.ExpiredAt.Equal(before) {
		t.Errorf("未开启自动延期时过期时间不应变化: %v -> %v", before, got.ExpiredAt)
	}
	if got.DownloadCount != 1 || got.LastDownloadAt == nil {
		t.Errorf("下载计数/最后下载时间应更新: count=%d last=%v", got.DownloadCount, got.LastDownloadAt)
	}
}

// TestTempRenewOnDownloadAutoDelete 验证下载即删时只标记删除，不做顺延。
func TestTempRenewOnDownloadAutoDelete(t *testing.T) {
	svc, db := newTempFileTestService(t)
	file := createTempFileRecord(t, db, "1.1.1.1", 7, time.Hour, true)
	file.DeleteOnDownload = true
	before := file.ExpiredAt

	svc.MarkDownloaded(file, false)

	var got models.TempFile
	if err := db.First(&got, file.ID).Error; err != nil {
		t.Fatalf("读取记录失败: %v", err)
	}
	if !got.Downloaded {
		t.Errorf("下载即删的文件应标记 downloaded=true")
	}
	if !got.ExpiredAt.Equal(before) {
		t.Errorf("下载即删时不应顺延过期时间: %v -> %v", before, got.ExpiredAt)
	}
}

// TestTempExtendExpiry 验证手动延期按天数延长，且仅上传者本人可操作。
func TestTempExtendExpiry(t *testing.T) {
	svc, db := newTempFileTestService(t)
	file := createTempFileRecord(t, db, "1.1.1.1", 7, 24*time.Hour, false)

	updated, err := svc.ExtendExpiry(file.Code, "1.1.1.1", 3)
	if err != nil {
		t.Fatalf("延期失败: %v", err)
	}
	want := file.ExpiredAt.Add(3 * 24 * time.Hour)
	if !updated.ExpiredAt.Equal(want) {
		t.Errorf("延期后过期时间 = %v, want %v", updated.ExpiredAt, want)
	}

	// 非上传者 IP 不可延期
	if _, err := svc.ExtendExpiry(file.Code, "2.2.2.2", 3); !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Errorf("非上传者 IP 应返回记录不存在, got %v", err)
	}
}

// TestTempExtendExpiryExpiredRejected 验证已过期文件不允许延期。
func TestTempExtendExpiryExpiredRejected(t *testing.T) {
	svc, db := newTempFileTestService(t)
	file := createTempFileRecord(t, db, "1.1.1.1", 7, -time.Hour, false)

	if _, err := svc.ExtendExpiry(file.Code, "1.1.1.1", 3); err == nil || !strings.Contains(err.Error(), "已过期") {
		t.Errorf("已过期文件应拒绝延期, got %v", err)
	}
}

// TestTempExtendExpiryCapped 验证延期结果不超过「当前时间 + 365 天」。
func TestTempExtendExpiryCapped(t *testing.T) {
	svc, db := newTempFileTestService(t)
	file := createTempFileRecord(t, db, "1.1.1.1", 300, 300*24*time.Hour, false)

	updated, err := svc.ExtendExpiry(file.Code, "1.1.1.1", 365)
	if err != nil {
		t.Fatalf("延期失败: %v", err)
	}
	limit := utils.Now().Add(365 * 24 * time.Hour)
	if updated.ExpiredAt.After(limit.Add(time.Minute)) {
		t.Errorf("延期结果应封顶在 %v, got %v", limit, updated.ExpiredAt)
	}
}
