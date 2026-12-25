package middleware

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"fuzhan/internal/utils"
	"github.com/gin-gonic/gin"
)

// TestMonitoringChannelRouting 验证按渠道分流到独立日志文件：
// MCP / WebDAV（含别名）/ CLI 各自落盘，Web 渠道统一写入 access.log。
func TestMonitoringChannelRouting(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("MCP写入mcp.log", func(t *testing.T) {
		dir := initActivityTestLogger(t)
		defer utils.CloseLogger()

		r := gin.New()
		r.Use(MonitoringMiddleware())
		r.POST("/api/v1/mcp", func(c *gin.Context) {
			c.JSON(http.StatusOK, gin.H{"success": true})
		})
		r.GET("/api/v1/web/ping", func(c *gin.Context) {
			c.JSON(http.StatusOK, gin.H{"success": true})
		})
		r.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/api/v1/mcp", nil))
		// 同时发一条 web 请求，确保 access.log 已落盘，用于校验 MCP 请求未混入
		r.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/api/v1/web/ping", nil))
		utils.Sync()

		if content := readLogFile(t, filepath.Join(dir, "mcp.log")); !strings.Contains(content, "MCP操作") {
			t.Errorf("mcp.log 缺少「MCP操作」\n%s", content)
		}
		// Web 渠道请求写入 access.log，且其中不应出现 MCP 操作
		webLog := readLogFile(t, filepath.Join(dir, "access.log"))
		if !strings.Contains(webLog, "/api/v1/web/ping") {
			t.Errorf("access.log 缺少 Web 请求\n%s", webLog)
		}
		if strings.Contains(webLog, "MCP操作") {
			t.Errorf("MCP 请求不应写入 access.log\n%s", webLog)
		}
	})

	t.Run("WebDAV别名写入webdav.log", func(t *testing.T) {
		dir := initActivityTestLogger(t)
		defer utils.CloseLogger()

		r := gin.New()
		r.Use(MonitoringMiddleware())
		r.GET("/webdav/x", func(c *gin.Context) { c.Status(http.StatusOK) })
		r.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/webdav/x", nil))
		utils.Sync()

		if content := readLogFile(t, filepath.Join(dir, "webdav.log")); !strings.Contains(content, "WebDAV请求") {
			t.Errorf("webdav.log 缺少「WebDAV请求」\n%s", content)
		}
	})

	t.Run("CLI写入cli.log", func(t *testing.T) {
		dir := initActivityTestLogger(t)
		defer utils.CloseLogger()

		r := gin.New()
		r.Use(MonitoringMiddleware())
		r.GET("/api/v1/cli", func(c *gin.Context) { c.Status(http.StatusOK) })
		r.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/api/v1/cli", nil))
		utils.Sync()

		if content := readLogFile(t, filepath.Join(dir, "cli.log")); !strings.Contains(content, "CLI操作") {
			t.Errorf("cli.log 缺少「CLI操作」\n%s", content)
		}
	})
}

// TestUnmatchedRouteLogging 验证未注册的 /api/v1/web 路径记为「未匹配路由」，
// route 字段为空串且带 unmatched=true，不污染路由模板统计。
func TestUnmatchedRouteLogging(t *testing.T) {
	dir := initActivityTestLogger(t)
	defer utils.CloseLogger()

	r := gin.New()
	r.Use(MonitoringMiddleware())
	r.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/api/v1/web/not-exist", nil))
	utils.Sync()

	content := readLogFile(t, filepath.Join(dir, "api.log"))
	for _, want := range []string{"未匹配路由", `"unmatched": true`, "/api/v1/web/not-exist"} {
		if !strings.Contains(content, want) {
			t.Errorf("api.log 缺少 %q\n%s", want, content)
		}
	}
	// route 恒为模板：未匹配时为空串，而非真实路径。
	if !strings.Contains(content, `"route": ""`) {
		t.Errorf("未匹配路由的 route 字段应为空串\n%s", content)
	}
}

// TestOptionsPreflightSkipped 验证 CORS 预检（未命中路由的 OPTIONS）不写入访问日志，
// 避免被记成「未匹配路由」并污染在线渠道与 Prometheus 标签。
func TestOptionsPreflightSkipped(t *testing.T) {
	dir := initActivityTestLogger(t)
	defer utils.CloseLogger()

	r := gin.New()
	r.Use(MonitoringMiddleware())
	r.Use(CORSMiddleware())
	r.GET("/api/v1/web/ping", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"success": true})
	})

	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodOptions, "/api/v1/web/ping", nil))
	if w.Code != http.StatusNoContent {
		t.Fatalf("预检应返回 204，got %d", w.Code)
	}
	// 再发一条正常请求，确保 access.log 会被创建
	r.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/api/v1/web/ping", nil))
	utils.Sync()

	content := readLogFile(t, filepath.Join(dir, "access.log"))
	if strings.Contains(content, "未匹配路由") || strings.Contains(content, "OPTIONS") {
		t.Errorf("CORS 预检不应写入访问日志\n%s", content)
	}
}

// TestNonActivityExactMatch 验证「非活动请求」改为方法 + 路由模板精确匹配：
// 用户主动查询（admin/tasks）计入活动，用户可控真实路径（/webdav/public/tasks）不被误判。
func TestNonActivityExactMatch(t *testing.T) {
	cases := []struct {
		name   string
		method string
		path   string
		want   bool
	}{
		{"用户主动打开作业列表", http.MethodGet, "/api/v1/web/admin/tasks", false},
		{"WebDAV 用户可控路径", http.MethodGet, "/webdav/public/tasks", false},
		{"未读消息轮询", http.MethodGet, "/api/v1/web/messages/unread-count", true},
		{"扫描状态轮询", http.MethodGet, "/api/v1/web/files/scan/status", true},
		// SSE 不可用时前端降级为轮询快照，与 stream 同属自动拉取，不计入活跃度。
		{"资源快照降级轮询", http.MethodGet, "/api/v1/web/admin/resource/snapshot", true},
		{"资源快照主动刷新与轮询同模板", http.MethodGet, "/api/v1/web/admin/resource/history", false},
		{"非 GET 不算轮询", http.MethodPost, "/api/v1/web/messages/unread-count", false},
		{"空路由不算轮询", http.MethodGet, "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := isNonActivityRequest(tc.method, tc.path); got != tc.want {
				t.Errorf("isNonActivityRequest(%q, %q) = %v, want %v", tc.method, tc.path, got, tc.want)
			}
		})
	}
}

// TestWebActionLabelCoverage 验证启动校验能检出未登记业务操作名的 Web 路由。
func TestWebActionLabelCoverage(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	dummy := func(c *gin.Context) { c.Status(http.StatusOK) }
	r.GET("/api/v1/web/health", dummy)             // 已登记
	r.POST("/api/v1/web/unregistered-test", dummy) // 未登记
	r.GET("/api/v1/open/files/list/*path", dummy)  // 非 web 渠道，忽略

	missing := ValidateWebActionCoverage(r.Routes())
	if len(missing) != 1 || missing[0] != "POST /api/v1/web/unregistered-test" {
		t.Errorf("缺失清单应只含未登记的 Web 路由，got %v", missing)
	}
}
