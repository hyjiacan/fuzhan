// Package api 系统配置管理 HTTP 接口（配置读取/保存/LDAP、OAuth2 连通性测试）。
// 隶属 appconfig 领域：配置结构与读写核心在 appconfig 包，本包仅做接口层，
// 因依赖 auth/resource（二者反向依赖 appconfig）不能并入 appconfig 包本身。
package api

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	appconfig "fuzhan/internal/appconfig"
	"fuzhan/internal/auth"
	"fuzhan/internal/branding"
	"fuzhan/internal/middleware"
	"fuzhan/internal/resource"
	"fuzhan/internal/utils"
	"fuzhan/internal/webhook"
	"github.com/gin-gonic/gin"
)

// ListPartitions 返回本机磁盘分区列表（含总容量/剩余容量），供设置页共享目录选择存储分区。
func (h *Handler) ListPartitions(c *gin.Context) {
	utils.HandleSuccess(c, http.StatusOK, "", resource.ListPartitions())
}

// GetOptions 处理 /api/v1/web/options 接口（公开配置信息）。
// 该接口在强制登录白名单内、匿名可访问，因此只下发登录页渲染所需的最小字段集：
// 站点名称、注册/强制登录开关、验证码状态，以及服务端对本次请求的登录态判定。
// 业务配置（存储开关、上传限制、下载限流、预览 MIME 表、FTP/WebDAV/OpenAPI 等）
// 一律不在本接口下发，登录后由受保护的 GET /api/v1/web/config 按需获取。
func (h *Handler) GetOptions(c *gin.Context) {
	utils.HandleSuccess(c, http.StatusOK, "", gin.H{
		"app":     buildAppOptions(),
		"account": buildAccountOptions(c),
		// 登录态判定：前端据此决定是否还需请求 /auth/user 与 /config
		//（未登录时 /auth/user 必然 401，属无意义请求）
		"authenticated": middleware.HasValidCredential(c),
	})
}

// buildAppOptions 站点基础信息（登录页展示用）
func buildAppOptions() gin.H {
	current := appconfig.GetConfig().App
	return gin.H{
		"name":        current.Name,
		"logo_url":    branding.URL(current.Logo),
		"favicon_url": branding.URL(current.Favicon),
	}
}

// buildAccountOptions 账号相关公开配置（登录/注册入口与验证码状态）。
func buildAccountOptions(c *gin.Context) gin.H {
	currentConfig := appconfig.GetConfig()
	usernamePolicy := currentConfig.Account.UsernamePolicy.Effective()
	passwordPolicy := currentConfig.Account.PasswordPolicy.Effective()
	return gin.H{
		// 注册开关：登录/注册入口据此决定是否展示「立即注册」
		"allow_registration": currentConfig.Account.AllowRegistration,
		// 强制登录开关：前端据此决定首次加载前移登录页、路由守卫与下载链接是否附带 token
		"require_login": currentConfig.Account.RequireLogin,
		// 登录/注册图形验证码：mode/trigger_after 为配置；required 按当前请求 IP 的失败次数动态计算
		"captcha": gin.H{
			"mode":          currentConfig.Account.Captcha.Mode,
			"trigger_after": currentConfig.Account.Captcha.TriggerAfter,
			"required":      auth.CaptchaRequired(utils.GetClientIP(c)),
		},
		// 用户名/密码强度策略：前端据此在所有设密入口生成输入提示并执行同规则校验，
		// hint 由后端统一生成，保证前后端文案与规则一致。
		"username_policy": gin.H{
			"min_length": usernamePolicy.MinLength,
			"max_length": usernamePolicy.MaxLength,
			"charset":    usernamePolicy.Charset,
			"hint":       usernamePolicy.Hint(),
		},
		"password_policy": gin.H{
			"min_length":        passwordPolicy.MinLength,
			"max_length":        passwordPolicy.MaxLength,
			"require_uppercase": passwordPolicy.RequireUppercase,
			"require_lowercase": passwordPolicy.RequireLowercase,
			"require_digit":     passwordPolicy.RequireDigit,
			"require_special":   passwordPolicy.RequireSpecial,
			"forbid_username":   passwordPolicy.ForbidUsername,
			"hint":              passwordPolicy.Hint(),
		},
	}
}

// GetRuntimeConfig 处理 GET /api/v1/web/runtime-config 接口（完整运行时配置）。
// 该路由挂载在 web 组（组级 LoginGate）：强制登录开启时匿名请求已被拦截，
// 未开启强制登录时匿名访客同样需要该配置（上传目录选择、URL 上传、预览等），
// 因此 handler 内无需判断登录态。
// 与管理员侧的 GET /api/v1/web/config（管理配置）不同，本接口面向 Web 界面所有访问者。
func (h *Handler) GetRuntimeConfig(c *gin.Context) {
	currentConfig := appconfig.GetConfig()

	// 共享目录列表（名称 + 是否允许上传），供上传面板选择目标目录
	rootDirs := make([]gin.H, len(currentConfig.Storage.Public.RootDirs))
	for i, dir := range currentConfig.Storage.Public.RootDirs {
		// 从路径提取最后一段作为显示名称
		name := dir.Path
		if idx := strings.LastIndexAny(name, "/\\"); idx >= 0 {
			name = name[idx+1:]
		}
		rootDirs[i] = gin.H{
			"name":           name,
			"upload_enabled": dir.UploadAllowed(),
		}
	}

	resp := gin.H{
		"app":       buildAppOptions(),
		"account":   buildAccountOptions(c),
		"root_dirs": rootDirs,
		"private_storage": gin.H{
			"enabled": currentConfig.Storage.Private.Enabled,
		},
		"temp_files": gin.H{
			"enabled": currentConfig.Storage.Temp.Enabled,
		},
		"ftp": gin.H{
			"enabled": currentConfig.Server.FTP.Enabled,
			"port":    currentConfig.Server.FTP.Port,
		},
		"ftps": gin.H{
			"enabled": currentConfig.Server.FTPS.Enabled,
			"port":    currentConfig.Server.FTPS.Port,
		},
		"webdav": gin.H{
			"enabled":         currentConfig.Server.WebDAV.Enabled,
			"public_username": currentConfig.Account.Anonymous.Username,
		},
		"upload": gin.H{
			"chunk_size":    currentConfig.Upload.ChunkSize,
			"max_file_size": currentConfig.Upload.MaxFileSize,
			"url_upload": gin.H{
				"enabled":              currentConfig.Upload.URLUpload.Enabled,
				"insecure_skip_verify": currentConfig.Upload.URLUpload.InsecureSkipVerify,
				"max_concurrent":       currentConfig.Upload.URLUpload.MaxConcurrent,
				"max_retries":          currentConfig.Upload.URLUpload.MaxRetries,
				"max_size":             currentConfig.Upload.URLUpload.MaxSize,
			},
		},
		"download": gin.H{
			"rate_limit": gin.H{
				"window_minutes": currentConfig.Download.RateLimit.WindowMinutes,
				"max_requests":   currentConfig.Download.RateLimit.MaxRequests,
				"lock_after":     currentConfig.Download.RateLimit.LockAfter,
				"lock_minutes":   currentConfig.Download.RateLimit.LockMinutes,
			},
		},
		"preview": buildPreviewOptions(currentConfig.Preview),
		// 用户自定义 MIME 表：供前端文件列表「是否可预览」判定与后端预览识别口径一致
		"mime_table": currentConfig.MimeTable,
		"open_api": gin.H{
			"enabled": currentConfig.OpenAPI.Enabled,
		},
		// MCP 仅暴露开关：客户端接入地址、鉴权方式等均由 Open API 配置决定
		"mcp": gin.H{
			"enabled": currentConfig.MCP.Enabled,
		},
		// 文件名检索建议开关：分词关闭时前端不应再请求自动补全/纠错/相关词
		"search": gin.H{
			"suggest_enabled": currentConfig.Index.EffectiveIndexSegmenter() != appconfig.SegmenterOff,
		},
	}
	utils.HandleSuccess(c, http.StatusOK, "", resp)
}

// buildPreviewOptions 构造配置的预览节点：全局开关 + 各分组生效配置（已解析默认值）
// + 内置默认表 defaults（供前端设置页「恢复默认」使用），与前端 config/preview.js 的消费结构保持一致。
// 后端是预览类型默认值的唯一来源，前端不内置默认表。
func buildPreviewOptions(p appconfig.PreviewConfig) gin.H {
	groups := gin.H{}
	defaults := gin.H{}
	for _, name := range []string{"image", "text", "audio", "video", "document", "custom"} {
		groups[name] = gin.H{
			"enabled": p.IsGroupEnabled(name),
			"mimes":   p.GroupMimes(name),
			"exts":    p.GroupExts(name),
		}
		// custom 组默认关闭，其余内置分组默认开启
		defaults[name] = gin.H{
			"enabled": name != "custom",
			"mimes":   utils.DefaultPreviewGroupMimes(name),
			"exts":    utils.DefaultPreviewGroupExts(name),
		}
	}
	return gin.H{"enabled": p.IsEnabled(), "groups": groups, "defaults": defaults}
}

// applyPreviewGroup 将提交的预览分组 DTO 合入全局配置：指针字段未提交（nil）沿用当前生效值，
// 显式提交（含空串）按提交值生效。
func applyPreviewGroup(dst *appconfig.PreviewGroupConfig, src appconfig.PreviewGroupDTO, key string, updates appconfig.ConfigUpdates) {
	if src.Enabled != nil {
		dst.Enabled = src.Enabled
		updates.Add(key+".enabled", *src.Enabled)
	}
	if src.Mimes != nil {
		dst.Mimes = src.Mimes
		updates.Add(key+".mimes", *src.Mimes)
	}
	if src.Exts != nil {
		dst.Exts = src.Exts
		updates.Add(key+".exts", *src.Exts)
	}
}

// Handler 系统配置处理器
type Handler struct{}

// NewHandler 创建配置处理器实例
func NewHandler() *Handler {
	return &Handler{}
}

// GetConfig 获取当前配置
func (h *Handler) GetConfig(c *gin.Context) {
	resp := appconfig.GlobalConfig.ToDTO()
	utils.HandleSuccess(c, http.StatusOK, "", resp)
}

// SaveConfigRequest 保存配置请求
// 字段名与前端设置页提交内容严格一致，避免保存时覆盖未提交的配置项。
type SaveConfigRequest struct {
	App               appconfig.AppConfigDTO       `json:"app"`
	Account           appconfig.AccountResponse    `json:"account"`
	Server            appconfig.ServerResponse     `json:"server"`
	Database          appconfig.DatabaseConfigDTO  `json:"database"`
	RootDirs          []appconfig.RootDirConfig    `json:"root_dirs"`
	AllowedExtensions []string                     `json:"allowed_extensions"`
	StorageBackend    *appconfig.StorageBackendDTO `json:"storage_backend"`
	PrivateFiles      appconfig.PrivateConfigDTO   `json:"private_files"`
	TempFiles         appconfig.TempFilesConfigDTO `json:"temp_files"`
	Upload            appconfig.UploadConfigDTO    `json:"upload"`
	Download          appconfig.DownloadConfigDTO  `json:"download"`
	DDos              appconfig.DDosConfigDTO      `json:"ddos"`
	Preview           appconfig.PreviewConfigDTO   `json:"preview"`
	MimeTable         map[string]string            `json:"mime_table"`
	OpenApi           *appconfig.OpenApiConfigDTO  `json:"open_api"`
	Mcp               *appconfig.McpConfigDTO      `json:"mcp"`
	Index             appconfig.IndexConfigDTO     `json:"index"`
	Resource          appconfig.ResourceConfigDTO  `json:"resource"`
	Security          appconfig.SecurityConfigDTO  `json:"security"`
	Auth              appconfig.AuthConfigDTO      `json:"auth"`
	Webhook           *appconfig.WebhookConfigDTO  `json:"webhook"`
	Logs              appconfig.LogsConfigDTO      `json:"logs"`
}

// validateRootDirNames 校验共享目录名（路径最后一段）：不得与系统保留命名空间
// （私有存储/临时文件）冲突，且不得重名（Windows 下大小写不敏感）。
// 返回空串表示通过，否则返回可直接展示给用户的错误信息。
func validateRootDirNames(dirs []appconfig.RootDirConfig) string {
	seen := make(map[string]string, len(dirs))
	for _, dir := range dirs {
		p := dir.Path
		if p == "" {
			p = dir.FullPath
		}
		name := filepath.Base(p)
		if name == "" || name == "." || name == string(filepath.Separator) {
			// 路径本身非法时由后续逻辑处理，这里只关注名称冲突
			continue
		}
		if reason := appconfig.ReservedRootNameReason(name); reason != "" {
			return "根目录名称 \"" + name + "\" 与系统保留命名空间（" + reason + "）冲突，请修改目录路径的最后一段"
		}
		key := strings.ToLower(name)
		if prev, dup := seen[key]; dup {
			return "根目录名称重复：\"" + name + "\"（" + prev + " 与 " + p + "），请确保每个共享目录的路径最后一段唯一"
		}
		seen[key] = p
	}
	return ""
}

func (h *Handler) SaveConfig(c *gin.Context) {
	body, err := io.ReadAll(c.Request.Body)
	if err != nil {
		utils.HandleBadRequest(c, "读取请求数据失败: "+err.Error(), nil)
		return
	}

	var req SaveConfigRequest
	if err := json.Unmarshal(body, &req); err != nil {
		utils.HandleBadRequest(c, "请求数据格式错误: "+err.Error(), nil)
		return
	}

	// 解析原始 JSON 以检测哪些配置节被显式提交。
	// 前端只提交设置页展示的子集，未提交的配置项必须保持原值，绝不能重置为空。
	var raw map[string]json.RawMessage
	_ = json.Unmarshal(body, &raw)
	present := func(key string) bool {
		_, ok := raw[key]
		return ok
	}
	// 同名冲突处理方式为 auth 的嵌套字段：前端未提交时必须保留现值，
	// 避免仅修改 LDAP/OAuth2 配置时把管理员选择的 admin 重置为默认值。
	// LDAP / OAuth2 同理：只写回实际提交的子节点，避免部分提交把另一套认证配置清空。
	identityConflictModePresent := false
	ldapPresent := false
	oauth2Present := false
	if rawAuth, ok := raw["auth"]; ok {
		var authRaw map[string]json.RawMessage
		if json.Unmarshal(rawAuth, &authRaw) == nil {
			_, identityConflictModePresent = authRaw["identity_conflict_mode"]
			_, ldapPresent = authRaw["ldap"]
			_, oauth2Present = authRaw["oauth2"]
		}
	}

	// 用户名/密码策略为 account 的嵌套节点：未提交时保留现值，
	// 避免只修改注册开关时把已有策略重置为默认值。
	var pendingUsernamePolicy *appconfig.UsernamePolicyConfig
	var pendingPasswordPolicy *appconfig.PasswordPolicyConfig
	if rawAccount, ok := raw["account"]; ok {
		var accountRaw map[string]json.RawMessage
		if json.Unmarshal(rawAccount, &accountRaw) == nil {
			if _, ok := accountRaw["username_policy"]; ok {
				policy := appconfig.UsernamePolicyConfig{
					MinLength: req.Account.UsernamePolicy.MinLength,
					MaxLength: req.Account.UsernamePolicy.MaxLength,
					Charset:   req.Account.UsernamePolicy.Charset,
				}
				if msg := policy.RangeError(); msg != "" {
					utils.HandleBadRequest(c, msg, nil)
					return
				}
				policy.Charset = appconfig.NormalizeUsernameCharset(policy.Charset)
				pendingUsernamePolicy = &policy
			}
			if _, ok := accountRaw["password_policy"]; ok {
				policy := appconfig.PasswordPolicyConfig{
					MinLength:        req.Account.PasswordPolicy.MinLength,
					MaxLength:        req.Account.PasswordPolicy.MaxLength,
					RequireUppercase: req.Account.PasswordPolicy.RequireUppercase,
					RequireLowercase: req.Account.PasswordPolicy.RequireLowercase,
					RequireDigit:     req.Account.PasswordPolicy.RequireDigit,
					RequireSpecial:   req.Account.PasswordPolicy.RequireSpecial,
					ForbidUsername:   req.Account.PasswordPolicy.ForbidUsername,
				}
				if msg := policy.RangeError(); msg != "" {
					utils.HandleBadRequest(c, msg, nil)
					return
				}
				pendingPasswordPolicy = &policy
			}
		}
	}

	// 存储后端连接参数校验：切换后端后需重启服务，若参数不完整将导致下次启动失败，
	// 因此在保存前拦截，避免把不可用的配置写入文件。
	if present("storage_backend") && req.StorageBackend != nil {
		if msg := validateStorageBackend(req.StorageBackend); msg != "" {
			utils.HandleBadRequest(c, msg, nil)
			return
		}
	}

	// LDAP 连接参数校验：启用时缺地址或 Base DN 会导致认证不可用，保存前拦截
	if present("auth") {
		if msg := validateLDAPConfig(req.Auth.LDAP); msg != "" {
			utils.HandleBadRequest(c, msg, nil)
			return
		}
		// 第三方认证互斥与 provider_id 必填：前后端同时保证二选一
		if msg := appconfig.ValidateAuthConfig(req.Auth.LDAP.Enabled, req.Auth.OAuth2.Enabled, req.Auth.OAuth2.ProviderID); msg != "" {
			utils.HandleBadRequest(c, msg, nil)
			return
		}
		// 同名冲突处理方式白名单：非法值会让认证行为不确定，保存前拦截并归一化
		if identityConflictModePresent {
			if msg := appconfig.ValidateIdentityConflictMode(req.Auth.IdentityConflictMode); msg != "" {
				utils.HandleBadRequest(c, msg, nil)
				return
			}
			req.Auth.IdentityConflictMode = appconfig.NormalizeIdentityConflictMode(req.Auth.IdentityConflictMode)
		}
	}

	// 验证码模式白名单校验：非法值会导致安全功能静默失效，保存前拦截并归一化。
	// 必须在加写锁前 return，避免锁未释放。
	if present("account") && req.Account.Captcha.Mode != "" {
		mode := strings.ToLower(strings.TrimSpace(req.Account.Captcha.Mode))
		switch mode {
		case appconfig.CaptchaModeDisabled, appconfig.CaptchaModeAlways:
		case appconfig.CaptchaModeAfterN, "aftern":
			mode = appconfig.CaptchaModeAfterN
		default:
			utils.HandleBadRequest(c, "验证码模式无效，仅支持 disabled / always / after_n", nil)
			return
		}
		req.Account.Captcha.Mode = mode
	}

	// 共享目录名校验必须在加锁前完成：锁内提前返回会导致写锁泄漏，
	// 使后续所有配置保存请求永久阻塞。
	if present("root_dirs") && len(req.RootDirs) > 0 {
		if msg := validateRootDirNames(req.RootDirs); msg != "" {
			utils.HandleBadRequest(c, msg, nil)
			return
		}
	}

	// 加写锁保护配置并发修改。
	// 注意：RunOnSaveHooks 内部的钩子会通过 GetConfig 申请读锁，
	// 绝不能持写锁跨钩子执行，否则同 goroutine RWMutex 自死锁。
	appconfig.LockConfig()

	// 记录现有根目录配额，避免保存时（前端不传递配额）把配额重置为 0
	existingQuotas := map[string]int64{}
	for _, d := range appconfig.GlobalConfig.Storage.Public.RootDirs {
		existingQuotas[d.Path] = d.Quota
	}

	updates := appconfig.NewConfigUpdates()

	// —— 应用信息 ——
	if present("app") && req.App.Name != "" {
		appconfig.GlobalConfig.App.Name = req.App.Name
		updates.Add("app.name", req.App.Name)
	}

	// —— 账户配置 ——
	if present("account") {
		if req.Account.Anonymous.Username != "" {
			appconfig.GlobalConfig.Account.Anonymous.Username = req.Account.Anonymous.Username
			updates.Add("account.anonymous.username", req.Account.Anonymous.Username)
		}
		if req.Account.ReservedUsernames != nil {
			appconfig.GlobalConfig.Account.ReservedUsernames = req.Account.ReservedUsernames
			reservedList := make([]interface{}, len(req.Account.ReservedUsernames))
			for i, u := range req.Account.ReservedUsernames {
				reservedList[i] = u
			}
			updates.Add("account.reserved_usernames", reservedList)
		}
		// 注册开关：account 节提交即写入（bool 无"未设置"语义，关闭注册是合法目标状态）
		appconfig.GlobalConfig.Account.AllowRegistration = req.Account.AllowRegistration
		updates.Add("account.allow_registration", req.Account.AllowRegistration)
		// 强制登录开关：开启后 Web 界面仅登录用户可交互
		appconfig.GlobalConfig.Account.RequireLogin = req.Account.RequireLogin
		updates.Add("account.require_login", req.Account.RequireLogin)
		// 图形验证码：mode 非空才写入，避免前端未提交 captcha 时误清空已有配置；
		// trigger_after 仅接受正值，避免把阈值重置为 0/负数（<=0 运行时按默认值处理）
		if req.Account.Captcha.Mode != "" {
			appconfig.GlobalConfig.Account.Captcha.Mode = req.Account.Captcha.Mode
			updates.Add("account.captcha.mode", req.Account.Captcha.Mode)
		}
		if req.Account.Captcha.TriggerAfter > 0 {
			appconfig.GlobalConfig.Account.Captcha.TriggerAfter = req.Account.Captcha.TriggerAfter
			updates.Add("account.captcha.trigger_after", req.Account.Captcha.TriggerAfter)
		}
		// 用户名/密码策略：仅在前端显式提交对应子节点时写回，保存后立即生效（校验实时读取配置）
		if pendingUsernamePolicy != nil {
			appconfig.GlobalConfig.Account.UsernamePolicy = *pendingUsernamePolicy
			updates.Add("account.username_policy.min_length", pendingUsernamePolicy.MinLength)
			updates.Add("account.username_policy.max_length", pendingUsernamePolicy.MaxLength)
			updates.Add("account.username_policy.charset", pendingUsernamePolicy.Charset)
		}
		if pendingPasswordPolicy != nil {
			appconfig.GlobalConfig.Account.PasswordPolicy = *pendingPasswordPolicy
			updates.Add("account.password_policy.min_length", pendingPasswordPolicy.MinLength)
			updates.Add("account.password_policy.max_length", pendingPasswordPolicy.MaxLength)
			updates.Add("account.password_policy.require_uppercase", pendingPasswordPolicy.RequireUppercase)
			updates.Add("account.password_policy.require_lowercase", pendingPasswordPolicy.RequireLowercase)
			updates.Add("account.password_policy.require_digit", pendingPasswordPolicy.RequireDigit)
			updates.Add("account.password_policy.require_special", pendingPasswordPolicy.RequireSpecial)
			updates.Add("account.password_policy.forbid_username", pendingPasswordPolicy.ForbidUsername)
		}
	}

	// —— 服务器配置 ——
	if present("server") {
		if req.Server.Host != "" {
			appconfig.GlobalConfig.Server.Host = req.Server.Host
			updates.Add("server.host", req.Server.Host)
		}
		if req.Server.HTTP.Enabled || req.Server.HTTP.Port > 0 {
			appconfig.GlobalConfig.Server.HTTP.Enabled = req.Server.HTTP.Enabled
			updates.Add("server.http.enabled", req.Server.HTTP.Enabled)
		}
		if req.Server.HTTP.Port > 0 {
			appconfig.GlobalConfig.Server.HTTP.Port = req.Server.HTTP.Port
			updates.Add("server.http.port", req.Server.HTTP.Port)
		}
		if req.Server.HTTPS.Enabled || req.Server.HTTPS.Port > 0 {
			appconfig.GlobalConfig.Server.HTTPS.Enabled = req.Server.HTTPS.Enabled
			updates.Add("server.https.enabled", req.Server.HTTPS.Enabled)
		}
		if req.Server.HTTPS.Port > 0 {
			appconfig.GlobalConfig.Server.HTTPS.Port = req.Server.HTTPS.Port
			updates.Add("server.https.port", req.Server.HTTPS.Port)
		}
		if req.Server.FTP.Enabled || req.Server.FTP.Port > 0 {
			appconfig.GlobalConfig.Server.FTP.Enabled = req.Server.FTP.Enabled
			updates.Add("server.ftp.enabled", req.Server.FTP.Enabled)
		}
		if req.Server.FTP.Port > 0 {
			appconfig.GlobalConfig.Server.FTP.Port = req.Server.FTP.Port
			updates.Add("server.ftp.port", req.Server.FTP.Port)
		}
		if req.Server.FTPS.Enabled || req.Server.FTPS.Port > 0 {
			appconfig.GlobalConfig.Server.FTPS.Enabled = req.Server.FTPS.Enabled
			updates.Add("server.ftps.enabled", req.Server.FTPS.Enabled)
		}
		if req.Server.FTPS.Port > 0 {
			appconfig.GlobalConfig.Server.FTPS.Port = req.Server.FTPS.Port
			updates.Add("server.ftps.port", req.Server.FTPS.Port)
		}
		// WebDAV 端口未被前端管理，仅保存启用状态
		if req.Server.WebDAV.Enabled {
			appconfig.GlobalConfig.Server.WebDAV.Enabled = true
			updates.Add("server.webdav.enabled", true)
		} else {
			appconfig.GlobalConfig.Server.WebDAV.Enabled = false
			updates.Add("server.webdav.enabled", false)
		}
	}

	// —— 数据库 ——
	if present("database") {
		if req.Database.Driver != "" {
			appconfig.GlobalConfig.Database.Driver = req.Database.Driver
			updates.Add("database.driver", req.Database.Driver)
		}
		if req.Database.DSN != "" {
			appconfig.GlobalConfig.Database.DSN = req.Database.DSN
			updates.Add("database.dsn", req.Database.DSN)
		}
	}

	// —— 共享目录（保留既有配额）——
	if present("root_dirs") && len(req.RootDirs) > 0 {
		dirs := make([]appconfig.DirectoryConfig, len(req.RootDirs))
		fileDirs := make([]interface{}, len(req.RootDirs))
		newRootNames := map[string]string{}
		for i, dir := range req.RootDirs {
			p := dir.Path
			if p == "" {
				p = dir.FullPath
			}
			quota := existingQuotas[p]
			dirs[i] = appconfig.DirectoryConfig{
				Path:           p,
				Quota:          quota,
				AllowUpload:    appconfig.BoolPtrFalseWhenDisabled(dir.UploadEnabled),
				AllowOverwrite: dir.OverwriteEnabled,
				AllowRename:    dir.RenameEnabled,
				AllowMove:      dir.MoveEnabled,
				AllowDelete:    dir.DeleteEnabled,
			}
			fileDirs[i] = map[string]interface{}{
				"path":            p,
				"quota":           quota,
				"allow_upload":    dir.UploadEnabled,
				"allow_overwrite": dir.OverwriteEnabled,
				"allow_rename":    dir.RenameEnabled,
				"allow_move":      dir.MoveEnabled,
				"allow_delete":    dir.DeleteEnabled,
			}
			if name := filepath.Base(p); name != "" && name != "." && name != string(filepath.Separator) {
				newRootNames[name] = p
			}
		}
		appconfig.GlobalConfig.Storage.Public.RootDirs = dirs
		if len(newRootNames) > 0 {
			appconfig.RootNames = newRootNames
		}
		updates.Add("storage.public.root_dirs", fileDirs)
	}

	// —— 允许的扩展名 ——
	if present("allowed_extensions") {
		appconfig.GlobalConfig.Storage.AllowedExtensions = req.AllowedExtensions
		// 前端可能清空列表（表示允许所有扩展名），此时也必须写回空序列
		extList := make([]interface{}, len(req.AllowedExtensions))
		for i, ext := range req.AllowedExtensions {
			extList[i] = ext
		}
		updates.Add("storage.allowed_extensions", extList)
	}

	// —— 存储后端（服务启动时初始化，保存后需重启服务生效）——
	if present("storage_backend") && req.StorageBackend != nil {
		sb := req.StorageBackend
		backend := strings.TrimSpace(sb.Backend)
		if backend == "" {
			backend = appconfig.StorageBackendLocal
		}
		appconfig.GlobalConfig.Storage.Backend = backend
		updates.Add("storage.backend", backend)

		appconfig.GlobalConfig.Storage.S3 = appconfig.S3StorageConfig{
			Endpoint:  strings.TrimSpace(sb.S3.Endpoint),
			AccessKey: strings.TrimSpace(sb.S3.AccessKey),
			SecretKey: sb.S3.SecretKey,
			Bucket:    strings.TrimSpace(sb.S3.Bucket),
			Region:    strings.TrimSpace(sb.S3.Region),
			UseSSL:    sb.S3.UseSSL,
		}
		updates.Add("storage.s3.endpoint", appconfig.GlobalConfig.Storage.S3.Endpoint)
		updates.Add("storage.s3.access_key", appconfig.GlobalConfig.Storage.S3.AccessKey)
		updates.Add("storage.s3.secret_key", appconfig.GlobalConfig.Storage.S3.SecretKey)
		updates.Add("storage.s3.bucket", appconfig.GlobalConfig.Storage.S3.Bucket)
		updates.Add("storage.s3.region", appconfig.GlobalConfig.Storage.S3.Region)
		updates.Add("storage.s3.use_ssl", appconfig.GlobalConfig.Storage.S3.UseSSL)

		appconfig.GlobalConfig.Storage.OSS = appconfig.OSSStorageConfig{
			Endpoint:  strings.TrimSpace(sb.OSS.Endpoint),
			AccessKey: strings.TrimSpace(sb.OSS.AccessKey),
			SecretKey: sb.OSS.SecretKey,
			Bucket:    strings.TrimSpace(sb.OSS.Bucket),
		}
		updates.Add("storage.oss.endpoint", appconfig.GlobalConfig.Storage.OSS.Endpoint)
		updates.Add("storage.oss.access_key", appconfig.GlobalConfig.Storage.OSS.AccessKey)
		updates.Add("storage.oss.secret_key", appconfig.GlobalConfig.Storage.OSS.SecretKey)
		updates.Add("storage.oss.bucket", appconfig.GlobalConfig.Storage.OSS.Bucket)

		appconfig.GlobalConfig.Storage.WebDAV = appconfig.WebDAVStorageConfig{
			URL:      strings.TrimSpace(sb.WebDAV.URL),
			Username: sb.WebDAV.Username,
			Password: sb.WebDAV.Password,
		}
		updates.Add("storage.webdav.url", appconfig.GlobalConfig.Storage.WebDAV.URL)
		updates.Add("storage.webdav.username", appconfig.GlobalConfig.Storage.WebDAV.Username)
		updates.Add("storage.webdav.password", appconfig.GlobalConfig.Storage.WebDAV.Password)

		// —— 存储告警（内存配置即时生效，无需重启）——
		// 仅在请求显式包含 storage_backend.alert 时更新，避免旧客户端只提交
		// 存储后端字段时把告警配置重置为默认值。
		if rawSB, ok := raw["storage_backend"]; ok {
			var sbFields map[string]json.RawMessage
			if json.Unmarshal(rawSB, &sbFields) == nil {
				if _, hasAlert := sbFields["alert"]; hasAlert {
					alert := appconfig.NormalizeStorageAlertConfig(appconfig.StorageAlertConfig{
						Enabled:              sb.Alert.Enabled,
						ThresholdPercent:     sb.Alert.ThresholdPercent,
						CheckIntervalMinutes: sb.Alert.CheckIntervalMinutes,
						CooldownMinutes:      sb.Alert.CooldownMinutes,
						WebEnabled:           sb.Alert.WebEnabled,
						WebhookEnabled:       sb.Alert.WebhookEnabled,
						EmailEnabled:         sb.Alert.EmailEnabled,
						EmailRecipients:      sb.Alert.EmailRecipients,
						SMTP: appconfig.SMTPConfig{
							Host:     sb.Alert.SMTP.Host,
							Port:     sb.Alert.SMTP.Port,
							Username: sb.Alert.SMTP.Username,
							Password: sb.Alert.SMTP.Password,
							From:     sb.Alert.SMTP.From,
							TLSMode:  sb.Alert.SMTP.TLSMode,
						},
					})
					appconfig.GlobalConfig.Storage.Alert = alert
					updates.Add("storage.alert.enabled", alert.Enabled)
					updates.Add("storage.alert.threshold_percent", alert.ThresholdPercent)
					updates.Add("storage.alert.check_interval_minutes", alert.CheckIntervalMinutes)
					updates.Add("storage.alert.cooldown_minutes", alert.CooldownMinutes)
					updates.Add("storage.alert.web_enabled", alert.WebEnabled)
					updates.Add("storage.alert.webhook_enabled", alert.WebhookEnabled)
					updates.Add("storage.alert.email_enabled", alert.EmailEnabled)
					updates.Add("storage.alert.email_recipients", alert.EmailRecipients)
					updates.Add("storage.alert.smtp.host", alert.SMTP.Host)
					updates.Add("storage.alert.smtp.port", alert.SMTP.Port)
					updates.Add("storage.alert.smtp.username", alert.SMTP.Username)
					updates.Add("storage.alert.smtp.password", alert.SMTP.Password)
					updates.Add("storage.alert.smtp.from", alert.SMTP.From)
					updates.Add("storage.alert.smtp.tls_mode", alert.SMTP.TLSMode)
				}
			}
		}
	}

	// —— 私有文件存储（前端字段名 private_files）——
	if present("private_files") {
		appconfig.GlobalConfig.Storage.Private.Enabled = req.PrivateFiles.Enabled
		appconfig.GlobalConfig.Storage.Private.Path = req.PrivateFiles.Path
		appconfig.GlobalConfig.Storage.Private.Quota.GlobalQuota = req.PrivateFiles.QuotaGlobal
		appconfig.GlobalConfig.Storage.Private.Quota.PerUserQuota = req.PrivateFiles.QuotaPerUser
		updates.Add("storage.private.enabled", req.PrivateFiles.Enabled)
		updates.Add("storage.private.path", req.PrivateFiles.Path)
		updates.Add("storage.private.quota.global", appconfig.FormatSizeString(req.PrivateFiles.QuotaGlobal))
		updates.Add("storage.private.quota.per_user", appconfig.FormatSizeString(req.PrivateFiles.QuotaPerUser))
	}

	// —— 临时文件（前端字段名 temp_files）——
	if present("temp_files") {
		appconfig.GlobalConfig.Storage.Temp.Enabled = req.TempFiles.Enabled
		appconfig.GlobalConfig.Storage.Temp.Path = req.TempFiles.Path
		appconfig.GlobalConfig.Storage.Temp.Quota.Global = appconfig.FormatSizeString(req.TempFiles.QuotaGlobal)
		appconfig.GlobalConfig.Storage.Temp.Quota.PerIP = appconfig.FormatSizeString(req.TempFiles.QuotaPerIP)
		appconfig.GlobalConfig.Storage.Temp.DefaultExpireDays = req.TempFiles.DefaultExpireDays
		appconfig.GlobalConfig.Storage.Temp.DeleteOnDownload = req.TempFiles.DeleteOnDownload
		updates.Add("storage.temp.enabled", req.TempFiles.Enabled)
		updates.Add("storage.temp.path", req.TempFiles.Path)
		updates.Add("storage.temp.quota.global", appconfig.FormatSizeString(req.TempFiles.QuotaGlobal))
		updates.Add("storage.temp.quota.per_ip", appconfig.FormatSizeString(req.TempFiles.QuotaPerIP))
		updates.Add("storage.temp.default_expire_days", req.TempFiles.DefaultExpireDays)
		updates.Add("storage.temp.delete_on_download", req.TempFiles.DeleteOnDownload)
	}

	// —— 上传 ——
	if present("upload") {
		if req.Upload.ChunkSize > 0 {
			appconfig.GlobalConfig.Upload.ChunkSize = req.Upload.ChunkSize
			updates.Add("upload.chunk_size", appconfig.FormatSizeString(req.Upload.ChunkSize))
		}
		appconfig.GlobalConfig.Upload.MaxFileSize = req.Upload.MaxFileSize
		updates.Add("upload.max_file_size", appconfig.FormatSizeString(req.Upload.MaxFileSize))
		appconfig.GlobalConfig.Upload.URLUpload.Enabled = req.Upload.URLUpload.Enabled
		appconfig.GlobalConfig.Upload.URLUpload.AllowedIPRanges = req.Upload.URLUpload.AllowedIPRanges
		appconfig.GlobalConfig.Upload.URLUpload.InsecureSkipVerify = req.Upload.URLUpload.InsecureSkipVerify
		updates.Add("upload.url_upload.enabled", req.Upload.URLUpload.Enabled)
		allowedIPRanges := make([]interface{}, len(req.Upload.URLUpload.AllowedIPRanges))
		for i, ip := range req.Upload.URLUpload.AllowedIPRanges {
			allowedIPRanges[i] = ip
		}
		updates.Add("upload.url_upload.allowed_ip_ranges", allowedIPRanges)
		updates.Add("upload.url_upload.insecure_skip_verify", req.Upload.URLUpload.InsecureSkipVerify)
		maxConcurrent := req.Upload.URLUpload.MaxConcurrent
		if maxConcurrent <= 0 {
			maxConcurrent = appconfig.DefaultURLUploadMaxConcurrent
		}
		appconfig.GlobalConfig.Upload.URLUpload.MaxConcurrent = maxConcurrent
		updates.Add("upload.url_upload.max_concurrent", maxConcurrent)
		maxRetries := req.Upload.URLUpload.MaxRetries
		if maxRetries <= 0 {
			maxRetries = appconfig.DefaultURLUploadMaxRetries
		}
		appconfig.GlobalConfig.Upload.URLUpload.MaxRetries = maxRetries
		updates.Add("upload.url_upload.max_retries", maxRetries)
		// 服务器侧大小硬上限（字节），0 表示不限制；负数按 0 处理
		maxSize := req.Upload.URLUpload.MaxSize
		if maxSize < 0 {
			maxSize = 0
		}
		appconfig.GlobalConfig.Upload.URLUpload.MaxSize = maxSize
		updates.Add("upload.url_upload.max_size", maxSize)
		// 上传频率限制（max_requests=0 表示不限制）
		appconfig.GlobalConfig.Upload.RateLimit.WindowMinutes = req.Upload.RateLimit.WindowMinutes
		appconfig.GlobalConfig.Upload.RateLimit.MaxRequests = req.Upload.RateLimit.MaxRequests
		updates.Add("upload.rate_limit.window_minutes", req.Upload.RateLimit.WindowMinutes)
		updates.Add("upload.rate_limit.max_requests", req.Upload.RateLimit.MaxRequests)
	}

	// —— 下载限流（max_requests=0 表示不限制）——
	if present("download") {
		appconfig.GlobalConfig.Download.RateLimit.WindowMinutes = req.Download.RateLimit.WindowMinutes
		appconfig.GlobalConfig.Download.RateLimit.MaxRequests = req.Download.RateLimit.MaxRequests
		appconfig.GlobalConfig.Download.RateLimit.LockAfter = req.Download.RateLimit.LockAfter
		appconfig.GlobalConfig.Download.RateLimit.LockMinutes = req.Download.RateLimit.LockMinutes
		updates.Add("download.rate_limit.window_minutes", req.Download.RateLimit.WindowMinutes)
		updates.Add("download.rate_limit.max_requests", req.Download.RateLimit.MaxRequests)
		updates.Add("download.rate_limit.lock_after", req.Download.RateLimit.LockAfter)
		updates.Add("download.rate_limit.lock_minutes", req.Download.RateLimit.LockMinutes)
	}

	// —— 高频/DDoS 防护（保存后由 security.SyncDDoSDetector 钩子热启停，参数实时读取）——
	if present("ddos") {
		appconfig.GlobalConfig.DDos.Enabled = req.DDos.Enabled
		updates.Add("ddos.enabled", req.DDos.Enabled)
		// 阈值类参数 <=0 视为「未配置」，由检测器回退默认值，这里原样写回即可
		appconfig.GlobalConfig.DDos.WindowSeconds = req.DDos.WindowSeconds
		appconfig.GlobalConfig.DDos.MaxRequests = req.DDos.MaxRequests
		appconfig.GlobalConfig.DDos.AuthMaxRequests = req.DDos.AuthMaxRequests
		appconfig.GlobalConfig.DDos.CooldownMinutes = req.DDos.CooldownMinutes
		updates.Add("ddos.window_seconds", req.DDos.WindowSeconds)
		updates.Add("ddos.max_requests", req.DDos.MaxRequests)
		updates.Add("ddos.auth_max_requests", req.DDos.AuthMaxRequests)
		updates.Add("ddos.cooldown_minutes", req.DDos.CooldownMinutes)
	}

	// —— 预览（分组配置：未提交的指针字段沿用当前生效值，显式提交按提交值生效）——
	if present("preview") {
		pv := &appconfig.GlobalConfig.Preview
		if req.Preview.Enabled != nil {
			pv.Enabled = req.Preview.Enabled
			updates.Add("preview.enabled", *req.Preview.Enabled)
		}
		applyPreviewGroup(&pv.Groups.Image, req.Preview.Groups.Image, "preview.groups.image", updates)
		applyPreviewGroup(&pv.Groups.Audio, req.Preview.Groups.Audio, "preview.groups.audio", updates)
		applyPreviewGroup(&pv.Groups.Video, req.Preview.Groups.Video, "preview.groups.video", updates)
		applyPreviewGroup(&pv.Groups.Document, req.Preview.Groups.Document, "preview.groups.document", updates)
		applyPreviewGroup(&pv.Groups.Custom, req.Preview.Groups.Custom, "preview.groups.custom", updates)
		// 文本分组额外携带文本预览大小配置
		td := req.Preview.Groups.Text
		tv := &pv.Groups.Text
		if td.Enabled != nil {
			tv.Enabled = td.Enabled
			updates.Add("preview.groups.text.enabled", *td.Enabled)
		}
		if td.Mimes != nil {
			tv.Mimes = td.Mimes
			updates.Add("preview.groups.text.mimes", *td.Mimes)
		}
		if td.Exts != nil {
			tv.Exts = td.Exts
			updates.Add("preview.groups.text.exts", *td.Exts)
		}
		if td.MaxInlineSize != "" {
			tv.MaxInlineSize = td.MaxInlineSize
			updates.Add("preview.groups.text.max_inline_size", td.MaxInlineSize)
		}
		if td.TextChunkSize != "" {
			tv.TextChunkSize = td.TextChunkSize
			updates.Add("preview.groups.text.text_chunk_size", td.TextChunkSize)
		}
	}

	// —— 用户自定义 MIME 表（扩展名 -> MIME 映射）——
	if present("mime_table") {
		appconfig.GlobalConfig.MimeTable = req.MimeTable
		updates.Add("mime_table", req.MimeTable)
	}

	// —— OpenAPI ——
	if req.OpenApi != nil && present("open_api") {
		// 鉴权方式白名单校验：非法值会让 Open API 中间件直接返回 500，保存前拦截。
		// 未提交（空字符串）时沿用原值，避免设置页的局部保存把已配置的方式重置。
		if mode := strings.TrimSpace(req.OpenApi.AuthMode); mode != "" {
			if mode != "none" && mode != "api_key" {
				// 锁内提前返回必须先释放写锁，否则配置保存会永久阻塞
				appconfig.UnlockConfig()
				utils.HandleBadRequest(c, "Open API 鉴权方式无效，仅支持 none / api_key", nil)
				return
			}
			appconfig.GlobalConfig.OpenAPI.AuthMode = mode
			updates.Add("open_api.auth_mode", mode)
		}
		appconfig.GlobalConfig.OpenAPI.Enabled = req.OpenApi.Enabled
		appconfig.GlobalConfig.OpenAPI.IPAccessMode = req.OpenApi.IpAccessMode
		appconfig.GlobalConfig.OpenAPI.IPWhitelist = req.OpenApi.IpWhitelist
		appconfig.GlobalConfig.OpenAPI.IPBlacklist = req.OpenApi.IpBlacklist
		appconfig.GlobalConfig.OpenAPI.DomainWhitelist = req.OpenApi.DomainWhitelist
		appconfig.GlobalConfig.OpenAPI.RateLimitEnabled = req.OpenApi.RateLimitEnabled
		updates.Add("open_api.enabled", req.OpenApi.Enabled)
		updates.Add("open_api.ip_access_mode", req.OpenApi.IpAccessMode)
		ipWhitelist := make([]interface{}, len(req.OpenApi.IpWhitelist))
		for i, ip := range req.OpenApi.IpWhitelist {
			ipWhitelist[i] = ip
		}
		updates.Add("open_api.ip_whitelist", ipWhitelist)
		ipBlacklist := make([]interface{}, len(req.OpenApi.IpBlacklist))
		for i, ip := range req.OpenApi.IpBlacklist {
			ipBlacklist[i] = ip
		}
		updates.Add("open_api.ip_blacklist", ipBlacklist)
		domainWhitelist := make([]interface{}, len(req.OpenApi.DomainWhitelist))
		for i, d := range req.OpenApi.DomainWhitelist {
			domainWhitelist[i] = d
		}
		updates.Add("open_api.domain_whitelist", domainWhitelist)
		updates.Add("open_api.rate_limit_enabled", req.OpenApi.RateLimitEnabled)
		if req.OpenApi.RequestsPerMinute > 0 {
			appconfig.GlobalConfig.OpenAPI.RequestsPerMinute = req.OpenApi.RequestsPerMinute
			updates.Add("open_api.requests_per_minute", req.OpenApi.RequestsPerMinute)
		}
	}

	// —— MCP 服务 ——
	// MCP 只保存开关，身份与授权（auth_mode / IP 访问控制 / 频率限制 / scope）始终复用 open_api。
	if req.Mcp != nil && present("mcp") {
		appconfig.GlobalConfig.MCP.Enabled = req.Mcp.Enabled
		updates.Add("mcp.enabled", req.Mcp.Enabled)
	}

	// —— 文件索引（定时扫描）——
	if present("index") {
		// cron 表达式仅在非空时落库：管理页仅提交定时任务 cron，设置页仅提交 segmenter，
		// 双向保存时不应把对方未提交的字段写成空串。
		if expr := strings.TrimSpace(req.Index.ScanCronExpression); expr != "" {
			appconfig.GlobalConfig.Index.ScanCronExpression = expr
			updates.Add("index.scan_cron_expression", expr)
		}

		// —— 检索索引对齐任务 cron ——
		if expr := strings.TrimSpace(req.Index.SearchReconcileCronExpression); expr != "" {
			appconfig.GlobalConfig.Index.SearchReconcileCronExpression = expr
			updates.Add("index.search_reconcile_cron_expression", expr)
		}

		// —— 启动扫描延迟 ——
		if req.Index.ScanStartDelaySeconds > 0 {
			appconfig.GlobalConfig.Index.ScanStartDelaySeconds = req.Index.ScanStartDelaySeconds
			updates.Add("index.scan_start_delay_seconds", req.Index.ScanStartDelaySeconds)
		}

		// —— 临时存储清理 cron ——
		if expr := strings.TrimSpace(req.Index.CleanupCronExpression); expr != "" {
			appconfig.GlobalConfig.Index.CleanupCronExpression = expr
			updates.Add("index.cleanup_cron_expression", expr)
		}

		// —— 一致性检查 cron ——
		if expr := strings.TrimSpace(req.Index.ConsistencyCheckCronExpression); expr != "" {
			appconfig.GlobalConfig.Index.ConsistencyCheckCronExpression = expr
			updates.Add("index.consistency_check_cron_expression", expr)
		}

		// —— 检索分词方式 ——
		if seg := strings.TrimSpace(req.Index.Segmenter); seg != "" {
			seg = strings.ToLower(seg)
			if seg != appconfig.SegmenterZhS && seg != appconfig.SegmenterZh && seg != appconfig.SegmenterOff {
				// 锁内提前返回必须先释放写锁，否则配置保存会永久阻塞
				appconfig.UnlockConfig()
				utils.HandleBadRequest(c, "index.segmenter 仅支持 zh_s、zh、off", nil)
				return
			}
			appconfig.GlobalConfig.Index.Segmenter = seg
			updates.Add("index.segmenter", seg)
		}
	}

	// —— 服务器资源监控 ——
	if present("resource") {
		appconfig.GlobalConfig.Resource.Enabled = req.Resource.Enabled
		updates.Add("resource.enabled", req.Resource.Enabled)
		// 未配置（<=0）时保持默认值，不写入 0/负值
		if req.Resource.SamplingInterval > 0 {
			appconfig.GlobalConfig.Resource.SamplingInterval = req.Resource.SamplingInterval
			updates.Add("resource.sampling_interval", req.Resource.SamplingInterval)
		}
		if req.Resource.CollectInterval > 0 {
			appconfig.GlobalConfig.Resource.CollectInterval = req.Resource.CollectInterval
			updates.Add("resource.collect_interval", req.Resource.CollectInterval)
		}
		if req.Resource.RetentionDays > 0 {
			appconfig.GlobalConfig.Resource.RetentionDays = req.Resource.RetentionDays
			updates.Add("resource.retention_days", req.Resource.RetentionDays)
		}
	}

	// —— 数据库日志自动清理 ——
	// 周期与保留天数仅在提交有效值时写回，避免部分提交把既有配置清空。
	if present("logs") {
		appconfig.GlobalConfig.Logs.AutoCleanupEnabled = req.Logs.AutoCleanupEnabled
		updates.Add("logs.auto_cleanup_enabled", req.Logs.AutoCleanupEnabled)
		if expr := strings.TrimSpace(req.Logs.CleanupCronExpression); expr != "" {
			appconfig.GlobalConfig.Logs.CleanupCronExpression = expr
			updates.Add("logs.cleanup_cron_expression", expr)
		}
		if req.Logs.RetentionDays > 0 {
			appconfig.GlobalConfig.Logs.RetentionDays = req.Logs.RetentionDays
			updates.Add("logs.retention_days", req.Logs.RetentionDays)
		}
	}

	// —— 安全配置（trust_proxy / CORS）——
	if present("security") {
		appconfig.GlobalConfig.Security.TrustProxy = req.Security.TrustProxy
		updates.Add("security.trust_proxy", req.Security.TrustProxy)

		appconfig.GlobalConfig.Security.AllowedOrigins = req.Security.AllowedOrigins
		origins := make([]interface{}, len(req.Security.AllowedOrigins))
		for i, o := range req.Security.AllowedOrigins {
			origins[i] = o
		}
		updates.Add("security.allowed_origins", origins)
	}

	// —— LDAP 认证配置 ——
	// auth 为嵌套结构：LDAP / OAuth2 各自按子节点是否存在决定是否写回，
	// 避免只提交 auth.identity_conflict_mode 时把两套认证配置清空。
	if present("auth") && ldapPresent {
		ld := req.Auth.LDAP
		appconfig.GlobalConfig.Auth.LDAP.Enabled = ld.Enabled
		appconfig.GlobalConfig.Auth.LDAP.Host = ld.Host
		appconfig.GlobalConfig.Auth.LDAP.Port = ld.Port
		appconfig.GlobalConfig.Auth.LDAP.UseSSL = ld.UseSSL
		appconfig.GlobalConfig.Auth.LDAP.BaseDN = ld.BaseDN
		appconfig.GlobalConfig.Auth.LDAP.BindDN = ld.BindDN
		appconfig.GlobalConfig.Auth.LDAP.BindPassword = ld.BindPassword
		appconfig.GlobalConfig.Auth.LDAP.UserFilter = ld.UserFilter
		appconfig.GlobalConfig.Auth.LDAP.UsernameAttribute = ld.UsernameAttribute
		appconfig.GlobalConfig.Auth.LDAP.InsecureSkipVerify = ld.InsecureSkipVerify
		updates.Add("auth.ldap.enabled", ld.Enabled)
		updates.Add("auth.ldap.host", ld.Host)
		updates.Add("auth.ldap.port", ld.Port)
		updates.Add("auth.ldap.use_ssl", ld.UseSSL)
		updates.Add("auth.ldap.base_dn", ld.BaseDN)
		updates.Add("auth.ldap.bind_dn", ld.BindDN)
		updates.Add("auth.ldap.bind_password", ld.BindPassword)
		updates.Add("auth.ldap.user_filter", ld.UserFilter)
		updates.Add("auth.ldap.username_attribute", ld.UsernameAttribute)
		updates.Add("auth.ldap.insecure_skip_verify", ld.InsecureSkipVerify)
	}

	// —— OAuth2/OIDC 认证配置 ——
	if present("auth") && oauth2Present {
		oauth := req.Auth.OAuth2
		appconfig.GlobalConfig.Auth.OAuth2.Enabled = oauth.Enabled
		appconfig.GlobalConfig.Auth.OAuth2.ProviderID = oauth.ProviderID
		appconfig.GlobalConfig.Auth.OAuth2.ProviderName = oauth.ProviderName
		appconfig.GlobalConfig.Auth.OAuth2.ClientID = oauth.ClientID
		appconfig.GlobalConfig.Auth.OAuth2.ClientSecret = oauth.ClientSecret
		appconfig.GlobalConfig.Auth.OAuth2.AuthURL = oauth.AuthURL
		appconfig.GlobalConfig.Auth.OAuth2.TokenURL = oauth.TokenURL
		appconfig.GlobalConfig.Auth.OAuth2.UserInfoURL = oauth.UserInfoURL
		appconfig.GlobalConfig.Auth.OAuth2.Issuer = oauth.Issuer
		appconfig.GlobalConfig.Auth.OAuth2.Scopes = oauth.Scopes
		appconfig.GlobalConfig.Auth.OAuth2.RedirectURL = oauth.RedirectURL
		appconfig.GlobalConfig.Auth.OAuth2.UsernameClaim = oauth.UsernameClaim
		appconfig.GlobalConfig.Auth.OAuth2.DisplayNameClaim = oauth.DisplayNameClaim
		appconfig.GlobalConfig.Auth.OAuth2.EmailClaim = oauth.EmailClaim
		appconfig.GlobalConfig.Auth.OAuth2.InsecureSkipVerify = oauth.InsecureSkipVerify
		updates.Add("auth.oauth2.enabled", oauth.Enabled)
		updates.Add("auth.oauth2.provider_id", oauth.ProviderID)
		updates.Add("auth.oauth2.provider_name", oauth.ProviderName)
		updates.Add("auth.oauth2.client_id", oauth.ClientID)
		updates.Add("auth.oauth2.client_secret", oauth.ClientSecret)
		updates.Add("auth.oauth2.auth_url", oauth.AuthURL)
		updates.Add("auth.oauth2.token_url", oauth.TokenURL)
		updates.Add("auth.oauth2.user_info_url", oauth.UserInfoURL)
		updates.Add("auth.oauth2.issuer", oauth.Issuer)
		scopeList := make([]interface{}, len(oauth.Scopes))
		for i, sc := range oauth.Scopes {
			scopeList[i] = sc
		}
		updates.Add("auth.oauth2.scopes", scopeList)
		updates.Add("auth.oauth2.redirect_url", oauth.RedirectURL)
		updates.Add("auth.oauth2.username_claim", oauth.UsernameClaim)
		updates.Add("auth.oauth2.display_name_claim", oauth.DisplayNameClaim)
		updates.Add("auth.oauth2.email_claim", oauth.EmailClaim)
		updates.Add("auth.oauth2.insecure_skip_verify", oauth.InsecureSkipVerify)
	}

	// —— 同名冲突处理方式 ——
	if present("auth") && identityConflictModePresent {
		appconfig.GlobalConfig.Auth.IdentityConflictMode = req.Auth.IdentityConflictMode
		updates.Add("auth.identity_conflict_mode", req.Auth.IdentityConflictMode)
	}

	// —— Webhook 推送配置 ——
	if req.Webhook != nil && present("webhook") {
		appconfig.GlobalConfig.Webhook.Enabled = req.Webhook.Enabled
		appconfig.GlobalConfig.Webhook.Secret = req.Webhook.Secret
		appconfig.GlobalConfig.Webhook.TimeoutSeconds = req.Webhook.TimeoutSeconds
		appconfig.GlobalConfig.Webhook.MaxRetries = req.Webhook.MaxRetries
		appconfig.GlobalConfig.Webhook.QueueSize = req.Webhook.QueueSize
		updates.Add("webhook.enabled", req.Webhook.Enabled)
		updates.Add("webhook.secret", req.Webhook.Secret)
		updates.Add("webhook.timeout_seconds", req.Webhook.TimeoutSeconds)
		updates.Add("webhook.max_retries", req.Webhook.MaxRetries)
		updates.Add("webhook.queue_size", req.Webhook.QueueSize)

		// 端点：写入 NewEndpoints（nil 表示未改变，不产生更新）；非 nil 时完成旧 urls → endpoints 迁移
		newEndpoints := appconfig.WebhookConfig{Endpoints: endpointsFromDTO(req.Webhook.Endpoints)}.Endpoints
		appconfig.GlobalConfig.Webhook.Endpoints = newEndpoints
		if req.Webhook.Endpoints != nil {
			appconfig.GlobalConfig.Webhook.URLs = nil
			updates.Add("webhook.urls", []interface{}{})
			epList := make([]interface{}, len(newEndpoints))
			for i, ep := range newEndpoints {
				m := map[string]interface{}{
					"name":            ep.Name,
					"url":             ep.URL,
					"secret":          ep.Secret,
					"timeout_seconds": ep.TimeoutSeconds,
					"max_retries":     ep.MaxRetries,
					"events":          stringListToInterface(ep.Events),
					"headers":         stringMapToInterface(ep.Headers),
					"query":           stringMapToInterface(ep.Query),
				}
				// 仅显式设置时才写入 enabled（nil 视为启用，写入 null 无意义）
				if ep.Enabled != nil {
					m["enabled"] = *ep.Enabled
				}
				epList[i] = m
			}
			updates.Add("webhook.endpoints", epList)
		}
	}

	// 私有/临时文件存储目录创建
	if appconfig.GlobalConfig.Storage.Private.Enabled && appconfig.GlobalConfig.Storage.Private.Path != "" {
		for _, dir := range []string{
			appconfig.GlobalConfig.Storage.Private.Path,
			filepath.Join(appconfig.GlobalConfig.Storage.Private.Path, "users"),
		} {
			if err := os.MkdirAll(dir, 0755); err != nil {
				utils.Warn("创建私有存储目录失败", utils.String("dir", dir), utils.Err(err))
			}
		}
	}
	if appconfig.GlobalConfig.Storage.Temp.Enabled && appconfig.GlobalConfig.Storage.Temp.Path != "" {
		if err := os.MkdirAll(appconfig.GlobalConfig.Storage.Temp.Path, 0755); err != nil {
			utils.Warn("创建临时文件目录失败", utils.String("dir", appconfig.GlobalConfig.Storage.Temp.Path), utils.Err(err))
		}
	}

	// 写入配置文件（使用启动时解析的真实路径，避免工作目录不同导致写入错误的文件）
	if err := updates.Apply(appconfig.ConfigPath); err != nil {
		appconfig.UnlockConfig()
		utils.HandleErrorCompat(c, http.StatusInternalServerError, "保存配置失败: "+err.Error(), nil)
		return
	}
	// 配置变更已全部落定，先释放写锁再执行热更新钩子
	appconfig.UnlockConfig()

	utils.InitPreviewConfig(appconfig.GlobalConfig.Preview.InitConfig())
	utils.InitMimeTable(appconfig.GlobalConfig.MimeTable)
	appconfig.RunOnSaveHooks()

	// 记录配置修改操作，便于审计追踪（关键操作需留痕）
	middleware.LogOperation(c, "config.update", "global_config", nil)
	utils.HandleSuccess(c, http.StatusOK, "配置已保存并生效", nil)
}

// validateLDAPConfig 校验 LDAP 配置：启用时必须提供服务器地址与 Base DN，端口需在合法范围。
// 端口为 0 表示使用协议默认值（LDAP 389 / LDAPS 636）。
func validateLDAPConfig(dto appconfig.LDAPConfigDTO) string {
	if dto.Port < 0 || dto.Port > 65535 {
		return "LDAP 端口必须在 1-65535 之间"
	}
	if !dto.Enabled {
		return ""
	}
	if strings.TrimSpace(dto.Host) == "" {
		return "启用 LDAP 时必须填写服务器地址"
	}
	if strings.TrimSpace(dto.BaseDN) == "" {
		return "启用 LDAP 时必须填写 Base DN"
	}
	return ""
}

// validateStorageBackend 校验存储后端类型与必填连接参数。
// 返回空字符串表示通过；否则返回给用户的中文错误信息。
func validateStorageBackend(sb *appconfig.StorageBackendDTO) string {
	backend := strings.TrimSpace(sb.Backend)
	if backend == "" {
		backend = appconfig.StorageBackendLocal
	}
	switch backend {
	case appconfig.StorageBackendLocal:
		return ""
	case appconfig.StorageBackendS3, appconfig.StorageBackendMinIO:
		if strings.TrimSpace(sb.S3.Endpoint) == "" || strings.TrimSpace(sb.S3.Bucket) == "" ||
			strings.TrimSpace(sb.S3.AccessKey) == "" || sb.S3.SecretKey == "" {
			return "S3/MinIO 存储需填写端点、Bucket、AccessKey 与 SecretKey"
		}
	case appconfig.StorageBackendOSS:
		if strings.TrimSpace(sb.OSS.Endpoint) == "" || strings.TrimSpace(sb.OSS.Bucket) == "" ||
			strings.TrimSpace(sb.OSS.AccessKey) == "" || sb.OSS.SecretKey == "" {
			return "OSS 存储需填写端点、Bucket、AccessKey 与 SecretKey"
		}
	case appconfig.StorageBackendWebDAV:
		if strings.TrimSpace(sb.WebDAV.URL) == "" {
			return "WebDAV 存储需填写服务地址"
		}
	default:
		return "不支持的存储后端类型: " + backend
	}
	return ""
}

// TestLDAPConfig 测试 LDAP 连接。可选 JSON body（LDAPConfigDTO）用于测试未保存的表单值；
// body 为空时使用当前已保存的配置。仅做连接与服务账号绑定探测，不验证具体用户。
func (h *Handler) TestLDAPConfig(c *gin.Context) {
	var dto appconfig.LDAPConfigDTO
	body, _ := io.ReadAll(c.Request.Body)
	useBody := len(strings.TrimSpace(string(body))) > 0
	if useBody {
		if err := json.Unmarshal(body, &dto); err != nil {
			utils.HandleBadRequest(c, "请求数据格式错误: "+err.Error(), nil)
			return
		}
	} else {
		saved := appconfig.GetConfig().Auth.LDAP
		dto = appconfig.LDAPConfigDTO{
			Enabled:            saved.Enabled,
			Host:               saved.Host,
			Port:               saved.Port,
			UseSSL:             saved.UseSSL,
			BaseDN:             saved.BaseDN,
			BindDN:             saved.BindDN,
			BindPassword:       saved.BindPassword,
			UserFilter:         saved.UserFilter,
			UsernameAttribute:  saved.UsernameAttribute,
			InsecureSkipVerify: saved.InsecureSkipVerify,
		}
	}

	if dto.Host == "" {
		utils.HandleBadRequest(c, "LDAP 服务器地址未配置", nil)
		return
	}

	svc := auth.NewLDAPService(nil, &auth.LDAPConfig{
		Enabled:            dto.Enabled,
		Host:               dto.Host,
		Port:               dto.Port,
		UseSSL:             dto.UseSSL,
		BaseDN:             dto.BaseDN,
		BindDN:             dto.BindDN,
		BindPassword:       dto.BindPassword,
		UserFilter:         dto.UserFilter,
		UsernameAttribute:  dto.UsernameAttribute,
		InsecureSkipVerify: dto.InsecureSkipVerify,
	})
	if err := svc.TestConnection(); err != nil {
		utils.Warn("LDAP 连接测试失败",
			utils.String("host", dto.Host), utils.Int("port", dto.Port), utils.Err(err))
		utils.HandleBadRequest(c, "LDAP 连接测试失败: "+err.Error(), nil)
		return
	}
	utils.HandleSuccess(c, http.StatusOK, "LDAP 连接测试成功", nil)
}

// TestOAuth2Config 测试 OAuth2/OIDC 配置：校验凭据并解析端点（必要时执行 OIDC 发现）。
// 可选 JSON body（OAuth2ConfigDTO）用于测试未保存的表单值；body 为空时使用当前已保存的配置。
func (h *Handler) TestOAuth2Config(c *gin.Context) {
	var dto appconfig.OAuth2ConfigDTO
	body, _ := io.ReadAll(c.Request.Body)
	if len(strings.TrimSpace(string(body))) > 0 {
		if err := json.Unmarshal(body, &dto); err != nil {
			utils.HandleBadRequest(c, "请求数据格式错误: "+err.Error(), nil)
			return
		}
	} else {
		dto = appconfig.GlobalConfig.ToDTO().Auth.OAuth2
	}

	svc := auth.NewOAuth2Service(nil, &auth.OAuth2Config{
		Enabled:            dto.Enabled,
		ProviderID:         dto.ProviderID,
		ProviderName:       dto.ProviderName,
		ClientID:           dto.ClientID,
		ClientSecret:       dto.ClientSecret,
		AuthURL:            dto.AuthURL,
		TokenURL:           dto.TokenURL,
		UserInfoURL:        dto.UserInfoURL,
		Issuer:             dto.Issuer,
		Scopes:             dto.Scopes,
		RedirectURL:        dto.RedirectURL,
		UsernameClaim:      dto.UsernameClaim,
		DisplayNameClaim:   dto.DisplayNameClaim,
		EmailClaim:         dto.EmailClaim,
		InsecureSkipVerify: dto.InsecureSkipVerify,
	})
	if err := svc.TestConnection(); err != nil {
		utils.Warn("OAuth2 配置测试失败",
			utils.String("provider", dto.ProviderName),
			utils.String("issuer", dto.Issuer),
			utils.String("authUrl", dto.AuthURL),
			utils.String("tokenUrl", dto.TokenURL),
			utils.String("userInfoUrl", dto.UserInfoURL),
			utils.Err(err))
		utils.HandleBadRequest(c, "OAuth2 配置测试失败: "+err.Error(), nil)
		return
	}
	utils.HandleSuccess(c, http.StatusOK, "OAuth2 配置测试成功（端点可达）", nil)
}

// TestWebhookConfig 测试 Webhook 回调连通性：向当前（或 body 中临时）端点逐条发送测试事件。
// 可选 JSON body（WebhookConfigDTO）用于测试未保存的表单值；body 为空时使用当前已保存的配置。
// body 内 endpoints 仅含单条时，则只测试该条（前端「单条测试」）。
func (h *Handler) TestWebhookConfig(c *gin.Context) {
	cfg := appconfig.WebhookConfig{
		Enabled:        appconfig.GetConfig().Webhook.Enabled,
		Endpoints:      appconfig.GetConfig().Webhook.Endpoints,
		URLs:           appconfig.GetConfig().Webhook.URLs,
		Secret:         appconfig.GetConfig().Webhook.Secret,
		TimeoutSeconds: appconfig.GetConfig().Webhook.TimeoutSeconds,
		MaxRetries:     appconfig.GetConfig().Webhook.MaxRetries,
		QueueSize:      appconfig.GetConfig().Webhook.QueueSize,
	}
	body, _ := io.ReadAll(c.Request.Body)
	if len(strings.TrimSpace(string(body))) > 0 {
		var dto appconfig.WebhookConfigDTO
		if err := json.Unmarshal(body, &dto); err != nil {
			utils.HandleBadRequest(c, "请求数据格式错误: "+err.Error(), nil)
			return
		}
		cfg = webhookConfigFromDTO(dto)
	}
	results := webhook.TestPush(cfg)
	for _, r := range results {
		if r.Success {
			continue
		}
		// 测试失败时留痕，仅记录端点名称与地址，不输出请求头/密钥
		utils.Warn("Webhook 测试推送失败",
			utils.String("name", r.Name), utils.String("url", r.URL),
			utils.Int("statusCode", r.StatusCode), utils.String("error", r.Error))
	}
	utils.HandleSuccess(c, http.StatusOK, "Webhook 测试完成", results)
}

// ListWebhookEvents 返回 Webhook 事件目录（前端动态渲染事件选项，避免与后端列表漂移）。
func (h *Handler) ListWebhookEvents(c *gin.Context) {
	utils.HandleSuccess(c, http.StatusOK, "", webhook.EventCatalog())
}

// webhookConfigFromDTO 将 Webhook 配置 DTO 转为内部配置（测试未保存表单值时使用）。
// 未显式提供的全局字段使用当前已保存值补齐，保证单条端点测试也能正常工作。
func webhookConfigFromDTO(dto appconfig.WebhookConfigDTO) appconfig.WebhookConfig {
	saved := appconfig.GetConfig().Webhook
	cfg := appconfig.WebhookConfig{
		Enabled:        dto.Enabled,
		Endpoints:      endpointsFromDTO(dto.Endpoints),
		Secret:         dto.Secret,
		TimeoutSeconds: dto.TimeoutSeconds,
		MaxRetries:     dto.MaxRetries,
		QueueSize:      dto.QueueSize,
	}
	if cfg.Secret == "" {
		cfg.Secret = saved.Secret
	}
	if cfg.TimeoutSeconds <= 0 {
		cfg.TimeoutSeconds = saved.TimeoutSeconds
	}
	if cfg.MaxRetries <= 0 {
		cfg.MaxRetries = saved.MaxRetries
	}
	if cfg.QueueSize <= 0 {
		cfg.QueueSize = saved.QueueSize
	}
	return cfg
}

// endpointsFromDTO 将 DTO 端点列表转为内部端点列表（nil 保持 nil，空列表保持空）。
func endpointsFromDTO(dtos []appconfig.WebhookEndpointDTO) []appconfig.WebhookEndpoint {
	if dtos == nil {
		return nil
	}
	out := make([]appconfig.WebhookEndpoint, len(dtos))
	for i, d := range dtos {
		out[i] = appconfig.EndpointFromDTO(d)
	}
	return out
}

// stringListToInterface 将 []string 转为便于 YAML 序列化的 []interface{}。
func stringListToInterface(ss []string) []interface{} {
	out := make([]interface{}, len(ss))
	for i, s := range ss {
		out[i] = s
	}
	return out
}

// stringMapToInterface 将 map[string]string 转为便于 YAML 序列化的 map[string]interface{}。
func stringMapToInterface(m map[string]string) map[string]interface{} {
	if m == nil {
		return nil
	}
	out := make(map[string]interface{}, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}
