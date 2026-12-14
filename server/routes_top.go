package main

import (
	"net/http"
	"strings"

	"fuzhan/internal/access/webdav"
	"fuzhan/internal/appconfig"
	"fuzhan/internal/branding"
	"fuzhan/internal/constants"
	litepkg "fuzhan/internal/lite"
	mcpmcp "fuzhan/internal/mcp"
	"fuzhan/internal/middleware"
	"fuzhan/internal/models"
	"fuzhan/internal/openapi"
	"fuzhan/internal/utils"
	webdavsvc "fuzhan/internal/webdav"

	"github.com/gin-gonic/gin"
)

// buildWebDAVHandler 依据当前配置构造 WebDAV 文件系统与 Handler。
// 供 /api/v1/webdav 子组（registerApiRoutes）与 /webdav 别名（registerTopLevelRoutes）共用。
// prefix 指定该 Handler 的挂载前缀（路由注册路径），需与调用方实际挂载路径一致。
func (rt *runCtx) buildWebDAVHandler(prefix string) (http.Handler, webdav.UserAuthenticator) {
	authenticate := webdav.UserAuthenticator(func(username, password string) (string, bool, error) {
		user, err := rt.authService.LoginByPassword(username, password)
		if err != nil {
			return "", false, err
		}
		return user.UUID, user.Disabled, nil
	})

	privatePath := ""
	if rt.cfg.Storage.Private.Enabled {
		privatePath = rt.cfg.Storage.Private.Path
	}
	wdService := webdavsvc.NewWebDAVBackend(rt.db, rt.indexService, privatePath)

	publicFS := webdav.NewPublicFileSystem(appconfig.RootNames)
	publicFS.SetBackend(wdService)
	// 注入公开多根目录的存储后端映射：远端后端（s3/minio/oss/webdav）经 Storage
	// 接口访问对象存储，本地后端不注入（保持物理路径语义）
	publicFS.SetStorages(rt.publicStorages)

	var unifiedFS *webdav.UnifiedFileSystem
	if rt.cfg.Storage.Private.Enabled {
		privateFS := webdav.NewPrivateFileSystem(rt.cfg.Storage.Private.Path)
		privateFS.SetBackend(wdService)
		unifiedFS = webdav.NewUnifiedFileSystem(publicFS, privateFS)
	} else {
		unifiedFS = webdav.NewUnifiedFileSystem(publicFS, nil)
	}

	// 操作录制（审计）：优先走全局有界记录器，与 FTP 行为一致
	recordingFS := webdav.NewRecordingFileSystem(unifiedFS, &webdavRecordingRepo{store: rt.recordRepo})
	davHandler := webdav.NewHandler(prefix, recordingFS)
	// 检索支持：SEARCH（DASL / RFC 5323）与 REPORT（ownCloud 非标准）由
	// SearchableHandler 接管，直接检索文件索引表；其余方法透传标准 Handler。
	searchable := &webdav.SearchableHandler{Standard: davHandler, DB: rt.db, Prefix: prefix}
	return searchable, authenticate
}

// registerTopLevelRoutes 注册顶层快捷入口（/cli、/download、/webdav）与 Open API 路由组（/api/v1/open）
func (rt *runCtx) registerTopLevelRoutes(r *gin.Engine) {
	// CLI 路由别名（开启「强制登录」时需认证；/cli 作为 /api/v1/cli 的快捷入口，安装/升级脚本保持匿名）
	cliAlias := r.Group("/cli")
	cliAlias.Use(rt.authMiddleware.LoginGate(cliScriptWhitelist()))
	{
		cliAlias.GET("/", rt.cliHandlers.HandleCli)
		cliAlias.GET("/search/*query", rt.cliHandlers.CliSearch)
		cliAlias.GET("/list/*path", rt.cliHandlers.CliList)
		cliAlias.GET("/install.sh", rt.cliHandlers.InstallScript)
		cliAlias.GET("/fuzhan.sh", rt.cliHandlers.FuzhanScript)
	}

	// 下载路由别名（开启「强制登录」时需认证；/download 作为 /api/v1/web/download 的快捷入口。
	// 浏览器原生标签/新窗口/外部下载工具发起的请求只能使用 URL、无法携带请求头：
	// 前端先在脚本内用登录 token（Authorization 头）换取一次性下载票据（URL 上 t= 参数），
	// 再以其打开原生下载链接；LoginGate 对携带 t= 的请求做票据验签并注入用户上下文。）
	downloadAlias := r.Group("/download")
	downloadAlias.Use(rt.authMiddleware.LoginGate(), middleware.DownloadRateLimit())
	{
		downloadAlias.GET("/*path", rt.downloadHandlers.DownloadFile)
		downloadAlias.HEAD("/*path", rt.downloadHandlers.DownloadFile)
	}

	// WebDAV 路由别名（/webdav 作为 /api/v1/webdav 的快捷入口）
	// 仅在配置启用 WebDAV 时注册，保持与原路由一致的行为
	if rt.cfg.Server.WebDAV.Enabled {
		davHandler, authenticate := rt.buildWebDAVHandler(constants.WebDAVAliasPathPrefix)
		// 注意：别名路径前缀必须显式指定为 /webdav，否则 WebDAV 协议内部资源定位会出错
		webdav.SetupUnifiedRouter(
			r.Group(constants.WebDAVAliasPathPrefix),
			davHandler,
			authenticate,
			rt.cfg.Upload.MaxFileSize,
		)
		utils.Info("WebDAV 别名端点已启用", utils.String("path", constants.WebDAVAliasPathPrefix))
	}

	// 站点品牌图（自定义 logo / favicon）：公开读取，供 HTML、前端与 lite/scalar 页面引用。
	// /branding/logo、/branding/favicon 为固定别名（按当前配置解析），
	// /branding/<kind>-<时间戳>.<ext> 为带版本的文件名（可长缓存）。
	r.GET("/branding/:name", branding.Serve)

	// 轻量版入口（开启「强制登录」时需认证）：服务器渲染的纯 HTML 列表，兼容老旧浏览器，
	// 提供目录进入与文件下载链接，不含样式/上传/其它操作。
	// 认证入口放了白名单（匿名可访问）：登录/注册 GET 渲染与 POST 提交，以及登出 POST。
	// 注意：gin 不允许同一前缀下静态段与 catch-all 共存（/lite/login 与 /lite/*path 冲突），
	// 因此登录/注册/登出与浏览检索统一经 /*path 接收，由 HandleAll 内部按 path+method 分发。
	// 且必须同时注册 GET 与 POST 两个 catch-all：缺少 POST 时，登录/注册/登出的 POST 请求
	// 会因无匹配路由掉进 NoRoute（SPA fallback）而错误返回 Vue 页面。
	// HEAD 也注册同一个 catch-all：浏览器/缓存探测可能发 HEAD，缺它同样会落到 SPA fallback，
	// 从而绕过 /lite/setup 的初始化状态判断。
	lite := r.Group("/lite")
	lite.Use(rt.authMiddleware.LoginGate(litepkg.LiteAuthWhiteList()...))
	lite.GET("/*path", rt.liteHandlers.HandleAll)
	lite.POST("/*path", rt.liteHandlers.HandleAll)
	lite.HEAD("/*path", rt.liteHandlers.HandleAll)

	// Open API 路由组（v3 Phase 3）
	// 架构要求中间件链: IP白名单 → 功能开关 → 频率限制 → 鉴权 → 调用统计 → 路由分发 → Handler
	// 鉴权说明（L6 加固）：任何 auth_mode 都要求身份校验，不再匿名放行。
	//   - auth_mode=api_key：校验系统签发的 API Key（携带 scope），无 Key/无效一律 401。
	//   - auth_mode=none：要求有效凭证（Web 会话 JWT——Cookie 或 Bearer——或 API Key），匿名 401。
	// 强制登录（account.require_login）最高：none 模式下 JWT 会话复用 AuthMiddleware 的实时禁用态校验。
	// 两个同前缀组（数据端点 / 文档）共用基础链：IP 白名单 → 频率限制；
	// 功能开关由各组单独挂载（MCP 拥有独立开关，不再跟随 Open API 开关）。
	openAPICommonMW := []gin.HandlerFunc{
		openapi.IPAccessMiddleware(rt.openAPIIPAccessCfg),
		openapi.RateLimitMiddleware(rt.openAPIRateLimiter),
	}
	openAPIGateMW := openapi.FeatureGateFuncMiddleware(func() bool { return rt.openAPICfg.Enabled })
	// MCP 独立开关：读配置指针，保存后立即生效（无需重启）
	mcpGateMW := openapi.FeatureGateFuncMiddleware(func() bool { return rt.mcpCfg != nil && rt.mcpCfg.Enabled })

	openAPI := r.Group("/api/v1/open")
	openAPI.Use(openAPIGateMW)
	openAPI.Use(openAPICommonMW...)
	openAPI.Use(
		// 审计中间件必须在鉴权闸门之前：这样鉴权/授权失败（401/403）也能落审计。
		// 只有携带 API Key 凭证的请求才会产生记录，匿名/JWT 请求不产生噪音。
		openapi.ApiKeyAuditMiddleware(),
		openapi.AuthGateMiddleware(rt.authMiddleware, rt.rbacService),
		openapi.CallStatMiddleware(rt.openAPICallStat),
		middleware.ResponseWrapperMiddleware(),
	)
	{
		// FR-3.1: 文件列表 API（需认证；api_key 模式下需 open_api:reader，Web 会话 JWT 无该 scope 时 403）
		openAPI.GET("/files/list/*path", middleware.RequestTimeout(requestTimeoutNormal), openapi.RequireReaderScope(rt.rbacService), rt.openAPIHandler.ListFiles)
		// FR-3.2: 文件搜索 API（需认证；api_key 模式下需 open_api:reader，Web 会话 JWT 无该 scope 时 403）
		openAPI.GET("/files/search", middleware.RequestTimeout(requestTimeoutNormal), openapi.RequireReaderScope(rt.rbacService), rt.openAPIHandler.SearchFiles)
		// FR-3.3: 文件下载 API（需认证；api_key 模式下需 open_api:reader，Web 会话 JWT 无该 scope 时 403）
		openAPI.GET("/files/download/*path", openapi.RequireReaderScope(rt.rbacService), rt.openAPIHandler.DownloadFile)
		// 文件详情 API（需认证，需要文件详情查询权限；reader/writer 层级同样覆盖）
		// 备注与依赖树已并入详情响应，不再提供独立接口
		openAPI.GET("/files/info/*path", middleware.RequestTimeout(requestTimeoutNormal), rt.rbacService.RequireScope(models.ScopeFilesInfo), rt.openAPIHandler.GetFileInfo)
		// 文件存在性查询 API（需认证，需要文件存在性查询权限；reader/writer 层级同样覆盖）
		openAPI.POST("/files/exists", middleware.RequestTimeout(requestTimeoutNormal), rt.rbacService.RequireScope(models.ScopeFilesExists), rt.openAPIHandler.CheckFilesExist)
		// 文件上传 API（需认证，需要文件上传权限；仅 writer/admin 层级覆盖）
		openAPI.POST("/files/upload", rt.rbacService.RequireScope(models.ScopeFilesUpload), rt.openAPIHandler.UploadFile)
		// 分片上传 API：创建会话 → 上传分片 → 完成合并（权限同上）
		openAPI.POST("/files/upload/init", rt.rbacService.RequireScope(models.ScopeFilesUpload), rt.openAPIHandler.InitChunkUpload)
		openAPI.POST("/files/upload/chunk", rt.rbacService.RequireScope(models.ScopeFilesUpload), rt.openAPIHandler.UploadFileChunk)
		openAPI.POST("/files/upload/finalize", rt.rbacService.RequireScope(models.ScopeFilesUpload), rt.openAPIHandler.FinalizeChunkUpload)
		openAPI.GET("/files/upload/:id", rt.rbacService.RequireScope(models.ScopeFilesUpload), rt.openAPIHandler.GetChunkUploadStatus)
		// FR-3.5: 重复文件查询 API（需认证，需要重复文件查询权限）
		openAPI.GET("/files/duplicates", middleware.RequestTimeout(requestTimeoutNormal), rt.rbacService.RequireScope(models.ScopeFilesDuplicates), rt.openAPIHandler.ListDuplicates)
		// 文件重命名/移动 API（需认证，需要文件重命名权限；仅 writer/admin 层级覆盖）
		openAPI.POST("/files/rename", rt.rbacService.RequireScope(models.ScopeFilesRename), rt.openAPIHandler.RenameFile)
		// 文件删除 API（需认证）：删除文件需 open_api:files:delete，删除目录需 open_api:files:delete_dir；
		// 路由层只做「二者具备其一」的粗粒度拦截，具体类型由 handler stat 目标后精确校验。
		openAPI.DELETE("/files", openapi.RequireAnyScope(rt.rbacService, models.ScopeFilesDelete, models.ScopeFilesDeleteDir), rt.openAPIHandler.DeleteFile)
		// 批量只读：全量元数据导出与目录统计（读取类权限；路径范围受 API Key allowed_paths 约束）
		// 导出逐条流式输出，允许 10min；统计是聚合查询，允许 10s。
		openAPI.GET("/files/export", middleware.RequestTimeout(requestTimeoutExport), openapi.RequireReaderScope(rt.rbacService), rt.openAPIHandler.ExportFiles)
		openAPI.GET("/files/stats", middleware.RequestTimeout(requestTimeoutAggregate), openapi.RequireReaderScope(rt.rbacService), rt.openAPIHandler.StatsFiles)
		// 批量写：移动 / 删除 / 备注，均支持 dry_run 预览；单批最多 500 条，逐条独立成败。
		openAPI.POST("/files/batch/move", rt.rbacService.RequireScope(models.ScopeFilesRename), rt.openAPIHandler.BatchMove)
		openAPI.POST("/files/batch/delete", openapi.RequireAnyScope(rt.rbacService, models.ScopeFilesDelete, models.ScopeFilesDeleteDir), rt.openAPIHandler.BatchDelete)
		openAPI.POST("/files/batch/notes", rt.rbacService.RequireScope(models.ScopeFilesNotes), rt.openAPIHandler.BatchNotes)
	}

	// OpenAPI 文档：从组级 AuthGate 中单独抽出，改走 LoginRequiredWhenForced。
	// 未开启强制登录时匿名可读（与 /scalar.html 一致）；开启强制登录后需有效凭证。
	// /docs 只是 301 到 /scalar.html，与 /openapi.json 同属文档端点，同样不要求 API Key scope。
	openapiDoc := r.Group("/api/v1/open")
	openapiDoc.Use(openAPIGateMW)
	openapiDoc.Use(openAPICommonMW...)
	openapiDoc.Use(
		openapi.ApiKeyAuditMiddleware(),
		openapi.LoginRequiredWhenForced(rt.authMiddleware, rt.rbacService),
		openapi.CallStatMiddleware(rt.openAPICallStat),
		middleware.ResponseWrapperMiddleware(),
	)
	openapiDoc.GET("/docs", middleware.RequestTimeout(requestTimeoutNormal), rt.openAPIHandler.GetDocsPage)
	openapiDoc.GET("/openapi.json", middleware.RequestTimeout(requestTimeoutNormal), rt.openAPIHandler.GetOpenAPISpec)

	// MCP 服务（基于 Open API 的 streamable-HTTP 端点）
	// 功能开关独立（mcp.enabled），身份与授权复用 Open API：IP 白名单 / 频率限制 / auth_mode / scope；
	// 不加 ResponseWrapperMiddleware：MCP 是裸 JSON-RPC 协议（已禁用流式），响应由 mcp-go 直接写出，不能被统一响应信封包裹。
	// 鉴权通过后把调用者身份（scope / 允许路径 / 角色）注入请求上下文，工具执行时进程内复用既有 handler。
	mcpHandler := mcpmcp.NewHTTPHandler(mcpmcp.Handlers{
		File:            rt.openAPIHandler,
		IndexStats:      rt.indexHandler.GetStats,
		TriggerScan:     rt.indexHandler.TriggerScan,
		OpenAPIStats:    rt.openAPIStatsHandler.GetStats,
		ListUsers:       rt.adminHandler.UsersHandler,
		ListTasks:       rt.taskHandler.ListTasks,
		GetTask:         rt.taskHandler.GetTask,
		CancelTask:      rt.taskHandler.CancelTask,
		ListAPIKeys:     rt.apiKeyHandler.ListApiKeys,
		CreateAPIKey:    rt.apiKeyHandler.CreateApiKey,
		SetAPIKeyStatus: rt.apiKeyHandler.UpdateApiKeyStatus,
		DeleteAPIKey:    rt.apiKeyHandler.DeleteApiKey,
	})
	mcpGroup := r.Group("/api/v1/mcp")
	// 功能开关独立：仅由 mcp.enabled 控制，不跟随 open_api.enabled。
	mcpGroup.Use(mcpGateMW)
	// 身份与授权复用 Open API：IP 访问控制 / 频率限制 / auth_mode / API Key scope 全部一致。
	mcpGroup.Use(openAPICommonMW...)
	mcpGroup.Use(openapi.ApiKeyAuditMiddleware(), openapi.AuthGateMiddleware(rt.authMiddleware, rt.rbacService))
	serveMCP := func(c *gin.Context) {
		ctx := openapi.ContextWithCaller(c.Request.Context(), openapi.CallerFromGin(c))
		ctx = mcpmcp.ContextWithBaseURL(ctx, requestBaseURL(c.Request))
		mcpHandler.ServeHTTP(c.Writer, c.Request.WithContext(ctx))
	}
	// 同时注册空路径与 catch-all：MCP 客户端常带尾斜杠，POST 不能依赖 301 重定向。
	// GET 仍然注册：服务端已禁用流式，由 handler 按规范返回 405（未注册会变成 404）。
	for _, method := range []string{http.MethodPost, http.MethodGet, http.MethodDelete} {
		mcpGroup.Handle(method, "", serveMCP)
		mcpGroup.Handle(method, "/*path", serveMCP)
	}
}

// requestBaseURL 还原客户端访问本服务使用的基地址（含 scheme 与 host），用于生成接入示例。
func requestBaseURL(r *http.Request) string {
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	if proto := strings.TrimSpace(strings.Split(r.Header.Get("X-Forwarded-Proto"), ",")[0]); proto != "" {
		scheme = proto
	}
	host := r.Host
	if fwd := strings.TrimSpace(strings.Split(r.Header.Get("X-Forwarded-Host"), ",")[0]); fwd != "" {
		host = fwd
	}
	if host == "" {
		return ""
	}
	return scheme + "://" + host
}
