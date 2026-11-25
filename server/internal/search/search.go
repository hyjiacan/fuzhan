// Package search 提供基于 Bluge + gse 的轻量级嵌入式文件名检索模块。
//
// 设计目标：不引入外部搜索服务，单进程内即可完成文件名的
//   - 自动补全（前缀匹配，供用户输入时实时联想）
//   - 拼写纠错（模糊匹配，识别用户拼错的文件名并给出建议）
//
// 分词策略（面向中英文混排文件名，采用双字段隔离）：
//   - 完整词字段 file_name：中文语义单元（如"年度财务报表" → 年度/财务/报表）与英文/数字整词，
//     开启 store 供回读文件名；它是建议与纠错词表的唯一枚举来源，按区间扫描词表。
//   - 片段字段 file_name_ngram：在完整词基础上再补英文/数字的 N-gram（长度 2~4）片段，
//     仅索引不 store，只服务需要子串/中段召回的查询。
//   - 统一小写化：README / readme / Readme 等价
package search

import (
	"context"
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/blugelabs/bluge"
	"github.com/blugelabs/bluge/search"
)

const (
	// FieldFileName 完整词字段：中文语义单元 / 英文整词；开启 store，供回读文件名
	FieldFileName = "file_name"
	// FieldFileNameNgram 片段字段：完整词 + N-gram(2~4)；仅索引不 store，供子串召回
	FieldFileNameNgram = "file_name_ngram"
)

// SearchIndex 封装 Bluge 索引 Writer，负责文件名的写入与检索。
// writer 不支持并发写，因此所有写操作必须经 mu 串行化。
//
// 热替换隔离（rebuild 与查询解耦）：
//   - rwMu 保护 writer 字段的生命周期。读（AutoComplete/SpellCheck/walkDictTerms/AllFileIDs）
//     持有 rwMu.RLock（读共享），全量重建完成后的原子切换持有 rwMu.Lock（写独占）。
//   - RebuildFromDB 在影子目录用独立 writer 全量重建，不触碰线上 writer，因此重建全程
//     查询都命中旧索引（完整、一致、零阻塞）；最后一次性原子替换。
//
// 建议接口（SuggestKeywords/SuggestCorrectKeywords）不再维护全量词表缓存：
// 它们按区间扫描完整词字段 FieldFileName 的词表，只枚举候选区间的词项。
type SearchIndex struct {
	writer *bluge.Writer
	dir    string // 本索引的磁盘目录（用于计算影子重建目录）
	seg    *segmenter
	mu     sync.Mutex   // 串行化写操作
	rwMu   sync.RWMutex // 保护 writer 字段生命周期：读共享 / 热替换写独占
}

// OpenIndex 打开（或创建）位于 dir 的搜索索引，并加载 gse 分词词典。
// dict 为分词词典类型："zh" 简+繁，其他值（如 "zh_s"）仅简体。
// 分词器的加载与使用见 segmenter.go，本文件不直接依赖 gse。
func OpenIndex(dir, dict string) (*SearchIndex, error) {
	seg, err := newSegmenter(dict)
	if err != nil {
		return nil, err
	}

	writer, err := openBlugeWriter(dir, seg)
	if err != nil {
		return nil, err
	}
	return &SearchIndex{
		writer: writer,
		dir:    dir,
		seg:    seg,
	}, nil
}

// openBlugeWriter 在 dir 打开（或创建）Bluge 写端并套用自定义分析器。
// 影子重建也复用本函数在临时目录构建全新索引。
func openBlugeWriter(dir string, seg *segmenter) (*bluge.Writer, error) {
	if err := os.MkdirAll(dir, 0755); err != nil {
		return nil, fmt.Errorf("创建索引目录失败: %w", err)
	}
	config := bluge.DefaultConfig(dir)
	config.DefaultSearchField = FieldFileName
	config.DefaultSearchAnalyzer = newFullWordAnalyzer(seg)
	writer, err := bluge.OpenWriter(config)
	if err != nil {
		return nil, fmt.Errorf("打开 Bluge 索引失败: %w", err)
	}
	return writer, nil
}

// buildSearchDoc 以两个分析器分别构建同一文件名的两个字段：
//   - file_name（完整词）：开启 store，供词表枚举与命中后回读文件名
//   - file_name_ngram（完整词 + N-gram 片段）：不 store，供前缀/模糊等子串召回
//
// 与 s 无耦合，供线上与影子重建共用。
func buildSearchDoc(id, fileName string, seg *segmenter) *bluge.Document {
	doc := bluge.NewDocument(id)
	doc.AddField(bluge.NewTextField(FieldFileName, fileName).
		StoreValue().
		WithAnalyzer(newFullWordAnalyzer(seg)))
	doc.AddField(bluge.NewTextField(FieldFileNameNgram, fileName).
		WithAnalyzer(newNgramAnalyzer(seg)))
	return doc
}

// writeEntries 将一批条目写入指定 writer（不涉及锁与词表缓存，供线上 IndexBatch 与影子重建共用）。
// writeEntries 批量写入条目。按 1000 条一批提交，避免把全量文档堆进同一个 Batch。
func writeEntries(w *bluge.Writer, seg *segmenter, entries []IndexEntry) error {
	if len(entries) == 0 {
		return nil
	}
	const batchSize = 1000
	b := bluge.NewBatch()
	pending := 0
	flush := func() error {
		if pending == 0 {
			return nil
		}
		if err := w.Batch(b); err != nil {
			return fmt.Errorf("批量写入检索索引失败: %w", err)
		}
		b = bluge.NewBatch()
		pending = 0
		return nil
	}
	for _, e := range entries {
		if strings.TrimSpace(e.FileName) == "" {
			continue
		}
		id := fmt.Sprintf("%d", e.ID)
		b.Update(bluge.Identifier(id), buildSearchDoc(id, e.FileName, seg))
		pending++
		if pending >= batchSize {
			if err := flush(); err != nil {
				return err
			}
		}
	}
	return flush()
}

// IndexFile 将一条文件名写入索引。
// fileID 作为文档唯一标识，同名文件再次调用即更新（覆盖旧数据）。
// 文档写入完整词字段（store，供回读文件名）与片段字段（不 store，供子串召回）两个字段。
func (s *SearchIndex) IndexFile(fileID int64, fileName string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.rwMu.RLock()
	defer s.rwMu.RUnlock()

	if s.writer == nil {
		return fmt.Errorf("索引未打开")
	}
	if strings.TrimSpace(fileName) == "" {
		return fmt.Errorf("索引的文件名为空")
	}

	id := fmt.Sprintf("%d", fileID)
	if err := s.writer.Update(bluge.Identifier(id), buildSearchDoc(id, fileName, s.seg)); err != nil {
		return fmt.Errorf("写入索引失败: %w", err)
	}
	return nil
}

// IndexEntry 批量索引的一条记录
type IndexEntry struct {
	ID       int64
	FileName string
}

// IndexBatch 批量写入索引（一次性多个文档），适合全量构建时的批量导入。
func (s *SearchIndex) IndexBatch(entries []IndexEntry) error {
	if len(entries) == 0 {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.rwMu.RLock()
	defer s.rwMu.RUnlock()

	if s.writer == nil {
		return fmt.Errorf("索引未打开")
	}
	if err := writeEntries(s.writer, s.seg, entries); err != nil {
		return err
	}
	return nil
}

// Delete 从索引删除指定 fileID 的文档（文件删除/移动后需同步调用）。
func (s *SearchIndex) Delete(fileID int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.rwMu.RLock()
	defer s.rwMu.RUnlock()

	if s.writer == nil {
		return nil
	}
	id := bluge.Identifier(fmt.Sprintf("%d", fileID))
	if err := s.writer.Delete(id); err != nil {
		return fmt.Errorf("删除索引失败: %w", err)
	}
	return nil
}

// DeleteBatch 批量删除多个 fileID 的文档，供对齐/清理场景使用。
func (s *SearchIndex) DeleteBatch(fileIDs []int64) error {
	if len(fileIDs) == 0 {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.rwMu.RLock()
	defer s.rwMu.RUnlock()

	if s.writer == nil {
		return nil
	}
	b := bluge.NewBatch()
	for _, id := range fileIDs {
		b.Delete(bluge.Identifier(fmt.Sprintf("%d", id)))
	}
	if err := s.writer.Batch(b); err != nil {
		return fmt.Errorf("批量删除索引失败: %w", err)
	}
	return nil
}

// AllFileIDs 枚举当前索引中全部文档的 fileID（用于与索引表对齐，判定缺失/孤儿）。
func (s *SearchIndex) AllFileIDs() ([]int64, error) {
	s.rwMu.RLock()
	defer s.rwMu.RUnlock()
	if s.writer == nil {
		return nil, nil
	}

	reader, err := s.writer.Reader()
	if err != nil {
		return nil, fmt.Errorf("打开读端失败: %w", err)
	}
	defer reader.Close()

	// 用 MatchAll 查询命中全部文档，再回读存储的 _id 字段。
	// 分页拉取（每页 10000）避免一次性在内存里物化百万级匹配。
	const pageSize = 10000
	var ids []int64
	for from := 0; ; from += pageSize {
		req := bluge.NewTopNSearch(pageSize, bluge.NewMatchAllQuery()).SetFrom(from)
		dmi, err := reader.Search(context.Background(), req)
		if err != nil {
			return nil, fmt.Errorf("遍历索引文档失败: %w", err)
		}
		count := 0
		for {
			match, err := dmi.Next()
			if err != nil {
				return nil, fmt.Errorf("遍历索引 ID 失败: %w", err)
			}
			if match == nil {
				break
			}
			count++
			_ = match.VisitStoredFields(func(fieldName string, value []byte) bool {
				if fieldName == "_id" {
					if id, perr := strconv.ParseInt(string(value), 10, 64); perr == nil {
						ids = append(ids, id)
					}
					return false
				}
				return true
			})
		}
		if count < pageSize {
			break
		}
	}
	return ids, nil
}

// SearchFileIDs 按关键词从检索索引召回文件名匹配的文件记录 ID，按相关度降序返回。
//
// 语义：关键词之间为 AND（每个关键词都必须在文件名中命中）；单个关键词用片段分析器
// 切分为「完整词 + 2~4 位片段」并以 AND 组合，因此 ASCII 词的中段片段也能召回；
// 中文按 gse 完整词召回（不做字级片段，跨词边界的子串与单字符输入召回有限）。
func (s *SearchIndex) SearchFileIDs(ctx context.Context, keywords []string, limit int) ([]uint, error) {
	if s == nil || limit <= 0 || len(keywords) == 0 {
		return nil, nil
	}
	s.rwMu.RLock()
	writer := s.writer
	seg := s.seg
	s.rwMu.RUnlock()
	if writer == nil {
		return nil, nil
	}

	reader, err := writer.Reader()
	if err != nil {
		return nil, fmt.Errorf("打开读端失败: %w", err)
	}
	defer reader.Close()

	analyzer := newNgramAnalyzer(seg)
	bq := bluge.NewBooleanQuery()
	clauses := 0
	for _, kw := range keywords {
		kw = strings.ToLower(strings.TrimSpace(kw))
		if kw == "" {
			continue
		}
		sub := bluge.NewBooleanQuery()
		terms := 0
		for _, tok := range analyzer.Analyze([]byte(kw)) {
			term := string(tok.Term)
			if term == "" {
				continue
			}
			// 索引里长度 >4 的完整词只保证「作为整词出现」，直接要求它会漏掉中段子串
			// （如 report 无法命中 reporting）；这类词改由 2~4 位片段组合表达。
			if isASCIIWord(term) && len(term) > ngramMax {
				continue
			}
			sub.AddMust(bluge.NewTermQuery(term).SetField(FieldFileNameNgram))
			terms++
		}
		if terms == 0 {
			continue
		}
		bq.AddMust(sub)
		clauses++
	}
	if clauses == 0 {
		return nil, nil
	}

	dmi, err := reader.Search(ctx, bluge.NewTopNSearch(limit, bq))
	if err != nil {
		return nil, fmt.Errorf("检索索引查询失败: %w", err)
	}
	ids := make([]uint, 0, limit)
	for {
		match, err := dmi.Next()
		if err != nil {
			return ids, fmt.Errorf("遍历检索结果失败: %w", err)
		}
		if match == nil {
			break
		}
		_ = match.VisitStoredFields(func(fieldName string, value []byte) bool {
			if fieldName == "_id" {
				if id, perr := strconv.ParseUint(string(value), 10, 64); perr == nil && id > 0 {
					ids = append(ids, uint(id))
				}
				return false
			}
			return true
		})
	}
	return ids, nil
}

// suggestTerm 索引中一个关键词（去重后的 term）及其在全部文档中的出现次数。
type suggestTerm struct {
	term  string
	count uint64
}

// prefixRange 返回以 prefix 开头的词项字节区间 [start, end)。
// prefix 为空时返回 nil, nil（不设边界，覆盖全词表）。
// 上界取 prefix 末字节 +1 并截断尾部进位；全部字节均为 0xFF 时无上界。
func prefixRange(prefix string) (start, end []byte) {
	if prefix == "" {
		return nil, nil
	}
	start = []byte(prefix)
	end = append([]byte(nil), start...)
	for i := len(end) - 1; i >= 0; i-- {
		if end[i] < 0xFF {
			end[i]++
			return start, end[:i+1]
		}
	}
	return start, nil
}

// walkDictTerms 在完整词字段的 [start, end) 区间内枚举词项（nil 表示不设边界）。
// 回调返回 false 时提前结束。所有错误文案沿用现有中文表述。
func (s *SearchIndex) walkDictTerms(start, end []byte, fn func(term string, count uint64) bool) error {
	s.rwMu.RLock()
	defer s.rwMu.RUnlock()
	if s.writer == nil {
		return nil
	}

	reader, err := s.writer.Reader()
	if err != nil {
		return fmt.Errorf("打开读端失败: %w", err)
	}
	defer reader.Close()

	dict, err := reader.DictionaryIterator(FieldFileName, nil, start, end)
	if err != nil {
		return fmt.Errorf("打开词表迭代器失败: %w", err)
	}
	defer dict.Close()

	for {
		entry, err := dict.Next()
		if err != nil {
			return fmt.Errorf("遍历词表失败: %w", err)
		}
		if entry == nil {
			return nil
		}
		if !fn(entry.Term(), entry.Count()) {
			return nil
		}
	}
}

// SuggestKeywords 自动补全关键词：返回以 prefix 开头的最常见关键词（term），而非完整文件名。
// 只在前缀区间（[prefix, 上界)）内枚举词表，天然只含完整词、无 N-gram 碎片；
// 按出现频率排序，返回最多 limit 个。英文为小写，中文为语义词。
func (s *SearchIndex) SuggestKeywords(prefix string, limit int) ([]string, error) {
	want := strings.ToLower(strings.TrimSpace(prefix))
	start, end := prefixRange(want)

	var cand []suggestTerm
	if err := s.walkDictTerms(start, end, func(term string, count uint64) bool {
		cand = append(cand, suggestTerm{term: term, count: count})
		return true
	}); err != nil {
		return nil, err
	}
	// 区间左闭右开已保证前缀语义，无需再逐个 HasPrefix 过滤
	sort.SliceStable(cand, func(i, j int) bool { return cand[i].count > cand[j].count })

	out := make([]string, 0, limit)
	for i := 0; i < len(cand) && len(out) < limit; i++ {
		out = append(out, cand[i].term)
	}
	return out, nil
}

// SuggestCorrectKeywords 拼写纠错关键词：在词表中做编辑距离模糊匹配（fuzziness=2、prefix_length=1），
// 返回最相似的关键词，按（距离升序→频率降序）排序，最多 limit 个。
// 只扫描首字节区间内的词项，避免全词表枚举。
func (s *SearchIndex) SuggestCorrectKeywords(word string, limit int) ([]string, error) {
	want := strings.ToLower(strings.TrimSpace(word))
	if want == "" {
		return []string{}, nil
	}
	// 首字节区间与"首字符必须精确"的过滤完全等价
	start, end := prefixRange(want[:1])

	type scored struct {
		suggestTerm
		dist int
	}
	var cand []scored
	if err := s.walkDictTerms(start, end, func(term string, count uint64) bool {
		// 编辑距离 <=2 必然要求长度差 <=2，先按长度剪枝，跳过注定不能命中的候选，省去较贵的 DP
		if len(term) > len(want)+2 || len(term) < len(want)-2 {
			return true
		}
		d := editDistance(want, term)
		if d <= 2 {
			cand = append(cand, scored{suggestTerm: suggestTerm{term: term, count: count}, dist: d})
		}
		return true
	}); err != nil {
		return nil, err
	}
	sort.SliceStable(cand, func(i, j int) bool {
		if cand[i].dist != cand[j].dist {
			return cand[i].dist < cand[j].dist
		}
		return cand[i].count > cand[j].count
	})

	out := make([]string, 0, limit)
	for i := 0; i < len(cand) && len(out) < limit; i++ {
		out = append(out, cand[i].term)
	}
	return out, nil
}

// relatedDocsLimit 相关词推荐参与共现统计的命中文档上限，用于约束单次请求的分词与聚合开销。
const relatedDocsLimit = 200

// SuggestRelatedKeywords 相关词推荐：统计与已输入各段（空格分隔）同文件共现的其它关键词，
// 按共现文档数降序返回，供"输入空格后"给出下一段候选。只做共现、不要求词序相邻。
// 关键词取自命中文件名的完整词（中文语义单元 / 英文整词），不含 N-gram 碎片；
// 已输入段本身及其补全（如输入"年度"时的"年度报告"）不计入候选。
func (s *SearchIndex) SuggestRelatedKeywords(prefix string, limit int) ([]string, error) {
	terms := strings.Fields(strings.ToLower(strings.TrimSpace(prefix)))
	if len(terms) == 0 {
		return []string{}, nil
	}

	s.rwMu.RLock()
	defer s.rwMu.RUnlock()
	if s.writer == nil {
		return []string{}, nil
	}

	reader, err := s.writer.Reader()
	if err != nil {
		return nil, fmt.Errorf("打开读端失败: %w", err)
	}
	defer reader.Close()

	// 各输入段以前缀查询求交（Must），兼容用户当前段尚未输完的情况。
	// 命中片段字段以保留 ASCII 中段匹配；回读仍取完整词字段存储的原始文件名。
	bq := bluge.NewBooleanQuery()
	for _, t := range terms {
		bq.AddMust(bluge.NewPrefixQuery(t).SetField(FieldFileNameNgram))
	}

	dmi, err := reader.Search(context.Background(), bluge.NewTopNSearch(relatedDocsLimit, bq))
	if err != nil {
		return nil, fmt.Errorf("相关词查询失败: %w", err)
	}
	names, err := collectFileNames(dmi)
	if err != nil {
		return nil, err
	}

	// 按文档去重计数（文档频次），避免同一文件内重复出现的词被高估
	docFreq := make(map[string]int)
	for _, name := range names {
		seen := make(map[string]struct{})
		for _, w := range fullWords(s.seg, name) {
			if utf8.RuneCountInString(w) < 2 {
				continue
			}
			// 跳过已输入段本身及其补全：用户敲下空格即视该段已完整，不再推荐同段延伸
			// （如输入"年度"后不再推荐"年度报告"）
			if hasAnyPrefix(w, terms) {
				continue
			}
			if _, dup := seen[w]; dup {
				continue
			}
			seen[w] = struct{}{}
			docFreq[w]++
		}
	}

	cand := make([]suggestTerm, 0, len(docFreq))
	for w, c := range docFreq {
		cand = append(cand, suggestTerm{term: w, count: uint64(c)})
	}
	sort.Slice(cand, func(i, j int) bool {
		if cand[i].count != cand[j].count {
			return cand[i].count > cand[j].count
		}
		return cand[i].term < cand[j].term
	})

	out := make([]string, 0, limit)
	for i := 0; i < len(cand) && len(out) < limit; i++ {
		out = append(out, cand[i].term)
	}
	return out, nil
}

// hasAnyPrefix 判断 s 是否以 prefixes 中任一前缀开头（含完全相等）。
func hasAnyPrefix(s string, prefixes []string) bool {
	for _, p := range prefixes {
		if strings.HasPrefix(s, p) {
			return true
		}
	}
	return false
}

// editDistance 计算两个小写字符串的 Levenshtein 编辑距离（字节级，英文与中文 UTF-8 序列均适用）。
func editDistance(a, b string) int {
	la, lb := len(a), len(b)
	prev := make([]int, lb+1)
	cur := make([]int, lb+1)
	for j := 0; j <= lb; j++ {
		prev[j] = j
	}
	for i := 1; i <= la; i++ {
		cur[0] = i
		for j := 1; j <= lb; j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			cur[j] = min3(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
		}
		prev, cur = cur, prev
	}
	return prev[lb]
}

// min3 返回三个整数中的最小值
func min3(a, b, c int) int {
	if a < b {
		if a < c {
			return a
		}
		return c
	}
	if b < c {
		return b
	}
	return c
}

// AutoComplete 自动补全：基于前缀查询。
// 命中片段字段 file_name_ngram（含 N-gram），保留中段匹配能力；回读完整词字段存储的文件名。
// 返回最多 limit 个匹配的 file_name。前缀为人正常输入的内容，会经分析器处理。
func (s *SearchIndex) AutoComplete(prefix string, limit int) ([]string, error) {
	s.rwMu.RLock()
	defer s.rwMu.RUnlock()
	if s.writer == nil {
		return nil, nil
	}

	reader, err := s.writer.Reader()
	if err != nil {
		return nil, fmt.Errorf("打开读端失败: %w", err)
	}
	defer reader.Close()

	q := bluge.NewPrefixQuery(strings.ToLower(strings.TrimSpace(prefix))).
		SetField(FieldFileNameNgram)
	req := bluge.NewTopNSearch(limit, q)

	dmi, err := reader.Search(context.Background(), req)
	if err != nil {
		return nil, fmt.Errorf("前缀查询失败: %w", err)
	}
	return collectFileNames(dmi)
}

// SpellCheck 拼写纠错：基于模糊查询。
// 命中片段字段 file_name_ngram（含 N-gram），与自动补全召回口径一致；回读完整词字段存储的文件名。
// 设置 fuzziness=2、prefix_length=1（首字符必须精确，减少误纠音近词），
// 返回最多 limit 个最相似的文件名候选。
func (s *SearchIndex) SpellCheck(word string, limit int) ([]string, error) {
	s.rwMu.RLock()
	defer s.rwMu.RUnlock()
	if s.writer == nil {
		return nil, nil
	}

	reader, err := s.writer.Reader()
	if err != nil {
		return nil, fmt.Errorf("打开读端失败: %w", err)
	}
	defer reader.Close()

	q := bluge.NewFuzzyQuery(strings.ToLower(strings.TrimSpace(word))).
		SetFuzziness(2). // 编辑距离容差
		SetPrefix(1).    // 固定首字符，避免离谱建议
		SetField(FieldFileNameNgram)
	req := bluge.NewTopNSearch(limit, q)

	dmi, err := reader.Search(context.Background(), req)
	if err != nil {
		return nil, fmt.Errorf("模糊查询失败: %w", err)
	}
	return collectFileNames(dmi)
}

// CloseWriter 优雅关闭，确保内存索引数据安全刷盘后关闭句柄。
// 程序退出前必须调用，否则可能丢失最近写入的数据。
func (s *SearchIndex) CloseWriter() error {
	s.rwMu.Lock()
	defer s.rwMu.Unlock()

	if s.writer == nil {
		return nil
	}
	err := s.writer.Close()
	s.writer = nil
	return err
}

// collectFileNames 遍历迭代器，回读每条命中的 file_name 存储值。
func collectFileNames(dmi search.DocumentMatchIterator) ([]string, error) {
	result := make([]string, 0, 10)
	var visitErr error
	for {
		match, err := dmi.Next()
		if err != nil {
			return result, fmt.Errorf("遍历查询结果失败: %w", err)
		}
		if match == nil {
			break
		}
		// 命中即回读存储的文件名
		_ = match.VisitStoredFields(func(fieldName string, value []byte) bool {
			if fieldName == FieldFileName {
				result = append(result, string(value))
				return false // 已取到文件名，停止回调
			}
			return true
		})
		if visitErr != nil {
			return result, visitErr
		}
	}
	return result, nil
}
