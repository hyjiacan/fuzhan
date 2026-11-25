package search

import (
	"context"
	"sort"
	"testing"
)

// TestSearchFileIDs 验证按关键词召回文件名：
// ASCII 中段片段可命中、多关键词为 AND、中文按 gse 完整词命中。
func TestSearchFileIDs(t *testing.T) {
	idx := newTestIndex(t)
	defer idx.CloseWriter()

	files := map[int64]string{
		1: "annual-report.pdf",
		2: "reporting-guide.md",
		3: "会议纪要.txt",
		4: "财务报表.pdf",
	}
	for id, name := range files {
		if err := idx.IndexFile(id, name); err != nil {
			t.Fatalf("索引 %q 失败: %v", name, err)
		}
	}
	ctx := context.Background()

	t.Run("ASCII 中段片段", func(t *testing.T) {
		ids, err := idx.SearchFileIDs(ctx, []string{"port"}, 10)
		if err != nil {
			t.Fatalf("搜索失败: %v", err)
		}
		sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
		if len(ids) != 2 || ids[0] != 1 || ids[1] != 2 {
			t.Errorf("期望命中 1、2，实际 %v", ids)
		}
	})

	t.Run("多关键词为 AND", func(t *testing.T) {
		ids, err := idx.SearchFileIDs(ctx, []string{"report", "guide"}, 10)
		if err != nil {
			t.Fatalf("搜索失败: %v", err)
		}
		if len(ids) != 1 || ids[0] != 2 {
			t.Errorf("期望仅命中 2，实际 %v", ids)
		}
	})

	t.Run("中文完整词", func(t *testing.T) {
		ids, err := idx.SearchFileIDs(ctx, []string{"财务报表"}, 10)
		if err != nil {
			t.Fatalf("搜索失败: %v", err)
		}
		if len(ids) != 1 || ids[0] != 4 {
			t.Errorf("期望仅命中 4，实际 %v", ids)
		}
	})

	t.Run("无命中", func(t *testing.T) {
		ids, err := idx.SearchFileIDs(ctx, []string{"nonexistentword"}, 10)
		if err != nil {
			t.Fatalf("搜索失败: %v", err)
		}
		if len(ids) != 0 {
			t.Errorf("期望无命中，实际 %v", ids)
		}
	})
}
