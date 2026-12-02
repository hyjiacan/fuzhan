package index

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"fuzhan/internal/appconfig"
	"fuzhan/internal/models"
	"fuzhan/internal/storage"
	"fuzhan/internal/utils"
	xxh3pkg "fuzhan/pkg/xxh3"

	"gorm.io/gorm"
)

// hashRecord 待计算哈希的文件记录（用于并发批次处理）
type hashRecord struct {
	ID       uint
	FilePath string
	RootName string
}

// HashWorker 哈希计算器
// 扫描所有 hash_status = 'pending' 的记录，按文件大小从小到大计算 hash。
// 单例运行：重复触发不重复启动，已在运行时新触发直接忽略。
type HashWorker struct {
	db          *gorm.DB
	rootNames   map[string]string
	storages    map[string]storage.Storage // rootName → Storage（远端后端注入）
	running     bool
	mu          sync.Mutex
	progress    HashProgress
	stats       HashStats
	taskService TaskRecorder // 可选，用于记录哈希任务到 task_records

	// ResidualDelay 主扫描中"仍被写入而跳过"的文件，其后的补算间隔。
	// MaxResidualBatches 补算的最大轮数；两者为 0 时跳过补算（兼容旧行为）。
	ResidualDelay      time.Duration
	MaxResidualBatches int
}

// SetStorages 注入公开多根目录的存储后端映射（rootName → Storage）。
func (w *HashWorker) SetStorages(storages map[string]storage.Storage) {
	w.storages = storages
}

// storageFor 返回指定根目录的存储后端。远端后端（非 local）时 remote=true，
// 哈希将通过 Storage 流式计算；本地后端（含未注入）保持 rootNames 物理路径语义。
// 与 Scanner.storageFor 语义一致。
func (w *HashWorker) storageFor(rootName string) (storage.Storage, bool) {
	st, ok := w.storages[rootName]
	if !ok || st == nil || st.Kind() == "local" {
		return nil, false
	}
	return st, true
}

// hashRemote 对远端存储对象计算 xxh3 哈希（流式读取，不落盘）。
// 对象存储无文件句柄与原子 stat，无法做写前后 size 一致性校验，直接流式计算。
func (w *HashWorker) hashRemote(ctx context.Context, st storage.Storage, path string) (string, error) {
	rc, err := st.Open(ctx, path)
	if err != nil {
		return "", err
	}
	defer rc.Close()
	return xxh3pkg.HashReader(rc)
}

// HashProgress 哈希计算进度
type HashProgress struct {
	Total   int64  `json:"total"`
	Done    int64  `json:"done"`
	Failed  int64  `json:"failed"`
	Current string `json:"current"`
	Running bool   `json:"running"`
}

// HashStats 失败统计
type HashStats struct {
	FileNotFound     int `json:"file_not_found"`
	PermissionDenied int `json:"permission_denied"`
	RootNotFound     int `json:"root_not_found"`
	OtherError       int `json:"other_error"`
}

// NewHashWorker 创建哈希计算器
func NewHashWorker(db *gorm.DB, rootNames map[string]string) *HashWorker {
	return &HashWorker{
		db:                 db,
		rootNames:          rootNames,
		ResidualDelay:      3 * time.Second,
		MaxResidualBatches: 5,
	}
}

// Trigger 触发哈希计算
func (w *HashWorker) Trigger(ctx context.Context) {
	w.mu.Lock()
	if w.running {
		w.mu.Unlock()
		return
	}
	w.running = true
	w.mu.Unlock()
	go w.run(ctx)
}

// Progress 返回当前进度
func (w *HashWorker) Progress() HashProgress {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.progress
}

// Stats 返回失败统计
func (w *HashWorker) Stats() HashStats {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.stats
}

// IsRunning 返回是否正在运行
func (w *HashWorker) IsRunning() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.running
}

// run 执行哈希计算
func (w *HashWorker) run(ctx context.Context) {
	defer func() {
		w.mu.Lock()
		w.running = false
		w.mu.Unlock()
	}()

	utils.Info("哈希计算任务开始")

	// 创建任务记录（供系统作业页面展示）
	var taskID uint
	if w.taskService != nil {
		if task, err := w.taskService.CreateTask("hash", "哈希计算", "auto"); err == nil {
			taskID = task.ID
			w.taskService.StartTask(taskID)
		}
	}

	tables := []string{
		models.FileRecordPublic{}.TableName(),
		models.FileRecordTemp{}.TableName(),
		models.FileRecordPrivate{}.TableName(),
	}

	// 统计总待处理数
	var total int64
	for _, name := range tables {
		var count int64
		if err := w.db.Table(name).
			Where("hash_status = ? AND is_dir = ?", "pending", false).
			Count(&count).Error; err == nil {
			total += count
		}
	}

	w.mu.Lock()
	w.progress = HashProgress{Total: total, Running: true}
	w.stats = HashStats{}
	w.mu.Unlock()

	var totalDone int64
	var totalFailed int64

	// 定时报告协程：每 2 秒更新一次进度，确保前端轮询时能获取到最新状态
	reportCtx, reportCancel := context.WithCancel(ctx)
	defer reportCancel()
	go func() {
		ticker := time.NewTicker(30 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-reportCtx.Done():
				return
			case <-ticker.C:
				w.mu.Lock()
				w.progress.Done = totalDone
				w.progress.Failed = totalFailed
				w.mu.Unlock()

				// 日志输出进度
				pct := 0
				if total > 0 {
					pct = int(float64(totalDone+totalFailed) / float64(total) * 100)
				}
				utils.Info("哈希计算进度",
					utils.Int64("total", total),
					utils.Int64("done", totalDone),
					utils.Int64("failed", totalFailed),
					utils.Int("percent", pct))
			}
		}
	}()

	for _, name := range tables {
		// 统计当前表的总待处理数
		var tableTotal int64
		if err := w.db.Table(name).
			Where("hash_status = ? AND is_dir = ?", "pending", false).
			Count(&tableTotal).Error; err == nil && tableTotal == 0 {
			continue // 跳过空表
		}

		done, failed := w.processTable(ctx, name, tableTotal)
		totalDone += done
		totalFailed += failed
		// 进度更新由定时协程负责，此处不再重复更新
	}

	// 进程关闭/热重启导致的中断：不再写库（数据库随后会被关闭），
	// 任务保持进行中，残留的 pending 记录由下次启动的扫描重新触发。
	if ctx.Err() != nil {
		utils.Info("哈希计算已中断",
			utils.Int64("done", totalDone),
			utils.Int64("total", total))
		return
	}

	w.mu.Lock()
	w.progress.Running = false
	w.progress.Current = ""
	w.progress.Done = totalDone
	w.progress.Failed = totalFailed
	w.mu.Unlock()

	if taskID > 0 && w.taskService != nil {
		w.taskService.UpdateTaskProgress(taskID, 100, totalDone, total)
		details := fmt.Sprintf("已计算 %d 个文件", totalDone)
		if totalFailed > 0 {
			details += fmt.Sprintf("，失败 %d 个", totalFailed)
		}
		w.taskService.UpdateTaskDetails(taskID, details)
		if totalFailed > 0 {
			w.taskService.FailTask(taskID, fmt.Sprintf("部分失败: %d/%d", totalFailed, total))
		} else {
			w.taskService.CompleteTask(taskID)
		}
	}

	utils.Info("哈希计算任务完成",
		utils.Int64("total", total),
		utils.Int64("done", totalDone),
		utils.Int64("failed", totalFailed))
}

// processTable 处理单个表中的 pending 记录。
// 正在写入的文件会被本轮跳过（保留 pending）并加入 skipped 集合，使主扫描的后续
// 批次不再重复拾取它们，避免对持续写入的文件忙循环。主扫描结束后对这类"欠账"
// 以 ResidualDelay 间隔补算最多 MaxResidualBatches 轮：期间写完的文件会命中并固化，
// 仍写入中的再次被跳过；达上限仍未写完则保留 pending，交由后续触发（上传收尾 /
// 下轮扫描）处理，绝不无限等待。
func (w *HashWorker) processTable(ctx context.Context, tableName string, tableTotal int64) (int64, int64) {
	var done, failed int64
	var skipped []uint
	const batchSize = 500

	// 主扫描：处理非持续写入中的 pending 记录。
	for {
		select {
		case <-ctx.Done():
			return done, failed
		default:
		}

		query := w.db.Table(tableName).
			Select("id, file_path, root_name").
			Where("hash_status = ? AND is_dir = ?", "pending", false).
			Order("file_size ASC").
			Limit(batchSize)
		if len(skipped) > 0 {
			query = query.Where("id NOT IN ?", skipped)
		}
		var records []hashRecord
		if err := query.Find(&records).Error; err != nil {
			utils.Warn("查询待计算 hash 记录失败",
				utils.String("table", tableName),
				utils.Err(err))
			return done, failed
		}

		if len(records) == 0 {
			break // 主扫描结束
		}

		batchDone, batchFailed, batchSkipped := w.processHashBatch(ctx, tableName, records)
		done += batchDone
		failed += batchFailed
		skipped = append(skipped, batchSkipped...)
	}

	// 残差补算：解决"外部直接写入而未走上传流程"的文件，在写入中被跳过、
	// 写完后又无 TriggerHash 补触发、从而滞留 pending 直到下轮扫描的问题。
	if w.MaxResidualBatches <= 0 || w.ResidualDelay <= 0 || len(skipped) == 0 {
		return done, failed
	}

	for batch := 0; batch < w.MaxResidualBatches; batch++ {
		select {
		case <-ctx.Done():
			return done, failed
		case <-time.After(w.ResidualDelay):
		}

		// 主扫描后仅"仍被写入"的记录残留在 pending；本轮重新全量选取 pending，
		// 已写完的会命中并固化，仍写入中的再次被跳过。
		query := w.db.Table(tableName).
			Select("id, file_path, root_name").
			Where("hash_status = ? AND is_dir = ?", "pending", false).
			Order("file_size ASC").
			Limit(batchSize)
		var records []hashRecord
		if err := query.Find(&records).Error; err != nil {
			utils.Warn("残差补算查询失败",
				utils.String("table", tableName),
				utils.Err(err))
			return done, failed
		}
		if len(records) == 0 {
			break // 欠账已补齐
		}

		batchDone, batchFailed, batchSkipped := w.processHashBatch(ctx, tableName, records)
		done += batchDone
		failed += batchFailed
		if len(batchSkipped) == 0 {
			break
		}
	}

	return done, failed
}

// processHashBatch 并发计算一批记录的哈希值，并在主 goroutine 统一写库。
// 哈希计算是纯磁盘 IO 类任务，可安全并行；SQLite 写操作集中串行执行，
// 避免并发写锁竞争。
func (w *HashWorker) processHashBatch(ctx context.Context, tableName string, records []hashRecord) (int64, int64, []uint) {
	type hashResult struct {
		id          uint
		hash        string
		errMsg      string
		errCategory string
		failed      bool
		skipped     bool // 文件在计算期间仍在被写入，本轮跳过（保留 pending，不落库）
	}

	// 每批重新读取配置，热保存后下一批任务自动生效。
	workerCount := appconfig.GetConfig().Index.HashWorkers
	const (
		defaultHashWorkers = 4
		maxHashWorkers     = 64
	)
	if workerCount <= 0 {
		workerCount = defaultHashWorkers
	}
	if workerCount > maxHashWorkers {
		workerCount = maxHashWorkers
	}
	if workerCount > len(records) {
		workerCount = len(records)
	}

	jobs := make(chan hashRecord, len(records))
	results := make(chan hashResult, len(records))

	var wg sync.WaitGroup
	wg.Add(workerCount)
	for i := 0; i < workerCount; i++ {
		go func() {
			defer wg.Done()
			for rec := range jobs {
				select {
				case <-ctx.Done():
					return
				default:
				}
				res := hashResult{id: rec.ID}
				rootPath, ok := w.rootNames[rec.RootName]
				st, remote := w.storageFor(rec.RootName)
				if !ok && !remote {
					res.failed = true
					res.errMsg = "root_not_found: " + rec.RootName
					res.errCategory = "rootNotFound"
				} else if remote {
					// 远端后端：对象可能改变写入中状态，无法可靠做"写前后 size 一致性"
					// 校验（对象存储无文件句柄与原子 stat），直接流式计算哈希。
					fullPath := "/" + strings.TrimPrefix(rec.FilePath, "/")
					h, err := w.hashRemote(ctx, st, fullPath)
					if err != nil {
						res.failed = true
						res.errMsg = categorizeError(fullPath, err)
						res.errCategory = classifyHashError(err)
					} else {
						res.hash = h
					}
				} else {
					fullPath := filepath.Join(rootPath, rec.FilePath)
					// 写保护：算前记录 size，算后再次校验。若前后不一致，说明文件
					// 此刻仍在写入/被修改，本轮跳过（不落库、保留 pending），避免把
					// 半截数据的 hash 固化；待文件真正写完稳定后由下一轮重算。
					preSize, preErr := statSize(fullPath)
					h, err := xxh3pkg.ComputeFileHash(fullPath)
					if err != nil {
						res.failed = true
						res.errMsg = categorizeError(fullPath, err)
						res.errCategory = classifyHashError(err)
					} else {
						afterSize, afterErr := statSize(fullPath)
						if preErr != nil || afterErr != nil || afterSize != preSize {
							res.skipped = true
						} else {
							res.hash = h
						}
					}
				}
				results <- res
			}
		}()
	}
	for _, r := range records {
		jobs <- r
	}
	close(jobs)
	wg.Wait()
	close(results)

	succIDs := make([]uint, 0, len(records))
	succHashes := make([]string, 0, len(records))
	skipIDs := make([]uint, 0)
	var done, failed int64
	for res := range results {
		if res.skipped {
			// 文件仍在写入：保留 pending，交由后续批次/下一轮重算
			skipIDs = append(skipIDs, res.id)
			continue
		}
		if res.failed {
			w.markFailed(tableName, res.id, res.errMsg, 0)
			failed++
			w.incStat(res.errCategory)
			continue
		}
		succIDs = append(succIDs, res.id)
		succHashes = append(succHashes, res.hash)
	}

	if len(succIDs) > 0 {
		release := lockWrite()
		if err := w.batchUpdateHashes(tableName, succIDs, succHashes); err != nil {
			utils.Warn("批量更新哈希记录失败",
				utils.Int("count", len(succIDs)),
				utils.String("table", tableName),
				utils.Err(err))
		} else {
			done += int64(len(succIDs))
		}
		release()
	}

	return done, failed, skipIDs
}

// statSize 读取文件当前大小（用于 hash 写前后一致性校验）。
// 声明为包级变量以便测试注入桩替换真实实现。
var statSize = func(path string) (int64, error) {
	fi, err := os.Stat(path)
	if err != nil {
		return -1, err
	}
	return fi.Size(), nil
}

// indexTableNames 三张索引表的表名白名单（取自模型 TableName()）。
// batchUpdateHashes 等需把表名拼入 SQL 的场景据此校验，杜绝任意表名注入。
var indexTableNames = map[string]struct{}{
	models.FileRecordPublic{}.TableName():  {},
	models.FileRecordTemp{}.TableName():    {},
	models.FileRecordPrivate{}.TableName(): {},
}

// isIndexTable 判断表名是否为受支持的索引表。
func isIndexTable(name string) bool {
	_, ok := indexTableNames[name]
	return ok
}

// batchUpdateHashes 用单条 "CASE id WHEN ... THEN ..." 批量写入哈希结果，
// 取代逐条 UPDATE，降低 SQLite 写放大与多次取写锁的交替成本。
// SQL 形态：UPDATE <table> SET xxh3_hash = CASE id WHEN ? THEN ? ... END,
//
//	hash_status=? , hash_error=?, hash_retries=? WHERE id IN (?,...)
//
// 表名来自模型 TableName()，并在此处按白名单校验（拼入 SQL 前）。
func (w *HashWorker) batchUpdateHashes(tableName string, ids []uint, hashes []string) error {
	if !isIndexTable(tableName) {
		return fmt.Errorf("非法的索引表名: %s", tableName)
	}
	var sb strings.Builder
	sb.WriteString("UPDATE ")
	sb.WriteString(tableName)
	sb.WriteString(" SET xxh3_hash = CASE id ")
	args := make([]interface{}, 0, len(ids)*2+3+len(ids))
	for i, id := range ids {
		sb.WriteString("WHEN ? THEN ? ")
		args = append(args, id, hashes[i])
	}
	sb.WriteString("END, hash_status = ?, hash_error = ?, hash_retries = ?")
	args = append(args, "done", "", 0)

	sb.WriteString(" WHERE id IN (")
	for i := range ids {
		if i > 0 {
			sb.WriteString(",")
		}
		sb.WriteString("?")
	}
	sb.WriteString(")")

	for _, id := range ids {
		args = append(args, id)
	}

	return w.db.Exec(sb.String(), args...).Error
}

// classifyHashError 将哈希计算错误归类为失败统计类别（fileNotFound/permissionDenied/fileLocked/otherError）
func classifyHashError(err error) string {
	if os.IsNotExist(err) {
		return "fileNotFound"
	}
	if os.IsPermission(err) {
		return "permissionDenied"
	}
	msg := strings.ToLower(err.Error())
	if strings.Contains(msg, "used by another process") ||
		strings.Contains(msg, "file locked") ||
		strings.Contains(msg, "text file busy") {
		return "fileLocked"
	}
	return "otherError"
}

// markFailed 标记记录为失败
func (w *HashWorker) markFailed(tableName string, id uint, errMsg string, retries int) {
	if !isIndexTable(tableName) {
		return
	}
	release := lockWrite()
	defer release()
	w.db.Table(tableName).Where("id = ?", id).Updates(map[string]interface{}{
		"hash_status":  "failed",
		"hash_error":   errMsg,
		"hash_retries": retries + 1,
	})
}

// incStat 递增失败统计
func (w *HashWorker) incStat(category string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	switch category {
	case "fileNotFound":
		w.stats.FileNotFound++
	case "permissionDenied":
		w.stats.PermissionDenied++
	case "rootNotFound":
		w.stats.RootNotFound++
	default:
		w.stats.OtherError++
	}
}

// categorizeError 分析错误类型并返回结构化错误描述
func categorizeError(path string, err error) string {
	if os.IsNotExist(err) {
		return fmt.Sprintf("file_not_found: %s", path)
	}
	if os.IsPermission(err) {
		return fmt.Sprintf("permission_denied: %s", path)
	}
	msg := strings.ToLower(err.Error())
	if strings.Contains(msg, "used by another process") ||
		strings.Contains(msg, "file locked") ||
		strings.Contains(msg, "text file busy") {
		return fmt.Sprintf("file_locked: %s", path)
	}
	return fmt.Sprintf("io_error: %s — %s", path, err.Error())
}
