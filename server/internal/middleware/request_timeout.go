package middleware

import (
	"context"
	"net/http"
	"time"

	"fuzhan/internal/utils"
	"fuzhan/pkg/response"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"
)

// RequestTimeout 返回按路由挂载的请求级超时中间件（F-30）。
//
// 设计约束：不做全局 Use，只在明确边界上挂载——普通 JSON API 5s、
// 聚合查询（monitor / stats / 行为分析等）10s、openapi 的 files/export 10min。
// 上传、下载、分片、finalize、预览、WebDAV、FTP、SSE 一律不挂，
// 这些请求随客户端连接生命周期自然取消，避免误杀合法长请求。
//
// 超时后若响应尚未写出，返回 504 统一错误体；若已开始写出（如流式输出），
// 不覆盖已发出的状态码，只记录一条告警日志。
func RequestTimeout(d time.Duration) gin.HandlerFunc {
	return func(c *gin.Context) {
		if d <= 0 {
			c.Next()
			return
		}

		// 替换请求 context：下游 handler 与数据库查询（已 WithContext 的部分）
		// 都会随该 deadline 取消。defer cancel 在中间件返回时释放计时器。
		ctx, cancel := context.WithTimeout(c.Request.Context(), d)
		defer cancel()
		c.Request = c.Request.WithContext(ctx)

		c.Next()

		if c.Request.Context().Err() != context.DeadlineExceeded {
			return
		}

		fields := []zap.Field{
			utils.String("method", c.Request.Method),
			utils.String("path", c.Request.URL.Path),
			utils.String("client_ip", utils.GetClientIP(c)),
			utils.Duration("timeout", d),
			utils.Int("status", c.Writer.Status()),
		}

		if !c.Writer.Written() {
			// 尚未写出任何响应：返回 504，避免请求无限期占用连接。
			utils.Warn("请求处理超时，已返回 504", fields...)
			response.HandleError(c, http.StatusGatewayTimeout, response.CodeInternalError, "请求超时", nil)
			return
		}

		// 响应已开始写出（流式/下载等场景）：不重复写状态码，只记录告警。
		utils.Warn("请求在响应写出后超时，保留原响应", fields...)
	}
}
