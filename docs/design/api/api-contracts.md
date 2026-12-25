# API 接口文档

> 本文档由项目扫描自动生成 | 更新时间: 2026-07-22

---

## 目录

- [认证](#认证)
- [公共文件操作](#公共文件操作)
- [分片上传](#分片上传)
- [URL 下载](#url-下载)
- [临时文件](#临时文件)
- [私有存储](#私有存储)
- [通知系统](#通知系统)
- [管理员接口](#管理员接口)
- [数据迁移](#数据迁移)
- [系统配置](#系统配置)
- [健康检查与监控](#健康检查与监控)
- [CLI 接口](#cli-接口)
- [API Key 管理](#api-key-管理)
- [MCP 服务](#mcp-服务)
- [统一响应格式](#统一响应格式)
- [认证中间件](#认证中间件)
- [分片上传状态机](#分片上传状态机)

---

## 认证

| HTTP方法 | 路由 | Handler | 功能描述 | 认证 |
|----------|------|---------|----------|------|
| POST | `/api/v1/web/auth/register` | `auth.Handler.Register` | 用户注册 | 无 |
| POST | `/api/v1/web/auth/login` | `auth.Handler.Login` | 用户登录 | 无 |
| POST | `/api/v1/web/auth/refresh` | `auth.Handler.RefreshToken` | 刷新Token | JWT |
| GET | `/api/v1/web/auth/user` | `auth.Handler.GetCurrentUser` | 获取当前用户 | JWT |
| POST | `/api/v1/web/auth/change-password` | `auth.Handler.ChangePassword` | 修改密码 | JWT |
| GET | `/api/v1/web/auth/identity-confirm` | `auth.Handler.IdentityConfirmStatus` | 查询 OAuth2 同名冲突确认状态 | 无（HttpOnly 票据 Cookie） |
| POST | `/api/v1/web/auth/identity-confirm/bind` | `auth.Handler.BindIdentityConfirm` | 输入本地密码完成绑定并登录 | 无（HttpOnly 票据 Cookie） |
| POST | `/api/v1/web/auth/identity-confirm/create-account` | `auth.Handler.CreateAccountIdentityConfirm` | 创建独立外部账号并登录 | 无（HttpOnly 票据 Cookie） |
| POST | `/api/v1/web/user/auth-bindings/ldap` | `auth.Handler.BindLDAPIdentity` | 自助绑定 LDAP 身份 | JWT（仅本地普通账号） |

- `auth.identity_conflict_mode=admin | self_service`（空值默认 `self_service`）：`self_service` 下 OAuth2 回调遇同名本地普通账号时签发 5 分钟一次性票据（HttpOnly Cookie，随机 32 字节 hex，服务端内存保存），302 到 `/#/oauth2/callback?conflict=1`；`admin` 模式保持拒绝并记录冲突。
- 确认接口 data 为 `{pending, username, auth_type, provider_id, provider_name, external_name, expires_at}`（无票据时仅 `pending=false`；`provider_name` 为展示名，取 `auth.oauth2.provider_name`，未配置回退 `provider_id`）。绑定时本地密码错误最多 5 次后票据失效，成功记 `login_logs.method=oauth2`；创建独立账号的用户名为 `外部用户名@<provider_id|oauth2>`，冲突追加序号，`created_via=oauth2_jit`。
- LDAP 自助绑定请求体为 `{"password":"..."}`，目录密码错误 401、已绑定/身份占用 409、认证源停用或非本地账号 400；成功后 `auth_source=ldap` 且清空本地密码。

### 注册请求

```json
POST /api/v1/web/auth/register
Content-Type: application/json

{
  "username": "string (3-32字符)",
  "password": "string (6-128字符)"
}

// 响应（凭证由 HttpOnly Cookie 下发，响应体不回传 JWT）
{
  "success": true,
  "data": {
    "uuid": "用户UUID",
    "username": "用户名",
    "expiresIn": 86400
  }
}
```

### 登录请求/响应

```json
POST /api/v1/web/auth/login
Content-Type: application/json

{
  "username": "string",
  "password": "string"
}

// 响应（凭证由 HttpOnly Cookie 下发，响应体不回传 JWT）
{
  "success": true,
  "data": {
    "uuid": "用户UUID",
    "username": "用户名",
    "expiresIn": 86400
  }
}
```

---

## 公共文件操作

| HTTP方法 | 路由 | Handler | 功能描述 | 认证 |
|----------|------|---------|----------|------|
| GET | `/api/v1/web/files/list/*path` | `file.Handler.ListDirectories` | 目录列表 | 受强制登录开关控制 |
| GET | `/api/v1/web/files/preview/*path` | `file.PreviewHandler.PreviewFile` | 文件预览 | 受强制登录开关控制 |
| GET | `/api/v1/web/files/preview-chunk` | `file.PreviewHandler.PreviewChunk` | 文本分片预览 | 受强制登录开关控制 |
| GET | `/api/v1/web/files/recent` | `file.RecentHandler.GetRecent` | 最近操作记录（上传/下载/搜索/预览/删除）；支持 `channel` 参数按渠道过滤（web/ftp/webdav/openapi/unknown） | 受强制登录开关控制 |
| GET | `/api/v1/web/files/recent/carousel` | `file.RecentHandler.GetRecentCarousel` | 首页轮播 | 受强制登录开关控制 |
| GET | `/download/*path` | `file.DownloadHandler.DownloadFile` | 文件下载 | 受强制登录开关控制 |
| GET | `/api/v1/web/search/*query` | `file.SearchHandler.SearchFiles` | 文件搜索(SSE) | 受强制登录开关控制 |
| POST | `/api/v1/web/files/rename` | `file.FileHandlers.RenamePublicFileHandler` | 重命名文件 | JWT（上传者IP一致或管理员） |
| POST | `/api/v1/web/files/move` | `file.FileHandlers.MoveFileHandler` | 移动文件 | JWT（上传者IP一致或管理员） |
| DELETE | `/api/v1/web/files/delete` | `file.FileHandlers.DeleteFileHandler` | 删除文件 | JWT（上传者IP一致或管理员） |

> **说明**：「受强制登录开关控制」的接口在 `account.require_login=false`（默认）时匿名可访问；开启后需携带登录令牌（`Authorization: Bearer <token>` 或 HttpOnly Cookie `fuzhan_token`，不支持 `?token=`），未认证返回 `401`。搜索联想、监控、扫描状态、临时文件 `/temp/**` 与私有分享 `/share/:code` 均不再匿名例外。详见 docs/01「13. 强制登录（LoginGate）」。

### 目录列表

```json
GET /api/v1/web/files/list/rootName/subdir

// 响应
{
  "success": true,
  "data": {
    "currentPath": "rootName/subdir",
    "items": [
      {
        "name": "文件名.txt",
        "path": "rootName/subdir/文件名.txt",
        "type": "file",
        "size": 1024,
        "modifiedTime": "2026-07-22T10:00:00Z",
        "downloadCount": 12,
        "canManage": true
      },
      {
        "name": "子目录",
        "path": "rootName/subdir/子目录",
        "type": "directory",
        "size": 0,
        "modifiedTime": "2026-07-22T10:00:00Z",
        "quota": 10737418240,
        "used": 5368709120
      }
    ]
  }
}
```

### 文件搜索 (SSE)

```json
GET /api/v1/web/search/关键词

// SSE 流式响应
event: result
data: {"name":"file.txt","path":"root/file.txt","type":"file","size":1024,"modifiedTime":"..."}

event: result
data: {"name":"file2.txt","path":"root2/file2.txt","type":"file","size":2048,"modifiedTime":"..."}

event: message
data: {"success":true,"message":"搜索完成，共找到 2 个结果","data":[]}

event: done
data: {"total":2,"matched":2}
```

---

## 分片上传

无需认证，支持断点续传（开启强制登录 `account.require_login` 后需携带登录令牌）。

| HTTP方法 | 路由 | Handler | 功能描述 |
|----------|------|---------|----------|
| POST | `/api/v1/web/uploads/sessions` | `file.UploadSessionHandler.CreateSession` | 创建上传会话 |
| GET | `/api/v1/web/uploads/sessions/:id` | `file.UploadSessionHandler.GetSession` | 获取会话状态 |
| POST | `/api/v1/web/uploads/sessions/:id/resume` | `file.UploadSessionHandler.ResumeSession` | 续传 |
| DELETE | `/api/v1/web/uploads/sessions/:id` | `file.UploadSessionHandler.CancelSession` | 取消会话 |
| POST | `/api/v1/web/uploads/chunks` | `file.UploadSessionHandler.UploadChunk` | 上传分片 |
| POST | `/api/v1/web/uploads/finalize` | `file.UploadSessionHandler.FinalizeSession` | 完成上传 |
| POST | `/api/v1/web/uploads/url-tasks` | `file.UploadSessionHandler.UploadFromURL` | 从URL上传（入队，后台队列调度） |
| POST | `/api/v1/web/uploads/url-tasks/probe` | `file.UploadSessionHandler.ProbeURLs` | 批量探测 URL（文件名/大小/存在性/历史） |
| GET | `/api/v1/web/uploads/url-tasks/:id` | `file.UploadSessionHandler.GetURLTask` | URL 上传任务进度 |
| GET | `/api/v1/web/uploads/url-tasks` | `file.UploadSessionHandler.ListURLTasks` | 列出当前用户 URL 上传任务 |
| POST | `/api/v1/web/uploads/url-tasks/:id/cancel` | `file.UploadSessionHandler.CancelURLTask` | 取消任务 |
| POST | `/api/v1/web/uploads/url-tasks/:id/retry` | `file.UploadSessionHandler.RetryURLTask` | 重试任务 |
| POST | `/api/v1/web/uploads/url-tasks/:id/checksum` | `file.UploadSessionHandler.ComputeURLTaskChecksum` | 计算已完成任务的校验值（md5/sha1/sha256 可选） |
| DELETE | `/api/v1/web/uploads/url-tasks/:id` | `file.UploadSessionHandler.DeleteURLTask` | 删除任务 |
| POST | `/api/v1/web/uploads/url-info` | `file.GetFileInfoFromURL` | 获取URL文件信息 |

### 创建会话

```json
POST /api/v1/web/uploads/sessions
Content-Type: application/json

{
  "filename": "example.zip",
  "file_size": 104857600,
  "path": "/share1/subdir",
  "target_type": "regular"
}

// 响应
{
  "success": true,
  "data": {
    "uploadId": 1,
    "chunkSize": 10485760,
    "totalChunks": 10,
    "expiredAt": "2026-07-23T10:00:00Z"
  }
}
```

### 上传分片

```json
POST /api/v1/web/uploads/chunks
Content-Type: multipart/form-data

upload_id: 1
chunk_index: 0
file: <二进制数据>
checksum: xxhash64_hex

// 响应
{
  "success": true,
  "data": {
    "chunkIndex": 0,
    "offset": 0
  }
}
```

### 完成上传

```json
POST /api/v1/web/uploads/finalize
Content-Type: application/json

{
  "upload_id": 1
}

// 响应
{
  "success": true,
  "message": "文件上传完成",
  "data": {}
}
```

---

## URL 上传任务

| HTTP方法 | 路由 | Handler | 功能描述 |
|----------|------|---------|----------|
| GET | `/api/v1/web/uploads/url-tasks` | `file.UploadSessionHandler.ListURLTasks` | 列出当前用户的 URL 上传任务 |
| GET | `/api/v1/web/uploads/url-tasks/:id` | `file.UploadSessionHandler.GetURLTask` | 获取任务进度 |
| POST | `/api/v1/web/uploads/url-tasks/:id/cancel` | `file.UploadSessionHandler.CancelURLTask` | 取消任务 |
| POST | `/api/v1/web/uploads/url-tasks/:id/retry` | `file.UploadSessionHandler.RetryURLTask` | 重试任务 |
| POST | `/api/v1/web/uploads/url-tasks/:id/checksum` | `file.UploadSessionHandler.ComputeURLTaskChecksum` | 计算已完成任务的校验值 |
| DELETE | `/api/v1/web/uploads/url-tasks/:id` | `file.UploadSessionHandler.DeleteURLTask` | 删除任务 |

**说明：** URL 上传任务以后台全局队列执行，并行上限由 `upload.url_upload.max_concurrent` 控制（所有用户共享，默认 2）；失败自动重试由 `upload.url_upload.max_retries` 控制（默认 3，仅超时/5xx/408/429 等可重试错误，重试任务排到队尾）；服务器侧大小硬上限由 `upload.url_upload.max_size` 控制（字节，0=不限，下载实际累计写入超过即中断并清理）；任务持久化于 `url_download_tasks`，进程重启后自动恢复。

**计算校验值：** `POST /api/v1/web/uploads/url-tasks/:id/checksum`，请求体 `{ "algorithms": ["md5", "sha1", "sha256"] }`（`md5`/`sha1`/`sha256` 的任意非空子集），仅对 `completed` 状态任务有效，服务端单次流式读取按所选算法并行计算，返回 `{ "checksums": { "md5": "...", "sha256": "..." } }`，结果仅返回前端供完整性校验、不落库。

---

## 临时文件

基于 IP 访问的临时文件分享。

| HTTP方法 | 路由 | Handler | 功能描述 | 认证 |
|----------|------|---------|----------|------|
| GET | `/api/v1/web/temp/list/*path` | `temp.Handler.ListHandler` | 获取临时文件列表 | IP |
| POST | `/api/v1/web/temp/uploads/sessions` | `temp.Handler.CreateTempSessionHandler` | 创建临时文件上传会话 | IP |
| GET | `/api/v1/web/temp/quota` | `temp.Handler.QuotaHandler` | 查询IP配额 | IP |
| GET | `/api/v1/web/temp/client-ip` | `temp.Handler.ClientIPHandler` | 获取客户端IP | 无 |
| GET | `/api/v1/web/temp/:code` | `temp.Handler.InfoHandler` | 获取文件信息 | 无 |
| GET | `/api/v1/web/temp/:code/download` | `temp.Handler.DownloadHandler` | 下载临时文件 | 无 |
| DELETE | `/api/v1/web/temp/:code` | `temp.Handler.DeleteHandler` | 删除临时文件 | IP |
| PUT | `/api/v1/web/temp/:code/expire` | `temp.Handler.ExtendExpiryHandler` | 延长有效期（1~365 天，仅未过期文件） | IP |

### 临时文件分片上传

| HTTP方法 | 路由 | Handler | 功能描述 |
|----------|------|---------|----------|
| POST | `/api/v1/web/temp/uploads/sessions` | `temp.Handler.CreateTempSessionHandler` | 创建会话 |
| GET | `/api/v1/web/temp/uploads/sessions/:id` | `temp.Handler.GetTempSessionHandler` | 获取状态 |
| POST | `/api/v1/web/temp/uploads/chunks` | `temp.Handler.UploadTempChunkHandler` | 上传分片 |
| POST | `/api/v1/web/temp/uploads/finalize` | `temp.Handler.FinalizeTempUploadHandler` | 完成上传 |

### 临时文件响应

```json
// 响应
{
  "success": true,
  "data": {
    "code": "A1B2C3D4",
    "filename": "file.zip",
    "fileSize": 1024000,
    "expiredAt": "2026-07-19T10:00:00Z",
    "downloadUrl": "/api/v1/web/temp/A1B2C3D4/download"
  }
}
```

---

## 私有存储

需要 JWT 认证。

| HTTP方法 | 路由 | Handler | 功能描述 |
|----------|------|---------|----------|
| GET | `/api/v1/web/private/files/*path` | `file.PrivateStorageHandler.List` | 获取文件列表 |
| GET | `/api/v1/web/private/quota` | `file.PrivateUploadHandler.QuotaHandler` | 获取配额 |
| DELETE | `/api/v1/web/private/files/:code` | `file.PrivateStorageHandler.Delete` | 删除文件 |
| GET | `/share/:code` | `file.PrivateStorageHandler.Download` | 下载分享文件（支持 `preview=true` 内联预览） |

### 私有存储分片上传

| HTTP方法 | 路由 | Handler | 功能描述 |
|----------|------|---------|----------|
| POST | `/api/v1/web/private/uploads/sessions` | `file.PrivateUploadHandler.CreateSession` | 创建会话 |
| GET | `/api/v1/web/private/uploads/sessions/:id` | `file.PrivateUploadHandler.GetSession` | 获取状态 |
| POST | `/api/v1/web/private/uploads/sessions/:id/resume` | `file.PrivateUploadHandler.ResumeSession` | 续传 |
| DELETE | `/api/v1/web/private/uploads/sessions/:id` | `file.PrivateUploadHandler.CancelSession` | 取消 |
| POST | `/api/v1/web/private/uploads/chunks` | `file.PrivateUploadHandler.UploadChunk` | 上传分片 |
| POST | `/api/v1/web/private/uploads/finalize` | `file.PrivateUploadHandler.FinalizeSession` | 完成 |

---

## 通知系统

| HTTP方法 | 路由 | Handler | 功能描述 | 认证 |
|----------|------|---------|----------|------|
| GET | `/api/v1/web/notifications` | `notification.Handler.GetNotifications` | 获取通知列表 | JWT/Anonymous |
| PUT | `/api/v1/web/notifications/:id/read` | `notification.Handler.MarkAsRead` | 标记已读 | JWT |
| POST | `/api/v1/web/notifications/merge` | `notification.Handler.MergeAnonymous` | 合并匿名通知 | JWT |

---

## 管理员接口

需要 JWT + Admin 角色。

### 用户管理

| HTTP方法 | 路由 | Handler | 功能描述 |
|----------|------|---------|----------|
| GET | `/api/v1/web/admin/users` | `admin.Handler.UsersHandler` | 用户列表 |
| PUT | `/api/v1/web/admin/users/:id/reset-password` | `admin.Handler.ResetPasswordHandler` | 重置密码 |
| POST | `/api/v1/web/admin/users/:id/auth-bindings` | `admin.Handler.BindExternalIdentityHandler` | 绑定外部身份 |
| POST | `/api/v1/web/admin/users/:id/convert-local` | `admin.Handler.ConvertUserToLocalHandler` | 转为本地账号 |
| PUT | `/api/v1/web/admin/users/:id/disabled` | `admin.Handler.SetUserDisabledHandler` | 禁用/启用 |
| DELETE | `/api/v1/web/admin/users/:id` | `admin.Handler.DeleteUserHandler` | 删除用户 |
| GET | `/api/v1/web/admin/identity-conflicts` | `admin.Handler.IdentityConflictsHandler` | 身份冲突列表（默认 pending） |
| POST | `/api/v1/web/admin/identity-conflicts/batch-bind` | `admin.Handler.BatchBindIdentityConflictsHandler` | 批量绑定外部身份 |
| POST | `/api/v1/web/admin/identity-conflicts/batch-ignore` | `admin.Handler.BatchIgnoreIdentityConflictsHandler` | 批量忽略身份冲突 |

- 用户列表支持 `query` / `source` / `created_via` / `identity_state` 过滤（后三者白名单校验），条目新增 `auth_source`、`created_via`、`identity_state`、`provider_name`、`external_id`。
- 重置密码仅允许 `auth_source=local`，外部账号返回 400「请先将该用户转为本地账号」；请求体字段为 `new_password`。
- 绑定外部身份请求体为 `auth_type` / `external_id` / `external_name`，provider 由当前启用配置决定，冲突返回 409；转为本地账号请求体为 `new_password`（8~128 位）。
- 身份冲突列表支持 `status=pending|resolved|all`（默认 pending），条目附带 `suggested_user_uuid` / `suggested_username` / `can_bind`；批量接口请求体为 `{"ids":[...]}`，单次上限 200，批量绑定逐条返回 `{id, username, status, message}`（`bound/skipped/failed`），批量忽略返回实际更新的 `ignored` 条数。
| GET | `/api/v1/web/admin/sessions` | `admin.Handler.SessionsHandler` | 上传会话列表 |
| POST | `/api/v1/web/admin/sessions/cleanup` | `admin.Handler.CleanupSessionsHandler` | 清理会话 |

### 文件管理

| HTTP方法 | 路由 | Handler | 功能描述 |
|----------|------|---------|----------|
| GET | `/api/v1/web/admin/files/list/*path` | `file.Handler.ListDirectories` | 文件列表（含 `download_count`） |
| GET | `/api/v1/web/admin/files/download-records` | `file.Handler.ListDownloadRecords` | 单文件下载记录明细分页（`path` / `record_id` / `page` / `page_size`） |
| POST | `/api/v1/web/admin/files/rename` | `file.Handler.RenameFileHandler` | 重命名 |
| POST | `/api/v1/web/admin/files/move` | `file.Handler.MoveFileHandler` | 移动（文件与目录，目录移动会递归影响子树） |
| POST | `/api/v1/web/admin/files/dir-stats` | `file.Handler.DirStatsHandler` | 统计若干目录下的子目录数/文件数/总大小（移动目录前提示影响范围） |
| DELETE | `/api/v1/web/admin/files` | `file.Handler.DeleteFileHandler` | 删除 |

### URL 下载任务管理

| HTTP方法 | 路由 | Handler | 功能描述 |
|----------|------|---------|----------|
| GET | `/api/v1/web/admin/url-tasks` | `admin.URLDownloadHandler.ListURLTasks` | 任务列表 |
| DELETE | `/api/v1/web/admin/url-tasks/:id` | `admin.URLDownloadHandler.DeleteURLTask` | 删除任务 |

### 在线 IP 统计

| HTTP方法 | 路由 | Handler | 功能描述 |
|----------|------|---------|----------|
| GET | `/api/v1/web/admin/online-ips` | `admin.Handler.OnlineIPs` | 当前在线 IP 列表（含在线时长） |

**说明：** 这里的"在线"与登录状态无关，仅依据最近是否有请求判定。只要某个客户端 IP 在空闲超时（默认 180 秒）内发出过任一元请求即视为在线，距上次请求超过该时长自动离线；超过 24 小时未活动的记录会被清理。

**响应数据：**
```json
{
  "success": true,
  "message": "",
  "data": {
    "online": [
      {
        "ip": "192.168.1.100",
        "firstSeen": "2026-08-28T09:00:00+08:00",
        "lastSeen": "2026-08-28T09:05:00+08:00",
        "onlineSeconds": 300,
        "requestCount": 42,
        "userAgent": "Mozilla/5.0 ...",
        "channels": ["web", "webdav"]
      }
    ],
    "idleTimeoutSeconds": 180,
    "serverTime": "2026-08-28T09:05:00+08:00"
  }
}
```

> `channels` 为该 IP 近期（在线记录保留期内）访问过的渠道集合，取值 `web`/`webdav`/`openapi`，按固定顺序返回；FTP 不经过 HTTP 中间件，不会出现在此处。

> 说明：判断在线时并不校验请求是否【成功】或【已登录】——任何被监控中间件记录的请求都会更新该 IP 的最近活动时间，因此查看本页的管理员自身 IP 通常也会出现在列表中。

### 安全事件管理（管理端）

记录被识别为攻击 / 越权 / 异常请求的风险事件，供管理员分析与处置；同时作为登录强提醒与侧边栏未读红点的数据源。

| HTTP方法 | 路由 | Handler | 功能描述 |
|----------|------|---------|----------|
| GET | `/api/v1/web/admin/security/events` | `security.Handler.ListEvents` | 分页查询（支持过滤） |
| GET | `/api/v1/web/admin/security/events/unread-summary` | `security.Handler.UnreadSummary` | 未读汇总（红点与登录强提醒） |
| POST | `/api/v1/web/admin/security/events/read` | `security.Handler.MarkRead` | 标记已读（按 ID 或全部） |
| GET | `/api/v1/web/admin/security/events/stats` | `security.Handler.Stats` | 统计（级别分布 / 近7日趋势 / TOP IP / TOP 类型 / 近期锁定） |

**列表过滤参数：** `severity`、`event_type`、`client_ip`、`identity`、`result`、`guard`、`query`（目标/路径/请求ID 关键字）、`unread=1`、`from`、`to`（时间范围）及分页 `page` / `page_size`。

**未读汇总响应：**
```json
{
  "success": true,
  "message": "",
  "data": {
    "total": 3,
    "high": 1,
    "recent": [ { "id": 1, "eventType": "auth.locked", "severity": "high", "clientIP": "10.0.0.5", "target": "admin", "path": "/api/v1/web/auth/login", "createdAt": "..." } ]
  }
}
```

### 数据迁移

> 本接口文档无内置数据库迁移/备份接口。浮栈不提供跨引擎数据迁移能力，如需在 SQLite ↔ MySQL ↔ PostgreSQL 之间迁移，请使用外部工具（如 [dbswitch](https://github.com/light-art/dbswitch)）后更新配置中的 `database.driver` / `database.dsn`。

### TLS 证书

| HTTP方法 | 路由 | Handler | 功能描述 |
|----------|------|---------|----------|
| POST | `/api/v1/web/admin/tls/upload` | `admin.Handler.UploadTLSCertificate` | 上传TLS证书 |

---

## 系统配置

| HTTP方法 | 路由 | Handler | 功能描述 | 认证 |
|----------|------|---------|----------|------|
| GET | `/api/v1/web/setup/status` | `setup.Handler.IsInitialized` | 检查初始化状态 | 无 |
| POST | `/api/v1/web/setup/save` | `setup.Handler.SaveConfig` | 保存初始配置 | 无 |
| POST | `/api/v1/web/setup/validate-dir` | `setup.Handler.ValidateDirectory` | 验证目录 | 无 |
| GET | `/api/v1/web/setup/network/interfaces` | `setup.Handler.GetNetworkInterfaces` | 获取网络接口 | 无 |
| GET | `/api/v1/web/setup/default-config` | `setup.Handler.GetDefaultConfig` | 获取默认配置 | 无 |
| GET | `/api/v1/web/config` | `config.Handler.GetConfig` | 获取系统配置 | JWT+Admin |
| POST | `/api/v1/web/config` | `config.Handler.SaveConfig` | 保存系统配置 | JWT+Admin |
| GET | `/api/v1/web/options` | `config.Handler.GetOptions` | 获取公开配置选项 | 无（匿名例外，含 `account.requireLogin`） |
| POST | `/api/v1/web/config/reload` | `config.Handler.ReloadConfig` | 重新加载配置 | JWT+Admin |

---

## 健康检查与监控

| HTTP方法 | 路由 | Handler | 功能描述 | 认证 |
|----------|------|---------|----------|------|
| GET | `/api/v1/web/health` | `health.Handler.Health` | 健康检查 | 无 |
| GET | `/api/v1/web/ready` | `health.Handler.Ready` | 就绪检查 | 强制登录开启后需认证 |
| GET | `/api/v1/web/monitor/metrics` | `PrometheusHandler()` | Prometheus指标 | 无 |
| GET | `/api/v1/web/monitor/storage` | `monitor.Handler.Storage` | 存储统计 | 无 |
| GET | `/api/v1/web/monitor/access` | `monitor.Handler.Access` | 访问统计 | 无 |
| GET | `/api/v1/web/monitor/keywords` | `monitor.Handler.Keywords` | 常用搜索词 | 无 |
| GET | `/api/v1/web/monitor/recent` | `monitor.Handler.RecentKeywords` | 最近搜索词 | 无 |
| GET | `/api/v1/web/monitor/rankings` | `monitor.Handler.Rankings` | 排行榜 | 无 |
| GET | `/api/v1/web/monitor/hot-downloads` | `monitor.Handler.HotDownloads` | 热门下载排行 | 无 |
| GET | `/api/v1/web/system/shutdown` | `ShutdownHandler` | 关闭服务 | 本地 |

### 行为分析（管理端）

基于 `operation_records` 中**公开**文件下载（`action=download/download-by-hash`）记录聚合，`from`/`to` 为 RFC3339，缺省近 30 天。
分析层统一按公共来源（`source_type=public` 或空）过滤，私有/临时下载记录不在口径内。

| HTTP方法 | 路由 | Handler | 功能描述 | 认证 |
|----------|------|---------|----------|------|
| GET | `/api/v1/web/admin/behavior-analytics/summary` | `behavioranalytics.Handler.SummaryHandle` | 区间总览（成功/文件数/IP/用户/体积/失败） | JWT+Admin |
| GET | `/api/v1/web/admin/behavior-analytics/trend` | `behavioranalytics.Handler.TrendHandle` | 下载趋势（granularity=day/week/month，可选 id 单文件） | JWT+Admin |
| GET | `/api/v1/web/admin/behavior-analytics/top-files` | `behavioranalytics.Handler.TopFilesHandle` | Top 下载文件榜（limit，sort=count/spread，含独立IP/扩散比） | JWT+Admin |
| GET | `/api/v1/web/admin/behavior-analytics/sources` | `behavioranalytics.Handler.SourcesHandle` | 来源分布（by=ip/user/channel，limit） | JWT+Admin |
| GET | `/api/v1/web/admin/behavior-analytics/failures` | `behavioranalytics.Handler.FailuresHandle` | 失败原因分布（limit） | JWT+Admin |
| GET | `/api/v1/web/admin/behavior-analytics/file` | `behavioranalytics.Handler.FileDetailHandle` | 单文件明细（id，趋势+IP/用户/渠道拆分） | JWT+Admin |
| GET | `/api/v1/web/admin/behavior-analytics/heatmap` | `behavioranalytics.Handler.HeatmapHandle` | 时段热度分布（周几×24小时，weekday=1..7 周一为1） | JWT+Admin |
| GET | `/api/v1/web/admin/behavior-analytics/aggregate` | `behavioranalytics.Handler.AggregateHandle` | 目录/类型聚合（dimension=dir/type，limit） | JWT+Admin |
| GET | `/api/v1/web/admin/behavior-analytics/lifecycle` | `behavioranalytics.Handler.LifecycleHandle` | 生命周期/衰减曲线（自上传第 capDays 天，上限90，关联权威索引表上传时间） | JWT+Admin |

### 存储统计响应

```json
GET /api/v1/web/monitor/storage

{
  "success": true,
  "data": {
    "totalSpace": 107374182400,
    "usedSpace": 53687091200,
    "freeSpace": 53687091200,
    "roots": [
      {
        "name": "share1",
        "path": "/data/share1",
        "total": 107374182400,
        "used": 53687091200,
        "free": 53687091200,
        "quota": 107374182400
      }
    ],
    "temp": {
      "quotaPerIP": 524288000,
      "usedByIP": {
        "192.168.1.100": 104857600
      }
    },
    "private": {
      "usedByUser": {
        "user-uuid-1": 20971520
      }
    }
  }
}
```

---

## CLI 接口

默认匿名可访问；开启强制登录（`account.require_login`）后需携带登录凭证（HttpOnly Cookie `fuzhan_token` 或 `Authorization: Bearer <token>`，不支持 `?token=`），未认证返回 `401`。可使用 `fuzhan login <用户名> <密码>` 登录并把会话 Cookie 保存到 `~/.fuzhan_cookie`（可用环境变量 `FUZHAN_COOKIE_FILE` 覆盖）。安装/升级脚本 `install.sh`、`fuzhan.sh` 为匿名例外。

| HTTP方法 | 路由 | Handler | 功能描述 |
|----------|------|---------|----------|
| GET | `/api/v1/cli` | `cli.Handler.HandleCli` | CLI通用入口 |
| GET | `/api/v1/cli/search/*query` | `cli.Handler.CliSearch` | CLI搜索 |
| GET | `/api/v1/cli/list/*path` | `cli.Handler.CliList` | CLI列表 |

---

## API Key 管理

需要管理员角色。

| HTTP方法 | 路由 | Handler | 功能描述 |
|----------|------|---------|----------|
| GET | `/api/v1/web/api-keys` | `auth.APIKeyHandler.List` | 列出 API Keys |
| POST | `/api/v1/web/api-keys` | `auth.APIKeyHandler.Create` | 创建 API Key |
| GET | `/api/v1/web/api-keys/:id` | `auth.APIKeyHandler.Get` | 查询 API Key 详情 |
| PUT | `/api/v1/web/api-keys/:id` | `auth.APIKeyHandler.Update` | 编辑 API Key 属性（立即生效） |
| PUT | `/api/v1/web/api-keys/:id/status` | `auth.APIKeyHandler.UpdateStatus` | 启用/禁用 API Key |
| DELETE | `/api/v1/web/api-keys/:id` | `auth.APIKeyHandler.Delete` | 删除 API Key |

### 创建 API Key

```json
POST /api/v1/web/api-keys
Content-Type: application/json

{
  "name": "my-app-key",
  "user_id": 1,
  "scopes": "open_api:reader,open_api:writer",
  "allowed_paths": "/docs\n/docs/public",
  "allowed_ips": "192.168.1.10\n10.0.0.0/8",
  "expires_in": 86400  // 秒，0 表示不过期
}

// allowed_paths：允许操作的公开目录路径，换行或逗号分隔；留空或 * 表示所有路径。
// 配置为目录时包含其所有子路径；越界操作返回 403，列表/搜索/重复文件查询会自动裁剪。
// allowed_ips：允许调用该 Key 的来源 IP / IP 段（CIDR），换行或逗号分隔；留空或 * 表示不限制来源 IP。
// 单个 IPv4/IPv6 会规范化为 /32、/128；来源不在白名单内时返回 401。

// 响应
{
  "success": true,
  "data": {
    "id": "key-uuid",
    "name": "my-app-key",
    "key": "ls_api_xxxxxxxxxxxxxx",  // 仅返回一次
    "createdAt": "2026-07-22T10:00:00Z",
    "expiresAt": "2026-07-23T10:00:00Z"
  }
}
```

---

## MCP 服务

基于 Open API 提供的 [Model Context Protocol](https://modelcontextprotocol.io) 服务，供 AI 客户端（Claude Desktop、Cursor 等）直接操作文件与管理系统。

| 项目 | 说明 |
|------|------|
| 端点 | `/api/v1/mcp`（同时注册空路径与 `/*path`，兼容客户端尾斜杠） |
| 传输 | 仅 streamable-HTTP，**非流式**（见下方说明），方法 `POST` / `GET` / `DELETE` |
| 功能开关 | `mcp.enabled`（与 `open_api.enabled` 独立，保存后热生效，关闭时返回 404） |
| 鉴权 | 完全复用 Open API：`open_api.auth_mode`、IP 访问控制、频率限制、API Key scope 与允许路径 |
| 响应信封 | **不使用**统一响应信封（裸 JSON-RPC 由 mcp-go 直接写出） |

> 任何模式都不允许匿名访问：未开启强制登录时也必须携带 API Key 或已登录 Web 会话。

**非流式说明**：服务端不发送任何服务端主动消息（工具变更通知已关闭），因此不提供 SSE 监听流——
`POST` 响应恒为单个 `application/json`；`GET` 按规范返回 `405 Method Not Allowed`（客户端应静默放弃监听，不影响工具调用）；`DELETE` 在无状态模式下无实际动作，返回成功。

### 客户端接入示例

```json
{
  "mcpServers": {
    "lightshare": {
      "url": "http://127.0.0.1:8888/api/v1/mcp",
      "headers": {
        "Authorization": "Bearer <keyId>:<secret>"
      }
    }
  }
}
```

- 凭证格式与 Open API 一致：`Authorization: Bearer <keyId>:<secret>`（API Key）或 `Authorization: Bearer <jwt>`（Web 会话）。
- HTTP 条目通常只需 `url` 与 `headers`；部分客户端对未知字段校验较严（`additionalProperties: false`），有 `url` 即按 HTTP 传输处理，无需额外声明类型。
- 配置文件位置与字段名因客户端而异，请以对应客户端的 MCP 配置文档为准。

### 工具清单（25 个）

| 分组 | 工具 | 所需权限 |
|------|------|----------|
| 文件操作 | `files_list`、`files_search`、`files_info`、`files_exists`、`files_duplicates` | 对应 `open_api:files:*` 读类 scope |
| 文件操作 | `files_rename`、`files_delete` | 对应写类 / 删除类 scope |
| 批量能力 | `files_export`、`files_stats`（只读） | `open_api:reader`（兼容 `writer`） |
| 批量能力 | `files_batch_move` | `open_api:files:rename` |
| 批量能力 | `files_batch_delete` | `open_api:files:delete` / `open_api:files:delete_dir`（按目标类型） |
| 批量能力 | `files_batch_notes` | `open_api:files:notes` |
| 程序管理 | `admin_system_stats`、`admin_index_scan`、`admin_list_users`、`admin_list_tasks`、`admin_get_task`、`admin_cancel_task` | 管理员 Web 会话（`role=admin`） |
| 程序管理 | `admin_api_key_list`、`admin_api_key_create`、`admin_api_key_set_status`、`admin_api_key_delete` | 管理员 Web 会话（`open_api:admin` 不可授予 API Key） |
| 接入支持 | `openapi_spec`（按 `path_prefix` 裁剪）、`openapi_scopes`、`openapi_integration_guide` | 任意有效凭证 |

- 工具在进程内通过 `openapi.InvokeHandler` 复用既有 handler，不产生额外 HTTP 往返，scope 与允许路径校验与 Open API 完全一致。
- API Key 无法调用 `admin_*` 工具（`open_api:admin` 不可授予 Key），需用管理员 Web 会话的 JWT。
- 文件上传与二进制下载**不**提供 MCP 工具（大文件与流式内容不适合 JSON-RPC）。

### 批量能力（整理与分类）

AI 客户端可用「只读导出 → 局部统计 → 预览 → 执行」的流程重组目录，不需要读取文件内容，也不引入额外的分类字段（分类通过目录结构表达）。

| Open API 路由 | 说明 | 关键约束 |
|---|---|---|
| `GET /api/v1/open/files/export` | 一次性返回目录下全部后代元数据（含备注、下载次数），不分页，逐条流式输出 | 默认 5000 条、最多 50000 条，超出置 `truncated=true` |
| `GET /api/v1/open/files/stats` | 对象/文件/目录数量、总大小、扩展名分布、最大与最近文件 | 扩展名分布最多 20000 行扫描、前 50 项分组；结果进程内缓存 60s |
| `POST /api/v1/open/files/batch/move` | 批量移动到同一目标目录（保持名称，支持文件与目录；目录按整棵子树移动） | 单批 ≤500，逐条独立成败；`dry_run` 默认 `true` |
| `POST /api/v1/open/files/batch/delete` | 批量删除文件/目录（目录递归） | 单批 ≤500；`dry_run` 默认 `true`，目录额外返回 `child_count` |
| `POST /api/v1/open/files/batch/notes` | 批量写备注（可用作分类标签） | 单批 ≤500；`mode=replace/append`，备注 ≤4096 字符 |

- 所有批量接口的路径都受 API Key `allowed_paths` 约束，越界条目单独失败而不中断整批。
- 批量写接口**不做整体事务**：单条失败只体现在该条的 `ok=false` / `error` 中，其余条目照常执行。
- 删除走服务层真实删除（无回收站），因此默认 `dry_run=true`，需显式传 `dry_run=false` 才执行。

---

## 统一响应格式

```json
// 成功
{
  "success": true,
  "message": "操作成功",
  "data": {}
}

// 失败
{
  "success": false,
  "message": "错误信息",
  "details": {}
}
```

---

## 认证中间件

| 中间件 | 说明 |
|--------|------|
| `AuthRequired()` | 需要有效JWT Token |
| `AuthOptional()` | 可选认证（有Token解析但不强制） |
| `LoginGate(whiteList...)` | 强制登录闸门：开启 `account.require_login` 后拦截未认证请求，白名单命中者匿名放行（认证入口、`/setup/`、`/temp/`、`/share/:code`、`/options`、健康检查、搜索联想、CLI 脚本等） |
| `RequireAdmin()` | 需要管理员角色 |
| `APIKeyAuth()` | 需要有效的 API Key |
| `TokenRefreshMiddleware()` | 自动刷新即将过期的Token |
| `AuditMiddleware()` | 审计日志记录 |
| `ResponseWrapperMiddleware()` | 统一响应格式 |
| 用户禁用检查 | 认证时检查 Disabled 字段 |

---

## 分片上传状态机

```
                    ┌─────────────┐
                    │   pending   │
                    └──────┬──────┘
                           │ 创建会话
                           ▼
                    ┌─────────────┐
              ┌─────│ in_progress │─────┐
              │     └─────────────┘     │
              │           │             │
   上传分片    │           │  会话过期   │
              │           ▼             │
              │    ┌─────────────┐      │
              │    │   expired   │      │
              │    └─────────────┘      │
              │                         │
              │     ┌─────────────┐     │
              └────►│  cancelled  │◄────┘
                    └─────────────┘
                           │
                    完成上传 (finalize)
                           │
                    ┌─────────────┐
                    │  completed  │
                    └─────────────┘
```