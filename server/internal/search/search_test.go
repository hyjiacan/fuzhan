package search

import (
	"strings"
	"testing"
)

func newTestIndex(t *testing.T) *SearchIndex {
	t.Helper()
	idx, err := OpenIndex(t.TempDir(), "zh_s")
	if err != nil {
		t.Fatalf("OpenIndex 失败: %v", err)
	}
	return idx
}

func TestIndexFileAndClose(t *testing.T) {
	idx := newTestIndex(t)
	if err := idx.IndexFile(1, "README.md"); err != nil {
		t.Fatalf("IndexFile 失败: %v", err)
	}
	if err := idx.IndexFile(2, "年度财务报表.pdf"); err != nil {
		t.Fatalf("IndexFile 失败: %v", err)
	}
	if err := idx.CloseWriter(); err != nil {
		t.Fatalf("CloseWriter 失败: %v", err)
	}
	// 关闭后写入应报错（writer 置空）
	if err := idx.IndexFile(3, "x.txt"); err == nil {
		t.Fatal("关闭后写入应报错")
	}
}

func TestIndexFileUpdateOverwrite(t *testing.T) {
	idx := newTestIndex(t)
	defer idx.CloseWriter()

	// 同一 fileID 两次写入，应覆盖旧文件名
	if err := idx.IndexFile(7, "旧名称.txt"); err != nil {
		t.Fatal(err)
	}
	if err := idx.IndexFile(7, "新名称.txt"); err != nil {
		t.Fatal(err)
	}

	hits, err := idx.AutoComplete("旧名称", 5)
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 0 {
		t.Fatalf("旧文件名应被覆盖，实际返回 %v", hits)
	}
}

func TestAutoComplete(t *testing.T) {
	idx := newTestIndex(t)
	defer idx.CloseWriter()

	files := map[int64]string{
		1: "README.md",
		2: "年度财务报表2024.pdf",
		3: "华为Mate60Pro评测.pdf",
	}
	for id, name := range files {
		if err := idx.IndexFile(id, name); err != nil {
			t.Fatal(err)
		}
	}

	cases := []struct {
		prefix string
		want   []string
	}{
		// 英文：大小写不敏感前缀
		{"read", []string{"README.md"}},
		{"README", []string{"README.md"}},
		// 英文/数字混排片段
		{"Mate", []string{"华为Mate60Pro评测.pdf"}},
		// 中文：按语义词前缀
		{"年度", []string{"年度财务报表2024.pdf"}},
		{"财务", []string{"年度财务报表2024.pdf"}},
		{"不存在的前缀", nil},
	}

	for _, c := range cases {
		hits, err := idx.AutoComplete(c.prefix, 10)
		if err != nil {
			t.Fatalf("AutoComplete(%q) 失败: %v", c.prefix, err)
		}
		if c.want == nil {
			if len(hits) != 0 {
				t.Fatalf("AutoComplete(%q) 期望无结果，实际 %v", c.prefix, hits)
			}
			continue
		}
		if len(hits) != len(c.want) || hits[0] != c.want[0] {
			t.Fatalf("AutoComplete(%q) 期望 %v，实际 %v", c.prefix, c.want, hits)
		}
	}
}

func TestSpellCheck(t *testing.T) {
	idx := newTestIndex(t)
	defer idx.CloseWriter()

	if err := idx.IndexFile(1, "README.md"); err != nil {
		t.Fatal(err)
	}
	if err := idx.IndexFile(2, "README_EN.md"); err != nil {
		t.Fatal(err)
	}
	if err := idx.IndexFile(3, "ISO9001质量体系文档.docx"); err != nil {
		t.Fatal(err)
	}

	// REEDME 拼错 -> 应建议 README.md / README_EN.md
	hits, err := idx.SpellCheck("REEDME", 5)
	if err != nil {
		t.Fatalf("SpellCheck 失败: %v", err)
	}
	if len(hits) == 0 {
		t.Fatal("REEDME 应得到纠错建议")
	}
	joined := strings.Join(hits, "|")
	if !strings.Contains(joined, "README.md") {
		t.Fatalf("纠错建议应包含 README.md，实际 %v", hits)
	}

	// ISO9000 近似 -> 应建议 ISO9001
	hits, err = idx.SpellCheck("ISO9000", 5)
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) == 0 {
		t.Fatal("ISO9000 应得到纠错建议")
	}
	if !strings.Contains(strings.Join(hits, "|"), "ISO9001") {
		t.Fatalf("纠错建议应包含 ISO9001，实际 %v", hits)
	}
}

// TestSuggestKeywords 覆盖关键词补全：返回关键词（term）而非完整文件名
func TestSuggestKeywords(t *testing.T) {
	idx := newTestIndex(t)
	defer idx.CloseWriter()
	files := map[int64]string{
		1: "README.md",
		2: "年度财务报表2024.pdf",
		3: "华为Mate60Pro评测.pdf",
		4: "readme-zh_CN.md",
		5: "ISO9001质量体系文档.docx",
	}
	for id, name := range files {
		if err := idx.IndexFile(id, name); err != nil {
			t.Fatal(err)
		}
	}

	cases := []struct {
		prefix string
		want   string
	}{
		{"read", "readme"},    // 英文整词（README.md 的中锋词）
		{"Mate", "mate60pro"}, // 数字混排整词
		{"年度", "年度"},          // 中文语义词
		{"财务", "财务报表"},        // 前缀命中完整语义词
		{"ISO9001", "iso9001"},
		{"不存在的词", ""}, // 无命中应返回空
	}
	for _, c := range cases {
		got, err := idx.SuggestKeywords(c.prefix, 10)
		if err != nil {
			t.Fatalf("SuggestKeywords(%q) 失败: %v", c.prefix, err)
		}
		if c.want == "" {
			if len(got) != 0 {
				t.Fatalf("SuggestKeywords(%q) 期望无结果，实际 %v", c.prefix, got)
			}
			continue
		}
		if len(got) == 0 {
			t.Fatalf("SuggestKeywords(%q) 期望含 %s，实际空", c.prefix, c.want)
			continue
		}
		if got[0] != c.want {
			t.Fatalf("SuggestKeywords(%q) 期望 %s，实际 %v", c.prefix, c.want, got)
		}
	}
}

// TestSuggestCorrectKeywords 覆盖关键词纠错：返回编辑距离内的关键词候选
func TestSuggestCorrectKeywords(t *testing.T) {
	idx := newTestIndex(t)
	defer idx.CloseWriter()
	if err := idx.IndexFile(1, "README.md"); err != nil {
		t.Fatal(err)
	}
	if err := idx.IndexFile(2, "ISO9001质量体系文档.docx"); err != nil {
		t.Fatal(err)
	}

	// REEDME -> readme
	hits, err := idx.SuggestCorrectKeywords("REEDME", 5)
	if err != nil {
		t.Fatalf("SuggestCorrectKeywords 失败: %v", err)
	}
	if len(hits) == 0 || hits[0] != "readme" {
		t.Fatalf("REEDME 纠错应首选关键词 readme，实际 %v", hits)
	}

	// ISO9000 -> iso9001
	hits, err = idx.SuggestCorrectKeywords("ISO9000", 5)
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) == 0 || hits[0] != "iso9001" {
		t.Fatalf("ISO9000 纠错应首选 iso9001，实际 %v", hits)
	}
}

// TestIndexBatchAndAutoComplete 覆盖全量构建路径（IndexBatch + 真实风格文件名）
func TestIndexBatchAndAutoComplete(t *testing.T) {
	idx := newTestIndex(t)
	defer idx.CloseWriter()

	entries := []IndexEntry{
		{1, "Firefox Setup 108.0.2.msi"},
		{2, "2026年度全国保密教育线上培训证书.png"},
		{3, "MobaXterm_Installer_v26.4.zip"},
		{4, "Cherry-Studio-1.9.12-x64-setup.exe"},
	}
	if err := idx.IndexBatch(entries); err != nil {
		t.Fatalf("IndexBatch 失败: %v", err)
	}

	cases := []struct {
		prefix string
		want   string
	}{
		{"fire", "Firefox Setup 108.0.2.msi"},
		{"moba", "MobaXterm_Installer_v26.4.zip"},
		{"cherry", "Cherry-Studio-1.9.12-x64-setup.exe"},
		{"年度", "2026年度全国保密教育线上培训证书.png"},
	}
	for _, c := range cases {
		hits, err := idx.AutoComplete(c.prefix, 10)
		if err != nil {
			t.Fatalf("AutoComplete(%q) 失败: %v", c.prefix, err)
		}
		if len(hits) == 0 {
			t.Fatalf("AutoComplete(%q) 期望命中 %s，实际空", c.prefix, c.want)
			continue
		}
		if hits[0] != c.want {
			t.Fatalf("AutoComplete(%q) 期望 %s，实际 %v", c.prefix, c.want, hits)
		}
	}
}

// TestSuggestRelatedKeywords 覆盖相关词推荐：按同文件共现统计、排除已输入段及其补全、按共现文档数排序。
// 注：gse 会把"年度报告"整体切为一个词，故用例按真实分词设计。
func TestSuggestRelatedKeywords(t *testing.T) {
	idx := newTestIndex(t)
	defer idx.CloseWriter()
	files := map[int64]string{
		1: "2024年度财务报表.pdf",
		2: "2023年度财务报表模板.xlsx",
		3: "年度报告.pdf",
		4: "季度总结.txt",
		5: "财务报表打印.xlsx",
	}
	for id, name := range files {
		if err := idx.IndexFile(id, name); err != nil {
			t.Fatal(err)
		}
	}

	// 空输入与无命中均应返回空
	if got, err := idx.SuggestRelatedKeywords("   ", 10); err != nil || len(got) != 0 {
		t.Fatalf("空输入应返回空，实际 %v, err=%v", got, err)
	}
	if got, err := idx.SuggestRelatedKeywords("不存在的词zzz", 10); err != nil || len(got) != 0 {
		t.Fatalf("无命中应返回空，实际 %v, err=%v", got, err)
	}

	// 单段：命中 1/2/3；"财务报表"与"pdf"各共现 2 次，应占据前两位
	got, err := idx.SuggestRelatedKeywords("年度", 10)
	if err != nil {
		t.Fatalf("SuggestRelatedKeywords 失败: %v", err)
	}
	if len(got) < 2 {
		t.Fatalf("年度 的相关词应至少 2 个，实际 %v", got)
	}
	if !containsTerm(got[:2], "财务报表") || !containsTerm(got[:2], "pdf") {
		t.Fatalf("年度 的高频相关词应为 财务报表 与 pdf，实际 %v", got)
	}
	// 已输入段及其补全（年度报告）不应出现；未命中文件（4/5）的词也不应出现
	for _, bad := range []string{"年度", "年度报告", "总结", "打印"} {
		if containsTerm(got, bad) {
			t.Fatalf("相关词不应含 %s，实际 %v", bad, got)
		}
	}

	// 多段：仅同时含 年度 与 财务报表 的文件（1/2）参与统计，
	// 故仅属 年度 的 3 与仅属 财务报表 的 5 均被排除
	got, err = idx.SuggestRelatedKeywords("年度 财务报表", 10)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"2024", "2023", "模板"} {
		if !containsTerm(got, want) {
			t.Fatalf("年度 财务报表 的相关词应含 %s，实际 %v", want, got)
		}
	}
	for _, bad := range []string{"年度", "年度报告", "财务报表", "总结", "打印"} {
		if containsTerm(got, bad) {
			t.Fatalf("相关词不应含 %s，实际 %v", bad, got)
		}
	}
}

func containsTerm(list []string, want string) bool {
	for _, s := range list {
		if s == want {
			return true
		}
	}
	return false
}
