package middleware

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

// TestRequestTimeoutFastResponse 正常快速返回的 handler 不受超时中间件影响。
func TestRequestTimeoutFastResponse(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(RequestTimeout(200 * time.Millisecond))
	r.GET("/fast", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"success": true, "message": "ok"})
	})

	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/fast", nil))

	if w.Code != http.StatusOK {
		t.Fatalf("状态码 = %d，期望 200", w.Code)
	}
	if body := w.Body.String(); !strings.Contains(body, `"success":true`) {
		t.Fatalf("响应体不符合预期: %s", body)
	}
}

// TestRequestTimeoutDeadline 阻塞到 deadline 且未写出响应时返回 504，耗时约等于超时值。
func TestRequestTimeoutDeadline(t *testing.T) {
	const timeout = 50 * time.Millisecond

	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(RequestTimeout(timeout))
	r.GET("/slow", func(c *gin.Context) {
		// 模拟慢查询：等待 context 被取消后直接返回，不写任何响应。
		<-c.Request.Context().Done()
	})

	w := httptest.NewRecorder()
	start := time.Now()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/slow", nil))
	elapsed := time.Since(start)

	if w.Code != http.StatusGatewayTimeout {
		t.Fatalf("状态码 = %d，期望 504", w.Code)
	}
	if body := w.Body.String(); !strings.Contains(body, "请求超时") {
		t.Fatalf("响应体缺少超时提示: %s", body)
	}
	if elapsed < timeout || elapsed > time.Second {
		t.Fatalf("耗时 = %v，期望约等于 %v", elapsed, timeout)
	}
}

// TestRequestTimeoutAfterWrite handler 先写出 200 后再超时，状态码不得被覆盖。
func TestRequestTimeoutAfterWrite(t *testing.T) {
	const timeout = 50 * time.Millisecond

	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(RequestTimeout(timeout))
	r.GET("/write-then-block", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"success": true})
		// 已写出响应后继续阻塞，等待 context 超时。
		<-c.Request.Context().Done()
	})

	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/write-then-block", nil))

	if w.Code != http.StatusOK {
		t.Fatalf("状态码 = %d，期望保持 200", w.Code)
	}
	if body := w.Body.String(); !strings.Contains(body, `"success":true`) {
		t.Fatalf("响应体被覆盖: %s", body)
	}
}
