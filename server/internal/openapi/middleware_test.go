package openapi

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

func init() {
	gin.SetMode(gin.TestMode)
}

// ==================== 令牌桶测试 ====================

// TestFeatureGateFuncMiddleware 开关取值函数版必须每次请求实时取值，
// 以保证 MCP 开关保存后立即生效（关闭时返回 404 隐藏接口）。
func TestFeatureGateFuncMiddleware(t *testing.T) {
	enabled := false
	r := gin.New()
	r.GET("/mcp", FeatureGateFuncMiddleware(func() bool { return enabled }), func(c *gin.Context) {
		c.String(http.StatusOK, "ok")
	})

	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/mcp", nil))
	if w.Code != http.StatusNotFound {
		t.Fatalf("关闭时状态码 = %d, want 404", w.Code)
	}

	// 无需重建路由，实时读取新值
	enabled = true
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/mcp", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("开启后状态码 = %d, want 200", w.Code)
	}
}

func TestTokenBucket_Allow(t *testing.T) {
	tb := NewTokenBucket(10, 5)
	for i := 0; i < 5; i++ {
		if !tb.Allow() {
			t.Errorf("request %d should be allowed (burst)", i+1)
		}
	}
	if tb.Allow() {
		t.Error("6th request should be denied")
	}
}

func TestTokenBucket_Refill(t *testing.T) {
	tb := NewTokenBucket(100, 5)
	for i := 0; i < 5; i++ {
		tb.Allow()
	}
	time.Sleep(50 * time.Millisecond)
	if !tb.Allow() {
		t.Log("Tokens should have been refilled after 50ms")
	}
}

func TestTokenBucket_Concurrent(t *testing.T) {
	tb := NewTokenBucket(1000, 100)
	var wg sync.WaitGroup
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			tb.Allow()
		}()
	}
	wg.Wait()
}

// ==================== IP 访问控制测试 ====================

func testRequest(handler gin.HandlerFunc, remoteAddr string) *httptest.ResponseRecorder {
	r := gin.New()
	r.Use(handler)
	r.GET("/", func(c *gin.Context) {
		c.JSON(200, gin.H{"ok": true})
	})
	req := httptest.NewRequest("GET", "/", nil)
	req.RemoteAddr = remoteAddr
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func TestIPAccessMiddleware_Whitelist(t *testing.T) {
	w := testRequest(IPAccessMiddleware(&IPAccessConfig{
		Mode: "whitelist", CIDRList: []string{"10.0.0.0/8"},
	}), "10.0.0.1:12345")
	if w.Code != http.StatusOK {
		t.Errorf("expected 200 for whitelisted IP, got %d", w.Code)
	}
}

func TestIPAccessMiddleware_WhitelistDeny(t *testing.T) {
	w := testRequest(IPAccessMiddleware(&IPAccessConfig{
		Mode: "whitelist", CIDRList: []string{"10.0.0.0/8"},
	}), "192.168.1.1:12345")
	if w.Code != http.StatusForbidden {
		t.Errorf("expected 403 for non-whitelist IP, got %d", w.Code)
	}
}

func TestIPAccessMiddleware_Blacklist(t *testing.T) {
	w := testRequest(IPAccessMiddleware(&IPAccessConfig{
		Mode: "blacklist", CIDRList: []string{"10.0.0.0/8"},
	}), "10.0.0.1:12345")
	if w.Code != http.StatusForbidden {
		t.Errorf("expected 403 for blacklisted IP, got %d", w.Code)
	}
}

func TestIPAccessMiddleware_BlacklistAllow(t *testing.T) {
	w := testRequest(IPAccessMiddleware(&IPAccessConfig{
		Mode: "blacklist", CIDRList: []string{"10.0.0.0/8"},
	}), "192.168.1.1:12345")
	if w.Code != http.StatusOK {
		t.Errorf("expected 200 for non-blacklist IP, got %d", w.Code)
	}
}

func TestIPAccessMiddleware_Disabled(t *testing.T) {
	w := testRequest(IPAccessMiddleware(&IPAccessConfig{Mode: "disable"}), "10.0.0.1:12345")
	if w.Code != http.StatusOK {
		t.Errorf("expected 200 when disabled, got %d", w.Code)
	}
}

func TestIPAccessMiddleware_NilConfig(t *testing.T) {
	w := testRequest(IPAccessMiddleware(nil), "10.0.0.1:12345")
	if w.Code != http.StatusOK {
		t.Errorf("expected 200 with nil config, got %d", w.Code)
	}
}

// 白名单模式：空名单默认禁止（安全默认，而非放行所有人）
func TestIPAccessMiddleware_WhitelistEmptyDeny(t *testing.T) {
	w := testRequest(IPAccessMiddleware(&IPAccessConfig{
		Mode: "whitelist", CIDRList: []string{},
	}), "10.0.0.1:12345")
	if w.Code != http.StatusForbidden {
		t.Errorf("expected 403 for empty whitelist, got %d", w.Code)
	}
}

// 白名单模式：Host 匹配域名白名单时放行（含子域、忽略端口/大小写）
func TestIPAccessMiddleware_WhitelistByDomain(t *testing.T) {
	r := gin.New()
	r.Use(IPAccessMiddleware(&IPAccessConfig{
		Mode: "whitelist", CIDRList: []string{}, DomainList: []string{"example.com"},
	}))
	r.GET("/", func(c *gin.Context) { c.JSON(200, gin.H{"ok": true}) })

	req := httptest.NewRequest("GET", "/", nil)
	req.RemoteAddr = "10.0.0.1:12345"
	req.Host = "API.example.com:8080"
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Errorf("expected 200 for domain in whitelist, got %d", rec.Code)
	}
}

// 白名单模式：Host 不匹配域名且 IP 不在 CIDR 时拒绝
func TestIPAccessMiddleware_WhitelistDomainMismatch(t *testing.T) {
	r := gin.New()
	r.Use(IPAccessMiddleware(&IPAccessConfig{
		Mode: "whitelist", CIDRList: []string{}, DomainList: []string{"allowed.com"},
	}))
	r.GET("/", func(c *gin.Context) { c.JSON(200, gin.H{"ok": true}) })
	req := httptest.NewRequest("GET", "/", nil)
	req.RemoteAddr = "10.0.0.1:12345"
	req.Host = "other.com"
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Errorf("expected 403 for host not in domain whitelist, got %d", rec.Code)
	}
}

// 白名单模式：IP 命中 CIDR 即使 Host 不匹配也放行
func TestIPAccessMiddleware_WhitelistIPWithDomains(t *testing.T) {
	r := gin.New()
	r.Use(IPAccessMiddleware(&IPAccessConfig{
		Mode: "whitelist", CIDRList: []string{"10.0.0.0/8"}, DomainList: []string{"allowed.com"},
	}))
	r.GET("/", func(c *gin.Context) { c.JSON(200, gin.H{"ok": true}) })
	req := httptest.NewRequest("GET", "/", nil)
	req.RemoteAddr = "10.0.0.1:12345"
	req.Host = "other.com"
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Errorf("expected 200 for whitelisted IP, got %d", rec.Code)
	}
}

// 模式归一化：前端历史值 allow/deny/none 正确映射
func TestNormalizeIPAccessMode(t *testing.T) {
	cases := map[string]string{
		"whitelist": "whitelist",
		"allow":     "whitelist",
		"blacklist": "blacklist",
		"deny":      "blacklist",
		"disable":   "disable",
		"none":      "disable",
		"":          "disable",
		"unknown":   "disable",
	}
	for in, want := range cases {
		if got := NormalizeIPAccessMode(in); got != want {
			t.Errorf("NormalizeIPAccessMode(%q) = %q, want %q", in, got, want)
		}
	}
}

// 热更新：UpdateConfig 后中间件按新配置生效
func TestIPAccessConfig_Update(t *testing.T) {
	cfg := &IPAccessConfig{Mode: "whitelist", CIDRList: []string{"10.0.0.0/8"}}
	cfg.UpdateConfig(&IPAccessConfig{Mode: "whitelist", CIDRList: []string{"192.168.0.0/16"}})
	snap := cfg.Snapshot()
	if snap.Mode != "whitelist" {
		t.Errorf("mode not updated: %q", snap.Mode)
	}
	if len(snap.CIDRList) != 1 || snap.CIDRList[0] != "192.168.0.0/16" {
		t.Errorf("cidr not updated: %v", snap.CIDRList)
	}
	// 10.x 应被拒绝，192.168.x 应放行
	w := testRequest(IPAccessMiddleware(cfg), "10.0.0.1:12345")
	if w.Code != http.StatusForbidden {
		t.Errorf("expected 403 for old whitelist ip after update, got %d", w.Code)
	}
	w2 := testRequest(IPAccessMiddleware(cfg), "192.168.1.1:12345")
	if w2.Code != http.StatusOK {
		t.Errorf("expected 200 for new whitelist ip after update, got %d", w2.Code)
	}
}

// ==================== 频率限制器测试 ====================

func TestRateLimiter_ConfigUpdate(t *testing.T) {
	rl := NewRateLimiter(&RateLimitConfig{
		Enabled: true, RequestsPerMinute: 60, BurstSize: 5,
	})
	bucket := rl.GetBucket("10.0.0.1")
	if bucket == nil {
		t.Fatal("expected token bucket")
	}
	rl.UpdateConfig(&RateLimitConfig{
		Enabled: false, RequestsPerMinute: 30, BurstSize: 10,
	})
	bucket2 := rl.GetBucket("10.0.0.2")
	if bucket2 == nil {
		t.Fatal("expected token bucket after config update")
	}
}

// ==================== 调用统计测试 ====================

func TestAPICallStat_Record(t *testing.T) {
	stat := NewAPICallStat(100)
	stat.Record(CallRecord{IP: "10.0.0.1", Endpoint: "/files/list", Method: "GET", StatusCode: 200, Duration: 50})
	stat.Record(CallRecord{IP: "10.0.0.2", Endpoint: "/files/list", Method: "GET", StatusCode: 200, Duration: 30})
	stat.Record(CallRecord{IP: "10.0.0.1", Endpoint: "/files/search", Method: "GET", StatusCode: 404, Duration: 10})

	summary := stat.GetSummary()
	if summary.TotalCalls != 3 {
		t.Errorf("expected 3 calls, got %d", summary.TotalCalls)
	}
	if summary.ByEndpoint["/files/list"] != 2 {
		t.Errorf("expected 2 calls to /files/list, got %d", summary.ByEndpoint["/files/list"])
	}
	if summary.ByStatusCode[404] != 1 {
		t.Errorf("expected 1 404, got %d", summary.ByStatusCode[404])
	}
}

func TestAPICallStat_Trim(t *testing.T) {
	stat := NewAPICallStat(20)
	for i := 0; i < 30; i++ {
		stat.Record(CallRecord{IP: "10.0.0.1", Endpoint: "/test", Method: "GET", StatusCode: 200, Duration: 1})
	}
	summary := stat.GetSummary()
	// 统计改为累计计数：不再按 maxRecords 丢弃历史明细，maxRecords 仅限制维度键数量
	if summary.TotalCalls != 30 {
		t.Errorf("expected accumulated total 30, got %d", summary.TotalCalls)
	}
	if summary.ByEndpoint["/test"] != 30 {
		t.Errorf("expected 30 endpoint calls, got %d", summary.ByEndpoint["/test"])
	}
}

// 窗口一致性：burst 内放行、超出限流，窗口内不会因淘汰/清理重建桶
func TestRateLimiter_WindowConsistency(t *testing.T) {
	rl := NewRateLimiter(&RateLimitConfig{Enabled: true, RequestsPerMinute: 60, BurstSize: 2})
	bucket := rl.GetBucket("10.0.0.5")
	if !bucket.Allow() || !bucket.Allow() {
		t.Fatal("burst 内前两次应放行")
	}
	if bucket.Allow() {
		t.Fatal("窗口内第 3 次应被限流")
	}
	if rl.GetBucket("10.0.0.5") != bucket {
		t.Fatal("窗口内有效计数不应被清理/重建")
	}
}

// 空闲桶（令牌已回满）可被 Sweep 清理，重建后判定结果与保留旧桶一致
func TestRateLimiter_IdleBucketEvicted(t *testing.T) {
	rl := NewRateLimiter(&RateLimitConfig{Enabled: true, RequestsPerMinute: 60, BurstSize: 1})
	old := rl.GetBucket("10.0.0.9")
	if !old.Allow() || old.Allow() {
		t.Fatal("burst=1 时首个请求应放行、第二个应被限流")
	}
	rl.GetBucket("10.0.0.10")

	time.Sleep(1100 * time.Millisecond) // 超过 idleTTL（burst/rate = 1s）
	rl.Sweep()
	if got := rl.bucketCount(); got != 0 {
		t.Fatalf("空闲桶应被清理，剩余 %d", got)
	}

	rebuilt := rl.GetBucket("10.0.0.9")
	if rebuilt == old {
		t.Fatal("空闲桶应被重建")
	}
	if !rebuilt.Allow() {
		t.Fatal("重建后的桶令牌已回满，应与保留旧桶的判定一致（放行）")
	}
}

// 桶数量必须有上限，海量来源 IP 不应无界增长
func TestRateLimiter_BucketLimit(t *testing.T) {
	rl := NewRateLimiter(&RateLimitConfig{Enabled: true, RequestsPerMinute: 60, BurstSize: 1})
	for i := 0; i < maxRateLimitBuckets+300; i++ {
		rl.GetBucket(fmt.Sprintf("10.%d.%d.%d", i/65536%256, i/256%256, i%256))
	}
	if got := rl.bucketCount(); got > maxRateLimitBuckets {
		t.Fatalf("桶数量超过上限: %d", got)
	}
}

// 并发累加计数准确
func TestAPICallStat_ConcurrentRecord(t *testing.T) {
	stat := NewAPICallStat(1000)
	const goroutines = 8
	const perGoroutine = 500

	var wg sync.WaitGroup
	for g := 0; g < goroutines; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			for i := 0; i < perGoroutine; i++ {
				stat.Record(CallRecord{
					Timestamp:  time.Now(),
					IP:         fmt.Sprintf("10.0.0.%d", g),
					Endpoint:   "/files/list",
					Method:     "GET",
					StatusCode: 200,
				})
			}
		}(g)
	}
	wg.Wait()

	summary := stat.GetSummary()
	want := goroutines * perGoroutine
	if summary.TotalCalls != want {
		t.Fatalf("TotalCalls = %d, want %d", summary.TotalCalls, want)
	}
	if summary.ByEndpoint["/files/list"] != want {
		t.Fatalf("ByEndpoint = %d, want %d", summary.ByEndpoint["/files/list"], want)
	}
	if summary.ByStatusCode[200] != want {
		t.Fatalf("ByStatusCode = %d, want %d", summary.ByStatusCode[200], want)
	}
	if len(summary.TopIPs) != goroutines {
		t.Fatalf("TopIPs 条数 = %d, want %d", len(summary.TopIPs), goroutines)
	}
}

// TopIPs 最多返回 100 条且按次数降序
func TestAPICallStat_TopIPsLimit(t *testing.T) {
	stat := NewAPICallStat(10000)
	for i := 0; i < 150; i++ {
		ip := fmt.Sprintf("10.0.%d.%d", i/256, i%256)
		for j := 0; j <= i%5; j++ {
			stat.Record(CallRecord{Timestamp: time.Now(), IP: ip, Endpoint: "/x", StatusCode: 200})
		}
	}

	summary := stat.GetSummary()
	if len(summary.TopIPs) > apiStatSummaryTopN {
		t.Fatalf("TopIPs 条数超过上限: %d", len(summary.TopIPs))
	}
	for i := 1; i < len(summary.TopIPs); i++ {
		if summary.TopIPs[i-1].Count < summary.TopIPs[i].Count {
			t.Fatalf("TopIPs 未按次数降序: %+v", summary.TopIPs)
		}
	}
}

// GetSummary 结果缓存 5s，缓存期内不影响统计累加
func TestAPICallStat_SummaryCache(t *testing.T) {
	stat := NewAPICallStat(100)
	stat.Record(CallRecord{Timestamp: time.Now(), IP: "10.0.0.1", Endpoint: "/a", StatusCode: 200})

	first := stat.GetSummary()
	if first.TotalCalls != 1 {
		t.Fatalf("首次摘要 TotalCalls = %d, want 1", first.TotalCalls)
	}

	stat.Record(CallRecord{Timestamp: time.Now(), IP: "10.0.0.1", Endpoint: "/a", StatusCode: 200})
	if cached := stat.GetSummary(); cached.TotalCalls != 1 {
		t.Fatalf("5s 内应命中缓存，TotalCalls = %d, want 1", cached.TotalCalls)
	}

	// 模拟缓存过期
	stat.summaryMu.Lock()
	stat.cachedAt = time.Now().Add(-apiStatSummaryTTL - time.Second)
	stat.summaryMu.Unlock()

	if refreshed := stat.GetSummary(); refreshed.TotalCalls != 2 {
		t.Fatalf("缓存过期后 TotalCalls = %d, want 2", refreshed.TotalCalls)
	}
}

func TestAPICallStat_Empty(t *testing.T) {
	stat := NewAPICallStat(100)
	summary := stat.GetSummary()
	if summary.TotalCalls != 0 {
		t.Errorf("expected 0 calls, got %d", summary.TotalCalls)
	}
}
