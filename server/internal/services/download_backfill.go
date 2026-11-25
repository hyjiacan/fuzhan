package services

import (
	"time"

	"gorm.io/gorm"

	"fuzhan/internal/appmeta"
	"fuzhan/internal/models"
	"fuzhan/internal/utils"
)

// backfillBatchSize 回填时单批处理的主键区间跨度。
// 单条 UPDATE 全表会长时间持有写锁，改为按主键区间分批并让出写锁。
const backfillBatchSize = 5000

// backfillByIDRange 按 id BETWEEN ? AND ? 分批执行回填 UPDATE，批间短暂让出写锁。
// build 接收区间边界并返回 SQL 与参数（前两个参数必须是 start/end）。
// 返回成功批次累计的影响行数；某批失败即停止并保留已完成部分（回填均幂等，可下次重试）。
func backfillByIDRange(db *gorm.DB, table string, build func(start, end uint) (string, []interface{})) int64 {
	var maxID uint
	if err := db.Table(table).Select("COALESCE(MAX(id), 0)").Scan(&maxID).Error; err != nil {
		utils.Warn("查询回填主键上限失败", utils.String("table", table), utils.Err(err))
		return 0
	}
	var affected int64
	for start := uint(0); start < maxID; start += backfillBatchSize {
		stmt, args := build(start, start+backfillBatchSize)
		result := db.Exec(stmt, args...)
		if result.Error != nil {
			utils.Warn("分批回填失败", utils.String("table", table), utils.Err(result.Error))
			return affected
		}
		affected += result.RowsAffected
		time.Sleep(10 * time.Millisecond)
	}
	return affected
}

// BackfillPublicDownloadCounts 从下载记录(operation_records)统计各公共文件的下载次数并回写到文件索引表。
// 作为升级/启动时的一次性回填：仅处理 download_count 仍为 0 的记录，幂等且避免覆盖真实增量，
// 也避免每次启动都做全量重算。下载记录会实时递增，因此未回填过的文件其数量会持续准确。
// 计数口径与写入侧一致（dl_counted = 1，即公开来源、非预览、非断点续传/分段延续）。
func BackfillPublicDownloadCounts(db *gorm.DB) {
	if db == nil {
		return
	}
	if !db.Migrator().HasTable(&models.OperationRecord{}) || !db.Migrator().HasTable(&models.FileRecordPublic{}) {
		return
	}

	// 逐行的相关子查询在文件多时接近 O(文件数 × 记录数)，启动阶段会长时间无响应；
	// 改为单趟按 full_path 分组聚合，再按主键/路径分批回写（SQLite 的 UPDATE 不支持 LIMIT，
	// 故用 IN 分片控制单条语句的参数个数）。
	frpTable := models.FileRecordPublic{}.TableName()
	opTable := models.OperationRecord{}.TableName()

	type pathCount struct {
		FullPath string
		N        int64
	}
	var rows []pathCount
	if err := db.Table(opTable).
		Select("full_path, COUNT(*) AS n").
		Where("dl_counted = 1 AND deleted_at IS NULL AND full_path IS NOT NULL AND full_path <> ''").
		Group("full_path").
		Scan(&rows).Error; err != nil {
		utils.Warn("统计公共文件下载次数失败", utils.Err(err))
		return
	}

	// 每条 CASE 分支占 2 个参数，批次取 200 使参数总量远低于 SQLite 的变量上限。
	const batchSize = 200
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
		// 仍只处理 download_count = 0 的活跃文件；聚合结果中没有的路径本就应写 0，
		// 而原值已是 0，无需回写。
		stmt += ` END WHERE status = ? AND is_dir = ? AND download_count = 0 AND full_path IN (?)`
		args = append(args, models.FileStatusActive, false, batchPaths)

		result := db.Exec(stmt, args...)
		if result.Error != nil {
			utils.Warn("回填公共文件下载次数失败", utils.Err(result.Error))
			return
		}
		affected += result.RowsAffected
	}
	utils.Info("公共文件下载次数回填完成", utils.Int64("affected", affected))
}

// BackfillDownloadCounted 为存量操作记录补齐下载计数签名 dl_counted（= 公开且成功的下载事件）。
// 幂等：仅更新仍为 0 的记录，返回本次更新行数。返回 >0 说明该列刚被引入/补齐，
// 调用方应据此做一次全量对齐（RecountAllPublicDownloadCounts），使索引表计数与记录集一致。
//
// 说明：存量记录无法还原"当时是否为一次新下载请求"，只能按 dl_event+dl_ok 近似置位；
// 新写入的记录由各下载入口按请求级判定精确置位，此后不再产生偏差。
func BackfillDownloadCounted(db *gorm.DB) int64 {
	if db == nil || !db.Migrator().HasTable(&models.OperationRecord{}) {
		return 0
	}
	table := models.OperationRecord{}.TableName()
	result := backfillByIDRange(db, table, func(start, end uint) (string, []interface{}) {
		return `UPDATE ` + table + `
			SET dl_counted = 1
			WHERE id BETWEEN ? AND ? AND dl_event = 1 AND dl_ok = 1 AND dl_counted = 0 AND deleted_at IS NULL`,
			[]interface{}{start, end}
	})
	if result > 0 {
		utils.Info("下载计数签名回填完成", utils.Int64("affected", result))
	}
	return result
}

// BackfillFileRecordIDs 回填历史操作记录的 file_record_id：按路径反查公共文件索引记录 ID。
// 仅处理未关联（file_record_id 为 0 或 NULL）且为文件操作（upload/download/download-by-hash）
// 的记录，分批执行避免一次性大事务锁表。移动/重命名前的历史数据由此建立身份关联，
// 使最近/热门列表能在文件移动后仍定位到当前路径。
//
// 说明：定义 file_record_id 列之前写入的存量行取值为 NULL（AutoMigrate 追加列时不给默认值），
// 而新增行由 Go 零值写为 0。两种"未关联"取值都必须参与回填，否则 NULL 行在后续按身份/路径
// 过滤时两边都不命中而被丢弃。反查不到对应索引行时统一回填为 0（而非 NULL），
// 因此批次推进必须用 id 游标（不能按 file_record_id=0 反复取同一批）。
func BackfillFileRecordIDs(db *gorm.DB) {
	if db == nil {
		return
	}
	if !db.Migrator().HasTable(&models.OperationRecord{}) || !db.Migrator().HasTable(&models.FileRecordPublic{}) {
		return
	}

	const batchSize = 500
	var affected int64
	var cursor uint
	actions := []string{"upload", "download", "download-by-hash"}
	opTable := models.OperationRecord{}.TableName()
	frpTable := models.FileRecordPublic{}.TableName()
	// SQLite 的 UPDATE 语句不支持 LIMIT，改用先取一批待回填记录 id、再按 id 分批更新的方式
	for {
		var batchIDs []uint
		if err := db.Table(opTable).
			Where("COALESCE(file_record_id, 0) = ? AND action IN ? AND deleted_at IS NULL AND id > ?", 0, actions, cursor).
			Order("id ASC").
			Limit(batchSize).
			Pluck("id", &batchIDs).Error; err != nil {
			utils.Warn("查询待回填操作记录失败", utils.Err(err))
			return
		}
		if len(batchIDs) == 0 {
			break
		}
		cursor = batchIDs[len(batchIDs)-1]
		// 字符串拼接用 CONCAT（三库通用），不用 `||`（MySQL 默认按逻辑 OR 解析）。
		result := db.Exec(`UPDATE `+opTable+`
			SET file_record_id = COALESCE((
				SELECT MIN(frp.id) FROM `+frpTable+` frp
				WHERE frp.status = ? AND frp.deleted_at IS NULL
				  AND frp.root_name = `+opTable+`.root_name
				  AND (frp.full_path = `+opTable+`.full_path
				       OR frp.full_path = CONCAT('/', `+opTable+`.full_path))
			), 0)
			WHERE id IN ?`,
			models.FileStatusActive, batchIDs)
		if result.Error != nil {
			utils.Warn("回填操作记录 file_record_id 失败", utils.Err(result.Error))
			return
		}
		affected += result.RowsAffected
	}
	utils.Info("操作记录 file_record_id 回填完成", utils.Int64("affected", affected))
}

// BackfillOperationRecordSource 为存量下载记录补齐下载来源身份：公开来源(source_type=public)
// 采用 file_record_id 作为 source_id，私有/临时来源在各自下载入口新写入时已带 source_type/source_id。
// 幂等，仅处理 source_type 为空/非法的下载记录。
func BackfillOperationRecordSource(db *gorm.DB) {
	if db == nil {
		return
	}
	if !db.Migrator().HasTable(&models.OperationRecord{}) {
		return
	}
	table := models.OperationRecord{}.TableName()
	affected := backfillByIDRange(db, table, func(start, end uint) (string, []interface{}) {
		return `UPDATE ` + table + `
			SET source_type = ?,
			    source_id = COALESCE(file_record_id, 0)
			WHERE id BETWEEN ? AND ? AND action IN (?, ?) AND deleted_at IS NULL
			  AND (source_type IS NULL OR source_type = '')`,
			[]interface{}{models.SourceTypePublic, start, end, "download", "download-by-hash"}
	})
	utils.Info("操作记录下载来源回填完成", utils.Int64("affected", affected))
}

// search_word 物化列回填的 appmeta 门控键与版本；口径变化时递增 token 可重跑一次。
const (
	backfillKeySearchWord   = "backfill.operation_records.search_word"
	backfillTokenSearchWord = "v1"
)

// BackfillSearchWord 为存量搜索记录补齐小写规范化列 search_word，
// 口径与 OperationRecord.BeforeCreate 写入侧一致（仅小写 + 按列宽截断）。
// 通过 appmeta 门控只执行一次；按主键区间分批 UPDATE 并让出写锁，
// 中断时因未写 token 会重跑，且仅处理 search_word 为空的行，故幂等、可断点续跑。
func BackfillSearchWord(db *gorm.DB) {
	if db == nil || !db.Migrator().HasTable(&models.OperationRecord{}) {
		return
	}
	appmeta.RunOnce(db, backfillKeySearchWord, backfillTokenSearchWord, func() error {
		table := models.OperationRecord{}.TableName()
		var maxID uint
		if err := db.Table(table).Select("COALESCE(MAX(id), 0)").Scan(&maxID).Error; err != nil {
			utils.Warn("查询搜索词回填主键上限失败", utils.Err(err))
			return err
		}
		var affected int64
		for start := uint(0); start < maxID; start += backfillBatchSize {
			// SUBSTR 三库通用（SQLite 驱动未提供 LEFT），截断口径与 Go 侧 NormalizeSearchWord 一致。
			result := db.Exec(`UPDATE `+table+`
				SET search_word = SUBSTR(LOWER(search_query), 1, ?)
				WHERE id BETWEEN ? AND ? AND action = ? AND search_query <> ''
				  AND (search_word IS NULL OR search_word = '')`,
				models.SearchWordMaxLength, start, start+backfillBatchSize, "search")
			if result.Error != nil {
				utils.Warn("搜索词回填失败", utils.Err(result.Error))
				return result.Error
			}
			affected += result.RowsAffected
			time.Sleep(10 * time.Millisecond)
		}
		utils.Info("搜索关键词小写列回填完成", utils.Int64("affected", affected))
		return nil
	})
}

// BackfillDownloadSignature 为存量操作记录计算下载统计签名（dl_event/dl_ok），
// 与 OperationRecord.BeforeCreate 的写入侧计算保持同一套规则。
// 升级/启动时执行一次，幂等；2. 的 dl_event/dl_ok 列由 AutoMigrate 已先补齐。
func BackfillDownloadSignature(db *gorm.DB) {
	if db == nil {
		return
	}
	if !db.Migrator().HasTable(&models.OperationRecord{}) {
		return
	}
	table := models.OperationRecord{}.TableName()
	affected := backfillByIDRange(db, table, func(start, end uint) (string, []interface{}) {
		return `UPDATE ` + table + `
			SET dl_event = CASE
			      WHEN deleted_at IS NULL
			       AND action IN ('download', 'download-by-hash')
			       AND (source_type = 'public' OR source_type = '' OR source_type IS NULL)
			      THEN 1 ELSE 0 END,
			    dl_ok = CASE
			      WHEN (status = 'success' OR status = '' OR status IS NULL) THEN 1 ELSE 0 END
			WHERE id BETWEEN ? AND ?`,
			[]interface{}{start, end}
	})
	utils.Info("操作记录下载统计签名回填完成", utils.Int64("affected", affected))
}
