package accessguard

import (
	"sync"
	"time"

	"fuzhan/internal/appconfig"
)

// 访问防护：基于 (scope, IP) 的滑动窗口频率限制 + 失败计数锁定。
// 下载侧用于免认证的分享/临时下载接口，缓解在线暴力枚举与资源滥用；
// 上传侧（AcquireUpload）用于上传控制面接口，缓解上传滥用。
// 阈值均实时读取对应限流配置（appconfig.GetDownloadRateLimit / GetUploadRateLimit），
// 支持配置热更新；MaxRequests<=0 表示不对请求频率做限制，LockAfter<=0 表示不锁定。

// scope 常量
const (
	SCOPE_SHARE     = "share"     // 私有分享下载 /share/:code
	SCOPE_TEMP      = "temp"      // 临时文件下载 /temp/:code/download
	SCOPE_FTP       = "ftp"       // 匿名 FTP 下载（RETR）
	SCOPE_WEBDAV    = "webdav"    // WebDAV（GET 下载限流 与 Basic Auth 失败锁定）
	SCOPE_UPLOAD    = "upload"    // 上传控制面（创建会话/完成上传/URL 上传提交）
	SCOPE_DOWNLOAD  = "download"  // Web 下载（匿名请求限流，登录用户不受限）
	SCOPE_TICKET    = "ticket"    // 下载票据签发（换票接口，按 IP 限流）
	SCOPE_CAPTCHA   = "captcha"   // 图形验证码生成（固定每 IP 每分钟 30 张）
	SCOPE_TELEMETRY = "telemetry" // 客户端埋点上报（固定每 IP 每分钟 60 次）
)

const (
	defaultWindow       = 1 * time.Minute  // 统计窗口（配置未设或 <=0 时使用）
	defaultLockDuration = 10 * time.Minute // 锁定持续时长（配置未设或 <=0 时使用）
	defaultCleanup      = 5 * time.Minute  // 过期记录清理周期

	// guardShardCount 分片数：把原来的单把全局锁拆成固定数量的分片锁，
	// 不同 (scope, IP) 落到不同分片，降低高并发下的锁竞争。
	guardShardCount = 64
	// failHookQueueSize 锁定事件回调队列长度（队列满时回退独立协程，保证不丢事件）。
	failHookQueueSize = 256
)

type record struct {
	total       int           // 窗口内请求总数
	fail        int           // 窗口内失败数
	windowStart time.Time     // 当前窗口起点
	windowDur   time.Duration // 当前滑动窗口时长
	lockUntil   time.Time     // 锁定截止时间
}

// guardShard 一个分片：独立的锁与记录表。
type guardShard struct {
	mu    sync.Mutex
	cache map[string]*record
}

var guardShards [guardShardCount]guardShard

// failEvent 一次锁定事件。
type failEvent struct {
	scope string
	ip    string
}

var (
	// failHook 达到阈值触发锁定时回调（scope 为锁定作用域，ip 为客户端 IP）。
	// 由外层（main）注入，用于把共享码/口令暴破锁定写入安全事件。
	failHookMu sync.RWMutex
	failHook   func(scope, ip string)
	// failHookCh 锁定事件投递队列：回调在锁外由专用协程执行，避免在持锁期间做日志/写库等慢操作。
	failHookCh = make(chan failEvent, failHookQueueSize)
)

// SetFailHook 设置锁定事件回调；重复调用会覆盖上一次的设置。
func SetFailHook(fn func(scope, ip string)) {
	failHookMu.Lock()
	failHook = fn
	failHookMu.Unlock()
}

func currentFailHook() func(scope, ip string) {
	failHookMu.RLock()
	fn := failHook
	failHookMu.RUnlock()
	return fn
}

func init() {
	for i := range guardShards {
		guardShards[i].cache = make(map[string]*record)
	}
	go cleanupLoop()
	go failHookLoop()
}

// cleanupLoop 周期清理过期记录（逐分片加锁，避免长时持锁阻塞请求）。
func cleanupLoop() {
	ticker := time.NewTicker(defaultCleanup)
	defer ticker.Stop()
	for range ticker.C {
		now := time.Now()
		for i := range guardShards {
			sh := &guardShards[i]
			sh.mu.Lock()
			for k, rec := range sh.cache {
				// 清理：锁定期已过，且窗口已过期
				if now.After(rec.lockUntil) && now.Sub(rec.windowStart) > rec.windowDur {
					delete(sh.cache, k)
				}
			}
			sh.mu.Unlock()
		}
	}
}

// failHookLoop 串行执行锁定事件回调（回调内部通常已是有界异步写库，此处仅隔离锁外执行）。
func failHookLoop() {
	for ev := range failHookCh {
		if fn := currentFailHook(); fn != nil {
			fn(ev.scope, ev.ip)
		}
	}
}

// notifyLockOutsideLock 在锁外投递锁定事件：优先入有界队列；队列满时回退独立协程，保证不丢事件。
func notifyLockOutsideLock(scope, ip string) {
	select {
	case failHookCh <- failEvent{scope: scope, ip: ip}:
	default:
		if fn := currentFailHook(); fn != nil {
			go fn(scope, ip)
		}
	}
}

func scopeKey(scope, ip string) string {
	return scope + "|" + ip
}

// shardOf 按 key 的 FNV-1a 哈希选择分片。
func shardOf(key string) *guardShard {
	var h uint32 = 2166136261
	for i := 0; i < len(key); i++ {
		h ^= uint32(key[i])
		h *= 16777619
	}
	return &guardShards[h%guardShardCount]
}

// currentRecord 读取/重置分片内的记录；调用方需持有该分片的锁。
func currentRecord(sh *guardShard, key string, now time.Time, windowDur time.Duration) *record {
	rec := sh.cache[key]
	if rec == nil || now.Sub(rec.windowStart) > windowDur {
		rec = &record{windowStart: now, windowDur: windowDur}
		sh.cache[key] = rec
	}
	return rec
}

// Acquire 在请求入口调用：返回 true 放行，false 拒绝（已被锁定或窗口内超频）。
// 每次调用在窗口内累计一次访问（无论成败），用于整体频率限制。
// MaxRequests<=0 时不做频率限制，直接放行（不支持热开启，需重启或配置后生效）。
func Acquire(scope, ip string) bool {
	if scope == "" || ip == "" {
		return true
	}
	cfg := appconfig.GetDownloadRateLimit()
	if cfg.MaxRequests <= 0 {
		return true
	}
	return acquireWithinWindow(scope, ip, cfg.MaxRequests, configWindow(cfg))
}

// AcquireUpload 上传控制面入口调用：按上传频率限制（upload.rate_limit）判断放行。
// 与下载限流共享窗口机制，但阈值独立、无失败锁定语义。MaxRequests<=0 时直接放行。
func AcquireUpload(ip string) bool {
	cfg := appconfig.GetUploadRateLimit()
	if cfg.MaxRequests <= 0 {
		return true
	}
	return acquireWithinWindow(SCOPE_UPLOAD, ip, cfg.MaxRequests, uploadWindow(cfg))
}

// captchaMaxPerMinute 验证码生成接口的固定限流阈值（不随下载配置变化）。
const captchaMaxPerMinute = 30

// AcquireCaptcha 验证码生成入口限流：固定每 IP 每分钟 30 次，防止刷图占内存。
func AcquireCaptcha(ip string) bool {
	return acquireWithinWindow(SCOPE_CAPTCHA, ip, captchaMaxPerMinute, time.Minute)
}

// telemetryMaxPerMinute 客户端埋点上报的固定限流阈值（不随业务配置变化）。
// 正常浏览器一次会话最多上报几条，60/min 只用于挡住脚本刷库。
const telemetryMaxPerMinute = 60

// AcquireTelemetry 客户端埋点入口限流：固定每 IP 每分钟 60 次。
func AcquireTelemetry(ip string) bool {
	return acquireWithinWindow(SCOPE_TELEMETRY, ip, telemetryMaxPerMinute, time.Minute)
}

// acquireWithinWindow 在 (scope, ip) 的滑动窗口内累计一次请求并判断是否超频。
// 处于锁定期的请求直接拒绝（仅下载侧会产生锁定）。
func acquireWithinWindow(scope, ip string, maxRequests int, windowDur time.Duration) bool {
	if scope == "" || ip == "" {
		return true
	}

	key := scopeKey(scope, ip)
	sh := shardOf(key)
	sh.mu.Lock()
	defer sh.mu.Unlock()

	now := time.Now()
	rec := currentRecord(sh, key, now, windowDur)
	if now.Before(rec.lockUntil) {
		return false
	}
	rec.total++
	return rec.total <= maxRequests
}

// uploadWindow 上传限流统计窗口（未配置或非法时回退默认值）
func uploadWindow(cfg appconfig.UploadRateLimitConfig) time.Duration {
	windowDur := time.Duration(cfg.WindowMinutes) * time.Minute
	if windowDur <= 0 {
		windowDur = defaultWindow
	}
	return windowDur
}

// IsLocked 返回该 (scope, IP) 当前是否处于锁定期（用于入口预检，不消耗配额）。
func IsLocked(scope, ip string) bool {
	if scope == "" || ip == "" {
		return false
	}
	key := scopeKey(scope, ip)
	sh := shardOf(key)
	sh.mu.Lock()
	defer sh.mu.Unlock()
	rec := sh.cache[key]
	return rec != nil && time.Now().Before(rec.lockUntil)
}

// Fail 在业务判定失败（无效/不存在的码）时调用，累计失败计数；达到阈值即锁定该 IP。
// LockAfter<=0 时不锁定。
func Fail(scope, ip string) {
	if scope == "" || ip == "" {
		return
	}
	cfg := appconfig.GetDownloadRateLimit()
	if cfg.LockAfter <= 0 {
		return
	}
	windowDur := configWindow(cfg)
	lockDur := configLockDuration(cfg)

	key := scopeKey(scope, ip)
	sh := shardOf(key)
	sh.mu.Lock()

	now := time.Now()
	rec := currentRecord(sh, key, now, windowDur)
	if now.Before(rec.lockUntil) {
		sh.mu.Unlock()
		return
	}
	rec.fail++
	locked := false
	if rec.fail >= cfg.LockAfter {
		rec.lockUntil = now.Add(lockDur)
		rec.fail = 0
		rec.total = 0
		locked = true
	}
	sh.mu.Unlock()

	// 锁外投递：避免 failHook 内部的写库/日志阻塞其它请求的限流判定
	if locked {
		notifyLockOutsideLock(scope, ip)
	}
}

func configWindow(cfg appconfig.DownloadRateLimitConfig) time.Duration {
	windowDur := time.Duration(cfg.WindowMinutes) * time.Minute
	if windowDur <= 0 {
		windowDur = defaultWindow
	}
	return windowDur
}

func configLockDuration(cfg appconfig.DownloadRateLimitConfig) time.Duration {
	lockDur := time.Duration(cfg.LockMinutes) * time.Minute
	if lockDur <= 0 {
		lockDur = defaultLockDuration
	}
	return lockDur
}
