package telemetry

import (
	"encoding/json"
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

// setupTelemetryTest 创建埋点测试环境（内存库 + 唯一索引 + 路由）
func setupTelemetryTest(t *testing.T) (*gin.Engine, *gorm.DB) {
	t.Helper()
	gin.SetMode(gin.TestMode)

	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatalf("打开内存数据库失败: %v", err)
	}
	if err := db.AutoMigrate(&models.LiteFallbackEvent{}, &appmeta.AppMeta{}); err != nil {
		t.Fatalf("自动迁移失败: %v", err)
	}
	models.EnsureLiteFallbackEventIndexes(db)

	h := NewHandler(db)
	r := gin.New()
	r.POST("/telemetry/lite-fallback", h.SubmitLiteFallback)
	r.GET("/telemetry/lite-fallback/stats", h.LiteFallbackStatsHandle)
	return r, db
}

func postTelemetry(t *testing.T, r *gin.Engine, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest("POST", "/telemetry/lite-fallback", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

// TestSubmitAndDedupe 验证：合法事件落库、同会话同类事件去重、非法 reason/event 被拒
func TestSubmitAndDedupe(t *testing.T) {
	r, db := setupTelemetryTest(t)

	shown := `{"session_id":"s1","reason":"jank","event":"prompt_shown","confidence":"high","block_count":3,"block_max_ms":2200,"block_total_ms":2600,"detail":"最近 15 秒内 3 次阻塞"}`
	if w := postTelemetry(t, r, shown); w.Code != http.StatusOK {
		t.Fatalf("合法上报应返回 200，实际 %d: %s", w.Code, w.Body.String())
	}
	// 同一会话重复上报同类事件：唯一索引 + OnConflict 应静默丢弃
	if w := postTelemetry(t, r, shown); w.Code != http.StatusOK {
		t.Fatalf("重复上报应返回 200，实际 %d", w.Code)
	}
	// 不同事件类型正常入库
	if w := postTelemetry(t, r, `{"session_id":"s1","reason":"jank","event":"switch_confirmed"}`); w.Code != http.StatusOK {
		t.Fatalf("切换事件应返回 200，实际 %d", w.Code)
	}

	var count int64
	if err := db.Model(&models.LiteFallbackEvent{}).Count(&count).Error; err != nil {
		t.Fatalf("统计失败: %v", err)
	}
	if count != 2 {
		t.Fatalf("期望 2 条记录（重复上报被去重），实际 %d", count)
	}

	var ev models.LiteFallbackEvent
	if err := db.Where("event = ?", models.LiteFallbackEventShown).First(&ev).Error; err != nil {
		t.Fatalf("查询事件失败: %v", err)
	}
	if ev.Kind != "性能" || ev.Confidence != "high" || ev.BlockMaxMs != 2200 {
		t.Fatalf("落库字段不符合预期: %+v", ev)
	}

	// 未知 reason / event 一律拒收
	if w := postTelemetry(t, r, `{"session_id":"s2","reason":"nope","event":"prompt_shown"}`); w.Code != http.StatusBadRequest {
		t.Fatalf("未知 reason 应返回 400，实际 %d", w.Code)
	}
	if w := postTelemetry(t, r, `{"session_id":"s2","reason":"cap","event":"nope"}`); w.Code != http.StatusBadRequest {
		t.Fatalf("未知 event 应返回 400，实际 %d", w.Code)
	}
}

// TestStats 验证统计口径：提示数、接受/暂不、否决率与原因分类
func TestStats(t *testing.T) {
	// 直接建库，跳过 HTTP 层，避免被限流/超时干扰
	_, gdb := setupTelemetryTest(t)
	h := NewHandler(gdb)

	now := time.Now().UTC()
	rows := []models.LiteFallbackEvent{
		{SessionID: "a", Reason: "jank", Kind: "性能", Event: models.LiteFallbackEventShown, Confidence: "medium", CreatedAt: now},
		{SessionID: "a", Reason: "jank", Kind: "性能", Event: models.LiteFallbackEventDismissed, Confidence: "medium", CreatedAt: now},
		{SessionID: "b", Reason: "jank", Kind: "性能", Event: models.LiteFallbackEventShown, Confidence: "high", CreatedAt: now},
		{SessionID: "b", Reason: "jank", Kind: "性能", Event: models.LiteFallbackEventSwitch, Confidence: "high", CreatedAt: now},
		{SessionID: "c", Reason: "cap", Kind: "浏览器兼容", Event: models.LiteFallbackEventShown, CreatedAt: now},
		{SessionID: "c", Reason: "cap", Kind: "浏览器兼容", Event: models.LiteFallbackEventAutoJump, CreatedAt: now},
		{SessionID: "d", Reason: "asset", Kind: "资源加载", Event: models.LiteFallbackEventShown, CreatedAt: now},
		{SessionID: "d", Reason: "asset", Kind: "资源加载", Event: models.LiteFallbackEventStay, CreatedAt: now},
	}
	if err := gdb.Create(&rows).Error; err != nil {
		t.Fatalf("写入测试数据失败: %v", err)
	}

	res, err := h.LiteFallbackStats(time.Time{}, time.Time{})
	if err != nil {
		t.Fatalf("统计失败: %v", err)
	}
	if res.Total != 8 || res.Sessions != 4 {
		t.Fatalf("总数/会话数不符合预期: total=%d sessions=%d", res.Total, res.Sessions)
	}
	if res.Shown != 4 || res.SwitchConfirmed != 1 || res.Dismissed != 2 || res.AutoJump != 1 {
		t.Fatalf("事件分布不符合预期: %+v", res)
	}
	// 否决率 = 2 / (1 + 2) ≈ 0.667
	if res.RejectRate < 0.66 || res.RejectRate > 0.67 {
		t.Fatalf("整体否决率不符合预期: %v", res.RejectRate)
	}
	if len(res.ByReason) != 3 || res.ByReason[0].Reason != "jank" {
		t.Fatalf("按原因聚合不符合预期: %+v", res.ByReason)
	}
	if res.ByReason[0].Kind != "性能" || res.ByReason[0].RejectRate < 0.49 || res.ByReason[0].RejectRate > 0.51 {
		t.Fatalf("jank 聚合不符合预期: %+v", res.ByReason[0])
	}
	if len(res.ByConfidence) != 2 || res.ByConfidence[0].Confidence != "high" {
		t.Fatalf("置信度分布不符合预期: %+v", res.ByConfidence)
	}

	// 时间范围过滤：只查未来区间应全为 0
	future := now.Add(time.Hour)
	res2, err := h.LiteFallbackStats(future, time.Time{})
	if err != nil {
		t.Fatalf("范围统计失败: %v", err)
	}
	if res2.Total != 0 || res2.RejectRate != 0 {
		b, _ := json.Marshal(res2)
		t.Fatalf("未来区间应无数据，实际 %s", string(b))
	}
}
