package mcp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"fuzhan/internal/openapi"

	"github.com/gin-gonic/gin"
	mcpgo "github.com/mark3labs/mcp-go/mcp"
)

// mcpCall 向 MCP 端点发送一条 JSON-RPC 消息并返回响应体。
func mcpCall(t *testing.T, h http.Handler, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/mcp", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("期望 200，实际 %d: %s", w.Code, w.Body.String())
	}
	return w
}

// TestStreamingDisabled 验证端点不提供 SSE 监听流：
// GET 按规范直接 405（而不是挂起长连接），POST 响应保持普通 JSON。
func TestStreamingDisabled(t *testing.T) {
	h := NewHTTPHandler(Handlers{})

	codes := make(chan int, 1)
	go func() {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/mcp", nil)
		req.Header.Set("Accept", "text/event-stream")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		codes <- w.Code
	}()
	select {
	case code := <-codes:
		if code != http.StatusMethodNotAllowed {
			t.Fatalf("GET 应返回 405，实际 %d", code)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("GET 挂起了长连接，说明流式未被禁用")
	}

	w := mcpCall(t, h, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2024-11-05","capabilities":{},"clientInfo":{"name":"t","version":"1"}}}`)
	if ct := w.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Fatalf("POST 响应应为 application/json，实际 %s", ct)
	}
}

// TestToolsListAndScopeGating 验证 tools/list 与未鉴权调用的行为。
func TestToolsListAndScopeGating(t *testing.T) {
	h := NewHTTPHandler(Handlers{})

	w := mcpCall(t, h, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2024-11-05","capabilities":{},"clientInfo":{"name":"t","version":"1"}}}`)
	if !strings.Contains(w.Body.String(), "fuzhan") {
		t.Fatalf("initialize 响应缺少服务名: %s", w.Body.String())
	}

	w = mcpCall(t, h, `{"jsonrpc":"2.0","id":2,"method":"tools/list","params":{}}`)
	var raw map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &raw); err != nil {
		t.Fatalf("tools/list 响应不是合法 JSON: %v", err)
	}
	// 三组工具都应可见：文件操作、程序管理、Open API 接入
	for _, name := range []string{"files_list", "files_delete", "files_export", "files_stats", "files_batch_move", "files_batch_delete", "files_batch_notes", "admin_system_stats", "admin_api_key_create", "openapi_spec", "openapi_scopes", "openapi_integration_guide"} {
		if !strings.Contains(w.Body.String(), name) {
			t.Fatalf("tools/list 缺少工具 %s: %s", name, w.Body.String())
		}
	}

	// 未注入调用者身份时应被拒绝，且不会触达 handler（Handlers 为空）
	w = mcpCall(t, h, `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"files_list","arguments":{}}}`)
	if !strings.Contains(w.Body.String(), "缺少调用者身份") {
		t.Fatalf("未鉴权调用应返回身份错误: %s", w.Body.String())
	}
}

// TestAdminToolsRequireAdmin 验证管理类工具对非管理员调用者拒绝。
func TestAdminToolsRequireAdmin(t *testing.T) {
	h := NewHTTPHandler(Handlers{})

	if msg := requireAdmin(openapi.ContextWithCaller(context.Background(),
		openapi.CallerIdentity{Scopes: "open_api:reader", Role: "user"})); msg == nil {
		t.Fatal("普通用户不应通过管理员校验")
	}
	if msg := requireAdmin(openapi.ContextWithCaller(context.Background(),
		openapi.CallerIdentity{Role: "admin"})); msg != nil {
		t.Fatal("管理员应通过管理员校验")
	}
	if msg := requireAdmin(openapi.ContextWithCaller(context.Background(),
		openapi.CallerIdentity{Scopes: "open_api:admin"})); msg != nil {
		t.Fatal("open_api:admin scope 应通过管理员校验")
	}

	// 真实调用路径：无管理员身份时 tools/call 返回权限错误
	w := mcpCall(t, h, `{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"admin_list_tasks","arguments":{}}}`)
	if !strings.Contains(w.Body.String(), "缺少调用者身份") {
		t.Fatalf("应返回身份错误: %s", w.Body.String())
	}
}

// TestIntegrationTools 验证接入类工具不依赖鉴权上下文即可返回结果。
func TestIntegrationTools(t *testing.T) {
	ts := &toolset{}
	res, _ := ts.openapiScopes(context.Background(), mcpgo.CallToolRequest{})
	if res == nil || len(res.Content) == 0 {
		t.Fatal("openapi_scopes 结果不应为空")
	}

	specRes, _ := ts.openapiSpec(context.Background(), mcpgo.CallToolRequest{})
	if specRes == nil || len(specRes.Content) == 0 {
		t.Fatal("openapi_spec 结果不应为空")
	}

	guideRes, _ := ts.openapiGuide(context.Background(), mcpgo.CallToolRequest{})
	if guideRes == nil || len(guideRes.Content) == 0 {
		t.Fatal("openapi_integration_guide 结果不应为空")
	}
}

// TestFilterSpec 验证按前缀裁剪 OpenAPI 文档。
func TestFilterSpec(t *testing.T) {
	spec := map[string]any{
		"openapi": "3.0.0",
		"paths": map[string]any{
			"/files/list":   gin.H{},
			"/files/search": gin.H{},
			"/open/health":  gin.H{},
		},
		"components": gin.H{"schemas": gin.H{}},
	}
	out := filterSpec(spec, "/files", false)
	paths, _ := out["paths"].(map[string]any)
	if len(paths) != 2 {
		t.Fatalf("期望保留 2 条路径，实际 %d", len(paths))
	}
	if _, ok := out["components"]; ok {
		t.Fatal("include_components=false 时不应包含 components")
	}
	if out["openapi"] != "3.0.0" {
		t.Fatal("应保留其它顶层字段")
	}

	// 用接口相对路径前缀也能命中（自动补 /api/v1/open 再比较）
	out = filterSpec(spec, "/api/v1/open/files/search", true)
	paths, _ = out["paths"].(map[string]any)
	if len(paths) != 1 {
		t.Fatalf("期望命中 1 条路径，实际 %d", len(paths))
	}
}

// TestInvokeHandlerInjectsCaller 验证进程内执行时调用者身份（scope / 允许路径）能传到 handler。
func TestInvokeHandlerInjectsCaller(t *testing.T) {
	var got openapi.CallerIdentity
	fn := func(c *gin.Context) {
		got = openapi.CallerFromGin(c)
		c.JSON(http.StatusOK, gin.H{"success": true, "data": gin.H{"ok": 1}})
	}
	ctx := openapi.ContextWithCaller(context.Background(), openapi.CallerIdentity{
		Scopes:       "open_api:reader,open_api:files:info",
		AllowedPaths: "/docs",
	})
	res, err := openapi.InvokeHandler(ctx, http.MethodGet, "/api/v1/open/files/list", nil, "", nil, fn)
	if err != nil {
		t.Fatalf("进程内执行失败: %v", err)
	}
	if res.Status != http.StatusOK {
		t.Fatalf("期望 200，实际 %d", res.Status)
	}
	if !got.HasScope("open_api:files:info") || got.AllowedPaths != "/docs" {
		t.Fatalf("身份未正确注入: %+v", got)
	}
}
