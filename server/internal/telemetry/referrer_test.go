package telemetry

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"fuzhan/internal/appmeta"
	"fuzhan/internal/models"

	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
)

// setupReferrerTest 创建引流埋点测试环境（内存库 + 唯一索引 + 路由）
func setupReferrerTest(t *testing.T) (*gin.Engine, *gorm.DB) {
	t.Helper()
	gin.SetMode(gin.TestMode)

	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatalf("打开内存数据库失败: %v", err)
	}
	if err := db.AutoMigrate(&models.ReferrerVisit{}, &appmeta.AppMeta{}); err != nil {
		t.Fatalf("自动迁移失败: %v", err)
	}
	models.EnsureReferrerVisitIndexes(db)

	h := NewHandler(db)
	r := gin.New()
	r.POST("/telemetry/referrer", h.SubmitReferrer)
	r.GET("/telemetry/referrers", h.ReferrerStatsHandle)
	return r, db
}

// postReferrer 以指定来源 IP 与请求 Host 上报一次引流
func postReferrer(t *testing.T, r *gin.Engine, host, body string) int {
	t.Helper()
	req := httptest.NewRequest("POST", "/telemetry/referrer", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Host = host
	req.RemoteAddr = "203.0.113.7:12345"
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w.Code
}

// TestReferrerOnlyExternal 验证：只统计外部来源，站内跳转与空来源被丢弃
func TestReferrerOnlyExternal(t *testing.T) {
	r, db := setupReferrerTest(t)

	// 外部站点：入库
	if code := postReferrer(t, r, "files.example.com", `{"referrer":"https://news.example.org/post/1","path":"/#/files"}`); code != http.StatusOK {
		t.Fatalf("外部来源应返回 200，实际 %d", code)
	}
	// 空来源（直接访问）：丢弃
	if code := postReferrer(t, r, "files.example.com", `{"referrer":"","path":"/#/files"}`); code != http.StatusOK {
		t.Fatalf("空来源应返回 200，实际 %d", code)
	}
	// 站内引用（同域）：丢弃
	if code := postReferrer(t, r, "files.example.com", `{"referrer":"https://files.example.com/#/home","path":"/#/files"}`); code != http.StatusOK {
		t.Fatalf("站内引用应返回 200，实际 %d", code)
	}

	var count int64
	if err := db.Model(&models.ReferrerVisit{}).Count(&count).Error; err != nil {
		t.Fatalf("统计失败: %v", err)
	}
	if count != 1 {
		t.Fatalf("期望仅 1 条外部来源记录，实际 %d", count)
	}

	var row models.ReferrerVisit
	if err := db.First(&row).Error; err != nil {
		t.Fatalf("查询失败: %v", err)
	}
	if row.Host != "news.example.org" || row.Hits != 1 || row.Path != "/files" {
		t.Fatalf("落库字段不符合预期: %+v", row)
	}
}

// TestReferrerDedupeAndStats 验证：同源同 IP 同日累加 hits，统计按站点聚合
func TestReferrerDedupeAndStats(t *testing.T) {
	r, gdb := setupReferrerTest(t)

	body := `{"referrer":"https://news.example.org/post/1","path":"/#/files"}`
	postReferrer(t, r, "files.example.com", body)
	postReferrer(t, r, "files.example.com", body)

	var row models.ReferrerVisit
	if err := gdb.First(&row).Error; err != nil {
		t.Fatalf("查询失败: %v", err)
	}
	if row.Hits != 2 {
		t.Fatalf("同源同 IP 同日应累加为 2 次，实际 %d", row.Hits)
	}

	// 另一来源站点
	postReferrer(t, r, "files.example.com", `{"referrer":"https://blog.example.net/a","path":"/#/hot"}`)

	h := NewHandler(gdb)
	res, err := h.ReferrerStats(time.Time{}, time.Time{}, 20)
	if err != nil {
		t.Fatalf("统计失败: %v", err)
	}
	if res.TotalVisits != 3 || res.TotalHosts != 2 || res.TotalIPs != 1 {
		t.Fatalf("统计口径不符合预期: %+v", res)
	}
	if len(res.Sources) != 2 || res.Sources[0].Host != "news.example.org" || res.Sources[0].Visits != 2 {
		t.Fatalf("来源排序/聚合不符合预期: %+v", res.Sources)
	}
	if len(res.Sources[0].TopPaths) != 1 || res.Sources[0].TopPaths[0] != "/files" {
		t.Fatalf("热门落地路径不符合预期: %+v", res.Sources[0].TopPaths)
	}
}
