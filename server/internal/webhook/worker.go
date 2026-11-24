package webhook

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"

	"fuzhan/internal/appconfig"
	"fuzhan/internal/utils"
)

const (
	// defaultEndpointQueueSize 每个端点 worker 的队列容量。
	defaultEndpointQueueSize = 256
	// endpointDrainTimeout 停止时单个端点排空队列的上限，超时后剩余事件落盘。
	endpointDrainTimeout = 10 * time.Second
	// spillRetryInterval 端点不可达期间定期尝试回灌落盘事件。
	spillRetryInterval = 30 * time.Second
)

// endpointDefaults 端点继承的全局默认值（secret 为空时继承全局密钥）。
type endpointDefaults struct {
	secret  string
	timeout time.Duration
	retries int
}

// defaultsFrom 从 Webhook 全局配置补齐默认值。
func defaultsFrom(cfg appconfig.WebhookConfig) endpointDefaults {
	timeout := cfg.TimeoutSeconds
	if timeout <= 0 {
		timeout = 10
	}
	retries := cfg.MaxRetries
	if retries <= 0 {
		retries = 3
	}
	return endpointDefaults{
		secret:  cfg.Secret,
		timeout: time.Duration(timeout) * time.Second,
		retries: retries,
	}
}

// forEndpoint 应用端点级覆盖：非空/正数才覆盖全局默认值。
func (d endpointDefaults) forEndpoint(ep appconfig.WebhookEndpoint) endpointDefaults {
	if ep.Secret != "" {
		d.secret = ep.Secret
	}
	if ep.TimeoutSeconds > 0 {
		d.timeout = time.Duration(ep.TimeoutSeconds) * time.Second
	}
	if ep.MaxRetries > 0 {
		d.retries = ep.MaxRetries
	}
	return d
}

// endpointWorker 单个回调端点的独立投递 worker：
// 每个端点一条有界队列 + 一个 goroutine，慢端点只阻塞自己的队列。
type endpointWorker struct {
	d      *Dispatcher
	key    string // 端点标识（当前为 URL）
	ch     chan Event
	spill  *endpointSpill
	stopCh chan struct{}
	once   sync.Once

	// mu 同时保护配置快照与 exited（避免 Stop 后仍有事件被写入已退出的队列）。
	mu      sync.Mutex
	exited  bool
	ep      appconfig.WebhookEndpoint
	secret  string
	timeout time.Duration
	retries int
}

// newEndpointWorker 创建端点 worker（队列容量由 queueSize 决定，测试可注入）。
func newEndpointWorker(d *Dispatcher, key string, ep appconfig.WebhookEndpoint, dm endpointDefaults, queueSize int) *endpointWorker {
	if queueSize <= 0 {
		queueSize = defaultEndpointQueueSize
	}
	w := &endpointWorker{
		d:      d,
		key:    key,
		ch:     make(chan Event, queueSize),
		spill:  newEndpointSpill(spillFilePath(key)),
		stopCh: make(chan struct{}),
	}
	w.update(ep, dm)
	return w
}

// update 刷新端点配置快照（配置热更新后由派发器调用）。
func (w *endpointWorker) update(ep appconfig.WebhookEndpoint, dm endpointDefaults) {
	resolved := dm.forEndpoint(ep)
	w.mu.Lock()
	w.ep = ep
	w.secret = resolved.secret
	w.timeout = resolved.timeout
	w.retries = resolved.retries
	w.mu.Unlock()
}

// snapshot 读取当前端点配置快照。
func (w *endpointWorker) snapshot() (appconfig.WebhookEndpoint, endpointDefaults) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.ep, endpointDefaults{secret: w.secret, timeout: w.timeout, retries: w.retries}
}

// enqueue 非阻塞入队；队列满时落盘而不是丢弃。
func (w *endpointWorker) enqueue(ev Event) bool {
	// 持锁完成入队/落盘，与 finish 的「置 exited + 关闭落盘文件」互斥，
	// 避免 worker 退出后仍写入无人消费的队列或已关闭的落盘文件
	w.mu.Lock()
	defer w.mu.Unlock()

	if w.exited {
		return false
	}
	select {
	case w.ch <- ev:
		return true
	default:
	}

	if err := w.spill.Append(ev); err != nil {
		utils.Warn("Webhook 端点队列满载且应急落盘失败，事件丢弃",
			utils.String("url", redactURL(w.key)),
			utils.String("event", ev.Event),
			utils.Int64("id", int64(ev.ID)),
			utils.Err(err))
		return false
	}
	return true
}

// run 端点投递主循环：处理队列、定期回灌落盘事件，收到停止信号后先排空再退出。
func (w *endpointWorker) run() {
	defer w.d.wg.Done()

	// 启动时先尝试回灌上次进程/该端点积压的落盘事件
	w.drainSpill(w.d.ctx)

	ticker := time.NewTicker(spillRetryInterval)
	defer ticker.Stop()

	for {
		select {
		case ev := <-w.ch:
			w.handle(w.d.ctx, ev)
			// 队列已排空且存在落盘事件时，按顺序回灌
			if len(w.ch) == 0 {
				w.drainSpill(w.d.ctx)
			}
		case <-ticker.C:
			w.drainSpill(w.d.ctx)
		case <-w.stopCh:
			w.shutdown()
			return
		case <-w.d.ctx.Done():
			// 派发器被强制取消：不再尝试投递，剩余事件全部落盘
			w.finish()
			return
		}
	}
}

// stop 停止接收新事件（非阻塞）；worker 会在排空/落盘后退出。
func (w *endpointWorker) stop() {
	w.once.Do(func() {
		close(w.stopCh)
	})
}

// handle 投递一条事件；失败时记录最终错误（重试与退避逻辑在 sender 内保持不变）。
func (w *endpointWorker) handle(ctx context.Context, ev Event) {
	ep, _ := w.snapshot()
	if err := w.deliver(ctx, ev); err != nil {
		utils.Error("Webhook 推送最终失败",
			utils.String("url", redactURL(ep.URL)),
			utils.String("event", ev.Event),
			utils.Int64("id", int64(ev.ID)),
			utils.Err(err))
		// 派发器取消导致的中断（关机超时）：落盘等待下次启动重投，避免事件丢失
		if ctx.Err() != nil && !w.isExited() {
			w.spillEvent(ev)
		}
	}
}

// deliver 用当前配置向端点发送一条事件。
func (w *endpointWorker) deliver(ctx context.Context, ev Event) error {
	ep, dm := w.snapshot()
	s := &sender{
		timeout:    dm.timeout,
		secret:     dm.secret,
		maxRetries: dm.retries,
		endpoint:   &ep,
	}
	_, err := s.send(ctx, ep.URL, ev)
	return err
}

// shutdown 停止阶段：在 endpointDrainTimeout 内尽量投递完队列，超时则把剩余事件落盘。
func (w *endpointWorker) shutdown() {
	ctx, cancel := context.WithTimeout(w.d.ctx, endpointDrainTimeout)
	defer cancel()

	for {
		select {
		case ev := <-w.ch:
			if err := w.deliver(ctx, ev); err != nil {
				ep, _ := w.snapshot()
				utils.Warn("Webhook 端点停止时排空未完成，剩余事件已落盘",
					utils.String("url", redactURL(ep.URL)),
					utils.Err(err))
				w.spillEvent(ev)
				w.finish()
				return
			}
			if len(w.ch) == 0 {
				w.finish()
				return
			}
			if ctx.Err() != nil {
				w.finish()
				return
			}
		default:
			w.finish()
			return
		}
	}
}

// finish 标记退出并把队列中尚未处理的事件落盘，最后关闭落盘文件。
// exited 与 enqueue 共用 w.mu，保证退出后不会再有事件写入无人消费的队列。
func (w *endpointWorker) finish() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.exited {
		return
	}
	w.exited = true
	var rest []Event
drain:
	for {
		select {
		case ev := <-w.ch:
			rest = append(rest, ev)
		default:
			break drain
		}
	}

	for _, ev := range rest {
		w.spillEvent(ev)
	}
	if err := w.spill.Close(); err != nil {
		utils.Warn("关闭 Webhook 应急落盘文件失败", utils.Err(err))
	}
}

// isExited 判断 worker 是否已进入退出流程。
func (w *endpointWorker) isExited() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.exited
}

// spillEvent 将单条事件追加到应急落盘文件。
func (w *endpointWorker) spillEvent(ev Event) {
	if err := w.spill.Append(ev); err != nil {
		utils.Warn("Webhook 应急事件落盘失败，事件丢弃",
			utils.String("url", redactURL(w.key)),
			utils.Int64("id", int64(ev.ID)),
			utils.Err(err))
	}
}

// drainSpill 按顺序回灌落盘事件：认领文件后逐条投递，投递失败时把剩余事件写回文件。
func (w *endpointWorker) drainSpill(ctx context.Context) {
	for {
		if ctx.Err() != nil {
			return
		}
		batch, err := w.spill.Claim()
		if err != nil {
			utils.Warn("读取 Webhook 应急落盘文件失败", utils.Err(err))
			return
		}
		if len(batch) == 0 {
			return
		}
		for i, ev := range batch {
			if err := w.deliver(ctx, ev); err != nil {
				w.spill.Requeue(batch[i:])
				utils.Warn("Webhook 回灌落盘事件失败，保留待重试",
					utils.String("url", redactURL(w.key)),
					utils.Err(err))
				return
			}
		}
	}
}

// spillFilePath 端点应急文件路径：work_dir/webhook/spill/<url 哈希>.jsonl。
// 用 URL 哈希保证同一端点在进程重启后仍能读到自己的积压事件。
func spillFilePath(endpointURL string) string {
	sum := sha256.Sum256([]byte(endpointURL))
	name := hex.EncodeToString(sum[:8]) + ".jsonl"
	return filepath.Join(appconfig.WorkDir, "webhook", "spill", name)
}

// endpointSpill 端点级应急落盘队列（JSONL）。
//
// 复用 utils.SpillWriter（F-05）的追加写入与 64MB 轮转，但回灌不复用其 Drain：
// SpillWriter.Drain 只在「整份文件全部成功」后才删除，失败重试会重投已成功的前缀，
// 而 Webhook 事件要求「不重复、不丢失」。因此这里在 webhook 包内实现最小回灌：
// 先把文件读入内存并删除（认领），再逐条投递；投递失败时把剩余事件追加回文件。
// 进程崩溃发生在「认领后、投递完成前」时可能丢失这一批，属可接受的窄窗口。
type endpointSpill struct {
	mu   sync.Mutex
	path string
	w    *utils.SpillWriter
}

func newEndpointSpill(path string) *endpointSpill {
	return &endpointSpill{path: path, w: utils.NewSpillWriter(path)}
}

// Append 追加一条事件（内部缓冲，进程正常退出由 Close 刷盘）。
func (s *endpointSpill) Append(ev Event) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.w.Append(ev)
}

// Claim 认领一份落盘文件（.1 优先，保证轮转顺序），返回其中事件。
// 返回空切片表示没有积压；文件在投递前即被删除，避免重投已认领事件。
func (s *endpointSpill) Claim() ([]Event, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	// 先刷盘并关闭写句柄，保证缓冲中的事件也能被读到；后续 Append 会自动重新打开
	if err := s.w.Close(); err != nil {
		return nil, err
	}
	for _, path := range []string{s.path + ".1", s.path} {
		lines, err := readSpillLines(path)
		if err != nil {
			return nil, err
		}
		if len(lines) == 0 {
			if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
				return nil, err
			}
			continue
		}
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return nil, err
		}
		events := make([]Event, 0, len(lines))
		for _, line := range lines {
			var ev Event
			if uerr := json.Unmarshal(line, &ev); uerr != nil {
				utils.Warn("跳过无法解析的 Webhook 应急事件", utils.Err(uerr))
				continue
			}
			events = append(events, ev)
		}
		if len(events) == 0 {
			// 整份文件都无法解析：已删除，继续看下一份
			continue
		}
		return events, nil
	}
	return nil, nil
}

// Requeue 把未能投递的事件重新追加到落盘文件尾部。
func (s *endpointSpill) Requeue(events []Event) {
	if len(events) == 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, ev := range events {
		if err := s.w.Append(ev); err != nil {
			utils.Warn("Webhook 应急事件回写失败，事件丢弃",
				utils.Int64("id", int64(ev.ID)),
				utils.Err(err))
		}
	}
}

// Close 刷盘并关闭落盘文件。
func (s *endpointSpill) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.w.Close()
}

// readSpillLines 读取一个 JSONL 文件的全部非空行。
// 用 bufio.Reader 而不是 Scanner，避免单条事件 payload 过大时触发 token 上限。
func readSpillLines(path string) ([][]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	defer f.Close()

	var lines [][]byte
	r := bufio.NewReaderSize(f, 64<<10)
	for {
		line, rerr := r.ReadBytes('\n')
		if len(line) > 0 {
			line = bytesTrimNewline(line)
			if len(line) > 0 {
				lines = append(lines, append([]byte(nil), line...))
			}
		}
		if rerr != nil {
			if errors.Is(rerr, io.EOF) {
				return lines, nil
			}
			return nil, rerr
		}
	}
}

// bytesTrimNewline 去掉行尾的 \n 与 \r。
func bytesTrimNewline(b []byte) []byte {
	for len(b) > 0 && (b[len(b)-1] == '\n' || b[len(b)-1] == '\r') {
		b = b[:len(b)-1]
	}
	return b
}
