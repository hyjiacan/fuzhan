# 变更记录

所有显著的更改都将记录在这个文件中。

本 changelog 遵循 [Keep a Changelog](https://keepachangelog.com/en/1.0.0/) 标准。
本项目遵循 [语义化版本](https://semver.org/spec/v2.0.0.html)。

## [未发布]

### 移除

- **MCP 服务与前端「AI 集成」入口（仅 legacy/go1.20 分支）**：本分支固定 Go 1.20 以兼容 Windows Server 2008 R2 / Windows 7，而 `mark3labs/mcp-go` 要求 go 1.23+，故移除 `/api/v1/mcp` 端点、`internal/mcp` 包与 `mcp` 配置项；前端同步删除「AI 集成」页面、`/admin/mcp` 路由、侧边菜单、页脚帮助 tab、操作记录渠道筛选项与配置差异映射。主干分支功能不受影响。(hyjiacan, 2026-12-16)

### 新增

- **临时文件延期与下载顺延**：新增 `PUT /api/v1/web/temp/:code/expire`（仅上传者本人 IP 可操作、未过期文件可延期 1~365 天，结果封顶「当前时间 + 365 天」），临时文件页操作列新增「延期」入口，过期时间列悬停显示自动延期状态与最后下载时间。「下载后自动延期」为**单文件开关**：临时文件上传弹框新增勾选项，随上传会话 `extend_on_download` 传入，开启后每次下载按「最后下载时间 + 该文件有效期天数」顺延（滑动窗口，只延长不缩短，下载即删时不生效）；`temp_files` 新增 `expire_days`、`extend_on_download`、`last_download_at` 字段，`upload_sessions` 新增 `extend_on_download`，升级后首次启动自动 `AutoMigrate` 补列。(hyjiacan, 2026-12-25)
- **目录移动**：`MoveFile` 支持移动/重命名目录——同根且本地后端走原子 `rename`，跨根或对象存储后端递归复制后删除源目录（失败清理残留），索引按前缀批量更新整棵子树的路径。管理端文件管理页的顶部「移动选中」与行内「移动/重命名」对目录均可用，执行前弹出二次确认并提示影响范围（新增 `POST /api/v1/web/admin/files/dir-stats` 统计子树目录数/文件数/总大小）；Open API `POST /files/rename`（`new_path`）与 `POST /files/batch/move` 同样支持目录，批量接口对目录条目返回 `child_count` 便于 `dry_run` 评估影响面。(hyjiacan, 2026-12-24)
- **MCP 批量整理能力**：Open API 与 MCP 各新增 5 个能力，支持 AI 客户端在不读取文件内容的前提下重组目录（分类通过目录结构表达）。只读：`GET /api/v1/open/files/export`（一次导出目录下全部后代元数据，默认 5000 / 最多 50000 条，超出置 `truncated`）、`GET /api/v1/open/files/stats`（对象/文件/目录数量、总大小、扩展名分布、最大与最近文件）；写入：`POST /files/batch/move`、`POST /files/batch/delete`、`POST /files/batch/notes`，单批最多 500 条、逐条独立成败不回滚，均支持 `dry_run` 预览（move/delete 默认 `true`）。新增 scope `open_api:files:notes`，并纳入 `writer`/`admin` 层级。MCP 工具对应 `files_export`、`files_stats`、`files_batch_move`、`files_batch_delete`、`files_batch_notes`。(hyjiacan, 2026-11-23)
- **MCP 服务**：新增 streamable-HTTP 端点 `/api/v1/mcp`（基于 `mark3labs/mcp-go`），提供 20 个工具——文件操作（列表/搜索/详情/存在性/重复文件/重命名/删除）、程序管理（系统统计、索引扫描、用户与任务查询、API Key 管理）、接入支持（OpenAPI 文档/scope/接入指南）。新增独立功能开关 `mcp.enabled`（默认关闭，关闭返回 404，保存即热生效），身份与授权完全复用 Open API 的 `auth_mode`、IP 访问控制、频率限制、API Key scope 与允许路径，且不允许匿名访问。设置页「服务」新增「MCP 服务」卡片。(hyjiacan, 2026-11-22)
- **图形验证码**：新增配置 `account.captcha.mode`/`trigger_after`，三态 `disabled`（默认，关闭）/ `always`（始终要求）/ `after_n`（IP 在窗口内登录失败达到 `trigger_after` 次后要求，默认 3）。覆盖 Web 端登录/注册与轻量版（lite，SSR 零 JS 内嵌）登录/注册；Web 与 lite 各自独立的 IP 失败计数触发。验证码由 `base64Captcha` 生成 PNG data URI，一次性校验（失败自动换新图），无验证码提交返回 400 `errors.code=captcha_invalid`。新增 `GET /api/v1/web/auth/captcha`（按 IP 限流）。(hyjiacan, 2026-10-31)
- **自行注册开关**：新增配置 `account.allow_registration`（默认关闭），设置页「身份认证 → 账户」标签提供开关，保存即热生效；关闭时登录弹框隐藏「立即注册」入口，注册接口直接拒绝。(hyjiacan, 2026-10-19)
- **上传频率限制**：新增配置 `upload.rate_limit.window_minutes` / `max_requests`（`max_requests=0` 表示不限制），按客户端 IP 在滑动窗口内限制上传控制面请求（创建会话 / 完成上传 / URL 上传提交），超出返回 429；分片数据传输不受限，阈值实时读取、保存即热生效。设置页「访问控制」新增「上传频率限制」卡片。(hyjiacan, 2026-10-19)
- **磁盘分区列表接口**：新增 `GET /api/v1/web/config/partitions`（管理员），实时返回各分区挂载点、文件系统类型、总容量与剩余容量；设置页「应用信息 → 共享目录配置」每个目录条目新增「存储分区」下拉，选中后自动将挂载点填入目录路径。(hyjiacan, 2026-10-19)
- URL 上传支持前端批量添加：默认单条输入，可展开多行文本框批量粘贴；添加时逐个 HEAD 预取文件名/大小，提示「目标已存在」「历史上传过」并在列表内去重。新增 `POST /api/v1/web/uploads/url-probe` 批量探测接口。(hyjiacan, 2026-10-09)
- URL 上传改为后台持久化队列：任务落库后由全局调度器（`URLDownloadDispatcher`）按并行上限执行，所有用户共享并行数，支持单项或整体上传；关闭浏览器乃至进程重启后仍可继续执行（重启自动重新入队遗留任务）。(hyjiacan, 2026-10-09)
- 新增配置 `upload.url_upload.max_concurrent`（默认 2），设置页「URL 上传配置」新增「并行上传数」控件；并行数实时读取，后台修改后无需重启即生效。(hyjiacan, 2026-10-09)
- 新增配置 `upload.url_upload.max_retries`（默认 3），设置页「URL 上传配置」新增「自动重试次数」控件；URL 上传失败且错误可重试（网络超时、5xx/408/429）时自动重新入队并排到队尾，重试次数用尽后才标记失败；4xx 客户端错误不重试。任务模型新增 `retry_count`/`queued_at` 字段支撑调度排序。(hyjiacan, 2026-10-09)
- URL 上传完成后支持按需计算校验值：在已完成条目内勾选 MD5/SHA1/SHA256（可多选）后一键计算，结果内联展示并支持单项/整体复制，供用户执行完整性校验。新增接口 `POST /api/v1/web/uploads/url-tasks/:taskId/checksum`，服务端单次流式读取按所选算法并行计算，结果仅返回前端、不落库。(hyjiacan, 2026-10-09)

### 更改

- **数据库日志窗口合并**：API Key 调用审计（`api_key_call_logs`）与安全事件（`security_events`）不再逐条落库——同一 1 分钟窗口内签名一致的记录合并为一行，新增 `dedup_key`（唯一索引）、`repeat_count`、`last_seen_at` 字段，索引由 `appmeta.RunOnce` 的 v8 门控补建；列表新增「次数」列，时间列悬停显示末次发生时间，统计口径（调用量、拒绝率、平均耗时、事件总数、趋势与 Top）全部按重复次数加权，分页仍按合并行数。历史数据保持原样（`dedup_key` 为空的旧行不参与合并），升级后首次启动自动 `AutoMigrate` 补列。(hyjiacan, 2026-12-02)
- **MCP 改为非流式**：`/api/v1/mcp` 关闭 SSE 监听流（`mcpserver.WithDisableStreaming`）——`POST` 响应恒为单个 `application/json`，`GET` 按规范返回 `405`，`DELETE` 在无状态模式下无实际动作。服务端本就不发送通知/sampling/roots，长连接只白占连接与 goroutine，还会在调用审计/访问日志里表现为「耗时数秒至数分钟」的假慢请求，并容易被反向代理空闲超时切断而引发客户端周期性重连。客户端（Claude Desktop、Cursor 等）收到 405 会静默放弃监听，工具调用不受影响。(hyjiacan, 2026-12-02)
- **前端构建移除 legacy 产物**：删除 `@vitejs/plugin-legacy`（含 `modernPolyfills`），主应用与 scalar 文档页统一 `build.target: 'es2020'` / `cssTarget: 'chrome90'`，`server/web` 产物由 218 文件 / 4.98MB 降至 141 文件 / 2.47MB；老旧浏览器不再有编译期兜底，改由 `ui/index.html` 内联守卫（能力探测 / `nomodule` / 资源与脚本错误 / 15s 看门狗）提示后跳转 `/lite`。(hyjiacan, 2026-12-02)
- **版本号注入与发布流程规范**：构建脚本通过 `-ldflags -X fuzhan/internal/version.Version=<version>` 把发布版本注入二进制，`/api/v1/web/health`、`/api/v1/web/ready` 与 OpenAPI `info.version` 不再硬编码 `1.0.0`，与实际发布版本一致；发布流程（SemVer 版本号、CHANGELOG 定稿、打包、打标签、双远端推送与 Releases 回验）已写入开发指南。(hyjiacan, 2026-11-09)
- **就绪检查移入受保护范围**：`GET /api/v1/ready` 迁移为 `GET /api/v1/web/ready`，改由登录守卫（LoginGate）保护；强制登录开启后未登录访问返回 401，避免就绪探测绕过登录边界。前端页脚健康状态、健康检查 `/api/v1/web/health` 仍保持匿名。(hyjiacan, 2026-10-31)
- **公开选项移除 URL 上传内网放行网段**：公开接口 `GET /api/v1/web/options` 不再返回 `upload.urlUpload.allowedIPRanges`（仅管理员经 `GET/POST /api/v1/web/config` 查看与维护，后端 URL 上传 SSRF 白名单仍按该配置生效），避免把敏感内网网段泄露给匿名调用方。(hyjiacan, 2026-10-31)
- **设置页防浏览器密码自动填充**：LDAP 绑定密码、OAuth2 Client Secret、MySQL/PostgreSQL 密码等输入框统一设置 `autocomplete="new-password"`，相邻用户名/绑定 DN 字段设置 `autocomplete="off"`，从源头阻断密码管理器自动填充误触发「配置变更」提示。(hyjiacan, 2026-10-19)
- **登录与注册日志分离**：认证事件按类型分文件落盘，`auth.login` / `auth.oauth2.login` 写入 `login.log`，`auth.register` 写入 `register.log`，两者不再混入 `app.log`（`access_log: false` 时仍回退写入 `app.log`）。(hyjiacan, 2026-10-16)
- **API 路径按作用域重组**：所有由界面（含管理后台）直接调用的接口统一迁移到 `/api/v1/web/` 前缀下，`/api/v1` 仅保留 `/ready`、`/metrics`、`/cli`、`/webdav` 等非界面渠道；根级 `/download/*path`、`/share/:code`、`/cli`、`/lite` 别名保持不变。前端 API 基址、后端路径解析与 URL 生成、测试与文档已同步更新。(hyjiacan, 2026-10-15)
- `POST /api/v1/web/uploads/url` 改为入队模式：仅校验并落库，立即返回 `taskId`（`status=pending`），由后台队列调度实际传输。(hyjiacan, 2026-10-09)
- URL 上传相关界面文案由「下载」统一改为「上传」；通用上传任务表状态「下载中」改为「上传中」。(hyjiacan, 2026-10-09)
- API 访问日志（`api.log`）不再记录响应到前端的具体数据（移除原 `result` 字段），仅保留请求数据（`request`）与异常消息（`error`），避免业务数据落盘。(hyjiacan, 2026-10-13)

### 修复

- 修复 Open API 批量删除目录时 `child_count` 恒为 0 的问题：索引查询前缀漏了前导 `/`（`file_path` 统一带前导 `/`），`dry_run` 预览的目录影响面与实际不符。(hyjiacan, 2026-12-24)

- 修复未开启强制登录且未登录时，上传弹窗无法选择共享根目录的问题：完整运行时配置接口 `GET /api/v1/web/runtime-config` 改为可选认证（未开启强制登录时匿名可访问，开启后仍由 LoginGate 拦截匿名请求），前端匿名访客启动时一并加载该配置，共享目录列表与 URL 上传/预览等业务开关恢复正常。(hyjiacan, 2026-11-08)
- 修复健康检查 `GET /api/v1/web/health` 匿名泄露运行细节的问题：响应移除 `goVersion`、`goroutines` 与存储目录绝对路径等字段，仅保留 `healthy`/`version`/`checks`/`timestamp`，避免向外暴露 Go 运行时信息与服务器目录结构。(hyjiacan, 2026-10-31)
- 修复 `GET /api/v1/open/v1/openapi.json` 与数据接口安全边界割裂的问题：原先走 `LoginRequiredWhenForced` 守卫但受 OpenAPI 文档功能开关（`open_api.enabled`）整体控制，开启文档时接口匿名可达、与强制登录策略不一致；现文档路由改用独立守卫，强制登录开启且认证模式要求 API Key/JWT 时未认证访问返回 401。(hyjiacan, 2026-10-31)
- 修复保存配置时同 goroutine 自死锁：`SaveConfig` 持有配置写锁期间执行热更新钩子，而钩子内部经 `GetConfig` 再次申请读锁，导致保存请求永久挂起、后续所有读取配置的请求被阻塞；现配置落盘后先释放写锁再执行钩子。(hyjiacan, 2026-10-19)
- 修复 URL 上传开始后左下角仍停留在「正在准备下载...」、状态提示不更新的问题。(hyjiacan, 2026-10-09)
- 修复上传弹窗底部提示区在超长错误信息（如多次超时后含完整 URL 的网络错误）下撑破弹窗底部的问题：错误文本改为自动换行并限高滚动。(hyjiacan, 2026-10-09)
- 修复「上传状态」弹框打开后未默认加载「公共上传」列表的问题（`el-tabs` 缺少 `v-model` 导致默认激活名与页签名不匹配，内容不渲染）。(hyjiacan, 2026-10-09)
- 修复「上传状态」弹框在弹框打开期间不刷新、导致新提交的 URL 上传任务不显示的问题：任务表新增 `visible` 监听，弹框打开时重新拉取列表。(hyjiacan, 2026-10-09)
- 修复 `POST /api/v1/web/uploads/url` 未挂 `AuthOptional` 导致登录用户提交的 URL 任务 `user_id` 未落库、在「上传状态」中归属识别异常的问题。(hyjiacan, 2026-10-09)
- 修复 `GET /api/v1/web/uploads/url-task/:taskId` 未挂 `AuthOptional` 且缺少任务归属校验，导致任务进度可被任意调用方按 ID 读取的问题；现与列表/取消/重试/删除/校验值等接口一致，仅任务归属者可访问。(hyjiacan, 2026-10-09)
- 修复临时文件 URL 上传完成后未回写最终文件路径（`target_path`）导致后续校验值计算找不到文件的问题。(hyjiacan, 2026-10-09)
- 修复 API 访问日志在大请求体（如保存配置，>2KB）下脱敏失效导致密钥明文落盘的问题：日志不再截断请求/响应体，解析失败时按字段名正则兜底擦除、绝不回退原文，并仅缓存 JSON 响应以避免大文件下载被整体驻留内存。(hyjiacan, 2026-10-10)
- 修复敏感字段匹配过窄导致 `jwt_secret`、`bind_password` 等组合命名密钥漏脱敏的问题（改为包含片段匹配），同时移除过宽的 `key` 匹配避免误伤正常字段。(hyjiacan, 2026-10-10)
- 修复渠道日志管理器指针并发读取的数据竞争，避免热重载/退出时写入已关闭文件（改用 `atomic.Pointer`，先换指针再关闭旧实例）。(hyjiacan, 2026-10-10)
- 修复 5xx 错误日志明文记录查询串中 `token` 的问题（复用统一脱敏）；修复日志 `user_id` 字段恒为空的问题（兼容 JWT 的 UUID 与 API Key 的 ID）。(hyjiacan, 2026-10-10)
- 修复 URL 上传任务状态跃迁非原子：失败重排会复活已取消任务、完成路径会覆盖取消状态；现所有终态写入均加前置状态守卫。(hyjiacan, 2026-10-10)
- 修复取消/删除 URL 上传任务无法真正中断进行中下载的问题（新增按任务可取消 context 与调度器取消注册表）。(hyjiacan, 2026-10-10)
- 修复手动重试 URL 上传任务时误删公共目录中他人同名文件的问题（仅按上传者 IP 归属清理本任务目标）。(hyjiacan, 2026-10-10)
- 修复 URL 上传自动重试无退避、持续失败远端被连续重试打满的问题；为调度热路径 `(status, queued_at)` 新增复合索引。(hyjiacan, 2026-10-10)
- 修复进程重启对账时非续传任务残留半截文件但进度未清零的问题；管理端重试后即时唤醒调度器、删除临时文件不再重复拼接路径。(hyjiacan, 2026-10-10)
- 修复页脚健康状态在首屏最长 8s 内显示「未知」的问题（`store` 无数据时兜底拉取一次）。(hyjiacan, 2026-10-10)
- 统一前端剪贴板复制实现（新增 `utils/clipboard`），非安全上下文（http）自动降级，消除多处重复实现。(hyjiacan, 2026-10-10)

### 移除

- 暂无

## [1.2.0] - 2025-06-11

### 新增

- 支持通过 curl 浏览存储。(hyjiacan, 2025-06-11)
- 支持 PDF 和图片预览。(hyjiacan, 2025-06-09)
- 支持从界面直接输入 URL 下载文件到服务器。(hyjiacan, 2025-04-18)

### 更改

- 更新 `README.md`。(hyjiacan, 2025-06-11)
- 调整 `cli` 接口用法，访问时列出 search 和 list 接口。(hyjiacan, 2025-06-11)
- 优化文件搜索功能，限制最多一次检索 1000 个结果。(hyjiacan, 2025-06-09)
- 优化界面效果。(hyjiacan, 2025-04-18)
- 优化对 IE10 的支持。(hyjiacan, 2025-04-18)
- 调整 `config.yaml` 文件名为 `fuzhan.yaml`。(hyjiacan, 2025-04-17)

### 修复

- 修复搜索功能中存在的问题。(hyjiacan, 2025-06-09)
- 修复配置文件中限制文件类型未生效的问题。(hyjiacan, 2025-04-19)

### 移除

- 暂无

## [1.1.0] - 2025-04-17

### 新增

- 新增 cli 接口支持。(lujifeng, 2025-04-14)

### 更改

- 调整 README.md，更新 Windows 服务支持部分。(hyjiacan, 2025-04-17)
- 调整上传文件分片大小为 20M。(hyjiacan, 2025-04-16)

### 修复

- 修复删除 `chunks` 目录失败的问题。(hyjiacan, 2025-04-16)
- 修复目录中存在中文项时的兼容性问题。(hyjiacan, 2025-04-16)

### 移除

- 移除 `goversioninfo` 引用，优化服务器。(hyjiacan, 2025-04-17)

## [1.0.0] - 2025-06-11

### 新增

- 实现轻量级文件浏览器的基础功能，包括文件和目录的浏览、文件下载。
- 支持从配置文件 `fuzhan.yaml` 读取服务器配置、根目录和允许的文件类型。
- 实现文件上传功能，支持大文件分片上传和合并。
- 支持从 HTTP/HTTPS URL 下载文件到指定目录。
- 提供命令行搜索和浏览目录的功能。

### 更改

- 初始化日志系统，将日志同时输出到文件和控制台。
- 自动创建默认配置文件，如果配置文件不存在。

### 修复

- 暂无

### 移除

- 暂无
