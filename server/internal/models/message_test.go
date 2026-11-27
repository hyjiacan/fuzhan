package models

import "testing"

// TestMessageTableName 消息表名固定为 messages。
func TestMessageTableName(t *testing.T) {
	if got := (Message{}).TableName(); got != "messages" {
		t.Fatalf("期望表名 messages，实际 %q", got)
	}
}

// TestMessageConstants 受众/级别/分类常量取值稳定（前端与 webhook 契约依赖）。
func TestMessageConstants(t *testing.T) {
	pairs := [][2]string{
		{MessageAudienceAdmin, "admin"},
		{MessageAudienceUser, "user"},
		{MessageLevelInfo, "info"},
		{MessageLevelWarning, "warning"},
		{MessageLevelCritical, "critical"},
		{MessageCategoryStorageAlert, "storage_alert"},
		{MessageCategorySecurity, "security"},
		{MessageCategoryURLDownload, "url_download"},
		{MessageCategoryQuota, "quota"},
		{MessageCategoryAccount, "account"},
	}
	for _, p := range pairs {
		if p[0] != p[1] {
			t.Fatalf("常量取值不匹配：got=%q want=%q", p[0], p[1])
		}
	}
}
