package main

import (
	"net/http"
	"time"

	"fuzhan/internal/access/webdav"
	"fuzhan/internal/appconfig"
	"fuzhan/internal/branding"
	"fuzhan/internal/constants"
	"fuzhan/internal/file"
	"fuzhan/internal/middleware"
	"fuzhan/internal/models"
	"fuzhan/internal/utils"

	"github.com/gin-gonic/gin"
)

// 按路由分级的请求超时（F-30）。仅挂在明确的普通/聚合/导出边界上，
// 上传、下载、分片、finalize、预览、WebDAV、FTP、SSE 不挂。
const (
	// requestTimeoutNormal 普通 JSON API（列表/详情/统计/管理）的请求超时。
	requestTimeoutNormal = 5 * time.Second
	// requestTimeoutAggregate 聚合查询（monitor、stats、行为分析、资源历史）的请求超时。
	requestTimeoutAggregate = 10 * time.Second
	// requestTimeoutExport 全量元数据导出（openapi files/export）的请求超时。
	requestTimeoutExport = 10 * time.Minute
)

// registerApiRoutes 注册 /api/v1 下的全部业务路由。
// web 为 /api/v1/web 组，承载 Web 界面（含管理后台）直接调用的接口；
// api 为 /api/v1 组，仅承载非界面渠道（CLI、WebDAV）。
func (rt *runCtx) registerApiRoutes(r *gin.Engine, api, web *gin.RouterGroup) {
	authMiddleware := rt.authMiddleware
	configHandler := rt.configHandler
	authHandler := rt.authHandler
	healthHandler := rt.healthHandler
	monitorHandler := rt.monitorHandler
	searchHandlers := rt.searchHandlers
	downloadHandlers := rt.downloadHandlers
	indexHandler := rt.indexHandler
	depHandler := rt.depHandler
	setupHandler := rt.setupHandler
	tempHandler := rt.tempHandler
	uploadSessionHandler := rt.uploadSessionHandler
	privateStorageHandler := rt.privateStorageHandler
	privateUploadHandler := rt.privateUploadHandler
	fileHandlers := rt.fileHandlers
	recentHandler := rt.recentHandler
	previewHandler := rt.previewHandler
	suggestHandler := rt.suggestHandler
	bindingExampleHandler := rt.bindingExampleHandler
	validator := rt.validator

	// 健康检查路由（/health 走登录白名单保持匿名；/ready 受强制登录约束，经 LoginGate）
	web.GET("/health", healthHandler.Health)
	// 就绪探针统一收敛到 LoginGate，强制登录开启后不再匿名可访问
	web.GET("/ready", healthHandler.Ready)
	// 监控指标路由（需要认证，防止信息泄露）
	web.GET("/monitor/metrics", authMiddleware.AuthRequired(), middleware.RequestTimeout(requestTimeoutAggregate), middleware.PrometheusHandler())

	// 系统监测路由
	// 存储与访问统计是重查询（整盘 Walk / operation_records 计数），仅管理面板使用，
	// 加管理员认证避免未授权者反复触发磁盘 IO/全表统计（廉价 DoS）。
	// keywords/recent/rankings/hot-downloads 被公开的 /hot、/recent 页使用，保持可匿名访问。
	// 监控类均为聚合查询，统一 10s 超时。
	web.GET("/monitor/storage", authMiddleware.AuthRequired(), middleware.RequireAdmin(), middleware.RequestTimeout(requestTimeoutAggregate), monitorHandler.Storage)
	web.GET("/monitor/access", authMiddleware.AuthRequired(), middleware.RequireAdmin(), middleware.RequestTimeout(requestTimeoutAggregate), monitorHandler.Access)
	web.GET("/monitor/keywords", middleware.RequestTimeout(requestTimeoutAggregate), monitorHandler.Keywords)
	web.GET("/monitor/recent", middleware.RequestTimeout(requestTimeoutAggregate), monitorHandler.RecentKeywords)
	web.GET("/monitor/rankings", middleware.RequestTimeout(requestTimeoutAggregate), monitorHandler.Rankings)
	web.GET("/monitor/hot-downloads", middleware.RequestTimeout(requestTimeoutAggregate), monitorHandler.HotDownloads)

	// 系统选项路由（无需认证，供前端加载时使用）
	web.GET("/options", middleware.RequestTimeout(requestTimeoutNormal), configHandler.GetOptions)

	// 客户端降级/卡顿埋点上报：降级多发生在登录之前，匿名可写（LoginGate 白名单内），
	// 按 IP 固定限流；只做写入，不返回业务数据。
	if h := rt.telemetryHandler; h != nil {
		web.POST("/telemetry/lite-fallback", middleware.RequestTimeout(requestTimeoutNormal), middleware.TelemetryRateLimit(), h.SubmitLiteFallback)
		// 外部引流来源上报：只统计其他站点/地址跳转进入的访问（站内与直接访问由后端丢弃）
		web.POST("/telemetry/referrer", middleware.RequestTimeout(requestTimeoutNormal), middleware.TelemetryRateLimit(), h.SubmitReferrer)
	}

	// 完整运行时配置（业务配置 + 共享目录列表）：面向 Web 界面所有访问者。
	// 强制登录开启时，组级 LoginGate 已拦截匿名请求；未开启强制登录时匿名访客
	// 同样需要共享目录列表与业务开关（上传目录选择、URL 上传、预览 MIME 表等），
	// 因此不挂 AuthRequired，仅做可选认证。
	web.GET("/runtime-config", authMiddleware.AuthOptional(), middleware.RequestTimeout(requestTimeoutNormal), configHandler.GetRuntimeConfig)

	// 认证路由（无需认证）
	auth := web.Group("/auth")
	{
		// 图形验证码（匿名可拉取；按 IP 限流）
		auth.GET("/captcha", middleware.CaptchaRateLimit(), authHandler.GetCaptcha)
		auth.POST("/register", authHandler.Register)
		auth.POST("/login", authHandler.Login)
		// 登出：清除 HttpOnly Cookie（Cookie 为 HttpOnly，必须由后端清除）
		auth.POST("/logout", authHandler.Logout)
		// 外部 OAuth2/OIDC 认证：状态查询、发起授权、回调换取本地令牌
		auth.GET("/oauth2/status", authHandler.OAuth2Status)
		auth.GET("/oauth2/authorize", authHandler.OAuth2Authorize)
		auth.GET("/oauth2/callback", authHandler.OAuth2Callback)
		// OAuth2 同名冲突自助确认：票据经 HttpOnly Cookie 传递（匿名可访问）
		auth.GET("/identity-confirm", authHandler.IdentityConfirmStatus)
		auth.POST("/identity-confirm/bind", authHandler.BindIdentityConfirm)
		auth.POST("/identity-confirm/create-account", authHandler.CreateAccountIdentityConfirm)
	}

	// 分享下载路由：开启强制登录后同样要求登录（强制登录优先级最高）。
	// 收件人打开分享链接时会先被 302 到登录页，登录后自动回到该链接继续下载。
	r.GET("/share/:code", rt.authMiddleware.LoginGate(), privateStorageHandler.Download)
	r.HEAD("/share/:code", rt.authMiddleware.LoginGate(), privateStorageHandler.Download)

	// 私有存储路由（需要认证）
	private := web.Group("/private")
	private.Use(authMiddleware.AuthRequired(), middleware.TokenRefreshMiddleware(rt.authService), middleware.ResponseWrapperMiddleware())
	{
		private.GET("/files/*path", middleware.RequestTimeout(requestTimeoutNormal), privateStorageHandler.List)
		private.GET("/quota", middleware.RequestTimeout(requestTimeoutNormal), privateUploadHandler.QuotaHandler)
		private.DELETE("/files/:code", privateStorageHandler.Delete)

		// 私有存储分片上传路由
		privateUploads := private.Group("/uploads")
		{
			privateUploads.POST("/sessions", privateUploadHandler.CreateSession)
			privateUploads.GET("/sessions/:id", privateUploadHandler.GetSession)
			privateUploads.POST("/sessions/:id/resume", privateUploadHandler.ResumeSession)
			privateUploads.DELETE("/sessions/:id", privateUploadHandler.CancelSession)
			privateUploads.POST("/chunks", privateUploadHandler.UploadChunk)
			privateUploads.POST("/finalize", privateUploadHandler.FinalizeSession)
		}
	}

	// 换取一次性下载票据：登录凭证只走请求头，换得的票据（URL 上的 t=）供浏览器原生
	// 标签/新窗口/外部下载工具直连下载与内联预览（它们无法携带请求头）。
	// 随 web 组一并受 LoginGate 保护（require_login 开启时需先登录）。
	web.POST("/download/ticket", middleware.TicketRateLimit(), downloadHandlers.IssueTicket)

	// 管理页面搜索和下载（需管理员鉴权；下载返回文件流不套 ResponseWrapper）
	web.GET("/admin/search/*query", authMiddleware.AuthRequired(), middleware.RequireAdmin(), middleware.RequestTimeout(requestTimeoutNormal), searchHandlers.AdminSearchFiles)
	web.GET("/admin/download/*path", authMiddleware.AuthRequired(), middleware.RequireAdmin(), downloadHandlers.AdminDownloadFile)
	web.HEAD("/admin/download/*path", authMiddleware.AuthRequired(), middleware.RequireAdmin(), downloadHandlers.AdminDownloadFile)

	// 文件记录搜索（用于 autocomplete，无需 admin）
	web.GET("/files/search-records", authMiddleware.AuthOptional(), middleware.ResponseWrapperMiddleware(), middleware.RequestTimeout(requestTimeoutNormal), indexHandler.SearchFileRecords)

	// 扫描状态路由（可选认证：已登录用户看完整扫描信息；匿名访问经 handler 脱敏，
	// 仅保留低敏字段。footer 匿名轮询走 /files/scan/status，不受此处影响）
	scanRoutes := web.Group("/admin/index")
	scanRoutes.Use(authMiddleware.AuthOptional(), middleware.RequestTimeout(requestTimeoutNormal))
	{
		scanRoutes.GET("/scan/progress", indexHandler.GetScanProgress)
		scanRoutes.GET("/scan/status", indexHandler.GetScanStatus)
	}

	// 管理员路由（需要认证和管理员权限）
	adminGroup := web.Group("/admin")
	adminGroup.Use(authMiddleware.AuthRequired(), middleware.RequireAdmin(), middleware.TokenRefreshMiddleware(rt.authService), middleware.ResponseWrapperMiddleware())
	rt.registerAdminRoutes(adminGroup)

	// 配置引导路由（无需认证；初始化后除 status 外的所有 setup 路由返回 404）
	setup := web.Group("/setup")
	setup.GET("/status", setupHandler.IsInitialized)
	setupInitOnly := web.Group("/setup")
	setupInitOnly.Use(func(c *gin.Context) {
		if appconfig.GlobalConfig.App.Initialized {
			utils.HandleNotFound(c, "API 路由未找到")
			c.Abort()
			return
		}
		c.Next()
	})
	setupInitOnly.POST("/save", setupHandler.SaveConfig)
	setupInitOnly.POST("/validate-dir", setupHandler.ValidateDirectory)
	setupInitOnly.GET("/network/interfaces", setupHandler.GetNetworkInterfaces)
	setupInitOnly.GET("/default-config", setupHandler.GetDefaultConfig)
	// 初始化阶段同样允许设置自定义 logo / favicon（此时还没有管理员账号）
	setupInitOnly.POST("/branding/:kind", branding.Upload)
	setupInitOnly.DELETE("/branding/:kind", branding.Delete)

	// 消息中心路由（可选认证）：管理员看系统类消息，登录用户看自己的个人消息，匿名访客不投递。
	// handler 内部按登录态与 audience 参数强制隔离可见范围，越权 id 不会命中任何行。
	messages := web.Group("/messages")
	messages.Use(authMiddleware.AuthOptional(), middleware.TokenRefreshMiddleware(rt.authService), middleware.ResponseWrapperMiddleware(), middleware.RequestTimeout(requestTimeoutNormal))
	{
		messages.GET("", rt.messageHandler.List)
		messages.GET("/unread-count", rt.messageHandler.UnreadCount)
		messages.POST("/read", rt.messageHandler.MarkRead)
		messages.POST("/merge", rt.messageHandler.MergeAnonymous)
	}

	// 系统配置路由（需要管理员认证）
	configGroup := web.Group("/config")
	configGroup.Use(authMiddleware.AuthRequired(), middleware.RequireAdmin(), middleware.TokenRefreshMiddleware(rt.authService), middleware.ResponseWrapperMiddleware())
	configGroup.GET("", middleware.RequestTimeout(requestTimeoutNormal), configHandler.GetConfig)
	configGroup.POST("", middleware.RequestTimeout(requestTimeoutNormal), configHandler.SaveConfig)
	// LDAP/OAuth2/Webhook 测试会发起外部网络请求，耗时不可控，不挂请求超时。
	configGroup.POST("/ldap/test", configHandler.TestLDAPConfig)
	configGroup.POST("/oauth2/test", configHandler.TestOAuth2Config)
	configGroup.POST("/webhook/test", configHandler.TestWebhookConfig)
	configGroup.GET("/webhook/events", middleware.RequestTimeout(requestTimeoutNormal), configHandler.ListWebhookEvents)
	configGroup.GET("/partitions", middleware.RequestTimeout(requestTimeoutNormal), configHandler.ListPartitions)
	// 自定义 logo / favicon：上传（multipart，字段名 file）与恢复默认图。
	// 与配置保存分开，避免把二进制塞进 JSON 配置；保存后自动写入配置并热生效。
	configGroup.POST("/branding/:kind", branding.Upload)
	configGroup.DELETE("/branding/:kind", branding.Delete)

	// 临时文件路由（基于IP，无需认证）
	temp := web.Group("/temp")
	{
		temp.GET("/list/*path", middleware.RequestTimeout(requestTimeoutNormal), tempHandler.ListHandler)
		temp.GET("/quota", middleware.RequestTimeout(requestTimeoutNormal), tempHandler.QuotaHandler)
		temp.GET("/client-ip", middleware.RequestTimeout(requestTimeoutNormal), tempHandler.ClientIPHandler)
		temp.GET("/:code", middleware.RequestTimeout(requestTimeoutNormal), tempHandler.InfoHandler)
		temp.GET("/:code/download", tempHandler.DownloadHandler)
		temp.HEAD("/:code/download", tempHandler.DownloadHandler)
		temp.DELETE("/:code", tempHandler.DeleteHandler)
		temp.PUT("/:code/notes", middleware.RequestTimeout(requestTimeoutNormal), tempHandler.UpdateNotesHandler)
		temp.PUT("/:code/expire", middleware.RequestTimeout(requestTimeoutNormal), tempHandler.ExtendExpiryHandler)
	}

	// 临时文件分片上传路由
	tempUploads := web.Group("/temp/uploads")
	{
		tempUploads.POST("/sessions", middleware.UploadRateLimit(), authMiddleware.AuthOptional(), tempHandler.CreateTempSessionHandler)
		tempUploads.GET("/sessions/:id", tempHandler.GetTempSessionHandler)
		tempUploads.POST("/sessions/:id/resume", tempHandler.ResumeTempSessionHandler)
		tempUploads.DELETE("/sessions/:id", tempHandler.CancelTempSessionHandler)
		tempUploads.POST("/chunks", tempHandler.UploadTempChunkHandler)
		tempUploads.POST("/finalize", middleware.UploadRateLimit(), tempHandler.FinalizeTempUploadHandler)
	}

	// 上传会话路由（无需认证，支持断点续传）
	uploads := web.Group("/uploads")
	{
		uploads.POST("/sessions", middleware.UploadRateLimit(), authMiddleware.AuthOptional(), uploadSessionHandler.CreateSession)
		uploads.GET("/sessions/:id", uploadSessionHandler.GetSession)
		uploads.POST("/sessions/:id/resume", uploadSessionHandler.ResumeSession)
		uploads.DELETE("/sessions/:id", uploadSessionHandler.CancelSession)
		uploads.POST("/chunks", uploadSessionHandler.UploadChunk)
		uploads.POST("/finalize", middleware.UploadRateLimit(), authMiddleware.AuthOptional(), uploadSessionHandler.FinalizeSession)
		uploads.POST("/url-tasks", middleware.UploadRateLimit(), authMiddleware.AuthOptional(), uploadSessionHandler.UploadFromURL) // 从URL上传（入队，后台队列调度）
		uploads.POST("/url-tasks/probe", authMiddleware.AuthOptional(), uploadSessionHandler.ProbeURLs)                             // 批量探测URL（文件名/存在性/历史）
		uploads.GET("/url-tasks/:id", authMiddleware.AuthOptional(), uploadSessionHandler.GetURLTask)                               // URL任务进度查询
		uploads.POST("/url-info", func(c *gin.Context) {
			file.GetFileInfoFromURL(c.Writer, c.Request)
		})
		uploads.GET("/sessions", authMiddleware.AuthOptional(), uploadSessionHandler.ListUploadSessions)
		uploads.GET("/url-tasks", authMiddleware.AuthOptional(), uploadSessionHandler.ListURLTasks)
		// SSE 实时进度推送：前端 fetch 流式解析；失败时回退到 /url-tasks/:id 轮询
		uploads.GET("/url-tasks/stream", authMiddleware.AuthOptional(), uploadSessionHandler.StreamURLTasks)
		uploads.POST("/url-tasks/:id/cancel", authMiddleware.AuthOptional(), uploadSessionHandler.CancelURLTask)
		uploads.POST("/url-tasks/:id/retry", authMiddleware.AuthOptional(), uploadSessionHandler.RetryURLTask)
		uploads.POST("/url-tasks/:id/checksum", authMiddleware.AuthOptional(), uploadSessionHandler.ComputeURLTaskChecksum) // 计算已完成任务的校验值（md5/sha1/sha256）
		uploads.DELETE("/url-tasks/:id", authMiddleware.AuthOptional(), uploadSessionHandler.DeleteURLTask)
	}

	// 无需认证的文件路由（GET 用 URL 路径段定位目录）
	web.GET("/files/list/*path", middleware.RequestTimeout(requestTimeoutNormal), fileHandlers.ListDirectories)
	web.GET("/files/depends/:id", middleware.RequestTimeout(requestTimeoutNormal), depHandler.GetDependencyTree)

	// 下载路由（无需认证；/download/*path 根级别名指向同一 handler）
	// 匿名请求按 IP 限流（登录用户与票据身份放行，不限制）。
	web.GET("/download/*path", middleware.DownloadRateLimit(), downloadHandlers.DownloadFile)
	web.HEAD("/download/*path", middleware.DownloadRateLimit(), downloadHandlers.DownloadFile)

	// 最近上传路由（无需认证）
	files := web.Group("/files")
	{
		files.GET("/recent", middleware.RequestTimeout(requestTimeoutNormal), recentHandler.GetRecent)
		files.GET("/recent/carousel", middleware.RequestTimeout(requestTimeoutNormal), recentHandler.GetRecentCarousel)
		files.GET("/preview/*path", previewHandler.PreviewFile)     // 文件预览
		files.GET("/preview-chunk/*path", previewHandler.GetChunk)  // 读取文件分块
		files.POST("/checksum", previewHandler.ComputeFileChecksum) // 计算已上传文件校验值（md5/sha1/sha256）
		files.PUT("/records/:id/notes", middleware.RequestTimeout(requestTimeoutNormal), indexHandler.PublicUpdateNotes)
		files.GET("/records/:id/notes", middleware.RequestTimeout(requestTimeoutNormal), indexHandler.PublicGetNotes)
		files.POST("/dependencies", middleware.RequestTimeout(requestTimeoutNormal), depHandler.CreateDependencyPublic)
		files.DELETE("/dependencies/:id", middleware.RequestTimeout(requestTimeoutNormal), depHandler.DeleteDependencyPublic)
		files.GET("/record/*path", middleware.RequestTimeout(requestTimeoutNormal), indexHandler.FindFileRecord)
		files.GET("/scan/status", middleware.RequestTimeout(requestTimeoutNormal), indexHandler.GetScanStatus) // Footer 扫描状态

		// 公开文件的自助管理：权限完全由 handler 内 canManagePublic 判定
		// （管理员 / 上传者 IP 一致 / 该目录配置了对应操作的任意用户豁免）。
		// AuthOptional 仅用于注入已登录用户的角色上下文，不阻断匿名请求。
		files.POST("/rename", authMiddleware.AuthOptional(), fileHandlers.RenamePublicFileHandler)
		files.POST("/move", authMiddleware.AuthOptional(), fileHandlers.MoveFileHandler)
		files.DELETE("", authMiddleware.AuthOptional(), fileHandlers.DeleteFileHandler)

		// 搜索路由（无需认证）
		web.GET("/search/*query", middleware.RequestTimeout(requestTimeoutNormal), searchHandlers.SearchFiles)

		// 文件名检索：自动补全（搜索框实时联想）与拼写纠错
		web.GET("/search-suggest", middleware.RequestTimeout(requestTimeoutNormal), suggestHandler.Autocomplete)
		web.GET("/search-spellcheck", middleware.RequestTimeout(requestTimeoutNormal), suggestHandler.SpellCheck)
		web.GET("/search-related", middleware.RequestTimeout(requestTimeoutNormal), suggestHandler.Related) // 输入空格后的下一段相关词候选
	}

	// 需要认证的路由组
	protected := web.Group("/")
	protected.Use(authMiddleware.AuthRequired(), middleware.TokenRefreshMiddleware(rt.authService), middleware.ResponseWrapperMiddleware())
	{
		// 认证相关路由
		protected.POST("/auth/refresh", middleware.RequestTimeout(requestTimeoutNormal), authHandler.Refresh) // 仅刷新令牌，不校验密码与验证码
		protected.GET("/auth/user", middleware.RequestTimeout(requestTimeoutNormal), authHandler.GetCurrentUser)
		protected.POST("/auth/identity-notice/ack", middleware.RequestTimeout(requestTimeoutNormal), authHandler.AckIdentityNotice)
		protected.PUT("/auth/password", middleware.RequestTimeout(requestTimeoutNormal), authHandler.ChangePassword)
		protected.PUT("/auth/profile", middleware.RequestTimeout(requestTimeoutNormal), authHandler.UpdateProfile)
		protected.DELETE("/auth/account", middleware.RequestTimeout(requestTimeoutNormal), authHandler.DeleteAccount)

		// 个人中心路由（登录记录 / 操作记录 / 存储统计）
		protected.GET("/user/login-logs", middleware.RequestTimeout(requestTimeoutNormal), rt.userHandler.GetLoginLogs)
		protected.GET("/user/records", middleware.RequestTimeout(requestTimeoutNormal), rt.userHandler.GetRecords)
		protected.GET("/user/stats", middleware.RequestTimeout(requestTimeoutNormal), rt.userHandler.GetStats)
		// 个人设置自助绑定 LDAP 身份（仅本地普通账号）
		protected.POST("/user/auth-bindings/ldap", authHandler.BindLDAPIdentity)

		// 文件管理路由已全部迁移至 admin 组（仅管理员可操作公开文件）
		protected.POST("/files/url-info", func(c *gin.Context) {
			file.GetFileInfoFromURL(c.Writer, c.Request)
		})
		// 数据绑定示例路由
		examples := protected.Group("/examples")
		{
			examples.POST("/upload", bindingExampleHandler.UploadWithBinding)
			examples.POST("/rename", bindingExampleHandler.RenameFileWithBinding)

			// 验证中间件示例路由
			examples.POST("/validation/upload", func(c *gin.Context) {
				var req models.UploadRequest
				if err := c.ShouldBind(&req); err != nil {
					validationErrors := validator.TranslateError(err)
					if len(validationErrors) > 0 {
						utils.HandleBadRequest(c, "请求数据验证失败", validationErrors)
						return
					}

					utils.HandleBadRequest(c, "请求数据格式错误: "+err.Error(), nil)
					return
				}

				utils.HandleSuccess(c, http.StatusOK, "验证通过", req)
			})
		}
	}

	// WebDAV 统一端点（在 server.webdav.enabled 时启用）
	// 可选 BasicAuth 认证：匿名用户只访问 public/，认证用户访问 public/ + private/
	if rt.cfg.Server.WebDAV.Enabled {
		davHandler, authenticate := rt.buildWebDAVHandler(constants.WebDAVPathPrefix)
		// 挂到 /api/v1/webdav 子组，避免 /*path 通配符与 /api/v1 下同级静态路由冲突
		webdav.SetupUnifiedRouter(api.Group("/webdav"), davHandler, authenticate, rt.cfg.Upload.MaxFileSize)
		utils.Info("WebDAV 统一端点已启用", utils.String("path", constants.WebDAVPathPrefix))
	} else {
		utils.Info("WebDAV 服务未启用")
	}

	// CLI 路由（开启「强制登录」时需认证；安装/升级脚本保持匿名）
	cli := api.Group("/cli")
	cli.Use(rt.authMiddleware.LoginGate(cliScriptWhitelist()))
	{
		cli.GET("/", rt.cliHandlers.HandleCli)
		cli.GET("/search/*query", rt.cliHandlers.CliSearch)
		cli.GET("/list/*path", rt.cliHandlers.CliList)
		cli.GET("/install.sh", rt.cliHandlers.InstallScript)
		cli.GET("/fuzhan.sh", rt.cliHandlers.FuzhanScript)
	}
}
