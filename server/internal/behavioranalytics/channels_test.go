package behavioranalytics

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"fuzhan/internal/models"
)

// TestChannelAnalytics 验证渠道分析能正确按渠道拆分，并给出各渠道专属指标。
func TestChannelAnalytics(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "t.db")), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		t.Fatalf("打开测试库失败: %v", err)
	}
	if err := db.AutoMigrate(&models.OperationRecord{}, &models.ApiKeyCallLog{}); err != nil {
		t.Fatalf("迁移失败: %v", err)
	}
	t.Cleanup(func() {
		if s, err := db.DB(); err == nil {
			_ = s.Close()
		}
	})

	now := time.Now()
	recs := []models.OperationRecord{
		{Action: "search", Channel: models.ChannelWeb, SearchQuery: "report", ClientIP: "1.1.1.1", UserID: "u1", CreatedAt: now},
		{Action: "download", Channel: models.ChannelWeb, FullPath: "/r/a.pdf", FileName: "a.pdf", ClientIP: "1.1.1.1", UserID: "u1", CreatedAt: now},
		{Action: "download", Channel: models.ChannelWeb, FullPath: "/r/a.pdf", FileName: "a.pdf", ClientIP: "2.2.2.2", UserID: "u2", CreatedAt: now},
		{Action: "upload", Channel: models.ChannelFTP, FileSize: 100, ClientIP: "3.3.3.3", UserID: "u3", CreatedAt: now},
		{Action: "download", Channel: models.ChannelWebDAV, FileSize: 50, ClientIP: "4.4.4.4", UserID: "u4", Status: models.RecordStatusFailed, FailReason: "限流拦截", CreatedAt: now},
		{Action: "upload", ClientIP: "5.5.5.5", Status: models.RecordStatusFailed, FailReason: "写失败", CreatedAt: now},
	}
	if err := db.Create(&recs).Error; err != nil {
		t.Fatalf("写入操作记录失败: %v", err)
	}
	calls := []models.ApiKeyCallLog{
		{KeyID: "abcd1234", KeyName: "k1", Result: models.ApiKeyCallResultSuccess, DurationMs: 10, CreatedAt: now},
		{KeyID: "abcd1234", KeyName: "k1", Result: models.ApiKeyCallResultDenied, Reason: "scope", DurationMs: 30, CreatedAt: now},
	}
	if err := db.Create(&calls).Error; err != nil {
		t.Fatalf("写入 Key 调用失败: %v", err)
	}

	svc := NewService(db)
	res, err := svc.ChannelAnalytics(now.Add(-time.Hour), now.Add(time.Hour))
	if err != nil {
		t.Fatalf("渠道分析失败: %v", err)
	}
	byCh := map[string]ChannelCard{}
	for _, c := range res.Channels {
		byCh[c.Channel] = c
	}
	if len(res.Channels) != 5 {
		t.Fatalf("期望 5 个渠道桶，实际 %d: %+v", len(res.Channels), res.Channels)
	}
	web := byCh[models.ChannelWeb]
	if web.Searches != 1 || web.Downloads != 2 || web.SearchToDownload != 2 || len(web.TopItems) != 1 || len(web.TopKeywords) != 1 {
		t.Errorf("web 指标不符: %+v", web)
	}
	ftp := byCh[models.ChannelFTP]
	if ftp.Uploads != 1 || ftp.Bytes != 100 || len(ftp.TopItems) != 1 {
		t.Errorf("ftp 指标不符: %+v", ftp)
	}
	dav := byCh[models.ChannelWebDAV]
	if dav.Failed != 1 || len(dav.Failures) != 1 {
		t.Errorf("webdav 指标不符: %+v", dav)
	}
	api := byCh[models.ChannelOpenAPI]
	if api.ApiCalls != 2 || api.ApiDenied != 1 || len(api.TopItems) != 1 || api.TopItems[0].FileCount != 1 {
		t.Errorf("openapi 指标不符: %+v", api)
	}
	unk := byCh["unknown"]
	if unk.Ops != 1 || unk.Failed != 1 {
		t.Errorf("unknown 指标不符: %+v", unk)
	}
	if res.Overview.TotalOps != 6 || res.Overview.ActiveChannels != 5 {
		t.Errorf("统一汇总不符: %+v", res.Overview)
	}
}
