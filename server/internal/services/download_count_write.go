package services

import (
	"gorm.io/gorm"

	"fuzhan/internal/models"
)

// 公共文件下载次数的聚合统计与批量回写。
// 回填（仅填 0）与全量对齐（先清零再无差别覆盖）共用同一套聚合口径与 CASE WHEN 回写逻辑。

// publicDownloadPathCount 单个公共文件的计数统计结果
type publicDownloadPathCount struct {
	FullPath string
	N        int64
}

// collectPublicDownloadCounts 按 full_path 聚合统计公共文件下载次数（口径：dl_counted=1）。
// 逐行的相关子查询在文件多时接近 O(文件数 × 记录数)，启动阶段会长时间无响应；
// 改为单趟按 full_path 分组聚合（命中 (dl_counted, full_path) 索引），再由调用方分批回写。
func collectPublicDownloadCounts(db *gorm.DB) ([]publicDownloadPathCount, error) {
	opTable := models.OperationRecord{}.TableName()
	var rows []publicDownloadPathCount
	err := db.Table(opTable).
		Select("full_path, COUNT(*) AS n").
		Where("dl_counted = 1 AND deleted_at IS NULL AND full_path IS NOT NULL AND full_path <> ''").
		Group("full_path").
		Scan(&rows).Error
	return rows, err
}

// writePublicDownloadCounts 分批以 CASE WHEN 回写 download_count。
// onlyZero 为 true 时只更新 download_count = 0 的活跃文件（回填语义），
// 为 false 时覆盖全部活跃文件（全量对齐语义）。batchSize 控制单条 SQL 的参数数量。
// onBatchError 在单批失败时被调用，返回 true 表示继续后续批次，false 表示立即停止并返回该错误。
func writePublicDownloadCounts(
	db *gorm.DB,
	rows []publicDownloadPathCount,
	batchSize int,
	onlyZero bool,
	onBatchError func(batchLen int, err error) bool,
) (int64, error) {
	frpTable := models.FileRecordPublic{}.TableName()
	var affected int64
	for i := 0; i < len(rows); i += batchSize {
		end := i + batchSize
		if end > len(rows) {
			end = len(rows)
		}
		batch := rows[i:end]

		batchPaths := make([]string, 0, len(batch))
		stmt := `UPDATE ` + frpTable + ` SET download_count = CASE full_path`
		args := make([]interface{}, 0, len(batch)*2+3)
		for _, r := range batch {
			stmt += ` WHEN ? THEN ?`
			args = append(args, r.FullPath, r.N)
			batchPaths = append(batchPaths, r.FullPath)
		}
		if onlyZero {
			stmt += ` END WHERE status = ? AND is_dir = ? AND download_count = 0 AND full_path IN (?)`
		} else {
			stmt += ` END WHERE status = ? AND is_dir = ? AND full_path IN (?)`
		}
		args = append(args, models.FileStatusActive, false, batchPaths)

		result := db.Exec(stmt, args...)
		if result.Error != nil {
			if !onBatchError(len(batch), result.Error) {
				return affected, result.Error
			}
			continue
		}
		affected += result.RowsAffected
	}
	return affected, nil
}
