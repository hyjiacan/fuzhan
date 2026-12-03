package constants

// 请求路径前缀常量：作为按渠道归类日志与请求的唯一来源，
// 避免路径字符串散落在路由与中间件中导致判定不一致。

const (
	// WebDAVPathPrefix WebDAV 统一端点的挂载前缀。
	WebDAVPathPrefix = "/api/v1/webdav"
	// WebDAVAliasPathPrefix 是 WebDAV 顶层别名路由前缀
	WebDAVAliasPathPrefix = "/webdav"
	// OpenAPIPathPrefix 开放 API 前缀。
	OpenAPIPathPrefix = "/api/v1/open"
	// APIPathPrefix HTTP API 前缀。
	APIPathPrefix = "/api/"
	// WebPathPrefix Web 界面 API 前缀。
	WebPathPrefix = "/api/v1/web"
	// CLIPathPrefix CLI 正式端点前缀。
	CLIPathPrefix = "/api/v1/cli"
	// CLIAliasPathPrefix CLI 顶层快捷入口前缀。
	CLIAliasPathPrefix = "/cli"
	// MCPPathPrefix MCP 服务前缀。
	MCPPathPrefix = "/api/v1/mcp"
	// DownloadAliasPathPrefix 下载快捷入口前缀。
	DownloadAliasPathPrefix = "/download"
	// SharePathPrefix 分享页前缀。
	SharePathPrefix = "/share"
	// LitePathPrefix 轻量版入口前缀。
	LitePathPrefix = "/lite"
)
