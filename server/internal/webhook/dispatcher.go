package webhook

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"fuzhan/internal/appconfig"
	"fuzhan/internal/utils"
)

// Dispatcher 进程内 Webhook 事件派发器。
// 采用「每端点一个有界队列 + 独立 worker」的隔离模型：
//   - Send 非阻塞投递到所有匹配端点；某端点队列满时把事件落盘（不丢弃、不阻塞业务请求）；
//   - 每个端点独立 goroutine 消费，慢/不可达端点只影响自己的队列；
//   - 端点配置实时读取（支持热更新），端点增删由 reconcile 创建/停止 worker；
//   - 生命周期与进程绑定：bootstrap 启动阶段 Start，进程退出时 Stop 排空并落盘剩余事件。
type Dispatcher struct {
	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup // 全部端点 worker（含已移除端点的收尾 goroutine）
	once   sync.Once
	seq    atomic.Uint64
	enabled atomic.Bool

	// queueSize 每个端点队列的容量（默认 defaultEndpointQueueSize，测试可注入）。
	queueSize int
	// configFn 读取最新配置的入口，便于测试注入；生产环境为 appconfig.GetWebhookConfig。
	configFn func() appconfig.WebhookConfig

	mu      sync.Mutex
	workers map[string]*endpointWorker
	stopped bool
}

// webhookDrainTimeout 进程退出时等待各端点队列排空的最长时间；超时后取消在途请求，
// worker 会把剩余事件落盘后退出。
const webhookDrainTimeout = 10 * time.Second

// NewDispatcher 创建派发器。
// 端点队列容量默认 256；显式配置了更小的 webhook.queue_size 时以配置为准（避免放大积压）。
func NewDispatcher(cfg appconfig.WebhookConfig) *Dispatcher {
	queue := defaultEndpointQueueSize
	if cfg.QueueSize > 0 && cfg.QueueSize < queue {
		queue = cfg.QueueSize
	}
	ctx, cancel := context.WithCancel(context.Background())
	d := &Dispatcher{
		ctx:       ctx,
		cancel:    cancel,
		queueSize: queue,
		configFn:  appconfig.GetWebhookConfig,
		workers:   make(map[string]*endpointWorker),
	}
	d.enabled.Store(cfg.Enabled)
	// 事件权限为空表示不接收任何事件（默认拒绝）；启动时提示，避免端点静默失效
	for _, ep := range cfg.EffectiveEndpoints() {
		if ep.IsEnabled() && len(ep.Events) == 0 {
			utils.Warn("Webhook 端点未配置事件权限，将不接收任何事件",
				utils.String("name", ep.Name),
				utils.String("url", redactURL(ep.URL)))
		}
	}
	return d
}

// Enabled 返回当前是否启用 Webhook 推送（供触发点低成本判断，避免构造无用事件）。
func (d *Dispatcher) Enabled() bool {
	return d.enabled.Load()
}

// currentConfig 实时读取最新配置（支持配置热更新后立即生效）。
func (d *Dispatcher) currentConfig() appconfig.WebhookConfig {
	cfg := d.configFn()
	if cfg.TimeoutSeconds <= 0 {
		cfg.TimeoutSeconds = 10
	}
	if cfg.MaxRetries <= 0 {
		cfg.MaxRetries = 3
	}
	return cfg
}

// Send 将一条事件异步投递给所有匹配的启用端点。未启用/已停止/无匹配端点时返回 false。
// event 字段与时间戳由 Send 统一补全，调用方只需提供事件类型与负载。
// 队列满的端点会把事件落盘，因此返回值只表示「至少有一个端点接收（含落盘）」。
func (d *Dispatcher) Send(eventType, source string, payload interface{}) bool {
	if !d.enabled.Load() {
		return false
	}
	cfg := d.currentConfig()
	if !cfg.Enabled {
		return false
	}
	endpoints := cfg.EffectiveEndpoints()
	if len(endpoints) == 0 {
		return false
	}

	ev := Event{
		ID:        d.seq.Add(1),
		Event:     eventType,
		Source:    source,
		Timestamp: time.Now(),
		Payload:   payload,
	}

	matched := make([]appconfig.WebhookEndpoint, 0, len(endpoints))
	for _, ep := range endpoints {
		if !ep.IsEnabled() || strings.TrimSpace(ep.URL) == "" || !ep.MatchesEvent(eventType) {
			continue
		}
		matched = append(matched, ep)
	}
	if len(matched) == 0 {
		return false
	}

	// 一次加锁取齐（必要时创建）所有匹配端点的 worker，避免每个端点重复加锁
	workers := d.workersFor(matched, defaultsFrom(cfg))
	accepted := false
	for _, w := range workers {
		if w.enqueue(ev) {
			accepted = true
		}
	}
	return accepted
}

// workersFor 取回匹配端点的 worker，缺失的端点在此创建并启动。
// 已存在 worker 的配置由 Sync/reconcile 刷新，投递路径只做查询以降低锁开销。
func (d *Dispatcher) workersFor(endpoints []appconfig.WebhookEndpoint, defaults endpointDefaults) []*endpointWorker {
	d.mu.Lock()
	if d.stopped {
		d.mu.Unlock()
		return nil
	}
	workers := make([]*endpointWorker, 0, len(endpoints))
	var created []*endpointWorker
	for _, ep := range endpoints {
		key := strings.TrimSpace(ep.URL)
		if w := d.workers[key]; w != nil {
			workers = append(workers, w)
			continue
		}
		w := newEndpointWorker(d, key, ep, defaults, d.queueSize)
		d.workers[key] = w
		d.wg.Add(1)
		workers = append(workers, w)
		created = append(created, w)
	}
	d.mu.Unlock()

	for _, w := range created {
		go w.run()
	}
	return workers
}

// reconcile 按最新配置同步端点 worker：新增端点创建 worker，移除/禁用的端点停止 worker，
// 已存在的端点刷新配置快照（secret/headers/超时/重试/事件权限热生效）。
func (d *Dispatcher) reconcile(cfg appconfig.WebhookConfig) {
	defaults := defaultsFrom(cfg)

	desired := make(map[string]appconfig.WebhookEndpoint)
	for _, ep := range cfg.EffectiveEndpoints() {
		if !ep.IsEnabled() || strings.TrimSpace(ep.URL) == "" {
			continue
		}
		desired[strings.TrimSpace(ep.URL)] = ep
	}

	d.mu.Lock()
	if d.stopped {
		d.mu.Unlock()
		return
	}
	for key, w := range d.workers {
		ep, ok := desired[key]
		if !ok {
			delete(d.workers, key)
			w.stop()
			continue
		}
		w.update(ep, defaults)
	}
	var created []*endpointWorker
	for key, ep := range desired {
		if _, ok := d.workers[key]; ok {
			continue
		}
		w := newEndpointWorker(d, key, ep, defaults, d.queueSize)
		d.workers[key] = w
		d.wg.Add(1)
		created = append(created, w)
	}
	d.mu.Unlock()

	for _, w := range created {
		go w.run()
	}
}

// Start 按当前配置启动端点 worker（bootstrap 阶段调用一次；Stop 前常驻运行）。
func (d *Dispatcher) Start() {
	d.reconcile(d.currentConfig())
}

// Sync 应用配置热更新：同步启用开关并重建端点 worker 集合。
func (d *Dispatcher) Sync(cfg appconfig.WebhookConfig) {
	d.enabled.Store(cfg.Enabled)
	d.reconcile(cfg)
}

// Stop 停止派发：停止接收新事件并等待各端点队列排空后退出（幂等，进程退出时调用）。
// 排空最多等待 webhookDrainTimeout；超时后取消在途请求，worker 把剩余事件落盘并关闭文件。
func (d *Dispatcher) Stop() {
	d.once.Do(func() {
		d.mu.Lock()
		d.stopped = true
		workers := make([]*endpointWorker, 0, len(d.workers))
		for _, w := range d.workers {
			workers = append(workers, w)
		}
		d.workers = make(map[string]*endpointWorker)
		d.mu.Unlock()

		// 先停止接收：各 worker 收到 stop 信号后自行排空 / 落盘
		for _, w := range workers {
			w.stop()
		}

		finished := make(chan struct{})
		go func() {
			d.wg.Wait()
			close(finished)
		}()
		select {
		case <-finished:
		case <-time.After(webhookDrainTimeout):
			utils.Warn("Webhook 派发器排空超时，取消在途发送并将剩余事件落盘",
				utils.Duration("timeout", webhookDrainTimeout))
			d.cancel()
			<-finished
		}
		d.cancel()
	})
}
