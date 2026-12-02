package security

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"sync"
	"time"

	"fuzhan/internal/appconfig"
	"fuzhan/internal/message"
	"fuzhan/internal/models"
	"fuzhan/internal/repositories"
	"fuzhan/internal/utils"
	"fuzhan/internal/webhook"
)

const (
	// WriterWorkers 全局有界安全事件写入器的固定 worker 数
	WriterWorkers = 2
	// WriterBuffer 全局有界安全事件写入器的排队缓冲上限（条）。
	// 按 456B/条估算，16384 条约 7.5MB，用于吸收攻击爆发时的短时尖峰。
	WriterBuffer = 16384
	// writerBatchSize 单个 worker 攒批批量提交的条数，降低逐条 insert 的写放大
	writerBatchSize = 100
	// writerFlushInterval 单个 worker 攒批落库的时间兜底：即使不满 writerBatchSize 也按该间隔刷库，
	// 避免低流量时事件长期滞留内存（只有攒满一批或进程退出时才落库）
	writerFlushInterval = time.Second
	// writerDrainTimeout 退出时等待排空的上限：排空是尽力而为，DB 卡顿时不能让关闭流程无限期挂住
	writerDrainTimeout = 10 * time.Second
	// writerDedupCacheMax 窗口合并缓存的条目上限：超出后按比例淘汰一部分条目（不是整体清空），
	// 由 dedup_key 唯一索引兜底避免重复行，内存不会无界增长
	writerDedupCacheMax = 4096
)

// SecurityEventWriter 有界异步安全事件写入器。
// 攻击场景下事件可能成片爆发（暴破/扫描），用固定数量 worker 消费有界缓冲，
// 把协程数量与排队内存限制在固定上界内，同时避免每次拒绝请求同步写库拖慢响应。
// 缓冲写满时不再阻塞请求线程，而是追加到应急 JSONL 文件，由下次启动回灌，做到不丢事件。
//
// 落库前按 models.LogDedupWindow 合并：同一窗口内签名一致的事件累加到同一行
// （repeat_count 计次），把「每个被拒请求一行」压缩为「每窗口一行」。
type SecurityEventWriter struct {
	repo      SecurityEventStore
	ch        chan *models.SecurityEvent
	done      chan struct{}
	wg        sync.WaitGroup
	once      sync.Once
	batchSize int
	spill     *utils.SpillWriter
	// cache 窗口合并缓存：合并键 -> 已落库行状态
	cache *utils.LogDedupCache
	// writeMu 串行化「缓存判读 + 落库」，避免多 worker 并发累加同一行时互相覆盖计数
	writeMu sync.Mutex
}

// NewSecurityEventWriter 创建有界安全事件写入器
func NewSecurityEventWriter(repo SecurityEventStore, workers, buffer int) *SecurityEventWriter {
	if workers <= 0 {
		workers = 1
	}
	if buffer <= 0 {
		buffer = 64
	}
	w := &SecurityEventWriter{
		repo:      repo,
		ch:        make(chan *models.SecurityEvent, buffer),
		done:      make(chan struct{}),
		batchSize: writerBatchSize,
		spill:     utils.NewSpillWriter(filepath.Join(appconfig.WorkDir, "logs", "security-spilled.jsonl")),
		cache:     utils.NewLogDedupCache(writerDedupCacheMax),
	}
	for i := 0; i < workers; i++ {
		w.wg.Add(1)
		go w.worker()
	}
	return w
}

func (w *SecurityEventWriter) worker() {
	defer w.wg.Done()
	batch := make([]*models.SecurityEvent, 0, w.batchSize)
	flush := func() {
		_ = w.writeBatch(batch)
		batch = batch[:0]
	}
	// 时间兜底：低流量下不足一批时也能及时落库，避免事件滞留内存直到退出
	ticker := time.NewTicker(writerFlushInterval)
	defer ticker.Stop()
	for {
		select {
		case ev := <-w.ch:
			batch = append(batch, ev)
			if len(batch) >= w.batchSize {
				flush()
			}
		case <-ticker.C:
			flush()
		case <-w.done:
			for {
				select {
				case ev := <-w.ch:
					batch = append(batch, ev)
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

// writeBatch 落库一批安全事件：先按合并键聚合，再分流「新行插入」与「已有行累加更新」。
func (w *SecurityEventWriter) writeBatch(events []*models.SecurityEvent) error {
	// 1) 过滤空记录并补齐合并字段（应急回灌的历史事件同样会重算合并键）
	n := 0
	for _, ev := range events {
		if ev == nil {
			continue
		}
		ev.NormalizeMerge()
		events[n] = ev
		n++
	}
	if n == 0 {
		return nil
	}

	// 2) 同批内先聚合：一波同质事件只产生一次写库
	groups := make([]*models.SecurityEvent, 0, n)
	byKey := make(map[string]*models.SecurityEvent, n)
	for _, ev := range events[:n] {
		if g, ok := byKey[ev.DedupKey]; ok {
			if ev.RepeatCount > 0 {
				g.RepeatCount += ev.RepeatCount
			} else {
				g.RepeatCount++
			}
			if ev.LastSeenAt.After(g.LastSeenAt) {
				g.LastSeenAt = ev.LastSeenAt
				g.RequestID = ev.RequestID
			}
			continue
		}
		byKey[ev.DedupKey] = ev
		groups = append(groups, ev)
	}

	// 3) 缓存判读与合并更新必须原子成对：缓存里存的是「绝对值」计数，两个 worker 并发执行
	//    「读缓存 → 加增量 → 覆盖写库」会互相把计数改小，所以这两步留在写锁内；
	//    新行插入不依赖其他条目的缓存绝对值，放到锁外执行，避免 DB 抖动时持锁做 IO
	//    拖慢另一个 worker（进而灌满缓冲区触发应急落盘）。
	w.writeMu.Lock()

	inserts := make([]*models.SecurityEvent, 0, len(groups))
	updates := make([]repositories.SecurityEventMerged, 0, len(groups))
	for _, g := range groups {
		if g.RepeatCount <= 0 {
			g.RepeatCount = 1
		}
		if e, ok := w.cache.Get(g.DedupKey); ok {
			e.Repeat += g.RepeatCount
			e.LastSeen = g.LastSeenAt
			e.RequestID = g.RequestID
			w.cache.Put(g.DedupKey, e)
			updates = append(updates, repositories.SecurityEventMerged{
				ID:          e.RowID,
				RepeatCount: e.Repeat,
				LastSeenAt:  e.LastSeen,
				RequestID:   e.RequestID,
			})
			continue
		}
		inserts = append(inserts, g)
	}

	var firstErr error
	if len(updates) > 0 {
		if err := w.repo.UpdateMerged(updates); err != nil {
			firstErr = err
			utils.Error("安全事件合并更新失败", utils.Int("count", len(updates)), utils.Err(err))
		}
	}
	// 更新与缓存判读已成对提交，立刻释放写锁：后面的插入不再需要持锁
	w.writeMu.Unlock()

	if len(inserts) > 0 {
		if err := w.repo.CreateBatch(inserts); err != nil {
			// 插入撞唯一约束时走回退累加；只有回退路径也没能落库，本批才算失败
			if aerr := w.adoptMerged(inserts, err); aerr != nil && firstErr == nil {
				firstErr = aerr
			}
		} else {
			for _, g := range inserts {
				w.cache.Put(g.DedupKey, utils.LogDedupEntry{
					RowID:     g.ID,
					Repeat:    g.RepeatCount,
					LastSeen:  g.LastSeenAt,
					RequestID: g.RequestID,
				})
			}
		}
	}
	return firstErr
}

// adoptMerged 插入失败时的回退路径：多数是同窗口行已存在（进程重启或缓存淘汰后
// 合并键撞唯一约束），改为按键累加并回查主键，让后续刷新走更新而不是反复冲突。
//
// 返回 nil 表示这批事件在回退路径上已全部落库（插入冲突本身不算失败）；
// 只有「回退累加也没能落库」的事件才计入错误，避免调用方（应急文件回灌）
// 把已落库的数据当成失败重复回灌、把 repeat_count 重复累加。
func (w *SecurityEventWriter) adoptMerged(inserts []*models.SecurityEvent, cause error) error {
	utils.Warn("安全事件批量写入失败，回退为按合并键累加",
		utils.Int("count", len(inserts)), utils.Err(cause))
	keys := make([]string, 0, len(inserts))
	failed := 0
	for _, g := range inserts {
		if err := w.repo.AccumulateByDedupKey(g.DedupKey, g.RepeatCount, g.LastSeenAt, g.RequestID); err != nil {
			utils.Error("安全事件按合并键累加失败", utils.Err(err))
			failed++
			continue
		}
		keys = append(keys, g.DedupKey)
	}
	if len(keys) > 0 {
		rows, err := w.repo.LookupMerged(keys)
		if err != nil {
			// 回查只影响缓存回填，事件本身已落库，因此不视为失败
			utils.Warn("安全事件合并行回查失败", utils.Err(err))
		} else {
			for i := range rows {
				row := rows[i]
				w.cache.Put(row.DedupKey, utils.LogDedupEntry{
					RowID:     row.ID,
					Repeat:    row.RepeatCount,
					LastSeen:  row.LastSeenAt,
					RequestID: row.RequestID,
				})
			}
		}
	}
	if failed > 0 {
		return fmt.Errorf("安全事件回退累加仍有 %d 条未落库", failed)
	}
	return nil
}

// Submit 提交一条安全事件。
// 返回 true 表示已接管（进队列或已追加到应急文件），返回 false 表示写入器不可用且落盘失败。
// 队列满时不再阻塞请求线程，而是降级到应急文件，保证安全事件零丢失。
func (w *SecurityEventWriter) Submit(ev *models.SecurityEvent) bool {
	if ev == nil {
		return true
	}
	select {
	case w.ch <- ev:
		return true
	default:
	}
	select {
	case <-w.done:
		return false
	default:
	}
	if err := w.spill.Append(ev); err != nil {
		utils.Warn("安全事件应急落盘失败",
			utils.String("eventType", ev.EventType),
			utils.Err(err))
		return false
	}
	return true
}

// Stop 停止写入器，等待所有 worker 处理完已排队记录后返回；
// 超过 writerDrainTimeout 仍未排空则放弃等待，避免 DB 卡顿拖住关闭流程（未写完的记录已在应急文件里）。
func (w *SecurityEventWriter) Stop() {
	w.once.Do(func() { close(w.done) })
	if !utils.WaitGroupTimeout(&w.wg, writerDrainTimeout) {
		utils.Warn("安全事件写入器排空超时，放弃等待",
			utils.Int("timeout_seconds", int(writerDrainTimeout/time.Second)))
	}
	_ = w.spill.Close()
}

var (
	defaultWriterMu sync.RWMutex
	defaultWriter   *SecurityEventWriter
)

// InitWriter 初始化全局有界安全事件写入器，在启动阶段调用一次
func InitWriter(repo SecurityEventStore, workers, buffer int) *SecurityEventWriter {
	w := NewSecurityEventWriter(repo, workers, buffer)
	defaultWriterMu.Lock()
	defaultWriter = w
	defaultWriterMu.Unlock()
	w.replaySpill()
	return w
}

// replaySpill 回灌上次进程遗留的应急安全事件；失败保留文件，下次启动重试。
func (w *SecurityEventWriter) replaySpill() {
	if w == nil || w.spill == nil {
		return
	}
	var (
		batch   []*models.SecurityEvent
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
		var ev models.SecurityEvent
		if uerr := json.Unmarshal(line, &ev); uerr != nil {
			utils.Warn("跳过无法解析的应急安全事件", utils.Err(uerr))
			return nil
		}
		replays++
		batch = append(batch, &ev)
		if len(batch) >= writerBatchSize {
			return flush()
		}
		return nil
	})
	if ferr := flush(); ferr != nil && err == nil {
		err = ferr
	}
	if err != nil {
		utils.Warn("回灌应急安全事件失败，文件保留待下次重试", utils.Err(err))
		return
	}
	if replays > 0 {
		utils.Info("已回灌应急安全事件", utils.Int64("count", replays))
	}
}

// Record 向全局写入器提交一条安全事件。
// 未初始化或已停止时返回 false，调用方可回退同步写入（一般无需，安全事件可容忍轻微丢失）。
func Record(ev *models.SecurityEvent) bool {
	if ev == nil {
		return false
	}
	if ev.CreatedAt.IsZero() {
		ev.CreatedAt = utils.Now()
	}
	if ev.Severity == "" {
		ev.Severity = models.SeverityLow
	}
	if ev.Result == "" {
		ev.Result = "failure"
	}
	defaultWriterMu.RLock()
	w := defaultWriter
	defaultWriterMu.RUnlock()
	if w == nil {
		return false
	}
	ok := w.Submit(ev)
	// 派发安全事件 Webhook（非阻塞；未启用/满载时静默丢弃）。
	// 负载为安全事件关键字段的快照，便于外部监控系统实时告警。
	if ok {
		webhook.Dispatch(webhook.EventSecurity, "security", map[string]interface{}{
			"event_type":  ev.EventType,
			"severity":    ev.Severity,
			"client_ip":   ev.ClientIP,
			"identity":    ev.Identity,
			"operation":   ev.Operation,
			"target":      ev.Target,
			"guard":       ev.Guard,
			"result":      ev.Result,
			"reason":      ev.Reason,
			"path":        ev.Path,
			"status_code": ev.StatusCode,
		})
		// 仅高危事件进入消息中心，中低危只留在安全事件列表，避免消息被动刷屏
		if ev.Severity == models.SeverityHigh {
			publishSecurityMessage(ev)
		}
	}
	return ok
}

// publishSecurityMessage 把高危安全事件投递到消息中心（管理员可见）。
// 同一事件类型 + 源 IP 在去重窗口内聚合为一条，避免持续攻击刷爆消息列表。
func publishSecurityMessage(ev *models.SecurityEvent) {
	title := "高危安全事件：" + ev.EventType
	content := ev.Reason
	if content == "" {
		content = "来源 IP " + ev.ClientIP + "，操作 " + ev.Operation
	}
	message.PublishDefault(&models.Message{
		Category: models.MessageCategorySecurity,
		Level:    models.MessageLevelCritical,
		Audience: models.MessageAudienceAdmin,
		Title:    title,
		Content:  content,
		Link:     "/admin/security",
		DedupKey: "security:" + ev.EventType + ":" + ev.ClientIP,
	}, message.WithoutWebhook())
}

// StopWriter 停止全局安全事件写入器
func StopWriter() {
	defaultWriterMu.RLock()
	w := defaultWriter
	defaultWriterMu.RUnlock()
	if w != nil {
		w.Stop()
	}
}
