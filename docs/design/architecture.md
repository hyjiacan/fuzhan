# 架构文档

> 本文档由项目扫描自动生成 | 更新时间: 2026-07-22

---

## 目录

- [项目概述](#项目概述)
- [技术栈](#技术栈)
- [架构模式](#架构模式)
- [目录结构](#目录结构)
- [核心模块](#核心模块)
- [数据流](#数据流)
- [数据库访问规范](#数据库访问规范)
- [安全机制](#安全机制)
- [部署架构](#部署架构)

---

## 项目概述

**浮栈 (Light Share)** 是一个轻量级文件分享工具，采用 Go + Vue 3 构建。

### 主要特性

- 跨平台支持：Windows / Linux 提供官方发布包（amd64），Windows 386/arm64、Linux 386/arm64、macOS amd64/arm64 可从源码编译
- 公共文件浏览、搜索、下载
- 临时文件分享（基于访问码，无需登录）
- 私有存储（需注册登录）
- 分片上传 + 断点续传（支持 xxh3 校验）
- URL 下载任务（支持断点续传）
- 内置 FTP/FTPS 服务器
- WebDAV 服务器（支持外部应用访问）
- 文件预览（文本分块/图片/PDF）
- 管理员后台（用户管理、文件管理、监控）
- JWT 认证 + 自动 token 刷新 + 用户禁用检查
- API Key 认证（外部集成）
- LDAP 认证（企业目录）
- OAuth2 / OIDC 外部认证（授权码模式，对接外部统一认证系统）
- RBAC 权限控制
- 数据迁移说明（SQLite ↔ MySQL ↔ PostgreSQL 使用外部工具如 dbswitch）
- OpenAPI 文档
- Prometheus 监控指标
- 系统监控（存储/访问/关键词/热门排名）
- 配置热重载
- 服务安装（systemd/sc/launchd）
- 最近操作记录与通知系统

---

## 技术栈

### 后端 (server/)

| 技术 | 版本 | 用途 |
|------|------|------|
| Go | 1.26.0 | 后端语言 |
| Gin | v1.11.0 | HTTP 框架 |
| GORM | v1.30.0 | ORM |
| SQLite/MySQL/PostgreSQL | - | 数据库 |
| JWT | v5.2.1 | 认证 |
| Zap | v1.27.0 | 日志 (lumberjack 轮转) |
| Prometheus | v1.19.1 | 监控 |
| ftpserverlib | v0.32.0 | FTP 服务器 |
| xxh3 (zeebo/xxh3) | v1.1.0 | 分片校验 |
| go-playground/validator | v10.27.0 | 参数验证 |
| bcrypt (golang.org/x/crypto) | - | 密码哈希 |

### 前端 (ui/)

| 技术 | 版本 | 用途 |
|------|------|------|
| Vue | 3.5.24 | 前端框架 |
| Vite | 7.2.4 | 构建工具 |
| Element Plus | 2.4.4 | UI 组件库 |
| Vue Router | 4.5.0 | 路由 (Hash 模式) |
| Axios | 1.17.0 | HTTP 客户端 |
| Less | 4.2.2 | CSS 预处理器 |
| hash-wasm | 4.12.0 | 分片 xxhash 校验 |

---

## 架构模式

采用 **分层架构**：

```
┌─────────────────────────────────────────┐
│           前端 (Vue 3 + Element Plus)      │
│         SPA (Hash 路由模式)              │
└─────────────────────────────────────────┘
                    │
                    ▼ HTTP/REST
┌─────────────────────────────────────────┐
│         后端 (Go + Gin)                  │
│  ┌─────────────────────────────────────┐│
│  │         Router & Handlers           ││
│  │  auth, file, temp, upload, admin,   ││
│  │  notify, monitor, preview, setup... ││
│  └─────────────────────────────────────┘│
│                    ▼                    │
│  ┌─────────────────────────────────────┐│
│  │         Services (业务逻辑)          ││
│  │  auth, file, search, cleanup,       ││
│  │  upload, admin, monitor  ││
│  └─────────────────────────────────────┘│
│         │                │              │
│         ▼                ▼              │
│  ┌───────────┐    ┌─────────────┐      │
│  │ GORM 模型  │    │ 文件系统 /  │      │
│  │ (数据库)   │    │ FTP/WebDAV │      │
│  └───────────┘    └─────────────┘      │
│         │                               │
│         ▼                               │
│  ┌─────────────────────────────────────┐│
│  │      SQLite / MySQL / PostgreSQL    ││
│  └─────────────────────────────────────┘│
└─────────────────────────────────────────┘
                    │
        ┌───────────┼───────────┐
        ▼           ▼           ▼
┌───────────────┐ ┌───────────┐ ┌───────────┐
│  文件系统存储  │ │  FTP 服务器│ │ WebDAV    │
│  (共享目录)    │ │ (port 2121)│ │ (port 0)  │
└───────────────┘ └───────────┘ └───────────┘
```

### 生命周期管理

后端使用 **context cancellation + hot-restart loop** 模式：
- 收到 SIGINT/SIGTERM 时触发优雅关闭
- HTTP 服务 Shutdown + worker goroutine 等待
- 关闭超时（默认 30s）强制退出
- 配置文件变更时自动热重启

---

## 目录结构

```
fuzhan/
├── server/                    # Go 后端
│   ├── main.go               # 程序入口（含 worker 生命周期 + 热重启）
│   ├── bootstrap.go          # 依赖装配与启动引导
│   ├── router.go             # 路由装配
│   ├── go.mod / go.sum       # 依赖
│   │
│   ├── cmd/xxh3sum/          # xxhash 命令行工具
│   │
│   ├── internal/             # 核心应用代码
│   │   ├── access/           # 访问协议
│   │   │   ├── ftp/          # FTP 虚拟文件系统
│   │   │   └── webdav/       # WebDAV 服务器
│   │   │
│   │   ├── admin/            # 管理员模块
│   │   │   ├── handler.go    # 管理员处理器
│   │   │   ├── service.go    # 管理服务
│   │   │   └── url_download_handler.go # URL 下载任务管理
│   │   │
│   │   ├── appconfig/        # 应用配置
│   │   │   ├── config.go     # 配置结构体
│   │   │   ├── database.go   # 数据库连接
│   │   │   ├── dto.go        # DTO 定义
│   │   │   ├── validator.go  # 配置验证
│   │   │   └── writer.go     # 配置写入
│   │   │
│   │   ├── auth/             # 认证模块
│   │   │   ├── handler.go    # 认证处理器
│   │   │   ├── api_key.go    # API Key 认证
│   │   │   ├── ldap.go       # LDAP 认证
│   │   │   ├── oauth2.go     # OAuth2 / OIDC 外部认证
│   │   │   └── rbac.go       # RBAC 权限控制
│   │   │
│   │   ├── cli/              # CLI 模块
│   │   │   ├── cli.go        # CLI 主逻辑
│   │   │   └── handler.go    # CLI 处理器
│   │   │
│   │   ├── config/           # 配置模块
│   │   │   ├── config.go     # Config 结构体
│   │   │   ├── store.go      # 配置存储
│   │   │   ├── handler.go    # 配置处理器
│   │   │   └── binding_example.go
│   │   │
│   │   ├── constants/        # 常量定义
│   │   │   └── context_keys.go # Gin Context Key
│   │   │
│   │   ├── file/             # 文件操作模块
│   │   │   ├── handler.go    # 文件处理器
│   │   │   ├── download.go   # 下载处理器
│   │   │   ├── search.go     # 搜索（SSE 流式）
│   │   │   ├── preview.go    # 文件预览
│   │   │   ├── private.go    # 私有存储
│   │   │   ├── upload.go     # 分片上传
│   │   │   ├── recent.go     # 最近上传
│   │   │   ├── base.go       # 基础处理器
│   │   │   ├── legacy.go     # 遗留代码
│   │   │   ├── storage.go    # 存储服务
│   │   │   └── temp_upload.go # 临时文件上传
│   │   │
│   │   ├── ftp/              # FTP 服务器模块
│   │   │
│   │   ├── health/           # 健康检查
│   │   │   └── handler.go
│   │   │
│   │   ├── index/            # 文件索引服务
│   │   │
│   │   ├── middleware/       # Gin 中间件
│   │   │   ├── auth.go       # JWT 认证 + 用户禁用检查
│   │   │   ├── audit.go      # 审计日志
│   │   │   ├── monitoring.go # Prometheus
│   │   │   ├── response_wrapper.go # 统一响应
│   │   │   ├── token_refresh.go # Token 自动刷新
│   │   │   └── security.go   # 安全头
│   │   │
│   │   ├── models/           # 数据模型
│   │   │   ├── user.go       # User
│   │   │   ├── temp_file.go  # TempFile
│   │   │   ├── upload.go     # UploadSession, UploadedChunk, UploadRecord
│   │   │   ├── file.go       # 文件相关
│   │   │   ├── url_download_task.go # URLDownloadTask
│   │   │   ├── api_key.go    # ApiKey
│   │   │   └── notification.go
│   │   │
│   │   ├── monitor/          # 系统监控
│   │   │   ├── handler.go    # 监控处理器
│   │   │   └── metrics.go    # Prometheus 指标
│   │   │
│   │   ├── notification/     # 通知系统
│   │   │   ├── handler.go    # 通知处理器
│   │   │   └── service.go    # 通知服务
│   │   │
│   │   ├── openapi/          # OpenAPI 支持
│   │   │   ├── spec.go       # OpenAPI 规范
│   │   │   ├── stats_handler.go # 统计处理器
│   │   │   └── middleware.go # OpenAPI 中间件
│   │   │
│   │   ├── repositories/     # 数据访问层
│   │   │   ├── upload_repo.go
│   │   │   └── url_download_task_repo.go
│   │   │
│   │   ├── resource/         # 服务器资源监控
│   │   │   ├── collector.go  # 采样/历史采集与 SSE 广播
│   │   │   ├── hardware.go   # 硬件配置采集（CPU/内存/磁盘/网卡）
│   │   │   ├── handler.go    # 快照/历史/SSE 端点
│   │   │   └── types.go      # 数据结构
│   │   │
│   │   ├── resources/        # 嵌入资源
│   │   │   ├── embed.go      # 资源嵌入
│   │   │   ├── cli_help.txt
│   │   │   ├── systemd.service.txt
│   │   │   └── launchd.plist.txt
│   │   │
│   │   ├── router/           # 路由配置
│   │   │   └── router.go     # Gin 路由设置
│   │   │
│   │   ├── services/         # 业务服务层
│   │   │   ├── auth_service.go
│   │   │   ├── file_service.go
│   │   │   ├── search_service.go
│   │   │   ├── download_service.go
│   │   │   ├── admin_service.go
│   │   │   ├── temp_file_service.go
│   │   │   ├── upload_utils.go
│   │   │   ├── disk_space_*.go  # 平台磁盘空间
│   │   │   ├── prealloc_*.go    # 文件预分配
│   │   │   └── (services 其余包)
│   │   │
│   │   ├── setup/            # 初始化向导
│   │   │   └── handler.go
│   │   │
│   │   ├── temp/             # 临时文件
│   │   │   ├── model.go
│   │   │   └── service.go
│   │   │
│   │   └── utils/            # 工具函数
│   │       ├── logger.go     # Zap 日志
│   │       ├── path_utils.go
│   │       ├── file_utils.go
│   │       ├── url_validator.go
│   │       ├── http_utils.go
│   │       ├── metrics.go
│   │       ├── preview_utils.go
│   │       ├── asset_utils.go
│   │       ├── pathpolicy/   # 路径策略
│   │       └── service/      # 服务安装
│   │
│   ├── pkg/                  # 公共包
│   │   ├── jwt/              # JWT 工具
│   │   ├── pathutils/        # 路径工具
│   │   ├── response/         # 响应工具
│   │   └── xxh3/             # xxh3 实现
│   │
│   ├── integration/          # 集成测试
│   │
│   └── web/                  # 嵌入的前端资源
│       ├── index.html
│       └── assets/
│
└── ui/                       # Vue 3 前端
    ├── src/
    │   ├── main.js           # 入口
    │   ├── App.vue           # 根组件
    │   ├── api/index.js      # Axios + API 模块
    │   ├── assets/           # 静态资源
    │   ├── components/
    │   │   ├── common/       # 通用组件
    │   │   ├── file/         # 文件组件
    │   │   ├── upload/       # 上传组件
    │   │   ├── settings/     # 设置组件
    │   │   ├── setup/        # 初始化组件
    │   ├── views/            # 页面 (13+)
    │   ├── router/index.js   # 路由
    │   ├── store/index.js    # 状态管理
    │   ├── composables/      # 组合式函数
    │   ├── config/           # 配置
    │   ├── plugins/          # 插件
    │   ├── styles/           # 样式
    │   └── utils/            # 工具
    ├── public/               # 静态资源
    ├── package.json
    └── vite.config.js
```

---

## 核心模块

### 1. 认证模块

- **JWT Token**: HS256 算法，24小时有效期
- **API Key**: 外部集成认证，支持 IP 限制
- **LDAP**: 企业目录集成
- **OAuth2 / OIDC**: 对接外部统一认证系统（授权码模式），映射为本地用户
- **自动刷新**: 距过期 < 30 分钟时自动刷新
- **密码**: bcrypt 哈希
- **RBAC**: 基于角色的访问控制（user/admin/api）

### 2. 分片上传模块

```
创建会话 → 上传分片 → 完成上传
   │           │           │
   ▼           ▼           ▼
sessionId   chunkIndex   merge files
           (断点续传)    (原子操作)
```

- 默认分片大小: 10MB
- xxh3 校验和验证
- 预分配文件空间（平台特定实现）
- 支持普通/temp/private 三种目标类型

### 3. URL 下载模块

- 异步下载，支持队列管理
- 支持 HTTP/FTP/FTPS 协议
- 断点续传（服务端检测）
- 通知推送（前端轮询）
- 管理员系统作业

### 4. 临时文件模块

- 基于访问码（8位）的无认证分享
- 支持过期时间和下载次数限制
- 基于客户端 IP 的配额控制
- SHA256 安全文件名
- 支持分片上传

### 5. 搜索模块

- 并发搜索多个根目录 (goroutine + channel)
- SSE 流式返回结果
- 文件名/扩展名匹配
- 关键词记录统计
- 文件索引加速（可选）

### 6. FTP 服务器

- 内置 FTP 服务器 (ftpserverlib)
- 默认端口 2121
- 可选 TLS 加密
- 匿名访问支持
- 运行时启停控制

### 7. WebDAV 服务器

- 标准 WebDAV 协议支持
- 公共和私有存储访问
- 可配置端口和凭证
- 与外部应用集成

### 8. 文件预览

- MIME 类型自动检测
- 文本文件分段加载（大文件优化）
- 图片内联预览
- PDF 内联预览
- 可配置允许的 MIME 和扩展名

### 9. 数据迁移说明

> 浮栈**不内置**跨数据库引擎的数据迁移/备份/恢复能力。若需在不同引擎之间迁移数据（如 SQLite → MySQL / PostgreSQL），请使用成熟的外部工具，例如 [dbswitch](https://github.com/light-art/dbswitch)。迁移完成后在配置中更新 `database.driver` 与 `database.dsn` 指向新库即可。

### 10. 系统监控

- 存储使用统计（全局 + 根目录级别）
- 访问统计（时间段过滤）
- 热门搜索关键词
- 热门下载排行
- 近期操作追踪
- Prometheus 指标导出

### 11. OpenAPI 支持

- 自动生成 OpenAPI 规范
- 可配置速率限制
- IP 访问控制
- 统计和监控

### 12. 清理服务

- 定时清理过期上传会话 (每1小时)
- 自动清理残留分片文件
- 临时文件过期清理
- 清理任务接入任务记录，可在管理页查看（私有文件永久保存，无过期清理）

### 13. 配置热重载

- 文件系统监听配置变更
- 自动触发 worker 热重启
- 支持动态更新日志级别

### 14. 服务安装

- Windows: sc.exe
- Linux: systemd
- macOS: launchd

> 运行环境的完整支持矩阵（架构、数据库版本、存储后端、浏览器、外部依赖）见[用户手册 - 运行环境支持](../user/user-guide.md#运行环境支持)。

---

## 数据流

### 文件上传流程

```
用户选择文件
     │
     ▼
前端: 计算分片 + xxh3 校验
     │
     ▼
POST /uploads/sessions (创建会话)
     │
     ▼
循环上传分片:
  POST /uploads/chunks (含校验和)
     │
     ▼
POST /uploads/finalize (合并文件 + 原子重命名)
     │
     ▼
返回成功响应
```

### 搜索流程

```
用户输入关键词
     │
     ▼
GET /search/关键词 (SSE)
     │
     ▼
后端: 并发搜索各根目录
     │
 ├─→ /share1/ (goroutine)
 ├─→ /share2/ (goroutine)
 └─→ /share3/ (goroutine)
     │
     ▼
实时返回匹配结果 (channel)
     │
     ▼
前端: 流式渲染结果
```

### URL 下载流程

```
用户提交 URL
     │
     ▼
POST /uploads/url-tasks (创建下载任务)
     │
     ▼
后端异步下载:
 ├─→ HTTP/FTP 下载
 ├─→ 断点续传检测
 └─→ 完成通知
     │
     ▼
前端轮询通知:
 ├─→ 启动后 3s 首次检查
 └─→ 每 10s 后续轮询
```

### 数据迁移流程

> 浮栈不内置跨引擎迁移。如需在 SQLite ↔ MySQL ↔ PostgreSQL 之间迁移，推荐使用外部工具 [dbswitch](https://github.com/light-art/dbswitch) 导出并导入数据，然后在配置（`fuzhan.yaml`）中更新 `database.driver` 与 `database.dsn` 指向新库后重启服务。

---

## 数据库访问规范

浮栈支持 **SQLite / MySQL / PostgreSQL** 三种数据库，所有数据库代码必须同时兼容三者。本节为设计层面的强制约束，编码细则见 [开发指南 - 数据库交互规范](../development/development-guide.md#数据库交互规范)。

### 1. ORM 优先

- 所有数据库交互必须通过 ORM（GORM）完成：使用模型与条件构造器（`Model` / `Where` / `Select` / `Joins` / `Create` / `Save` / `Updates` / `Delete` 等），模型统一提供 `TableName()`。
- 表结构变更统一由模型定义 + `AutoMigrate` 驱动；索引优先用 GORM 索引标签或 `db.Migrator()` 管理。

### 2. 特殊情况（原生 SQL）的准入条件

复杂聚合、批量更新等确需 `db.Exec` / `db.Raw` / `gorm.Expr` 的场景，必须同时满足：

1. **多数据库兼容**：不得使用任一引擎专有语法、函数或类型。典型禁区：
   - `||` 字符串拼接（MySQL 默认解析为逻辑 OR）；
   - 两参数 `TRIM(str, chars)`（MySQL 不支持）；
   - `CAST(x AS TEXT)`（MySQL 需用 `CHAR`）；
   - `CREATE INDEX IF NOT EXISTS`（MySQL 不支持，须改用 Migrator）；
   - 窗口函数（`ROW_NUMBER() OVER (...)` 等，MySQL 5.7 不支持，改用 `GROUP BY` + `MAX(id)`）；
   - 保留字列名的裸引用（如 `read = ?`、`key = ?`，MySQL 语法错误；须交由 ORM 加引号）；
   - 超过索引键长上限的长字符串列直接建索引（MySQL/InnoDB 单键 3072 字节，`varchar(1024)` 需前缀索引，参考 `models.buildCreateIndexSQL`）；
   - 反引号标识符 `` `col` ``（PostgreSQL 不支持）；
   - 其它引擎专有函数（`IFNULL` / `strftime` / `ON CONFLICT` 等）。
2. **参数化绑定**：值一律使用占位符，禁止拼接用户输入。
3. **标识符白名单**：表名取自模型 `TableName()`，列名/排序字段必须来自白名单映射，禁止拼接外部输入。
4. **注释说明**：就近注明无法用 ORM 表达的原因与兼容性依据。

### 3. 数据库迁移

浮栈不内置跨引擎数据迁移能力，SQLite ↔ MySQL ↔ PostgreSQL 之间迁移请使用外部工具（见 [数据迁移说明](#9-数据迁移说明)），迁移后更新 `database.driver` 与 `database.dsn` 即可。

---

## 安全机制

### 路径安全

- 所有文件操作使用 `filepath.Clean()` 规范化路径
- 使用 `IsPathOutOfScope()` 验证路径在允许范围内
- 防止 `../` 等路径遍历攻击
- URL Query 解码后检查路径遍历
- 隐藏绝对路径，仅返回相对路径

### 认证与授权

| 路由类型 | 认证方式 |
|----------|----------|
| 公开浏览 | 无 |
| 临时文件 | 基于 IP |
| 私有存储 | JWT / API Key |
| 管理功能 | JWT + Admin 角色 |
| CLI 接口 | JWT |
| WebDAV | 用户名/密码或 API Key |
| OpenAPI | API Key |

### 中间件链

```
Monitoring → SecurityHeaders → CORS → RequestID → Recovery
                                                        │
                                          AuthRequired/AuthOptional/RequireAdmin
                                                        │
                                               Token Refresh / API Key
                                                        │
                                              Response Wrapper
                                                        │
                                              Audit Log
```

### 安全头

- X-Frame-Options: SAMEORIGIN（防跨站点击劫持，同时允许同源 iframe 嵌入预览）
- X-Content-Type-Options: nosniff
- Content-Security-Policy

### SSRF 防护

- URL 上传验证源 IP
- 支持 CIDR 网段白名单
- 未配置白名单（留空）时采用安全默认，拒绝内网/回环/链路本地/云元数据等保留地址

---

## 部署架构

```
                    ┌─────────────────┐
                    │   反向代理       │
                    │  (Nginx/Caddy)  │
                    └────────┬────────┘
                             │
              ┌──────────────┼──────────────┐
              │              │              │
              ▼              ▼              ▼
        ┌──────────┐  ┌──────────┐  ┌──────────┐
        │ Frontend │  │ Backend  │  │ Backend  │
        │  (静态)   │  │ Server 1 │  │ Server 2 │
        └──────────┘  └────┬─────┘  └────┬─────┘
                           │              │
                           └──────┬───────┘
                                  │
                           ┌──────▼──────┐
                           │  数据库     │
                           │ (SQLite/    │
                           │  MySQL/     │
                           │  PostgreSQL)│
                           └─────────────┘
                                  │
                           ┌──────▼──────┐
                           │  文件存储   │
                           │ (共享目录)  │
                           └─────────────┘
                                  │
              ┌───────────────────┼───────────────────┐
              │                   │                   │
       ┌──────▼──────┐     ┌──────▼──────┐     ┌──────▼──────┐
       │ FTP 服务器  │     │ WebDAV     │     │  CLI 接口   │
       │ (port 2121) │     │ (port 0)   │     │  (JWT)      │
       └─────────────┘     └────────────┘     └─────────────┘
```

**部署形态的环境约束：**

| 形态 | 数据库 / 存储要求 | 说明 |
|------|------------------|------|
| 单实例（默认、官方支持） | SQLite（默认）/ MySQL / PostgreSQL + 本地磁盘 | 单二进制即可运行，无外部依赖 |
| 多实例（上图双 Backend，需自行评估） | 只能用 MySQL / PostgreSQL；SQLite 为单机文件库且带写锁，多实例并发会冲突 | 程序内未实现分布式锁与跨节点缓存失效，元数据/索引/临时文件均以本机 `work_dir` 为准，多实例共享同一 `work_dir` 可能出现索引与清理任务重复执行 |
| 容器 / 虚拟机 | 任意 | 需持久化 `work_dir`（含 `data/`、检索索引、日志），并暴露 HTTP 端口；启用 FTP 时还需映射被动数据端口段 |

**关于上图的 TLS 终结层：** 本程序内置 HTTPS 监听：`server.https.enabled=true` 且证书可用时，在 `server.https.port`（默认 8443，TLS 1.2+）上与 HTTP 共用同一套路由提供服务，证书优先取 `server.tls.cert_file` / `server.tls.key_file`，未配置时使用上传落盘的 `<work_dir>/certs/server.pem` + `server.key`。证书缺失、加载失败或端口占用时仅跳过 HTTPS 并告警，HTTP 不受影响；配置保存后热重启生效。反向代理（Nginx/Caddy/Traefik）终结 TLS 仍是可选方案（关闭内置 HTTPS），并非前置条件。`server.tls` 证书同时被 FTPS（`server.ftps.enabled`）加载。

> 环境支持矩阵（架构、版本、端口、文件系统要求）见[用户手册 - 运行环境支持](../user/user-guide.md#运行环境支持)。
