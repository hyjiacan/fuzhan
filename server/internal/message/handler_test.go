package message

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"fuzhan/internal/constants"
	"fuzhan/internal/models"
)

// newTestRouter 构建带身份注入的消息路由，identity 为空表示匿名访问。
func newTestRouter(svc *Service, role, uid string) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(func(c *gin.Context) {
		if role != "" {
			c.Set(string(constants.ContextKeyRole), role)
		}
		if uid != "" {
			c.Set(string(constants.ContextKeyUserUUID), uid)
		}
		c.Next()
	})
	h := NewHandler(svc)
	r.GET("/messages", h.List)
	r.GET("/messages/unread-count", h.UnreadCount)
	r.POST("/messages/read", h.MarkRead)
	return r
}

// TestHandlerAnonymousDenied 匿名访客不能读取消息列表。
func TestHandlerAnonymousDenied(t *testing.T) {
	db := newTestDB(t)
	svc := NewService(db, 0, 0)
	r := newTestRouter(svc, "", "")

	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/messages", nil))
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("匿名访问列表应 401，实际 %d", w.Code)
	}

	// 未读数对匿名返回 0，不报错（前端角标轮询依赖此行为）
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/messages/unread-count", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("匿名未读数应 200，实际 %d", w.Code)
	}
	var body struct {
		Data struct {
			Unread int64 `json:"unread"`
		} `json:"data"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &body)
	if body.Data.Unread != 0 {
		t.Fatalf("匿名未读数应为 0，实际 %d", body.Data.Unread)
	}
}

// TestHandlerAudienceEscalation 普通用户带 audience=admin 不得越权查看管理员消息。
func TestHandlerAudienceEscalation(t *testing.T) {
	db := newTestDB(t)
	svc := NewService(db, 0, 0)
	if _, err := svc.Publish(&models.Message{
		Category: models.MessageCategorySecurity,
		Audience: models.MessageAudienceAdmin,
		Title:    "管理员专用",
	}); err != nil {
		t.Fatalf("发布失败: %v", err)
	}

	r := newTestRouter(svc, "user", "user-a")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/messages?audience=admin", nil))
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("普通用户请求管理员消息应 401，实际 %d", w.Code)
	}
}

// TestHandlerAdminDefaultScope 管理员不带 audience 时默认看系统消息。
func TestHandlerAdminDefaultScope(t *testing.T) {
	db := newTestDB(t)
	svc := NewService(db, 0, 0)
	if _, err := svc.Publish(&models.Message{
		Category: models.MessageCategoryStorageAlert,
		Audience: models.MessageAudienceAdmin,
		Title:    "存储告警",
	}); err != nil {
		t.Fatalf("发布失败: %v", err)
	}
	if _, err := svc.Publish(&models.Message{
		Category: models.MessageCategoryURLDownload,
		Audience: models.MessageAudienceUser,
		UserID:   "someone",
		Title:    "他人的消息",
	}); err != nil {
		t.Fatalf("发布失败: %v", err)
	}

	r := newTestRouter(svc, "admin", "admin-uuid")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/messages", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("管理员请求应 200，实际 %d", w.Code)
	}
	var body struct {
		Data struct {
			Total int64 `json:"total"`
		} `json:"data"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &body)
	if body.Data.Total != 1 {
		t.Fatalf("管理员应只看到 1 条系统消息，实际 %d", body.Data.Total)
	}
}

// TestHandlerMarkReadRequiresIDs 既无 ids 也未指定 all 时应返回 400。
func TestHandlerMarkReadRequiresIDs(t *testing.T) {
	db := newTestDB(t)
	svc := NewService(db, 0, 0)
	r := newTestRouter(svc, "user", "user-a")

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/messages/read", strings.NewReader(`{}`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("空请求体应 400，实际 %d", w.Code)
	}
}
