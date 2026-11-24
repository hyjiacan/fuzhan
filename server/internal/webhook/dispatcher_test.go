package webhook

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"fuzhan/internal/appconfig"
)

// newTestDispatcher 创建隔离的测试派发器：work_dir 指向临时目录，配置由返回值固定注入。
func newTestDispatcher(t *testing.T, cfg appconfig.WebhookConfig, queueSize int) *Dispatcher {
	t.Helper()
	appconfig.WorkDir = t.TempDir()

	d := NewDispatcher(cfg)
	d.queueSize = queueSize
	d.configFn = func() appconfig.WebhookConfig { return cfg }
	d.Start()
	return d
}

// testEndpoint 构造接收全部事件的端点。
func testEndpoint(url string) appconfig.WebhookEndpoint {
	return appconfig.WebhookEndpoint{URL: url, Events: []string{"*"}}
}

// TestDispatcherEndpointIsolation 验证慢端点不阻塞其它端点的投递。
func TestDispatcherEndpointIsolation(t *testing.T) {
	fastCh := make(chan struct{}, 1)
	slowCh := make(chan struct{}, 1)

	fast := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fastCh <- struct{}{}
		w.WriteHeader(http.StatusOK)
	}))
	defer fast.Close()

	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(2 * time.Second)
		slowCh <- struct{}{}
		w.WriteHeader(http.StatusOK)
	}))
	defer slow.Close()

	cfg := appconfig.WebhookConfig{
		Enabled:        true,
		TimeoutSeconds: 10,
		MaxRetries:     1,
		Endpoints:      []appconfig.WebhookEndpoint{testEndpoint(fast.URL), testEndpoint(slow.URL)},
	}
	d := newTestDispatcher(t, cfg, 8)
	defer d.Stop()

	start := time.Now()
	if !d.Send("file.uploaded", "test", map[string]int{"n": 1}) {
		t.Fatal("Send 未被任何端点接受")
	}

	select {
	case <-fastCh:
		if elapsed := time.Since(start); elapsed > time.Second {
			t.Fatalf("快速端点收到请求耗时 %v，超过 1s（疑似被慢端点阻塞）", elapsed)
		}
	case <-time.After(1500 * time.Millisecond):
		t.Fatal("快速端点未能在慢端点完成前收到请求")
	}

	select {
	case <-slowCh:
	case <-time.After(5 * time.Second):
		t.Fatal("慢端点未收到请求")
	}
}

// TestDispatcherQueueFullSpillAndReplay 验证队列满时落盘、恢复消费后只重投一次。
func TestDispatcherQueueFullSpillAndReplay(t *testing.T) {
	release := make(chan struct{})
	entered := make(chan struct{}, 1)

	var mu sync.Mutex
	counts := make(map[uint64]int)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var ev Event
		_ = json.NewDecoder(r.Body).Decode(&ev)
		select {
		case entered <- struct{}{}:
		default:
		}
		<-release
		mu.Lock()
		counts[ev.ID]++
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	cfg := appconfig.WebhookConfig{
		Enabled:        true,
		TimeoutSeconds: 5,
		MaxRetries:     1,
		Endpoints:      []appconfig.WebhookEndpoint{testEndpoint(srv.URL)},
	}
	d := newTestDispatcher(t, cfg, 1)
	defer d.Stop()

	// 第一条被 worker 取走后阻塞在 handler；此时队列容量 1 被占满，第三条必须落盘
	if !d.Send("file.uploaded", "test", map[string]int{"n": 1}) {
		t.Fatal("第一条事件未入队")
	}
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("worker 未开始处理第一条事件")
	}
	if !d.Send("file.uploaded", "test", map[string]int{"n": 2}) {
		t.Fatal("第二条事件未入队")
	}
	if !d.Send("file.uploaded", "test", map[string]int{"n": 3}) {
		t.Fatal("第三条事件应落盘并返回 true")
	}

	close(release)

	deadline := time.Now().Add(10 * time.Second)
	for {
		mu.Lock()
		total := 0
		for _, c := range counts {
			total += c
		}
		mu.Unlock()
		if total >= 3 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("等待 3 条事件投递超时，当前已投递 %d 条", total)
		}
		time.Sleep(20 * time.Millisecond)
	}
	// 留出时间暴露潜在重复投递
	time.Sleep(300 * time.Millisecond)

	mu.Lock()
	defer mu.Unlock()
	if len(counts) != 3 {
		t.Fatalf("收到 %d 个不同事件，期望 3 个", len(counts))
	}
	for id, c := range counts {
		if c != 1 {
			t.Fatalf("事件 %d 被投递 %d 次，期望 1 次", id, c)
		}
	}
}

// TestDispatcherStopDrainsOrSpills 验证 Stop 会排空队列（或把剩余事件落盘）且不阻塞、不 panic。
func TestDispatcherStopDrainsOrSpills(t *testing.T) {
	var mu sync.Mutex
	counts := make(map[uint64]int)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var ev Event
		_ = json.NewDecoder(r.Body).Decode(&ev)
		mu.Lock()
		counts[ev.ID]++
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	cfg := appconfig.WebhookConfig{
		Enabled:        true,
		TimeoutSeconds: 2,
		MaxRetries:     0,
		Endpoints:      []appconfig.WebhookEndpoint{testEndpoint(srv.URL)},
	}
	d := newTestDispatcher(t, cfg, 64)

	const total = 10
	for i := 0; i < total; i++ {
		if !d.Send("file.uploaded", "test", map[string]int{"n": i}) {
			t.Fatalf("第 %d 条事件入队失败", i)
		}
	}

	start := time.Now()
	d.Stop()
	if elapsed := time.Since(start); elapsed > webhookDrainTimeout+2*time.Second {
		t.Fatalf("Stop 耗时 %v，超过排空上限", elapsed)
	}

	mu.Lock()
	delivered := 0
	for _, c := range counts {
		delivered += c
		if c != 1 {
			mu.Unlock()
			t.Fatalf("事件被重复投递 %d 次", c)
		}
	}
	mu.Unlock()

	lines, err := readSpillLines(spillFilePath(srv.URL))
	if err != nil {
		t.Fatalf("读取落盘文件失败: %v", err)
	}
	if delivered+len(lines) != total {
		t.Fatalf("投递 %d 条 + 落盘 %d 条 != %d 条", delivered, len(lines), total)
	}
}
