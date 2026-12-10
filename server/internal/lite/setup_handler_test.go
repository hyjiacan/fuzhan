package lite

import (
	"bytes"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"fuzhan/internal/appconfig"
	"fuzhan/internal/models"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// setupTestConfig 隔离初始化流程会改写的全局配置与数据库，测试结束后还原。
type setupTestConfig struct {
	appName           string
	initialized       bool
	host              string
	httpEnabled       bool
	httpPort          int
	httpsEnabled      bool
	httpsPort         int
	certFile          string
	keyFile           string
	db                appconfig.DatabaseConfig
	rootDirs          []appconfig.DirectoryConfig
	requireLogin      bool
	allowRegistration bool
	rootNames         map[string]string
	configPath        string
	dbHandle          *gorm.DB
}

// isolateSetupEnv 为初始化相关测试准备干净的配置/数据库环境（配置文件与数据库都落在临时目录）。
func isolateSetupEnv(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()

	prev := setupTestConfig{
		appName:           appconfig.GlobalConfig.App.Name,
		initialized:       appconfig.GlobalConfig.App.Initialized,
		host:              appconfig.GlobalConfig.Server.Host,
		httpEnabled:       appconfig.GlobalConfig.Server.HTTP.Enabled,
		httpPort:          appconfig.GlobalConfig.Server.HTTP.Port,
		httpsEnabled:      appconfig.GlobalConfig.Server.HTTPS.Enabled,
		httpsPort:         appconfig.GlobalConfig.Server.HTTPS.Port,
		certFile:          appconfig.GlobalConfig.Server.TLS.CertFile,
		keyFile:           appconfig.GlobalConfig.Server.TLS.KeyFile,
		db:                appconfig.GlobalConfig.Database,
		rootDirs:          appconfig.GlobalConfig.Storage.Public.RootDirs,
		requireLogin:      appconfig.GlobalConfig.Account.RequireLogin,
		allowRegistration: appconfig.GlobalConfig.Account.AllowRegistration,
		rootNames:         appconfig.RootNames,
		configPath:        appconfig.ConfigPath,
		dbHandle:          appconfig.GetDB(),
	}
	t.Cleanup(func() {
		appconfig.GlobalConfig.App.Name = prev.appName
		appconfig.GlobalConfig.App.Initialized = prev.initialized
		appconfig.GlobalConfig.Server.Host = prev.host
		appconfig.GlobalConfig.Server.HTTP.Enabled = prev.httpEnabled
		appconfig.GlobalConfig.Server.HTTP.Port = prev.httpPort
		appconfig.GlobalConfig.Server.HTTPS.Enabled = prev.httpsEnabled
		appconfig.GlobalConfig.Server.HTTPS.Port = prev.httpsPort
		appconfig.GlobalConfig.Server.TLS.CertFile = prev.certFile
		appconfig.GlobalConfig.Server.TLS.KeyFile = prev.keyFile
		appconfig.GlobalConfig.Database = prev.db
		appconfig.GlobalConfig.Storage.Public.RootDirs = prev.rootDirs
		appconfig.GlobalConfig.Account.RequireLogin = prev.requireLogin
		appconfig.GlobalConfig.Account.AllowRegistration = prev.allowRegistration
		appconfig.RootNames = prev.rootNames
		appconfig.ConfigPath = prev.configPath
		appconfig.SetDB(prev.dbHandle)
	})

	db, err := appconfig.InitDB(&appconfig.DatabaseConfig{Driver: "sqlite", DSN: filepath.Join(dir, "test.db")})
	if err != nil {
		t.Fatalf("初始化测试数据库失败: %v", err)
	}
	if err := db.AutoMigrate(&models.User{}); err != nil {
		t.Fatalf("迁移用户表失败: %v", err)
	}
	appconfig.SetDB(db)
	// 先于临时目录清理关闭连接，否则 Windows 下文件被占用无法删除
	t.Cleanup(func() {
		if sqlDB, err := db.DB(); err == nil {
			sqlDB.Close()
		}
	})

	appconfig.GlobalConfig.App.Initialized = false
	appconfig.ConfigPath = filepath.Join(dir, "fuzhan.yaml")
	return dir
}

// newSetupContext 构造带请求的 gin 上下文（GET / POST 表单）。
func newSetupContext(method, target string, form url.Values) (*gin.Context, *httptest.ResponseRecorder) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	var req *http.Request
	if form != nil {
		req = httptest.NewRequest(method, target, strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	} else {
		req = httptest.NewRequest(method, target, nil)
	}
	c.Request = req
	return c, w
}

// runLiteRequest 直接调用 HandleAll 并补一次 WriteHeaderNow：
// 绕过 gin 引擎时不会自动落状态码（例如 303 跳转没有响应体时），会导致断言看到默认 200。
func runLiteRequest(h *Handlers, method, target string, form url.Values) *httptest.ResponseRecorder {
	c, w := newSetupContext(method, target, form)
	h.HandleAll(c)
	c.Writer.WriteHeaderNow()
	return w
}

// TestLiteSetupPageRender 验证初始化页可渲染，且包含与完整版一致的关键字段。
func TestLiteSetupPageRender(t *testing.T) {
	isolateSetupEnv(t)

	h := &Handlers{}
	w := runLiteRequest(h, http.MethodGet, liteSetupPath, nil)

	if w.Code != http.StatusOK {
		t.Fatalf("期望 200，实际 %d", w.Code)
	}
	body := w.Body.String()
	for _, want := range []string{
		"初始化", `name="app_name"`, `name="host"`, `name="port"`,
		`enctype="multipart/form-data"`, `name="tls_cert_upload"`, `name="tls_key_upload"`,
		`name="db_driver"`, `name="dir1_path"`, `name="dir2_path"`, `name="dir3_path"`,
		"目录 1",
		`name="admin_username"`, `name="admin_password"`,
		`name="require_login"`, `name="allow_registration"`,
		"完成配置",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("初始化页缺少 %q", want)
		}
	}
	// 证书/密钥只允许上传，不再提供路径输入框
	for _, want := range []string{`type="file" name="tls_cert_upload"`, `type="file" name="tls_key_upload"`} {
		if !strings.Contains(body, want) {
			t.Errorf("初始化页缺少上传控件 %q", want)
		}
	}
	for _, banned := range []string{`type="text" name="tls_cert_file"`, `type="text" name="tls_key_file"`} {
		if strings.Contains(body, banned) {
			t.Errorf("证书/密钥不应提供路径输入框 %q", banned)
		}
	}
}

// TestLiteSetupSubmitSuccess 验证提交后配置落盘、初始化置位、管理员创建。
func TestLiteSetupSubmitSuccess(t *testing.T) {
	dir := isolateSetupEnv(t)
	shareDir := filepath.Join(dir, "share")

	form := url.Values{
		"app_name":           {"轻量站"},
		"host":               {"0.0.0.0"},
		"port":               {"8899"},
		"db_driver":          {"sqlite"},
		"dsn":                {filepath.Join(dir, "app.db")},
		"dir1_path":          {shareDir},
		"dir1_quota":         {"1G"},
		"dir1_upload":        {"1"},
		"admin_username":     {"root"},
		"admin_password":     {"password123"},
		"require_login":      {"1"},
		"allow_registration": {"1"},
	}

	h := &Handlers{}
	w := runLiteRequest(h, http.MethodPost, liteSetupPath, form)

	if w.Code != http.StatusSeeOther {
		t.Fatalf("初始化提交成功后应 303 跳离初始化页，实际 %d：%s", w.Code, w.Body.String())
	}
	if loc := w.Header().Get("Location"); loc != "/lite" {
		t.Errorf("期望跳转 /lite，实际 %q", loc)
	}
	if !appconfig.GlobalConfig.App.Initialized {
		t.Error("提交后应标记为已初始化")
	}
	if appconfig.GlobalConfig.App.Name != "轻量站" {
		t.Errorf("应用名称未写入，实际 %q", appconfig.GlobalConfig.App.Name)
	}
	if !appconfig.GlobalConfig.Account.RequireLogin || !appconfig.GlobalConfig.Account.AllowRegistration {
		t.Error("账户与安全开关未写入")
	}
	if len(appconfig.GlobalConfig.Storage.Public.RootDirs) != 1 {
		t.Fatalf("共享目录数量不符，实际 %d", len(appconfig.GlobalConfig.Storage.Public.RootDirs))
	}
	rootDir := appconfig.GlobalConfig.Storage.Public.RootDirs[0]
	if rootDir.Path != shareDir {
		t.Errorf("共享目录路径不符，实际 %q", rootDir.Path)
	}
	if rootDir.Quota != 1024*1024*1024 {
		t.Errorf("配额应解析为 1G，实际 %d", rootDir.Quota)
	}
	if !rootDir.UploadAllowed() {
		t.Error("勾选允许上传后应为允许")
	}
	if appconfig.RootNames[filepath.Base(shareDir)] != shareDir {
		t.Errorf("RootNames 未重建，实际 %v", appconfig.RootNames)
	}
	if _, err := os.Stat(appconfig.ConfigPath); err != nil {
		t.Errorf("配置文件未写入: %v", err)
	}

	var admin models.User
	if err := appconfig.GetDB().Where("username = ?", "root").First(&admin).Error; err != nil {
		t.Fatalf("管理员用户未创建: %v", err)
	}
	if admin.Role != "admin" {
		t.Errorf("管理员角色不符，实际 %q", admin.Role)
	}
}

// TestLiteSetupSubmitValidation 验证缺少目录时拒绝提交，并按原值回填表单。
func TestLiteSetupSubmitValidation(t *testing.T) {
	isolateSetupEnv(t)

	form := url.Values{
		"app_name":       {"轻量站"},
		"host":           {"0.0.0.0"},
		"port":           {"8899"},
		"db_driver":      {"sqlite"},
		"admin_username": {"root"},
		"admin_password": {"password123"},
	}

	h := &Handlers{}
	w := runLiteRequest(h, http.MethodPost, liteSetupPath, form)

	if w.Code != http.StatusBadRequest {
		t.Fatalf("期望 400，实际 %d", w.Code)
	}
	body := w.Body.String()
	if !strings.Contains(body, "至少需要配置一个共享目录") {
		t.Errorf("应展示目录校验错误\n%s", body)
	}
	if !strings.Contains(body, `value="轻量站"`) {
		t.Errorf("校验失败应回填应用名称\n%s", body)
	}
	if appconfig.GlobalConfig.App.Initialized {
		t.Error("校验失败不应标记为已初始化")
	}
}

// TestLiteSetupSubmitUploadTLS 验证证书/密钥可通过上传文件方式提供，并落盘到配置目录下的 certs。
func TestLiteSetupSubmitUploadTLS(t *testing.T) {
	dir := isolateSetupEnv(t)

	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	for k, v := range map[string]string{
		"app_name":       "轻量站",
		"host":           "0.0.0.0",
		"port":           "8899",
		"https_enabled":  "1",
		"https_port":     "8443",
		"db_driver":      "sqlite",
		"dsn":            filepath.Join(dir, "app.db"),
		"dir1_path":      filepath.Join(dir, "share"),
		"admin_username": "root",
		"admin_password": "password123",
	} {
		if err := mw.WriteField(k, v); err != nil {
			t.Fatalf("写入表单字段 %s 失败: %v", k, err)
		}
	}
	certPart, err := mw.CreateFormFile("tls_cert_upload", "server.pem")
	if err != nil {
		t.Fatalf("构造证书表单失败: %v", err)
	}
	if _, err := certPart.Write([]byte("CERT-DATA")); err != nil {
		t.Fatalf("写入证书内容失败: %v", err)
	}
	keyPart, err := mw.CreateFormFile("tls_key_upload", "server.key")
	if err != nil {
		t.Fatalf("构造密钥表单失败: %v", err)
	}
	if _, err := keyPart.Write([]byte("KEY-DATA")); err != nil {
		t.Fatalf("写入密钥内容失败: %v", err)
	}
	if err := mw.Close(); err != nil {
		t.Fatalf("结束 multipart 失败: %v", err)
	}

	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, liteSetupPath, &buf)
	c.Request.Header.Set("Content-Type", mw.FormDataContentType())

	h := &Handlers{}
	h.HandleAll(c)
	c.Writer.WriteHeaderNow()

	if w.Code != http.StatusSeeOther {
		t.Fatalf("上传证书后提交应成功并跳离初始化页，实际 %d：%s", w.Code, w.Body.String())
	}
	if !appconfig.GlobalConfig.Server.HTTPS.Enabled {
		t.Error("应启用 HTTPS")
	}
	certPath := filepath.Join(dir, "certs", "server.pem")
	keyPath := filepath.Join(dir, "certs", "server.key")
	if appconfig.GlobalConfig.Server.TLS.CertFile != certPath {
		t.Errorf("证书路径不符，期望 %q，实际 %q", certPath, appconfig.GlobalConfig.Server.TLS.CertFile)
	}
	if appconfig.GlobalConfig.Server.TLS.KeyFile != keyPath {
		t.Errorf("密钥路径不符，期望 %q，实际 %q", keyPath, appconfig.GlobalConfig.Server.TLS.KeyFile)
	}
	for _, p := range []string{certPath, keyPath} {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("上传文件未落盘: %v", err)
		}
	}
}

// TestLiteSetupUninitializedRedirect 验证未初始化时 /lite 任意页面都引导到初始化页。
func TestLiteSetupUninitializedRedirect(t *testing.T) {
	isolateSetupEnv(t)

	h := &Handlers{}
	for _, target := range []string{"/lite", "/lite/login", "/lite?q=abc"} {
		w := runLiteRequest(h, http.MethodGet, target, nil)
		if w.Code != http.StatusFound {
			t.Errorf("%s 期望 302，实际 %d", target, w.Code)
			continue
		}
		if loc := w.Header().Get("Location"); loc != liteSetupPath {
			t.Errorf("%s 期望跳转 %s，实际 %q", target, liteSetupPath, loc)
		}
	}

	// POST（如表单登出）跳转用 303，避免浏览器重放表单
	w := runLiteRequest(h, http.MethodPost, "/lite/logout", url.Values{})
	if w.Code != http.StatusSeeOther {
		t.Errorf("POST /lite/logout 期望 303，实际 %d", w.Code)
	}
	if loc := w.Header().Get("Location"); loc != liteSetupPath {
		t.Errorf("POST /lite/logout 期望跳转 %s，实际 %q", liteSetupPath, loc)
	}

	// 尾部斜杠同样引导到初始化页，而不是落到浏览分支
	w = runLiteRequest(h, http.MethodGet, "/lite/setup/", nil)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `name="app_name"`) {
		t.Errorf("未初始化时 /lite/setup/ 应直接渲染初始化表单，实际 %d", w.Code)
	}
}

// TestLiteSetupInitializedRedirect 验证已初始化后初始化页回到浏览页。
func TestLiteSetupInitializedRedirect(t *testing.T) {
	isolateSetupEnv(t)
	appconfig.GlobalConfig.App.Initialized = true

	h := &Handlers{}
	w := runLiteRequest(h, http.MethodGet, liteSetupPath, nil)

	if w.Code != http.StatusFound {
		t.Fatalf("期望 302，实际 %d", w.Code)
	}
	if loc := w.Header().Get("Location"); loc != "/lite" {
		t.Errorf("期望跳转 /lite，实际 %q", loc)
	}

	// 初始化后重复提交（如浏览器回退再提交）：POST 用 303 回浏览页
	w = runLiteRequest(h, http.MethodPost, liteSetupPath, url.Values{"app_name": {"x"}})
	if w.Code != http.StatusSeeOther {
		t.Errorf("POST 已初始化的 setup 期望 303，实际 %d", w.Code)
	}
	if loc := w.Header().Get("Location"); loc != "/lite" {
		t.Errorf("POST 期望跳转 /lite，实际 %q", loc)
	}

	// 尾部斜杠与 HEAD 也必须走同一套状态判定，不能绕到浏览分支
	w = runLiteRequest(h, http.MethodGet, liteSetupPath+"/", nil)
	if w.Code != http.StatusFound {
		t.Errorf("GET /lite/setup/ 期望 302，实际 %d", w.Code)
	}
	w = runLiteRequest(h, http.MethodHead, liteSetupPath, nil)
	if w.Code != http.StatusFound {
		t.Errorf("HEAD /lite/setup 期望 302，实际 %d", w.Code)
	}
}
