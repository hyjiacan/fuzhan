# 浮栈 (Fuzhan)

浮栈 (Fuzhan)｜一座文件客栈，纳四方文件，可暂歇，可长驻。

一款开箱即用的文件共享与存储工具：下载解压、启动，用浏览器打开就能搭起自己的文件站——既能对外放文件，也能给自己留一间私密的储物间。

## 仓库地址

- Gitee: https://gitee.com/hyjiacan/fuzhan
- GitHub: https://github.com/hyjiacan/fuzhan

## 版本与发布

项目提供两条版本线，版本号按发布日期命名（`YYYY.MM.DD`，legacy 追加 `-legacy` 后缀）：

| 版本线 | 适用场景 | 发布标签 |
|--------|---------|---------|
| 主版本（推荐） | 较新的 Windows / Linux 系统，功能最全 | `2026.12.30` |
| Legacy（兼容版） | Windows Server 2008 R2、Windows 7 等旧系统 | `2026.12.30-legacy` |

- 发布页：[Gitee Releases](https://gitee.com/hyjiacan/fuzhan/releases) ｜ [GitHub Releases](https://github.com/hyjiacan/fuzhan/releases)（legacy 包请选择带 `-legacy` 后缀的标签）
- 两条版本线功能一致（legacy 不含 MCP），修复同步发布。

## 功能特性

### 文件

- 多共享目录：每个目录独立配额，可单独决定是否允许上传
- 浏览、下载、在线预览（文本、图片、PDF）
- 中文全文搜索：随时检索，结果即时呈现
- 大文件上传：分片上传、断点续传、进度可见
- 从链接上传：把远端的文件直接收进站点
- 重命名、移动、删除，按权限控制

### 分享与存储

- 多种存储位置：本地磁盘、S3 / MinIO / 阿里云 OSS、WebDAV
- 临时分享：无需注册，按 IP 识别，可设有效期、下载后删除、允许重复下载
- 私有空间：注册登录后独享配额，支持私密分享
- 最近上传与热门文件榜单

### 账号与安全

- 注册、登录、找回密码，也可用 LDAP / 企业统一认证（OAuth2/OIDC）登录
- API Key：供外部程序接入，可限制来源 IP / 域名
- 角色权限：管理员与普通用户分权
- 文件类型白名单、过期上传清理、安全事件记录
- 强制登录开关、图形验证码、访问频率限制

### 协议与集成

- FTP / FTPS：给习惯文件管理器的用户留一个入口
- WebDAV：系统文件管理器可直接挂载
- 开放 API：附在线接口文档，可用凭证调用
- MCP：AI 客户端（Claude Desktop、Cursor 等）可直接操作文件与管理系统
- Webhook：文件变动推送到外部系统
- 命令行：搜索、浏览、上传

### 管理与观察

- 管理后台：控制台看板、用户与文件管理、上传任务、系统作业、重复文件识别、操作记录
- 在线日志、IP 统计、资源监控（CPU / 内存 / 磁盘 / 网络）
- 行为分析：访问趋势、时段热度、热门文件、来源分布、失败统计
- 通知中心与系统设置（站点、存储、预览、认证、访问控制等）
- 修改配置后自动生效，无需重启

## 快速开始

1. 到 [Gitee Releases](https://gitee.com/hyjiacan/fuzhan/releases) 或 [GitHub Releases](https://github.com/hyjiacan/fuzhan/releases) 下载对应版本线、对应平台的压缩包
2. 解压后启动：

```bash
# Linux
chmod +x ./fuzhan
./fuzhan
```

```powershell
# Windows
.\fuzhan.exe
```

3. 浏览器访问 `http://localhost:8888`，按提示完成初始化即可使用

发布包提供 Windows 与 Linux 的 64 位版本，其它平台可从源码构建。部署、配置与常见问题见[用户手册](./docs/user/user-guide.md)。

## 文档导航

| 我想... | 查看此文档 |
|---------|-----------|
| **部署、配置与使用** | [用户手册](./docs/user/user-guide.md) |
| **FTP / WebDAV** | [FTP/WebDAV 使用指南](./docs/user/FTP_WEBDAV_GUIDE.md) |
| **评估服务器资源** | [系统配置与资源规划](./docs/user/系统配置与资源规划.md) |
| **二次开发** | [开发指南](./docs/development/development-guide.md) |
| **查看 API** | [API 接口文档](./docs/design/api/api-contracts.md) |
| **了解架构** | [架构文档](./docs/design/architecture.md) |
| **全部文档** | [文档索引](./docs/index.md) |

## 开源协议

本项目基于 [GPLv3](https://www.gnu.org/licenses/gpl-3.0.html) 许可证发布。
