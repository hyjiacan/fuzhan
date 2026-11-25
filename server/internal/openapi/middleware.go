package openapi

import (
	"fmt"
	"net"
	"net/http"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"fuzhan/internal/utils"
	"fuzhan/pkg/response"
	"github.com/gin-gonic/gin"
)

// FeatureGateMiddleware 功能开关中间件
// 当 Open API 功能关闭时，返回 404 而不是暴露接口存在
func FeatureGateMiddleware(enabled bool) gin.HandlerFunc {
	return func(c *gin.Context) {
		if !enabled {
			response.HandleNotFound(c, "接口未找到")
			c.Abort()
			return
		}
		c.Next()
	}
}

// FeatureGateFuncMiddleware 功能开关中间件（取值函数版）。
// 与 FeatureGateMiddleware 行为一致，但每次请求实时取值，用于配置保存后需热生效的开关。
func FeatureGateFuncMiddleware(enabled func() bool) gin.HandlerFunc {
	return func(c *gin.Context) {
		if enabled != nil && !enabled() {
			response.HandleNotFound(c, "接口未找到")
			c.Abort()
			return
		}
		c.Next()
	}
}

// NewIPAccessConfigFromAppConfig 从 appconfig 的 OpenAPIConfig 创建 IPAccessConfig。
// mode 兼容 yaml 值（whitelist/blacklist/disable）与前端历史值（allow/deny/none）。
func NewIPAccessConfigFromAppConfig(mode string, whitelist, blacklist, domainWhitelist []string) *IPAccessConfig {
	cfg := &IPAccessConfig{Mode: NormalizeIPAccessMode(mode)}
	switch cfg.Mode {
	case "whitelist":
		cfg.CIDRList = whitelist
		cfg.DomainList = domainWhitelist
	case "blacklist":
		cfg.CIDRList = blacklist
	}
	if len(cfg.CIDRList) == 0 {
		cfg.CIDRList = []string{}
	}
	if len(cfg.DomainList) == 0 {
		cfg.DomainList = []string{}
	}
	return cfg
}

// NormalizeIPAccessMode 将前端/配置中的模式值归一化为 whitelist/blacklist/disable。
// 前端历史值： allow=白名单、deny=黑名单、none=不限制。
func NormalizeIPAccessMode(mode string) string {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "whitelist", "allow":
		return "whitelist"
	case "blacklist", "deny":
		return "blacklist"
	case "disable", "none", "":
		return "disable"
	default:
		// 未知值视作不限制，避免无法访问 openapi
		return "disable"
	}
}

// NewRateLimitConfigFromAppConfig 从 appconfig 的 OpenAPIConfig 创建 RateLimitConfig
func NewRateLimitConfigFromAppConfig(enabled bool, rpm, burst int) *RateLimitConfig {
	return &RateLimitConfig{
		Enabled:           enabled,
		RequestsPerMinute: rpm,
		BurstSize:         burst,
	}
}

// ==================== IP 访问控制 ====================

// IPAccessConfig IP/域名访问控制配置
type IPAccessConfig struct {
	mu         sync.RWMutex
	Mode       string   `json:"mode" yaml:"mode"`
	CIDRList   []string `json:"cidrList" yaml:"cidr_list"`
	DomainList []string `json:"domainList" yaml:"domain_list"`
}

// UpdateConfig 热更新访问控制配置（线程安全）
func (c *IPAccessConfig) UpdateConfig(cfg *IPAccessConfig) {
	if cfg == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.Mode = cfg.Mode
	c.CIDRList = append([]string(nil), cfg.CIDRList...)
	c.DomainList = append([]string(nil), cfg.DomainList...)
}

// Snapshot 在锁保护下读取当前访问控制配置的副本
func (c *IPAccessConfig) Snapshot() *IPAccessConfig {
	if c == nil {
		return nil
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	return &IPAccessConfig{
		Mode:       c.Mode,
		CIDRList:   append([]string(nil), c.CIDRList...),
		DomainList: append([]string(nil), c.DomainList...),
	}
}

// isDomainMatched 校验请求 Host 是否命中域名白名单。
// 规则：精确匹配（忽略大小写），或以 "." 前缀的子域匹配（.example.com 匹配 sub.example.com）。
func isDomainMatched(host string, domains []string) bool {
	if len(domains) == 0 {
		return false
	}
	h := strings.ToLower(strings.TrimSpace(host))
	// 去掉 Host 中的端口，便于配置里只写域名
	if i := strings.LastIndex(h, ":"); i >= 0 && !strings.Contains(h[i:], "]") {
		h = h[:i]
	}
	if h == "" {
		return false
	}
	for _, d := range domains {
		d = strings.ToLower(strings.TrimSpace(d))
		if d == "" {
			continue
		}
		d = strings.TrimPrefix(d, "*.")
		if h == d {
			return true
		}
		if strings.HasSuffix(h, "."+d) {
			return true
		}
	}
	return false
}

// IPAccessMiddleware IP/域名访问控制中间件。
// 白名单模式：空名单或无匹配一律拒绝（默认禁止）；黑名单模式：命中即拒。
func IPAccessMiddleware(cfg *IPAccessConfig) gin.HandlerFunc {
	return func(c *gin.Context) {
		// 通过锁安全读取配置快照，避免与 UpdateConfig 并发写入产生数据竞态
		cfg = cfg.Snapshot()
		if cfg == nil || cfg.Mode == "disable" {
			c.Next()
			return
		}

		// 使用 utils.GetRealIP 获取客户端 IP：当 TrustProxy 配置为 false 时，
		// 严格取 RemoteAddr，避免攻击者伪造 X-Forwarded-For/X-Real-IP 绕过 IP 白名单。
		// gin 的 c.ClientIP() 默认信任所有代理，直接使用存在白名单绕过风险。
		clientIP := net.ParseIP(utils.GetRealIP(c.Request))
		if clientIP == nil {
			response.HandleCustomError(c, http.StatusForbidden, response.CodeForbidden, "无法解析客户端 IP")
			c.Abort()
			return
		}

		var parsedNets []*net.IPNet
		for _, cidr := range cfg.CIDRList {
			_, ipNet, err := net.ParseCIDR(cidr)
			if err == nil {
				parsedNets = append(parsedNets, ipNet)
			}
		}

		if cfg.Mode == "whitelist" {
			// 白名单模式默认禁止：IP 不在 CIDR 列表、Host 不匹配域名列表，一律拒绝
			allowed := isDomainMatched(c.Request.Host, cfg.DomainList)
			for _, ipNet := range parsedNets {
				if ipNet.Contains(clientIP) {
					allowed = true
					break
				}
			}
			if !allowed {
				response.HandleCustomError(c, http.StatusForbidden, response.CodeForbidden, "访问来源不在白名单中")
				c.Abort()
				return
			}
		} else if cfg.Mode == "blacklist" {
			for _, ipNet := range parsedNets {
				if ipNet.Contains(clientIP) {
					response.HandleCustomError(c, http.StatusForbidden, response.CodeForbidden, "IP 在黑名单中")
					c.Abort()
					return
				}
			}
		}

		c.Next()
	}
}

// ==================== 频率限制（令牌桶） ====================

// TokenBucket 令牌桶
type TokenBucket struct {
	mu        sync.Mutex
	rate      float64
	burst     int
	tokens    float64
	lastCheck time.Time
	// lastUsed 最近一次 Allow 的时间戳（UnixNano），供限流器判定桶是否已空闲可淘汰。
	// 用原子读写避免淘汰检查与 Allow 争抢 mu。
	lastUsed atomic.Int64
}

// NewTokenBucket 创建令牌桶
func NewTokenBucket(rate float64, burst int) *TokenBucket {
	tb := &TokenBucket{
		rate:      rate,
		burst:     burst,
		tokens:    float64(burst),
		lastCheck: time.Now(),
	}
	tb.lastUsed.Store(tb.lastCheck.UnixNano())
	return tb
}

// Allow 检查是否允许请求
func (tb *TokenBucket) Allow() bool {
	tb.mu.Lock()
	defer tb.mu.Unlock()

	now := time.Now()
	tb.lastUsed.Store(now.UnixNano())
	elapsed := now.Sub(tb.lastCheck).Seconds()
	tb.lastCheck = now

	tb.tokens += elapsed * tb.rate
	if tb.tokens > float64(tb.burst) {
		tb.tokens = float64(tb.burst)
	}

	if tb.tokens >= 1 {
		tb.tokens--
		return true
	}
	return false
}

// idleSince 返回最近一次使用时间
func (tb *TokenBucket) idleSince() time.Time {
	return time.Unix(0, tb.lastUsed.Load())
}

// idleTTL 返回「空闲多久后可安全丢弃该桶」的时长。
// 令牌按 rate 线性回填，空闲达到 burst/rate 秒后必然回满，
// 此时丢弃重建与保留旧桶的判定结果完全一致（不改变限流窗口语义）。
func (tb *TokenBucket) idleTTL() time.Duration {
	if tb.rate <= 0 {
		// 不回填的桶空闲再久也不会回满，只能按容量上限淘汰，不能按空闲淘汰
		return time.Duration(1<<63 - 1)
	}
	d := time.Duration(float64(tb.burst) / tb.rate * float64(time.Second))
	if d < time.Second {
		d = time.Second
	}
	return d
}

// RateLimitConfig 频率限制配置
type RateLimitConfig struct {
	Enabled           bool `json:"enabled" yaml:"enabled"`
	RequestsPerMinute int  `json:"requestsPerMinute" yaml:"requests_per_minute"`
	BurstSize         int  `json:"burstSize" yaml:"burst_size"`
}

// 限流桶上限与清理参数：
// 桶空闲回满后会按空闲时长惰性删除，容量上限作为兜底防止被海量来源 IP 打满内存。
const (
	maxRateLimitBuckets     = 5000
	rateLimitSweepInterval  = 5 * time.Minute
	rateLimitSweepBatch     = 128
	rateLimitEvictScanLimit = 256
)

// RateLimiter 基于 IP 的频率限制器
type RateLimiter struct {
	// cfg 用原子指针保存当前限流配置，读路径无需加锁
	cfg atomic.Pointer[RateLimitConfig]

	mu        sync.RWMutex
	buckets   map[string]*TokenBucket
	lastSweep time.Time
}

// NewRateLimiter 创建频率限制器
func NewRateLimiter(config *RateLimitConfig) *RateLimiter {
	rl := &RateLimiter{
		buckets:   make(map[string]*TokenBucket),
		lastSweep: time.Now(),
	}
	rl.cfg.Store(config)
	return rl
}

// UpdateConfig 更新配置（热更新，原子替换指针，旧快照仍可安全读）
func (rl *RateLimiter) UpdateConfig(cfg *RateLimitConfig) {
	rl.cfg.Store(cfg)
}

// configSnapshot 读取当前限流配置引用（无锁）
func (rl *RateLimiter) configSnapshot() *RateLimitConfig {
	return rl.cfg.Load()
}

// GetBucket 获取或创建 IP 对应的令牌桶。
// 命中空闲超时（令牌已回满）的旧桶时惰性删除并重建，判定结果与保留旧桶一致。
func (rl *RateLimiter) GetBucket(ip string) *TokenBucket {
	now := time.Now()

	rl.mu.RLock()
	bucket, exists := rl.buckets[ip]
	rl.mu.RUnlock()

	if exists && now.Sub(bucket.idleSince()) < bucket.idleTTL() {
		return bucket
	}

	rl.mu.Lock()
	defer rl.mu.Unlock()

	if bucket, exists = rl.buckets[ip]; exists {
		if now.Sub(bucket.idleSince()) < bucket.idleTTL() {
			return bucket
		}
		// 空闲桶的令牌必然已回满，删除不会改变限流判定
		delete(rl.buckets, ip)
	}

	cfg := rl.cfg.Load()
	if cfg == nil {
		cfg = &RateLimitConfig{}
	}
	rate := float64(cfg.RequestsPerMinute) / 60.0
	bucket = NewTokenBucket(rate, cfg.BurstSize)
	rl.buckets[ip] = bucket

	// 写入路径上做增量清理与容量兜底，避免单次长时间持锁遍历
	if now.Sub(rl.lastSweep) >= rateLimitSweepInterval {
		rl.lastSweep = now
		rl.sweepLocked(now, rateLimitSweepBatch)
	}
	if len(rl.buckets) > maxRateLimitBuckets {
		rl.evictLocked(now)
	}

	return bucket
}

// Sweep 增量清理一批已空闲的令牌桶，可由外部周期 worker 调用；不启动 goroutine。
func (rl *RateLimiter) Sweep() {
	rl.mu.Lock()
	defer rl.mu.Unlock()
	now := time.Now()
	rl.lastSweep = now
	rl.sweepLocked(now, rateLimitSweepBatch)
}

// sweepLocked 扫描至多 limit 个桶，删除空闲超时（令牌已回满）的桶。
func (rl *RateLimiter) sweepLocked(now time.Time, limit int) {
	scanned := 0
	for ip, bucket := range rl.buckets {
		if scanned >= limit {
			return
		}
		scanned++
		if now.Sub(bucket.idleSince()) >= bucket.idleTTL() {
			delete(rl.buckets, ip)
		}
	}
}

// evictLocked 桶数量超过上限时淘汰：先删空闲桶，仍超限则淘汰扫描样本中最久未使用的桶。
func (rl *RateLimiter) evictLocked(now time.Time) {
	scanned := 0
	for ip, bucket := range rl.buckets {
		if scanned >= rateLimitEvictScanLimit || len(rl.buckets) <= maxRateLimitBuckets {
			break
		}
		scanned++
		if now.Sub(bucket.idleSince()) >= bucket.idleTTL() {
			delete(rl.buckets, ip)
		}
	}

	for len(rl.buckets) > maxRateLimitBuckets {
		victim := ""
		var oldest int64
		found := false
		scanned = 0
		for ip, bucket := range rl.buckets {
			if scanned >= rateLimitEvictScanLimit {
				break
			}
			scanned++
			used := bucket.lastUsed.Load()
			if !found || used < oldest {
				victim = ip
				oldest = used
				found = true
			}
		}
		if !found {
			return
		}
		delete(rl.buckets, victim)
	}
}

// bucketCount 返回当前桶数量（仅测试使用）
func (rl *RateLimiter) bucketCount() int {
	rl.mu.RLock()
	defer rl.mu.RUnlock()
	return len(rl.buckets)
}

// RateLimitMiddleware 频率限制中间件
func RateLimitMiddleware(rl *RateLimiter) gin.HandlerFunc {
	return func(c *gin.Context) {
		// 通过锁安全读取配置，避免与 UpdateConfig 并发写入产生数据竞态
		cfg := rl.configSnapshot()
		if cfg == nil || !cfg.Enabled {
			c.Next()
			return
		}

		// 使用 utils.GetRealIP 获取客户端 IP，防止伪造代理头绕过限流
		clientIP := utils.GetRealIP(c.Request)
		bucket := rl.GetBucket(clientIP)

		if !bucket.Allow() {
			retryAfterSec := int(60.0 / float64(cfg.RequestsPerMinute))
			if retryAfterSec < 1 {
				retryAfterSec = 1
			}
			c.Header("Retry-After", fmt.Sprintf("%d", retryAfterSec))
			c.Header("X-RateLimit-Limit", fmt.Sprintf("%d", cfg.RequestsPerMinute))
			response.HandleCustomError(c, http.StatusTooManyRequests, 4001, "请求过于频繁，请稍后再试")
			c.Abort()
			return
		}

		c.Next()
	}
}

// ==================== 调用量统计 ====================

// CallRecord 单次调用记录
type CallRecord struct {
	Timestamp  time.Time `json:"timestamp"`
	IP         string    `json:"ip"`
	Endpoint   string    `json:"endpoint"`
	Method     string    `json:"method"`
	StatusCode int       `json:"statusCode"`
	Duration   int64     `json:"duration"`
}

// 调用统计的内部实现参数：
// 分片计数避免全局锁；小时桶用固定环形数组，内存恒定。
const (
	apiStatShardCount   = 16
	apiStatHourBuckets  = 48
	apiStatSummaryTTL   = 5 * time.Second
	apiStatSummaryTopN  = 100
	apiStatMinShardKeys = 16
)

// statCounter 分片计数器：读写路径都只锁单个分片。
// 达到单分片键上限时随机淘汰一个键，保证海量来源 IP 下内存有界。
type statCounter struct {
	mu     sync.RWMutex
	counts map[string]*atomic.Int64
	limit  int
}

func newStatCounter(limit int) *statCounter {
	return &statCounter{counts: make(map[string]*atomic.Int64), limit: limit}
}

// inc 累加一次计数。已存在的键走读锁快速路径。
func (c *statCounter) inc(key string) {
	c.mu.RLock()
	ctr, ok := c.counts[key]
	c.mu.RUnlock()
	if ok {
		ctr.Add(1)
		return
	}

	c.mu.Lock()
	if ctr, ok = c.counts[key]; !ok {
		if c.limit > 0 && len(c.counts) >= c.limit {
			for k := range c.counts {
				delete(c.counts, k)
				break
			}
		}
		ctr = &atomic.Int64{}
		c.counts[key] = ctr
	}
	c.mu.Unlock()
	ctr.Add(1)
}

// snapshotInto 在分片锁内读取计数快照并合并到 dst；锁外不再触碰内部 map。
func (c *statCounter) snapshotInto(dst map[string]int64) {
	c.mu.RLock()
	for k, ctr := range c.counts {
		dst[k] += ctr.Load()
	}
	c.mu.RUnlock()
}

// apiStatShard 单个统计分片
type apiStatShard struct {
	ips       *statCounter
	endpoints *statCounter
}

// apiStatHourSlot 固定环形数组中的小时桶
type apiStatHourSlot struct {
	hour  atomic.Int64 // Unix 小时序号，0 表示空槽
	count atomic.Int64
}

// APICallStat 调用统计（分片计数 + 小时环形桶 + 摘要缓存）
type APICallStat struct {
	shards [apiStatShardCount]apiStatShard
	total  atomic.Int64

	statusMu sync.Mutex
	statuses map[int]int64

	hourMu sync.Mutex
	hours  [apiStatHourBuckets]apiStatHourSlot

	summaryMu     sync.Mutex
	cachedSummary *StatsSummary
	cachedAt      time.Time
}

// NewAPICallStat 创建调用统计。
// maxRecords 语义由「保留明细条数」改为「IP/端点维度可保留的键数上限」，
// 计数改为累计值，不再丢弃历史明细。
func NewAPICallStat(maxRecords int) *APICallStat {
	if maxRecords <= 0 {
		maxRecords = 10000
	}
	perShard := maxRecords / apiStatShardCount
	if perShard < apiStatMinShardKeys {
		perShard = apiStatMinShardKeys
	}

	s := &APICallStat{statuses: make(map[int]int64)}
	for i := range s.shards {
		s.shards[i] = apiStatShard{
			ips:       newStatCounter(perShard),
			endpoints: newStatCounter(perShard),
		}
	}
	return s
}

// statShardIndex 用 FNV-1a 计算分片下标（避免额外分配）
func statShardIndex(key string) int {
	var h uint32 = 2166136261
	for i := 0; i < len(key); i++ {
		h ^= uint32(key[i])
		h *= 16777619
	}
	return int(h % apiStatShardCount)
}

// Record 记录一次调用
func (s *APICallStat) Record(call CallRecord) {
	s.total.Add(1)

	shard := &s.shards[statShardIndex(call.IP)]
	shard.ips.inc(call.IP)
	shard.endpoints.inc(call.Endpoint)

	s.statusMu.Lock()
	s.statuses[call.StatusCode]++
	s.statusMu.Unlock()

	s.incHour(call.Timestamp)
}

// incHour 累加到对应小时槽；仅当小时变化时重置该槽，不再按记录建 map 条目。
func (s *APICallStat) incHour(ts time.Time) {
	if ts.IsZero() {
		return
	}
	hour := ts.Unix() / 3600
	idx := int(hour % apiStatHourBuckets)
	if idx < 0 {
		idx += apiStatHourBuckets
	}

	slot := &s.hours[idx]
	s.hourMu.Lock()
	if slot.hour.Load() != hour {
		slot.hour.Store(hour)
		slot.count.Store(0)
	}
	s.hourMu.Unlock()
	slot.count.Add(1)
}

// StatsSummary 统计摘要
type StatsSummary struct {
	TotalCalls      int            `json:"total_calls"`
	ByEndpoint      map[string]int `json:"by_endpoint"`
	ByStatusCode    map[int]int    `json:"by_status_code"`
	TopIPs          []IPCallCount  `json:"top_ips"`
	HourlyBreakdown []HourlyCount  `json:"hourly_breakdown"`
}

// IPCallCount IP 调用次数
type IPCallCount struct {
	IP    string `json:"ip"`
	Count int    `json:"count"`
}

// HourlyCount 每小时统计
type HourlyCount struct {
	Hour  string `json:"hour"`
	Count int    `json:"count"`
}

// GetSummary 获取统计摘要。
// 先在各分片锁内复制快照，再在锁外排序/格式化，结果缓存 5s。
func (s *APICallStat) GetSummary() *StatsSummary {
	now := time.Now()

	s.summaryMu.Lock()
	if s.cachedSummary != nil && now.Sub(s.cachedAt) < apiStatSummaryTTL {
		cached := s.cachedSummary
		s.summaryMu.Unlock()
		return cached
	}
	s.summaryMu.Unlock()

	summary := s.buildSummary()

	s.summaryMu.Lock()
	s.cachedSummary = summary
	s.cachedAt = now
	s.summaryMu.Unlock()

	return summary
}

// buildSummary 复制计数快照并生成摘要（不持有各统计锁做排序/格式化）。
func (s *APICallStat) buildSummary() *StatsSummary {
	summary := &StatsSummary{
		TotalCalls:      int(s.total.Load()),
		ByEndpoint:      make(map[string]int),
		ByStatusCode:    make(map[int]int),
		TopIPs:          make([]IPCallCount, 0),
		HourlyBreakdown: make([]HourlyCount, 0, apiStatHourBuckets),
	}

	ipCounts := make(map[string]int64)
	endpointCounts := make(map[string]int64)
	for i := range s.shards {
		s.shards[i].ips.snapshotInto(ipCounts)
		s.shards[i].endpoints.snapshotInto(endpointCounts)
	}
	for k, v := range endpointCounts {
		summary.ByEndpoint[k] = int(v)
	}

	s.statusMu.Lock()
	for code, count := range s.statuses {
		summary.ByStatusCode[code] = int(count)
	}
	s.statusMu.Unlock()

	// 按次数降序取前 100，避免返回无界列表
	top := make([]IPCallCount, 0, len(ipCounts))
	for ip, count := range ipCounts {
		top = append(top, IPCallCount{IP: ip, Count: int(count)})
	}
	sort.Slice(top, func(i, j int) bool {
		if top[i].Count != top[j].Count {
			return top[i].Count > top[j].Count
		}
		return top[i].IP < top[j].IP
	})
	if len(top) > apiStatSummaryTopN {
		top = top[:apiStatSummaryTopN]
	}
	summary.TopIPs = top

	// 小时桶固定 48 个，按时间升序输出
	s.hourMu.Lock()
	for i := range s.hours {
		hour := s.hours[i].hour.Load()
		if hour == 0 {
			continue
		}
		count := s.hours[i].count.Load()
		if count <= 0 {
			continue
		}
		summary.HourlyBreakdown = append(summary.HourlyBreakdown, HourlyCount{
			Hour:  time.Unix(hour*3600, 0).Format("2006-01-02 15:00"),
			Count: int(count),
		})
	}
	s.hourMu.Unlock()
	sort.Slice(summary.HourlyBreakdown, func(i, j int) bool {
		return summary.HourlyBreakdown[i].Hour < summary.HourlyBreakdown[j].Hour
	})

	return summary
}

// CallStatMiddleware 调用统计中间件
func CallStatMiddleware(stat *APICallStat) gin.HandlerFunc {
	return func(c *gin.Context) {
		start := time.Now()
		c.Next()

		duration := time.Since(start).Milliseconds()
		stat.Record(CallRecord{
			Timestamp:  start,
			IP:         utils.GetRealIP(c.Request),
			Endpoint:   c.Request.URL.Path,
			Method:     c.Request.Method,
			StatusCode: c.Writer.Status(),
			Duration:   duration,
		})
	}
}
