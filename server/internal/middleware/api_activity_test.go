package middleware

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	"fuzhan/internal/utils"
	"github.com/gin-gonic/gin"
)

// metricsOnce 保证指标只注册一次（重复注册会 panic）。
var metricsOnce sync.Once

// readLogFile 读取日志文件内容。
func readLogFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("读取日志失败 %s: %v", path, err)
	}
	return string(data)
}

// TestAPIActivityLogging 验证 API 访问日志包含"做了什么/请求数据/异常"，且不记录响应到前端的具体数据。
func TestAPIActivityLogging(t *testing.T) {
	gin.SetMode(gin.TestMode)
	metricsOnce.Do(utils.InitMetrics)
	dir := t.TempDir()
	if err := utils.InitLogger(utils.LogConfig{
		Directory:    dir,
		Level:        "debug",
		AccessLog:    true,
		SplitByLevel: true,
	}); err != nil {
		t.Fatalf("初始化日志失败: %v", err)
	}
	// 关闭写入器释放文件句柄，否则 Windows 下临时目录无法清理
	defer utils.CloseLogger()

	r := gin.New()
	r.Use(MonitoringMiddleware())

	r.POST("/api/v1/web/echo", func(c *gin.Context) {
		var body map[string]interface{}
		if err := c.ShouldBindJSON(&body); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "绑定失败: " + err.Error()})
			return
		}
		// 请求体必须被完整还原：中间件捕获后仍能读到全部内容
		if body["name"] != "报告.pdf" {
			c.JSON(http.StatusInternalServerError, gin.H{"success": false, "message": "请求体被截断"})
			return
		}
		c.JSON(http.StatusOK, gin.H{
			"success": true,
			"message": "ok",
			"data":    gin.H{"id": 7, "token": "should-be-redacted"},
		})
	})
	r.GET("/api/v1/web/fail", func(c *gin.Context) {
		c.JSON(http.StatusInternalServerError, gin.H{
			"success": false,
			"message": `构建目标路径失败: 无效的目标根目录: "X"`,
		})
	})

	// 成功请求：带 JSON body
	req := httptest.NewRequest(http.MethodPost, "/api/v1/web/echo", strings.NewReader(`{"name":"报告.pdf","password":"p@ss"}`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(httptest.NewRecorder(), req)

	// 失败请求：无 body
	r.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/api/v1/web/fail", nil))

	utils.Sync()
	content := readLogFile(t, filepath.Join(dir, "access.log"))

	// 做了什么 + 请求数据：Web 渠道日志用具体业务操作名，未登记路由回退到通用名称
	for _, want := range []string{webActionFallback, "/api/v1/web/echo", "报告.pdf", `"action"`, `"request"`} {
		if !strings.Contains(content, want) {
			t.Errorf("access.log 缺少 %q\n%s", want, content)
		}
	}
	// 「API操作」为开放 API 专属措辞，Web 渠道不应再出现
	if strings.Contains(content, "API操作") {
		t.Errorf("Web 渠道日志不应使用「API操作」\n%s", content)
	}
	// 异常消息
	if !strings.Contains(content, "无效的目标根目录") {
		t.Errorf("access.log 未记录异常消息\n%s", content)
	}
	// 请求数据脱敏
	if strings.Contains(content, "p@ss") {
		t.Errorf("请求中的 password 未脱敏\n%s", content)
	}
	// 响应到前端的具体数据不应写入日志（含其中的敏感字段）
	for _, leaked := range []string{`"result"`, "should-be-redacted", `"id":7`} {
		if strings.Contains(content, leaked) {
			t.Errorf("响应数据不应写入日志，发现 %q\n%s", leaked, content)
		}
	}
}

func TestSanitizeJSON(t *testing.T) {
	got := sanitizeJSON([]byte(`{"password":"x","nested":{"api_key":"k","keep":1},"list":[{"secret":"s"}]}`))
	for _, leaked := range []string{`"x"`, `"k"`, `"s"`} {
		if strings.Contains(got, leaked) {
			t.Errorf("敏感值 %s 未脱敏: %s", leaked, got)
		}
	}
	if !strings.Contains(got, `"keep":1`) {
		t.Errorf("非敏感字段被误改: %s", got)
	}
}

func TestSanitizeJSONFallbackScrubsSecrets(t *testing.T) {
	// 非法 JSON（如被截断/转义错误）：兜底按文本脱敏，绝不原样输出
	malformed := `{"jwt_secret":"top-secret-value","auth":{"bind_password":"ldap-pass"},"name":"ok"`
	got := sanitizeJSON([]byte(malformed))
	for _, leaked := range []string{"top-secret-value", "ldap-pass"} {
		if strings.Contains(got, leaked) {
			t.Errorf("非法 JSON 兜底脱敏失败，泄漏 %q: %s", leaked, got)
		}
	}
	if !strings.Contains(got, "ok") {
		t.Errorf("非敏感字段被误删: %s", got)
	}
}

func TestSanitizeJSONLargeBodyRedacts(t *testing.T) {
	// 大请求体（>2KB）此前会被截断成非法 JSON 而漏出原文；现应完整脱敏
	big := strings.Repeat("a", 4096)
	got := sanitizeJSON([]byte(`{"jwt_secret":"` + big + `","keep":"v"}`))
	if strings.Contains(got, big) {
		t.Errorf("大请求体中的 jwt_secret 未脱敏")
	}
	if !strings.Contains(got, `"keep":"v"`) {
		t.Errorf("非敏感字段被误改: %s", got)
	}
}

// initActivityTestLogger 为活动日志用例初始化临时日志目录。
func initActivityTestLogger(t *testing.T) string {
	t.Helper()
	gin.SetMode(gin.TestMode)
	metricsOnce.Do(utils.InitMetrics)
	dir := t.TempDir()
	if err := utils.InitLogger(utils.LogConfig{
		Directory:    dir,
		Level:        "debug",
		AccessLog:    true,
		SplitByLevel: true,
	}); err != nil {
		t.Fatalf("初始化日志失败: %v", err)
	}
	return dir
}

// TestAPIActivityLargeRequestBodyTruncated 验证超大请求体只记录截断标记，
// 且无论 Content-Length 已知与否，后续 handler 都能读到完整 body。
func TestAPIActivityLargeRequestBodyTruncated(t *testing.T) {
	dir := initActivityTestLogger(t)
	defer utils.CloseLogger()

	// 构造超过上限的 JSON 请求体（中文占 3 字节，确保远超 64KB）
	bodyBytes := []byte(`{"name":"big","padding":"` + strings.Repeat("探", activityBodyLimit) + `"}`)
	if len(bodyBytes) <= activityBodyLimit {
		t.Fatalf("测试数据未超过上限: %d", len(bodyBytes))
	}

	var gotLen int
	var gotEqual bool
	r := gin.New()
	r.Use(MonitoringMiddleware())
	r.POST("/api/v1/web/large-body", func(c *gin.Context) {
		raw, err := io.ReadAll(c.Request.Body)
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"success": false, "message": "读取请求体失败: " + err.Error()})
			return
		}
		gotLen = len(raw)
		gotEqual = bytes.Equal(raw, bodyBytes)
		c.JSON(http.StatusOK, gin.H{"success": true, "message": "ok"})
	})

	// 情况一：Content-Length 已知且超限（直接返回截断标记，不读取 body）
	req := httptest.NewRequest(http.MethodPost, "/api/v1/web/large-body", bytes.NewReader(bodyBytes))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(httptest.NewRecorder(), req)
	if gotLen != len(bodyBytes) || !gotEqual {
		t.Fatalf("Content-Length 已知时 handler 读到的 body 不完整: len=%d want=%d equal=%v", gotLen, len(bodyBytes), gotEqual)
	}

	// 情况二：Content-Length 未知（LimitReader 读取后用 MultiReader 还原完整 body）
	gotLen, gotEqual = 0, false
	req = httptest.NewRequest(http.MethodPost, "/api/v1/web/large-body", bytes.NewReader(bodyBytes))
	req.ContentLength = -1
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(httptest.NewRecorder(), req)
	if gotLen != len(bodyBytes) || !gotEqual {
		t.Fatalf("Content-Length 未知时 MultiReader 未完整还原 body: len=%d want=%d equal=%v", gotLen, len(bodyBytes), gotEqual)
	}

	utils.Sync()
	content := readLogFile(t, filepath.Join(dir, "access.log"))
	// 日志中的 request 字段值被编码为转义字符串，故检查 \"_truncated\"
	if !strings.Contains(content, `\"_truncated\":true`) {
		t.Errorf("超大请求体应记录 _truncated 标记\n%s", content)
	}
	if strings.Contains(content, "探探探探") {
		t.Errorf("超大请求体内容不应写入日志\n%s", content)
	}
	// 长度未知时应记录 size=-1
	if !strings.Contains(content, `\"size\":-1`) {
		t.Errorf("Content-Length 未知时应记录 size=-1\n%s", content)
	}
	// 已知长度时应记录实际大小
	if !strings.Contains(content, `\"size\":`+strconv.Itoa(len(bodyBytes))) {
		t.Errorf("Content-Length 已知时应记录实际大小 %d\n%s", len(bodyBytes), content)
	}
}

// TestAPIActivityLargeResponseBodyTruncated 验证超大 JSON 响应体：
// 客户端仍收到完整响应，日志侧不缓存超过上限，finish 不解析。
func TestAPIActivityLargeResponseBodyTruncated(t *testing.T) {
	dir := initActivityTestLogger(t)
	defer utils.CloseLogger()

	big := strings.Repeat("响", activityBodyLimit)
	r := gin.New()
	r.Use(MonitoringMiddleware())
	r.GET("/api/v1/web/large-response", func(c *gin.Context) {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "message": big})
	})

	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/web/large-response", nil))
	// 限长只作用于日志旁路缓存，不能影响响应透传
	if rec.Body.Len() <= activityBodyLimit {
		t.Fatalf("响应体应完整透传给客户端，实际 %d 字节", rec.Body.Len())
	}

	utils.Sync()
	content := readLogFile(t, filepath.Join(dir, "access.log"))
	if strings.Contains(content, "响响响响") {
		t.Errorf("超大响应体内容不应写入日志\n%s", content)
	}
	if strings.Contains(content, `"error"`) {
		t.Errorf("超大响应体不应再解析异常消息\n%s", content)
	}

	// 直接校验缓存上界与 finish 行为
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Writer.Header().Set("Content-Type", "application/json")
	w := &bodyCaptureWriter{ResponseWriter: c.Writer}
	payload := bytes.Repeat([]byte("a"), activityBodyLimit*2)
	if _, err := w.Write(payload); err != nil {
		t.Fatalf("写入失败: %v", err)
	}
	if !w.truncated {
		t.Errorf("响应体超过上限后应置 truncated 标记")
	}
	if w.buf.Len() != activityBodyLimit {
		t.Errorf("缓存应停在上限 %d，实际 %d", activityBodyLimit, w.buf.Len())
	}
	act := &apiActivity{}
	act.finish(w) // 截断后不应解析，也不应 panic
	if act.errMsg != "" {
		t.Errorf("截断的响应体不应解析出异常消息: %q", act.errMsg)
	}
}

// TestAPIActivityNormalBodyRedacted 验证正常大小请求体仍走脱敏流程，结果与改动前一致。
func TestAPIActivityNormalBodyRedacted(t *testing.T) {
	dir := initActivityTestLogger(t)
	defer utils.CloseLogger()

	r := gin.New()
	r.Use(MonitoringMiddleware())
	r.POST("/api/v1/web/normal-body", func(c *gin.Context) {
		var body map[string]interface{}
		if err := c.ShouldBindJSON(&body); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "绑定失败"})
			return
		}
		c.JSON(http.StatusOK, gin.H{"success": true, "message": "ok"})
	})

	req := httptest.NewRequest(http.MethodPost, "/api/v1/web/normal-body",
		strings.NewReader(`{"username":"alice","password":"p@ss","nested":{"api_key":"secret-value-xyz"}}`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(httptest.NewRecorder(), req)

	utils.Sync()
	content := readLogFile(t, filepath.Join(dir, "access.log"))
	for _, leaked := range []string{"p@ss", "secret-value-xyz"} {
		if strings.Contains(content, leaked) {
			t.Errorf("敏感值 %q 未脱敏\n%s", leaked, content)
		}
	}
	for _, want := range []string{"alice", "***", `"request"`} {
		if !strings.Contains(content, want) {
			t.Errorf("日志缺少 %q\n%s", want, content)
		}
	}
	if strings.Contains(content, "_truncated") {
		t.Errorf("正常大小请求体不应标记截断\n%s", content)
	}
}
