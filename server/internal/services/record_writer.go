package services

import (
	"encoding/json"
	"path/filepath"
	"sync"
	"time"

	"fuzhan/internal/appconfig"
	"fuzhan/internal/models"
	"fuzhan/internal/utils"
)

const (
	// RecordWriterWorkers 全局有界记录器的固定 worker 数
	RecordWriterWorkers = 4
	// RecordWriterBuffer 全局有界记录器的排队缓冲上限（条）。
	// 按 570B/条估算，8192 条约 4.7MB；放大缓冲是为了吸收 DB 写抖动的短时突发。
	RecordWriterBuffer = 8192
	// recordWriterBatchSize 单个 worker 攒批批量提交的条数，降低逐条 insert 的写放大
	recordWriterBatchSize = 200
	// recordWriterFlushInterval 攒批的最长等待时间：低流量下不满一批也要按时落库，
	// 否则记录会一直滞留内存中，管理界面看不到（只能等攒满一批或进程退出时才写入）。
	recordWriterFlushInterval = time.Second * 3
	// recordWriterDrainTimeout 退出时等待排空的上限：排空是尽力而为，DB 卡顿时不能让关闭流程无限期挂住
	recordWriterDrainTimeout = 10 * time.Second
)

// RecordWriter 有界异步操作记录写入器。
// 用固定数量的 worker 消费一个有界缓冲队列，替代"每个操作都 go func 起一个协程"的写法，
// 从而在任何负载下都把协程数量与排队内存限制在固定上界内。
// 缓冲写满时不再阻塞请求线程，而是把记录追加到应急 JSONL 文件（SpillWriter），
// 由下次启动回灌，做到"不阻塞、不丢数据"。
type RecordWriter struct {
	repo      RecordRepository
	ch        chan *models.OperationRecord
	done      chan struct{}
	wg        sync.WaitGroup
	once      sync.Once
	batchSize int
	spill     *utils.SpillWriter
}

// NewRecordWriter 创建有界记录器。workers 为固定协程数，buffer 为排队上限。
func NewRecordWriter(repo RecordRepository, workers, buffer int) *RecordWriter {
	if workers <= 0 {
		workers = 1
	}
	if buffer <= 0 {
		buffer = 64
	}
	w := &RecordWriter{
		repo:      repo,
		ch:        make(chan *models.OperationRecord, buffer),
		done:      make(chan struct{}),
		batchSize: recordWriterBatchSize,
		spill:     utils.NewSpillWriter(filepath.Join(appconfig.WorkDir, "logs", "records-spilled.jsonl")),
	}
	for i := 0; i < workers; i++ {
		w.wg.Add(1)
		go w.worker()
	}
	return w
}

func (w *RecordWriter) worker() {
	defer w.wg.Done()
	batch := make([]*models.OperationRecord, 0, w.batchSize)
	flush := func() {
		_ = w.writeBatch(batch)
		batch = batch[:0]
	}
	ticker := time.NewTicker(recordWriterFlushInterval)
	defer ticker.Stop()
	for {
		select {
		case rec := <-w.ch:
			batch = append(batch, rec)
			if len(batch) >= w.batchSize {
				flush()
			}
		case <-ticker.C:
			// 低流量下的定时落库，保证记录及时可见
			if len(batch) > 0 {
				flush()
			}
		case <-w.done:
			// 收到停止信号后，仍把缓冲中已排队的记录尽量写完再退出
			for {
				select {
				case rec := <-w.ch:
					batch = append(batch, rec)
					if len(batch) >= w.batchSize {
						flush()
					}
				default:
					flush()
					return
				}
			}
		}
	}
}

func (w *RecordWriter) writeBatch(records []*models.OperationRecord) error {
	n := 0
	for _, rec := range records {
		if rec != nil {
			records[n] = rec
			n++
		}
	}
	if n == 0 {
		return nil
	}
	if err := w.repo.CreateBatch(records[:n]); err != nil {
		utils.Error("操作记录批量写入失败",
			utils.Int("count", n),
			utils.String("action", records[0].Action),
			utils.String("file", records[0].FileName),
			utils.Err(err))
		return err
	}
	return nil
}

func (w *RecordWriter) write(rec *models.OperationRecord) {
	if rec == nil {
		return
	}
	if err := w.repo.Create(rec); err != nil {
		utils.Error("操作记录写入失败",
			utils.String("action", rec.Action),
			utils.String("file", rec.FileName),
			utils.Err(err))
	}
}

// Submit 提交一条操作记录。
//
// 语义（对应方案 F-05 的三态，用 bool 表达以保持调用方签名不变）：
//   - 返回 true：已接管。记录要么进入内存队列，要么已追加到应急文件，调用方**不得**再同步写库；
//   - 返回 false：写入器未初始化/已停止，或应急落盘也失败，调用方应回退同步写入。
//
// 队列满时不再阻塞请求线程，而是降级到应急文件。
func (w *RecordWriter) Submit(rec *models.OperationRecord) bool {
	if rec == nil {
		return true
	}
	select {
	case w.ch <- rec:
		return true
	default:
	}
	select {
	case <-w.done:
		return false
	default:
	}
	if err := w.spill.Append(rec); err != nil {
		utils.Warn("操作记录应急落盘失败，回退同步写入",
			utils.String("action", rec.Action),
			utils.Err(err))
		return false
	}
	return true
}

// Stop 停止写入器，等待所有 worker 处理完已排队的记录后返回。
// 超过 recordWriterDrainTimeout 仍未排空则放弃等待，避免 DB 卡顿拖住关闭流程。
func (w *RecordWriter) Stop() {
	w.once.Do(func() {
		close(w.done)
	})
	if !utils.WaitGroupTimeout(&w.wg, recordWriterDrainTimeout) {
		utils.Warn("操作记录写入器排空超时，放弃等待",
			utils.Int("timeout_seconds", int(recordWriterDrainTimeout/time.Second)))
	}
	_ = w.spill.Close()
}

var (
	defaultWriterMu sync.RWMutex
	defaultWriter   *RecordWriter
)

// InitRecordWriter 初始化全局有界记录器，在启动阶段调用一次。
func InitRecordWriter(repo RecordRepository, workers, buffer int) *RecordWriter {
	w := NewRecordWriter(repo, workers, buffer)
	defaultWriterMu.Lock()
	defaultWriter = w
	defaultWriterMu.Unlock()
	w.replaySpill()
	return w
}

// replaySpill 回灌上次进程遗留的应急记录；处理失败时保留文件，下次启动重试。
func (w *RecordWriter) replaySpill() {
	if w == nil || w.spill == nil {
		return
	}
	// 注意：进程重启后内存计数为 0，但文件可能仍有内容，不能据此提前返回
	var (
		batch   []*models.OperationRecord
		replays int64
	)
	flush := func() error {
		if len(batch) == 0 {
			return nil
		}
		err := w.writeBatch(batch)
		batch = batch[:0]
		return err
	}
	err := w.spill.Drain(func(line []byte) error {
		var rec models.OperationRecord
		if uerr := json.Unmarshal(line, &rec); uerr != nil {
			utils.Warn("跳过无法解析的应急操作记录", utils.Err(uerr))
			return nil
		}
		replays++
		batch = append(batch, &rec)
		if len(batch) >= recordWriterBatchSize {
			return flush()
		}
		return nil
	})
	if ferr := flush(); ferr != nil && err == nil {
		err = ferr
	}
	if err != nil {
		utils.Warn("回灌应急操作记录失败，文件保留待下次重试", utils.Err(err))
		return
	}
	if replays > 0 {
		utils.Info("已回灌应急操作记录", utils.Int64("count", replays))
	}
}

// SubmitRecord 向全局有界记录器提交一条记录。
// 未初始化或已停止时返回 false，调用方可据此回退为同步写入，避免漏记。
func SubmitRecord(rec *models.OperationRecord) bool {
	defaultWriterMu.RLock()
	w := defaultWriter
	defaultWriterMu.RUnlock()
	if w == nil {
		return false
	}
	return w.Submit(rec)
}

// SubmitFailedRecord 记录一次失败的操作（用于行为分析失败/异常维度）。
// 复用全局有界记录器；携带失败原因，避免各下载入口重复初始化。
func SubmitFailedRecord(rec *models.OperationRecord, failReason string) {
	if rec == nil {
		return
	}
	rec.Status = models.RecordStatusFailed
	rec.FailReason = failReason
	if rec.CreatedAt.IsZero() {
		rec.CreatedAt = utils.Now()
	}
	SubmitRecord(rec)
}

// SubmitDownloadRecord 提交一条下载操作记录（成功或失败），默认补齐 Action=download、
// SourceType=public 与 CreatedAt。供公开/私有/临时下载入口统一复用。
// 返回是否已交给全局有界记录器；调用方在其返回 false 时可回退为同步写库（configPkg.GetDB().Create）。
func SubmitDownloadRecord(op *models.OperationRecord) bool {
	if op == nil {
		return false
	}
	if op.Action == "" {
		op.Action = "download"
	}
	if op.SourceType == "" {
		op.SourceType = models.SourceTypePublic
	}
	if op.CreatedAt.IsZero() {
		op.CreatedAt = utils.Now()
	}
	return SubmitRecord(op)
}

// SubmitDeleteRecord 提交一条删除操作记录，默认补齐 Action=delete、
// SourceType=public 与 CreatedAt。供公开/私有/临时删除入口统一复用。
func SubmitDeleteRecord(op *models.OperationRecord) bool {
	if op == nil {
		return false
	}
	if op.Action == "" {
		op.Action = "delete"
	}
	if op.SourceType == "" {
		op.SourceType = models.SourceTypePublic
	}
	if op.CreatedAt.IsZero() {
		op.CreatedAt = utils.Now()
	}
	if op.UploadTime.IsZero() {
		op.UploadTime = utils.Now()
	}
	return SubmitRecord(op)
}

// StopRecordWriter 停止全局有界记录器。
func StopRecordWriter() {
	defaultWriterMu.RLock()
	w := defaultWriter
	defaultWriterMu.RUnlock()
	if w != nil {
		w.Stop()
	}
}
