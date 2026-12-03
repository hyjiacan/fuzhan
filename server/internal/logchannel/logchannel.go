// Package logchannel 提供统一的请求渠道解析，是访问日志分流、在线 IP 统计
// 与安全事件归类的唯一判定入口。仅依赖 constants，避免与其他包形成循环引用。
package logchannel

import (
	"strings"

	"fuzhan/internal/constants"
)

// hasPrefix 判断 path 是否命中前缀 prefix，并做边界判断：
// 即 path 等于 prefix，或以 "prefix/" 开头，避免 /api/v1/webdavxx 误判为 webdav。
func hasPrefix(path, prefix string) bool {
	if path == prefix {
		return true
	}
	return strings.HasPrefix(path, prefix+"/")
}

// Resolve 返回请求路径所属渠道；别名与正式端点归入同一渠道。
// 返回空字符串表示既不是 API 也不是页面入口（如静态资源），调用方应跳过日志分流。
// 匹配顺序固定为长前缀优先：webdav → openapi → mcp → cli → web。
func Resolve(path string) string {
	// 1. WebDAV：正式端点与顶层别名同属 webdav。
	if hasPrefix(path, constants.WebDAVPathPrefix) || hasPrefix(path, constants.WebDAVAliasPathPrefix) {
		return constants.ChannelWebDAV
	}
	// 2. 开放 API。
	if hasPrefix(path, constants.OpenAPIPathPrefix) {
		return constants.ChannelOpenAPI
	}
	// 3. MCP。
	if hasPrefix(path, constants.MCPPathPrefix) {
		return constants.ChannelMCP
	}
	// 4. CLI：正式端点与顶层快捷入口同属 cli。
	if hasPrefix(path, constants.CLIPathPrefix) || hasPrefix(path, constants.CLIAliasPathPrefix) {
		return constants.ChannelCLI
	}
	// 5. Web 界面 API。
	if hasPrefix(path, constants.WebPathPrefix) {
		return constants.ChannelWeb
	}
	// 6. 其余已注册 API 仍属 Web 界面。
	if strings.HasPrefix(path, constants.APIPathPrefix) {
		return constants.ChannelWeb
	}
	// 7. 浏览器页面入口：分享页、下载、轻量版以及根路径。
	if hasPrefix(path, constants.SharePathPrefix) ||
		hasPrefix(path, constants.DownloadAliasPathPrefix) ||
		hasPrefix(path, constants.LitePathPrefix) {
		return constants.ChannelWeb
	}
	// 根路径只能精确匹配，不能用前缀匹配（否则所有路径都会命中）。
	if path == "/" {
		return constants.ChannelWeb
	}
	// 8. 静态资源等其他路径不参与日志分流。
	return ""
}

// ResolveRoute 在 Resolve 基础上结合路由模板判断未匹配路由：
// fullPath 为空（gin 未命中任何路由）时返回 constants.ChannelUnmatched；
// Resolve 为空（静态资源等）时返回空字符串；否则返回 Resolve 结果。
func ResolveRoute(path, fullPath string) string {
	kind := Resolve(path)
	if kind == "" {
		return ""
	}
	if fullPath == "" {
		return constants.ChannelUnmatched
	}
	return kind
}
