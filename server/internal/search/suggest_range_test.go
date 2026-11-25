package search

import (
	"reflect"
	"sort"
	"strings"
	"testing"
)

// collectAllTerms 全量枚举完整词字段词表，作为对照基线。
func collectAllTerms(t *testing.T, idx *SearchIndex) []suggestTerm {
	t.Helper()
	idx.rwMu.RLock()
	defer idx.rwMu.RUnlock()
	if idx.writer == nil {
		t.Fatal("索引未打开")
	}

	reader, err := idx.writer.Reader()
	if err != nil {
		t.Fatalf("打开读端失败: %v", err)
	}
	defer reader.Close()

	dict, err := reader.DictionaryIterator(FieldFileName, nil, nil, nil)
	if err != nil {
		t.Fatalf("打开词表迭代器失败: %v", err)
	}
	defer dict.Close()

	var terms []suggestTerm
	for {
		entry, err := dict.Next()
		if err != nil {
			t.Fatalf("遍历词表失败: %v", err)
		}
		if entry == nil {
			break
		}
		terms = append(terms, suggestTerm{term: entry.Term(), count: entry.Count()})
	}
	return terms
}

// rangeCorpus 覆盖共享前缀英文词、并列 count、中文同首字节/不同首字、长度差 >2 的词。
func rangeCorpus() []string {
	return []string{
		"read.txt", "readme.md", "reader.pdf", "reading.docx", "react.js", "reacts.json",
		"record.csv", "recording.txt", "real.txt", "reason.txt", "reload.txt", "report.doc",
		"resume.pdf", "review.md", "river.txt", "rocket.txt",
		"annual.txt", "annual2024.txt", "analysis.txt", "allocate.txt", "alphabet.txt",
		"banana.txt", "balance.txt", "budget.xlsx", "backup.zip",
		"financial_report.pdf", "finance.xlsx", "final.docx", "findings.txt",
		"internationalization.txt", "internet.txt", "interval.txt", "internal.txt",
		"output.log", "outcome.txt", "owner.txt", "overview.pdf",
		"payment.xlsx", "project.mpp", "product.pdf", "prototype.fig",
		"财务报告.pdf", "财会知识.txt", "财产清单.xlsx", "财富自由.txt", "财报分析.docx",
		"报表模板.xlsx", "报表打印.pdf", "财务审计.docx", "财务预算.xlsx",
		"年度总结.docx", "年度计划.pdf", "年初目标.txt", "年报.docx",
		"华为手机说明.txt", "华硕电脑.docx", "华南地区资料.pdf",
		"季度报告.ppt", "季度总结.txt", "会议纪要.docx", "员工手册.pdf",
		"合同模板.docx", "合作方案.pptx", "后台日志.txt", "缓存配置.yaml",
		"设计规范.pdf", "设备清单.xlsx", "数据备份.tar.gz", "数据库迁移.sql",
		"测试报告.html",
	}
}

// baselineSuggestKeywords 复刻改动前的冒号联想实现：全量词表 + HasPrefix 过滤 + 同款稳定排序。
func baselineSuggestKeywords(prefix string, limit int, all []suggestTerm) []string {
	want := strings.ToLower(strings.TrimSpace(prefix))
	cand := make([]suggestTerm, 0, len(all))
	for _, t := range all {
		if strings.HasPrefix(t.term, want) {
			cand = append(cand, t)
		}
	}
	sort.SliceStable(cand, func(i, j int) bool { return cand[i].count > cand[j].count })

	out := make([]string, 0, limit)
	for i := 0; i < len(cand) && len(out) < limit; i++ {
		out = append(out, cand[i].term)
	}
	return out
}

// TestSuggestKeywordsRangeMatchesFullScan 验证前缀区间扫描与全量扫描返回的词集合与顺序完全一致。
func TestSuggestKeywordsRangeMatchesFullScan(t *testing.T) {
	idx := newTestIndex(t)
	defer idx.CloseWriter()

	for i, name := range rangeCorpus() {
		if err := idx.IndexFile(int64(i+1), name); err != nil {
			t.Fatalf("IndexFile 失败: %v", err)
		}
	}
	all := collectAllTerms(t, idx)

	for _, prefix := range []string{"re", "rea", "read", "财", "年", "zzz"} {
		got, err := idx.SuggestKeywords(prefix, 10)
		if err != nil {
			t.Fatalf("SuggestKeywords(%q) 失败: %v", prefix, err)
		}
		want := baselineSuggestKeywords(prefix, 10, all)
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("SuggestKeywords(%q) 与全量扫描不一致: range=%v full=%v", prefix, got, want)
		}
		if prefix == "read" && len(got) == 0 {
			t.Fatal("SuggestKeywords(\"read\") 不应为空，用例数据失效")
		}
	}
}

// TestSuggestCorrectKeywordsRangeMatchesFullScan 验证首字节区间扫描与全量扫描的纠错结果完全一致。
func TestSuggestCorrectKeywordsRangeMatchesFullScan(t *testing.T) {
	idx := newTestIndex(t)
	defer idx.CloseWriter()

	for i, name := range rangeCorpus() {
		if err := idx.IndexFile(int64(i+1), name); err != nil {
			t.Fatalf("IndexFile 失败: %v", err)
		}
	}
	all := collectAllTerms(t, idx)

	for _, word := range []string{"reedme", "raed", "财务报", "财报", "annual"} {
		got, err := idx.SuggestCorrectKeywords(word, 5)
		if err != nil {
			t.Fatalf("SuggestCorrectKeywords(%q) 失败: %v", word, err)
		}
		want := suggestCorrectFromTerms(word, 5, all)
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("SuggestCorrectKeywords(%q) 与全量扫描不一致: range=%v full=%v", word, got, want)
		}
	}
}
