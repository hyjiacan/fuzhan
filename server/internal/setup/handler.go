package setup

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"fuzhan/internal/appconfig"
	"fuzhan/internal/branding"
	"fuzhan/internal/models"
	"fuzhan/internal/utils"
	"github.com/gin-gonic/gin"
	"golang.org/x/crypto/bcrypt"
	"gopkg.in/yaml.v3"
)

// NetworkInterface 网络接口信息
type NetworkInterface struct {
	IP   string `json:"ip"`
	Name string `json:"name"`
}

// SetupHandler 配置引导处理器
type SetupHandler struct{}

// NewSetupHandler 创建配置引导处理器实例
func NewSetupHandler() *SetupHandler {
	return &SetupHandler{}
}

// IsInitialized 检查是否已初始化。
// 该接口在强制登录白名单内、匿名可访问，只返回 initialized 布尔值
// （前端启动流程与匿名访客仅依赖该字段）。共享目录等信息属于业务配置，
// 由受保护的 GET /api/v1/web/config 下发。
func (h *SetupHandler) IsInitialized(c *gin.Context) {
	utils.HandleSuccess(c, http.StatusOK, "", gin.H{
		"initialized": appconfig.GlobalConfig.App.Initialized,
	})
}

// SetupConfigRequest 配置保存请求
type SetupConfigRequest struct {
	AppName           string                      `json:"app_name" binding:"max=64"`
	Host              string                      `json:"host" binding:"max=255"`
	Port              int                         `json:"port"`
	HTTPSEnabled      bool                        `json:"https_enabled"`
	HTTPSPort         int                         `json:"https_port"`
	TLSCertFile       string                      `json:"tls_cert_file"`
	TLSKeyFile        string                      `json:"tls_key_file"`
	AdminUsername     string                      `json:"admin_username" binding:"max=64"`
	AdminPassword     string                      `json:"admin_password" binding:"max=128"`
	Database          appconfig.DatabaseConfig    `json:"database"`
	RootDirs          []appconfig.DirectoryConfig `json:"root_dirs"`
	Initialized       bool                        `json:"initialized"`
	RequireLogin      bool                        `json:"require_login"`      // 是否强制登录（默认 false，保持与现有默认行为一致）
	AllowRegistration bool                        `json:"allow_registration"` // 是否允许注册（默认 false，保持与现有默认行为一致）
}

// ConfigError 配置应用失败：Status 为调用方应返回的 HTTP 状态码（400 校验失败 / 500 内部错误）。
type ConfigError struct {
	Status  int
	Message string
}

// Error 实现 error 接口
func (e *ConfigError) Error() string { return e.Message }

// configErr 构造带状态码的配置错误
func configErr(status int, format string, a ...any) error {
	return &ConfigError{Status: status, Message: fmt.Sprintf(format, a...)}
}

// ApplyConfig 校验并应用初始化配置：写回配置文件、创建管理员、触发热生效钩子。
// 供 JSON 接口（SaveConfig）与轻量版表单（/lite/setup）共用，保证两端行为一致。
func ApplyConfig(req SetupConfigRequest) error {
	// 验证必需字段
	if len(req.RootDirs) == 0 {
		return configErr(http.StatusBadRequest, "至少需要配置一个共享目录")
	}
	if req.AdminPassword == "" {
		return configErr(http.StatusBadRequest, "请设置管理员密码")
	}
	// 初始化设置的账号同样遵循系统设置中的用户名/密码策略（未配置时使用默认策略）
	if req.AdminUsername != "" {
		if msg := appconfig.ValidateUsername(req.AdminUsername); msg != "" {
			return configErr(http.StatusBadRequest, "管理员%s", msg)
		}
	}
	if msg := appconfig.ValidatePassword(req.AdminUsername, req.AdminPassword); msg != "" {
		return configErr(http.StatusBadRequest, "管理员%s", msg)
	}

	// 更新配置
	appconfig.GlobalConfig.App.Name = req.AppName
	appconfig.GlobalConfig.App.Initialized = true
	appconfig.GlobalConfig.Server.Host = req.Host
	appconfig.GlobalConfig.Server.HTTP.Port = req.Port
	if !appconfig.GlobalConfig.Server.HTTP.Enabled {
		appconfig.GlobalConfig.Server.HTTP.Enabled = true
	}
	appconfig.GlobalConfig.Server.HTTPS.Enabled = req.HTTPSEnabled
	if req.HTTPSPort > 0 {
		appconfig.GlobalConfig.Server.HTTPS.Port = req.HTTPSPort
	}
	if req.TLSCertFile != "" {
		appconfig.GlobalConfig.Server.TLS.CertFile = req.TLSCertFile
	}
	if req.TLSKeyFile != "" {
		appconfig.GlobalConfig.Server.TLS.KeyFile = req.TLSKeyFile
	}
	appconfig.GlobalConfig.Database = req.Database
	appconfig.GlobalConfig.Storage.Public.RootDirs = req.RootDirs
	appconfig.GlobalConfig.Account.RequireLogin = req.RequireLogin
	appconfig.GlobalConfig.Account.AllowRegistration = req.AllowRegistration

	// 重建 RootNames 映射（确保新配置的根目录名可被后续请求识别）
	if len(req.RootDirs) > 0 {
		newRootNames := map[string]string{}
		for _, dir := range req.RootDirs {
			dirName := filepath.Base(dir.Path)
			if dirName != "" {
				newRootNames[dirName] = dir.Path
			}
		}
		appconfig.RootNames = newRootNames
	}

	// 创建管理员用户
	if req.AdminUsername != "" && req.AdminPassword != "" {
		hashedPassword, err := bcrypt.GenerateFromPassword([]byte(req.AdminPassword), bcrypt.DefaultCost)
		if err != nil {
			return configErr(http.StatusInternalServerError, "密码加密失败: %v", err)
		}

		user := models.User{
			Username:     req.AdminUsername,
			PasswordHash: string(hashedPassword),
			Role:         "admin",
		}

		// 检查是否已存在，不存在则创建
		db := appconfig.GetDB()
		var existing models.User
		if err := db.Where("username = ?", req.AdminUsername).First(&existing).Error; err != nil {
			if err := db.Create(&user).Error; err != nil {
				return configErr(http.StatusInternalServerError, "创建管理员用户失败: %v", err)
			}
		} else {
			// 更新已存在的用户为管理员
			existing.PasswordHash = string(hashedPassword)
			existing.Role = "admin"
			db.Save(&existing)
		}
	}

	// 写回配置文件（使用启动时解析的绝对路径，避免工作目录不同导致的问题）
	configPath := appconfig.ConfigPath
	data, err := yaml.Marshal(appconfig.GlobalConfig)
	if err != nil {
		return configErr(http.StatusInternalServerError, "序列化配置失败: %v", err)
	}

	// 配置文件可能含 JWT 密钥等敏感字段，写权限收紧为仅属主可读写（0600）
	if err := os.WriteFile(configPath, data, 0600); err != nil {
		return configErr(http.StatusInternalServerError, "保存配置失败: %v", err)
	}

	// 触发热更新钩子
	appconfig.RunOnSaveHooks()
	return nil
}

// SaveConfig 保存配置（仅在未初始化时可用）
func (h *SetupHandler) SaveConfig(c *gin.Context) {
	// 初始化后禁止访问
	if appconfig.GlobalConfig.App.Initialized {
		utils.HandleForbidden(c, "系统已初始化，禁止修改配置")
		return
	}

	var req SetupConfigRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		utils.HandleBadRequest(c, "请求数据格式错误: "+err.Error(), nil)
		return
	}

	if err := ApplyConfig(req); err != nil {
		var ce *ConfigError
		if errors.As(err, &ce) && ce.Status == http.StatusBadRequest {
			utils.HandleBadRequest(c, ce.Message, nil)
			return
		}
		utils.HandleErrorCompat(c, http.StatusInternalServerError, err.Error(), nil)
		return
	}

	utils.HandleSuccess(c, http.StatusOK, "配置保存成功，配置已热生效", nil)
}

// ValidateAndCreateDir 校验共享目录路径：不存在时自动创建。
// 返回 created 表示本次调用创建了目录；校验失败返回可直接展示给用户的错误。
func ValidateAndCreateDir(rawPath string) (bool, error) {
	// 标准化路径：将正斜杠转为反斜杠（Windows兼容）
	path := strings.ReplaceAll(rawPath, "/", string(os.PathSeparator))
	if os.PathSeparator != '/' {
		path = strings.ReplaceAll(path, "\\", string(os.PathSeparator))
	}

	info, err := os.Stat(path)
	if os.IsNotExist(err) {
		// 尝试创建目录
		if err := os.MkdirAll(path, 0o755); err != nil {
			return false, fmt.Errorf("无法创建目录: %v", err)
		}
		return true, nil
	}
	if err != nil {
		return false, fmt.Errorf("无法访问路径: %v", err)
	}
	if !info.IsDir() {
		return false, errors.New("路径不是目录")
	}
	return false, nil
}

// ValidateDirectory 验证目录（初始化后由路由层拦截返回 404）
func (h *SetupHandler) ValidateDirectory(c *gin.Context) {
	var req struct {
		Path string `json:"path"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		utils.HandleBadRequest(c, "请求数据格式错误", nil)
		return
	}

	if req.Path == "" {
		utils.HandleBadRequest(c, "目录路径不能为空", nil)
		return
	}

	created, err := ValidateAndCreateDir(req.Path)
	if err != nil {
		utils.HandleErrorCompat(c, http.StatusBadRequest, err.Error(), nil)
		return
	}
	if created {
		utils.HandleSuccess(c, http.StatusOK, "目录已创建", gin.H{
			"created": true,
			"exists":  true,
		})
		return
	}

	utils.HandleSuccess(c, http.StatusOK, "目录有效", gin.H{
		"exists": true,
	})
}

// ListNetworkInterfaces 返回可选监听地址（固定包含 0.0.0.0 与 ::），供初始化页面下拉使用。
func ListNetworkInterfaces() ([]NetworkInterface, error) {
	interfaces, err := net.Interfaces()
	if err != nil {
		return nil, err
	}

	// 始终添加 0.0.0.0 选项
	result := []NetworkInterface{
		{IP: "0.0.0.0", Name: "所有接口"},
		{IP: "::", Name: "所有接口 (IPv6)"},
	}

	for _, iface := range interfaces {
		// 跳过禁用的接口
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback == 0 && iface.Flags&net.FlagRunning == 0 {
			continue
		}

		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}

		for _, addr := range addrs {
			ipNet, ok := addr.(*net.IPNet)
			if !ok {
				continue
			}

			ip := ipNet.IP
			// 只处理 IPv4 且非回环
			if ip != nil && ip.To4() != nil && !ip.IsLoopback() {
				result = append(result, NetworkInterface{
					IP:   ip.String(),
					Name: iface.Name,
				})
			}
		}
	}
	return result, nil
}

// GetNetworkInterfaces 获取本机网络接口列表（初始化后由路由层拦截返回 404）
func (h *SetupHandler) GetNetworkInterfaces(c *gin.Context) {
	result, err := ListNetworkInterfaces()
	if err != nil {
		utils.HandleErrorCompat(c, http.StatusInternalServerError, "获取网络接口失败: "+err.Error(), nil)
		return
	}
	utils.HandleSuccess(c, http.StatusOK, "", result)
}

// DefaultSetupValues 初始化页面的默认值（来自嵌入的示例配置）。
type DefaultSetupValues struct {
	AppName  string
	Host     string
	Port     int
	DBDriver string
	DSN      string
}

// LoadDefaultSetupValues 从嵌入的示例配置读取初始化默认值。
func LoadDefaultSetupValues() (DefaultSetupValues, error) {
	data, err := appconfig.DefaultConfigFS.ReadFile("fuzhan.sample.yaml")
	if err != nil {
		return DefaultSetupValues{}, fmt.Errorf("读取默认配置失败: %v", err)
	}

	// 解析 YAML 获取默认值
	var defaultConfig struct {
		App struct {
			Name string `yaml:"name"`
		} `yaml:"app"`
		Server struct {
			Host string `yaml:"host"`
			HTTP struct {
				Port int `yaml:"port"`
			} `yaml:"http"`
		} `yaml:"server"`
		Database struct {
			Driver string `yaml:"driver"`
			DSN    string `yaml:"dsn"`
		} `yaml:"database"`
	}

	if err := yaml.Unmarshal(data, &defaultConfig); err != nil {
		return DefaultSetupValues{}, fmt.Errorf("解析默认配置失败: %v", err)
	}

	return DefaultSetupValues{
		AppName:  defaultConfig.App.Name,
		Host:     defaultConfig.Server.Host,
		Port:     defaultConfig.Server.HTTP.Port,
		DBDriver: defaultConfig.Database.Driver,
		DSN:      defaultConfig.Database.DSN,
	}, nil
}

// GetDefaultConfig 获取默认配置（从嵌入的示例配置读取）
func (h *SetupHandler) GetDefaultConfig(c *gin.Context) {
	// 仅在未初始化时可用
	if appconfig.GlobalConfig.App.Initialized {
		utils.HandleForbidden(c, "系统已初始化，禁止访问默认配置")
		return
	}

	v, err := LoadDefaultSetupValues()
	if err != nil {
		utils.HandleErrorCompat(c, http.StatusInternalServerError, err.Error(), nil)
		return
	}

	utils.HandleSuccess(c, http.StatusOK, "", gin.H{
		"app_name":  v.AppName,
		"host":      v.Host,
		"port":      v.Port,
		"db_driver": v.DBDriver,
		"dsn":       v.DSN,
		// 已上传的自定义品牌图（可能在上一步设置过，此处回显）
		"logo_url":    branding.LogoURL(),
		"favicon_url": branding.FaviconURL(),
	})
}
