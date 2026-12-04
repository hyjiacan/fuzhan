package middleware

import (
	"net/http"
	"strconv"
	"strings"
	"time"

	"fuzhan/internal/constants"
	"fuzhan/internal/logchannel"
	"fuzhan/internal/online"
	"fuzhan/internal/security"
	"fuzhan/internal/utils"
	"github.com/gin-gonic/gin"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"go.uber.org/zap"
)

// nonActivityRoutes 前端定时轮询/状态类请求的「方法 + 路由模板」精确集合。
// 这类请求不是用户主动操作，不计入在线 IP 活跃度；使用路由模板而非真实路径，
// 避免用户可控路径（如 /webdav/public/tasks）被构造为轮询请求。
// resource/snapshot 在 SSE 不可用（无 token / 连续失败）时被前端降级按采样间隔轮询，
// 与 stream 同属自动拉取；手动「刷新」会同时请求 resource/history，用户主动操作仍会计入活跃度。
var nonActivityRoutes = map[string]struct{}{
	"GET /api/v1/web/admin/index/scan/status":              {},
	"GET /api/v1/web/admin/index/scan/progress":            {},
	"GET /api/v1/web/files/scan/status":                    {},
	"GET /api/v1/web/admin/online-ips":                     {},
	"GET /api/v1/web/monitor/recent":                       {},
	"GET /api/v1/web/admin/resource/stream":                {},
	"GET /api/v1/web/admin/resource/snapshot":              {},
	"GET /api/v1/web/admin/security/events/unread-summary": {},
	"GET /api/v1/web/messages/unread-count":                {},
}

// isNonActivityRequest 判断是否为自动轮询/状态类请求。
// 这类请求由前端定时轮询发起、并非用户主动操作，不应影响客户端 IP 的
// “在线”判定与请求计数（否则后台轮询会让 IP 永远在线）。
func isNonActivityRequest(method, fullPath string) bool {
	if method != http.MethodGet || fullPath == "" {
		return false
	}
	_, ok := nonActivityRoutes[method+" "+fullPath]
	return ok
}

// isStaticAssetRequest 判断请求是否命中前端静态资源（SPA 构建产物与 OpenAPI
// 文档资源）或 favicon.ico。这类资源由浏览器高频加载，记录进 access.log 会
// 让访问日志快速膨胀且无排查价值，因此跳过落盘。
func isStaticAssetRequest(path string) bool {
	switch {
	case strings.HasPrefix(path, "/assets/"),
		strings.HasPrefix(path, "/scalar/assets/"),
		path == "/favicon.ico":
		return true
	}
	return false
}

// MonitoringMiddleware 监控中间件
func MonitoringMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		// CORS 预检：浏览器自动发起的 OPTIONS 不命中任何业务路由（c.FullPath() 为空），
		// 由 CORSMiddleware 直接应答 204。若继续走收尾会被判为未匹配路由，写入 api.log
		// 并污染在线渠道与 Prometheus 标签，因此整条链路跳过（不计数、不记录在线、不落日志）。
		// WebDAV 的 OPTIONS 是真实 DAV 方法、有已注册路由，仍按正常渠道记录。
		if c.Request.Method == http.MethodOptions && c.FullPath() == "" {
			c.Next()
			return
		}
		start := utils.Now()
		clientIP := utils.GetClientIP(c)
		path := c.Request.URL.Path
		// 渠道解析：结合路由模板识别未匹配路由，静态资源等返回空字符串。
		// c.FullPath() 在 c.Next() 之前对已注册路由已可用，未注册路由返回空。
		kind := logchannel.ResolveRoute(path, c.FullPath())
		// 高频/DDoS 防护：检测器启用时按 IP 计数，超阈值（含冷却期内持续超限）返回 true 即限流，
		// 对触发 IP 直接下发 429 并终止后续处理（未启用时零开销放行）。
		// 未登录与已登录请求按两套阈值分别计数：登录态由凭证验签惰性判定（本中间件先于 LoginGate），
		// 仅在检测器启用时才做验签。静态资源由浏览器高频加载、不属于业务请求，
		// 不计入计数也不做验签，避免为 /assets 承担无意义的 JWT 解析开销。
		if !isStaticAssetRequest(path) && security.DDoSObserve(clientIP, func() (string, bool) {
			return CredentialIdentity(c)
		}) {
			c.AbortWithStatusJSON(http.StatusTooManyRequests, gin.H{
				"success": false,
				"code":    utils.CodeBadRequest,
				"message": "请求过于频繁，已被限流拦截",
			})
			return
		}

		// 记录客户端访问（与登录无关），用于管理端"在线IP"统计。
		// 渠道由 logchannel 统一判定：WebDAV 正式端点与顶层别名同属 webdav，MCP/CLI 各有独立渠道。
		// 页面导航（SPA fallback）与未匹配页面同样来自浏览器，归入 web，避免直接刷新页面时消失于在线统计；
		// 静态资源保持空渠道（仅计数、不归渠道）。
		// 状态/轮询类请求（按方法 + 路由模板精确匹配）不计入，避免后台轮询将客户端 IP 误判为持续在线。
		onlineKind := kind
		if onlineKind == "" && !isStaticAssetRequest(path) {
			onlineKind = constants.ChannelWeb
		}
		if !isNonActivityRequest(c.Request.Method, c.FullPath()) {
			online.Default.Record(clientIP, c.Request.UserAgent(), onlineKind, utils.Now())
		}

		utils.AppMetrics.HTTPInFlightRequests.Inc()
		defer utils.AppMetrics.HTTPInFlightRequests.Dec()

		// 活动日志采集：web / mcp 渠道在 c.Next() 前捕获请求数据并包装响应写入器，
		// 以便请求结束后记录"做了什么/请求数据/异常"，而非只有一条访问记录。
		// 响应到前端的具体数据不写入日志，避免敏感业务数据落盘。
		// 仅当活动日志确实会写入时才采集（access_log 关闭且 app 日志级别高于 info 时整体跳过），
		// 避免为不会落盘的日志付出读 body / 脱敏的开销；脱敏策略本身不随级别变化。
		var activity *apiActivity
		var capture *bodyCaptureWriter
		if (kind == constants.ChannelWeb || kind == constants.ChannelMCP) && utils.ActivityLogEnabled() {
			activity, capture = startAPIActivity(c)
		}

		c.Next()

		duration := time.Since(start)
		status := strconv.Itoa(c.Writer.Status())
		method := c.Request.Method
		route := c.FullPath()

		// 指标标签：未匹配路由使用固定哨兵，避免真实路径造成标签基数爆炸。
		metricEndpoint := route
		if metricEndpoint == "" {
			metricEndpoint = "<unmatched>"
		}

		// 收尾判定：Resolve 未覆盖但已注册的页面（如 /scalar.html）与 SPA fallback 的页面请求
		// 仍属浏览器 web 渠道，按入口动作名写入 access.log；静态资源保持空渠道、不写日志。
		// 未匹配路由（route 为空且路径命中 API/页面前缀）已由 ResolveRoute 提前判定。
		if kind == "" && !isStaticAssetRequest(path) {
			kind = constants.ChannelWeb
		}

		utils.AppMetrics.HTTPRequestTotal.WithLabelValues(method, metricEndpoint, status).Inc()
		utils.AppMetrics.HTTPDuration.WithLabelValues(method, metricEndpoint).Observe(duration.Seconds())
		utils.AppMetrics.HTTPResponseSize.WithLabelValues(method, metricEndpoint).Observe(float64(c.Writer.Size()))

		// 记录访问日志：按调用渠道分流到独立文件，便于分别跟踪与分析。
		// route 恒为路由模板（未匹配为空串），path 恒为真实路径，语义固定不再互相污染。
		fields := []zap.Field{
			utils.String("method", method),
			utils.String("path", path),
			utils.String("route", route),
			utils.Int("status", c.Writer.Status()),
			utils.Duration("duration", duration),
			utils.String("client_ip", clientIP),
			utils.String("user_agent", c.Request.UserAgent()),
		}
		// channel 渠道标识；静态资源等未归属渠道的请求为空串时不写入。
		if kind != "" {
			fields = append(fields, utils.String("channel", kind))
		}
		// request_id 与 app.log 关联，便于跨文件串联同一次请求。
		if rid, ok := c.Get(string(constants.ContextKeyRequestID)); ok {
			if s, ok := rid.(string); ok && s != "" {
				fields = append(fields, utils.String("request_id", s))
			}
		}
		fields = append(fields, userIdentityFields(c)...)
		// 凭证类型：静态资源不落日志，无需承担验签开销。
		if !isStaticAssetRequest(path) {
			fields = append(fields, authFields(c)...)
		}

		switch kind {
		case constants.ChannelWebDAV:
			utils.WebDAVAccess("WebDAV请求", fields...)
		case constants.ChannelOpenAPI:
			fields = append(fields, utils.String("action", method+" "+route))
			utils.OpenAPIAccess("开放API操作", fields...)
		case constants.ChannelMCP:
			// 补充操作详情：做了什么（action）、请求数据、异常消息。
			// 未开启活动日志采集时 activity 为 nil，跳过请求数据/异常字段。
			// 不记录响应到前端的具体数据（result），避免业务数据落盘。
			fields = append(fields, utils.String("action", method+" "+route))
			if activity != nil {
				activity.finish(capture)
				fields = append(fields, utils.String("request", activity.request))
				if activity.errMsg != "" {
					fields = append(fields, utils.String("error", activity.errMsg))
				}
			}
			utils.MCPAccess("MCP操作", fields...)
		case constants.ChannelCLI:
			utils.CLIAccess("CLI操作", fields...)
		case constants.ChannelUnmatched:
			fields = append(fields, utils.Bool("unmatched", true))
			if strings.HasPrefix(path, constants.APIPathPrefix) {
				utils.APIAccess("未匹配路由", fields...)
			} else {
				utils.Access("未匹配路由", fields...)
			}
		default: // web：API 走 api.log，页面入口走 access.log，同属 web 渠道
			// 静态资源 / favicon 不写入 access.log，避免其高频加载导致日志膨胀。
			if isStaticAssetRequest(path) {
				return
			}
			if strings.HasPrefix(path, constants.APIPathPrefix) {
				// 补充操作详情：做了什么（action）、请求数据、异常消息。
				// 未开启活动日志采集时 activity 为 nil，跳过请求数据/异常字段。
				// 不记录响应到前端的具体数据（result），避免业务数据落盘。
				fields = append(fields, utils.String("action", method+" "+route))
				if activity != nil {
					activity.finish(capture)
					fields = append(fields, utils.String("request", activity.request))
					if activity.errMsg != "" {
						fields = append(fields, utils.String("error", activity.errMsg))
					}
				}
				// Web 界面请求按具体业务操作命名（如「创建用户」「下载文件」）；
				// 未登记的路由回退到「未登记操作」并附加 unmapped=true，便于检索统计。
				label, unmapped := webActionLabel(method, route)
				if unmapped {
					fields = append(fields, utils.Bool("unmapped", true))
				}
				utils.APIAccess(label, fields...)
			} else {
				utils.Access(webEntryActionLabel(method, route), fields...)
			}
		}
	}
}

// userIdentityFields 提取已认证用户身份，便于按用户定位 API 调用。
func userIdentityFields(c *gin.Context) []zap.Field {
	fields := make([]zap.Field, 0, 2)
	if uid := utils.UserIDForLog(c); uid != "" {
		fields = append(fields, utils.String("user_id", uid))
	}
	if uname, ok := c.Get(string(constants.ContextKeyUsername)); ok {
		if s, ok := uname.(string); ok && s != "" {
			fields = append(fields, utils.String("username", s))
		}
	}
	return fields
}

// authFields 提取调用方凭证类型（jwt / api_key / anonymous），
// 便于区分同一路径下的不同调用方式；存在 API Key 时一并记录其 ID。
// 本中间件先于登录闸门，CredentialIdentity 只做签名校验，开销可控；
// 调用方仅在非静态资源请求时计算。
func authFields(c *gin.Context) []zap.Field {
	fields := make([]zap.Field, 0, 2)
	// "apiKeyID" 与 openapi 包共享的上下文键（不能 import openapi，否则循环引用）。
	if v, ok := c.Get("apiKeyID"); ok {
		if keyID, ok := v.(string); ok && keyID != "" {
			fields = append(fields, utils.String("api_key_id", keyID))
			fields = append(fields, utils.String("auth_kind", "api_key"))
			return fields
		}
	}
	if _, ok := CredentialIdentity(c); ok {
		fields = append(fields, utils.String("auth_kind", "jwt"))
		return fields
	}
	fields = append(fields, utils.String("auth_kind", "anonymous"))
	return fields
}

// PrometheusHandler Prometheus指标处理器
func PrometheusHandler() gin.HandlerFunc {
	h := promhttp.Handler()
	return func(c *gin.Context) {
		h.ServeHTTP(c.Writer, c.Request)
	}
}
