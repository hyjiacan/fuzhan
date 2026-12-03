package logchannel

import (
	"testing"

	"fuzhan/internal/constants"
)

func TestResolve(t *testing.T) {
	tests := []struct {
		path string
		want string
	}{
		// WebDAV 正式端点与别名
		{"/api/v1/webdav/files", constants.ChannelWebDAV},
		{"/webdav/public", constants.ChannelWebDAV},
		// 开放 API
		{"/api/v1/open/files/list", constants.ChannelOpenAPI},
		// MCP
		{"/api/v1/mcp", constants.ChannelMCP},
		{"/api/v1/mcp/", constants.ChannelMCP},
		// CLI 正式端点与别名
		{"/api/v1/cli", constants.ChannelCLI},
		{"/cli/search/x", constants.ChannelCLI},
		// Web 界面 API
		{"/api/v1/web/files/list", constants.ChannelWeb},
		{"/api/v1/admin/x", constants.ChannelWeb},
		// 浏览器页面入口
		{"/", constants.ChannelWeb},
		{"/share/abc", constants.ChannelWeb},
		{"/download/a.txt", constants.ChannelWeb},
		{"/lite/list", constants.ChannelWeb},
		// 静态资源不参与分流
		{"/assets/app.js", ""},
		{"/favicon.ico", ""},
		// 边界判断：不能误判为 webdav
		{"/api/v1/webdavxx", constants.ChannelWeb},
	}
	for _, tt := range tests {
		if got := Resolve(tt.path); got != tt.want {
			t.Errorf("Resolve(%q) = %q, want %q", tt.path, got, tt.want)
		}
	}
}

func TestResolveRoute(t *testing.T) {
	tests := []struct {
		path     string
		fullPath string
		want     string
	}{
		{"/api/v1/web/not-exist", "", constants.ChannelUnmatched},
		{"/assets/app.js", "", ""},
		{"/api/v1/mcp", "/api/v1/mcp", constants.ChannelMCP},
	}
	for _, tt := range tests {
		if got := ResolveRoute(tt.path, tt.fullPath); got != tt.want {
			t.Errorf("ResolveRoute(%q, %q) = %q, want %q", tt.path, tt.fullPath, got, tt.want)
		}
	}
}
