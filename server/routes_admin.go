package main

import (
	"fuzhan/internal/middleware"

	"github.com/gin-gonic/gin"
)

// registerAdminRoutes 注册 /api/v1/web/admin 下需要管理员权限的路由
func (rt *runCtx) registerAdminRoutes(admin *gin.RouterGroup) {
	adminHandler := rt.adminHandler
	fileHandlers := rt.fileHandlers
	adminURLDownloadHandler := rt.uploadSessionHandler
	taskHandler := rt.taskHandler
	apiKeyHandler := rt.apiKeyHandler
	indexHandler := rt.indexHandler
	depHandler := rt.depHandler
	setupHandler := rt.setupHandler

	// 管理端绝大多数为普通 JSON 查询/管理接口，统一 5s；
	// 聚合类（index/stats、open-api/stats、安全事件统计、行为分析、资源监控）放宽到 10s。
	// 证书上传、日志/资源 SSE、文件移动/删除不挂超时（见 routes_web.go 常量注释）。
	timeoutNormal := middleware.RequestTimeout(requestTimeoutNormal)
	timeoutAggregate := middleware.RequestTimeout(requestTimeoutAggregate)

	// 全量/触发扫描（需管理员鉴权，防止匿名资源耗尽 DoS）
	admin.POST("/index/scan", timeoutNormal, indexHandler.TriggerScan)
	admin.POST("/index/scan/trigger", timeoutNormal, indexHandler.TriggerFullScan)
	admin.GET("/users", timeoutNormal, adminHandler.UsersHandler)
	admin.POST("/users", timeoutNormal, adminHandler.CreateUserHandler)
	// 批量操作：删除 / 禁用 / 转为本地账号（body 统一 {"uuids":[...]}）
	admin.POST("/users/batch-delete", timeoutNormal, adminHandler.BatchDeleteUsersHandler)
	admin.POST("/users/batch-disable", timeoutNormal, adminHandler.BatchDisableUsersHandler)
	admin.POST("/users/batch-convert-local", timeoutNormal, adminHandler.BatchConvertUsersToLocalHandler)
	admin.PUT("/users/:id/reset-password", timeoutNormal, adminHandler.ResetPasswordHandler)
	admin.POST("/users/:id/auth-bindings", timeoutNormal, adminHandler.BindExternalIdentityHandler)
	admin.POST("/users/:id/convert-local", timeoutNormal, adminHandler.ConvertUserToLocalHandler)
	admin.PUT("/users/:id/disabled", timeoutNormal, adminHandler.SetUserDisabledHandler)
	admin.DELETE("/users/:id", timeoutNormal, adminHandler.DeleteUserHandler)
	// 身份冲突（外部认证同名账号）：集中查看与批量裁决
	admin.GET("/identity-conflicts", timeoutNormal, adminHandler.IdentityConflictsHandler)
	admin.POST("/identity-conflicts/batch-bind", timeoutNormal, adminHandler.BatchBindIdentityConflictsHandler)
	admin.POST("/identity-conflicts/batch-ignore", timeoutNormal, adminHandler.BatchIgnoreIdentityConflictsHandler)
	admin.GET("/sessions", timeoutNormal, adminHandler.SessionsHandler)
	admin.POST("/sessions/cleanup", timeoutNormal, adminHandler.CleanupSessionsHandler)
	admin.POST("/sessions/cleanup-all", timeoutNormal, adminHandler.CleanupAllZombieSessionsHandler)

	// 在线 IP 统计路由（与登录无关，依据最近请求判定在线）
	admin.GET("/online-ips", timeoutNormal, adminHandler.OnlineIPs)

	// 操作记录清空/删除路由（可能涉及批量删除，不挂 5s 超时以免误杀）
	admin.POST("/records/clear", adminHandler.ClearRecordsHandler)
	admin.POST("/records/delete", adminHandler.DeleteRecordHandler)

	// 安全事件分析路由（攻击/越权/异常请求 记录查看与分析，仅管理员）
	if sh := rt.securityHandler; sh != nil {
		admin.GET("/security/events", timeoutNormal, sh.ListEvents)
		admin.GET("/security/events/unread-summary", timeoutNormal, sh.UnreadSummary)
		admin.POST("/security/events/read", timeoutNormal, sh.MarkRead)
		admin.GET("/security/events/stats", timeoutAggregate, sh.Stats)
	}

	// 行为分析路由（下载行为 /admin/behavior-analytics，基于 operation_records 公开下载聚合）
	if h := rt.behaviorAnalyticsHandler; h != nil {
		admin.GET("/behavior-analytics/summary", timeoutAggregate, h.SummaryHandle)
		admin.GET("/behavior-analytics/trend", timeoutAggregate, h.TrendHandle)
		admin.GET("/behavior-analytics/top-files", timeoutAggregate, h.TopFilesHandle)
		admin.GET("/behavior-analytics/sources", timeoutAggregate, h.SourcesHandle)
		admin.GET("/behavior-analytics/failures", timeoutAggregate, h.FailuresHandle)
		admin.GET("/behavior-analytics/file", timeoutAggregate, h.FileDetailHandle)
		admin.GET("/behavior-analytics/heatmap", timeoutAggregate, h.HeatmapHandle)
		admin.GET("/behavior-analytics/aggregate", timeoutAggregate, h.AggregateHandle)
		admin.GET("/behavior-analytics/lifecycle", timeoutAggregate, h.LifecycleHandle)
		admin.GET("/behavior-analytics/channels", timeoutAggregate, h.ChannelsHandle)
	}

	// 客户端降级埋点统计（兼容兜底/卡顿提示的触发与用户决策，用于评估误报）
	if h := rt.telemetryHandler; h != nil {
		admin.GET("/telemetry/lite-fallback", timeoutAggregate, h.LiteFallbackStatsHandle)
		// 外部引流来源统计（按来源站点聚合访问次数、独立 IP 与热门落地路径）
		admin.GET("/telemetry/referrers", timeoutAggregate, h.ReferrerStatsHandle)
	}

	// TLS 证书上传路由（上传不挂超时）
	admin.POST("/tls/certificate", adminHandler.UploadCertHandler)
	admin.POST("/tls/private-key", adminHandler.UploadKeyHandler)

	// 网络接口列表（初始化后由设置页使用，需管理员鉴权）
	admin.GET("/network-interfaces", timeoutNormal, setupHandler.GetNetworkInterfaces)

	// 文件管理路由（列表与记录查询挂超时；真实文件移动/删除不挂）
	admin.GET("/files/list/*path", timeoutNormal, fileHandlers.ListDirectories)
	admin.POST("/files/mkdir", timeoutNormal, fileHandlers.CreateDirectoriesHandler)
	admin.POST("/files/check-dirs", timeoutNormal, fileHandlers.CheckDirectoriesHandler)
	admin.POST("/files/dir-stats", timeoutNormal, fileHandlers.DirStatsHandler)
	admin.GET("/files/download-records", timeoutNormal, fileHandlers.ListDownloadRecords)
	admin.POST("/files/move", fileHandlers.MoveFileHandler)
	admin.DELETE("/files", fileHandlers.DeleteFileHandler)

	// URL 下载任务管理路由
	admin.GET("/url-tasks", timeoutNormal, adminURLDownloadHandler.AdminListURLTasks)
	admin.POST("/url-tasks/:id/retry", timeoutNormal, adminURLDownloadHandler.AdminRetryURLTask)
	admin.DELETE("/url-tasks/:id", timeoutNormal, adminURLDownloadHandler.AdminDeleteURLTask)

	// 系统作业路由
	admin.GET("/tasks", timeoutNormal, taskHandler.ListTasks)
	admin.GET("/tasks/history", timeoutNormal, taskHandler.GetTaskHistory)
	admin.GET("/tasks/:id", timeoutNormal, taskHandler.GetTask)
	admin.POST("/tasks/:id/cancel", timeoutNormal, taskHandler.CancelTask)

	// API Key 管理路由（v3 Phase 2）
	apiKeyRoutes := admin.Group("/api-keys")
	{
		apiKeyRoutes.GET("", timeoutNormal, apiKeyHandler.ListApiKeys)
		apiKeyRoutes.POST("", timeoutNormal, apiKeyHandler.CreateApiKey)
		apiKeyRoutes.GET("/:id", timeoutNormal, apiKeyHandler.GetApiKey)
		apiKeyRoutes.PUT("/:id", timeoutNormal, apiKeyHandler.UpdateApiKey)
		apiKeyRoutes.PUT("/:id/status", timeoutNormal, apiKeyHandler.UpdateApiKeyStatus)
		apiKeyRoutes.DELETE("/:id", timeoutNormal, apiKeyHandler.DeleteApiKey)
	}

	// 文件索引管理路由（v3 Phase 0，仅保留管理端专用路由）
	indexRoutes := admin.Group("/index")
	{
		indexRoutes.GET("/records", timeoutNormal, indexHandler.ListRecords)
		indexRoutes.GET("/stats", timeoutAggregate, indexHandler.GetStats)
		indexRoutes.POST("/check", timeoutNormal, indexHandler.TriggerConsistencyCheck)
		indexRoutes.DELETE("/records/:id", timeoutNormal, indexHandler.DeleteRecord)

		// v3 Phase 1 — 衍生功能
		indexRoutes.GET("/duplicates", timeoutNormal, indexHandler.ListDuplicates)
		indexRoutes.POST("/duplicates/:id/keep", timeoutNormal, indexHandler.KeepDuplicate)
		indexRoutes.PUT("/records/:id/notes", timeoutNormal, indexHandler.UpdateNotes)
		indexRoutes.GET("/dependencies", timeoutNormal, depHandler.ListDependencies)
		indexRoutes.POST("/dependencies", timeoutNormal, depHandler.CreateDependency)
		indexRoutes.GET("/records/:id/dependencies", timeoutNormal, depHandler.GetDependenciesByRecord)
		indexRoutes.DELETE("/dependencies/:id", timeoutNormal, depHandler.DeleteDependency)
	}

	// Open API 调用统计（v3 Phase 3，聚合查询）
	admin.GET("/open-api/stats", timeoutAggregate, rt.openAPIStatsHandler.GetStats)
	// API Key 调用审计明细（按 Key / 结果 / 时间等条件分页查询）
	admin.GET("/open-api/call-logs", timeoutNormal, rt.apiKeyCallHandler.ListCalls)
	// API Key 调用聚合（按 Key 维度 + 时间序列，聚合下推到 SQL）
	admin.GET("/open-api/call-logs/aggregate", timeoutAggregate, rt.apiKeyCallHandler.AggregateCalls)
	// Open API 可授予的接口权限目录（供 API Key 创建时分组勾选）
	admin.GET("/open-api/scopes", timeoutNormal, rt.openAPIHandler.GetScopeCatalog)

	// 日志查看（后端日志文件列表与增量读取；SSE 实时推送不挂超时）
	if lh := rt.logHandler; lh != nil {
		admin.GET("/logs/files", timeoutNormal, lh.Files)
		admin.GET("/logs/tail", timeoutNormal, lh.Tail)
		admin.GET("/logs/stream", lh.Stream)
	}

	// 服务器资源监控
	resourceRoutes := admin.Group("/resource")
	{
		resourceRoutes.GET("/snapshot", timeoutAggregate, rt.resourceHandler.Snapshot)
		resourceRoutes.GET("/history", timeoutAggregate, rt.resourceHandler.History)
		// SSE 实时推送：前端使用 fetch 流式 + Authorization 请求头解析 data: 帧（EventSource 无法携带请求头）
		resourceRoutes.GET("/stream", rt.resourceHandler.Stream)
	}
}
