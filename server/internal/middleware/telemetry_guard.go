package middleware

import (
	"net/http"

	"fuzhan/internal/accessguard"
	"fuzhan/internal/utils"
	"github.com/gin-gonic/gin"
)

// TelemetryRateLimit 客户端埋点上报限流中间件。
// 埋点接口匿名可写，必须限流以避免被脚本刷库；阈值固定（每 IP 每分钟 60 次），
// 正常浏览器一次会话最多上报几条，不会误伤。
func TelemetryRateLimit() gin.HandlerFunc {
	return func(c *gin.Context) {
		if !accessguard.AcquireTelemetry(utils.GetClientIP(c)) {
			utils.HandleError(c, http.StatusTooManyRequests, utils.CodeBadRequest, "上报过于频繁，请稍后再试", nil)
			c.Abort()
			return
		}
		c.Next()
	}
}
