package models

import (
	"strings"
	"testing"
)

// TestNormalizeSearchWord 校验关键词物化列的口径：小写且按列宽截断。
func TestNormalizeSearchWord(t *testing.T) {
	cases := []struct {
		name  string
		query string
		want  string
	}{
		{name: "小写化", query: "Report", want: "report"},
		{name: "保留空格（不做 Trim）", query: " Annual Report ", want: " annual report "},
		{name: "空串", query: "", want: ""},
		{name: "中文原样", query: "财报", want: "财报"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := NormalizeSearchWord(tc.query); got != tc.want {
				t.Errorf("NormalizeSearchWord(%q) = %q，期望 %q", tc.query, got, tc.want)
			}
		})
	}

	// 超长输入按列宽截断（按字符数，不破坏 UTF-8）。
	long := strings.Repeat("财", SearchWordMaxLength+50)
	got := NormalizeSearchWord(long)
	if n := len([]rune(got)); n != SearchWordMaxLength {
		t.Errorf("超长输入应截断到 %d 个字符，实际 %d", SearchWordMaxLength, n)
	}
}

// TestOperationRecordBeforeCreateSearchWord 校验写入侧自动补齐 search_word。
func TestOperationRecordBeforeCreateSearchWord(t *testing.T) {
	rec := OperationRecord{Action: "search", SearchQuery: "Golang Tutorial"}
	if err := rec.BeforeCreate(nil); err != nil {
		t.Fatalf("BeforeCreate 失败: %v", err)
	}
	if rec.SearchWord != "golang tutorial" {
		t.Errorf("search_word 应为小写，实际 %q", rec.SearchWord)
	}
}
