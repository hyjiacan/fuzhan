package lite

import (
	"net/http"
	"strings"

	"fuzhan/internal/appconfig"
	"fuzhan/internal/auth"
	"fuzhan/internal/middleware"
	"fuzhan/internal/models"
	"fuzhan/internal/search"
	"fuzhan/internal/services"
	"fuzhan/pkg/jwt"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// Handlers 轻量版页面处理器（纯后端服务器渲染，兼容老旧浏览器）
type Handlers struct {
	SearchService *services.SearchService
	SearchIndex   *search.SearchIndex
	AuthService   *services.AuthService
	DB            *gorm.DB
}

// NewHandlers 创建轻量版页面处理器实例
func NewHandlers(searchService *services.SearchService, authService *services.AuthService, db *gorm.DB) *Handlers {
	return &Handlers{
		SearchService: searchService,
		AuthService:   authService,
		DB:            db,
	}
}

// recordLoginLog 写入登录/注册日志（成功与失败均记录），与 web 端共享同一逻辑。
func (h *Handlers) recordLoginLog(c *gin.Context, userID, username, method, status, failReason string) {
	auth.RecordLoginLog(h.DB, c, userID, username, method, status, failReason)
}

// Handle 处理 /lite 服务器渲染浏览/检索请求
func (h *Handlers) Handle(c *gin.Context) {
	Handle(c.Writer, h.withDisplayName(c.Request), h.SearchService, h.SearchIndex)
}

// withDisplayName 解析当前登录用户的展示名（昵称 > 姓名 > 用户名）并注入请求上下文，
// 保证轻量版页头与 Vue 端显示一致。
func (h *Handlers) withDisplayName(r *http.Request) *http.Request {
	claims, err := jwt.ParseJWT(middleware.TokenFromRequest(r))
	if err != nil || h.DB == nil {
		return r
	}
	var user models.User
	if err := h.DB.Where("uuid = ?", claims.UUID).First(&user).Error; err != nil {
		return r
	}
	return WithDisplayName(r, user.DisplayNameLabel())
}

// HandleAll 是 /lite 组唯一的 catch-all 入口。gin 不允许同一前缀下同时存在
// 静态段与 catch-all（/lite/login 与 /lite/*path 会触发路由树 panic），
// 因此登录/注册/登出、初始化与浏览检索统一经 /*path 接收，此处按 path+method 手动分发。
// 鉴权仍由 LoginGate（按 URL path 判定的 LiteAuthWhiteList）在中间件层完成。
func (h *Handlers) HandleAll(c *gin.Context) {
	// 尾部斜杠按等价路径处理（/lite/setup/ 与 /lite/setup 同义），
	// 避免带斜杠时落到浏览分支而绕开初始化页的状态跳转。
	p := c.Request.URL.Path
	if len(p) > 1 {
		p = strings.TrimRight(p, "/")
	}
	// HEAD 与 GET 走同一套分发：浏览器预取/探测可能用 HEAD，
	// 若不处理会掉进 NoRoute 返回 SPA 页面。
	method := c.Request.Method
	if method == http.MethodHead {
		method = http.MethodGet
	}
	// 未初始化时任何轻量版页面都引导到初始化页（与完整版启动守卫的跳转口径一致）
	if !appconfig.GlobalConfig.App.Initialized && p != liteSetupPath {
		redirectTo(c, liteSetupPath)
		return
	}
	switch {
	case p == liteSetupPath && method == http.MethodGet:
		h.HandleSetupPage(c)
	case p == liteSetupPath && method == http.MethodPost:
		h.HandleSetupSubmit(c)
	case p == "/lite/login" && method == http.MethodGet:
		h.HandleLoginPage(c)
	case p == "/lite/login" && method == http.MethodPost:
		h.HandleLoginSubmit(c)
	case p == "/lite/register" && method == http.MethodGet:
		h.HandleRegisterPage(c)
	case p == "/lite/register" && method == http.MethodPost:
		h.HandleRegisterSubmit(c)
	case p == "/lite/logout" && method == http.MethodPost:
		h.HandleLogout(c)
	default:
		h.Handle(c)
	}
}

// redirectTo 按请求方法选择跳转状态码：GET/HEAD 用 302，其余（表单 POST）用 303，
// 避免浏览器把 POST 连同表单数据重放到跳转后的地址。跳转结果一律不允许缓存，
// 防止浏览器回退/前进时把初始化前的页面直接从缓存里拿出来展示。
func redirectTo(c *gin.Context, target string) {
	status := http.StatusFound
	if c.Request.Method != http.MethodGet && c.Request.Method != http.MethodHead {
		status = http.StatusSeeOther
	}
	c.Header("Cache-Control", "no-store")
	c.Redirect(status, target)
}
