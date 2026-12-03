package constants

// 渠道标识：用于访问日志分流、在线 IP 统计与安全事件归类。
// 全仓渠道判定统一以本文件常量为唯一来源，禁止再散布路径前缀字符串。
const (
	ChannelWeb       = "web"
	ChannelCLI       = "cli"
	ChannelMCP       = "mcp"
	ChannelOpenAPI   = "openapi"
	ChannelWebDAV    = "webdav"
	ChannelFTP       = "ftp"
	ChannelUnmatched = "unmatched"
)
