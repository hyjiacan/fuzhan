package main

import (
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"fuzhan/internal/admin"
	"fuzhan/internal/appconfig"
	configh "fuzhan/internal/appconfig/api"
	"fuzhan/internal/auth"
	"fuzhan/internal/behavioranalytics"
	"fuzhan/internal/cli"
	"fuzhan/internal/file"
	"fuzhan/internal/health"
	"fuzhan/internal/index"
	"fuzhan/internal/lite"
	"fuzhan/internal/message"
	"fuzhan/internal/middleware"
	"fuzhan/internal/models"
	"fuzhan/internal/monitor"
	"fuzhan/internal/openapi"
	"fuzhan/internal/repositories"
	"fuzhan/internal/resource"
	"fuzhan/internal/search"
	"fuzhan/internal/security"
	"fuzhan/internal/services"
	"fuzhan/internal/setup"
	"fuzhan/internal/storage"
	"fuzhan/internal/telemetry"
	temph "fuzhan/internal/temp"
	"fuzhan/internal/user"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// runCtx 汇总路由注册与 worker 运行所需的全部依赖，
// 避免在 main 中通过闭包传递上百个局部变量，也便于热重启时复用同一份依赖重新构建 Engine。
type runCtx struct {
	db              *gorm.DB
	cfg             *appconfig.Config
	validator       *appconfig.Validator
	recordRepo      repositories.AuditStore
	indexService    *index.Service
	fileService     *services.FileService
	downloadService *services.DownloadService
	searchService   *services.SearchService
	authService     *services.AuthService
	taskService     *services.TaskService

	baseHandler              *file.BaseHandler
	fileHandlers             *file.FileHandlers
	downloadHandlers         *file.DownloadHandlers
	searchHandlers           *file.SearchHandlers
	cliHandlers              *cli.CLIHandlers
	liteHandlers             *lite.Handlers
	bindingExampleHandler    *configh.BindingExampleHandler
	configHandler            *configh.Handler
	authHandler              *auth.Handler
	healthHandler            *health.HealthHandler
	setupHandler             *setup.SetupHandler
	uploadSessionHandler     *file.UploadSessionHandler
	privateUploadHandler     *file.PrivateUploadHandler
	privateStorageHandler    *file.PrivateStorageHandlers
	adminHandler             *admin.Handler
	securityHandler          *security.Handler
	messageHandler           *message.Handler
	taskHandler              *admin.TaskHandler
	logHandler               *admin.LogHandler
	tempHandler              *temph.Handler
	indexHandler             *index.Handler
	depHandler               *index.DependencyHandler
	apiKeyHandler            *auth.ApiKeyHandler
	openAPIHandler           *openapi.Handler
	suggestHandler           *search.Handler
	recentHandler            *file.RecentHandler
	userHandler              *user.Handler
	monitorHandler           *monitor.Handler
	resourceHandler          *resource.Handler
	previewHandler           *file.PreviewHandler
	behaviorAnalyticsHandler *behavioranalytics.Handler
	telemetryHandler         *telemetry.Handler

	authMiddleware *middleware.AuthMiddleware
	rbacService    *auth.RBACService

	openAPICfg          *appconfig.OpenAPIConfig
	mcpCfg              *appconfig.MCPConfig
	openAPIRateLimiter  *openapi.RateLimiter
	openAPIIPAccessCfg  *openapi.IPAccessConfig
	openAPICallStat     *openapi.APICallStat
	openAPIStatsHandler *openapi.StatsHandler
	// apiKeyCallRepo API Key 调用审计存储（保留期清理 worker 使用）
	apiKeyCallRepo    repositories.ApiKeyCallStore
	apiKeyCallHandler *openapi.ApiKeyCallHandler

	storageAlertService *services.StorageAlertService
	messageService      *message.Service
	idxSearch           *search.SearchIndex
	resourceCollector   *resource.Collector
	ldapService         *auth.LDAPService

	// 公开多根目录的存储后端映射（rootName → Storage）。
	// 本地后端可不注入（rootNames 物理路径语义零变化）；远端后端（s3/minio/oss/webdav）
	// 注入后供 WebDAV/FTP 虚拟文件系统访问远端对象存储。
	publicStorages map[string]storage.Storage

	// urlDispatcher URL 上传（下载）任务调度器，关闭进程时需停止并取消在途任务
	urlDispatcher *file.URLDownloadDispatcher

	// earlyHTTP 初始化阶段提前占用的 HTTP 端口（初始化期间返回 503）。
	// 主循环首轮把正式路由挂上去并接管其生命周期；后续热重启轮次为 nil。
	earlyHTTP *earlyHTTPServer
}

// isCLIRequest 判断请求是否来自命令行工具（curl/wget）
func isCLIRequest(c *gin.Context) bool {
	ua := strings.ToLower(c.GetHeader("User-Agent"))
	return strings.HasPrefix(ua, "curl") || strings.HasPrefix(ua, "wget")
}

// ucBrowserVerRe / mqqBrowserVerRe 用于提取 UC 浏览器、QQ 浏览器内核的主版本号。
var (
	ucBrowserVerRe  = regexp.MustCompile(`ucbrowser/(\d+)`)
	mqqBrowserVerRe = regexp.MustCompile(`mqqbrowser/(\d+)`)
)

// isLegacyBrowser 识别 IE/Trident、EdgeHTML、Android 4.x、极旧 UC/QQ 内核等
// 无法运行现代 SPA 的浏览器，命中后由调用方跳转到 /lite 轻量版页面。
// 仅作为快速通道，其余浏览器一律放行，交给前端多层能力判定。
func isLegacyBrowser(r *http.Request) bool {
	low := strings.ToLower(r.Header.Get("User-Agent"))
	if low == "" {
		return false
	}
	// IE/Trident 内核
	if strings.Contains(low, "msie") || strings.Contains(low, "trident") {
		return true
	}
	// EdgeHTML 内核（旧 Edge 12~18）：UA 含 edge/，但需排除 Chromium Edge 的 edg/
	if strings.Contains(low, "edge/") && !strings.Contains(low, "edg/") {
		return true
	}
	// Android 4.x（UA 形如 Android 4.4.2），系统 WebView 过旧无法运行现代 SPA
	if strings.Contains(low, "android 4.") {
		return true
	}
	// 极旧 UC 浏览器：主版本 ≤ 11 对应 Android 4.x 时代内核，不保证 ES2020 支持；
	// 提取不到主版本号时保守放行。
	if m := ucBrowserVerRe.FindStringSubmatch(low); m != nil {
		if v, err := strconv.Atoi(m[1]); err == nil && v <= 11 {
			return true
		}
	}
	// 旧 QQ 浏览器内核：主版本 ≤ 6 对应 Android 4.x 时代；提取不到版本号时保守放行。
	if m := mqqBrowserVerRe.FindStringSubmatch(low); m != nil {
		if v, err := strconv.Atoi(m[1]); err == nil && v <= 6 {
			return true
		}
	}
	return false
}

// cliScriptWhitelsList 判断请求是否为 CLI 安装/升级脚本（/cli/install.sh、/cli/fuzhan.sh）。
// 这两个脚本在任何情况下保持匿名可下载，否则开启强制登录后新用户无法安装 CLI 工具。
func cliScriptWhitelist() func(*gin.Context) bool {
	return func(c *gin.Context) bool {
		p := c.Request.URL.Path
		return strings.HasSuffix(p, "/install.sh") || strings.HasSuffix(p, "/fuzhan.sh")
	}
}

// loginGateWhiteList 返回强制登录开启时仍允许匿名访问的接口。
//
// 只保留「不登录也必须可用」的最小集合：
//   - 认证入口：登录/注册/OAuth2（否则无人能登录）
//   - 初始化引导：/setup/**（全新安装时的配置向导）
//   - 公开系统信息：/options（登录页渲染站点品牌、认证方式等）、/health（探活）
//
// 其余接口（含临时分享 /temp/**、统计与搜索联想、扫描状态、记录备注）在强制登录
// 开启时一律要求登录——强制登录优先级最高，不再保留匿名例外。
// 注意：强制登录关闭时 LoginGate 直接放行全部请求，因此这里的收窄不影响匿名模式。
func loginGateWhiteList() []func(*gin.Context) bool {
	prefixOf := func(prefix string) func(*gin.Context) bool {
		return func(c *gin.Context) bool {
			return strings.HasPrefix(c.Request.URL.Path, prefix)
		}
	}
	return []func(*gin.Context) bool{
		prefixOf("/api/v1/web/auth/"),
		prefixOf("/api/v1/web/setup/"),
		prefixOf("/api/v1/web/health"),
		prefixOf("/api/v1/web/options"),
		// 客户端降级埋点：降级多发生在登录之前，强制登录下也必须允许匿名上报
		prefixOf("/api/v1/web/telemetry/"),
		// 站点品牌图（自定义 logo / favicon）：登录页、初始化页与浏览器图标都要用到
		prefixOf("/branding/"),
	}
}

// redirectLegacyToLite 当请求来自老旧浏览器时 302 跳转到轻量版页面。
// Location 携带 from=spa-compat&reason=ua，让前端与后端的归因口径统一；
// 未初始化时直接落到 /lite/setup（轻量版初始化页），避免多一跳空转。
// 仅在 SPA 页面导航处（GET / 与 NoRoute fallback）调用；/lite、/assets、/download、API 等
// 独立路由不会走到这里，因此不会造成循环重定向。返回是否已跳转。
func redirectLegacyToLite(c *gin.Context) bool {
	if !isLegacyBrowser(c.Request) {
		return false
	}
	target := "/lite?from=spa-compat&reason=ua"
	if !appconfig.GlobalConfig.App.Initialized {
		target = "/lite/setup"
	}
	c.Redirect(http.StatusFound, target)
	c.Abort()
	return true
}

// webdavRecordingRepo 将 repositories.AuditStore 适配为 webdav 的 RecordingRepository：
// 优先走全局有界记录器（与 FTP 一致），失败/未初始化时回退直写 AuditStore。
type webdavRecordingRepo struct {
	store repositories.AuditStore
}

func (r *webdavRecordingRepo) Create(rec *models.OperationRecord) error {
	if services.SubmitRecord(rec) {
		return nil
	}
	if r.store == nil {
		return nil
	}
	return r.store.Create(rec)
}
