package openapi

import (
	"net/http"
	"strings"

	"fuzhan/internal/appconfig"
	"fuzhan/internal/auth"
	"fuzhan/internal/constants"
	"fuzhan/internal/logchannel"
	"fuzhan/internal/middleware"
	"fuzhan/internal/models"
	"fuzhan/internal/utils"
	"fuzhan/pkg/jwt"

	"github.com/gin-gonic/gin"
)

// Open API 鉴权方式
const (
	// AuthModeNone 凭证模式（L6 加固后不再匿名）：需要有效 Web 会话 JWT（Cookie 或 Bearer）或有效 API Key，
	// 否则一律 401/403；是否开启强制登录均不放行匿名。
	AuthModeNone = "none"
	// AuthModeAPIKey 使用系统签发的 API Key（携带 scope），与 Web 登录态完全隔离
	AuthModeAPIKey = "api_key"
)

// 上下文键：与 auth.RBACService.RequireScope 共用，鉴权通过后统一写入
const (
	scopesContextKey   = "scopes"
	authTypeContextKey = "authType"
	userIDContextKey   = "userID"
	// allowedPathsContextKey 允许操作的公开目录路径（换行分隔，空表示所有路径）
	allowedPathsContextKey = auth.ContextAllowedPaths
)

// cacheControlNoStore 鉴权失败/拒绝响应统一使用的禁缓存头，避免凭证态响应被中间层缓存。
const cacheControlNoStore = "no-store"

// AuthGateMiddleware Open API 鉴权闸门。
//
// 优先级规则：强制登录（account.require_login）最高。
//   - 未开启强制登录：auth_mode=none 也要求有效凭证（Web 会话 JWT 或 API Key），匿名一律 401；
//     auth_mode=api_key 校验 API Key。
//   - 开启强制登录：none 与 api_key 语义一致——none 表现为「至少需要 Web 会话 JWT」。
//
// 与 Web 登录态隔离：auth_mode=api_key 时只接受 API Key；auth_mode=none 接受 Web 会话 JWT（Cookie/Bearer）
// 或 API Key。鉴权通过后把 scope 列表写入上下文，供 auth.RBACService.RequireScope / RequireReaderScope 复用。
func AuthGateMiddleware(authMW *middleware.AuthMiddleware, rbac *auth.RBACService) gin.HandlerFunc {
	return func(c *gin.Context) {
		// 标记本次鉴权的渠道：同一 AuthGate 同时服务开放 API 与 MCP 两组，
		// 按请求路径区分，被拒时安全事件据此归入对应 guard，而非笼统记为 auth。
		switch logchannel.Resolve(c.Request.URL.Path) {
		case constants.ChannelOpenAPI:
			c.Set(string(constants.ContextKeySecurityGuard), models.GuardOpenAPI)
		case constants.ChannelMCP:
			c.Set(string(constants.ContextKeySecurityGuard), models.GuardMCP)
		}

		mode := CurrentAuthMode()

		switch mode {
		case AuthModeNone, AuthModeAPIKey:
			if mode == AuthModeNone {
				// none 模式（L6 加固）：要求携带有效凭证——JWT 的禁用态校验优先复用
				// authMW（非空时），未装配时退化为纯验签。强制登录与否都不再匿名放行。
				if requireWebSession(c, authMW, rbac) {
					return
				}
				utils.Warn("Open API 拒绝匿名访问：需要有效凭证",
					utils.String("path", c.Request.URL.Path))
				c.Header("WWW-Authenticate", `Bearer realm="Open API"`)
				c.Header("Cache-Control", cacheControlNoStore)
				c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "需要有效凭证（Web 会话 JWT 或 API Key）"})
				return
			}
			// api_key 模式：只接受 API Key
			if rbac == nil {
				// 服务未装配：fail-closed，绝不降级为匿名
				utils.Error("Open API 鉴权服务未初始化")
				c.Header("Cache-Control", cacheControlNoStore)
				c.AbortWithStatusJSON(http.StatusServiceUnavailable, gin.H{"error": "Open API 鉴权服务不可用"})
				return
			}
			token := bearerToken(c)
			if token == "" {
				c.Header("WWW-Authenticate", `Bearer realm="Open API"`)
				c.Header("Cache-Control", cacheControlNoStore)
				c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "缺少 API Key"})
				return
			}
			identity, err := rbac.ValidateAPIKey(token, utils.GetRealIP(c.Request))
			if err != nil {
				noteApiKeyCredential(c, token, "API Key 无效或已禁用")
				utils.Warn("Open API API Key 鉴权失败",
					utils.String("path", c.Request.URL.Path),
					utils.Err(err))
				c.Header("WWW-Authenticate", `Bearer realm="Open API"`)
				c.Header("Cache-Control", cacheControlNoStore)
				c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "API Key 无效或已禁用"})
				return
			}
			c.Set(userIDContextKey, identity.UserID)
			c.Set(authTypeContextKey, AuthModeAPIKey)
			c.Set(scopesContextKey, splitScopes(identity.Scopes))
			c.Set(allowedPathsContextKey, identity.AllowedPaths)
			setApiKeyContext(c, identity)
			c.Next()

		default:
			// oauth2 模式已废弃：给出明确升级提示，避免调用方误以为是临时故障
			msg := "open_api.auth_mode 配置无效，仅支持 none / api_key"
			if mode == "oauth2" {
				msg = "open_api.auth_mode=oauth2 已废弃，请改为 api_key（使用系统签发的 API Key + scope）"
			}
			utils.Warn("Open API 鉴权方式配置无效", utils.String("auth_mode", mode))
			c.Header("Cache-Control", cacheControlNoStore)
			c.AbortWithStatusJSON(http.StatusInternalServerError, gin.H{"error": msg})
		}
	}
}

// requireWebSession none 模式的凭证校验：接受有效 Web 会话 JWT（Cookie 或 Bearer，JWT 优先）
// 或有效 API Key（仅形如 keyID:secret 的凭证才尝试，避免无效 JWT 触发误导性格式告警）。
// 校验通过后向上下文写入身份信息供 RequireReaderScope / RequireScope 复用，返回 true。
// authMW 非空时复用其实时禁用态校验（缓存 + 回源；被禁用直接 403 并 Abort，同样返回 true）。
// 返回 false 表示凭证无效/缺失，调用方负责写 401。
func requireWebSession(c *gin.Context, authMW *middleware.AuthMiddleware, rbac *auth.RBACService) bool {
	if token := middleware.TokenFromCookie(c); token != "" {
		if claims, err := jwt.ParseJWT(token); err == nil {
			if authMW != nil && authMW.CheckUserDisabled(c, claims.UUID) {
				return true
			}
			injectWebSession(c, claims)
			return true
		}
	}
	if token := bearerToken(c); token != "" {
		if claims, err := jwt.ParseJWT(token); err == nil {
			if authMW != nil && authMW.CheckUserDisabled(c, claims.UUID) {
				return true
			}
			injectWebSession(c, claims)
			return true
		}
		// 仅在形如 keyID:secret 的凭证上尝试 API Key 校验
		if rbac != nil && strings.Contains(token, ":") {
			if identity, err := rbac.ValidateAPIKey(token, utils.GetRealIP(c.Request)); err == nil {
				c.Set(userIDContextKey, identity.UserID)
				c.Set(authTypeContextKey, AuthModeAPIKey)
				c.Set(scopesContextKey, splitScopes(identity.Scopes))
				c.Set(allowedPathsContextKey, identity.AllowedPaths)
				setApiKeyContext(c, identity)
				return true
			} else {
				noteApiKeyCredential(c, token, "API Key 无效或已禁用")
			}
		}
	}
	return false
}

// injectWebSession 把已验签的 Web 会话 JWT 身份写入上下文（供下游 scope/身份校验复用）。
//
// auth_mode=none 下 Web 会话在 L6 加固前可访问全部 Open API 数据端点；
// 加固后要求 scope 校验，因此这里注入 writer 兼容层级（覆盖读取、详情、上传、备注、依赖、重复文件），
// 保持已登录 Web 用户的原有能力，同时 API Key 仍严格受自身 scopes 限制。
func injectWebSession(c *gin.Context, claims *jwt.Claims) {
	c.Set(string(constants.ContextKeyUsername), claims.Username)
	c.Set(string(constants.ContextKeyRole), claims.Role)
	c.Set(string(constants.ContextKeyUserUUID), claims.UUID)
	c.Set(userIDContextKey, 0)
	c.Set(authTypeContextKey, AuthModeNone)
	c.Set(scopesContextKey, []string{models.ScopeOpenAPIWriter})
	c.Set(allowedPathsContextKey, "") // Web 会话不受路径限制
}

// LoginRequiredWhenForced OpenAPI 文档（/openapi.json、/docs）专用守卫。
//
// 文档端点与数据端点的准入策略不同：文档只是接口说明，不涉及业务数据，
// 因此「未开启强制登录」时匿名可读，与 /scalar.html 静态页的开放策略保持一致；
// 开启强制登录后再要求有效凭证，避免未登录用户借文档页探测系统。
//
//	requireLogin | auth_mode | openapi.json / docs
//	-------------+-----------+------------------------------------------
//	false        | none      | 匿名可读（无需认证）
//	false        | api_key   | 匿名可读（文档本身不含数据）
//	true         | none      | 需有效凭证（Web 会话 JWT 或 API Key），否则 401
//	true         | api_key   | 需有效 API Key，否则 401
//
// auth_mode 配置非法时仍交给 AuthGateMiddleware 返回明确的 500，便于尽早发现配置错误。
// authMW 用于 JWT 会话的禁用态校验：验签通过后调用 AuthMiddleware.CheckUserDisabled()
// 实时查库（缓存 + 回源），被禁用用户直接写入 403 并 Abort，避免只验签就放行。
// authMW 为 nil（测试场景）时退化为仅验签放行。
func LoginRequiredWhenForced(authMW *middleware.AuthMiddleware, rbac *auth.RBACService) gin.HandlerFunc {
	gate := AuthGateMiddleware(authMW, rbac)
	return func(c *gin.Context) {
		switch CurrentAuthMode() {
		case AuthModeNone, AuthModeAPIKey:
			// 未开启强制登录：文档端点匿名放行
			if !appconfig.GetConfig().Account.RequireLogin {
				c.Next()
				return
			}
		}
		gate(c)
	}
}

// CurrentAuthMode 读取并归一化当前 Open API 鉴权方式（空值视为 none）。
func CurrentAuthMode() string {
	mode := strings.ToLower(strings.TrimSpace(appconfig.GetConfig().OpenAPI.AuthMode))
	if mode == "" {
		return AuthModeNone
	}
	return mode
}

// RequireReaderScope 要求具备 open_api:reader（或更高）scope，用于原本公开的列表/搜索/下载接口。
// auth_mode=none 下 Web 会话注入 writer 兼容 scope，因此可正常访问；匿名在闸门已 401；
// API Key 无 reader 仍 403。
func RequireReaderScope(rbac *auth.RBACService) gin.HandlerFunc {
	return func(c *gin.Context) {
		if rbac == nil || !rbac.HasContextScope(c, models.ScopeOpenAPIReader) {
			c.Header("Cache-Control", cacheControlNoStore)
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{
				"error": "权限不足，需要 scope: " + models.ScopeOpenAPIReader,
			})
			return
		}
		c.Next()
	}
}

// RequireAnyScope 要求具备 required 中任一 scope，用于需要按目标类型细分权限的接口：
// 这里先做粗粒度拦截，具体类型（文件/目录）由 handler 判定后再校验精确 scope。
func RequireAnyScope(rbac *auth.RBACService, required ...string) gin.HandlerFunc {
	return func(c *gin.Context) {
		if rbac != nil {
			for _, scope := range required {
				if rbac.HasContextScope(c, scope) {
					c.Next()
					return
				}
			}
		}
		c.Header("Cache-Control", cacheControlNoStore)
		c.AbortWithStatusJSON(http.StatusForbidden, gin.H{
			"error": "权限不足，需要 scope 之一: " + strings.Join(required, ", "),
		})
	}
}

// splitScopes 把逗号分隔的 scope 字符串拆成去空列表。
func splitScopes(scopes string) []string {
	if strings.TrimSpace(scopes) == "" {
		return nil
	}
	parts := strings.Split(scopes, ",")
	result := make([]string, 0, len(parts))
	for _, p := range parts {
		if s := strings.TrimSpace(p); s != "" {
			result = append(result, s)
		}
	}
	return result
}

// bearerToken 从 Authorization 头提取 Bearer token（禁止从 query 传 key，避免落日志）。
func bearerToken(c *gin.Context) string {
	authHeader := c.GetHeader("Authorization")
	if authHeader == "" {
		return ""
	}
	if strings.HasPrefix(authHeader, "Bearer ") {
		return strings.TrimSpace(strings.TrimPrefix(authHeader, "Bearer "))
	}
	if strings.HasPrefix(authHeader, "bearer ") {
		return strings.TrimSpace(strings.TrimPrefix(authHeader, "bearer "))
	}
	// 兼容直接传 API Key（无 Bearer 前缀）
	return strings.TrimSpace(authHeader)
}
