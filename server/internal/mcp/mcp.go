// Package mcp 基于 Open API 与后台管理接口提供 MCP（Model Context Protocol）服务。
//
// 实现要点：
//   - 仅提供 streamable-HTTP 传输（挂载在 /api/v1/mcp），无 stdio；
//   - 不提供流式能力：GET 监听流直接 405，POST 响应恒为单个 JSON，避免长连接占用与代理超时；
//   - 工具直接进程内调用既有 handler，不走 HTTP 自调用，避免额外一跳；
//   - 调用者身份（API Key 的 scope / 允许路径 / Web 会话角色）由路由中间件解析后注入 context，
//     工具执行前按与 HTTP 路由一致的权限规则做前置校验。
package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"

	"fuzhan/internal/models"
	"fuzhan/internal/openapi"
	"fuzhan/internal/version"

	"github.com/gin-gonic/gin"
	mcpgo "github.com/mark3labs/mcp-go/mcp"
	mcpserver "github.com/mark3labs/mcp-go/server"
)

// Handlers 汇总 MCP 工具可进程内调用的处理器。
// 由 main 装配，避免 mcp 包反向依赖 admin / index / auth 等业务包。
type Handlers struct {
	// File 公开文件操作的 Open API handler
	File *openapi.Handler

	// 以下为管理类 handler（要求调用者具备管理员身份）
	IndexStats      gin.HandlerFunc
	TriggerScan     gin.HandlerFunc
	OpenAPIStats    gin.HandlerFunc
	ListUsers       gin.HandlerFunc
	ListTasks       gin.HandlerFunc
	GetTask         gin.HandlerFunc
	CancelTask      gin.HandlerFunc
	ListAPIKeys     gin.HandlerFunc
	CreateAPIKey    gin.HandlerFunc
	SetAPIKeyStatus gin.HandlerFunc
	DeleteAPIKey    gin.HandlerFunc
}

// toolset 持有各处理器，供 MCP 工具进程内调用。
type toolset struct {
	h Handlers
}

// NewHTTPHandler 构造 MCP streamable-HTTP 端点（http.Handler），可直接交给 gin 的 handler 转发。
// 使用无状态模式：每个请求独立处理，不维护 MCP 会话，便于与现有路由/负载均衡共存。
// 禁用流式：本服务不发送任何服务端主动消息（工具变更通知已关闭），SSE 监听流没有意义；
// 关掉后 GET 返回 405（规范允许），POST 保持普通 JSON，不会留下悬挂的长连接。
func NewHTTPHandler(h Handlers) http.Handler {
	ts := &toolset{h: h}
	s := mcpserver.NewMCPServer(
		"fuzhan",
		version.Version,
		mcpserver.WithToolCapabilities(false),
		mcpserver.WithRecovery(),
		mcpserver.WithInstructions(
			"浮栈（Fuzhan）MCP 服务，提供四组能力：\n"+
				"1) 文件操作：列表、搜索、详情、存在性、重复文件、重命名、删除（复用 Open API 的 scope 与路径授权）；\n"+
				"2) 批量整理：导出目录全部元数据（files_export）、目录规模统计（files_stats），以及批量移动 / 删除 / 写备注（支持 dry_run 预览），便于按目录结构做分类整理；\n"+
				"3) 程序管理：索引统计与扫描、用户与任务、Open API 调用统计、API Key 管理（需要管理员身份）；\n"+
				"4) 接入支持：导出 OpenAPI 文档、scope 目录与接入指南，帮助其他应用快速对接。\n"+
				"鉴权使用 Open API 的 API Key（Authorization: Bearer <keyId>:<secret>）或已登录的 Web 会话；"+
				"管理类工具要求管理员 Web 会话（role=admin），API Key 不可授予该权限。\n"+
				"文件上传与二进制下载无法通过 MCP 传输，请直接调用 Open API。",
		),
	)

	for _, t := range ts.tools() {
		s.AddTool(t.def, t.handler)
	}

	mcpServer := mcpserver.NewStreamableHTTPServer(s,
		mcpserver.WithStateLess(true),
		// 服务通常部署在反向代理之后（回环地址 + 公网 Host），
		// 该保护会误拒正常请求；访问控制由 API Key 鉴权与 IP 白名单中间件承担。
		mcpserver.WithDisableLocalhostProtection(true),
		// 非流式：GET 直接 405，POST 恒为 JSON。工具全部是请求-响应式，
		// 服务端不发通知/sampling/roots，无需保留 SSE 长连接。
		mcpserver.WithDisableStreaming(true),
	)
	return mcpServer
}

// toolDef 一个 MCP 工具的定义与处理函数。
type toolDef struct {
	def     mcpgo.Tool
	handler mcpserver.ToolHandlerFunc
}

// tools 返回全部可用的 MCP 工具。
func (t *toolset) tools() []toolDef {
	return append(append(t.fileTools(), t.adminTools()...), t.integrationTools()...)
}

// ==================== 文件操作 ====================

func (t *toolset) fileTools() []toolDef {
	return []toolDef{
		{
			def: mcpgo.NewTool("files_list",
				mcpgo.WithDescription("列出指定目录下的文件与子目录（分页）。path 形如 /rootName/subdir，缺省为根目录。"),
				mcpgo.WithReadOnlyHintAnnotation(true),
				mcpgo.WithString("path", mcpgo.Description("目录路径，形如 /rootName/subdir；省略表示列出全部根目录")),
				mcpgo.WithNumber("page", mcpgo.Description("页码，从 1 开始"), mcpgo.DefaultNumber(1)),
				mcpgo.WithNumber("page_size", mcpgo.Description("每页条数，1-100"), mcpgo.DefaultNumber(50)),
				mcpgo.WithString("sort", mcpgo.Description("排序字段"), mcpgo.Enum("name", "time", "size"), mcpgo.DefaultString("name")),
				mcpgo.WithString("order", mcpgo.Description("排序方向"), mcpgo.Enum("asc", "desc"), mcpgo.DefaultString("asc")),
			),
			handler: t.listFiles,
		},
		{
			def: mcpgo.NewTool("files_search",
				mcpgo.WithDescription("按文件名/备注关键词搜索文件，空格分隔多个关键词（全部命中）。"),
				mcpgo.WithReadOnlyHintAnnotation(true),
				mcpgo.WithString("query", mcpgo.Description("搜索关键词，多个关键词用空格分隔"), mcpgo.Required()),
				mcpgo.WithString("ext", mcpgo.Description("扩展名过滤，逗号或分号分隔，最多 10 个，如 txt,md")),
				mcpgo.WithString("root", mcpgo.Description("仅搜索指定根目录名")),
				mcpgo.WithNumber("page", mcpgo.Description("页码，从 1 开始"), mcpgo.DefaultNumber(1)),
				mcpgo.WithNumber("page_size", mcpgo.Description("每页条数，1-100"), mcpgo.DefaultNumber(50)),
			),
			handler: t.searchFiles,
		},
		{
			def: mcpgo.NewTool("files_info",
				mcpgo.WithDescription("查询单个文件的详细信息（大小、修改时间、xxh3 哈希、备注、依赖、下载次数等）。"),
				mcpgo.WithReadOnlyHintAnnotation(true),
				mcpgo.WithString("path", mcpgo.Description("文件完整路径，形如 /rootName/path/to/file"), mcpgo.Required()),
			),
			handler: t.fileInfo,
		},
		{
			def: mcpgo.NewTool("files_exists",
				mcpgo.WithDescription("按一组 xxh3 哈希批量查询文件是否存在，并返回已存在文件的位置。"),
				mcpgo.WithReadOnlyHintAnnotation(true),
				mcpgo.WithArray("xxh3",
					mcpgo.Description("xxh3 哈希列表（16 位十六进制，1-100 个）"),
					mcpgo.Required(),
					mcpgo.MinItems(1),
					mcpgo.MaxItems(100),
					mcpgo.WithStringItems(),
				),
			),
			handler: t.filesExist,
		},
		{
			def: mcpgo.NewTool("files_duplicates",
				mcpgo.WithDescription("按内容哈希查询重复文件分组（分页）。"),
				mcpgo.WithReadOnlyHintAnnotation(true),
				mcpgo.WithNumber("min_size", mcpgo.Description("最小文件大小（字节），0 表示不限制"), mcpgo.DefaultNumber(0)),
				mcpgo.WithNumber("page", mcpgo.Description("页码，从 1 开始"), mcpgo.DefaultNumber(1)),
				mcpgo.WithNumber("page_size", mcpgo.Description("每页条数，1-100"), mcpgo.DefaultNumber(50)),
			),
			handler: t.duplicates,
		},
		{
			def: mcpgo.NewTool("files_rename",
				mcpgo.WithDescription("重命名或移动文件/目录。new_name 用于同目录改名，new_path 用于移动到新路径（二者至少提供一个）。"),
				mcpgo.WithDestructiveHintAnnotation(true),
				mcpgo.WithString("path", mcpgo.Description("原路径，形如 /rootName/path/to/file"), mcpgo.Required()),
				mcpgo.WithString("new_name", mcpgo.Description("新文件名（仅同目录改名）")),
				mcpgo.WithString("new_path", mcpgo.Description("新完整路径，形如 /rootName/new/path/to/file（可跨目录）")),
			),
			handler: t.rename,
		},
		{
			def: mcpgo.NewTool("files_delete",
				mcpgo.WithDescription("删除文件或目录（目录会递归删除）。删除文件需 open_api:files:delete，删除目录需 open_api:files:delete_dir。"),
				mcpgo.WithDestructiveHintAnnotation(true),
				mcpgo.WithString("path", mcpgo.Description("待删除的路径，形如 /rootName/path/to/file"), mcpgo.Required()),
			),
			handler: t.deleteFile,
		},
		{
			def: mcpgo.NewTool("files_export",
				mcpgo.WithDescription("一次性导出目录下全部后代的元数据（不分页，含备注与下载次数），用于批量整理/分类。"+
					"默认 5000 条、最多 50000 条；超出时返回 truncated=true。"),
				mcpgo.WithReadOnlyHintAnnotation(true),
				mcpgo.WithString("path", mcpgo.Description("目录路径，形如 /rootName/subdir；省略表示全部根目录")),
				mcpgo.WithNumber("limit", mcpgo.Description("最多导出条数，1-50000"), mcpgo.DefaultNumber(5000)),
			),
			handler: t.exportFiles,
		},
		{
			def: mcpgo.NewTool("files_stats",
				mcpgo.WithDescription("汇总目录规模：文件/目录数量、总大小、扩展名分布、最大的文件与最近修改的文件。"),
				mcpgo.WithReadOnlyHintAnnotation(true),
				mcpgo.WithString("path", mcpgo.Description("目录路径，形如 /rootName/subdir；省略表示全部根目录")),
				mcpgo.WithNumber("top", mcpgo.Description("大文件/最近文件各返回条数，1-100"), mcpgo.DefaultNumber(10)),
			),
			handler: t.statsFiles,
		},
		{
			def: mcpgo.NewTool("files_batch_move",
				mcpgo.WithDescription("批量把文件或目录移动到目标目录（保持名称，目录会连同其下所有子目录与文件一起移动），单批最多 500 个，逐条独立成败。"+
					"默认 dry_run=true 只返回执行计划；确认无误后传 dry_run=false 真正执行。可用于按分类整理目录。"),
				mcpgo.WithDestructiveHintAnnotation(true),
				mcpgo.WithArray("paths",
					mcpgo.Description("待移动的文件/目录完整路径列表，形如 /rootName/path/to/file"),
					mcpgo.Required(),
					mcpgo.MinItems(1),
					mcpgo.MaxItems(500),
					mcpgo.WithStringItems(),
				),
				mcpgo.WithString("target_dir", mcpgo.Description("目标目录，形如 /rootName/category"), mcpgo.Required()),
				mcpgo.WithBoolean("dry_run", mcpgo.Description("仅返回执行计划，不实际移动"), mcpgo.DefaultBool(true)),
			),
			handler: t.batchMove,
		},
		{
			def: mcpgo.NewTool("files_batch_delete",
				mcpgo.WithDescription("批量删除文件/目录（目录递归删除），单批最多 500 个，逐条独立成败。"+
					"默认 dry_run=true 只返回影响面（含目录内子项数量）；确认后传 dry_run=false 执行。"),
				mcpgo.WithDestructiveHintAnnotation(true),
				mcpgo.WithArray("paths",
					mcpgo.Description("待删除的完整路径列表"),
					mcpgo.Required(),
					mcpgo.MinItems(1),
					mcpgo.MaxItems(500),
					mcpgo.WithStringItems(),
				),
				mcpgo.WithBoolean("dry_run", mcpgo.Description("仅预览，不实际删除"), mcpgo.DefaultBool(true)),
			),
			handler: t.batchDelete,
		},
		{
			def: mcpgo.NewTool("files_batch_notes",
				mcpgo.WithDescription("批量写入文件备注（可用作分类标签），单批最多 500 个，逐条独立成败；需 open_api:files:notes。"+
					"mode=replace 覆盖（默认，notes 可为空以清空），mode=append 追加一行。"),
				mcpgo.WithDestructiveHintAnnotation(false),
				mcpgo.WithArray("paths",
					mcpgo.Description("待更新备注的文件完整路径列表"),
					mcpgo.Required(),
					mcpgo.MinItems(1),
					mcpgo.MaxItems(500),
					mcpgo.WithStringItems(),
				),
				mcpgo.WithString("notes", mcpgo.Description("备注内容，最长 4096 字符")),
				mcpgo.WithString("mode", mcpgo.Description("写入方式"), mcpgo.Enum("replace", "append"), mcpgo.DefaultString("replace")),
				mcpgo.WithBoolean("dry_run", mcpgo.Description("仅校验，不写库"), mcpgo.DefaultBool(false)),
			),
			handler: t.batchNotes,
		},
	}
}

// ==================== 程序管理 ====================

func (t *toolset) adminTools() []toolDef {
	return []toolDef{
		{
			def: mcpgo.NewTool("admin_system_stats",
				mcpgo.WithDescription("系统运行概览：文件索引统计、Open API 调用统计与任务队列（活跃 + 最近）。需要管理员身份。"),
				mcpgo.WithReadOnlyHintAnnotation(true),
			),
			handler: t.adminSystemStats,
		},
		{
			def: mcpgo.NewTool("admin_index_scan",
				mcpgo.WithDescription("触发一次索引扫描（后台异步执行）。scope 可选 public / temp / private，默认 public。需要管理员身份。"),
				mcpgo.WithDestructiveHintAnnotation(false),
				mcpgo.WithString("scope", mcpgo.Description("扫描范围"), mcpgo.Enum("public", "temp", "private"), mcpgo.DefaultString("public")),
			),
			handler: t.adminIndexScan,
		},
		{
			def: mcpgo.NewTool("admin_list_users",
				mcpgo.WithDescription("分页查询用户列表，可按关键词、来源、创建方式、身份状态过滤。需要管理员身份。"),
				mcpgo.WithReadOnlyHintAnnotation(true),
				mcpgo.WithString("query", mcpgo.Description("按用户名/昵称模糊搜索")),
				mcpgo.WithString("source", mcpgo.Description("用户来源"), mcpgo.Enum("local", "ldap", "oauth2")),
				mcpgo.WithNumber("page", mcpgo.Description("页码，从 1 开始"), mcpgo.DefaultNumber(1)),
				mcpgo.WithNumber("page_size", mcpgo.Description("每页条数"), mcpgo.DefaultNumber(20)),
			),
			handler: t.adminListUsers,
		},
		{
			def: mcpgo.NewTool("admin_list_tasks",
				mcpgo.WithDescription("查看活跃任务与最近任务。需要管理员身份。"),
				mcpgo.WithReadOnlyHintAnnotation(true),
			),
			handler: t.adminListTasks,
		},
		{
			def: mcpgo.NewTool("admin_get_task",
				mcpgo.WithDescription("查询单个任务详情。需要管理员身份。"),
				mcpgo.WithReadOnlyHintAnnotation(true),
				mcpgo.WithNumber("id", mcpgo.Description("任务 ID"), mcpgo.Required()),
			),
			handler: t.adminGetTask,
		},
		{
			def: mcpgo.NewTool("admin_cancel_task",
				mcpgo.WithDescription("取消一个正在运行的任务。需要管理员身份。"),
				mcpgo.WithDestructiveHintAnnotation(true),
				mcpgo.WithNumber("id", mcpgo.Description("任务 ID"), mcpgo.Required()),
			),
			handler: t.adminCancelTask,
		},
		{
			def: mcpgo.NewTool("admin_api_key_list",
				mcpgo.WithDescription("分页查询 API Key 列表（不含明文密钥）。需要管理员身份。"),
				mcpgo.WithReadOnlyHintAnnotation(true),
				mcpgo.WithNumber("page", mcpgo.Description("页码，从 1 开始"), mcpgo.DefaultNumber(1)),
				mcpgo.WithNumber("page_size", mcpgo.Description("每页条数"), mcpgo.DefaultNumber(20)),
			),
			handler: t.adminAPIKeyList,
		},
		{
			def: mcpgo.NewTool("admin_api_key_create",
				mcpgo.WithDescription("为指定用户创建 Open API Key。scopes 逗号分隔（如 open_api:reader），allowed_paths 换行或逗号分隔（空表示全部），allowed_ips 为来源 IP/CIDR 白名单（空表示不限制）。"+
					"返回值中的 raw_key 只出现一次，请立即保存。需要管理员身份。"),
				mcpgo.WithDestructiveHintAnnotation(false),
				mcpgo.WithString("name", mcpgo.Description("密钥名称，便于识别用途"), mcpgo.Required()),
				mcpgo.WithNumber("user_id", mcpgo.Description("归属用户 ID"), mcpgo.Required()),
				mcpgo.WithString("scopes", mcpgo.Description("授权的 scope，逗号分隔；可先用 openapi_scopes 查看可选项"), mcpgo.DefaultString(models.ScopeOpenAPIReader)),
				mcpgo.WithString("allowed_paths", mcpgo.Description("允许访问的目录路径，换行或逗号分隔；空表示全部")),
				mcpgo.WithString("allowed_ips", mcpgo.Description("允许调用该 Key 的来源 IP 或网段（CIDR），换行或逗号分隔；空表示不限制")),
				mcpgo.WithNumber("expires_in", mcpgo.Description("有效期（秒），0 表示永不过期"), mcpgo.DefaultNumber(0)),
			),
			handler: t.adminAPIKeyCreate,
		},
		{
			def: mcpgo.NewTool("admin_api_key_set_status",
				mcpgo.WithDescription("启用或禁用某个 API Key。需要管理员身份。"),
				mcpgo.WithDestructiveHintAnnotation(true),
				mcpgo.WithNumber("id", mcpgo.Description("API Key ID"), mcpgo.Required()),
				mcpgo.WithString("status", mcpgo.Description("目标状态"), mcpgo.Enum("active", "disabled"), mcpgo.Required()),
			),
			handler: t.adminAPIKeySetStatus,
		},
		{
			def: mcpgo.NewTool("admin_api_key_delete",
				mcpgo.WithDescription("删除某个 API Key（不可恢复）。需要管理员身份。"),
				mcpgo.WithDestructiveHintAnnotation(true),
				mcpgo.WithNumber("id", mcpgo.Description("API Key ID"), mcpgo.Required()),
			),
			handler: t.adminAPIKeyDelete,
		},
	}
}

// ==================== Open API 接入支持 ====================

func (t *toolset) integrationTools() []toolDef {
	return []toolDef{
		{
			def: mcpgo.NewTool("openapi_spec",
				mcpgo.WithDescription("导出 OpenAPI 3.0 文档（JSON）。可用 path_prefix 只取某一组接口，include_components 控制是否包含 schemas。"),
				mcpgo.WithReadOnlyHintAnnotation(true),
				mcpgo.WithString("path_prefix", mcpgo.Description("仅返回以该前缀开头的接口，如 /files 或 /api/v1/open/files")),
				mcpgo.WithBoolean("include_components", mcpgo.Description("是否包含 components（schemas 等）"), mcpgo.DefaultBool(true)),
			),
			handler: t.openapiSpec,
		},
		{
			def: mcpgo.NewTool("openapi_scopes",
				mcpgo.WithDescription("列出 Open API 可授予的 scope 目录（scope、说明、分组），用于创建 API Key 时选择权限。"),
				mcpgo.WithReadOnlyHintAnnotation(true),
			),
			handler: t.openapiScopes,
		},
		{
			def: mcpgo.NewTool("openapi_integration_guide",
				mcpgo.WithDescription("生成 Open API 接入指南：服务地址、鉴权方式、scope 说明、典型调用流程与 curl 示例。"),
				mcpgo.WithReadOnlyHintAnnotation(true),
				mcpgo.WithString("language", mcpgo.Description("示例代码语言"), mcpgo.Enum("curl", "python", "go"), mcpgo.DefaultString("curl")),
			),
			handler: t.openapiGuide,
		},
	}
}

// ==================== 文件操作实现 ====================

func (t *toolset) listFiles(ctx context.Context, req mcpgo.CallToolRequest) (*mcpgo.CallToolResult, error) {
	if res := requireScope(ctx, models.ScopeOpenAPIReader); res != nil {
		return res, nil
	}
	path := strings.TrimSpace(req.GetString("path", ""))
	if path == "" {
		path = "/"
	}
	q := url.Values{}
	q.Set("page", strconv.Itoa(req.GetInt("page", 1)))
	q.Set("page_size", strconv.Itoa(req.GetInt("page_size", 50)))
	q.Set("sort", req.GetString("sort", "name"))
	q.Set("order", req.GetString("order", "asc"))

	var params gin.Params
	if path != "/" {
		params = gin.Params{{Key: "path", Value: path}}
	}
	return t.invoke(ctx, http.MethodGet, "/api/v1/open/files/list?"+q.Encode(), nil, "", params, t.h.File.ListFiles)
}

func (t *toolset) searchFiles(ctx context.Context, req mcpgo.CallToolRequest) (*mcpgo.CallToolResult, error) {
	if res := requireScope(ctx, models.ScopeOpenAPIReader); res != nil {
		return res, nil
	}
	query := strings.TrimSpace(req.GetString("query", ""))
	if query == "" {
		return mcpgo.NewToolResultError("缺少搜索关键词 query"), nil
	}
	q := url.Values{}
	q.Set("query", query)
	q.Set("page", strconv.Itoa(req.GetInt("page", 1)))
	q.Set("page_size", strconv.Itoa(req.GetInt("page_size", 50)))
	if ext := strings.TrimSpace(req.GetString("ext", "")); ext != "" {
		q.Set("ext", ext)
	}
	if root := strings.TrimSpace(req.GetString("root", "")); root != "" {
		q.Set("root", root)
	}
	return t.invoke(ctx, http.MethodGet, "/api/v1/open/files/search?"+q.Encode(), nil, "", nil, t.h.File.SearchFiles)
}

func (t *toolset) fileInfo(ctx context.Context, req mcpgo.CallToolRequest) (*mcpgo.CallToolResult, error) {
	if res := requireScope(ctx, models.ScopeFilesInfo); res != nil {
		return res, nil
	}
	path := strings.TrimSpace(req.GetString("path", ""))
	if path == "" {
		return mcpgo.NewToolResultError("缺少参数 path"), nil
	}
	return t.invoke(ctx, http.MethodGet, "/api/v1/open/files/info", nil, "",
		gin.Params{{Key: "path", Value: ensureLeadingSlash(path)}}, t.h.File.GetFileInfo)
}

func (t *toolset) filesExist(ctx context.Context, req mcpgo.CallToolRequest) (*mcpgo.CallToolResult, error) {
	if res := requireScope(ctx, models.ScopeFilesExists); res != nil {
		return res, nil
	}
	hashes := req.GetStringSlice("xxh3", nil)
	if len(hashes) == 0 {
		return mcpgo.NewToolResultError("缺少参数 xxh3（1-100 个 16 位十六进制哈希）"), nil
	}
	body, err := json.Marshal(gin.H{"xxh3": hashes})
	if err != nil {
		return mcpgo.NewToolResultError("构造请求数据失败: " + err.Error()), nil
	}
	return t.invoke(ctx, http.MethodPost, "/api/v1/open/files/exists", body, "application/json", nil, t.h.File.CheckFilesExist)
}

func (t *toolset) duplicates(ctx context.Context, req mcpgo.CallToolRequest) (*mcpgo.CallToolResult, error) {
	if res := requireScope(ctx, models.ScopeFilesDuplicates); res != nil {
		return res, nil
	}
	q := url.Values{}
	q.Set("min_size", strconv.Itoa(req.GetInt("min_size", 0)))
	q.Set("page", strconv.Itoa(req.GetInt("page", 1)))
	q.Set("page_size", strconv.Itoa(req.GetInt("page_size", 50)))
	return t.invoke(ctx, http.MethodGet, "/api/v1/open/files/duplicates?"+q.Encode(), nil, "", nil, t.h.File.ListDuplicates)
}

func (t *toolset) rename(ctx context.Context, req mcpgo.CallToolRequest) (*mcpgo.CallToolResult, error) {
	if res := requireScope(ctx, models.ScopeFilesRename); res != nil {
		return res, nil
	}
	path := strings.TrimSpace(req.GetString("path", ""))
	if path == "" {
		return mcpgo.NewToolResultError("缺少参数 path"), nil
	}
	newName := strings.TrimSpace(req.GetString("new_name", ""))
	newPath := strings.TrimSpace(req.GetString("new_path", ""))
	if newName == "" && newPath == "" {
		return mcpgo.NewToolResultError("new_name 与 new_path 至少提供一个"), nil
	}
	body, err := json.Marshal(gin.H{"path": path, "new_name": newName, "new_path": newPath})
	if err != nil {
		return mcpgo.NewToolResultError("构造请求数据失败: " + err.Error()), nil
	}
	return t.invoke(ctx, http.MethodPost, "/api/v1/open/files/rename", body, "application/json", nil, t.h.File.RenameFile)
}

func (t *toolset) deleteFile(ctx context.Context, req mcpgo.CallToolRequest) (*mcpgo.CallToolResult, error) {
	// 与路由层的 RequireAnyScope 一致：文件/目录的具体 scope 由 handler 按目标类型精确校验。
	if res := requireScope(ctx, models.ScopeFilesDelete, models.ScopeFilesDeleteDir); res != nil {
		return res, nil
	}
	path := strings.TrimSpace(req.GetString("path", ""))
	if path == "" {
		return mcpgo.NewToolResultError("缺少参数 path"), nil
	}
	q := url.Values{}
	q.Set("path", path)
	return t.invoke(ctx, http.MethodDelete, "/api/v1/open/files?"+q.Encode(), nil, "", nil, t.h.File.DeleteFile)
}

func (t *toolset) exportFiles(ctx context.Context, req mcpgo.CallToolRequest) (*mcpgo.CallToolResult, error) {
	q := url.Values{}
	if v := strings.TrimSpace(req.GetString("path", "")); v != "" {
		q.Set("path", v)
	}
	q.Set("limit", strconv.Itoa(req.GetInt("limit", 5000)))
	return t.invoke(ctx, http.MethodGet, "/api/v1/open/files/export?"+q.Encode(), nil, "", nil, t.h.File.ExportFiles)
}

func (t *toolset) statsFiles(ctx context.Context, req mcpgo.CallToolRequest) (*mcpgo.CallToolResult, error) {
	q := url.Values{}
	if v := strings.TrimSpace(req.GetString("path", "")); v != "" {
		q.Set("path", v)
	}
	q.Set("top", strconv.Itoa(req.GetInt("top", 10)))
	return t.invoke(ctx, http.MethodGet, "/api/v1/open/files/stats?"+q.Encode(), nil, "", nil, t.h.File.StatsFiles)
}

func (t *toolset) batchMove(ctx context.Context, req mcpgo.CallToolRequest) (*mcpgo.CallToolResult, error) {
	if res := requireScope(ctx, models.ScopeFilesRename); res != nil {
		return res, nil
	}
	paths, res := stringSliceArg(req, "paths")
	if res != nil {
		return res, nil
	}
	targetDir := strings.TrimSpace(req.GetString("target_dir", ""))
	if targetDir == "" {
		return mcpgo.NewToolResultError("缺少参数 target_dir"), nil
	}
	body, err := json.Marshal(gin.H{
		"paths":      paths,
		"target_dir": targetDir,
		"dry_run":    req.GetBool("dry_run", true),
	})
	if err != nil {
		return mcpgo.NewToolResultError("构造请求数据失败: " + err.Error()), nil
	}
	return t.invoke(ctx, http.MethodPost, "/api/v1/open/files/batch/move", body, "application/json", nil, t.h.File.BatchMove)
}

func (t *toolset) batchDelete(ctx context.Context, req mcpgo.CallToolRequest) (*mcpgo.CallToolResult, error) {
	// 与路由层的 RequireAnyScope 一致：文件/目录的具体 scope 由 handler 按目标类型精确校验。
	if res := requireScope(ctx, models.ScopeFilesDelete, models.ScopeFilesDeleteDir); res != nil {
		return res, nil
	}
	paths, res := stringSliceArg(req, "paths")
	if res != nil {
		return res, nil
	}
	body, err := json.Marshal(gin.H{"paths": paths, "dry_run": req.GetBool("dry_run", true)})
	if err != nil {
		return mcpgo.NewToolResultError("构造请求数据失败: " + err.Error()), nil
	}
	return t.invoke(ctx, http.MethodPost, "/api/v1/open/files/batch/delete", body, "application/json", nil, t.h.File.BatchDelete)
}

func (t *toolset) batchNotes(ctx context.Context, req mcpgo.CallToolRequest) (*mcpgo.CallToolResult, error) {
	if res := requireScope(ctx, models.ScopeFilesNotes); res != nil {
		return res, nil
	}
	paths, res := stringSliceArg(req, "paths")
	if res != nil {
		return res, nil
	}
	body, err := json.Marshal(gin.H{
		"paths":   paths,
		"notes":   req.GetString("notes", ""),
		"mode":    req.GetString("mode", "replace"),
		"dry_run": req.GetBool("dry_run", false),
	})
	if err != nil {
		return mcpgo.NewToolResultError("构造请求数据失败: " + err.Error()), nil
	}
	return t.invoke(ctx, http.MethodPost, "/api/v1/open/files/batch/notes", body, "application/json", nil, t.h.File.BatchNotes)
}

// stringSliceArg 读取字符串数组参数并去空白；缺失或为空时返回错误结果。
func stringSliceArg(req mcpgo.CallToolRequest, name string) ([]string, *mcpgo.CallToolResult) {
	raw, ok := req.GetArguments()[name]
	if !ok {
		return nil, mcpgo.NewToolResultError("缺少参数 " + name)
	}
	items, ok := raw.([]any)
	if !ok {
		return nil, mcpgo.NewToolResultError("参数 " + name + " 必须是字符串数组")
	}
	out := make([]string, 0, len(items))
	for _, item := range items {
		if s, ok := item.(string); ok && strings.TrimSpace(s) != "" {
			out = append(out, strings.TrimSpace(s))
		}
	}
	if len(out) == 0 {
		return nil, mcpgo.NewToolResultError("参数 " + name + " 不能为空")
	}
	return out, nil
}

// ==================== 程序管理实现 ====================

func (t *toolset) adminSystemStats(ctx context.Context, _ mcpgo.CallToolRequest) (*mcpgo.CallToolResult, error) {
	if res := requireAdmin(ctx); res != nil {
		return res, nil
	}
	sections := []struct {
		key   string
		fn    gin.HandlerFunc
		route string
	}{
		{"index", t.h.IndexStats, "/api/v1/web/admin/index/stats"},
		{"open_api", t.h.OpenAPIStats, "/api/v1/web/admin/open-api/stats"},
		{"tasks", t.h.ListTasks, "/api/v1/web/admin/tasks"},
	}
	merged := make(map[string]any, len(sections))
	for _, s := range sections {
		if s.fn == nil {
			continue
		}
		data, msg, err := t.call(ctx, http.MethodGet, s.route, nil, "", nil, s.fn)
		if err != nil {
			return mcpgo.NewToolResultError(err.Error()), nil
		}
		if msg != "" {
			merged[s.key] = gin.H{"error": msg}
			continue
		}
		var v any
		if err := json.Unmarshal(data, &v); err == nil {
			merged[s.key] = v
		}
	}
	return resultFromData(merged), nil
}

func (t *toolset) adminIndexScan(ctx context.Context, req mcpgo.CallToolRequest) (*mcpgo.CallToolResult, error) {
	if res := requireAdmin(ctx); res != nil {
		return res, nil
	}
	q := url.Values{}
	q.Set("scope", req.GetString("scope", "public"))
	return t.invoke(ctx, http.MethodPost, "/api/v1/web/admin/index/scan?"+q.Encode(), nil, "", nil, t.h.TriggerScan)
}

func (t *toolset) adminListUsers(ctx context.Context, req mcpgo.CallToolRequest) (*mcpgo.CallToolResult, error) {
	if res := requireAdmin(ctx); res != nil {
		return res, nil
	}
	q := url.Values{}
	q.Set("page", strconv.Itoa(req.GetInt("page", 1)))
	q.Set("page_size", strconv.Itoa(req.GetInt("page_size", 20)))
	if v := strings.TrimSpace(req.GetString("query", "")); v != "" {
		q.Set("query", v)
	}
	if v := strings.TrimSpace(req.GetString("source", "")); v != "" {
		q.Set("source", v)
	}
	return t.invoke(ctx, http.MethodGet, "/api/v1/web/admin/users?"+q.Encode(), nil, "", nil, t.h.ListUsers)
}

func (t *toolset) adminListTasks(ctx context.Context, _ mcpgo.CallToolRequest) (*mcpgo.CallToolResult, error) {
	if res := requireAdmin(ctx); res != nil {
		return res, nil
	}
	return t.invoke(ctx, http.MethodGet, "/api/v1/web/admin/tasks", nil, "", nil, t.h.ListTasks)
}

func (t *toolset) adminGetTask(ctx context.Context, req mcpgo.CallToolRequest) (*mcpgo.CallToolResult, error) {
	if res := requireAdmin(ctx); res != nil {
		return res, nil
	}
	id, ok := req.GetArguments()["id"]
	if !ok {
		return mcpgo.NewToolResultError("缺少参数 id"), nil
	}
	return t.invoke(ctx, http.MethodGet, "/api/v1/web/admin/tasks/"+toIDString(id), nil, "",
		gin.Params{{Key: "id", Value: toIDString(id)}}, t.h.GetTask)
}

func (t *toolset) adminCancelTask(ctx context.Context, req mcpgo.CallToolRequest) (*mcpgo.CallToolResult, error) {
	if res := requireAdmin(ctx); res != nil {
		return res, nil
	}
	id, ok := req.GetArguments()["id"]
	if !ok {
		return mcpgo.NewToolResultError("缺少参数 id"), nil
	}
	return t.invoke(ctx, http.MethodPost, "/api/v1/web/admin/tasks/"+toIDString(id)+"/cancel", nil, "",
		gin.Params{{Key: "id", Value: toIDString(id)}}, t.h.CancelTask)
}

func (t *toolset) adminAPIKeyList(ctx context.Context, req mcpgo.CallToolRequest) (*mcpgo.CallToolResult, error) {
	if res := requireAdmin(ctx); res != nil {
		return res, nil
	}
	q := url.Values{}
	q.Set("page", strconv.Itoa(req.GetInt("page", 1)))
	q.Set("page_size", strconv.Itoa(req.GetInt("page_size", 20)))
	return t.invoke(ctx, http.MethodGet, "/api/v1/web/admin/api-keys?"+q.Encode(), nil, "", nil, t.h.ListAPIKeys)
}

func (t *toolset) adminAPIKeyCreate(ctx context.Context, req mcpgo.CallToolRequest) (*mcpgo.CallToolResult, error) {
	if res := requireAdmin(ctx); res != nil {
		return res, nil
	}
	name := strings.TrimSpace(req.GetString("name", ""))
	if name == "" {
		return mcpgo.NewToolResultError("缺少参数 name"), nil
	}
	args := req.GetArguments()
	userID, ok := args["user_id"]
	if !ok || toIDString(userID) == "" {
		return mcpgo.NewToolResultError("缺少参数 user_id"), nil
	}
	body, err := json.Marshal(gin.H{
		"name":          name,
		"user_id":       userID,
		"scopes":        req.GetString("scopes", models.ScopeOpenAPIReader),
		"allowed_paths": strings.TrimSpace(req.GetString("allowed_paths", "")),
		"allowed_ips":   strings.TrimSpace(req.GetString("allowed_ips", "")),
		"expires_in":    req.GetInt("expires_in", 0),
	})
	if err != nil {
		return mcpgo.NewToolResultError("构造请求数据失败: " + err.Error()), nil
	}
	return t.invoke(ctx, http.MethodPost, "/api/v1/web/admin/api-keys", body, "application/json", nil, t.h.CreateAPIKey)
}

func (t *toolset) adminAPIKeySetStatus(ctx context.Context, req mcpgo.CallToolRequest) (*mcpgo.CallToolResult, error) {
	if res := requireAdmin(ctx); res != nil {
		return res, nil
	}
	id, ok := req.GetArguments()["id"]
	if !ok {
		return mcpgo.NewToolResultError("缺少参数 id"), nil
	}
	status := strings.TrimSpace(req.GetString("status", ""))
	if status == "" {
		return mcpgo.NewToolResultError("缺少参数 status"), nil
	}
	body, err := json.Marshal(gin.H{"status": status})
	if err != nil {
		return mcpgo.NewToolResultError("构造请求数据失败: " + err.Error()), nil
	}
	return t.invoke(ctx, http.MethodPut, "/api/v1/web/admin/api-keys/"+toIDString(id)+"/status", body, "application/json",
		gin.Params{{Key: "id", Value: toIDString(id)}}, t.h.SetAPIKeyStatus)
}

func (t *toolset) adminAPIKeyDelete(ctx context.Context, req mcpgo.CallToolRequest) (*mcpgo.CallToolResult, error) {
	if res := requireAdmin(ctx); res != nil {
		return res, nil
	}
	id, ok := req.GetArguments()["id"]
	if !ok {
		return mcpgo.NewToolResultError("缺少参数 id"), nil
	}
	return t.invoke(ctx, http.MethodDelete, "/api/v1/web/admin/api-keys/"+toIDString(id), nil, "",
		gin.Params{{Key: "id", Value: toIDString(id)}}, t.h.DeleteAPIKey)
}

// ==================== 接入支持实现 ====================

func (t *toolset) openapiSpec(ctx context.Context, req mcpgo.CallToolRequest) (*mcpgo.CallToolResult, error) {
	spec := openapi.GenerateOpenAPISpec()
	filtered := filterSpec(spec, strings.TrimSpace(req.GetString("path_prefix", "")), req.GetBool("include_components", true))
	return resultFromData(filtered), nil
}

func (t *toolset) openapiScopes(ctx context.Context, _ mcpgo.CallToolRequest) (*mcpgo.CallToolResult, error) {
	return resultFromData(gin.H{"scopes": models.OpenAPIScopeCatalog()}), nil
}

func (t *toolset) openapiGuide(ctx context.Context, req mcpgo.CallToolRequest) (*mcpgo.CallToolResult, error) {
	lang := req.GetString("language", "curl")
	base := baseURLFrom(ctx)
	if base == "" {
		base = "http://<your-host>:8888"
	}
	return mcpgo.NewToolResultText(buildGuide(base, lang)), nil
}

// buildGuide 生成接入指南文本。
func buildGuide(base, lang string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# 浮栈 Open API 接入指南\n\n")
	fmt.Fprintf(&b, "服务地址：%s\n\n", base)
	fmt.Fprintf(&b, "## 鉴权\n\n")
	fmt.Fprintf(&b, "- 请求头：`Authorization: Bearer <keyID>:<secret>`\n")
	fmt.Fprintf(&b, "- API Key 由管理员在「后台 → API Key」创建，创建时选择 scope 与允许路径，明文只在创建响应中出现一次。\n")
	fmt.Fprintf(&b, "- 所有数据接口都要求凭证，无匿名接口。\n\n")

	fmt.Fprintf(&b, "## 可用 scope\n\n")
	for _, item := range models.OpenAPIScopeCatalog() {
		fmt.Fprintf(&b, "- `%s`（%s）：%s\n", item.Scope, item.Group, item.Desc)
	}
	b.WriteString("\n")

	fmt.Fprintf(&b, "## 典型流程\n\n")
	fmt.Fprintf(&b, "1. `GET /api/v1/open/files/list/{path}` 浏览目录，取得文件名与路径。\n")
	fmt.Fprintf(&b, "2. `GET /api/v1/open/files/search?query=...` 按关键词检索。\n")
	fmt.Fprintf(&b, "3. `GET /api/v1/open/files/info/{path}` 查看详情；`POST /api/v1/open/files/exists` 用 xxh3 去重。\n")
	fmt.Fprintf(&b, "4. 上传：小文件 `POST /api/v1/open/files/upload`（multipart）；大文件走 `upload/init → upload/chunk → upload/finalize`。\n")
	fmt.Fprintf(&b, "5. 下载：`GET /api/v1/open/files/download/{path}`（返回二进制，?disposition=attachment 强制下载）。\n\n")

	switch lang {
	case "python":
		fmt.Fprintf(&b, "## Python 示例\n\n```python\nimport requests\n\nBASE = \"%s\"\nHEADERS = {\"Authorization\": \"Bearer <keyID>:<secret>\"}\n\nr = requests.get(f\"{BASE}/api/v1/open/files/list/docs\", headers=HEADERS, params={\"page\": 1, \"page_size\": 20}, timeout=30)\nr.raise_for_status()\nprint(r.json()[\"data\"][\"files\"])\n\nwith open(\"report.pdf\", \"rb\") as f:\n    r = requests.post(\n        f\"{BASE}/api/v1/open/files/upload\",\n        headers=HEADERS,\n        data={\"path\": \"/docs\", \"overwrite\": \"false\"},\n        files={\"file\": (\"report.pdf\", f, \"application/pdf\")},\n        timeout=300,\n    )\nr.raise_for_status()\nprint(r.json())\n```\n", base)
	case "go":
		fmt.Fprintf(&b, "## Go 示例\n\n```go\npackage main\n\nimport (\n\t\"encoding/json\"\n\t\"fmt\"\n\t\"net/http\"\n\t\"net/url\"\n)\n\nfunc main() {\n\tbase := \"%s\"\n\tu := base + \"/api/v1/open/files/list/docs?\" + url.Values{\"page\": {\"1\"}, \"page_size\": {\"20\"}}.Encode()\n\treq, _ := http.NewRequest(http.MethodGet, u, nil)\n\treq.Header.Set(\"Authorization\", \"Bearer <keyID>:<secret>\")\n\tresp, err := http.DefaultClient.Do(req)\n\tif err != nil {\n\t\tpanic(err)\n\t}\n\tdefer resp.Body.Close()\n\tvar out map[string]any\n\tjson.NewDecoder(resp.Body).Decode(&out)\n\tfmt.Println(out[\"data\"])\n}\n```\n", base)
	default:
		fmt.Fprintf(&b, "## curl 示例\n\n```bash\n# 浏览目录\ncurl -H 'Authorization: Bearer <keyID>:<secret>' \\\n  '%s/api/v1/open/files/list/docs?page=1&page_size=20'\n\n# 搜索\ncurl -H 'Authorization: Bearer <keyID>:<secret>' \\\n  '%s/api/v1/open/files/search?query=report&ext=pdf'\n\n# 上传\ncurl -H 'Authorization: Bearer <keyID>:<secret>' \\\n  -F 'file=@report.pdf' -F 'path=/docs' -F 'overwrite=false' \\\n  '%s/api/v1/open/files/upload'\n\n# 下载\ncurl -H 'Authorization: Bearer <keyID>:<secret>' -OJ \\\n  '%s/api/v1/open/files/download/docs/report.pdf'\n```\n", base, base, base, base)
	}

	fmt.Fprintf(&b, "\n## 文档\n\n- OpenAPI 文档：`GET /api/v1/open/openapi.json`\n- 交互式文档：`%s/scalar.html`\n- 也可直接调用本 MCP 的 `openapi_spec` 工具获取机器可读的定义。\n", base)
	return b.String()
}

// filterSpec 按路径前缀裁剪 OpenAPI 文档，避免整份文档过大占用模型上下文。
func filterSpec(spec map[string]any, prefix string, includeComponents bool) map[string]any {
	out := make(map[string]any, len(spec))
	for k, v := range spec {
		if k == "paths" || k == "components" {
			continue
		}
		out[k] = v
	}

	paths, _ := spec["paths"].(map[string]any)
	filtered := make(map[string]any, len(paths))
	keys := make([]string, 0, len(paths))
	for p := range paths {
		keys = append(keys, p)
	}
	sort.Strings(keys)
	for _, p := range keys {
		if prefix == "" || strings.HasPrefix(p, prefix) || strings.HasPrefix("/api/v1/open"+p, prefix) {
			filtered[p] = paths[p]
		}
	}
	out["paths"] = filtered

	if includeComponents {
		if c, ok := spec["components"]; ok {
			out["components"] = c
		}
	}
	return out
}

// ==================== 调用与结果转换 ====================

// invoke 进程内执行 handler 并把统一响应信封转换为 MCP 工具结果。
func (t *toolset) invoke(ctx context.Context, method, target string, body []byte, contentType string,
	params gin.Params, fn gin.HandlerFunc) (*mcpgo.CallToolResult, error) {
	if fn == nil {
		return mcpgo.NewToolResultError("该工具在当前部署中不可用"), nil
	}
	data, msg, err := t.call(ctx, method, target, body, contentType, params, fn)
	if err != nil {
		return mcpgo.NewToolResultError(err.Error()), nil
	}
	if msg != "" {
		return mcpgo.NewToolResultError(msg), nil
	}
	var v any
	if len(data) > 0 {
		if err := json.Unmarshal(data, &v); err == nil {
			return resultFromData(v), nil
		}
		return mcpgo.NewToolResultText(string(data)), nil
	}
	return mcpgo.NewToolResultText("操作成功"), nil
}

// call 执行 handler 并拆解统一响应信封，返回 data 与错误消息（成功时 msg 为空）。
func (t *toolset) call(ctx context.Context, method, target string, body []byte, contentType string,
	params gin.Params, fn gin.HandlerFunc) (json.RawMessage, string, error) {
	res, err := openapi.InvokeHandler(ctx, method, target, body, contentType, params, fn)
	if err != nil {
		return nil, "", err
	}

	var env struct {
		Success bool            `json:"success"`
		Code    int             `json:"code"`
		Message string          `json:"message"`
		Data    json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(res.Body, &env); err != nil {
		// 非统一信封（理论上不会发生）：直接回传原始响应体。
		return res.Body, "", nil
	}
	if !env.Success {
		if env.Message == "" {
			return nil, fmt.Sprintf("调用失败（HTTP %d）", res.Status), nil
		}
		return nil, env.Message, nil
	}
	return env.Data, "", nil
}

// resultFromData 把结构化数据包装为 MCP 工具结果（同时提供 structuredContent 与 JSON 文本）。
func resultFromData(data any) *mcpgo.CallToolResult {
	fallback, err := json.Marshal(data)
	if err != nil {
		return mcpgo.NewToolResultText(fmt.Sprint(data))
	}
	if m, ok := data.(map[string]any); ok {
		return mcpgo.NewToolResultStructured(m, string(fallback))
	}
	return mcpgo.NewToolResultText(string(fallback))
}

// requireScope 校验调用者具备 required 中任一 scope；不满足时返回错误结果。
func requireScope(ctx context.Context, required ...string) *mcpgo.CallToolResult {
	caller, ok := openapi.CallerFromContext(ctx)
	if !ok {
		return mcpgo.NewToolResultError("缺少调用者身份，请使用 API Key 访问")
	}
	if caller.HasAnyScope(required...) {
		return nil
	}
	return mcpgo.NewToolResultError("权限不足，需要 scope 之一: " + strings.Join(required, ", "))
}

// requireAdmin 校验调用者为管理员（Web 会话 admin 角色）或具备 open_api:admin scope。
func requireAdmin(ctx context.Context) *mcpgo.CallToolResult {
	caller, ok := openapi.CallerFromContext(ctx)
	if !ok {
		return mcpgo.NewToolResultError("缺少调用者身份，请使用 API Key 或管理员 Web 会话访问")
	}
	if strings.EqualFold(caller.Role, "admin") || caller.HasScope(models.ScopeOpenAPIAdmin) {
		return nil
	}
	return mcpgo.NewToolResultError("权限不足：管理工具需要管理员 Web 会话或 open_api:admin scope")
}

// ensureLeadingSlash 保证路径以 / 开头（*path 参数既接受带前导斜杠也接受裸路径）。
func ensureLeadingSlash(p string) string {
	if strings.HasPrefix(p, "/") {
		return p
	}
	return "/" + p
}

// toIDString 把 JSON 数字/字符串形式的 ID 统一转成路径参数文本。
func toIDString(v any) string {
	switch n := v.(type) {
	case string:
		return strings.TrimSpace(n)
	case float64:
		return strconv.FormatInt(int64(n), 10)
	case int:
		return strconv.Itoa(n)
	case json.Number:
		return n.String()
	default:
		return ""
	}
}

// ==================== 请求基地址 ====================

type baseURLContextKey struct{}

// ContextWithBaseURL 把客户端访问服务时使用的基地址写入上下文（用于生成接入示例）。
func ContextWithBaseURL(ctx context.Context, baseURL string) context.Context {
	return context.WithValue(ctx, baseURLContextKey{}, baseURL)
}

// baseURLFrom 读取上下文中的基地址。
func baseURLFrom(ctx context.Context) string {
	base, _ := ctx.Value(baseURLContextKey{}).(string)
	return base
}
