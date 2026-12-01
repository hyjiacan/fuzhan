package telemetry

import (
	"crypto/sha1"
	"encoding/hex"
	"net/http"
	"strings"
	"time"

	"fuzhan/internal/models"
	"fuzhan/internal/utils"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// liteReasonKinds 降级原因 → 分类。与 ui/index.html 的 REASONS、
// ui/src/utils/compat.js 的 LITE_REASONS、server/internal/lite/compatReasons 保持一致；
// 未知 reason 一律拒收，避免前端版本不一致时把脏数据写进统计。
var liteReasonKinds = map[string]string{
	"cap":      "浏览器兼容",
	"nomodule": "浏览器兼容",
	"ua":       "浏览器兼容",
	"runtime":  "浏览器兼容",
	"asset":    "资源加载",
	"chunk":    "资源加载",
	"timeout":  "性能",
	"jank":     "性能",
}

// liteEvents 允许上报的事件类型白名单
var liteEvents = map[string]bool{
	models.LiteFallbackEventShown:     true,
	models.LiteFallbackEventAutoJump:  true,
	models.LiteFallbackEventSwitch:    true,
	models.LiteFallbackEventDismissed: true,
	models.LiteFallbackEventStay:      true,
	models.LiteFallbackEventRetry:     true,
	models.LiteFallbackEventPref:      true,
}

// 单次埋点允许的取值上限（防止异常客户端写入离谱数值）
const (
	maxSessionLen = 64
	maxDetailLen  = 512
	maxUALen      = 512
	maxBlockCount = 10000
	maxBlockMs    = 600000
)

// Handler 客户端埋点处理器
type Handler struct {
	db *gorm.DB
}

// NewHandler 创建客户端埋点处理器
func NewHandler(db *gorm.DB) *Handler {
	return &Handler{db: db}
}

// liteFallbackPayload 埋点上报体（字段名与前端 snake_case 一致）
type liteFallbackPayload struct {
	SessionID    string `json:"session_id"`
	Reason       string `json:"reason"`
	Event        string `json:"event"`
	Confidence   string `json:"confidence"`
	BlockCount   int    `json:"block_count"`
	BlockMaxMs   int    `json:"block_max_ms"`
	BlockTotalMs int    `json:"block_total_ms"`
	Detail       string `json:"detail"`
	AutoJump     bool   `json:"auto_jump"`
	Pref         string `json:"pref"`
}

// SubmitLiteFallback POST /api/v1/web/telemetry/lite-fallback
// 记录一次降级/卡顿提示相关事件。匿名可提交（降级多发生在登录之前），
// 只做写入，不返回业务数据；重复上报由唯一索引 + OnConflict DoNothing 静默丢弃。
func (h *Handler) SubmitLiteFallback(c *gin.Context) {
	var p liteFallbackPayload
	if err := c.ShouldBindJSON(&p); err != nil {
		utils.HandleBadRequest(c, "无效的埋点数据", nil)
		return
	}
	kind, ok := liteReasonKinds[strings.TrimSpace(p.Reason)]
	if !ok || !liteEvents[strings.TrimSpace(p.Event)] {
		utils.HandleBadRequest(c, "未知的埋点原因或事件", nil)
		return
	}
	if h.db == nil {
		utils.HandleSuccess(c, http.StatusOK, "", nil)
		return
	}

	ip := utils.GetClientIP(c)
	ua := truncate(c.Request.UserAgent(), maxUALen)
	sid := truncate(strings.TrimSpace(p.SessionID), maxSessionLen)
	if sid == "" {
		// 前端未提供会话标识（例如极旧浏览器）时，用 IP+UA 摘要兜底，
		// 保证同一环境重复上报仍能被去重，而不是每条都入库。
		sid = fallbackSessionID(ip, ua)
	}

	ev := &models.LiteFallbackEvent{
		SessionID:    sid,
		Reason:       strings.TrimSpace(p.Reason),
		Kind:         kind,
		Event:        strings.TrimSpace(p.Event),
		Confidence:   normalizeConfidence(p.Confidence),
		BlockCount:   clampInt(p.BlockCount, 0, maxBlockCount),
		BlockMaxMs:   clampInt(p.BlockMaxMs, 0, maxBlockMs),
		BlockTotalMs: clampInt(p.BlockTotalMs, 0, maxBlockMs),
		Detail:       truncate(strings.TrimSpace(p.Detail), maxDetailLen),
		AutoJump:     p.AutoJump,
		Pref:         normalizePref(p.Pref),
		ClientIP:     ip,
		UserAgent:    ua,
	}
	if err := h.db.Clauses(clause.OnConflict{DoNothing: true}).Create(ev).Error; err != nil {
		// 埋点失败不影响用户，只记日志（高频重复上报也会走到这里）
		utils.Warn("写入客户端降级埋点失败", utils.Err(err))
	}
	utils.HandleSuccess(c, http.StatusOK, "", nil)
}

// liteFallbackReasonStat 按原因聚合的埋点统计
type liteFallbackReasonStat struct {
	Reason          string  `json:"reason"`
	Kind            string  `json:"kind"`
	Shown           int64   `json:"shown"`            // 提示展示次数（会话数）
	SwitchConfirmed int64   `json:"switch_confirmed"` // 用户手动确认切换
	Dismissed       int64   `json:"dismissed"`        // 用户选择暂不 / 留在完整版
	AutoJump        int64   `json:"auto_jump"`        // 按偏好自动跳转
	Total           int64   `json:"total"`            // 该原因的事件总数
	RejectRate      float64 `json:"reject_rate"`      // 用户否决率，见 LiteFallbackStats 注释
}

// liteFallbackConfidenceStat 卡顿判定置信度分布
type liteFallbackConfidenceStat struct {
	Confidence      string `json:"confidence"`
	Shown           int64  `json:"shown"`
	SwitchConfirmed int64  `json:"switch_confirmed"`
	Dismissed       int64  `json:"dismissed"`
}

// LiteFallbackStats 客户端降级埋点总览。
// RejectRate = dismissed / (switch_confirmed + dismissed)，只在用户真正做出选择的样本上计算，
// 是「误报率」的近似值：用户否决提示，说明其感知不到问题或不愿降级。
// 注意自动跳转（auto_jump）不参与该比率：用户此前已勾选「下次自动跳转」，没有本次决策。
type LiteFallbackStats struct {
	Total           int64                        `json:"total"`
	Sessions        int64                        `json:"sessions"`
	Shown           int64                        `json:"shown"`
	SwitchConfirmed int64                        `json:"switch_confirmed"`
	Dismissed       int64                        `json:"dismissed"`
	AutoJump        int64                        `json:"auto_jump"`
	RejectRate      float64                      `json:"reject_rate"`
	ByReason        []liteFallbackReasonStat     `json:"by_reason"`
	ByConfidence    []liteFallbackConfidenceStat `json:"by_confidence"`
}

// liteFallbackGroupRow 分组查询的中间结果
type liteFallbackGroupRow struct {
	Reason string
	Event  string
	Cnt    int64
}

// LiteFallbackStatsHandle GET /api/v1/web/admin/telemetry/lite-fallback?from=&to=
func (h *Handler) LiteFallbackStatsHandle(c *gin.Context) {
	from, to := parseRange(c)
	res, err := h.LiteFallbackStats(from, to)
	if err != nil {
		utils.Warn("客户端降级埋点统计查询失败", utils.Err(err))
		utils.HandleInternalServerError(c, "获取客户端降级统计失败")
		return
	}
	utils.HandleSuccess(c, http.StatusOK, "", res)
}

// LiteFallbackStats 聚合指定时间段内的埋点数据（from/to 为零值时统计全量）。
func (h *Handler) LiteFallbackStats(from, to time.Time) (*LiteFallbackStats, error) {
	res := &LiteFallbackStats{ByReason: []liteFallbackReasonStat{}, ByConfidence: []liteFallbackConfidenceStat{}}
	if h.db == nil {
		return res, nil
	}

	base := func() *gorm.DB {
		q := h.db.Model(&models.LiteFallbackEvent{})
		if !from.IsZero() {
			q = q.Where("created_at >= ?", from)
		}
		if !to.IsZero() {
			q = q.Where("created_at <= ?", to)
		}
		return q
	}

	if err := base().Count(&res.Total).Error; err != nil {
		return nil, err
	}
	if err := base().Distinct("session_id").Count(&res.Sessions).Error; err != nil {
		return nil, err
	}

	var rows []liteFallbackGroupRow
	if err := base().Select("reason, event, COUNT(*) AS cnt").
		Group("reason, event").Scan(&rows).Error; err != nil {
		return nil, err
	}

	byReason := map[string]*liteFallbackReasonStat{}
	for _, r := range rows {
		st := byReason[r.Reason]
		if st == nil {
			st = &liteFallbackReasonStat{Reason: r.Reason, Kind: liteReasonKinds[r.Reason]}
			byReason[r.Reason] = st
		}
		st.Total += r.Cnt
		switch r.Event {
		case models.LiteFallbackEventShown:
			st.Shown += r.Cnt
			res.Shown += r.Cnt
		case models.LiteFallbackEventSwitch:
			st.SwitchConfirmed += r.Cnt
			res.SwitchConfirmed += r.Cnt
		case models.LiteFallbackEventDismissed, models.LiteFallbackEventStay:
			st.Dismissed += r.Cnt
			res.Dismissed += r.Cnt
		case models.LiteFallbackEventAutoJump:
			st.AutoJump += r.Cnt
			res.AutoJump += r.Cnt
		}
	}
	for _, st := range byReason {
		st.RejectRate = rejectRate(st.Dismissed, st.SwitchConfirmed)
		res.ByReason = append(res.ByReason, *st)
	}
	// 按事件总数倒序，便于直接看出主要降级原因
	sortReasonStats(res.ByReason)
	res.RejectRate = rejectRate(res.Dismissed, res.SwitchConfirmed)

	var confRows []struct {
		Confidence string
		Event      string
		Cnt        int64
	}
	if err := base().Where("confidence <> ''").Select("confidence, event, COUNT(*) AS cnt").
		Group("confidence, event").Scan(&confRows).Error; err != nil {
		return nil, err
	}
	byConfidence := map[string]*liteFallbackConfidenceStat{}
	for _, r := range confRows {
		st := byConfidence[r.Confidence]
		if st == nil {
			st = &liteFallbackConfidenceStat{Confidence: r.Confidence}
			byConfidence[r.Confidence] = st
		}
		switch r.Event {
		case models.LiteFallbackEventShown:
			st.Shown += r.Cnt
		case models.LiteFallbackEventSwitch:
			st.SwitchConfirmed += r.Cnt
		case models.LiteFallbackEventDismissed, models.LiteFallbackEventStay:
			st.Dismissed += r.Cnt
		}
	}
	for _, conf := range []string{"high", "medium"} {
		if st := byConfidence[conf]; st != nil {
			res.ByConfidence = append(res.ByConfidence, *st)
		}
	}
	return res, nil
}

// rejectRate 计算用户否决率；样本不足时返回 0。
func rejectRate(dismissed, switched int64) float64 {
	denom := dismissed + switched
	if denom == 0 {
		return 0
	}
	return float64(dismissed) / float64(denom)
}

// sortReasonStats 按事件总数倒序排列（数量相同时按原因名升序，保证输出稳定）
func sortReasonStats(list []liteFallbackReasonStat) {
	for i := 1; i < len(list); i++ {
		for j := i; j > 0; j-- {
			if list[j].Total > list[j-1].Total || (list[j].Total == list[j-1].Total && list[j].Reason < list[j-1].Reason) {
				list[j], list[j-1] = list[j-1], list[j]
				continue
			}
			break
		}
	}
}

// parseRange 解析 from/to 查询参数（RFC3339），缺省为零值表示不限
func parseRange(c *gin.Context) (time.Time, time.Time) {
	var from, to time.Time
	if v := c.Query("from"); v != "" {
		if t, err := time.Parse(time.RFC3339, v); err == nil {
			from = t
		}
	}
	if v := c.Query("to"); v != "" {
		if t, err := time.Parse(time.RFC3339, v); err == nil {
			to = t
		}
	}
	return from, to
}

// normalizeConfidence 只接受卡顿判定的两档置信度
func normalizeConfidence(v string) string {
	switch strings.TrimSpace(v) {
	case "high", "medium":
		return strings.TrimSpace(v)
	default:
		return ""
	}
}

// normalizePref 只接受自动跳转偏好的两种取值
func normalizePref(v string) string {
	switch strings.TrimSpace(v) {
	case "yes", "no":
		return strings.TrimSpace(v)
	default:
		return ""
	}
}

// clampInt 把数值限制在 [min, max] 区间
func clampInt(v, min, max int) int {
	if v < min {
		return min
	}
	if v > max {
		return max
	}
	return v
}

// truncate 按字符数截断（与数据库 size 定义保持一致）
func truncate(s string, max int) string {
	if len(s) <= max {
		return s
	}
	// 按字节截断后可能产生非法 UTF-8，这里回退到合法边界
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max])
}

// fallbackSessionID 前端未提供会话标识时，用 IP+UA 摘要生成稳定会话标识
func fallbackSessionID(ip, ua string) string {
	sum := sha1.Sum([]byte(ip + "|" + ua))
	return "h" + hex.EncodeToString(sum[:8])
}
