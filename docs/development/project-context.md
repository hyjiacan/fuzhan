# 浮栈（Fuzhan）项目上下文

> 目的：让新会话无需从零分析代码库即可获得准确的项目全貌。
> **维护规则：新增/修改路由、worker、数据模型、配置项、前端路由、构建产物路径时，必须同步更新本文件。**
> 最后核对：2026-11-08（基于当前工作区代码）。

---

## 1. 项目是什么

轻量级文件共享 / 存储工具，单二进制交付：Go 后端内嵌前端静态资源，启动后浏览器访问即可使用。

| 项 | 值 |
|---|---|
| 产品名 | 浮栈 / Fuzhan（仓库名 lightshare） |
| 形态 | monorepo：`server/`（Go）+ `ui/`（Vue 3） |
| Go module | `fuzhan`（`server/go.mod`，`go 1.26.0`） |
| 架构 | Handler → Service → Repository/Model 分层，路由层按作用域拆分文件 |
| 交付 | `build.ps1`：前端产物直接输出到 `server/web`，Go 用 `embed` 打包成单文件（windows/amd64、linux/amd64） |

核心能力：多根目录公开共享、临时分享（按 IP 配额/过期/下载后删除）、私有存储（按用户配额）、分片上传与断点续传、URL 下载队列、Bluge 全文检索 + 文件名联想/纠错、FTP/FTPS、WebDAV、Open API（API Key + RBAC scope）、管理后台（用户/索引/日志/资源/安全事件/行为分析/Webhook）。

---

## 2. 顶层目录

```
lightshare/
├── build.ps1 / build.sh        构建入口
├── README.md / CHANGELOG.md / PLAN.md
├── docs/                       需求、设计、用户、开发文档（见 docs/index.md）
├── docs/design/proposals/      专项设计记录（安全事件覆盖、Webhook 多端点等）
├── server/                     Go 后端
│   ├── main.go                 进程入口与 CLI 参数
│   ├── bootstrap.go            启动阶段 1~4：配置 → DB → 服务/Handler → runCtx
│   ├── runctx.go               runCtx 依赖汇总 + 路由辅助（白名单、UA 判断）
│   ├── server.go               run() 主循环：worker 生命周期、热重启、优雅关闭
│   ├── router.go               newRouter()：FTP Handler + Gin Engine + 中间件 + 分组
│   ├── routes_web.go           所有非管理后台接口（含 web 分组）
│   ├── routes_admin.go         管理后台接口
│   ├── routes_top.go           顶层路由：/cli /download /lite /api/v1/open + WebDAV
│   ├── workers.go              后台 worker（cron / 扫描 / 清理 / 一致性 / 检索对齐）
│   ├── assets.go               go:embed 前端与 scalar 资源
│   ├── fuzhan.sample.yaml      配置模板（带注释，字段语义以此为准）
│   ├── fuzhan.yaml             实际运行配置
│   ├── web/                    前端构建产物（Vite outDir）
│   ├── scalar/                 OpenAPI 文档页独立构建产物（scalar.html + assets）
│   └── internal/               按领域拆分的实现包（见 §5）
└── ui/                         Vue 3 前端
    ├── vite.config.js          构建到 ../server/web，dev 端口 3000 + 代理
    ├── scalar.vite.config.js   scalar 独立构建
    ├── playwright*.config.js   e2e 配置
    ├── index.html / scalar.html
    └── src/
```

---

## 3. 启动链路

### 3.1 进程入口（`server/main.go`）

参数：

- `-c <path>`：指定配置文件
- `-create-admin username:password`：完成基础设施初始化后创建/更新管理员并退出
- `-extract-web`：把内嵌 `web`、`scalar` 资源释放到可执行文件所在目录
- `-install` / `-uninstall` / `-status` / `-name` / `-user`：注册为系统服务

正常路径：`gin.SetMode(ReleaseMode)` → `runServer(configPath)`（`bootstrap.go` 末尾）。

### 3.2 `bootstrap(configPath, createAdmin)`（`bootstrap.go:48`）

1. **阶段1 配置加载**：`appconfig.DoInitWithConfig(webAssets, configPath)`（创建/读取配置、展开 `${work_dir}`、建 data 目录、初始化日志）。
   随后**提前占用 HTTP 端口**（`early_http.go` 的 `startEarlyHTTPServer`）：初始化期间所有请求返回 503 + `Retry-After: 5`，主循环首轮把 handler 切换为正式路由后由该轮 http worker 负责优雅关闭（`Shutdown` 先取消 `BaseContext` 再等 10s）；监听失败（端口被占用）直接 `Fatal`。
2. **阶段2 数据库**：`appconfig.InitDB(&cfg.Database)` → `SetDB`；初始化 JWT 密钥（`jwt.SetJWTSecretGetter` 每次从 `GlobalConfig` 读；未配置则生成并持久化）；设置安全配置 getter。
3. **AutoMigrate**（`bootstrap.go:85`，模型清单见 §6）+ 索引保障：`EnsureFileRecordIndexes`、`EnsureOperationRecordIndexes`、`CleanupOperationRecordIndexes`、`EnsureSecurityEventIndexes`、`EnsureApiKeyCallLogIndexes`。
4. **历史数据回填（幂等）**：`DedupePublicFileRecords`（收敛同一路径的重复索引记录）、`BackfillPublicDownloadCounts`、`BackfillFileRecordIDs`、`BackfillOperationRecordSource`、`BackfillDownloadSignature`、`BackfillDownloadCounted`（有补齐时再 `RecountAllPublicDownloadCounts`）。
5. `utils.InitMetrics()`；`createAdmin` 非空则创建管理员后返回。
6. **阶段3 服务初始化**：`buildPublicStorages`（rootName → `storage.Storage`，本地后端可不注入）→ 按顺序构造 service / handler（列表见 §5.2）。
7. **阶段4**：汇总为 `*runCtx` 返回，进入 `rt.run()`。

### 3.3 主循环 `(*runCtx).run()`（`server.go:28`）

- 注册配置保存钩子：内联处理 JWT 密钥热更新与日志 `ReinitLogger`，再向 `configCh` 发信号（触发 worker 热重启）。
- 每轮迭代：`rt.newRouter()` 重建 Gin Engine 与 FTP Handler → 解析监听地址（`appconfig.LocalhostWhenSetup`：未初始化时强制只监听 127.0.0.1）→ 启动 worker：

| worker 名 | 函数 | 说明 |
|---|---|---|
| http | 内联 | 首轮直接接管 `rt.earlyHTTP`（bootstrap 提前监听的端口）并切换为正式路由；后续轮次 `http.Server` 重新监听。两条路径都把请求上下文挂到 worker 取消链（`BaseContext`），关闭时在途请求（SSE 长连接）随 `cancel()` 主动返回，再按 `httpShutdownTimeout`（10s）优雅关闭，超时强制 `Close()` |
| https | 内联 | 仅 `server.https.enabled=true` 时启动：复用同一 Gin Engine，`loadHTTPSCertificate` 加载证书（未配 `server.tls.*` 时回退 `<work_dir>/certs/server.pem` + `server.key`），显式 `net.Listen` 后 `ServeTLS`（证书已在内存，传空路径），`MinVersion=TLS1.2`；证书缺失/端口占用只影响 HTTPS，降级为仅 HTTP 并告警 |
| ftp | `runFTPWorker` | FTP/FTPS |
| cleanup | `runCleanupWorker` | 启动即跑一次 + cron |
| index-scan | `runIndexScanWorker` | 延迟后按 scope（public/temp）检查并触发初始扫描；私有元数据由 DB 维护不扫描 |
| scan-timer | `runScanTimerWorker` | 等初始扫描结束 → 定时扫描 + 文件监听 + 注册热更新钩子 |
| consistency-check | `runConsistencyCheckWorker` | 等初始扫描结束 → cron 一致性校验（结束后兜底收敛重复索引记录） |
| search-reconcile | `runSearchReconcileWorker` | 等初始扫描结束 → cron 检索索引对齐 |
| resource-monitor | `resourceCollector.Run` | 资源采样 |
| storage-alert | `storageAlertService.Run` | 非 nil 才启动 |
| db-log-cleanup | `runDBCleanupWorker` | `logs.auto_cleanup_enabled` 开启时启动即清理一次 + 按 `logs.cleanup_cron_expression` 周期清理（配置保存后自动重算周期，热生效） |

- 收到 SIGINT/SIGTERM：取消 worker（`cancel()` 同时取消索引服务生命周期上下文，中断在途全量扫描/哈希计算）→ 等待（上限 30s，超时打印 goroutine 堆栈）→ 停 Watcher → 关检索索引 writer → 停 URL 上传调度器（取消在途下载，任务保留 `downloading` 待下次启动续传）→ 依次排空 `StopRecordWriter` / `StopDDoSDetector` / `StopWriter` / `StopApiKeyAuditWriter` / `StopDownloadCountRecorder` / `webhook.Stop()`。各写入器排空均有 10s 超时兜底（`utils.WaitGroupTimeout`），超时告警后放弃等待。第二次信号直接 `os.Exit(1)`。
- Webhook 端点 worker 不在 `WorkerManager` 中：`webhook.Init` + `Start` 后常驻，每个端点一个 goroutine + 有界队列（默认 256）；配置保存钩子调用 `webhook.Sync` 增删端点 worker。`webhook.Stop()` 停止接收新事件，等待各端点队列排空（上限 10s），超时把剩余事件落盘到 `work_dir/webhook/spill/<url 哈希>.jsonl` 后关闭文件；队列满时同样落盘，由该端点 worker 在空闲/启动时按顺序回灌（认领文件后再投递，避免重复）。
- 收到配置变更：停全部 worker → `hotSwapDB()`（driver/DSN 变更才切换并 AutoMigrate 子集）→ `continue` 重建路由与 worker。

---

## 4. 配置体系

### 4.1 文件与路径约定

- 文件名常量：`appconfig.ConfigFileName = "fuzhan.yaml"`（`internal/appconfig/loader.go`）。
- 查找顺序：启动目录 → 二进制所在目录（缺失时自动生成默认配置并内嵌 `fuzhan.sample.yaml` 模板）。
- `work_dir`：留空 = 配置文件所在目录；支持相对/绝对路径；其它路径字段可用 `${work_dir}` 占位符（`ExpandWorkDirPath`）。
- SQLite 默认：`<work_dir>/data/fuzhan.db`；`GetDataDir()` = `filepath.Join(WorkDir, "data")`；日志目录 `<work_dir>/logs`。
- TLS 证书：设置页/初始化页上传后固定落盘为 `<work_dir>/certs/server.pem` 与 `server.key`（`internal/admin`、`internal/lite`）；HTTPS 监听在未显式配置 `server.tls.cert_file/key_file` 时自动回退该默认位置（上传即可用），而 FTPS（`internal/ftp`）仍要求显式填写 `server.tls.*`。
- `database.driver`：空/`sqlite`、`mysql`、`postgres`。**MariaDB 也填 `mysql`**（10.2+，10.5 已验证）——GORM 的 `Dialector.Name()` 对 MariaDB 返回 `mysql`，方言分支无需区分；MariaDB 同样不支持部分索引。注意 MariaDB 默认 `sql_mode` 不含 `ONLY_FULL_GROUP_BY`，比 MySQL 5.7/8.0 宽松。
- 启动时 `appconfig.InitDB` 会输出一条「数据库连接成功」日志，含版本、发行版注释、字符集/排序规则、`sql_mode`、隔离级别、连接池实况等（`collectDBRuntimeInfo`），排障时据此确认实际连接的引擎与版本。
- 日志默认：level=info、MaxSize=10MB、MaxBackups=30、MaxAge=30（`loader.go` `InitLogging`）。访问日志按渠道分文件：`access.log`（web 渠道：页面入口 + `/api/` 界面 API）、`api.log`（未匹配 `/api/` 路径的兜底记录）、`webdav.log`、`openapi.log`、`mcp.log`、`cli.log`、`ftp.log`、`login.log`、`register.log`，渠道判定统一在 `internal/logchannel`。
- 配置保存后执行 `RunOnSaveHooks`（热生效）；`AddOnSaveHook` 在 `server.go` 与 `runScanTimerWorker` 中注册。
- **加载链路陷阱**：`config_load.go` 的 `readConfig()` 先用临时匿名 struct 反序列化（仅为把配额字符串转成数字），再逐节赋值给 `GlobalConfig`。临时 struct 必须包含 `Config` 的全部顶层节（`work_dir/app/server/account/database/ddos/security/auth/storage/upload/download/preview/mime_table/log/open_api/mcp/index/resource/webhook/message/logs`），漏一个就会导致该节重启后整体失效；新增顶层节时必须同时改 `Config`、`fuzhan.sample.yaml` 与 `readConfig()` 的临时 struct（回归测试见 `internal/appconfig/config_load_test.go`）。

### 4.2 `Config` 结构（`internal/appconfig/config.go`，约 474 行）

```
work_dir, app, account, server, database, storage, upload, download,
ddos, preview, mime_table, log, security, auth, open_api, mcp, index, resource, webhook, message, logs
```

常用子项（`fuzhan.sample.yaml` 为准）：

- `app`：`name`、`initialized`（false 时走 setup 向导且仅监听本机）、`logo`、`favicon`（自定义品牌图的文件名，存于 `<work_dir>/data/branding/`，空=内置默认图；格式/体积/尺寸限制见 `server/internal/branding`）
- `server`：`host`、`jwt_secret`、`http{enabled,port(8888)}`、`https{enabled,port(8443)}`、`ftp{enabled,port(21),passive_port_start/end}`、`ftps{enabled,port(990)}`、`tls{cert_file,key_file}`
  - **HTTPS 监听**：`server.https.enabled=true` 且证书可用时，`server.go` 额外启动 `https` worker（`ServeTLS`，默认 8443，`MinVersion=TLS1.2`），与 HTTP 共用同一 Gin Engine。证书来源优先 `server.tls.cert_file/key_file`，未配置时回退设置页/初始化页上传落盘的 `<work_dir>/certs/server.pem` + `server.key`（`loadHTTPSCertificate`）。证书缺失或加载失败只跳过 HTTPS 并告警，不影响 HTTP；配置保存热重启后自动生效（无需重启进程）。`server.tls` 同时被 FTPS 消费（`internal/ftp/handler.go`）。
- `storage.public.root_dirs[]`：`path`、`quota`、`allow_upload`、`allow_overwrite`（任意用户可覆盖该目录文件）、`allow_rename` / `allow_move` / `allow_delete`（分别允许任意用户重命名、移动、删除该目录文件）；默认 false，即沿用全局安全限制，对 Web/FTP/WebDAV/OpenAPI 全部入口生效
  - **根目录名 = 路径最后一段**，全局唯一且不得为系统保留名 `private`、`temp`（与私有存储/临时文件共用 `RootNames` 与 `root_name` 字段，重名会造成统计混叠与目录级权限配置误命中）。保存配置时由 `validateRootDirNames` 直接返回 400；启动加载时命中保留名会 Warn 并跳过该目录（不 Fatal）。
- `storage.private`：`enabled`、`path`、`quota{global,per_user}`
- `storage.temp`：`enabled`、`path`、`quota{global,per_ip}`、`default_expire_days`、`delete_on_download`（「下载后自动延期」是单文件开关，随上传会话的 `extend_on_download` 传入，无全局配置项）
- `storage.allowed_extensions[]`
- `upload`：`chunk_size`(10M)、`max_file_size`(16G)、`url_upload{enabled,allowed_ip_ranges,insecure_skip_verify,max_concurrent,max_retries,max_size}`、`rate_limit{window_minutes,max_requests}`
- `download.rate_limit`：`window_minutes`、`max_requests`、`lock_after`、`lock_minutes`
- `ddos`：`enabled`、`window_seconds`、`max_requests`（未登录阈值）、`auth_max_requests`（已登录阈值，<=0 沿用 `max_requests`）、`cooldown_minutes`；已在设置页「访问控制 -> DDoS 高频防护」支持界面配置，保存后经 `AddOnSaveHook(security.SyncDDoSDetector)` 热启停、参数即时读取生效
- `index`：`scan_start_delay_seconds`=10、`scan_cron_expression`="0 1 * * *"、`search_reconcile_cron_expression`="0 5 * * *"、`cleanup_cron_expression`="0 * * * *"、`consistency_check_cron_expression`="0 3 * * *"、`segmenter`（`zh_s` 默认仅简体 / `zh` 简+繁 / `off` 完全不加载 gse 词典与检索索引，省约 130MB 堆内存；`off` 时主搜索退回数据库 `LIKE`（文件名+备注）全量匹配，开启时文件名为 Bluge 片段召回、备注仍走 `LIKE` 两路合并，建议/纠错/相关词不可用；需重启生效，重启自动重建索引）、`hash_workers`=4（哈希计算并发数；≤0 按 4，上限 64；每批任务重新读取，热保存后下一批生效）
- `resource`：`enabled`、`sampling_interval`=5、`collect_interval`=60、`retention_days`=7
- `security`：`trust_proxy`、`allowed_origins`
- `auth`：`ldap{...}` 与 `oauth2{enabled,provider_id,provider_name,...}` **二选一**（同时启用会被保存/启动校验拒绝）；OAuth2 启用时 `provider_id` 必填，绑定记录使用 `oauth2:<provider_id>` 作为 provider key，LDAP 固定使用 `ldap`；`identity_conflict_mode`（`admin` / `self_service`，空值默认 `self_service`）决定 OAuth2 同名冲突时由管理员处置还是引导用户自助确认（输入本地密码绑定 / 创建独立账号）
- `account`：含 `require_login`（强制登录，驱动 LoginGate）、`username_policy`（用户名长度 `min_length`/`max_length` 与可用字符 `charset`：`alnum` 仅字母数字 / `alnum_cjk` 字母数字汉字，默认 `alnum_cjk`；任何取值都不允许特殊符号与空白）、`password_policy`（密码长度与 `require_uppercase`/`require_lowercase`/`require_digit`/`require_special`/`forbid_username`）。两项策略由 `internal/appconfig/password_policy.go` 统一实现（`ValidateUsername`/`ValidatePassword`/`Hint`），注册、修改密码、管理员创建用户/重置密码/转本地、初始化管理员、lite 注册与 `-create-admin` 全部按策略校验；`/api/v1/web/options` 与 `/config` 下发策略及后端生成的 `hint` 文案，供所有设密入口展示提示。登录不校验密码策略（兼容既有弱密码账号）。
- `open_api`：`enabled`、`ip_access_mode`、`ip_whitelist`、`ip_blacklist`、`domain_whitelist`、`rate_limit_enabled`、`requests_per_minute`、`burst_size`、`auth_mode`（`none` / `api_key`）
- `mcp`：仅 `enabled`。MCP（`/api/v1/mcp`）拥有独立功能开关，但**身份与授权完全复用 `open_api`**（`auth_mode`、IP 访问控制、频率限制、API Key scope 与路径授权），不单独维护第二套鉴权配置
- `message`：`dedup_window_minutes`（同类消息聚合去重窗口，默认 5）、`retention_days`（消息保留天数，默认 90，每日 04:00 清理）。需在 `config_load.go` 的匿名 struct 与 `GlobalConfig` 赋值处同时登记，否则静默失效
- `logs`：`auto_cleanup_enabled`（数据库日志自动清理开关，默认 false）、`cleanup_cron_expression`（清理周期，默认 `0 5 * * *`）、`retention_days`（保留天数，默认 90）。清理对象为 `login_logs`、`security_events`、`lite_fallback_events`、`referrer_visits`，由 `runDBCleanupWorker` 分批删除 `created_at` 早于保留期的记录；同样需在 `config_load.go` 匿名 struct 与赋值处登记
- 大小字段支持 `B/K/M/G/T`（含 `KB/MB/GB/TB`），无单位=字节；`ParseQuotaString` 解析。

---

## 5. 后端分层与包职责

### 5.1 `server/internal` 包清单

```
access, accessguard, admin, appconfig, appconfig/api, auth,
behavioranalytics, captcha, cli, constants, downloadticket, file, filedir,
ftp, githubReleaseGetter, health, index, lite, logchannel, mailer, mcp, message, middleware, models,
monitor, online, openapi, repositories, resource, resources,
response, search, security, services, setup, storage, telemetry, temp, uploadutil,
user, utils, webdav, webhook
```

关键约定：

- `appconfig`：配置结构、加载/校验/写入/热保存钩子、DB 初始化（`database.go`）。
- `middleware`：`auth.go`（AuthRequired/AuthOptional/RequireAdmin/LoginGate）、`cookie_auth.go`、`token_refresh.go`、`monitoring.go`、`audit.go`、`api_activity.go`、`response_wrapper.go`、`static_assets.go`、`download_guard.go`、`upload_guard.go`、`telemetry_guard.go`、`web_action.go`。
- `logchannel`：按请求路径解析调用渠道（web/cli/mcp/openapi/webdav）与未匹配路由，供访问日志、在线 IP、错误分流共用。
- `models`：GORM 模型（§6）。
- `index`：索引表扫描/写入/一致性/依赖/哈希 worker/写入门控/文件监听（`scanner*.go`、`walker.go`、`syncer.go`、`hashworker.go`、`write_gate.go`、`file_gate.go`、`watch.go`、`watcher.go`、`consistency.go`、`scan_timer.go`、`records_service.go`、`scan_facade.go`、`service.go`、`handler.go`、`dependency*.go`、`upload_target.go`）。
- `search`：Bluge 全文检索 + 文件名联想/纠错（`SearchIndex`、`ReconcileIndex`、`Handler`）。
- `services`：业务服务（§5.2 关键文件：`upload_service/session/storage/finalizer`、`download_*`、`session_*`、`record_writer`、`task_service`、`temp_file_service`、`file_service`、`search_service`、`admin_service`、`auth_service`、`monitor_service`、`storage_alert_service`、`user_cleanup`、`disk_space_*`、`prealloc_*`、`builder.go`）。
- `storage`：`storage.go`（接口）+ `local.go` / `s3.go` / `oss.go` / `webdav.go` + `factory.go`。
- `file`：公开文件浏览/下载/预览/分片上传/私有存储/最近列表等 handler。
- `temp`：临时分享 handler。`webdav`、`ftp`：协议入口。`openapi`：Open API handler + 限流/scope/IP 控制。`mcp`：MCP streamable-HTTP handler（已禁用流式）与 25 个工具定义（`mcp.go`，依赖 `github.com/mark3labs/mcp-go` v1.6.0）。
- `repositories`：审计/操作记录存储接口。`response`：统一响应体。

### 5.2 服务装配（`bootstrap.go` 阶段3，按顺序）

`buildPublicStorages` → `indexService` / `fileService` / `downloadService` / `searchService` / `authService`（含 `LDAPService`、`OAuth2Service`）→ handler 批量构造（`file.NewBaseHandler`、`FileHandlers`、`DownloadHandlers`、`SearchHandlers`、`cli`、`lite`、`auth`、`health`、`setup`、`config api`）→ `services.NewUploadSessionService(...).WithPublicStorages(...)`、`NewTaskService` → `file.NewUploadSessionHandler` → `file.NewURLDownloadDispatcher`（`upload.url_upload.max_concurrent`）→ `PrivateUploadHandler`、`PrivateStorageHandlers`、`adminService`、`behaviorAnalyticsService`、`message`、`security`、`TaskHandler`、`LogHandler`（管理员 URL 任务复用 `file.UploadSessionHandler` 的 `Admin*` 方法，不再有独立 handler） → `search.NewHandler(idxSearch)`、`lite`、`TempFileService`、`temp.Handler` → `index.Handler`、`DependencyService/Handler` → `ApiKeyService/Handler`、`RBACService` → `openapi.Handler`（OpenAPI 文档 + 统计）→ `RecentHandler`、`user.Handler`、`MonitorService/Handler`、`StorageAlertService`（内部经 `message.PublishDefault` 投递）、`behavioranalytics.Handler`、`resource.Handler`、`file.PreviewHandler`。

### 5.3 `runCtx`（`runctx.go:39`）

集中持有：`db`、`cfg`、`validator`、`recordRepo`、`indexService`、`fileService`、`downloadService`、`searchService`、`authService`、`taskService`；全部 handler（file/cli/lite/config/auth/health/setup/upload/private/admin/security/message/temp/index/dep/apiKey/openapi/suggest/recent/user/monitor/storageAlert/resource/preview/behaviorAnalytics）；`authMiddleware`、`rbacService`；Open API 的 cfg/limiter/IP 控制/统计；`storageAlertService`、`messageService`、`idxSearch`、`resourceCollector`、`ldapService`、`publicStorages map[string]storage.Storage`。

同文件辅助函数：`isCLIRequest`（UA 前缀 curl/wget）、`isLegacyBrowser`（IE/Trident、EdgeHTML、Android 4.x、极旧 UC/QQ 内核）、`cliScriptWhitelist`、`loginGateWhiteList`、`redirectLegacyToLite`、`webdavRecordingRepo`。

---

## 6. 数据模型（`server/internal/models`）

文件：`api_key`、`api_key_call`、`file_dependency`、`file_record`、`file`、`identity_conflict`、`lite_fallback`、`login_log`、`message`、`referrer_visit`、`resource_metric`、`scan_record`、`security_event`、`task_record`、`temp_file`、`upload`、`url_download_task`、`user`。

**AutoMigrate 清单**（`bootstrap.go:85`，改模型时同步此处）：

```
UploadSession, UploadedChunk, OperationRecord, User, TempFile, URLDownloadTask,
FileRecordPublic, FileRecordTemp, FileRecordPrivate, FileDependency, ApiKey,
OAuthClient, AuthRecord, ScanRecord, TaskRecord, ResourceMetric, SecurityEvent,
LoginLog, Message, IdentityConflict, ApiKeyCallLog, LiteFallbackEvent, ReferrerVisit, AppMeta
```

### 6.0 消息中心（`message.go`，表 `messages`）

统一收纳系统类与用户侧消息，`audience` 决定可见范围：

| 字段 | 说明 |
|---|---|
| `Category`(32) | `storage_alert` / `security` / `url_download` / `quota` / `account` |
| `Level`(16) | `info` / `warning` / `critical` |
| `Audience`(16) | `admin`（管理员共享同一条已读状态）/ `user`（按 `UserID` 隔离，仅本人可见） |
| `UserID`(36) | `audience=user` 时的归属者，可为匿名标识（登录后由 `POST /messages/merge` 合并） |
| `Title`(255) / `Content`(text) / `Link`(512) | 展示内容与前台跳转地址 |
| `DedupKey`(255) / `Count` / `LastSeenAt` | 聚合去重：窗口期内同键消息合并为一条并累加次数、刷新时间并重新置为未读 |
| `Read`(`is_read`) / `CreatedAt` / `UpdatedAt` | 已读状态与时间 |

索引：`idx__messages__audience_user_read_created_at`（列表/未读过滤）、`idx__messages__category_created_at`（分类筛选）、`idx__messages__dedup_key_last_seen_at`（聚合窗口查找）。

旧 `alert_messages` 表与 `internal/alert` 包已下线：启动时由 `message.MigrateAlertMessages`（`internal/message/migrate.go`，`appmeta.RunOnce` 门控 token `v1`）把存量存储告警导入 `messages`（`category=storage_alert`、`audience=admin`），旧表保留作回滚兜底但不再读写。

`AppMeta`（`internal/appmeta`，表 `app_meta`）是一次性启动任务的执行记录键值表：索引创建、历史回填等幂等但昂贵的操作通过 `appmeta.RunOnce(db, key, token, fn)` 门控，token 不变则跳过，避免每次启动全表扫描。

`OperationRecord`（`operation_records`）的查询型组合索引由 `EnsureOperationRecordIndexes` 统一创建（门控 token 为 `v4`）：`idx__operation_records__action_created_at`、`idx__operation_records__dl_event_created_at_dl_ok`、`idx__operation_records__dl_event_id`、`idx__operation_records__dl_counted_full_path`，访问统计覆盖索引 `idx__operation_records__created_at_user_id` / `idx__operation_records__created_at_client_ip`（服务「近 7 天活跃用户」「近 5 分钟在线 IP」的 `COUNT(DISTINCT)` 区间扫描），以及热门关键词聚合索引 `idx__operation_records__action_search_word_created_at`。`SearchWord`（小写规范化副本）由 `BeforeCreate` 写入、`BackfillSearchWord` 一次性回填（appmeta 门控），热门关键词按该列分组以避免 `GROUP BY LOWER(search_query)` 失效。`MonitorService.GetAccessStats` 的三项聚合按 60s 进程内 TTL 合并缓存。

DB 热切换时的迁移子集（`server.go`）：`UploadSession, UploadedChunk, OperationRecord, User, TempFile, URLDownloadTask, FileRecord×3, FileDependency, ApiKey, OAuthClient, AuthRecord, IdentityConflict, ResourceMetric`。

`OperationRecord.Channel`（`web`/`ftp`/`webdav`/`openapi`）标识操作经由哪种接入方式产生：该列不设 DB 默认值（AutoMigrate 加列会把存量行回填成默认值，导致历史 FTP 记录被误标为 web），所有写入点显式赋值（Web 侧见 `file/handler.go`、`file/private.go`、`file/search.go`、`file/url_download.go`、`temp/handler.go`、`services/upload_finalizer.go`、`services/download_service.go`；FTP 见 `router.go` 的 `SetRecordFunc`；WebDAV 见 `access/webdav/recording.go`；Open API 见 `openapi/handler.go`）。历史存量记录为空。该列不建索引（基数极低无选择性，避免热表写放大），`GET /files/recent` 支持 `channel` 参数按渠道过滤（`unknown` 筛选存量空值）。

`OperationRecord.UserAgent`（原始 UA，截断 512）与 `Browser`（浏览器族）用于行为分析的浏览器维度统计：UA 仅在公共下载相关写入点采集（`services/download_service.go` 的哈希/路径下载与失败记录、`openapi/handler.go` 的开放接口下载），`Browser` 由 `BeforeCreate` 调用 `ParseBrowser` 从 UA 派生（判定顺序 Edge→Opera→Firefox→Chrome→Safari→curl/wget/Python/Go，无法识别为「未知」）。`Browser` 不设 DB 默认值、不建索引，历史存量为空；`GET /admin/behavior-analytics/sources?by=browser` 按该等值列分组聚合（`browser != ''` 排除未采集存量的记录）。

`ApiKey` 额外包含 `AllowedPaths`（换行分隔的 `/rootName[/sub]` 前缀，空或 `*` 表示所有路径），用于 Open API 公开目录操作的路径授权；校验通过后写入上下文 `auth.ContextAllowedPaths`。

`ApiKey.AllowedIPs`（换行分隔的 IP / CIDR 白名单，裸 IPv4 规范化为 `/32`、IPv6 为 `/128`，空或 `*` 表示不限制来源）为来源 IP 绑定：`ValidateApiKey(rawKey, clientIP)` 在命中缓存与查库两个分支都会调用 `models.AllowsIP`，来源不匹配或无法解析来源 IP 时一律拒绝（fail-closed）。`utils.GetRealIP` 决定来源 IP（仅 `security.trust_proxy` 开启时才信任 `X-Forwarded-For`/`X-Real-IP`）。

### 6.0.1 API Key 调用审计（`api_key_call.go`，表 `api_key_call_logs`）

以 API Key 身份访问 `/api/v1/open/**` 与 `/api/v1/mcp` 的请求都会落审计（含被拒绝的请求），但**同一合并窗口内签名一致的调用会合并成一行**（见下方「重复合并」）：

| 字段 | 说明 |
|---|---|
| `ApiKeyID` | `api_keys.id`；鉴权失败无法识别 Key 时为 0 |
| `KeyID`(32) / `KeyName`(128) | Key 公开标识与名称快照（Key 删除后审计仍可读） |
| `UserID` | Key 所属用户 |
| `Method`(16) / `Path`(512) / `Query`(512) | 请求行；`Query` 只记录原始查询串，不含凭证 |
| `ClientIP`(64) / `StatusCode` / `DurationMs` | 来源 IP、HTTP 状态码、耗时（合并后为窗口内平均值） |
| `Result`(16) / `Reason`(255) | `success`（<400）/ `denied`（≥400）；`Reason` 记录拒绝原因 |
| `RequestID`(64) | 请求 ID（与文件日志关联；合并后为窗口内末次请求） |
| `DedupKey`(64) | 合并键：签名（Key/方法/路径/查询/来源 IP/状态码/结果/原因）+ 窗口序号的 SHA-1 |
| `RepeatCount` | 本行代表的真实调用次数（默认 1） |
| `CreatedAt` / `LastSeenAt` | 首见时间 / 末次时间（UTC） |

索引：`idx__api_key_call_logs__key_id_created_at`（按 Key 倒序翻页）、`idx__api_key_call_logs__created_at`（全局倒序 + 保留期清理）、`idx__api_key_call_logs__dedup_key`（**唯一**，合并行去重），由 `EnsureApiKeyCallLogIndexes` 通过 `appmeta.RunOnce` 门控创建。

**重复合并**（`models.LogDedupWindow` = 1 分钟，`models/log_merge.go`）：窗口按整分钟对齐并编入合并键，同签名同窗口的调用累加到同一行（`RepeatCount` 递增、`LastSeenAt` 刷新、`DurationMs` 取加权平均），跨窗口自然分成两行。安全事件 `security_events` 使用同一套机制（`NormalizeMerge` + `dedup_key` 唯一索引）。
- 写入侧：`writeBatch` 先在批内按合并键聚合 → 命中 `utils.LogDedupCache` 的走 `UpdateMerged`（按主键覆盖计数）→ 未命中的批量 `CreateBatch` 后写入缓存；插入撞唯一约束（进程重启/缓存淘汰）时回退 `AccumulateByDedupKey` 并 `LookupMerged` 接管行号，回退全部落库即视为成功（否则应急文件会被重复回灌）。缓存按「合并键 → 行状态」有界（4096 条，超出按 3/4 比例淘汰，同一键 `Repeat` 只增不减）。`writeMu` 临界区只覆盖「缓存判读 + `UpdateMerged`」（绝对值必须原子成对），插入与回退在锁外执行。
- 查询侧：`ApiKeyCallRepository.Aggregate`、行为分析渠道统计、安全事件 `CountBySeverity`/`UnreadSummary`/趋势/Top 全部按 `repeat_count` 加权，合并前后口径一致；列表接口分页仍按「行」翻页，前端以「次数」列展示 `×N`。

写入链路：`openapi.ApiKeyAuditMiddleware`（挂在鉴权闸门**之前**，因此 401/403 也会落审计）→ 仅当请求携带 API Key 凭证（成功校验，或凭证形如 8 位 hex `keyID:secret` 但校验失败）时提交 → `openapi.SubmitApiKeyCall` → 全局 `ApiKeyAuditWriter`（2 worker / 32768 缓冲 / 200 条攒批 / 1s 兜底 / 落库前窗口合并），队列满降级写 `logs/api-key-calls-spilled.jsonl`，下次启动回灌。匿名与 JWT 请求不产生审计记录。安全事件写入器（`security.SecurityEventWriter`，`internal/security/writer.go`）链路相同并同样做窗口合并。

保留期：明细默认保留 90 天（`openapi.ApiKeyCallRetentionDays`），由 `runApiKeyCallRetentionWorker` 在启动时与每日 04:30 调用 `PurgeBefore` 清理。

### 6.0.2 客户端降级/卡顿埋点（`lite_fallback.go`，表 `lite_fallback_events`）

记录「跳转简洁模式」提示的触发与用户决策，用于量化卡顿判定的误报水平（管理端「行为分析」页底部展示）：

| 字段 | 说明 |
|---|---|
| `SessionID`(64) / `Reason`(32) / `Event`(24) | 会话标识、降级原因 code（`cap/nomodule/ua/asset/chunk/runtime/timeout/jank`）、事件类型（`prompt_shown/auto_jump/switch_confirmed/dismissed/stay/retry/pref_changed`） |
| `Kind`(16) | 原因分类：浏览器兼容 / 资源加载 / 性能（服务端按 reason 映射，不信任客户端） |
| `Confidence`(8) / `BlockCount` / `BlockMaxMs` / `BlockTotalMs` | 卡顿判定置信度（`high/medium`）与证据：窗口内阻塞次数、单次最长、累计毫秒 |
| `Detail`(512) / `AutoJump` / `Pref`(8) | 具体证据（缺失 API / 失败资源 / 判定依据）、当时是否自动跳转、当时的自动跳转偏好 |
| `ClientIP`(45) / `UserAgent`(512) / `CreatedAt` | 来源与时间（UTC） |

索引：`idx__lite_fallback_events__created_reason_event`（时间范围 + 原因分组）、`idx__lite_fallback_events__session_reason_event`（**唯一**，同会话同类事件只记一条，重复上报静默丢弃）。由 `EnsureLiteFallbackEventIndexes` 通过 `appmeta.RunOnce` 门控创建。统计口径：`reject_rate = dismissed / (switch_confirmed + dismissed)`，是误报率的近似值。

### 6.0.3 外部引流来源（`referrer_visit.go`，表 `referrer_visits`）

页面访问级的外部引流统计，用于看各站点/地址跳转进入本系统的访问量（管理端「行为分析」页「外部引流来源」区）：

| 字段 | 说明 |
|---|---|
| `VisitDate`(10) | UTC 日期 `YYYY-MM-DD`（按日聚合，不做分钟级明细） |
| `Host`(255) | 来源站点域名（小写、去端口；由服务端从 `document.referrer` 解析） |
| `IP`(45) / `Path`(512) | 访客 IP、落地站内路径（去查询串/hash） |
| `Hits` | 该来源在该日该 IP 的访问次数（重复上报累加） |
| `CreatedAt` / `UpdatedAt` | 时间（UTC） |

口径：**只统计外部系统引流**——`referrer` 为空、解析失败或 host 等于请求 Host（站内跳转）时后端静默丢弃，直接访问不计入。粒度 = IP + 日期 + 来源站点，同一来源站点同一天同一 IP 只保留一行并累加 `Hits`，表规模有界。索引：`idx__referrer_visits__date_host_ip`（**唯一**，去重）、`idx__referrer_visits__date_host`（统计），由 `EnsureReferrerVisitIndexes` 门控创建。上报匿名可写（`POST /telemetry/referrer`），统计需管理员（`GET /admin/telemetry/referrers`）。

### 6.1 文件索引记录（`file_record.go`，public/temp/private 三表共用字段）

| 字段 | 说明 |
|---|---|
| `ID` | 主键 |
| `FileName`(512) / `FilePath`(1024) / `FullPath`(1024，带前导 `/`) / `RootName`(128) | 路径信息 |
| `FileSize` / `IsDir` / `ModTime` | 文件属性 |
| `Xxh3Hash`(64) / `HashStatus`(20，默认 `pending`，取值 `pending/done/failed`) / `HashError`(512) / `HashRetries` | xxh3 哈希与重试状态 |
| `Notes`(4096) / `DownloadCount` / `UploaderIP`(45) | 业务字段 |
| `Status`（`FileStatus`，默认 `active`） | 记录状态 |
| `OwnerID`(64) | 空 = public；temp = IP；private = 用户 ID |
| `ShareCode`(64) | 私密分享码 |
| `LastSyncedAt` / `CreatedAt` / `UpdatedAt` / `DeletedAt(gorm.DeletedAt)` | 时间与软删除 |

索引命名约定：`idx__{table}__{col1}_{col2}_...`（由 `EnsureFileRecordIndexes` 等统一创建）。`file_records_*` 的索引由 `EnsureFileRecordIndexes` 按门控 token 增量补齐，当前 token 为 `v7`：`v5` 新增热门下载索引 `idx__file_records_public__status_is_dir_download_count`，`v6` 新增哈希映射水位索引 `idx__file_records_public__root_name_status_last_synced_at`（CLI `LoadHashMap` 取 `MAX(last_synced_at)` 判断是否重载），`v7` 新增 web 渠道热门索引 `idx__file_records_public__status_is_dir_download_count_web`。

`FileRecordBase` 的下载计数字段：`download_count`（全渠道）与 `download_count_web`（仅 web 渠道）。两者由同一「新下载请求」判定驱动：`SubmitDownloadCountIncrement(fullPath, channel)` 入队，worker 批量 `CASE WHEN` 落库，`channel=web` 时额外累加 `download_count_web`。Web 端「热门下载」榜单只按 `download_count_web` 过滤/排序，FTP/WebDAV/OpenAPI 的下载不影响该榜单。存量回填由 `writePublicDownloadCounts`（含 web 列）与 `writePublicDownloadCountWebs`（web 列首次引入，appmeta 门控 `backfill.file_records_public.download_count_web`）完成。

### 6.2 用户身份与外部绑定（`user.go` / `api_key.go`）

`User` 新增以下字段（`AuthSource`/`CreatedVia` 由 `models.MigrateUserIdentity` 在 AutoMigrate 之后回填）：

| 字段 | 说明 |
|---|---|
| `AuthSource`(16，默认 `local`，索引 `idx__users__auth_source`) | 账号归属认证源 `local/ldap/oauth2`；决定登录路由，只能由管理员的绑定/转本地操作改变 |
| `CreatedVia`(20，默认 `legacy`) | 创建渠道 `self_register/admin_create/ldap_jit/oauth2_jit/legacy`，创建后不可变，仅用于展示与筛选 |
| `IdentityNoticePending`(bool，默认 `false`，`json:"-"`) | 管理员为账号绑定外部身份后置 `true`；用户下次登录时由前端弹一次提示，确认后经 `POST /api/v1/web/auth/identity-notice/ack` 清除 |

`AuthRecord`（表 `auth_records`）以 `(auth_type, provider_name, external_id)` 为绑定键，唯一索引 `idx__auth_records__auth_type_provider_name_external_id` 由启动迁移去重后手动创建（不用 GORM `uniqueIndex` tag）。`provider_name` 是 provider 稳定标识而非展示名：LDAP 固定为 `ldap`；OAuth2 为 `oauth2:<auth.oauth2.provider_id>`（展示名仍用 `auth.oauth2.provider_name`）。`external_id` 为 LDAP DN / OAuth2 `sub`。

登录/`/auth/user`/`/auth/refresh` 响应在 `identity_notice_pending=true` 时同时返回 `identity_notice_provider`（认证源展示名：LDAP 为 `LDAP 目录（<host>）`，OAuth2 取 `auth.oauth2.provider_name`，回退 `provider_id`/`统一认证`），由 `services.IdentityNoticeProvider` 按当前配置解析，无待提示时为空串。

本地账号（`auth_source=local`）登录成功且 LDAP 启用时，`POST /auth/login` 会尽力探测目录中是否存在同名账号（`LDAPService.LookupDirectoryUser`，只查询不校验密码、不写库），命中则响应附带 `identity_conflict_pending=true` 与 `identity_conflict_provider`（`services.LDAPProviderLabel()`）供前端提示风险。探测限制 `3s` 超时，失败/超时视为无冲突，不阻断登录、不写 `identity_conflicts`、不产安全事件，仅在登录响应中出现，不进入 `/auth/user`、`/auth/refresh`；若该用户名已有被管理员裁决（`resolution` 非空）的冲突记录则跳过提示。前端 `ui/src/utils/identityNotice.js` 的 `promptIdentityConflict` 以 confirm 弹框提示并提供「立即绑定」入口，跳转 `/user/info` 通过 `POST /user/auth-bindings/ldap`（`BindLDAPIdentity`）自助绑定；`role=admin` 时后端禁止自助绑定，前端只提示联系管理员。

`identity_state` 不落库，由 `services/admin_service.go` 读取一次配置后派生，优先级 `inconsistent > provider_mismatch > orphaned > ok`：

- `ok`：认证源启用且绑定 provider 匹配；
- `orphaned`：认证源未启用或配置不完整；
- `provider_mismatch`：绑定记录的 provider 与当前 provider key 不一致；
- `inconsistent`：违反 source/绑定/密码不变量（外部账号 `password_hash` 恒为空）。

`IdentityConflict`（表 `identity_conflicts`）持久化外部认证与本地同名账号的冲突：按 `(auth_type, provider_name, external_id)` 查重 upsert，重复触发累加 `attempt_count` 并刷新 `last_seen_at`；已 `ignored` 的冲突再次触发会清空 `resolved_at/resolution` 重新打开。索引 `idx__identity_conflicts__username`、`idx__identity_conflicts__identity`（auth_type+provider_name+external_id）、`idx__identity_conflicts__last_seen_at`。管理员裁决后 `resolution=bound/ignored`，不记录凭据。

---

## 7. 路由总览

> **字段命名：** 所有 `/api/v1/**` 接口（web / admin / open 三套命名空间）的请求参数与响应字段一律 `snake_case`，详见 [API_STYLE_GUIDE.md](../design/api/API_STYLE_GUIDE.md) §4/§5。Go 结构体必须显式写 `json` tag；`gin.H` / `map` 字面量 key 同样写 snake。例外见 §7 例外清单（文件流、SSE、WebDAV、Lite HTML、安装脚本、OAuth2 回调参数）。

### 7.1 中间件与分组（`router.go`）

Gin 全局 Use 顺序：`MonitoringMiddleware` → `StaticAssetsMiddleware`（仅 `/assets`、`/scalar/assets`）→ `SecurityHeadersMiddleware` → `CORSMiddleware` → `RequestIDMiddleware` → `AuditMiddleware` → `gin.CustomRecovery`（结构化日志）。

分组：

- `api := r.Group("/api/v1")`；`web := api.Group("/web")`，并 `web.Use(LoginGate(...))`
- `web` 下：`registerApiRoutes(r, api, web)`；引擎级：`registerTopLevelRoutes(r)`（`/share/:code` 也在此阶段注册）

**LoginGate 白名单**（仅强制登录开启时生效）：`/api/v1/web/auth/`、`/api/v1/web/setup/`、`/api/v1/web/health`、`/api/v1/web/options`；`/cli/install.sh`、`/cli/fuzhan.sh` 恒匿名。

**分级请求超时（F-30）**：`middleware.RequestTimeout` 按路由挂载，不做全局 Use——普通 JSON API（列表/详情/管理、搜索、个人中心、admin 查询类）5s；聚合查询（`monitor/*`、`files/stats`、index/open-api/security stats、行为分析、资源历史）10s；`openapi /files/export` 10min；上传、下载、分片、finalize、预览、SSE、WebDAV/FTP、MCP 及外部网络探测类不挂。挂载位置：`routes_web.go`、`routes_admin.go`、`routes_top.go`（超时常量定义在 `routes_web.go`）。超时且响应未写出时返回 504（`{"success":false,"code":5001,"message":"请求超时"}`），已写出则保留原状态码仅记 warn 日志。

### 7.2 `/api/v1/web`（`routes_web.go`）

基础与监控

- `GET /health`、`GET /ready`
- `GET /monitor/metrics`（AuthRequired + Prometheus）
- `GET /monitor/storage|access`（AuthRequired+RequireAdmin）、`/monitor/keywords|recent|rankings|hot-downloads`（热门榜单与热门关键词只统计 web 渠道：`hot-downloads` 读 `download_count_web`，`keywords` 过滤 `channel='web'`）
- `GET /options`、`GET /runtime-config`（AuthOptional）
- `POST /telemetry/lite-fallback`（匿名可写，在 LoginGate 白名单内，+TelemetryRateLimit 每 IP 60/min）：客户端降级/卡顿埋点上报
- `POST /telemetry/referrer`（匿名可写，同在白名单内，+TelemetryRateLimit）：外部引流来源上报；仅接受 host 非空且不等于本站 Host 的引用页，站内跳转与直接访问静默丢弃

认证 `/auth`

- `GET /captcha`（+CaptchaRateLimit）、`POST /register`、`POST /login`、`POST /logout`、`GET /oauth2/{status,authorize,callback}`
- 需认证：`GET /auth/user`、`POST /auth/identity-notice/ack`（清除管理员绑定后的一次性登录提示标记）
- OAuth2 同名冲突自助确认（匿名，票据经 HttpOnly Cookie）：`GET /identity-confirm`、`POST /identity-confirm/bind`、`POST /identity-confirm/create-account`

分享与下载

- `GET|HEAD /share/:code`（LoginGate）
- `POST /download/ticket`（TicketRateLimit）、`GET|HEAD /download/*path`（DownloadRateLimit）
- `GET /admin/search/*query`、`GET|HEAD /admin/download/*path`（AuthRequired+RequireAdmin）
- `GET /files/search-records`（AuthOptional + ResponseWrapper）

私有存储 `/private`

- `GET /private/files/*path`、`GET /private/quota`、`DELETE /private/files/:code`
- `/private/uploads`：`POST /sessions`、`GET /sessions/:id`、`POST /sessions/:id/resume`、`DELETE /sessions/:id`、`POST /chunks`、`POST /finalize`

索引扫描

- `/admin/index`：`GET /scan/progress`、`GET /scan/status`

初始化 `/setup`

- `GET /status`；仅未初始化可用的：`POST /save`、`POST /validate-dir`、`GET /network/interfaces`、`GET /default-config`、`POST|DELETE /branding/:kind`（自定义 logo/favicon，`kind` 为 `logo`/`favicon`）

消息中心 `/messages`（`AuthOptional` + `ResponseWrapper` + `RequestTimeout`，scope 由 handler 依角色与 `?audience=` 解析）

- `GET ""`（`page`/`page_size`/`category`/`unread_only`/`audience`，返回 `list/total/unread/by_category`）
- `GET /unread-count`（侧边栏角标数据源；匿名返回 0）
- `POST /read`（body `{ids, all, category}`，越权 id 不命中任何行）
- `POST /merge`（匿名期间个人消息归属当前登录用户，读 `X-Anonymous-ID` 头）

配置 `/config`

- `GET ""`、`POST ""`、`POST /ldap/test`、`POST /oauth2/test`、`POST /webhook/test`、`GET /webhook/events`、`GET /partitions`
- `POST|DELETE /branding/:kind`（`AuthRequired+RequireAdmin`）：上传/恢复默认自定义 logo 与 favicon，表单字段 `file`，服务端按类型校验格式、≤200KB、位图尺寸（logo 2048 / favicon 512）

临时分享 `/temp`

- `GET /temp/list/*path|/quota|/client-ip`、`GET /:code`、`GET|HEAD /:code/download`、`DELETE /:code`、`PUT /:code/notes`（仅上传者本人 IP 可改备注）、`PUT /:code/expire`（仅上传者本人 IP、未过期文件可延期 1~365 天，结果封顶「当前时间 + 365 天」）
- `/temp/uploads`：`POST /sessions`（可选 `path`、`delete_on_download`、`extend_on_download`（下载后自动延期，单文件开关）、`expire_days`，`expire_days` 取 1~365，0 表示沿用 `storage.temp.default_expire_days`）、`GET /sessions/:id`、`POST /sessions/:id/resume`、`DELETE /sessions/:id`、`POST /chunks`、`POST /finalize`

公开上传 `/uploads`

- `POST /sessions`、`GET /sessions/:id`、`POST /sessions/:id/resume`、`DELETE /sessions/:id`、`POST /chunks`、`POST /finalize`
- URL 上传：`POST /url-tasks`、`POST /url-tasks/probe`、`GET /url-tasks/:id`、`POST /url-info`
- 会话/任务：`GET /sessions`、`GET /url-tasks`、`GET /url-tasks/stream`（SSE）、`POST /url-tasks/:id/cancel|retry|checksum`、`DELETE /url-tasks/:id`

公开文件 `/files`

- `GET /files/list/*path`、`GET /files/depends/:id`
- `GET /files/recent`（`action` 必填；`channel` 可选，`web/ftp/webdav/openapi/unknown`，为空不过滤）、`GET /files/recent/carousel`（固定 web 渠道最近上传）
- `GET /files/preview/*path`、`GET /files/preview-chunk/*path`、`POST /files/checksum`
- `GET|PUT /files/records/:id/notes`
- `POST /files/dependencies`、`DELETE /files/dependencies/:id`
- `GET /files/record/*path`、`GET /files/scan/status`
- 公开文件自助管理（`AuthOptional`，权限由 handler 内 `canManagePublic` 判定：管理员 / 上传者 IP 一致 / 目录配置了 `allow_rename|allow_move|allow_delete`）：
  - `POST /files/rename`、`POST /files/move`、`DELETE /files`（**目录删除与目录移动仅管理员**）
  - 列表接口按条目返回 `can_rename` / `can_move` / `can_delete`（`can_manage` 为三者任一），前端据此显示操作入口

搜索

- `GET /search/*query`、`GET /search-suggest`、`GET /search-spellcheck`、`GET /search-related`

登录后（`protected := web.Group("/")` + AuthRequired）

- `POST /auth/refresh`、`GET /auth/user`、`PUT /auth/password`、`PUT /auth/profile`、`DELETE /auth/account`
- `GET /user/login-logs`、`GET /user/records`、`GET /user/stats`
- `POST /user/auth-bindings/ldap`（本地普通账号自助绑定目录身份，body `{"password":"<目录密码>"}`）
- `POST /files/url-info`
- `/examples`：`POST /upload`、`POST /rename`、`POST /validation/upload`

WebDAV / CLI

- WebDAV：`api.Group("/webdav")` → `webdav.SetupUnifiedRouter(...)`
- `/api/v1/cli`：`GET /`、`GET /search/*query`、`GET /list/*path`、`GET /install.sh`、`GET /fuzhan.sh`

### 7.3 管理后台 `/api/v1/web/admin`（`routes_admin.go`）

索引/任务/用户

- `POST /admin/index/scan`、`POST /admin/index/scan/trigger`
- `GET|POST /admin/users`、`PUT /admin/users/:id/reset-password`、`PUT /admin/users/:id/disabled`、`DELETE /admin/users/:id`
- `POST /admin/users/:id/auth-bindings`（绑定外部身份）、`POST /admin/users/:id/convert-local`（转为本地账号）
- `POST /admin/users/batch-delete` / `POST /admin/users/batch-disable` / `POST /admin/users/batch-convert-local`（批量删除 / 禁用 / 转为本地账号，body `{"uuids":[...]}`，单次上限 100，逐条返回 `results[]` 的 `ok|skipped|failed`）
- `GET /admin/identity-conflicts`（`status=pending|resolved|all`，默认 pending，按 `last_seen_at` 倒序，附带 `suggested_user_uuid` / `suggested_username` / `can_bind`）
- `POST /admin/identity-conflicts/batch-bind`、`POST /admin/identity-conflicts/batch-ignore`（body `{"ids":[...]}`，单次上限 200）；批量绑定逐条返回 `{id, username, status, message}`
- `GET /admin/users` 查询参数：`page` / `page_size` / `query`，以及 `source`（`local|ldap|oauth2`）、`created_via`、`identity_state`（`ok|orphaned|provider_mismatch|inconsistent`），后三者白名单校验、非法值返回 400；条目额外返回 `auth_source` / `created_via` / `identity_state` / `provider_name` / `external_id`
- `PUT /admin/users/:id/reset-password` 仅允许 `auth_source=local`，外部账号返回 400「请先将该用户转为本地账号」
- `GET /admin/sessions`、`POST /admin/sessions/cleanup`、`POST /admin/sessions/cleanup-all`
- `GET /admin/online-ips`
- `POST /admin/records/clear`、`POST /admin/records/delete`

安全/告警/行为分析

- `GET /admin/security/events`、`GET /admin/security/events/unread-summary`、`POST /admin/security/events/read`、`GET /admin/security/events/stats`
- 存储告警已并入消息中心：管理端读 `GET /api/v1/web/messages?audience=admin&category=storage_alert`，原 `/admin/alert-messages*` 三条路由已删除
- `GET /admin/behavior-analytics/{summary,trend,top-files,sources,failures,file,heatmap,aggregate,lifecycle,channels}`
  - `channels`：统一汇总（`overview`）+ web/ftp/webdav/openapi/unknown 分渠道指标。web 关注搜索/预览→下载转化与热门文件/关键词；ftp 关注传输量、活跃账号、失败原因；webdav 关注同步行为（上传/下载/删除/目录操作）；openapi 关注 API Key 调用量、拒绝率、平均耗时与 Top Key（数据源 `api_key_call_logs`）。
- `GET /admin/telemetry/lite-fallback`：客户端降级/卡顿埋点统计（提示数、接受/暂不、否决率、按原因与置信度分布）
- `GET /admin/telemetry/referrers`：外部引流来源统计（按来源站点聚合访问次数、独立 IP、热门落地路径；仅统计其他站点跳转，`?from&to&limit`）

证书/网络/文件

- `POST /admin/tls/certificate`、`POST /admin/tls/private-key`、`GET /admin/network-interfaces`
- `GET /admin/files/list/*path`、`GET /admin/files/download-records`、`POST /admin/files/move`、`DELETE /admin/files`
- `POST /admin/files/move`：移动/重命名，支持文件与目录（目录同根走 rename，跨根或对象存储走递归复制后删除；目标已存在则失败）
- `POST /admin/files/dir-stats`：统计若干目录下的子目录数/文件数/总大小（`{"paths":[...]}`），供移动目录前提示影响范围
- `POST /admin/files/mkdir`：批量创建公开目录（支持任意层级，`{"paths":[...]}`，返回 `created`/`existed`/`failed`），供目录选择弹框新建空目录与保存前自动补建；创建后同步各级目录索引记录
- `POST /admin/files/check-dirs`：批量检查公开目录是否存在（`{"paths":[...]}`，返回 `missing`），供保存允许路径前提示自动创建

URL 任务/后台任务

- `GET /admin/url-tasks`、`POST /admin/url-tasks/:id/retry`、`DELETE /admin/url-tasks/:id`
- `GET /admin/tasks`、`GET /admin/tasks/history`、`GET /admin/tasks/:id`、`POST /admin/tasks/:id/cancel`

API Key / 索引记录 / Open API / 日志 / 资源

- `/admin/api-keys`：`GET|POST ""`、`GET /:id`、`PUT /:id`（编辑属性，仅传需修改字段：`name`/`scopes`/`allowed_paths`/`allowed_ips`/`expires_in`，保存后清除校验缓存、对新请求立即生效）、`PUT /:id/status`、`DELETE /:id`（禁用/删除同样即时失效缓存）
- `/admin/index`：`GET /records`、`GET /stats`、`POST /check`、`DELETE /records/:id`、`GET /duplicates`、`POST /duplicates/:id/keep`、`PUT /records/:id/notes`、`GET|POST /dependencies`、`GET /records/:id/dependencies`、`DELETE /dependencies/:id`
- `GET /admin/open-api/stats`、`GET /admin/open-api/scopes`
- `GET /admin/open-api/call-logs`：API Key 调用审计分页查询，参数 `page`/`page_size`/`key_id`/`user_id`/`result`(`success|denied`)/`client_ip`/`method`/`query`(path/reason/key_name 关键字)/`from`/`to`（Unix 毫秒或 `2006-01-02 15:04:05`，UTC），返回 `data.list` + `data.pagination{page,page_size,total}`
- `GET /admin/open-api/call-logs/aggregate`：API Key 调用审计聚合（过滤参数同上 + `granularity`(`hour|day`，默认 `hour`) + `top_n`(默认 20，上限 100)），返回 `data.granularity` / `data.summary{total,success,denied,avg_ms,key_count}` / `data.by_key[]{key_id,key_name,total,denied,avg_ms}` / `data.series[]{label,total,denied}`（`label` 为 UTC 的 `YYYY-MM-DDTHH:00:00` 或 `YYYY-MM-DD`，最多 720 点，时间正序）。聚合全部下推到 SQL（`repositories.ApiKeyCallRepository.Aggregate`），不把明细读入内存。
- `GET /admin/logs/files`、`GET /admin/logs/tail`、`GET /admin/logs/stream`
- `/admin/resource`：`GET /snapshot`、`GET /history`、`GET /stream`
  - `/snapshot` 返回完整数据（`hardware` 必带、`serverRecent`/`programRecent` 为内存缓冲全量，约 720 点），供首屏与轮询兜底；
  - `/stream`（SSE）帧结构相同但为**增量**：`serverRecent`/`programRecent` 仅带最后 `recentFramePoints`（2）个点，前端按 `timestamp` 合并去重（客户端上限 720 点）。新增字段时注意前端是合并而非整段替换。

### 7.4 顶层路由（`routes_top.go`）

- `/cli`：`GET /`、`GET /search/*query`、`GET /list/*path`、`GET /install.sh`、`GET /fuzhan.sh`（与 `/api/v1/cli` 等价别名）
- `/branding/:name`：`GET` 站点品牌图（`server/internal/branding`）。`logo`/`favicon` 为固定别名，按配置解析（未设置 302 到内置 `/assets/icons/logo.svg`），响应 `no-cache`；`<kind>-<时间戳>.<ext>` 为带版本文件名，`immutable` 长缓存。在 LoginGate 白名单内（匿名可读），供 index.html / scalar / lite 模板与浏览器 favicon 引用
- `/download/*path`：`GET|HEAD`
- WebDAV 顶层别名：`constants.WebDAVAliasPathPrefix`
- `/lite`：`GET|POST|HEAD /*path`（老旧浏览器轻量页面；IE 访问 SPA 会 302 到 `/lite`；HEAD 与 GET 共用分发，避免探测请求落到 SPA fallback）。内部按 path 分发（尾部斜杠等价处理）：`/lite/login`、`/lite/register`、`/lite/logout`、`/lite/setup`（未初始化引导页，功能与完整版 `/#/setup` 一致，`GET` 渲染 / `POST` 提交，白名单匿名可访问；未初始化时其余 `/lite` 页面一律 302 到 `/lite/setup`，已初始化后访问该页 302 回 `/lite`，且提交成功后立即 303 回 `/lite`（不再停留渲染完成页）；表单类请求跳转用 303），其余为浏览/检索。初始化保存逻辑与 JSON 接口共用 `setup.ApplyConfig`；证书/密钥仅支持上传（页面上无路径输入框），落盘到 `<配置目录>/certs`（表单为 `multipart/form-data`）。老旧浏览器访问 SPA（`/` 与 NoRoute）时同样按初始化状态分流：未初始化直接 302 到 `/lite/setup`，已初始化 302 到 `/lite?from=spa-compat&reason=ua`。
- `/api/v1/open`（scope 校验）：
  - `GET /files/list/*path`、`GET /files/search`、`GET /files/download/*path`（Reader scope）
  - `GET /files/info/*path`、`POST /files/exists`、`POST /files/upload`、`POST /files/upload/init|chunk|finalize`、`GET /files/upload/:id`
  - `GET /files/duplicates`、`POST /files/rename`（`new_path` 支持目录整棵子树移动）、`DELETE /files`（任意 delete scope）
  - 批量能力（`server/internal/openapi/batch.go`）：
    - `GET /files/export`（全量元数据导出，默认 5000 / 最多 50000 条）、`GET /files/stats`（规模 + 扩展名分布 + Top-N）：`RequireReaderScope`
    - `POST /files/batch/move`（`open_api:files:rename`，支持文件与目录，目录按整棵子树移动）、`POST /files/batch/delete`（`delete` / `delete_dir` 任一，handler 按目标类型精确校验）、`POST /files/batch/notes`（`open_api:files:notes`）
    - 三个写批量接口均支持 `dry_run`（move/delete 默认 `true`，notes 默认 `false`），单批 ≤500 条，逐条独立成败、不回滚；路径全部受 `allowed_paths` 约束
  - `GET /docs`（301 → `/scalar.html`）、`GET /openapi.json`：独立分组，走 `LoginRequiredWhenForced`，未开启强制登录时匿名可读，开启后需凭证，不做 scope 校验
  - 中间件链：功能开关 → IP 白名单 → 频率限制 → `ApiKeyAuditMiddleware`（API Key 调用审计，位于鉴权之前以覆盖 401/403）→ `AuthGateMiddleware` → `CallStatMiddleware` → `ResponseWrapperMiddleware`
  - API Key 的 `allowedPaths` 路径授权：越界操作 403；列表/搜索/重复文件按允许路径裁剪（搜索建议词在启用路径限制时为空）；Web 会话不受限制
- `/api/v1/mcp`（`server/internal/mcp`）：MCP streamable-HTTP 端点，**非流式**（`WithDisableStreaming`），`POST|GET|DELETE`，同时注册空路径与 `/*path`（兼容客户端尾斜杠，避免 POST 被 301）
  - GET 监听流禁用：按规范直接返回 405，POST 响应恒为单个 `application/json`（服务端不发通知/sampling/roots，长连接无意义）
  - 中间件链：独立功能开关 `mcp.enabled` → IP 白名单 → 频率限制（后两者复用 Open API 配置）→ `ApiKeyAuditMiddleware` → `AuthGateMiddleware`；**不套** `ResponseWrapperMiddleware`（裸 JSON-RPC 不能被统一信封包裹）
  - 鉴权：与 `/api/v1/open` 完全一致，由 `open_api.auth_mode` 决定 —— `none` 模式接受 API Key 或已登录 Web 会话，`api_key` 模式只接受 API Key；任何模式都不允许匿名
  - 工具分三组（共 25 个）：
    - 文件操作：`files_list`、`files_search`、`files_info`、`files_exists`、`files_duplicates`、`files_rename`、`files_delete`
    - 批量能力：`files_export`、`files_stats`（只读，reader scope）；`files_batch_move`（`open_api:files:rename`）、`files_batch_delete`（delete / delete_dir）、`files_batch_notes`（`open_api:files:notes`）
    - 程序管理（需管理员 Web 会话角色 `admin`；`open_api:admin` 不可授予 API Key）：`admin_system_stats`、`admin_index_scan`、`admin_list_users`、`admin_list_tasks`、`admin_get_task`、`admin_cancel_task`、`admin_api_key_list`、`admin_api_key_create`、`admin_api_key_set_status`、`admin_api_key_delete`
    - 接入支持：`openapi_spec`（按 path_prefix 裁剪）、`openapi_scopes`、`openapi_integration_guide`（curl/python/go 示例，基地址取自 `X-Forwarded-*`）
  - 工具经 `openapi.InvokeHandler` 进程内调用现有 handler（不经 HTTP 自调用），身份由 `openapi.ContextWithCaller` 注入，scope/路径授权与 Open API 完全一致；上传与二进制下载不提供 MCP 工具
  - 管理类工具复用 `/api/v1/web/admin/*` 的 handler，`mcp.Handlers` 由 `routes_top.go` 装配，避免 mcp 包反向依赖业务包

---

## 8. 后台 worker 与默认 cron（`workers.go`）

| 函数 | 行为 | 默认表达式 |
|---|---|---|
| `runCronJob` | 通用 cron 执行器，仅 5 段解析；表达式空/非法回退默认值；每 30s 唤醒以响应取消 | — |
| `runCleanupWorker` | 启动立即清理 + 周期清理：公开/私有/临时上传会话 + 过期临时文件；写 `cleanup` 任务记录 | `0 * * * *` |
| `runIndexScanWorker` | 延迟 `scan_start_delay_seconds`（≤0 用 10s）后，按 public/temp 检查；temp 未启用则跳过；进行中跳过。私有文件元数据由数据库维护，不做文件系统扫描 | 启动一次 |
| `runScanTimerWorker` | 轮询（5s）等初始扫描结束 → `StartScanTimer` + `StartWatcher`，并注册配置保存钩子重启 | — |
| `runConsistencyCheckWorker` | 等扫描结束 → 全量扫描进行中则跳过 → `RunConsistencyCheck` | `0 3 * * *` |
| `runSearchReconcileWorker` | 等扫描结束 → `idxSearch` 为 nil 则不启动 → `ReconcileIndex` 并记录任务进度/详情 | `0 5 * * *` |
| `runMessageRetentionWorker` | 启动立即清理一次，之后每日删除 `last_seen_at` 超过 `message.retention_days`（默认 90 天）的消息 | `0 4 * * *` |
| `runApiKeyCallRetentionWorker` | 启动立即清理一次，之后每日删除 `created_at` 早于 90 天的 API Key 调用审计明细 | `30 4 * * *` |
| `runDBCleanupWorker` | `logs.auto_cleanup_enabled` 开启时生效：启动立即清理一次 + 周期清理，分批（每批 2000）删除 `created_at` 早于 `logs.retention_days`（默认 90 天）的 `login_logs` / `security_events` / `lite_fallback_events` / `referrer_visits` | `0 5 * * *` |
| `runFTPWorker` | 启动 FTP，ctx 取消时 Stop；Stop 先主动 `Close()` 驱动记录的全部在线控制连接再关监听器（ftpserverlib 的 `Stop()` 只关监听器，在线连接不会自行退出，热重启会残留会话），关闭中拒绝新连接 | — |

- 后台长任务（全量扫描、哈希计算）与检索索引对齐均绑定进程生命周期：`server.go` 的 `run()` 启动时调用 `indexService.SetLifecycleContext(ctx)`，`cancel()` 时在途任务随之中断（扫描 5s/2s 轮询改为 `select` 监听 ctx，哈希 `TriggerHash` 忽略调用方 ctx、统一用生命周期 ctx）。被取消时不写库、不置任务失败，交给下次启动重扫。

---

## 9. 关键业务链路

### 9.1 分片上传（统一抽象）

- `services.UploadSessionService` + `UploadStorage` + `UploadFinalizer` 策略化，公开 / 私有 / 临时三套 handler 共用流程。
- 接口序列：`POST /uploads/sessions`（创建，含配额/限流校验）→ `POST /uploads/chunks`（分片，不受频繁限流）→ `POST /uploads/finalize`（合并、写索引、算哈希）→ 失败可 `GET /uploads/sessions/:id` + `POST /uploads/sessions/:id/resume` 续传，或 `DELETE` 取消。
- 分片大小：`upload.chunk_size`（默认 10M）；单文件上限 `upload.max_file_size`（默认 16G）。
- 公开上传的根目录选择与存储后端由 `publicStorages` 决定（本地物理路径 / 远端对象存储）。

### 9.2 索引与检索

- 双写：SQL 索引表（`file_records_*`）+ Bluge 全文检索索引。
- 增量同步：`SyncFile` 持有 `lockWrite` 串行化“查-建”，写库后调用 `collapsePublicRecordDuplicates` 收敛同路径重复行；SQLite/PostgreSQL 另建部分唯一索引 `idx__file_records_public__active_path`（`WHERE status='active'`）兜底，MySQL 与 MariaDB 依赖应用层锁（MariaDB 同样不支持部分索引，`Dialector.Name()` 返回 `mysql` 故走同一分支）。
- watcher 投递：文件监听的写完/删除/脏标记**不再按事件各起 goroutine**，统一投递到有界队列（4096）由**单 worker 串行消费**，队列满时向回调施加背压；`Stop` 后不再投递，watcher 未启动时保持同步执行。刻意不做多 worker 提速——`SyncFile` 最终抢同一把 `lockWrite`，并发无收益且会打乱同路径 `MarkHashPending` / `SyncFile` 的先后。重命名配对判定为一次 `WHERE root_name = ? AND file_path IN (?)`。
- 检索索引重建（`Reindex`）：先在影子目录建好新索引，`rwMu` 写锁内**只做换盘**（`oldWriter.Close()` → 旧目录改名为 `.old.<nano>` → 影子目录改名到正名 → 重开 writer），`RemoveAll` 移到锁外执行，失败时回退影子目录。`Close` 必须先于 `Rename`（Windows 下目录含打开句柄无法改名）。重建写入按每 1000 条 `writer.Batch` 提交；`AllFileIDs` 用 `TopNSearch(10000)` + `SetFrom` 分页枚举（v0.2.2 无 `WithStart` / `commit`）。
- 哈希：xxh3 哈希 worker 在“文件落盘稳定”后计算，通过 `FileSettledGate` / `WriteGate` / `FileGate` 串行化写入与哈希，避免读到未完成文件。
- 一致性：`consistency.go` 周期比对文件系统与索引表，结束后调用 `DedupePublicFileRecords` 兜底收敛同一路径重复记录（保留最早行、合并 uploader_ip/哈希/备注/下载次数、重定向 operation_records/file_dependencies 引用后软删）；`snapshot`/`duplicates`/`dependencies` 供后台页面使用。
- 检索对齐：`ReconcileIndex` 输出 `IndexedTotal` / `MissingIndexed` / `OrphansRemoved`。
- 搜索接口：全文（`/search/*query`，最多 1000 条）、联想（`search-suggest`）、纠错（`search-spellcheck`）、相关词（`search-related`）。
- 词项读取：联想按前缀上界、纠错按首字节上界划定 `DictionaryIterator` 区间，只扫候选词项，**不再缓存整张词表**（原先的 `termCache` 与 500ms 写后节流已移除）。不使用 `PrefixQuery`/`FuzzyQuery`——它们返回文档命中而非词项，会让联想/纠错返回文件而不是词。

### 9.3 下载

- 免登录路径：`/share/:code`、`/temp/:code/download`、匿名 FTP RETR、WebDAV GET/HEAD，共用 `download.rate_limit`（限流 + 失败锁定）。
- 浏览器下载先取 ticket（`POST /download/ticket`）再走 `/download/*path`。
- 下载计数由批量记录器维护（`StopDownloadCountRecorder` 关机排空），支持回填与重算。

### 9.4 URL 下载

- 提交 `POST /uploads/url-tasks` 入队；调度器 `NewURLDownloadDispatcher` 按 `max_concurrent` 并发、`max_retries` 重试；SSRF 防护（默认拒绝内网/回环/保留地址）。
- 调度器在进程关闭时由 `runCtx.urlDispatcher.Stop()` 停止：取消全部在途任务的 context 并等待收敛（上限 10s）；关闭导致的取消不把任务置为 `cancelled`/`failed`，保持 `downloading` 与半截文件，下次启动由 `RequeueInterrupted` 重新入队续传。
- 进度：`GET /uploads/url-tasks/stream`（SSE）或 `GET /uploads/url-tasks/:id`。

### 9.5 登录与身份路由

- 密码登录按 `users.auth_source` 严格路由（`services/auth_service.go`）：`local` 只校验本地密码（缺密码视为不可用，不尝试 LDAP）；`ldap` 只走目录，认证源未启用/不可用直接失败，不回退本地密码；`oauth2` 拒绝密码登录。用户名先精确匹配、再 `LOWER(username)` 匹配。
- 本地不存在时，LDAP 启用即尝试目录认证并 JIT 建号（`created_via=ldap_jit`），由认证成功与否决定放行；系统不提供定时目录同步；OAuth2 遇同名账号一律拒绝，不再“同名即绑定”或追加后缀建号。
- 身份冲突（外部身份与本地账号归属不一致）只在 `identity_conflicts` 表 upsert 待处理冲突（按用户名 + provider 限频），不改动任何账号字段、也不写安全事件；对外统一返回通用失败提示，避免枚举账号或泄露认证源。
- `auth.identity_conflict_mode=self_service`（默认）时，OAuth2 回调遇同名本地账号不再直接跳错误页：签发 5 分钟一次性票据（HttpOnly Cookie，随机 32 字节 hex，服务端内存保存），302 到 `/#/oauth2/callback?conflict=1`；用户可输入本地密码完成绑定（事务内写绑定、`auth_source=oauth2`、清空本地密码并建立会话），或创建独立账号（用户名 `外部用户名@<provider_id|oauth2>`，冲突追加序号，`created_via=oauth2_jit`）。`role=admin`、已禁用、非 `local` 归属的同名账号仍拒绝。本地密码错误最多 5 次后票据失效，并计入既有登录失败限流/安全事件。`admin` 模式保持原行为。
- 管理员可在用户管理页集中查看冲突并批量“绑定到同名账号”或“忽略”。绑定复用 `BindExternalIdentity` 规则：认证源须启用、目标用户无其它绑定、外部身份未被占用；成功后写绑定、`auth_source=auth_type`、清空本地密码并标记 `resolution=bound`。批量忽略仅影响待处理记录（`resolved_at IS NULL`）。
- `identity_state` 不落库，管理端列表按当前配置派生（见 §6.2）；对非本地账号重置密码返回 400。
- `login_logs.method`：成功记录真实来源 `local`/`ldap`/`oauth2`，注册记 `register`；失败记录登录入口 `password_form`/`oauth2`（失败时无法可靠判定账号来源）。

---

## 10. 前端（`ui/`）

### 10.1 技术栈与构建

- Vue 3（`^3.5.24`）+ Vue Router 4 + Element Plus（`~2.4.0`，按需自动导入）+ Vite + ECharts + axios + marked/dompurify + hash-wasm + `@scalar/api-reference`。不再使用 `@vitejs/plugin-legacy`（无 legacy 双份产物）。
- `unplugin-auto-import`（`src/auto-imports.d.ts`）与 `unplugin-vue-components`（`src/components.d.ts`）自动生成类型文件。
- npm scripts：`dev`（vite，端口 3000）、`build`、`build:scalar`、`build:all`、`preview`。包管理：yarn（`.yarnrc.yml`，构建脚本用 `yarn.cmd`）。
- `vite.config.js`：`base:'/'`、`@ → src`、`outDir='../server/web'`、`emptyOutDir:true`、`build.target:'es2020'`、`cssTarget:'chrome90'`、`manualChunks`（vue-vendor、axios-vendor）、`minify:'esbuild'`、build 时 `drop:['console','debugger']`、资源分目录（`assets/js`、`assets/icons`、`assets/[ext]`）。目标浏览器与 Vue 3 / Element Plus 2.4 支持面一致，老浏览器由 `index.html` 内联守卫兜底跳 `/lite`。
- dev 代理到 `http://localhost:8888`：`/api`、`/download`、`/share`。
- scalar 独立构建：`scalar.vite.config.js` → `server/scalar/scalar.html`（+ `scalar/assets`），构建目标与主应用一致（`es2020` / `chrome90`，同样不产出 legacy）。

### 10.2 路由（`src/router/index.js`）

| 路径 | 组件 | 备注 |
|---|---|---|
| `/files` | HomeView | 公开文件主页 |
| `/files/:pathMatch(.*)*` | HomeView | 目录深链 |
| `/setup` | SetupView | 初始化向导 |
| `/login` | LoginView | 登录/注册 |
| `/temp` | TempView | 临时分享 |
| `/recent` / `/hot` | RecentView / HotView | 最近 / 热门（均只统计 web 渠道操作） |
| `/oauth2/callback` | OAuth2CallbackView | OAuth2 回调 |
| `/user` | PersonalLayout（requiresAuth） | 子路由：`info`、`storage`、`files`→PrivateStorageView、`login-logs`、`records`、`messages`→MessageCenterView（`meta.messageAudience='user'`） |
| `/admin` | AdminLayout（requiresAuth+requiresAdmin） | `dashboard`、`files`(+`files/:pathMatch(.*)*`)、`uploads`、`tasks`、`openapi`、`mcp`、`duplicates`、`records`、`online`、`resource`、`behavior-analytics`、`users`、`messages`→MessageCenterView（`meta.messageAudience='admin'`）、`security`、`logs`、`webhook`、`mime`、`settings` |

重定向：`/private → /user/files`、`/settings → /admin/settings`、`/admin/api-keys → /admin/openapi`；末尾 catch-all。

视图目录：`views/*.vue`（Home/Login/Setup/Temp/Recent/Hot/User/PrivateStorage/Settings/Admin* 等）+ `views/admin/*.js`（表格列、上传、文件操作、搜索、URL 任务、僵尸会话等 composable）+ `views/home/*.js` + `views/settings/*`（各配置分区组件与 diff 工具）。

### 10.3 API 层（`src/api/index.js`）

- axios 实例 `baseURL='/api/v1/web'`、`withCredentials:true`（HttpOnly Cookie 承载登录态，前端不存真实 token，`localStorage.token` 仅作已登录哨兵 `__cookie__`）。
- 请求头带 `X-Anonymous-ID`；`skipSuccessToast` 可用；写操作统一成功提示（去重 1.6s）；401 清本地态并派发 `auth:changed`，403 回 `#/files`。
- 导出 API 对象：`AuthApi`、`ConfigApi`、`ResourceApi`、`FileApi`、`UploadApi`、`IndexApi`、`DependencyApi`、`SearchApi`、`FileRecordApi`、`AdminApi`、`PrivateApi`、`TempApi`、`SetupApi`、`SystemApi`、`MonitorApi`、`BehaviorAnalyticsApi`、`MessageApi`、`ApiKeyApi`、`PersonalApi`、`SecurityApi`。

---

## 11. 构建、运行、测试

### 11.1 构建（`build.ps1`）

```
.\build.ps1                 # 先 ui 后 server（windows/amd64 + linux/amd64）
.\build.ps1 ui              # 仅前端：yarn build → server/web；scalar.html 缺失时补 build:scalar
.\build.ps1 server w|l      # 仅后端；-p 打包 fuzhan-<version>-<os>-<arch>.zip
.\build.ps1 -v 2026.11.08   # 指定版本（默认当天日期）
```

- 后端命令：`go build -ldflags "-s -w -X fuzhan/internal/version.Version=<version>" -o bin/fuzhan[.exe] .`（`cwd=server`）；版本号由 `server/internal/version` 提供，`/health`、`/ready`、OpenAPI `info.version` 共用。
- 正式发布的完整流程（日期版本号 `YYYY.MM.DD`、legacy 标签 `YYYY.MM.DD-legacy`、CHANGELOG 定稿、打包、打标签、Gitee/GitHub Releases、回验）见 `docs/development/development-guide.md#版本发布`。
- 前端失败会中止后端构建（显式检查 `$LASTEXITCODE`）。
- `assets.go` 的 `//go:embed` 依赖 `server/web/index.html`、`web/assets`、`fuzhan.sample.yaml`、`scalar/scalar.html`、`scalar/assets`；**缺失任一目录会导致编译失败**，需先构建前端。

### 11.2 本地开发

```powershell
# 终端1：后端（默认 8888，配置文件 server/fuzhan.yaml）
cd server; go run .
# 终端2：前端（3000，代理到 8888）
cd ui; yarn dev
```

常用参数：`go run . -c ./fuzhan.yaml`、`go run . -create-admin admin:pass`、`fuzhan -extract-web`。

### 11.3 测试

- Go：`cd server; go test ./...`；现有测试含 `main_routes_full_test.go`（复刻整棵路由树的**冲突**回归测试 `TestMainRouteTreeNoConflict`，外加 `/cli` 重定向环、IE UA 判断用例）、`route_conflict_test.go`、middleware 单测。**新增 `*path` / `:param` 路由时注意与之冲突，必要时补充该测试**（它不含逐条路由快照，新增路由不会自动失败）。
- 前端：`playwright.config.js`、`playwright.smoke.config.js`（`ui/` 根目录），无 npm test 脚本。

---

## 12. 约定与陷阱

1. **路由注册集中在 3 个文件**：`routes_web.go` / `routes_admin.go` / `routes_top.go`。`/api/v1/web` 之外的路径全部在 `routes_top.go`。
2. **强制登录（`account.require_login`）优先级最高**：LoginGate 白名单极小（auth/setup/health/options），临时分享也会被拦。
3. **热重启语义**：配置保存 → 停全部 worker → 重建 Engine/FTP → 可选 DB 热切换。任何持有跨轮状态的资源必须走 `AddOnSaveHook` 或显式 Stop（如 Watcher、检索索引 writer、各批量写入器）。
4. **初始化前只监听 127.0.0.1**（`LocalhostWhenSetup`），避免 setup 窗口被抢注。
5. **时间统一 UTC**；软删除用 `gorm.DeletedAt`；索引名统一 `idx__{table}__{cols}`。
6. **大小/配额字符串**用 `ParseQuotaString`（B/K/M/G/T，含 KB 等写法）。
7. **路径**：所有用户可配置路径走 `${work_dir}` 展开；数据/日志固定在 `<work_dir>/data`、`<work_dir>/logs`。
8. **前端构建产物不提交语义**：产物写入 `server/web`、`server/scalar`，属于 build 输出；改动前端后必须重新 `yarn build` 才能被后端 embed 到。
9. **限流分层**：Captcha / Upload（仅控制面：session、finalize、url-tasks）/ Ticket / Download；分片 `/uploads/chunks` 不限流。
10. **cli 脚本白名单**：`/cli/install.sh`、`/cli/fuzhan.sh` 恒匿名可下载。
11. **兼容兜底**：唯一入口是 `ui/index.html` 的内联 ES5 兼容守卫（`window.__FUZHAN_FALLBACK(code, detail)`，能力探测 / `nomodule` / 资源加载失败 / 错误聚合 / 15s 挂载看门狗），判定规则同步在 `ui/src/utils/compat.js`；跳转统一 `/lite?from=spa-compat&reason=<code>` 并用 `sessionStorage` 防循环。**原因目录（reason code）必须两处一致**：`ui/index.html` 的 `REASONS` 与 `ui/src/utils/compat.js` 的 `LITE_REASONS`——`cap`(缺 API)/`nomodule`(无 ES 模块)/`ua`(服务端 UA 判定)/`runtime`(脚本报错)/`asset`(资源加载失败)/`chunk`(分块失效)/`timeout`(15s 未挂载)/`jank`(卡顿)，归入「浏览器兼容 / 资源加载 / 性能」三类（`server/internal/telemetry` 的 `liteReasonKinds` 仅用于埋点归因，未知 code 拒收）；`/lite` 页面不再渲染降级原因横幅，`from`/`reason` 参数只作埋点与日志归因。`localStorage.lite_auto_jump`（`yes`/`no`）保存「下次自动跳转」选择，弹框与守卫共用；`yes` 时 `fallbackToLite(reason, { direct: true })` 跳过守卫提示层直接跳转。服务端 `isIEBrowser`（`runctx.go`）只做 UA 快速通道，挂在 SPA 导航与 NoRoute。该守卫**不得依赖 Vue 或任何构建产物**。构建侧不再产出 legacy 副本（`build.target:'es2020'`），新增前端代码不得引入超出该目标的语法/API 而无兜底说明。
    - **卡顿检测口径**（`ui/src/composables/useLiteModeSuggestion.js`）：Long Task API 只统计单次 ≥200ms 的长任务，15s 滑动窗口内「单次 ≥2s」判高置信、「≥3 次且累计 ≥1.5s」判中置信；无 longtask 支持时退回 500ms 心跳，仅统计页面可见状态且停滞 ≥5s。提示文案必须带判定依据（次数/最长/累计）与置信度。
    - **埋点**（`ui/src/utils/telemetry.js` + `server/internal/telemetry`）：守卫与卡顿弹框在 `prompt_shown / auto_jump / switch_confirmed / dismissed / stay / retry / pref_changed` 时上报 `reason + 证据 + 偏好`；守卫走 `sendBeacon`（无则 XHR），SPA 走 `fetch(keepalive)`，失败静默。数据落 `lite_fallback_events`，管理端「行为分析」页底部展示提示数、接受率与用户否决率（误报近似）。
    - **外部引流来源**：`ui/src/main.js` 启动时调用 `ui/src/utils/telemetry.js` 的 `reportReferrer()`，仅当 `document.referrer` 指向其他站点时上报一次 `referrer + 落地 path`；后端比对 Host 丢弃站内引用与空引用，落 `referrer_visits`（IP+日期+站点去重累加）。管理端「行为分析」页「外部引流来源」区展示来源站点访问次数、独立 IP 与热门落地页。
12. **请求超时按路由分级**：用 `middleware.RequestTimeout(d)` 分组挂载，不设全局 `http.Server` 超时（会截断大文件下载）；热点读路径必须透传 `c.Request.Context()`，否则 504 无法中断慢查询。
13. **config 保存钩子**：`server.go`（JWT/日志/重启信号）与 `runScanTimerWorker`（扫描定时器/监听器重启）两处，新增热配置项时确认是否需要钩子。
14. **性能红线**：写锁内不做 IO/fsync/Bluge 调用；不得在已持锁函数内重复加锁；大文件与导出必须流式；缓存/限流表必须有界并淘汰；大结果集列表接口应分页。前端高频数据用 `shallowRef` + 节流，异步结果带令牌或 `AbortController`，定时器/观察器必须成对清理，禁止 `deep: true` watch 大对象。细则见 `development-guide.md#性能规范后端-go` 与 `#性能规范前端-vue`。
15. **命名不一致是静默失败的最大来源。** `ShouldBindJSON` 对不上 tag 的字段只会留空，不会报错；`c.PostForm("x")` / `c.Query("x")` 写错 key 同样静默返回空串。历史上「无效的会话ID」、验证码校验失效、文件校验值失败都属此类。新增读参一律用手写 snake key，并跑 `go test ./internal/naming/`。
16. **`appconfig/api/handler.go` 的 `SaveConfig` 用裸字符串判断节点是否提交**（`present("root_dirs")`、`raw["storage_backend"]`、`sbFields["alert"]`）。改 DTO 的 `json` tag 时必须同步改这些字符串，否则配置保存会静默丢字段。

---

## 13. 文档索引（深入阅读入口）

- `docs/index.md`：文档总索引（需求 / 设计 / 用户 / 开发）
- `docs/design/architecture.md`、`SYSTEM_DESIGN.md`、`source-tree-analysis.md`、`data-models.md`、`component-inventory.md`、`TEMPORARY_FILE_MANAGEMENT.md`
- `docs/design/api/api-contracts.md`、`API_INTERFACE.md`
- `docs/requirements/00~08`：功能模块规格与测试计划
- `docs/user/user-guide.md`、`FTP_WEBDAV_GUIDE.md`、`系统配置与资源规划.md`
- `docs/development/development-guide.md`
- `docs/design/proposals/`：安全事件覆盖、Webhook 多端点等专项记录
