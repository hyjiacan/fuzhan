package middleware

import (
	"net/http"
	"strconv"
	"strings"
	"time"

	"fuzhan/internal/constants"
	"fuzhan/internal/models"
	"fuzhan/internal/online"
	"fuzhan/internal/security"
	"fuzhan/internal/utils"
	"fuzhan/pkg/response"
	"github.com/gin-gonic/gin"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"go.uber.org/zap"
)

// isNonActivityRequest 判断是否为自动轮询/状态类请求。
// 这类请求由前端定时轮询发起、并非用户主动操作，不应影响客户端 IP 的
// “在线”判定与请求计数（否则后台轮询会让 IP 永远在线）。
func isNonActivityRequest(method, path string) bool {
	if method != http.MethodGet {
		return false
	}
	switch {
	case strings.HasSuffix(path, "/scan/status"),
		strings.HasSuffix(path, "/scan/progress"),
		strings.HasSuffix(path, "/online-ips"),
		strings.HasSuffix(path, "/tasks"),
		strings.HasSuffix(path, "/tasks/history"),
		strings.HasSuffix(path, "/monitor/recent"),
		strings.HasSuffix(path, "/resource/snapshot"),
		strings.HasSuffix(path, "/resource/history"),
		strings.HasSuffix(path, "/resource/stream"),
		strings.HasSuffix(path, "/security/events/unread-summary"),
		strings.HasSuffix(path, "/messages/unread-count"):
		return true
	}
	return false
}

// requestChannel 依据请求路径判定所属渠道，用于在线 IP 的渠道归属统计。
// WebDAV 与开放 API 各有独立前缀，其余请求（含前端页面与静态资源）归入 web。
// FTP 不经过本中间件，不在在线 IP 的渠道统计范围内。
func requestChannel(path string) string {
	switch {
	case utils.IsWebDAVPath(path):
		return models.ChannelWebDAV
	case utils.IsOpenAPIPath(path):
		return models.ChannelOpenAPI
	default:
		return models.ChannelWeb
	}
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
		start := utils.Now()
		clientIP := utils.GetClientIP(c)
		path := c.Request.URL.Path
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
				"code":    response.CodeBadRequest,
				"message": "请求过于频繁，已被限流拦截",
			})
			return
		}
		// WebDAV 挂载于 /api/v1/webdav，开放 API 挂载于 /api/open，均需先于 API 前缀排除，
		// 归入各自独立渠道。
		isAPI := utils.IsAPIPath(path) && !utils.IsWebDAVPath(path) && !utils.IsOpenAPIPath(path)

		// 记录客户端访问（与登录无关），用于管理端"在线IP"统计
		// 状态/轮询类请求不计入，避免后台轮询将客户端 IP 误判为持续在线
		if !isNonActivityRequest(c.Request.Method, c.FullPath()) {
			online.Default.Record(clientIP, c.Request.UserAgent(), requestChannel(path), utils.Now())
		}

		utils.AppMetrics.HTTPInFlightRequests.Inc()
		defer utils.AppMetrics.HTTPInFlightRequests.Dec()

		// API 渠道：在 c.Next() 前捕获请求数据并包装响应写入器，
		// 以便请求结束后记录"做了什么/请求数据/异常"，而非只有一条访问记录。
		// 响应到前端的具体数据不写入日志，避免敏感业务数据落盘。
		// 仅当活动日志确实会写入时才采集（access_log 关闭且 app 日志级别高于 info 时整体跳过），
		// 避免为不会落盘的日志付出读 body / 脱敏的开销；脱敏策略本身不随级别变化。
		var activity *apiActivity
		var capture *bodyCaptureWriter
		if isAPI && utils.ActivityLogEnabled() {
			activity, capture = startAPIActivity(c)
		}

		c.Next()

		duration := time.Since(start)
		status := strconv.Itoa(c.Writer.Status())
		method := c.Request.Method
		endpoint := c.FullPath()

		if endpoint == "" {
			endpoint = path
		}

		utils.AppMetrics.HTTPRequestTotal.WithLabelValues(method, endpoint, status).Inc()
		utils.AppMetrics.HTTPDuration.WithLabelValues(method, endpoint).Observe(duration.Seconds())
		utils.AppMetrics.HTTPResponseSize.WithLabelValues(method, endpoint).Observe(float64(c.Writer.Size()))

		// 记录访问日志：按调用渠道分流到独立文件，便于分别跟踪与分析。
		fields := []zap.Field{
			utils.String("method", method),
			utils.String("path", path),
			utils.String("route", endpoint),
			utils.Int("status", c.Writer.Status()),
			utils.Duration("duration", duration),
			utils.String("client_ip", clientIP),
			utils.String("user_agent", c.Request.UserAgent()),
		}
		fields = append(fields, userIdentityFields(c)...)

		switch {
		case utils.IsWebDAVPath(path):
			utils.WebDAVAccess("WebDAV请求", fields...)
		case utils.IsOpenAPIPath(path):
			fields = append(fields,
				utils.String("action", method+" "+endpoint),
			)
			// 「API操作」仅用于开放 API 渠道；Web 界面请求见下方分支的具体业务操作名。
			utils.OpenAPIAccess("API操作", fields...)
		case isAPI:
			// 补充操作详情：做了什么（action）、请求数据、异常消息。
			// 未开启活动日志采集时 activity 为 nil，跳过请求数据/异常字段。
			// 不记录响应到前端的具体数据（result），避免业务数据落盘。
			fields = append(fields, utils.String("action", method+" "+endpoint))
			if activity != nil {
				activity.finish(capture)
				fields = append(fields, utils.String("request", activity.request))
				if activity.errMsg != "" {
					fields = append(fields, utils.String("error", activity.errMsg))
				}
			}
			// Web 界面请求按具体业务操作命名（如「创建用户」「下载文件」），
			// 使 api.log 的 message 直接可读；「API操作」仅用于开放 API 渠道。
			utils.APIAccess(webActionLabel(method, endpoint), fields...)
		default:
			// 静态资源 / favicon 不写入 access.log，避免其高频加载导致日志膨胀
			if isStaticAssetRequest(path) {
				return
			}
			utils.Access("HTTP请求", fields...)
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

// PrometheusHandler Prometheus指标处理器
func PrometheusHandler() gin.HandlerFunc {
	h := promhttp.Handler()
	return func(c *gin.Context) {
		h.ServeHTTP(c.Writer, c.Request)
	}
}
