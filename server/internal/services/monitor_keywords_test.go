package services

import (
	"context"
	"testing"

	"fuzhan/internal/models"
	"fuzhan/internal/utils"
)

// TestGetKeywordsMaterializedWord 校验热门关键词按物化小写列聚合：
// 大小写合并、忽略空查询与非搜索动作、遵守 7 天时间窗，且只统计 web 渠道。
func TestGetKeywordsMaterializedWord(t *testing.T) {
	db := newAccessStatsTestDB(t)
	svc := NewMonitorService(nil, db)

	now := utils.Now()
	records := []models.OperationRecord{
		{Action: "search", Channel: models.ChannelWeb, SearchQuery: "Report", CreatedAt: now},
		{Action: "search", Channel: models.ChannelWeb, SearchQuery: "report", CreatedAt: now},
		{Action: "search", Channel: models.ChannelWeb, SearchQuery: "Invoice", CreatedAt: now},
		{Action: "search", Channel: models.ChannelWeb, SearchQuery: "", CreatedAt: now},                         // 空查询不计
		{Action: "download", Channel: models.ChannelWeb, SearchQuery: "report", CreatedAt: now},                 // 非搜索动作不计
		{Action: "search", Channel: models.ChannelWeb, SearchQuery: "legacy", CreatedAt: now.AddDate(0, 0, -8)}, // 时间窗外不计
		{Action: "search", Channel: models.ChannelOpenAPI, SearchQuery: "report", CreatedAt: now},               // 非 web 渠道不计
	}
	if err := db.Create(&records).Error; err != nil {
		t.Fatalf("写入测试记录失败: %v", err)
	}

	got, err := svc.GetKeywords(context.Background(), 10)
	if err != nil {
		t.Fatalf("获取关键词失败: %v", err)
	}
	want := []KeywordStat{{Word: "report", Count: 2}, {Word: "invoice", Count: 1}}
	if len(got) != len(want) {
		t.Fatalf("关键词条数不符: %+v，期望 %+v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("第 %d 条关键词不符: %+v，期望 %+v", i, got[i], want[i])
		}
	}
}
