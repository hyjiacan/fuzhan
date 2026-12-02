package search

import (
	"context"
	"fmt"
	"os"
	"time"

	"gorm.io/gorm"

	"fuzhan/internal/models"
	"fuzhan/internal/utils"
)

// ReconcileResult 对齐结果统计
type ReconcileResult struct {
	IndexedTotal   int64 `json:"indexed_total"`   // DB 中 active 记录总数（补缺失的参考基数）
	MissingIndexed int64 `json:"missing_indexed"` // DB 有而索引无、已补齐的条数
	OrphansTotal   int64 `json:"orphans_total"`   // 索引中应被清理的孤儿总数
	OrphansRemoved int64 `json:"orphans_removed"` // 索引有而 DB 无、已清理的条数
}

// listActiveFiles 分页读取 file_records_public 中 status=active 的全部（ID + 文件名）。
func listActiveFiles(db *gorm.DB) ([]IndexEntry, error) {
	const pageSize = 500
	var out []IndexEntry
	var lastID uint
	for {
		var records []models.FileRecordPublic
		if err := db.Model(&models.FileRecordPublic{}).
			Where("status = ? AND id > ?", models.FileStatusActive, lastID).
			Order("id").
			Limit(pageSize).
			Find(&records).Error; err != nil {
			return nil, fmt.Errorf("读取文件记录失败: %w", err)
		}
		if len(records) == 0 {
			break
		}
		for _, r := range records {
			out = append(out, IndexEntry{ID: int64(r.ID), FileName: r.FileName})
		}
		lastID = records[len(records)-1].ID
		if len(records) < pageSize {
			break
		}
	}
	return out, nil
}

// RebuildFromDB 从数据库索引表全量重建检索索引，并在完成后原子热替换。
//
// 重建全程在影子目录（<dir>.rebuild.<nano>）用独立 writer 进行，不触碰线上索引，
// 因此重建期间的查询始终命中旧索引（完整、一致、零写锁阻塞）。全部写盘成功后，
// 在 rwMu 写锁下只做换盘：关闭旧 writer、把旧目录改名为待清理目录、将影子目录
// 重命名为规范目录并重新打开；旧目录的实际删除放在锁外完成。
func (s *SearchIndex) RebuildFromDB(db *gorm.DB) error {
	if s == nil || s.writer == nil {
		return fmt.Errorf("索引未打开")
	}
	if db == nil {
		return fmt.Errorf("数据库未初始化")
	}

	entries, err := listActiveFiles(db)
	if err != nil {
		return err
	}

	// 影子目录与规范目录同前缀不同后缀，避免与线上索引竞争文件锁。
	shadowDir := fmt.Sprintf("%s.rebuild.%d", s.dir, time.Now().UnixNano())
	shadowWriter, err := openBlugeWriter(shadowDir, s.seg)
	if err != nil {
		return fmt.Errorf("打开影子重建索引失败: %w", err)
	}

	// 一次性写入全部条目；空库则影子索引为空（等价清空线上索引）。
	if err := writeEntries(shadowWriter, s.seg, entries); err != nil {
		_ = shadowWriter.Close()
		_ = os.RemoveAll(shadowDir)
		return fmt.Errorf("写入影子索引失败: %w", err)
	}
	if err := shadowWriter.Close(); err != nil {
		_ = os.RemoveAll(shadowDir)
		return fmt.Errorf("刷新影子索引失败: %w", err)
	}

	// 原子热替换：写锁内只做近距离换盘（关闭 → 挪走旧目录 → 提升影子目录 → 重新打开），
	// 目录删除等慢操作放到锁外，查询全程要么读旧、要么读新。
	s.rwMu.Lock()

	oldWriter := s.writer
	originalDir := s.dir
	// 关闭必须先于 rename（Windows 上打开中的句柄会导致改名失败）
	if oldWriter != nil {
		if cerr := oldWriter.Close(); cerr != nil {
			s.rwMu.Unlock()
			_ = os.RemoveAll(shadowDir)
			return fmt.Errorf("关闭旧索引失败: %w", cerr)
		}
		s.writer = nil
	}

	// 先把旧目录整体挪开（同盘 rename 极快），锁内不做删除
	retireDir := fmt.Sprintf("%s.old.%d", originalDir, time.Now().UnixNano())
	retireOK := false
	if err := os.Rename(originalDir, retireDir); err == nil {
		retireOK = true
	}

	newDir := originalDir
	if err := os.Rename(shadowDir, originalDir); err != nil {
		// 旧目录未能挪开或跨设备时，回退为直接把影子目录作为索引目录
		newDir = shadowDir
		utils.Warn("检索索引热替换目录提升失败，将以影子目录作为索引目录", utils.Err(err))
	}

	nw, oerr := openBlugeWriter(newDir, s.seg)
	if oerr != nil {
		s.rwMu.Unlock()
		_ = os.RemoveAll(shadowDir)
		return fmt.Errorf("热替换后重新打开索引失败: %w", oerr)
	}
	s.writer = nw
	s.dir = newDir
	s.rwMu.Unlock()

	// 锁外清理被替换下来的旧目录
	if retireOK {
		if err := os.RemoveAll(retireDir); err != nil {
			utils.Warn("清理旧检索索引目录失败",
				utils.String("dir", retireDir),
				utils.Err(err))
		}
	} else if newDir != originalDir {
		// 旧目录仍留在原位且已不再使用，锁外删除
		if err := os.RemoveAll(originalDir); err != nil {
			utils.Warn("清理旧检索索引目录失败",
				utils.String("dir", originalDir),
				utils.Err(err))
		}
	}
	return nil
}

// ReconcileIndex 将检索索引与索引表对齐（本质是两集合求差，而非全量重建）：
//   - 补齐缺失：索引表有、索引无的 fileID → IndexFile（幂等覆盖）
//   - 清理孤儿：索引有、索引表无的 fileID → Delete
//
// ctx 取消后在分页读取、补齐、清理三个环节的边界处尽快返回，避免关闭/热重启时
// 长时间占着索引写锁与数据库连接。
// progress 可选，用于上报任务进度（done/total）。返回差异统计。
func (s *SearchIndex) ReconcileIndex(ctx context.Context, db *gorm.DB, progress func(done, total int64)) (*ReconcileResult, error) {
	if s.writer == nil {
		return nil, fmt.Errorf("索引未打开")
	}
	if db == nil {
		return nil, fmt.Errorf("数据库未初始化")
	}
	if ctx == nil {
		ctx = context.Background()
	}

	// 1. 读取索引表全部 active 记录（id + 文件名）
	const pageSize = 500
	dbFiles := make(map[int64]string)
	var lastID uint
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		var records []models.FileRecordPublic
		if err := db.Model(&models.FileRecordPublic{}).
			Where("status = ? AND id > ?", models.FileStatusActive, lastID).
			Order("id").
			Limit(pageSize).
			Find(&records).Error; err != nil {
			return nil, fmt.Errorf("读取文件记录失败: %w", err)
		}
		if len(records) == 0 {
			break
		}
		for _, r := range records {
			dbFiles[int64(r.ID)] = r.FileName
		}
		lastID = records[len(records)-1].ID
		if len(records) < pageSize {
			break
		}
	}

	// 2. 枚举检索索引中全部 fileID
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	indexIDs, err := s.AllFileIDs()
	if err != nil {
		return nil, fmt.Errorf("枚举检索索引失败: %w", err)
	}
	indexSet := make(map[int64]struct{}, len(indexIDs))
	for _, id := range indexIDs {
		indexSet[id] = struct{}{}
	}

	// 3. 求差
	result := &ReconcileResult{
		IndexedTotal: int64(len(dbFiles)),
		OrphansTotal: int64(len(indexIDs) - countIntersection(dbFiles, indexSet)),
	}
	missing := make([]IndexEntry, 0)
	orphans := make([]int64, 0)
	for id, name := range dbFiles {
		if _, ok := indexSet[id]; !ok {
			missing = append(missing, IndexEntry{ID: id, FileName: name})
		}
	}
	for id := range indexSet {
		if _, ok := dbFiles[id]; !ok {
			orphans = append(orphans, id)
		}
	}
	result.MissingIndexed = int64(len(missing))
	result.OrphansRemoved = int64(len(orphans))

	totalSteps := int64(len(missing)) + int64(len(orphans))
	doneSteps := int64(0)
	if progress == nil {
		progress = func(done, total int64) {}
	}

	// 4. 分批补齐缺失 / 清理孤儿
	for i := 0; i < len(missing); i += pageSize {
		if err := ctx.Err(); err != nil {
			return result, err
		}
		end := i + pageSize
		if end > len(missing) {
			end = len(missing)
		}
		if err := s.IndexBatch(missing[i:end]); err != nil {
			return result, fmt.Errorf("补齐缺失索引失败: %w", err)
		}
		doneSteps += int64(end - i)
		progress(doneSteps, totalSteps)
	}
	for i := 0; i < len(orphans); i += pageSize {
		if err := ctx.Err(); err != nil {
			return result, err
		}
		end := i + pageSize
		if end > len(orphans) {
			end = len(orphans)
		}
		if err := s.DeleteBatch(orphans[i:end]); err != nil {
			return result, fmt.Errorf("清理孤儿索引失败: %w", err)
		}
		doneSteps += int64(end - i)
		progress(doneSteps, totalSteps)
	}

	if totalSteps > 0 {
		progress(totalSteps, totalSteps)
	}
	return result, nil
}

// countIntersection 统计两集合交集元素个数
func countIntersection(m map[int64]string, s map[int64]struct{}) int {
	n := 0
	for k := range m {
		if _, ok := s[k]; ok {
			n++
		}
	}
	return n
}
