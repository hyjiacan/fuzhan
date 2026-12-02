package services

import (
	"gorm.io/gorm"

	"fuzhan/internal/models"
)

// 公共文件下载次数的聚合统计与批量回写。
// 回填（仅填 0）与全量对齐（先清零再无差别覆盖）共用同一套聚合口径与 CASE WHEN 回写逻辑。

// publicDownloadPathCount 单个公共文件的计数统计结果。
// N 为全渠道下载次数，NWeb 为其中经 web 渠道产生的次数（Web 端热门榜单口径）。
type publicDownloadPathCount struct {
	FullPath string
	N        int64
	NWeb     int64
}

// collectPublicDownloadCounts 按 full_path 聚合统计公共文件下载次数（口径：dl_counted=1）。
// 逐行的相关子查询在文件多时接近 O(文件数 × 记录数)，启动阶段会长时间无响应；
// 改为单趟按 full_path 分组聚合（命中 (dl_counted, full_path) 索引），再由调用方分批回写。
// 同趟计算 web 渠道次数，避免为 web 口径再扫一遍操作记录。
func collectPublicDownloadCounts(db *gorm.DB) ([]publicDownloadPathCount, error) {
	opTable := models.OperationRecord{}.TableName()
	var rows []publicDownloadPathCount
	err := db.Table(opTable).
		Select("full_path, COUNT(*) AS n, SUM(CASE WHEN channel = ? THEN 1 ELSE 0 END) AS n_web", models.ChannelWeb).
		Where("dl_counted = 1 AND deleted_at IS NULL AND full_path IS NOT NULL AND full_path <> ''").
		Group("full_path").
		Scan(&rows).Error
	return rows, err
}

// writePublicDownloadCountWebs 分批回写 download_count_web（仅填 0 的活跃文件，回填语义）。
// 用于 web 口径列首次引入时的存量回填；只处理 NWeb > 0 的路径，减少无意义批次与 SQL 体积。
func writePublicDownloadCountWebs(
	db *gorm.DB,
	rows []publicDownloadPathCount,
	batchSize int,
	onBatchError func(batchLen int, err error) bool,
) (int64, error) {
	frpTable := models.FileRecordPublic{}.TableName()
	filtered := make([]publicDownloadPathCount, 0, len(rows))
	for _, r := range rows {
		if r.NWeb > 0 {
			filtered = append(filtered, r)
		}
	}

	var affected int64
	for i := 0; i < len(filtered); i += batchSize {
		end := i + batchSize
		if end > len(filtered) {
			end = len(filtered)
		}
		batch := filtered[i:end]

		batchPaths := make([]string, 0, len(batch))
		stmt := `UPDATE ` + frpTable + ` SET download_count_web = CASE full_path`
		args := make([]interface{}, 0, len(batch)*2+3)
		for _, r := range batch {
			stmt += ` WHEN ? THEN ?`
			args = append(args, r.FullPath, r.NWeb)
			batchPaths = append(batchPaths, r.FullPath)
		}
		stmt += ` END WHERE status = ? AND is_dir = ? AND download_count_web = 0 AND full_path IN (?)`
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

// writePublicDownloadCounts 分批以 CASE WHEN 回写 download_count 与 download_count_web。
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
		args := make([]interface{}, 0, len(batch)*4+3)
		for _, r := range batch {
			stmt += ` WHEN ? THEN ?`
			args = append(args, r.FullPath, r.N)
			batchPaths = append(batchPaths, r.FullPath)
		}
		stmt += ` END, download_count_web = CASE full_path`
		for _, r := range batch {
			stmt += ` WHEN ? THEN ?`
			args = append(args, r.FullPath, r.NWeb)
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
