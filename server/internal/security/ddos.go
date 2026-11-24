package security

import (
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"fuzhan/internal/appconfig"
	"fuzhan/internal/models"
	"fuzhan/internal/utils"
)

// 高频/DDoS 检测器：按 IP 固定窗口计数，超阈值后对该 IP 限流拦截（调用方返回 429）
// 并记 ddos.suspected 高危事件。配置实时读取 appconfig.GetDDoSConfig，支持配置保存后热启停（SyncDDoSDetector）。
// 计数表按 IP 哈希分片，不同 IP 的检测互不串行；请求路径不做全表遍历。

// DDoS 检测默认参数（配置项 <=0 时使用）
const (
	ddosDefaultWindow   = 10 * time.Second // 统计窗口默认 10 秒
	ddosDefaultMaxReqs  = 200              // 窗口内请求数阈值默认 200
	ddosDefaultCooldown = 10 * time.Minute // 告警冷却默认 10 分钟
	ddosCleanupInterval = 1 * time.Minute  // 过期条目清理周期
	ddosMaxEntries      = 50000            // 跟踪条目硬上限，保证内存有界（约 40B × 5 万 ≈ 2MB）
	ddosShardCount      = 64               // 计数表分片数
)

// ddosEntry 单 IP 的检测状态
type ddosEntry struct {
	count       int       // 当前窗口内请求数
	windowStart time.Time // 当前窗口起点
	lastAlert   time.Time // 上次告警时间（冷却去重用）
}

// ddosShard 计数表分片：每片独立互斥，避免全局锁把所有 IP 的检测串行化
type ddosShard struct {
	mu      sync.Mutex
	entries map[string]*ddosEntry
}

// ddosTable 分片计数表
type ddosTable struct {
	shards [ddosShardCount]ddosShard
}

// newDDoSTable 创建并初始化分片计数表
func newDDoSTable() *ddosTable {
	t := &ddosTable{}
	for i := range t.shards {
		t.shards[i].entries = make(map[string]*ddosEntry)
	}
	return t
}

// ddosShardIndex 按 IP 的 FNV-1a 32 位哈希取模选片，同一 IP 始终命中同一分片
func ddosShardIndex(ip string) int {
	const (
		fnvOffset32 = 2166136261
		fnvPrime32  = 16777619
	)
	h := uint32(fnvOffset32)
	for i := 0; i < len(ip); i++ {
		h ^= uint32(ip[i])
		h *= fnvPrime32
	}
	return int(h % ddosShardCount)
}

var (
	ddosMu         sync.Mutex                // 仅保护生命周期字段（启停状态与停止信号），不在请求热路径使用
	ddosRunning    bool                      // 检测协程是否运行中
	ddosStopCh     chan struct{}             // 检测协程停止信号
	ddosTablePtr   atomic.Pointer[ddosTable] // 当前生效的分片计数表，未启用/已停止时为 nil
	ddosEntryTotal atomic.Int64              // 全表条目数（硬上限判断用，避免请求路径遍历全表）
)

// ddosParams 解析后的生效参数（配置缺省回退默认值）
type ddosParams struct {
	window   time.Duration
	maxReqs  int
	cooldown time.Duration
}

// resolveDDoSParams 读取一次配置，同时带出启用状态与生效参数
func resolveDDoSParams() (ddosParams, bool) {
	cfg := appconfig.GetDDoSConfig()
	p := ddosParams{
		window:   ddosDefaultWindow,
		maxReqs:  ddosDefaultMaxReqs,
		cooldown: ddosDefaultCooldown,
	}
	if cfg.WindowSeconds > 0 {
		p.window = time.Duration(cfg.WindowSeconds) * time.Second
	}
	if cfg.MaxRequests > 0 {
		p.maxReqs = cfg.MaxRequests
	}
	if cfg.CooldownMinutes > 0 {
		p.cooldown = time.Duration(cfg.CooldownMinutes) * time.Minute
	}
	return p, cfg.Enabled
}

// InitDDoSDetector 启动阶段初始化检测器：未启用仅中文日志提示，不启动协程。
func InitDDoSDetector() {
	if _, enabled := resolveDDoSParams(); !enabled {
		utils.Info("DDoS 高频检测未启用")
		return
	}
	startDDoSDetector()
}

// SyncDDoSDetector 配置保存钩子：按最新 enabled 状态启停检测器。
func SyncDDoSDetector() {
	_, enabled := resolveDDoSParams()
	ddosMu.Lock()
	running := ddosRunning
	ddosMu.Unlock()
	switch {
	case enabled && !running:
		startDDoSDetector()
	case !enabled && running:
		StopDDoSDetector()
	}
}

// startDDoSDetector 启动检测协程（幂等）
func startDDoSDetector() {
	ddosMu.Lock()
	if ddosRunning {
		ddosMu.Unlock()
		return
	}
	ddosRunning = true
	ddosStopCh = make(chan struct{})
	stopCh := ddosStopCh
	ddosTablePtr.Store(newDDoSTable())
	ddosEntryTotal.Store(0)
	ddosMu.Unlock()

	p, _ := resolveDDoSParams()
	utils.Info("DDoS 高频检测已启动（超阈值自动限流拦截）",
		utils.Int("window_seconds", int(p.window.Seconds())),
		utils.Int("max_requests", p.maxReqs),
		utils.Int("cooldown_minutes", int(p.cooldown.Minutes())))
	go ddosCleanupLoop(stopCh)
}

// StopDDoSDetector 停止检测协程并释放计数表
func StopDDoSDetector() {
	ddosMu.Lock()
	if ddosRunning {
		ddosRunning = false
		close(ddosStopCh)
		ddosTablePtr.Store(nil)
	}
	ddosMu.Unlock()
}

// ddosCleanupLoop 周期清理窗口与冷却均已过期的条目，防止 IP 表无限增长。
// 过期扫描只在此后台协程中按分片加锁进行，不占用请求路径。
func ddosCleanupLoop(stopCh chan struct{}) {
	ticker := time.NewTicker(ddosCleanupInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			t := ddosTablePtr.Load()
			if t == nil {
				continue
			}
			p, _ := resolveDDoSParams()
			now := utils.Now()
			for i := range t.shards {
				sh := &t.shards[i]
				sh.mu.Lock()
				removed := 0
				for ip, e := range sh.entries {
					if now.Sub(e.windowStart) >= p.window && now.Sub(e.lastAlert) >= p.cooldown {
						delete(sh.entries, ip)
						removed++
					}
				}
				sh.mu.Unlock()
				if removed > 0 {
					ddosEntryTotal.Add(-int64(removed))
				}
			}
		case <-stopCh:
			return
		}
	}
}

// DDoSObserve 观测一条请求（监控中间件全量调用），返回该请求是否应被限流拦截。
// 检测器未启用时零开销直接返回 false（放行）；超阈值且过冷却时记一条
// ddos.suspected 高危事件并返回 true，由调用方对该 IP 下发 429 限流响应。
// 冷却期内的重复超阈值请求同样返回 true（持续拦截），但事件仅冷却到期后记一次。
func DDoSObserve(ip string) bool {
	if ip == "" {
		return false
	}
	p, enabled := resolveDDoSParams()
	if !enabled {
		return false
	}
	t := ddosTablePtr.Load()
	if t == nil {
		// 配置刚启用、检测协程尚未完成初始化时兜底建表，保证计数不 panic
		t = newDDoSTable()
		if ddosTablePtr.CompareAndSwap(nil, t) {
			ddosEntryTotal.Store(0)
		} else if t = ddosTablePtr.Load(); t == nil {
			return false
		}
	}
	now := utils.Now()

	sh := &t.shards[ddosShardIndex(ip)]
	sh.mu.Lock()
	e := sh.entries[ip]
	if e == nil {
		if ddosEntryTotal.Load() >= ddosMaxEntries {
			// 条目达硬上限：放弃跟踪该 IP（内存有界优先），不遍历全表；
			// 过期条目的回收由后台清理协程负责。
			sh.mu.Unlock()
			return false
		}
		e = &ddosEntry{windowStart: now}
		sh.entries[ip] = e
		ddosEntryTotal.Add(1)
	}
	if now.Sub(e.windowStart) >= p.window {
		e.windowStart = now
		e.count = 0
	}
	e.count++
	blocked := e.count > p.maxReqs
	alert := false
	count := e.count
	if blocked && now.Sub(e.lastAlert) >= p.cooldown {
		e.lastAlert = now
		alert = true
	}
	sh.mu.Unlock()

	if alert {
		Record(&models.SecurityEvent{
			EventType: models.EventDDoSSuspected,
			Severity:  models.SeverityHigh,
			ClientIP:  ip,
			Identity:  "anonymous",
			Operation: "http.flood",
			Target:    ip,
			Guard:     models.GuardDDoS,
			Reason: fmt.Sprintf("%d 秒窗口内检测到该 IP 请求 %d 次（阈值 %d），疑似高频/DDoS 攻击，已对该 IP 限流拦截",
				int(p.window.Seconds()), count, p.maxReqs),
		})
	}
	return blocked
}
