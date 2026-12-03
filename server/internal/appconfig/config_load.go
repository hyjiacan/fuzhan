package appconfig

import (
	"os"
	"path/filepath"

	"gopkg.in/yaml.v3"

	"fuzhan/internal/utils"
)

// readConfig 读取配置文件
func readConfig() {
	configFile := ConfigPath
	if _, err := os.Stat(configFile); os.IsNotExist(err) {
		utils.Fatal("配置文件不存在", utils.String("path", configFile))
	}
	data, err := os.ReadFile(configFile)
	if err != nil {
		utils.Fatal("读取配置文件时出错",
			utils.String("file", configFile),
			utils.Err(err))
	}

	// 首先尝试解析为带有字符串配额的配置
	var tempConfig struct {
		WorkDir  string         `yaml:"work_dir"`
		App      APPConfig      `yaml:"app"`
		Server   ServerConfig   `yaml:"server"`
		Account  AccountConfig  `yaml:"account"`
		Database DatabaseConfig `yaml:"database"`
		// DDos.Enabled 用指针区分「未配置」（按默认值 true 启用）与「显式关闭」
		DDos struct {
			Enabled         *bool `yaml:"enabled"`
			WindowSeconds   int   `yaml:"window_seconds"`
			MaxRequests     int   `yaml:"max_requests"`
			AuthMaxRequests int   `yaml:"auth_max_requests"`
			CooldownMinutes int   `yaml:"cooldown_minutes"`
		} `yaml:"ddos"`
		Security SecurityConfig `yaml:"security"`
		Auth     AuthConfig     `yaml:"auth"`
		Storage  struct {
			Public struct {
				RootDirs []DirectoryConfigWithStringQuota `yaml:"root_dirs"`
			} `yaml:"public"`
			Temp              TempFilesConfigWithStringQuota      `yaml:"temp"`
			Private           PrivateStorageConfigWithStringQuota `yaml:"private"`
			AllowedExtensions []string                            `yaml:"allowed_extensions"`
			Alert             StorageAlertConfig                  `yaml:"alert"`
			Backend           string                              `yaml:"backend"`
			S3                S3StorageConfig                     `yaml:"s3,omitempty"`
			OSS               OSSStorageConfig                    `yaml:"oss,omitempty"`
			WebDAV            WebDAVStorageConfig                 `yaml:"webdav,omitempty"`
		} `yaml:"storage"`
		Upload struct {
			Enabled     *bool                 `yaml:"enabled"` // 指针: nil=未设置, 按默认值 true
			ChunkSize   string                `yaml:"chunk_size,omitempty"`
			MaxFileSize string                `yaml:"max_file_size,omitempty"`
			URLUpload   URLUploadConfig       `yaml:"url_upload"`
			RateLimit   UploadRateLimitConfig `yaml:"rate_limit"`
		} `yaml:"upload"`
		Download  DownloadConfig    `yaml:"download"`
		Preview   PreviewConfig     `yaml:"preview"`
		MimeTable map[string]string `yaml:"mime_table"`
		Log       utils.LogConfig   `yaml:"log"`
		OpenAPI   OpenAPIConfig     `yaml:"open_api"`
		MCP       MCPConfig         `yaml:"mcp"`
		Index     IndexConfig       `yaml:"index"`
		Resource  ResourceConfig    `yaml:"resource"`
		Webhook   WebhookConfig     `yaml:"webhook"`
		Message   MessageConfig     `yaml:"message"`
		Logs      LogsConfig        `yaml:"logs"`
	}

	if err := yaml.Unmarshal(data, &tempConfig); err != nil {
		utils.Fatal("解析配置文件时出错",
			utils.String("file", configFile),
			utils.String("hint", "请检查 YAML 格式是否正确（缩进需使用空格而非 Tab、字符串含特殊字符需加引号）"),
			utils.Err(err))
	}

	// 转换字符串配额为数字配额
	GlobalConfig.WorkDir = tempConfig.WorkDir
	GlobalConfig.App = tempConfig.App
	GlobalConfig.Server = tempConfig.Server
	GlobalConfig.Account = tempConfig.Account
	GlobalConfig.Database = tempConfig.Database
	// DDoS 检测默认开启：仅当 yaml 显式写 enabled: false 时关闭
	GlobalConfig.DDos = DDosConfig{
		Enabled:         true,
		WindowSeconds:   tempConfig.DDos.WindowSeconds,
		MaxRequests:     tempConfig.DDos.MaxRequests,
		AuthMaxRequests: tempConfig.DDos.AuthMaxRequests,
		CooldownMinutes: tempConfig.DDos.CooldownMinutes,
	}
	if tempConfig.DDos.Enabled != nil {
		GlobalConfig.DDos.Enabled = *tempConfig.DDos.Enabled
	}
	GlobalConfig.Security = tempConfig.Security
	GlobalConfig.Auth = tempConfig.Auth
	// 同名冲突处理方式：未配置时默认 self_service（自助确认），非法值由 validateConfig 拒绝。
	GlobalConfig.Auth.IdentityConflictMode = NormalizeIdentityConflictMode(GlobalConfig.Auth.IdentityConflictMode)
	GlobalConfig.Storage.AllowedExtensions = tempConfig.Storage.AllowedExtensions
	GlobalConfig.Storage.Alert = tempConfig.Storage.Alert
	GlobalConfig.Storage.Backend = tempConfig.Storage.Backend
	GlobalConfig.Storage.S3 = tempConfig.Storage.S3
	GlobalConfig.Storage.OSS = tempConfig.Storage.OSS
	GlobalConfig.Storage.WebDAV = tempConfig.Storage.WebDAV

	// 转换根目录配额
	for _, dirConfig := range tempConfig.Storage.Public.RootDirs {
		quota, err := ParseQuotaString(dirConfig.Quota)
		if err != nil {
			utils.Fatal("解析根目录配额时出错",
				utils.String("file", configFile),
				utils.String("path", dirConfig.Path),
				utils.String("quota", dirConfig.Quota),
				utils.Err(err))
		}

		GlobalConfig.Storage.Public.RootDirs = append(GlobalConfig.Storage.Public.RootDirs, DirectoryConfig{
			Path:           dirConfig.Path,
			Quota:          quota,
			AllowUpload:    dirConfig.AllowUpload,
			AllowOverwrite: dirConfig.AllowOverwrite,
			AllowRename:    dirConfig.AllowRename,
			AllowMove:      dirConfig.AllowMove,
			AllowDelete:    dirConfig.AllowDelete,
		})
	}

	// 加载索引配置
	GlobalConfig.Index = tempConfig.Index

	// 加载服务器资源监控配置
	GlobalConfig.Resource = tempConfig.Resource

	// 加载 Webhook 通知配置
	GlobalConfig.Webhook = tempConfig.Webhook

	// 加载消息中心配置
	GlobalConfig.Message = tempConfig.Message

	// 加载数据库日志自动清理配置
	GlobalConfig.Logs = tempConfig.Logs

	// 转换私有文件配额
	var globalQuota, perUserQuota int64

	if tempConfig.Storage.Private.Quota.GlobalQuota != "" {
		parsedQuota, parseErr := ParseQuotaString(tempConfig.Storage.Private.Quota.GlobalQuota)
		if parseErr != nil {
			utils.Fatal("解析全局私有文件配额时出错",
				utils.String("file", configFile),
				utils.String("quota", tempConfig.Storage.Private.Quota.GlobalQuota),
				utils.Err(parseErr))
		}
		globalQuota = parsedQuota
	}

	if tempConfig.Storage.Private.Quota.PerUserQuota != "" {
		parsedQuota, parseErr := ParseQuotaString(tempConfig.Storage.Private.Quota.PerUserQuota)
		if parseErr != nil {
			utils.Fatal("解析每用户私有文件配额时出错",
				utils.String("file", configFile),
				utils.String("quota", tempConfig.Storage.Private.Quota.PerUserQuota),
				utils.Err(parseErr))
		}
		perUserQuota = parsedQuota
	}

	GlobalConfig.Storage.Private = PrivateStorageConfig{
		Enabled: tempConfig.Storage.Private.Enabled,
		Path:    tempConfig.Storage.Private.Path,
		Quota: PrivateQuotaConfig{
			GlobalQuota:  globalQuota,
			PerUserQuota: perUserQuota,
		},
		GlobalQuota:  globalQuota,
		PerUserQuota: perUserQuota,
	}

	// 解析上传配置
	if tempConfig.Upload.ChunkSize != "" {
		chunkSize, err := ParseQuotaString(tempConfig.Upload.ChunkSize)
		if err != nil {
			utils.Fatal("解析分片大小时出错",
				utils.String("file", configFile),
				utils.String("chunk_size", tempConfig.Upload.ChunkSize),
				utils.Err(err))
		}
		GlobalConfig.Upload.ChunkSize = chunkSize
	}

	if tempConfig.Upload.MaxFileSize != "" {
		maxFileSize, err := ParseQuotaString(tempConfig.Upload.MaxFileSize)
		if err != nil {
			utils.Fatal("解析最大文件大小时出错",
				utils.String("file", configFile),
				utils.String("max_file_size", tempConfig.Upload.MaxFileSize),
				utils.Err(err))
		}
		GlobalConfig.Upload.MaxFileSize = maxFileSize
	}

	// 上传开关: 默认开启，YAML 中显式设置 enabled: false 时才关闭
	GlobalConfig.Upload.Enabled = true
	if tempConfig.Upload.Enabled != nil {
		GlobalConfig.Upload.Enabled = *tempConfig.Upload.Enabled
	}
	GlobalConfig.Upload.URLUpload = tempConfig.Upload.URLUpload
	// 全局并行 URL 上传任务数：未配置或非法时回退默认值
	if GlobalConfig.Upload.URLUpload.MaxConcurrent <= 0 {
		GlobalConfig.Upload.URLUpload.MaxConcurrent = DefaultURLUploadMaxConcurrent
	}
	// URL 上传自动重试次数：未配置或非法时回退默认值
	if GlobalConfig.Upload.URLUpload.MaxRetries <= 0 {
		GlobalConfig.Upload.URLUpload.MaxRetries = DefaultURLUploadMaxRetries
	}
	// 上传频率限制（max_requests=0 表示不限制）
	GlobalConfig.Upload.RateLimit = tempConfig.Upload.RateLimit

	// 下载限流配置（不配置 max_requests=0 表示不限制）
	GlobalConfig.Download = tempConfig.Download

	// 解析临时文件配置（基于IP）
	GlobalConfig.Storage.Temp = TempConfig{
		Enabled:           tempConfig.Storage.Temp.Enabled,
		Path:              tempConfig.Storage.Temp.Path,
		Quota:             tempConfig.Storage.Temp.Quota,
		DefaultExpireDays: tempConfig.Storage.Temp.DefaultExpireDays,
		DeleteOnDownload:  tempConfig.Storage.Temp.DeleteOnDownload,
	}

	// 解析预览配置（各分组未配置时由访问器回退内置默认表）
	GlobalConfig.Preview = tempConfig.Preview
	// 解析用户自定义 MIME 表
	GlobalConfig.MimeTable = tempConfig.MimeTable

	// 解析日志配置
	GlobalConfig.Log = tempConfig.Log
	GlobalConfig.OpenAPI = tempConfig.OpenAPI
	// MCP 服务开关：身份与授权复用 Open API，因此只读取开关
	GlobalConfig.MCP = tempConfig.MCP

	// 向后兼容：新 account 字段为空时回退读取旧字段
	var oldConfig struct {
		Server struct {
			WebDAV struct {
				PublicUsername string `yaml:"public_username"`
			} `yaml:"webdav"`
		} `yaml:"server"`
		Security struct {
			ReservedUsernames []string `yaml:"reserved_usernames"`
		} `yaml:"security"`
	}
	if err := yaml.Unmarshal(data, &oldConfig); err == nil {
		if GlobalConfig.Account.Anonymous.Username == "" {
			GlobalConfig.Account.Anonymous.Username = oldConfig.Server.WebDAV.PublicUsername
		}
		if len(GlobalConfig.Account.ReservedUsernames) == 0 {
			GlobalConfig.Account.ReservedUsernames = oldConfig.Security.ReservedUsernames
		}
	}

	// 验证必要配置
	validateConfig()

	utils.Info("配置文件读取成功",
		utils.Int("root_dirs", len(GlobalConfig.Storage.Public.RootDirs)),
		utils.String("log_level", GlobalConfig.Log.Level))
}

// validateConfig 验证配置完整性
func validateConfig() {
	if GlobalConfig.Upload.ChunkSize <= 0 {
		utils.Fatal("配置错误: upload.chunk_size 必须大于 0",
			utils.String("file", ConfigPath))
	}

	// 存储后端：未配置时默认 local；非法值直接终止
	if GlobalConfig.Storage.Backend == "" {
		GlobalConfig.Storage.Backend = StorageBackendLocal
	}
	switch GlobalConfig.Storage.Backend {
	case StorageBackendLocal, StorageBackendS3, StorageBackendMinIO, StorageBackendOSS, StorageBackendWebDAV:
		// 合法值
	default:
		utils.Fatal("配置错误: storage.backend 取值非法",
			utils.String("file", ConfigPath),
			utils.String("backend", GlobalConfig.Storage.Backend),
			utils.String("hint", "支持值: local / s3 / minio / oss / webdav"))
	}

	// 远端后端必须配置连接信息
	if StorageBackendIsRemote() {
		switch GlobalConfig.Storage.Backend {
		case StorageBackendS3, StorageBackendMinIO:
			if GlobalConfig.Storage.S3.Endpoint == "" || GlobalConfig.Storage.S3.AccessKey == "" ||
				GlobalConfig.Storage.S3.SecretKey == "" || GlobalConfig.Storage.S3.Bucket == "" {
				utils.Fatal("配置错误: 使用 s3/minio 后端时必须配置 storage.s3.endpoint/access_key/secret_key/bucket",
					utils.String("file", ConfigPath))
			}
		case StorageBackendOSS:
			if GlobalConfig.Storage.OSS.Endpoint == "" || GlobalConfig.Storage.OSS.AccessKey == "" ||
				GlobalConfig.Storage.OSS.SecretKey == "" || GlobalConfig.Storage.OSS.Bucket == "" {
				utils.Fatal("配置错误: 使用 oss 后端时必须配置 storage.oss.endpoint/access_key/secret_key/bucket",
					utils.String("file", ConfigPath))
			}
		case StorageBackendWebDAV:
			if GlobalConfig.Storage.WebDAV.URL == "" {
				utils.Fatal("配置错误: 使用 webdav 后端时必须配置 storage.webdav.url",
					utils.String("file", ConfigPath))
			}
		}
	}

	// 第三方认证：LDAP 与 OAuth2 互斥；OAuth2 启用时必须配置稳定 provider_id。
	// 启动阶段直接终止，避免认证行为在配置不确定时运行。
	if msg := ValidateAuthConfig(GlobalConfig.Auth.LDAP.Enabled, GlobalConfig.Auth.OAuth2.Enabled,
		GlobalConfig.Auth.OAuth2.ProviderID); msg != "" {
		utils.Fatal("配置错误: "+msg, utils.String("file", ConfigPath))
	}
	// 同名冲突处理方式白名单校验：非法值直接终止，避免认证行为不确定
	if msg := ValidateIdentityConflictMode(GlobalConfig.Auth.IdentityConflictMode); msg != "" {
		utils.Fatal("配置错误: "+msg, utils.String("file", ConfigPath),
			utils.String("identity_conflict_mode", GlobalConfig.Auth.IdentityConflictMode))
	}

	// 默认允许上传
	if !GlobalConfig.Upload.Enabled {
		utils.Info("配置: 公共目录上传已关闭")
	}
	// 配额为 0 表示无限制
	if GlobalConfig.Storage.Temp.DefaultExpireDays < 0 {
		utils.Fatal("配置错误: storage.temp.default_expire_days 不能为负数",
			utils.String("file", ConfigPath))
	}
	// 存储告警默认值
	GlobalConfig.Storage.Alert = NormalizeStorageAlertConfig(GlobalConfig.Storage.Alert)

	// Open API 配置默认值
	if GlobalConfig.OpenAPI.RequestsPerMinute <= 0 {
		GlobalConfig.OpenAPI.RequestsPerMinute = 60
	}
	if GlobalConfig.OpenAPI.BurstSize <= 0 {
		GlobalConfig.OpenAPI.BurstSize = 20
	}
	if GlobalConfig.OpenAPI.IPAccessMode == "" {
		GlobalConfig.OpenAPI.IPAccessMode = "disable"
	}

	// Webhook 配置默认值
	if GlobalConfig.Webhook.TimeoutSeconds <= 0 {
		GlobalConfig.Webhook.TimeoutSeconds = 10
	}
	if GlobalConfig.Webhook.MaxRetries <= 0 {
		GlobalConfig.Webhook.MaxRetries = 3
	}
	if GlobalConfig.Webhook.QueueSize <= 0 {
		GlobalConfig.Webhook.QueueSize = 256
	}
	if GlobalConfig.Webhook.Enabled && len(GlobalConfig.Webhook.EffectiveEndpoints()) == 0 {
		utils.Warn("配置: webhook.enabled=true 但未配置 endpoints（或旧 urls）为空，Webhook 不会发送任何推送")
	}
}

// initRootNames 获取根目录名称映射
// isSetup 表示是否处于初始化引导阶段，setup模式下某些检查会降级为警告
func initRootNames(isSetup bool) {
	if len(GlobalConfig.Storage.Public.RootDirs) == 0 {
		utils.Fatal("根目录配置为空", utils.String("reason", "必须配置至少一个根目录"))
	}
	for i, rootDirConfig := range GlobalConfig.Storage.Public.RootDirs {
		// 展开 ${work_dir} 占位符，并将展开后的绝对路径回写配置（DTO/运行时保持一致）
		expanded := ExpandWorkDirPath(rootDirConfig.Path)
		GlobalConfig.Storage.Public.RootDirs[i].Path = expanded
		rootDirConfig.Path = expanded

		// 检查根目录是否存在（远端存储为虚拟前缀，跳过本地磁盘存在性校验）
		if !StorageBackendIsRemote() {
			if _, err := os.Stat(rootDirConfig.Path); os.IsNotExist(err) {
				if isSetup {
					// 初始化引导阶段，记录警告但不阻止启动
					utils.Warn("配置的根目录不存在（将在设置引导中配置）",
						utils.String("path", rootDirConfig.Path))
				} else {
					utils.Fatal("配置的根目录不存在", utils.String("path", rootDirConfig.Path), utils.String("reason", "请检查配置文件"))
				}
				continue
			}
		}
		dirName := filepath.Base(rootDirConfig.Path)
		if dirName == "." || dirName == "" || dirName == string(os.PathSeparator) || dirName == ".." || dirName == "/" {
			utils.Fatal("无效的根目录名称（路径最后一段为空）",
				utils.String("path", rootDirConfig.Path))
			continue
		}
		if reason := ReservedRootNameReason(dirName); reason != "" {
			// 保留名与私有存储/临时文件共用同一 root_name 键空间，注册后会造成
			// 数据混叠与目录级权限配置误命中。此处跳过注册而非 Fatal，避免既有
			// 部署升级后因历史配置直接无法启动；保存配置时会在入口直接拒绝。
			utils.Warn("根目录名称与系统命名空间冲突，已跳过该目录",
				utils.String("path", rootDirConfig.Path),
				utils.String("name", dirName),
				utils.String("reason", reason))
			continue
		}
		if _, exists := RootNames[dirName]; exists {
			if isSetup {
				utils.Warn("重复的根目录名称（将在设置引导中修正）", utils.String("name", dirName))
			} else {
				utils.Fatal("重复的根目录名称", utils.String("name", dirName))
			}
			continue
		}
		RootNames[dirName] = rootDirConfig.Path
	}
	utils.Info("根目录名称映射创建成功", utils.Int("count", len(RootNames)))
}

// initTempDirectories 初始化临时文件目录
// isSetup 表示是否处于初始化引导阶段，setup模式下失败时记录警告而非终止
func initTempDirectories(isSetup bool) {
	if !GlobalConfig.Storage.Private.Enabled {
		return
	}

	// 展开 ${work_dir} 占位符
	GlobalConfig.Storage.Private.Path = ExpandWorkDirPath(GlobalConfig.Storage.Private.Path)
	GlobalConfig.Storage.Temp.Path = ExpandWorkDirPath(GlobalConfig.Storage.Temp.Path)

	// 远端存储为虚拟前缀，跳过本地目录创建
	if StorageBackendIsRemote() {
		utils.Info("远端存储后端已启用，跳过私有/临时文件本地目录初始化",
			utils.String("backend", GlobalConfig.Storage.Backend))
		return
	}

	// 确保临时文件根目录存在
	if err := os.MkdirAll(GlobalConfig.Storage.Private.Path, 0755); err != nil {
		if isSetup {
			utils.Warn("创建私有文件根目录失败（将在设置引导中配置）",
				utils.String("path", GlobalConfig.Storage.Private.Path), utils.Err(err))
		} else {
			utils.Fatal("创建私有文件根目录失败", utils.Err(err))
		}
		return
	}

	// 创建必要的子目录（文件元数据由数据库维护，仅保留用户目录）
	directories := []string{
		filepath.Join(GlobalConfig.Storage.Private.Path, "users"), // 用户目录
	}

	for _, dir := range directories {
		if err := os.MkdirAll(dir, 0755); err != nil {
			if isSetup {
				utils.Warn("创建私有文件子目录失败（将在设置引导中配置）",
					utils.String("path", dir), utils.Err(err))
			} else {
				utils.Fatal("创建私有文件子目录失败", utils.String("path", dir), utils.Err(err))
			}
		}
	}

	utils.Info("私有文件目录初始化成功", utils.String("path", GlobalConfig.Storage.Private.Path))
}
