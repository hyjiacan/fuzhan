package telemetry

import (
	"net"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"fuzhan/internal/models"
	"fuzhan/internal/utils"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// 引流埋点的取值上限（防止异常客户端写入超长内容）
const (
	maxReferrerHostLen = 255
	maxReferrerPathLen = 512
)

// referrerPayload 引流上报体
type referrerPayload struct {
	Referrer string `json:"referrer"`
	Path     string `json:"path"`
}

// SubmitReferrer POST /api/v1/web/telemetry/referrer
// 记录一次「从外部站点跳转进入本系统」的页面访问。
// 匿名可提交（引流多发生在登录之前），只做写入不返回业务数据。
// 只接受外部来源：referrer 为空、解析失败或 host 等于本站 host 时直接忽略，
// 保证统计口径是「外部系统引流」而不是站内跳转/直接访问。
func (h *Handler) SubmitReferrer(c *gin.Context) {
	var p referrerPayload
	if err := c.ShouldBindJSON(&p); err != nil {
		utils.HandleBadRequest(c, "无效的埋点数据", nil)
		return
	}

	host := referrerHost(p.Referrer)
	if host == "" || h.db == nil {
		// 非外部来源或数据库不可用：静默成功，不写入也不报错
		utils.HandleSuccess(c, http.StatusOK, "", nil)
		return
	}
	if sameHost(host, c.Request.Host) {
		// 站内跳转不计入外部引流
		utils.HandleSuccess(c, http.StatusOK, "", nil)
		return
	}

	ip := utils.GetClientIP(c)
	if ip == "" {
		utils.HandleSuccess(c, http.StatusOK, "", nil)
		return
	}

	row := &models.ReferrerVisit{
		VisitDate: time.Now().UTC().Format("2006-01-02"),
		Host:      truncate(host, maxReferrerHostLen),
		IP:        truncate(ip, 45),
		Path:      truncate(normalizePath(p.Path), maxReferrerPathLen),
		Hits:      1,
	}
	// 命中唯一索引 (visit_date, host, ip) 时累加访问次数并刷新落地路径
	err := h.db.Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "visit_date"}, {Name: "host"}, {Name: "ip"}},
		DoUpdates: clause.Assignments(map[string]interface{}{
			"hits":       gorm.Expr("hits + 1"),
			"path":       row.Path,
			"updated_at": time.Now().UTC(),
		}),
	}).Create(row).Error
	if err != nil {
		// 埋点失败不影响用户，只记日志
		utils.Warn("写入外部引流埋点失败", utils.Err(err))
	}
	utils.HandleSuccess(c, http.StatusOK, "", nil)
}

// ReferrerSourceStat 单个外部来源站点的聚合结果
type ReferrerSourceStat struct {
	Host      string   `json:"host"`       // 来源站点域名
	Visits    int64    `json:"visits"`     // 访问次数（hits 累加）
	UniqueIPs int64    `json:"unique_ips"` // 独立 IP 数
	TopPaths  []string `json:"top_paths"`  // 热门落地路径（最多 5 条）
}

// ReferrerStats 外部引流来源总览
type ReferrerStats struct {
	TotalVisits int64                `json:"total_visits"` // 外部引流访问总次数
	TotalHosts  int64                `json:"total_hosts"`  // 外部来源站点数
	TotalIPs    int64                `json:"total_ips"`    // 外部引流独立 IP 总数
	Sources     []ReferrerSourceStat `json:"sources"`      // 按访问次数倒序的来源列表
}

// ReferrerStatsHandle GET /api/v1/web/admin/telemetry/referrers?from=&to=&limit=
func (h *Handler) ReferrerStatsHandle(c *gin.Context) {
	from, to := parseRange(c)
	limit := parseReferrerLimit(c)
	res, err := h.ReferrerStats(from, to, limit)
	if err != nil {
		utils.Warn("外部引流来源统计查询失败", utils.Err(err))
		utils.HandleInternalServerError(c, "获取外部引流统计失败")
		return
	}
	utils.HandleSuccess(c, http.StatusOK, "", res)
}

// ReferrerStats 聚合指定时间段内的外部引流数据（from/to 为零值时统计全量）。
// limit 限制返回的来源站点数量（<=0 时默认 20）。
func (h *Handler) ReferrerStats(from, to time.Time, limit int) (*ReferrerStats, error) {
	res := &ReferrerStats{Sources: []ReferrerSourceStat{}}
	if h.db == nil {
		return res, nil
	}
	if limit <= 0 {
		limit = 20
	}

	// 日期为字符串 YYYY-MM-DD，时间范围按 UTC 日期裁剪
	base := func() *gorm.DB {
		q := h.db.Model(&models.ReferrerVisit{})
		if !from.IsZero() {
			q = q.Where("visit_date >= ?", from.UTC().Format("2006-01-02"))
		}
		if !to.IsZero() {
			q = q.Where("visit_date <= ?", to.UTC().Format("2006-01-02"))
		}
		return q
	}

	var aggRows []struct {
		Host   string
		Visits int64
		IPs    int64
	}
	if err := base().Select("host, SUM(hits) AS visits, COUNT(DISTINCT ip) AS ips").
		Group("host").Order("visits DESC").Scan(&aggRows).Error; err != nil {
		return nil, err
	}

	// 全量独立 IP（跨来源去重）：不同站点可能来自同一 IP
	var totalIPs int64
	if err := base().Distinct("ip").Count(&totalIPs).Error; err != nil {
		return nil, err
	}

	// 各来源热门落地路径：一次性取出 (host, path) 计数，再在内存分配
	var pathRows []struct {
		Host string
		Path string
		Cnt  int64
	}
	if err := base().Where("path <> ''").Select("host, path, SUM(hits) AS cnt").
		Group("host, path").Scan(&pathRows).Error; err != nil {
		return nil, err
	}
	pathCounters := map[string]map[string]int64{}
	for _, r := range pathRows {
		m := pathCounters[r.Host]
		if m == nil {
			m = map[string]int64{}
			pathCounters[r.Host] = m
		}
		m[r.Path] += r.Cnt
	}

	for _, r := range aggRows {
		st := ReferrerSourceStat{Host: r.Host, Visits: r.Visits, UniqueIPs: r.IPs, TopPaths: []string{}}
		st.TopPaths = topPaths(pathCounters[r.Host], 5)
		res.Sources = append(res.Sources, st)
		res.TotalVisits += r.Visits
	}
	res.TotalHosts = int64(len(res.Sources))
	res.TotalIPs = totalIPs
	if len(res.Sources) > limit {
		res.Sources = res.Sources[:limit]
	}
	return res, nil
}

// referrerHost 从 referrer URL 中解析小写 host（去除端口）；无法解析时返回空串。
func referrerHost(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return ""
	}
	return normalizeHost(u.Host)
}

// normalizeHost 归一化 host：转小写并去掉端口；IP 字面量也一并处理。
func normalizeHost(h string) string {
	h = strings.ToLower(strings.TrimSpace(h))
	if h == "" {
		return ""
	}
	if host, _, err := net.SplitHostPort(h); err == nil {
		h = host
	}
	// IPv6 字面量可能带方括号
	return strings.Trim(h, "[]")
}

// sameHost 判断来源 host 与请求 Host 是否同源（去端口后小写比较）
func sameHost(referrerHost, requestHost string) bool {
	a := normalizeHost(referrerHost)
	b := normalizeHost(requestHost)
	return a != "" && a == b
}

// normalizePath 归一化落地路径：只保留站内路径，去掉查询串与哈希。
// 兼容 hash 路由的两种写法："/#/files"（站点根路径 + hash）与 "/files"（已提取的站内路径）。
func normalizePath(p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return ""
	}
	if i := strings.Index(p, "#/"); i >= 0 {
		// SPA hash 路由：取 # 之后的站内路径
		rest := p[i+1:]
		if j := strings.Index(rest, "?"); j >= 0 {
			rest = rest[:j]
		}
		return rest
	}
	if u, err := url.Parse(p); err == nil && u.Path != "" {
		return u.Path
	}
	if i := strings.IndexAny(p, "?#"); i >= 0 {
		return p[:i]
	}
	return p
}

// topPaths 从路径计数中取访问量前 n 的路径
func topPaths(counter map[string]int64, n int) []string {
	if len(counter) == 0 {
		return []string{}
	}
	type kv struct {
		path string
		cnt  int64
	}
	list := make([]kv, 0, len(counter))
	for p, c := range counter {
		list = append(list, kv{p, c})
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].cnt == list[j].cnt {
			return list[i].path < list[j].path
		}
		return list[i].cnt > list[j].cnt
	})
	if len(list) > n {
		list = list[:n]
	}
	out := make([]string, 0, len(list))
	for _, it := range list {
		out = append(out, it.path)
	}
	return out
}

// parseReferrerLimit 解析 limit 查询参数（默认 20，上限 200）
func parseReferrerLimit(c *gin.Context) int {
	limit := 20
	if v := c.Query("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			limit = n
		}
	}
	if limit > 200 {
		limit = 200
	}
	return limit
}
