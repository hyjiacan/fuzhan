package main

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"fuzhan/internal/appconfig"

	"github.com/gin-gonic/gin"
)

func dummy(c *gin.Context) {}

// TestMainRouteTreeNoConflict 复刻 main.go 中 /api/v1（web/cli/webdav 分组）与根路由的整棵
// 路由注册（方法+路径，handler 用 dummy），触发 gin 路由树构建，任何 catch-all/static/param
// 冲突都会在这里 panic。用于确认 WebDAV 修复后再无同类路径问题。
func TestMainRouteTreeNoConflict(t *testing.T) {
	gin.SetMode(gin.ReleaseMode)
	r := gin.New()

	api := r.Group("/api/v1")
	web := api.Group("/web")
	web.GET("/health", dummy)
	web.GET("/ready", dummy)
	web.GET("/monitor/metrics", dummy)
	web.GET("/monitor/storage", dummy)
	web.GET("/monitor/access", dummy)
	web.GET("/monitor/keywords", dummy)
	web.GET("/monitor/recent", dummy)
	web.GET("/monitor/rankings", dummy)
	web.GET("/monitor/hot-downloads", dummy)
	web.GET("/options", dummy)
	web.GET("/files/search-records", dummy)
	web.GET("/files/list/*path", dummy)
	web.GET("/files/depends/:id", dummy)
	web.GET("/download/*path", dummy)
	web.HEAD("/download/*path", dummy)
	web.GET("/search/*query", dummy)

	auth := web.Group("/auth")
	auth.POST("/register", dummy)
	auth.POST("/login", dummy)

	r.GET("/share/:code", dummy)
	r.HEAD("/share/:code", dummy)
	// 站点品牌图（自定义 logo / favicon）公开读取
	r.GET("/branding/:name", dummy)

	private := web.Group("/private")
	private.GET("/files/*path", dummy)
	private.GET("/quota", dummy)
	private.DELETE("/files/:code", dummy)
	pu := private.Group("/uploads")
	pu.POST("/sessions", dummy)
	pu.GET("/sessions/:id", dummy)
	pu.POST("/sessions/:id/resume", dummy)
	pu.DELETE("/sessions/:id", dummy)
	pu.POST("/chunks", dummy)
	pu.POST("/finalize", dummy)

	web.GET("/admin/search/*query", dummy)
	web.GET("/admin/download/*path", dummy)
	web.HEAD("/admin/download/*path", dummy)

	scan := web.Group("/admin/index")
	scan.POST("/scan", dummy)
	scan.POST("/scan/trigger", dummy)
	scan.GET("/scan/progress", dummy)
	scan.GET("/scan/status", dummy)

	admin := web.Group("/admin")
	admin.GET("/users", dummy)
	admin.POST("/users/batch-delete", dummy)
	admin.POST("/users/batch-disable", dummy)
	admin.POST("/users/batch-convert-local", dummy)
	admin.PUT("/users/:id/reset-password", dummy)
	admin.POST("/users/:id/auth-bindings", dummy)
	admin.POST("/users/:id/convert-local", dummy)
	admin.PUT("/users/:id/disabled", dummy)
	admin.DELETE("/users/:id", dummy)
	admin.GET("/sessions", dummy)
	admin.POST("/sessions/cleanup", dummy)
	admin.POST("/sessions/cleanup-all", dummy)
	admin.POST("/records/clear", dummy)
	admin.POST("/tls/certificate", dummy)
	admin.POST("/tls/private-key", dummy)
	admin.GET("/files/list/*path", dummy)
	admin.GET("/files/download-records", dummy)
	admin.POST("/files/move", dummy)
	admin.DELETE("/files", dummy)
	admin.GET("/url-tasks", dummy)
	admin.POST("/url-tasks/:id/retry", dummy)
	admin.DELETE("/url-tasks/:id", dummy)
	admin.GET("/tasks", dummy)
	admin.GET("/tasks/history", dummy)
	admin.GET("/tasks/:id", dummy)
	admin.POST("/tasks/:id/cancel", dummy)
	ak := admin.Group("/api-keys")
	ak.GET("", dummy)
	ak.POST("", dummy)
	ak.GET("/:id", dummy)
	ak.PUT("/:id", dummy)
	ak.PUT("/:id/status", dummy)
	ak.DELETE("/:id", dummy)
	idx := admin.Group("/index")
	idx.GET("/records", dummy)
	idx.GET("/stats", dummy)
	idx.POST("/check", dummy)
	idx.DELETE("/records/:id", dummy)
	idx.GET("/duplicates", dummy)
	idx.POST("/duplicates/:id/keep", dummy)
	idx.PUT("/records/:id/notes", dummy)
	idx.GET("/dependencies", dummy)
	idx.POST("/dependencies", dummy)
	idx.GET("/records/:id/dependencies", dummy)
	idx.DELETE("/dependencies/:id", dummy)
	admin.GET("/open-api/stats", dummy)

	setup := web.Group("/setup")
	setup.GET("/status", dummy)
	setup.POST("/save", dummy)
	setup.POST("/validate-dir", dummy)
	setup.GET("/network/interfaces", dummy)
	setup.GET("/default-config", dummy)

	msgG := web.Group("/messages")
	msgG.GET("", dummy)
	msgG.GET("/unread-count", dummy)
	msgG.POST("/read", dummy)
	msgG.POST("/merge", dummy)

	cfgG := web.Group("/config")
	cfgG.GET("", dummy)
	cfgG.POST("", dummy)
	cfgG.GET("/partitions", dummy)

	temp := web.Group("/temp")
	temp.GET("/list/*path", dummy)
	temp.GET("/quota", dummy)
	temp.GET("/client-ip", dummy)
	temp.GET("/:code", dummy)
	temp.GET("/:code/download", dummy)
	temp.HEAD("/:code/download", dummy)
	temp.DELETE("/:code", dummy)
	temp.PUT("/:code/notes", dummy)
	tu := web.Group("/temp/uploads")
	tu.POST("/sessions", dummy)
	tu.GET("/sessions/:id", dummy)
	tu.POST("/sessions/:id/resume", dummy)
	tu.DELETE("/sessions/:id", dummy)
	tu.POST("/chunks", dummy)
	tu.POST("/finalize", dummy)

	uploads := web.Group("/uploads")
	uploads.POST("/sessions", dummy)
	uploads.GET("/sessions/:id", dummy)
	uploads.POST("/sessions/:id/resume", dummy)
	uploads.DELETE("/sessions/:id", dummy)
	uploads.POST("/chunks", dummy)
	uploads.POST("/finalize", dummy)
	uploads.POST("/url-tasks", dummy)
	uploads.GET("/url-tasks/:id", dummy)
	uploads.POST("/url-info", dummy)
	uploads.GET("/sessions", dummy)
	uploads.GET("/url-tasks", dummy)
	uploads.POST("/url-tasks/:id/cancel", dummy)
	uploads.POST("/url-tasks/:id/retry", dummy)
	uploads.DELETE("/url-tasks/:id", dummy)

	files := web.Group("/files")
	files.GET("/recent", dummy)
	files.GET("/recent/carousel", dummy)
	files.GET("/preview/*path", dummy)
	files.GET("/preview-chunk/*path", dummy)
	files.PUT("/records/:id/notes", dummy)
	files.GET("/records/:id/notes", dummy)
	files.POST("/dependencies", dummy)
	files.DELETE("/dependencies/:id", dummy)
	files.GET("/record/*path", dummy)
	files.GET("/scan/status", dummy)
	files.POST("/rename", dummy)
	files.POST("/move", dummy)
	files.DELETE("", dummy)

	protected := web.Group("/")
	protected.POST("/auth/refresh", dummy)
	protected.GET("/auth/user", dummy)
	protected.PUT("/auth/password", dummy)
	protected.POST("/files/url-info", dummy)
	pfe := protected.Group("/examples")
	pfe.POST("/upload", dummy)
	pfe.POST("/rename", dummy)
	pfe.POST("/validation/upload", dummy)

	wd := api.Group("/webdav")
	for _, m := range []string{"GET", "HEAD", "PUT", "DELETE", "OPTIONS", "PROPFIND", "PROPPATCH", "MKCOL", "MOVE", "COPY", "LOCK", "UNLOCK"} {
		wd.Handle(m, "/*path", dummy)
		wd.Handle(m, "", dummy)
	}

	cli := api.Group("/cli")
	cli.GET("/", dummy)
	cli.GET("/search/*query", dummy)
	cli.GET("/list/*path", dummy)
	cli.GET("/install.sh", dummy)

	cliAlias := r.Group("/cli")
	cliAlias.GET("/", dummy)
	cliAlias.GET("/search/*query", dummy)
	cliAlias.GET("/list/*path", dummy)
	cliAlias.GET("/install.sh", dummy)

	downloadAlias := r.Group("/download")
	downloadAlias.GET("/*path", dummy)
	downloadAlias.HEAD("/*path", dummy)

	lite := r.Group("/lite")
	lite.GET("/*path", dummy)

	openAPI := r.Group("/api/v1/open")
	openAPI.GET("/files/list/*path", dummy)
	openAPI.GET("/files/search", dummy)
	openAPI.GET("/files/download/*path", dummy)
	openAPI.GET("/files/duplicates", dummy)
	openAPI.GET("/files/info/*path", dummy)
	openAPI.POST("/files/exists", dummy)
	openAPI.POST("/files/rename", dummy)
	openAPI.GET("/files/export", dummy)
	openAPI.GET("/files/stats", dummy)
	openAPI.POST("/files/batch/move", dummy)
	openAPI.POST("/files/batch/delete", dummy)
	openAPI.POST("/files/batch/notes", dummy)
	openAPI.DELETE("/files", dummy)
	openAPI.GET("/docs", dummy)

	// 文档路由单独成组，与 registerTopLevelRoutes 中 openapiDoc 的独立注册方式保持一致
	openapiDoc := r.Group("/api/v1/open")
	openapiDoc.GET("/openapi.json", dummy)

	// MCP streamable-HTTP 端点（与 registerTopLevelRoutes 保持一致：POST/GET/DELETE + 空路径与 catch-all）
	mcpGroup := r.Group("/api/v1/mcp")
	for _, m := range []string{http.MethodPost, http.MethodGet, http.MethodDelete} {
		mcpGroup.Handle(m, "", dummy)
		mcpGroup.Handle(m, "/*path", dummy)
	}

	// 触发路由树最终化；若存在任何同类冲突，这里会 panic
	_ = r.Routes()
}

// TestCLIRedirectNoLoop 验证 /cli 与 /cli/ 之间不存在无限重定向：
// /cli 应被 Gin 重定向到 /cli/（一次），/cli/ 直接命中 handler 返回 200，
// 两者不再互相跳转。回归用例：曾注册为 GET("") 导致 /cli→/cli/→/cli 循环。
func TestCLIRedirectNoLoop(t *testing.T) {
	gin.SetMode(gin.ReleaseMode)
	r := gin.New()

	handle := func(c *gin.Context) {
		c.String(http.StatusOK, "help")
	}

	// 与 registerTopLevelRoutes 中 /cli 别名保持一致
	cliAlias := r.Group("/cli")
	{
		cliAlias.GET("/", handle)
		cliAlias.GET("/search/*query", handle)
		cliAlias.GET("/list/*path", handle)
	}
	_ = r.Routes()

	// /cli 无尾斜杠 → gin 301 重定向到 /cli/（single redirect）
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest("GET", "/cli", nil))
	if w.Code != http.StatusMovedPermanently {
		t.Fatalf("/cli 期望 %d 重定向，实际 %d", http.StatusMovedPermanently, w.Code)
	}
	loc := w.Header().Get("Location")
	if loc != "/cli/" {
		t.Fatalf("/cli 期望重定向到 /cli/，实际 Location=%q", loc)
	}

	// /cli/ 带尾斜杠 → 直接命中 handler，返回 200，不应再重定向
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest("GET", "/cli/", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("/cli/ 期望 200，实际 %d (Location=%q)",
			w.Code, w.Header().Get("Location"))
	}
}

// TestIsLegacyBrowser 验证老旧浏览器判定：IE/Trident、EdgeHTML、Android 4.x、极旧 UC/QQ 内核，
// 并排除 Chromium Edge（Edg/）、现代 Android、现代 UC/QQ、curl 等非浏览器。
func TestIsLegacyBrowser(t *testing.T) {
	cases := []struct {
		ua   string
		want bool
	}{
		{"Mozilla/5.0 (compatible; MSIE 9.0; Windows NT 6.1; Trident/5.0)", true},
		{"Mozilla/5.0 (Windows NT 10.0; Trident/7.0; rv:11.0) like Gecko", true},
		{"Mozilla/5.0 (Windows NT 6.1; WOW64; Trident/7.0; rv:11.0) like Gecko", true},
		{"Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Safari/537.36 Edg/120.0.0.0", false},
		{"Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Safari/537.36 Edge/18.10240", true},
		{"Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Safari/537.36", false},
		{"curl/8.0.1", false},
		{"wget/1.21", false},
		{"", false},
		{"some generic client", false},
		// Android 4.x 系统 WebView 过旧 → 跳 lite；Android 10 放行
		{"Mozilla/5.0 (Linux; Android 4.4.2; Nexus 5 Build/KOT49H) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/34.0.1847.114 Mobile Safari/537.36", true},
		{"Mozilla/5.0 (Linux; Android 10; MI 9) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Mobile Safari/537.36", false},
		// 极旧 UC（主版本 ≤ 11）→ 跳 lite；UC 13 放行
		{"Mozilla/5.0 (Linux; U; Android 4.2.2; zh-CN; MI 2 Build/JDQ39) AppleWebKit/534.30 (KHTML, like Gecko) Version/4.0 UCBrowser/11.0.0.1 U3/0.8.0 Mobile Safari/534.30", true},
		{"Mozilla/5.0 (Linux; U; Android 10; zh-CN; MI 9 Build/QKQ1) AppleWebKit/537.36 (KHTML, like Gecko) Version/4.0 Chrome/78.0.3904.108 UCBrowser/13.4.0.1306 Mobile Safari/537.36", false},
		// 旧 QQ 浏览器（主版本 ≤ 6）→ 跳 lite；QQ 10 放行
		{"Mozilla/5.0 (Linux; U; Android 4.2.2; zh-cn; MI 2 Build/JDQ39) AppleWebKit/537.36 (KHTML, like Gecko) Version/4.0 Chrome/37.0.0.0 MQQBrowser/6.2 Mobile Safari/537.36", true},
		{"Mozilla/5.0 (Linux; U; Android 10; zh-cn; MI 9 Build/QKQ1) AppleWebKit/537.36 (KHTML, like Gecko) Version/4.0 Chrome/120.0.0.0 MQQBrowser/10.1 Mobile Safari/537.36", false},
		// 现代 Chrome / Safari 放行
		{"Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Safari/537.36", false},
		{"Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.0 Safari/605.1.15", false},
	}
	for _, c := range cases {
		req := httptest.NewRequest("GET", "/", nil)
		req.Header.Set("User-Agent", c.ua)
		if got := isLegacyBrowser(req); got != c.want {
			t.Errorf("isLegacyBrowser(%q) = %v, 期望 %v", c.ua, got, c.want)
		}
	}
}

// TestRedirectLegacyToLiteTarget 验证老旧浏览器的跳转目标随初始化状态变化：
// 未初始化直接落到 /lite/setup（轻量版初始化页），已初始化落到带归因参数的 /lite。
func TestRedirectLegacyToLiteTarget(t *testing.T) {
	gin.SetMode(gin.TestMode)
	prev := appconfig.GlobalConfig.App.Initialized
	defer func() { appconfig.GlobalConfig.App.Initialized = prev }()

	const legacyUA = "Mozilla/4.0 (compatible; MSIE 8.0; Windows NT 5.1; Trident/4.0)"
	cases := []struct {
		initialized bool
		want        string
	}{
		{false, "/lite/setup"},
		{true, "/lite?from=spa-compat&reason=ua"},
	}
	for _, cs := range cases {
		appconfig.GlobalConfig.App.Initialized = cs.initialized
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest("GET", "/", nil)
		c.Request.Header.Set("User-Agent", legacyUA)
		if !redirectLegacyToLite(c) {
			t.Fatalf("老旧浏览器应跳转（初始化=%v）", cs.initialized)
		}
		if loc := w.Header().Get("Location"); loc != cs.want {
			t.Errorf("初始化=%v 期望跳转 %q，实际 %q", cs.initialized, cs.want, loc)
		}
	}

	// 现代浏览器不跳转
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest("GET", "/", nil)
	c.Request.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Safari/537.36")
	if redirectLegacyToLite(c) {
		t.Error("现代浏览器不应跳转")
	}
}
