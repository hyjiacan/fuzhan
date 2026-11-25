package services

import (
	"context"
	"testing"
	"time"

	"fuzhan/internal/appconfig"
	"fuzhan/internal/models"
	"fuzhan/internal/utils"
)

// stubFileSearcher 文件名召回的测试桩：返回预置 ID 序列，并记录收到的关键词。
type stubFileSearcher struct {
	ids []uint
	err error
}

func (s *stubFileSearcher) SearchFileIDs(_ context.Context, _ []string, _ int) ([]uint, error) {
	return s.ids, s.err
}

// TestSearchFilesMergesIndexAndNotes 验证「检索索引文件名召回 + 备注 LIKE」两路合并：
// 按 ID 去重、索引结果按相关度顺序在前、备注命中按路径升序追加，过滤条件对两路同时生效。
func TestSearchFilesMergesIndexAndNotes(t *testing.T) {
	db := newDepCountSearchDB(t)
	now := utils.Now()

	mk := func(name, notes string, status models.FileStatus) uint {
		rec := models.FileRecordPublic{FileRecordBase: models.FileRecordBase{
			FileName: name, FilePath: "/" + name, RootName: "docs", FullPath: "/docs/" + name,
			Status: status, ModTime: now, LastSyncedAt: now, Notes: notes,
		}}
		if err := db.Create(&rec).Error; err != nil {
			t.Fatalf("创建记录失败: %v", err)
		}
		return rec.ID
	}
	a := mk("a-name-hit.txt", "", models.FileStatusActive)         // 仅文件名命中
	mk("b-note-hit.txt", "包含 report 的备注", models.FileStatusActive) // 仅备注命中
	c := mk("c-both.txt", "备注也提到 report", models.FileStatusActive) // 两路同时命中，应去重
	mk("d-deleted.txt", "备注提到 report", models.FileStatusDeleted)   // 状态非活跃，两路都应被过滤

	svc := NewSearchService(db)
	svc.index = &stubFileSearcher{ids: []uint{c, a, 99999}} // 99999 不存在，应被丢弃

	results, err := svc.SearchFiles("report", []appconfig.DirectoryConfig{{Path: "/srv/docs"}}, 10*time.Second)
	if err != nil {
		t.Fatalf("搜索失败: %v", err)
	}

	got := make([]string, 0, len(results))
	for _, r := range results {
		got = append(got, r.Name)
	}
	// 索引相关度顺序（c、a）在前，备注命中（b）按路径升序追加；d 被过滤，99999 被丢弃
	want := []string{"c-both.txt", "a-name-hit.txt", "b-note-hit.txt"}
	if len(got) != len(want) {
		t.Fatalf("结果条数不符: %v，期望 %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("第 %d 条不符: %s，期望 %s", i, got[i], want[i])
		}
	}
}

// TestLoadHashMapCacheWatermarkAndTTL 验证哈希映射缓存的三条命中规则：
// TTL 内且水位不变命中；水位推进立即重载；TTL 到期即使水位不变也重载。
func TestLoadHashMapCacheWatermarkAndTTL(t *testing.T) {
	db := newDepCountSearchDB(t)
	svc := NewSearchService(db)

	rec := models.FileRecordPublic{FileRecordBase: models.FileRecordBase{
		FileName: "a.txt", FilePath: "/a.txt", RootName: "docs", FullPath: "/docs/a.txt",
		Status: models.FileStatusActive, Xxh3Hash: "hash-a", LastSyncedAt: utils.Now(),
	}}
	if err := db.Create(&rec).Error; err != nil {
		t.Fatalf("创建记录失败: %v", err)
	}

	first, err := svc.LoadHashMap("docs")
	if err != nil {
		t.Fatalf("首次加载失败: %v", err)
	}
	if first["/docs/a.txt"] != "hash-a" {
		t.Fatalf("首次加载内容不符: %v", first)
	}

	// 只改哈希、不动水位：TTL 内应命中缓存（旧值）
	if err := db.Model(&models.FileRecordPublic{}).Where("id = ?", rec.ID).
		UpdateColumn("xxh3_hash", "hash-a2").Error; err != nil {
		t.Fatalf("更新哈希失败: %v", err)
	}
	cached, err := svc.LoadHashMap("docs")
	if err != nil {
		t.Fatalf("读取缓存失败: %v", err)
	}
	if cached["/docs/a.txt"] != "hash-a" {
		t.Errorf("水位不变时应命中缓存，实际 %q", cached["/docs/a.txt"])
	}

	// 水位推进：立即重载
	if err := db.Model(&models.FileRecordPublic{}).Where("id = ?", rec.ID).
		UpdateColumn("last_synced_at", utils.Now().Add(time.Minute)).Error; err != nil {
		t.Fatalf("更新水位失败: %v", err)
	}
	fresh, err := svc.LoadHashMap("docs")
	if err != nil {
		t.Fatalf("水位变化后加载失败: %v", err)
	}
	if fresh["/docs/a.txt"] != "hash-a2" {
		t.Errorf("水位变化后应立即重载，实际 %q", fresh["/docs/a.txt"])
	}

	// TTL 到期：水位不变也重载
	svc.hashMu.Lock()
	svc.hashCache["docs"].updatedAt = utils.Now().Add(-2 * hashMapCacheTTL)
	svc.hashMu.Unlock()
	if err := db.Model(&models.FileRecordPublic{}).Where("id = ?", rec.ID).
		UpdateColumn("xxh3_hash", "hash-a3").Error; err != nil {
		t.Fatalf("更新哈希失败: %v", err)
	}
	afterTTL, err := svc.LoadHashMap("docs")
	if err != nil {
		t.Fatalf("TTL 到期后加载失败: %v", err)
	}
	if afterTTL["/docs/a.txt"] != "hash-a3" {
		t.Errorf("TTL 到期后应重载，实际 %q", afterTTL["/docs/a.txt"])
	}
}
