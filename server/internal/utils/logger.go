package utils

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"fuzhan/internal/constants"
	"fuzhan/internal/logchannel"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"gopkg.in/natefinch/lumberjack.v2"
)

// LogConfig 日志配置（复制到 utils 避免循环依赖）
type LogConfig struct {
	Level         string `yaml:"level"`
	Directory     string `yaml:"directory"`
	MaxSize       int    `yaml:"max_size"`
	MaxBackups    int    `yaml:"max_backups"`
	MaxAge        int    `yaml:"max_age"`
	Compress      bool   `yaml:"compress"`
	SplitByLevel  bool   `yaml:"split_by_level"`
	AccessLog     bool   `yaml:"access_log"`
	EnableConsole bool   `yaml:"enable_console"`
}

// LogLevel 日志级别映射
var logLevelMap = map[string]zapcore.Level{
	"debug": zapcore.DebugLevel,
	"info":  zapcore.InfoLevel,
	"warn":  zapcore.WarnLevel,
	"error": zapcore.ErrorLevel,
	"fatal": zapcore.FatalLevel,
}

// LoggerManager 日志管理器
type LoggerManager struct {
	appLogger    *zap.Logger
	errorLogger  *zap.Logger
	accessLogger *zap.Logger
	// 以下为按调用渠道分离的访问日志（access_log 开启时生效）：
	// 便于分别跟踪 HTTP API / WebDAV / FTP / OpenAPI 的请求与操作，互不干扰。
	apiLogger     *zap.Logger
	webdavLogger  *zap.Logger
	ftpLogger     *zap.Logger
	openapiLogger *zap.Logger
	// MCP / CLI 客户端调用
	mcpLogger *zap.Logger
	cliLogger *zap.Logger
	// 认证类事件日志按事件类型分离（access_log 开启时生效）：
	// 登录事件写入 login.log，注册事件写入 register.log，便于分别审计与排查。
	loginLogger    *zap.Logger
	registerLogger *zap.Logger
	mu             sync.RWMutex
	config         LogConfig
	logWriters     []io.Closer // 需要关闭的日志写入器
}

// globalLogManager 全局日志管理器指针。用 atomic.Pointer 保证热重载/关闭时
// 与并发写日志之间不存在指针读取的数据竞争；globalLogMu 仅用于串行化初始化/关闭。
var (
	globalLogManager atomic.Pointer[LoggerManager]
	globalLogMu      sync.Mutex
)

// GetLogManager 获取全局日志管理器
func GetLogManager() *LoggerManager {
	return globalLogManager.Load()
}

// InitLogger 初始化日志系统
func InitLogger(cfg LogConfig) error {
	globalLogMu.Lock()
	defer globalLogMu.Unlock()
	manager := &LoggerManager{config: cfg}
	if err := manager.setup(); err != nil {
		return err
	}
	// 先切换新管理器，再关闭旧管理器，避免切换过程中日志写入被中断
	if old := globalLogManager.Swap(manager); old != nil {
		old.syncLoggers()
		old.close()
	}
	return nil
}

// ReinitLogger 重新初始化日志系统（热更新用）
func ReinitLogger(cfg LogConfig) error {
	globalLogMu.Lock()
	defer globalLogMu.Unlock()
	manager := &LoggerManager{config: cfg}
	if err := manager.setup(); err != nil {
		return err
	}
	// 先切换新管理器，再同步并关闭旧写入器，避免文件描述符泄漏
	if old := globalLogManager.Swap(manager); old != nil {
		old.syncLoggers()
		old.close()
	}
	return nil
}

// close 关闭所有日志写入器（释放文件描述符）
func (lm *LoggerManager) close() {
	for _, w := range lm.logWriters {
		w.Close()
	}
	lm.logWriters = nil
}

// CloseLogger 同步并关闭全局日志写入器，释放文件句柄。
// 进程退出或测试收尾时调用，避免文件句柄未释放。
func CloseLogger() {
	globalLogMu.Lock()
	defer globalLogMu.Unlock()
	if old := globalLogManager.Swap(nil); old != nil {
		old.syncLoggers()
		old.close()
	}
}

// syncLoggers 同步日志缓冲区
func (lm *LoggerManager) syncLoggers() {
	if lm.appLogger != nil {
		lm.appLogger.Sync()
	}
	if lm.errorLogger != nil {
		lm.errorLogger.Sync()
	}
	if lm.accessLogger != nil {
		lm.accessLogger.Sync()
	}
	if lm.apiLogger != nil {
		lm.apiLogger.Sync()
	}
	if lm.webdavLogger != nil {
		lm.webdavLogger.Sync()
	}
	if lm.ftpLogger != nil {
		lm.ftpLogger.Sync()
	}
	if lm.openapiLogger != nil {
		lm.openapiLogger.Sync()
	}
	if lm.mcpLogger != nil {
		lm.mcpLogger.Sync()
	}
	if lm.cliLogger != nil {
		lm.cliLogger.Sync()
	}
	if lm.loginLogger != nil {
		lm.loginLogger.Sync()
	}
	if lm.registerLogger != nil {
		lm.registerLogger.Sync()
	}
}

// setup 配置日志系统
func (lm *LoggerManager) setup() error {
	// 设置默认值
	if lm.config.Level == "" {
		lm.config.Level = "info"
	}
	if lm.config.Directory == "" {
		lm.config.Directory = "./logs"
	}
	if lm.config.MaxSize == 0 {
		lm.config.MaxSize = 10 // 10MB
	}
	if lm.config.MaxBackups == 0 {
		lm.config.MaxBackups = 30
	}
	if lm.config.MaxAge == 0 {
		lm.config.MaxAge = 30
	}

	// 创建日志目录
	if err := os.MkdirAll(lm.config.Directory, 0755); err != nil {
		return fmt.Errorf("创建日志目录失败: %w", err)
	}

	// 设置日志级别
	level := lm.getLevel(lm.config.Level)

	// 创建编码器配置
	encoderConfig := zapcore.EncoderConfig{
		TimeKey:        "timestamp",
		LevelKey:       "level",
		NameKey:        "logger",
		CallerKey:      "caller",
		FunctionKey:    zapcore.OmitKey,
		MessageKey:     "msg",
		StacktraceKey:  "stacktrace",
		LineEnding:     zapcore.DefaultLineEnding,
		EncodeLevel:    zapcore.CapitalLevelEncoder,
		EncodeTime:     zapcore.ISO8601TimeEncoder,
		EncodeDuration: zapcore.MillisDurationEncoder,
		EncodeCaller:   zapcore.ShortCallerEncoder,
	}

	// 始终使用 ConsoleEncoder（非结构化文本格式）
	encoder := zapcore.NewConsoleEncoder(encoderConfig)

	// 创建多级别日志写入器
	lm.mu.Lock()
	defer lm.mu.Unlock()

	// 应用日志（包含所有级别）
	appWriters := lm.createWriters("app.log", level)
	lm.appLogger = zap.New(
		zapcore.NewCore(encoder, appWriters, level),
		zap.AddCaller(),
		zap.AddCallerSkip(1),
		zap.AddStacktrace(zapcore.ErrorLevel),
	)

	// 错误日志（仅 error 和 fatal）
	if lm.config.SplitByLevel {
		errorWriters := lm.createWriters("error.log", zapcore.ErrorLevel)
		lm.errorLogger = zap.New(
			zapcore.NewCore(zapcore.NewJSONEncoder(encoderConfig), errorWriters, zapcore.ErrorLevel),
			zap.AddCaller(),
			zap.AddCallerSkip(1),
		)
	} else {
		lm.errorLogger = lm.appLogger
	}

	// 访问日志（文本格式）
	if lm.config.AccessLog {
		accessEncoderConfig := encoderConfig
		accessEncoderConfig.EncodeLevel = zapcore.CapitalLevelEncoder
		accessWriters := lm.createWriters("access.log", zapcore.InfoLevel)
		lm.accessLogger = zap.New(
			zapcore.NewCore(
				zapcore.NewConsoleEncoder(accessEncoderConfig),
				accessWriters,
				zapcore.InfoLevel,
			),
			zap.AddCaller(),
			zap.AddCallerSkip(1),
		)

		// 按调用渠道分离的访问日志：api.log / webdav.log / ftp.log / openapi.log。
		// 各自独立轮转，便于分别跟踪与统计分析。
		lm.apiLogger = lm.createChannelLogger("api.log", encoderConfig)
		lm.webdavLogger = lm.createChannelLogger("webdav.log", encoderConfig)
		lm.ftpLogger = lm.createChannelLogger("ftp.log", encoderConfig)
		lm.openapiLogger = lm.createChannelLogger("openapi.log", encoderConfig)
		lm.mcpLogger = lm.createChannelLogger("mcp.log", encoderConfig)
		lm.cliLogger = lm.createChannelLogger("cli.log", encoderConfig)

		// 认证事件日志按事件类型分离：login.log / register.log。
		// 登录与注册互不干扰，便于分别审计与排查。
		lm.loginLogger = lm.createChannelLogger("login.log", encoderConfig)
		lm.registerLogger = lm.createChannelLogger("register.log", encoderConfig)
	} else {
		lm.accessLogger = zap.NewNop()
		// 渠道日志未启用时置 nil，调用方回退到 appLogger，避免日志丢失
		lm.apiLogger = nil
		lm.webdavLogger = nil
		lm.ftpLogger = nil
		lm.openapiLogger = nil
		lm.mcpLogger = nil
		lm.cliLogger = nil
		lm.loginLogger = nil
		lm.registerLogger = nil
	}

	lm.appLogger.Info("日志系统初始化完成",
		zap.String("directory", lm.config.Directory),
		zap.String("level", lm.config.Level),
		zap.Int("max_size", lm.config.MaxSize),
		zap.Int("max_backups", lm.config.MaxBackups),
	)

	return nil
}

// createWriters 创建日志写入器（支持轮转）
func (lm *LoggerManager) createWriters(filename string, minLevel zapcore.Level) zapcore.WriteSyncer {
	// 文件写入器（支持轮转）
	fileWriter := &lumberjack.Logger{
		Filename:   filepath.Join(lm.config.Directory, filename),
		MaxSize:    lm.config.MaxSize,
		MaxBackups: lm.config.MaxBackups,
		MaxAge:     lm.config.MaxAge,
		Compress:   lm.config.Compress,
		LocalTime:  true,
	}
	lm.logWriters = append(lm.logWriters, fileWriter)

	// 根据配置决定是否同时输出到控制台
	if lm.config.EnableConsole {
		return zapcore.NewMultiWriteSyncer(
			zapcore.AddSync(fileWriter),
			zapcore.AddSync(os.Stdout),
		)
	}

	return zapcore.AddSync(fileWriter)
}

// createChannelLogger 创建渠道访问日志器（api/webdav/ftp），
// 采用无颜色的文本编码，独立轮转，最小级别固定为 debug（由日志级别过滤在写入端体现）。
func (lm *LoggerManager) createChannelLogger(filename string, cfg zapcore.EncoderConfig) *zap.Logger {
	channelCfg := cfg
	channelCfg.EncodeLevel = zapcore.CapitalLevelEncoder
	return zap.New(
		zapcore.NewCore(
			zapcore.NewConsoleEncoder(channelCfg),
			lm.createWriters(filename, zapcore.DebugLevel),
			zapcore.DebugLevel,
		),
		zap.AddCaller(),
		zap.AddCallerSkip(1),
	)
}

// getLevel 解析日志级别
func (lm *LoggerManager) getLevel(levelStr string) zapcore.Level {
	level := logLevelMap[strings.ToLower(levelStr)]
	if level == 0 {
		return zapcore.InfoLevel
	}
	return level
}

// getLevelFromString 外部调用的级别解析
func getLevelFromString(levelStr string) zapcore.Level {
	level := logLevelMap[strings.ToLower(levelStr)]
	if level == 0 {
		return zapcore.InfoLevel
	}
	return level
}

// AppLogger 获取应用日志器
func AppLogger() *zap.Logger {
	lm := globalLogManager.Load()
	if lm == nil {
		return zap.NewNop()
	}
	lm.mu.RLock()
	defer lm.mu.RUnlock()
	return lm.appLogger
}

// ErrorLogger 获取错误日志器
func ErrorLogger() *zap.Logger {
	lm := globalLogManager.Load()
	if lm == nil {
		return zap.NewNop()
	}
	lm.mu.RLock()
	defer lm.mu.RUnlock()
	return lm.errorLogger
}

// AccessLogger 获取访问日志器
func AccessLogger() *zap.Logger {
	lm := globalLogManager.Load()
	if lm == nil {
		return zap.NewNop()
	}
	lm.mu.RLock()
	defer lm.mu.RUnlock()
	return lm.accessLogger
}

// channelLoggerOf 取出指定渠道的日志器；未启用（access_log=false）时回退到 appLogger，
// 保证日志始终有落点，不会因渠道关闭而丢失。
func channelLoggerOf(pick func(*LoggerManager) *zap.Logger) *zap.Logger {
	lm := globalLogManager.Load()
	if lm == nil {
		return zap.NewNop()
	}
	lm.mu.RLock()
	l := pick(lm)
	lm.mu.RUnlock()
	if l == nil {
		return AppLogger()
	}
	return l
}

// APIAccessLogger 获取 API 访问日志器（api.log）。
// api.log 只承载未匹配的 /api/ 路径等兜底记录；Web 界面与 MCP/OpenAPI/CLI 请求
// 分别写入 access.log 与各自的渠道日志。
func APIAccessLogger() *zap.Logger {
	return channelLoggerOf(func(m *LoggerManager) *zap.Logger { return m.apiLogger })
}

// ActivityLogEnabled 判断 API 活动日志（请求数据/异常）是否真的会落盘。
// access_log 开启时活动日志固定以 info 级别写入渠道日志（web→access.log、mcp→mcp.log），必然写入；
// 未开启时回退到 appLogger（见 channelLoggerOf），仅当 info 级别可用时才需要采集。
// 调用方据此在“日志根本不会写入”时跳过请求体读取与脱敏等开销。
// 注意：这里只判断日志是否写入，不改变脱敏策略，避免 info 级别明文落盘。
func ActivityLogEnabled() bool {
	lm := globalLogManager.Load()
	if lm == nil {
		return false
	}
	lm.mu.RLock()
	defer lm.mu.RUnlock()
	if lm.apiLogger != nil {
		return true
	}
	if lm.appLogger == nil {
		return false
	}
	return lm.appLogger.Core().Enabled(zapcore.InfoLevel)
}

// WebDAVAccessLogger 获取 WebDAV 访问日志器（webdav.log）
func WebDAVAccessLogger() *zap.Logger {
	return channelLoggerOf(func(m *LoggerManager) *zap.Logger { return m.webdavLogger })
}

// FTPAccessLogger 获取 FTP 访问日志器（ftp.log）
func FTPAccessLogger() *zap.Logger {
	return channelLoggerOf(func(m *LoggerManager) *zap.Logger { return m.ftpLogger })
}

// OpenAPIAccessLogger 获取开放 API 访问日志器（openapi.log）
func OpenAPIAccessLogger() *zap.Logger {
	return channelLoggerOf(func(m *LoggerManager) *zap.Logger { return m.openapiLogger })
}

// MCPAccessLogger 获取 MCP 访问日志器（mcp.log）
func MCPAccessLogger() *zap.Logger {
	return channelLoggerOf(func(m *LoggerManager) *zap.Logger { return m.mcpLogger })
}

// CLIAccessLogger 获取 CLI 访问日志器（cli.log）
func CLIAccessLogger() *zap.Logger {
	return channelLoggerOf(func(m *LoggerManager) *zap.Logger { return m.cliLogger })
}

// LoginLogger 获取登录事件日志器（login.log）
func LoginLogger() *zap.Logger {
	return channelLoggerOf(func(m *LoggerManager) *zap.Logger { return m.loginLogger })
}

// RegisterLogger 获取注册事件日志器（register.log）
func RegisterLogger() *zap.Logger {
	return channelLoggerOf(func(m *LoggerManager) *zap.Logger { return m.registerLogger })
}

// IsWebDAVPath 判断请求路径是否属于 WebDAV 渠道。
// 兼容旧调用点的薄封装，判定逻辑统一由 logchannel.Resolve 提供。
func IsWebDAVPath(path string) bool {
	return logchannel.Resolve(path) == constants.ChannelWebDAV
}

// IsAPIPath 判断请求路径是否属于 HTTP API 渠道（WebDAV / 开放 API 除外）。
// 兼容旧调用点的薄封装：语义为「非 webdav 也非 openapi 的 API 或页面入口请求」，
// 因此 mcp、cli 渠道同样返回 true，调用方若有更细的渠道需求请直接使用 logchannel.Resolve。
func IsAPIPath(path string) bool {
	kind := logchannel.Resolve(path)
	return kind != "" && kind != constants.ChannelWebDAV && kind != constants.ChannelOpenAPI
}

// IsOpenAPIPath 判断请求路径是否属于开放 API 渠道。
// 兼容旧调用点的薄封装，判定逻辑统一由 logchannel.Resolve 提供。
func IsOpenAPIPath(path string) bool {
	return logchannel.Resolve(path) == constants.ChannelOpenAPI
}

// Debug 调试日志
func Debug(msg string, fields ...zap.Field) {
	if globalLogManager.Load() == nil {
		return // Debug 在未初始化时静默丢弃
	}
	AppLogger().Debug(msg, fields...)
}

// Info 信息日志
func Info(msg string, fields ...zap.Field) {
	if globalLogManager.Load() == nil {
		fmt.Fprintf(os.Stderr, "[INFO] %s\n", msg)
		return
	}
	AppLogger().Info(msg, fields...)
}

// Warn 警告日志
func Warn(msg string, fields ...zap.Field) {
	if globalLogManager.Load() == nil {
		fmt.Fprintf(os.Stderr, "[WARN] %s\n", msg)
		return
	}
	AppLogger().Warn(msg, fields...)
}

// Error 错误日志
func Error(msg string, fields ...zap.Field) {
	if globalLogManager.Load() == nil {
		fmt.Fprintf(os.Stderr, "[ERROR] %s\n", msg)
		return
	}
	AppLogger().Error(msg, fields...)
	ErrorLogger().Error(msg, fields...)
}

// Fatal 致命错误日志
// 当日志系统未初始化时，直接输出到 stderr 并退出，确保用户能看到错误信息
// Fatal 致命错误日志
// 当日志系统未初始化时，直接输出到 stderr 并退出，确保用户能看到错误信息
func Fatal(msg string, fields ...zap.Field) {
	if globalLogManager.Load() == nil {
		fmt.Fprintf(os.Stderr, "\n[FATAL] %s\n", msg)
		for _, f := range fields {
			// f.String 对 String 类型返回实际值，对 Error 类型返回空
			// 因此：String 非空则直接使用，否则用 %+v 兜底（error 在 Interface 中）
			val := f.String
			if val == "" {
				// 从 %+v 格式 {Key:key Type:nn Integer:0 String: Interface:msg} 提取信息
				// 对于 Error 类型，错误信息在 Interface 字段
				raw := fmt.Sprintf("%+v", f)
				// 尝试提取 Interface 部分
				if idx := strings.LastIndex(raw, "Interface:"); idx >= 0 {
					val = raw[idx+len("Interface:"):]
					val = strings.TrimRight(val, "}")
				} else {
					val = raw
				}
			}
			fmt.Fprintf(os.Stderr, "  %s: %s\n", f.Key, val)
		}
		fmt.Fprintln(os.Stderr)
		os.Exit(1)
	}
	AppLogger().Fatal(msg, fields...)
}

// Access 访问日志
func Access(msg string, fields ...zap.Field) {
	AccessLogger().Info(msg, fields...)
}

// APIAccess API 访问日志（写入 api.log，仅用于未匹配 /api/ 路径的兜底记录）
func APIAccess(msg string, fields ...zap.Field) {
	APIAccessLogger().Info(msg, fields...)
}

// APIDebug API 调试日志（写入 api.log）
func APIDebug(msg string, fields ...zap.Field) {
	APIAccessLogger().Debug(msg, fields...)
}

// APIWarn API 警告日志（写入 api.log）
func APIWarn(msg string, fields ...zap.Field) {
	APIAccessLogger().Warn(msg, fields...)
}

// APIError API 错误日志（写入 api.log，并同步写入 error.log）
func APIError(msg string, fields ...zap.Field) {
	APIAccessLogger().Error(msg, fields...)
	ErrorLogger().Error(msg, fields...)
}

// WebDAVAccess WebDAV 访问日志（写入 webdav.log）
func WebDAVAccess(msg string, fields ...zap.Field) {
	WebDAVAccessLogger().Info(msg, fields...)
}

// WebDAVDebug WebDAV 调试日志（写入 webdav.log）
func WebDAVDebug(msg string, fields ...zap.Field) {
	WebDAVAccessLogger().Debug(msg, fields...)
}

// WebDAVWarn WebDAV 警告日志（写入 webdav.log）
func WebDAVWarn(msg string, fields ...zap.Field) {
	WebDAVAccessLogger().Warn(msg, fields...)
}

// WebDAVError WebDAV 错误日志（写入 webdav.log，并同步写入 error.log）
func WebDAVError(msg string, fields ...zap.Field) {
	WebDAVAccessLogger().Error(msg, fields...)
	ErrorLogger().Error(msg, fields...)
}

// FTPAccess FTP 访问/操作日志（写入 ftp.log）
func FTPAccess(msg string, fields ...zap.Field) {
	FTPAccessLogger().Info(msg, fields...)
}

// FTPDebug FTP 调试日志（写入 ftp.log）
func FTPDebug(msg string, fields ...zap.Field) {
	FTPAccessLogger().Debug(msg, fields...)
}

// FTPWarn FTP 警告日志（写入 ftp.log）
func FTPWarn(msg string, fields ...zap.Field) {
	FTPAccessLogger().Warn(msg, fields...)
}

// FTPError FTP 错误日志（写入 ftp.log，并同步写入 error.log）
func FTPError(msg string, fields ...zap.Field) {
	FTPAccessLogger().Error(msg, fields...)
	ErrorLogger().Error(msg, fields...)
}

// OpenAPIAccess 开放 API 访问日志（写入 openapi.log）
func OpenAPIAccess(msg string, fields ...zap.Field) {
	OpenAPIAccessLogger().Info(msg, fields...)
}

// OpenAPIDebug 开放 API 调试日志（写入 openapi.log）
func OpenAPIDebug(msg string, fields ...zap.Field) {
	OpenAPIAccessLogger().Debug(msg, fields...)
}

// MCPAccess 记录 MCP 客户端访问日志（写入 mcp.log）。
func MCPAccess(msg string, fields ...zap.Field) {
	MCPAccessLogger().Info(msg, fields...)
}

// CLIAccess 记录 CLI 客户端访问日志（写入 cli.log）。
func CLIAccess(msg string, fields ...zap.Field) {
	CLIAccessLogger().Info(msg, fields...)
}

// OpenAPIWarn 开放 API 警告日志（写入 openapi.log）
func OpenAPIWarn(msg string, fields ...zap.Field) {
	OpenAPIAccessLogger().Warn(msg, fields...)
}

// OpenAPIError 开放 API 错误日志（写入 openapi.log，并同步写入 error.log）
func OpenAPIError(msg string, fields ...zap.Field) {
	OpenAPIAccessLogger().Error(msg, fields...)
	ErrorLogger().Error(msg, fields...)
}

// Login 登录事件日志（写入 login.log）
func Login(msg string, fields ...zap.Field) {
	LoginLogger().Info(msg, fields...)
}

// Register 注册事件日志（写入 register.log）
func Register(msg string, fields ...zap.Field) {
	RegisterLogger().Info(msg, fields...)
}

// Sync 同步日志缓冲区
func Sync() {
	lm := globalLogManager.Load()
	if lm == nil {
		return
	}
	lm.mu.RLock()
	defer lm.mu.RUnlock()
	if lm.appLogger != nil {
		lm.appLogger.Sync()
	}
	if lm.errorLogger != nil {
		lm.errorLogger.Sync()
	}
	if lm.accessLogger != nil {
		lm.accessLogger.Sync()
	}
	if lm.apiLogger != nil {
		lm.apiLogger.Sync()
	}
	if lm.webdavLogger != nil {
		lm.webdavLogger.Sync()
	}
	if lm.ftpLogger != nil {
		lm.ftpLogger.Sync()
	}
	if lm.openapiLogger != nil {
		lm.openapiLogger.Sync()
	}
	if lm.mcpLogger != nil {
		lm.mcpLogger.Sync()
	}
	if lm.cliLogger != nil {
		lm.cliLogger.Sync()
	}
	if lm.loginLogger != nil {
		lm.loginLogger.Sync()
	}
	if lm.registerLogger != nil {
		lm.registerLogger.Sync()
	}
}

// WithContext 创建带有上下文的日志器
func WithContext(fields ...zap.Field) *zap.Logger {
	return AppLogger().With(fields...)
}

// WithRequestID 创建带有请求ID的日志器
func WithRequestID(requestID string) *zap.Logger {
	return AppLogger().With(zap.String("request_id", requestID))
}

// WithUser 创建带有用户信息的日志器
func WithUser(userID string) *zap.Logger {
	return AppLogger().With(zap.String("user_id", userID))
}

// WithFields 创建带有多个字段的日志器
func WithFields(fields map[string]interface{}) *zap.Logger {
	zapFields := make([]zap.Field, 0, len(fields))
	for k, v := range fields {
		zapFields = append(zapFields, zap.Any(k, v))
	}
	return AppLogger().With(zapFields...)
}

// String 快捷方法：创建字符串字段
func String(key, val string) zap.Field {
	return zap.String(key, val)
}

// Int 快捷方法：创建整数字段
func Int(key string, val int) zap.Field {
	return zap.Int(key, val)
}

// Int64 快捷方法：创建64位整数字段
func Int64(key string, val int64) zap.Field {
	return zap.Int64(key, val)
}

// Bool 快捷方法：创建布尔字段
func Bool(key string, val bool) zap.Field {
	return zap.Bool(key, val)
}

// Any 快捷方法：创建任意类型字段
func Any(key string, val interface{}) zap.Field {
	return zap.Any(key, val)
}

// Err 快捷方法：创建错误字段
func Err(err error) zap.Field {
	return zap.Error(err)
}

// Duration 快捷方法：创建时间间隔字段
func Duration(key string, val time.Duration) zap.Field {
	return zap.Duration(key, val)
}

// Strings 快捷方法：创建字符串数组字段
func Strings(key string, val []string) zap.Field {
	return zap.Strings(key, val)
}

// Object 快捷方法：创建对象字段（使用JSON编码）
func Object(key string, val interface{}) zap.Field {
	return zap.Reflect(key, val)
}

// Stringer 快捷方法：创建 Stringer 字段
func Stringer(key string, val fmt.Stringer) zap.Field {
	return zap.Stringer(key, val)
}

// Skip 跳过字段
func Skip() zap.Field {
	return zap.Skip()
}

// 兼容旧代码的日志函数
func init() {
	// 设置 zap 为开发模式（更易读的输出）
	zap.ReplaceGlobals(zap.NewNop())
}

// LegacyLogWriter 旧代码兼容的日志写入器
type LegacyLogWriter struct {
	level zapcore.Level
}

func (w *LegacyLogWriter) Write(p []byte) (n int, err error) {
	msg := string(p)
	msg = strings.TrimSpace(msg)
	if msg == "" {
		return len(p), nil
	}

	switch w.level {
	case zapcore.DebugLevel:
		AppLogger().Debug(msg)
	case zapcore.InfoLevel:
		AppLogger().Info(msg)
	case zapcore.WarnLevel:
		AppLogger().Warn(msg)
	case zapcore.ErrorLevel:
		AppLogger().Error(msg)
	default:
		AppLogger().Info(msg)
	}
	return len(p), nil
}

// GetLogWriter 获取指定级别的日志写入器（用于兼容旧代码）
func GetLogWriter(level zapcore.Level) io.Writer {
	return &LegacyLogWriter{level: level}
}
