package lite

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"fuzhan/internal/appconfig"
	"fuzhan/internal/setup"
	"fuzhan/internal/utils"

	"github.com/gin-gonic/gin"
)

// liteSetupPath 轻量版初始化页路径（服务器渲染，功能与完整版 /#/setup 一致）
const liteSetupPath = "/lite/setup"

// liteSetupDirRows 初始化页固定渲染的共享目录行数（留空的行提交时忽略）
const liteSetupDirRows = 3

// hostOption 监听地址下拉项
type hostOption struct {
	Value    string
	Label    string
	Selected bool
}

// setupDirRow 共享目录录入行
type setupDirRow struct {
	No            int    // 展示用序号（从 1 开始）
	Key           string // 表单字段前缀：dir1 / dir2 / dir3
	Path          string
	Quota         string
	UploadEnabled bool
}

// setupFormValues 初始化表单值（提交失败时原样回填）
type setupFormValues struct {
	AppName      string
	Host         string
	Port         string
	HTTPSEnabled bool
	HTTPSPort    string
	TLSCertFile  string
	TLSKeyFile   string

	DBDriver string
	DSN      string

	MySQLHost     string
	MySQLPort     string
	MySQLUser     string
	MySQLPassword string
	MySQLDatabase string

	PostgresHost     string
	PostgresPort     string
	PostgresUser     string
	PostgresPassword string
	PostgresDatabase string

	AdminUsername     string
	AdminPassword     string
	RequireLogin      bool
	AllowRegistration bool

	Dirs []setupDirRow
}

// setupPageView 初始化页渲染数据
type setupPageView struct {
	Title       string
	AppName     string
	LogoPath    string
	Error       string
	Success     bool
	SuccessURL  string // 监听地址/端口变化时提示的新访问地址
	Values      setupFormValues
	HostOptions []hostOption
}

// HandleSetupPage GET /lite/setup：渲染初始化表单；系统已初始化时回到浏览页。
func (h *Handlers) HandleSetupPage(c *gin.Context) {
	if appconfig.GlobalConfig.App.Initialized {
		redirectTo(c, "/lite")
		return
	}
	renderSetupPage(c, setupPageView{Values: defaultSetupValues()}, http.StatusOK)
}

// HandleSetupSubmit POST /lite/setup：解析表单并应用初始化配置。
// 校验/写入失败时按原值回填表单并展示原因，成功则渲染完成页。
func (h *Handlers) HandleSetupSubmit(c *gin.Context) {
	if appconfig.GlobalConfig.App.Initialized {
		redirectTo(c, "/lite")
		return
	}

	form := parseSetupForm(c)
	if err := saveSetupTLSFiles(c, &form); err != nil {
		renderSetupPage(c, setupPageView{Error: err.Error(), Values: form}, http.StatusBadRequest)
		return
	}
	req, err := buildSetupRequest(form)
	if err != nil {
		renderSetupPage(c, setupPageView{Error: err.Error(), Values: form}, http.StatusBadRequest)
		return
	}

	// 监听地址是否变化需在应用配置前判定（ApplyConfig 会就地改写全局配置）
	oldHost := appconfig.GlobalConfig.Server.Host
	oldPort := appconfig.GlobalConfig.Server.HTTP.Port

	if err := setup.ApplyConfig(req); err != nil {
		status := http.StatusInternalServerError
		var ce *setup.ConfigError
		if errors.As(err, &ce) && ce.Status == http.StatusBadRequest {
			status = http.StatusBadRequest
		}
		renderSetupPage(c, setupPageView{Error: err.Error(), Values: form}, status)
		return
	}

	view := setupPageView{Success: true}
	if req.Host != oldHost || req.Port != oldPort {
		view.SuccessURL = setupAccessURL(c, req)
	}
	renderSetupPage(c, view, http.StatusOK)
}

// renderSetupPage 渲染初始化页（含模板解析与页头信息补全）。
func renderSetupPage(c *gin.Context, v setupPageView, status int) {
	tmpl, err := setupTmpl()
	if err != nil {
		utils.Error("解析轻量版初始化页模板失败", utils.Err(err))
		http.Error(c.Writer, "internal server error", http.StatusInternalServerError)
		return
	}
	name := appNameOf(appconfig.GlobalConfig.App.Name)
	v.Title = name + " - 初始化 - " + liteName
	v.AppName = name
	v.LogoPath = "/assets/icons/logo.png"
	if !v.Success {
		v.HostOptions = setupHostOptions(v.Values.Host)
	}
	c.Status(status)
	if err := tmpl.Execute(c.Writer, v); err != nil {
		utils.Error("渲染轻量版初始化页失败", utils.Err(err))
	}
}

// defaultSetupValues 初始化表单默认值：优先取嵌入示例配置，取不到时用内置默认值。
func defaultSetupValues() setupFormValues {
	v := setupFormValues{
		Host:             "0.0.0.0",
		Port:             "8888",
		HTTPSPort:        "8443",
		DBDriver:         "sqlite",
		DSN:              "fuzhan.db",
		MySQLHost:        "localhost",
		MySQLPort:        "3306",
		MySQLUser:        "root",
		MySQLDatabase:    "fuzhan",
		PostgresHost:     "localhost",
		PostgresPort:     "5432",
		PostgresUser:     "postgres",
		PostgresDatabase: "fuzhan",
		AdminUsername:    "admin",
	}
	if dv, err := setup.LoadDefaultSetupValues(); err == nil {
		if dv.AppName != "" {
			v.AppName = dv.AppName
		}
		if dv.Host != "" {
			v.Host = dv.Host
		}
		if dv.Port > 0 {
			v.Port = strconv.Itoa(dv.Port)
		}
		if dv.DBDriver != "" {
			v.DBDriver = dv.DBDriver
		}
		if dv.DSN != "" {
			v.DSN = dv.DSN
		}
	}
	v.Dirs = newSetupDirRows()
	return v
}

// newSetupDirRows 生成固定数量的空白目录行（默认允许上传，与完整版一致）。
func newSetupDirRows() []setupDirRow {
	rows := make([]setupDirRow, 0, liteSetupDirRows)
	for i := 0; i < liteSetupDirRows; i++ {
		rows = append(rows, setupDirRow{
			No:            i + 1,
			Key:           "dir" + strconv.Itoa(i+1),
			UploadEnabled: true,
		})
	}
	return rows
}

// setupHostOptions 组装监听地址下拉项：本机网卡 + 当前配置值兜底。
func setupHostOptions(current string) []hostOption {
	interfaces, err := setup.ListNetworkInterfaces()
	if err != nil || len(interfaces) == 0 {
		interfaces = []setup.NetworkInterface{
			{IP: "0.0.0.0", Name: "所有接口"},
			{IP: "::", Name: "所有接口 (IPv6)"},
		}
	}
	opts := make([]hostOption, 0, len(interfaces)+1)
	found := false
	for _, it := range interfaces {
		if it.IP == current {
			found = true
		}
		opts = append(opts, hostOption{
			Value:    it.IP,
			Label:    it.Name + " (" + it.IP + ")",
			Selected: it.IP == current,
		})
	}
	if !found && current != "" {
		opts = append([]hostOption{{Value: current, Label: current + "（当前配置）", Selected: true}}, opts...)
	}
	return opts
}

// parseSetupForm 解析初始化表单（POST urlencoded）。
func parseSetupForm(c *gin.Context) setupFormValues {
	f := setupFormValues{
		AppName:           strings.TrimSpace(c.PostForm("app_name")),
		Host:              strings.TrimSpace(c.PostForm("host")),
		Port:              strings.TrimSpace(c.PostForm("port")),
		HTTPSEnabled:      formChecked(c, "https_enabled"),
		HTTPSPort:         strings.TrimSpace(c.PostForm("https_port")),
		TLSCertFile:       strings.TrimSpace(c.PostForm("tls_cert_file")),
		TLSKeyFile:        strings.TrimSpace(c.PostForm("tls_key_file")),
		DBDriver:          strings.TrimSpace(c.PostForm("db_driver")),
		DSN:               strings.TrimSpace(c.PostForm("dsn")),
		MySQLHost:         strings.TrimSpace(c.PostForm("mysql_host")),
		MySQLPort:         strings.TrimSpace(c.PostForm("mysql_port")),
		MySQLUser:         strings.TrimSpace(c.PostForm("mysql_user")),
		MySQLPassword:     c.PostForm("mysql_password"),
		MySQLDatabase:     strings.TrimSpace(c.PostForm("mysql_database")),
		PostgresHost:      strings.TrimSpace(c.PostForm("postgres_host")),
		PostgresPort:      strings.TrimSpace(c.PostForm("postgres_port")),
		PostgresUser:      strings.TrimSpace(c.PostForm("postgres_user")),
		PostgresPassword:  c.PostForm("postgres_password"),
		PostgresDatabase:  strings.TrimSpace(c.PostForm("postgres_database")),
		AdminUsername:     strings.TrimSpace(c.PostForm("admin_username")),
		AdminPassword:     c.PostForm("admin_password"),
		RequireLogin:      formChecked(c, "require_login"),
		AllowRegistration: formChecked(c, "allow_registration"),
	}
	for i := 0; i < liteSetupDirRows; i++ {
		key := "dir" + strconv.Itoa(i+1)
		f.Dirs = append(f.Dirs, setupDirRow{
			No:            i + 1,
			Key:           key,
			Path:          strings.TrimSpace(c.PostForm(key + "_path")),
			Quota:         strings.TrimSpace(c.PostForm(key + "_quota")),
			UploadEnabled: formChecked(c, key+"_upload"),
		})
	}
	return f
}

// formChecked 判断复选框是否被勾选（值可能为 "1"/"on"）。
func formChecked(c *gin.Context, name string) bool {
	switch c.PostForm(name) {
	case "1", "on", "true":
		return true
	}
	return false
}

// setupUploadMaxBytes 证书/密钥上传大小上限（正常证书远小于该值）
const setupUploadMaxBytes = 1 << 20

// saveSetupTLSFiles 处理证书/密钥文件上传：落盘到 <配置目录>/certs 并回填表单路径。
// 未选择文件时保留原有路径，便于二次提交（表单校验失败后再提交）不丢失已上传文件。
func saveSetupTLSFiles(c *gin.Context, f *setupFormValues) error {
	certPath, err := saveSetupUpload(c, "tls_cert_upload", []string{".pem", ".crt"})
	if err != nil {
		return err
	}
	if certPath != "" {
		f.TLSCertFile = certPath
	}
	keyPath, err := saveSetupUpload(c, "tls_key_upload", []string{".key"})
	if err != nil {
		return err
	}
	if keyPath != "" {
		f.TLSKeyFile = keyPath
	}
	return nil
}

// saveSetupUpload 保存单个上传文件；未选择文件时返回空路径与 nil。
func saveSetupUpload(c *gin.Context, field string, allowedExts []string) (string, error) {
	fh, err := c.FormFile(field)
	if err != nil {
		// multipart 中缺少该字段表示未上传，按「不修改」处理
		return "", nil
	}
	if fh.Size > setupUploadMaxBytes {
		return "", fmt.Errorf("文件 %s 过大，仅支持 1MB 以内的证书/密钥", fh.Filename)
	}
	name := filepath.Base(fh.Filename)
	ext := strings.ToLower(filepath.Ext(name))
	allowed := false
	for _, e := range allowedExts {
		if ext == e {
			allowed = true
			break
		}
	}
	if !allowed {
		return "", fmt.Errorf("文件 %s 格式不支持，仅允许 %s", name, strings.Join(allowedExts, " / "))
	}

	dir := setupCertsDir()
	if mkErr := os.MkdirAll(dir, 0o755); mkErr != nil {
		return "", fmt.Errorf("创建证书目录失败：%v", mkErr)
	}
	dst := filepath.Join(dir, name)
	if saveErr := c.SaveUploadedFile(fh, dst); saveErr != nil {
		return "", fmt.Errorf("保存文件 %s 失败：%v", name, saveErr)
	}
	return dst, nil
}

// setupCertsDir 证书/密钥落盘目录：与配置文件同级，便于随配置一起备份迁移。
func setupCertsDir() string {
	base := filepath.Dir(appconfig.ConfigPath)
	if base == "" {
		base = "."
	}
	return filepath.Join(base, "certs")
}

// buildSetupRequest 把表单值转换为初始化请求：与完整版一致地拼 DSN、解析配额并校验目录。
func buildSetupRequest(f setupFormValues) (setup.SetupConfigRequest, error) {
	var req setup.SetupConfigRequest

	if f.AppName == "" {
		return req, errors.New("请填写应用名称")
	}
	port, err := strconv.Atoi(f.Port)
	if err != nil || port < 1 || port > 65535 {
		return req, errors.New("服务端口需为 1-65535 之间的整数")
	}
	req.AppName = f.AppName
	req.Host = f.Host
	req.Port = port

	req.HTTPSEnabled = f.HTTPSEnabled
	if f.HTTPSEnabled {
		httpsPort, perr := strconv.Atoi(f.HTTPSPort)
		if perr != nil || httpsPort < 1 || httpsPort > 65535 {
			return req, errors.New("HTTPS 端口需为 1-65535 之间的整数")
		}
		if f.TLSCertFile == "" || f.TLSKeyFile == "" {
			return req, errors.New("启用 HTTPS 需上传或填写证书文件与密钥文件")
		}
		req.HTTPSPort = httpsPort
	}
	req.TLSCertFile = f.TLSCertFile
	req.TLSKeyFile = f.TLSKeyFile

	dsn, err := buildSetupDSN(f)
	if err != nil {
		return req, err
	}
	req.Database = appconfig.DatabaseConfig{Driver: f.DBDriver, DSN: dsn}

	for _, row := range f.Dirs {
		if row.Path == "" {
			continue
		}
		quota, qerr := appconfig.ParseQuotaString(row.Quota)
		if qerr != nil {
			return req, fmt.Errorf("目录 %s 的配额格式错误：%v", row.Path, qerr)
		}
		if _, verr := setup.ValidateAndCreateDir(row.Path); verr != nil {
			return req, fmt.Errorf("目录 %s 校验失败：%v", row.Path, verr)
		}
		allowUpload := row.UploadEnabled
		req.RootDirs = append(req.RootDirs, appconfig.DirectoryConfig{
			Path:        row.Path,
			Quota:       quota,
			AllowUpload: &allowUpload,
		})
	}
	if len(req.RootDirs) == 0 {
		return req, errors.New("至少需要配置一个共享目录")
	}

	req.AdminUsername = f.AdminUsername
	if req.AdminUsername == "" {
		req.AdminUsername = "admin"
	}
	req.AdminPassword = f.AdminPassword
	req.RequireLogin = f.RequireLogin
	req.AllowRegistration = f.AllowRegistration
	return req, nil
}

// buildSetupDSN 按数据库类型拼装 DSN（口径与完整版 SetupView 完全一致）。
func buildSetupDSN(f setupFormValues) (string, error) {
	switch f.DBDriver {
	case "sqlite":
		if f.DSN == "" {
			return "fuzhan.db", nil
		}
		return f.DSN, nil
	case "mysql":
		port, err := strconv.Atoi(f.MySQLPort)
		if err != nil || port < 1 || port > 65535 {
			return "", errors.New("MySQL 端口需为 1-65535 之间的整数")
		}
		if f.MySQLHost == "" || f.MySQLUser == "" || f.MySQLDatabase == "" {
			return "", errors.New("MySQL 需填写主机地址、用户名与数据库名")
		}
		passwordPart := "@"
		if f.MySQLPassword != "" {
			passwordPart = f.MySQLPassword + "@"
		}
		return fmt.Sprintf("%s:%stcp(%s:%d)/%s?charset=utf8mb4&parseTime=True&loc=Local",
			f.MySQLUser, passwordPart, f.MySQLHost, port, f.MySQLDatabase), nil
	case "postgres":
		port, err := strconv.Atoi(f.PostgresPort)
		if err != nil || port < 1 || port > 65535 {
			return "", errors.New("PostgreSQL 端口需为 1-65535 之间的整数")
		}
		if f.PostgresHost == "" || f.PostgresUser == "" || f.PostgresDatabase == "" {
			return "", errors.New("PostgreSQL 需填写主机地址、用户名与数据库名")
		}
		parts := []string{
			"host=" + f.PostgresHost,
			"port=" + strconv.Itoa(port),
			"user=" + f.PostgresUser,
			"dbname=" + f.PostgresDatabase,
		}
		if f.PostgresPassword != "" {
			parts = append(parts, "password="+f.PostgresPassword)
		}
		return strings.Join(parts, " ") + " sslmode=disable", nil
	}
	return "", errors.New("请选择数据库类型（SQLite / MySQL / PostgreSQL）")
}

// setupAccessURL 返回监听地址变更后的新访问地址（通配地址回退为当前请求的主机名）。
func setupAccessURL(c *gin.Context, req setup.SetupConfigRequest) string {
	host := req.Host
	if host == "" || host == "0.0.0.0" || host == "::" {
		host = c.Request.Host
		if i := strings.LastIndex(host, ":"); i > 0 && !strings.Contains(host, "]") {
			host = host[:i]
		}
	}
	scheme := "http"
	port := req.Port
	if req.HTTPSEnabled {
		scheme = "https"
		if req.HTTPSPort > 0 {
			port = req.HTTPSPort
		}
	}
	return fmt.Sprintf("%s://%s:%d/lite", scheme, host, port)
}
