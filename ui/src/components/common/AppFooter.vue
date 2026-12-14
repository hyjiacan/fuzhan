<template>
  <footer class="app-footer">
      <div class="footer-left">
        <button class="link-button" @click="showUploadStatus = true">
          <el-icon><UploadFilled /></el-icon>
          <span>上传状态</span>
        </button>
        <IndexStatusBar />
      </div>
      <div class="footer-right">
          <a href="/lite/">轻量版</a> | 完整版
          <a @click="showHelp = true" class="link-button">帮助</a>
          <span class="divider">•</span>
          <a @click="showAbout = true" class="link-button">关于</a>
          <span class="divider">•</span>
          <a v-if="openApiEnabled" href="/scalar.html" target="_blank" title="OpenAPI 接口文档">API 文档</a>
          <span v-if="openApiEnabled" class="divider">•</span>
          <span>hyjiacan © 2025</span>
        </div>

      <UploadStatusDialog v-model:show="showUploadStatus" />

      <el-dialog v-model="showHelp" title="帮助" width="720px">
          <div class="help-content">
            <el-tabs v-model="activeHelpTab">
              <el-tab-pane label="基本操作" name="basic">
                <h4>文件操作</h4>
                <ul>
                  <li>上传文件：点击"上传文件"按钮或拖拽文件到页面</li>
                  <li>下载文件：点击文件后的"下载"按钮</li>
                  <li>预览文件：点击文件名或"预览"按钮</li>
                  <li>分享文件：右键点击文件选择"分享"</li>
                </ul>
                <h4>临时文件</h4>
                <ul>
                  <li>无需登录即可上传和下载</li>
                  <li>文件到期后自动删除</li>
                  <li>每个 IP 有上传配额限制</li>
                </ul>
              </el-tab-pane>
              <el-tab-pane label="命令行工具 (CLI)" name="cli">
                  <div class="tab-scroll">
                    <p>在终端中直接搜索、浏览和下载文件。当前服务器地址：<code>{{ cliBase }}</code></p>
                    <h4>直接访问（无需安装）</h4>
                    <ul>
                      <li>使用 <code>curl</code> / <code>wget</code> 直接访问服务器地址，会自动返回命令行帮助文本（而非网页）：</li>
                    </ul>
                    <pre><code>curl {{ cliBase }}</code></pre>
                    <ul>
                      <li>直接访问 CLI：<a :href="cliBase + '/cli'" target="_blank">{{ cliBase }}/cli</a></li>
                      <li>下载独立的 fuzhan 脚本：<a :href="cliBase + '/cli/fuzhan.sh'" target="_blank">{{ cliBase }}/cli/fuzhan.sh</a></li>
                    </ul>
                    <h4>安装到 PATH</h4>
                    <p class="cli-install">执行安装脚本，将 fuzhan 安装到用户 PATH 目录，之后可直接使用 fuzhan 命令：</p>
                    <pre><code>bash &lt;(curl -s {{ cliBase }}/cli/install.sh)</code></pre>
                    <p class="cli-install">或先下载再执行：</p>
                    <pre><code>curl -o install.sh {{ cliBase }}/cli/install.sh &amp;&amp; bash install.sh</code></pre>
                    <h4>命令</h4>
                    <ul>
                      <li><code>search, s &lt;关键词...&gt;</code> 搜索文件（空格分隔多个关键词，AND 逻辑；<code>.pdf</code> 指定扩展名）</li>
                      <li><code>list, l [路径]</code> 浏览目录（省略路径时列出所有根目录）</li>
                      <li><code>download, dl &lt;路径或哈希值&gt;</code> 下载文件到当前目录（自动识别路径或哈希）</li>
                      <li><code>help, h</code> 查看完整帮助</li>
                    </ul>
                    <h4>选项</h4>
                    <ul>
                      <li><code>--url, -u</code> 显示完整下载链接（search/list 默认只显示文件路径）</li>
                    </ul>
                    <h4>示例</h4>
                    <ul>
                      <li><code>fuzhan search document</code> 搜索文件名包含 document 的文件</li>
                      <li><code>fuzhan search .pdf</code> 搜索所有 PDF 文件</li>
                      <li><code>fuzhan list</code> 列出所有根目录</li>
                      <li><code>fuzhan list root/doc</code> 列出 root/doc 目录下的内容</li>
                      <li><code>fuzhan download root/doc/report.pdf</code> 下载文件到当前目录</li>
                      <li><code>fuzhan download A1B2C3D4</code> 按哈希值下载</li>
                    </ul>
                  </div>
                </el-tab-pane>
              <el-tab-pane v-if="ftpEnabled" label="FTP" name="ftp">
                  <div class="tab-scroll">
                    <h4>入口</h4>
                    <ul>
                      <li>服务器地址：<code>{{ serverHost }}</code></li>
                      <li>端口：<code>{{ ftpPort }}</code>（明文 FTP）</li>
                    </ul>
                    <h4>匿名访问</h4>
                    <ul>
                      <li>用户名：<code>anonymous</code>，或配置的匿名用户名 <code>{{ anonymousUsername }}</code></li>
                      <li>密码：任意，留空即可</li>
                      <li>匿名用户仅能访问公共共享目录，无法访问私有存储</li>
                    </ul>
                    <h4>示例</h4>
                    <pre><code>ftp://{{ serverHost }}:{{ ftpPort }}</code></pre>
                    <p class="cli-install">在文件管理器地址栏输入以上地址，匿名登录后即可浏览与下载文件。</p>
                  </div>
                </el-tab-pane>
              <el-tab-pane v-if="webdavEnabled" label="WebDAV" name="webdav">
                  <div class="tab-scroll">
                    <h4>入口</h4>
                    <ul>
                      <li>服务器地址：<a :href="webdavUrl" target="_blank">{{ webdavUrl }}</a></li>
                      <li>目录结构：<code>public/</code> 公共共享目录；<code>private/</code> 私有存储</li>
                    </ul>
                    <h4>匿名访问</h4>
                    <ul>
                      <li>无需用户名密码，直接连接即可作为匿名用户访问</li>
                      <li>匿名用户仅能看到 <code>public/</code> 公共目录</li>
                      <li>使用系统账号（HTTP Basic 认证）登录后可额外访问 <code>private/</code> 私有存储</li>
                    </ul>
                    <h4>示例</h4>
                    <pre><code>curl -u 用户名:密码 -X PROPFIND {{ webdavUrl }}</code></pre>
                    <p class="cli-install">在支持 WebDAV 的客户端（Windows 资源管理器「映射网络驱动器」、macOS Finder、RaiDrive 等）中填写以上地址即可挂载。</p>
                  </div>
                </el-tab-pane>
              <el-tab-pane v-if="mcpEnabled" label="MCP" name="mcp">
                  <div class="tab-scroll">
                    <h4>端点</h4>
                    <ul>
                      <li>服务地址：<code>{{ mcpEndpoint }}</code>（仅支持 streamable-HTTP，非流式）</li>
                      <li>凭证：完全复用 Open API —— 管理后台创建的 API Key，或登录后的 Web 会话 JWT；<strong>不支持匿名访问</strong></li>
                      <li>权限：API Key 的 scope 与允许路径与 Open API 一致；越权操作返回权限不足</li>
                    </ul>
                    <h4>客户端配置</h4>
                    <p class="cli-install">在 AI 客户端的 MCP Servers 配置中加入：</p>
                    <pre><code>{{ mcpConfigSnippet }}</code></pre>
                    <h4>可用工具（25 个）</h4>
                    <ul>
                      <li><strong>文件操作</strong>：<code>files_list</code>、<code>files_search</code>、<code>files_info</code>、<code>files_exists</code>、<code>files_duplicates</code>、<code>files_rename</code>、<code>files_delete</code></li>
                      <li><strong>批量整理</strong>：<code>files_export</code>、<code>files_stats</code>、<code>files_batch_move</code>、<code>files_batch_delete</code>、<code>files_batch_notes</code></li>
                      <li><strong>程序管理</strong>：<code>admin_*</code>（系统统计、索引扫描、用户与任务、API Key 管理）</li>
                      <li><strong>接入支持</strong>：<code>openapi_spec</code>、<code>openapi_scopes</code>、<code>openapi_integration_guide</code></li>
                    </ul>
                    <h4>说明</h4>
                    <ul>
                      <li>批量移动 / 删除默认 <code>dry_run=true</code>，只返回执行计划；确认后传 <code>dry_run=false</code> 才会真正落盘</li>
                      <li>批量写单批最多 500 条，逐条独立成功或失败；分类建议通过目录结构（批量移动）体现</li>
                      <li>批量写备注需要 scope <code>open_api:files:notes</code>（<code>writer</code> 及以上默认包含）</li>
                      <li><code>admin_*</code> 工具要求管理员 Web 会话，API Key 无法授予该权限</li>
                      <li>文件上传与二进制下载无法通过 MCP 传输，请直接调用 Open API</li>
                    </ul>
                  </div>
                </el-tab-pane>
            </el-tabs>
          </div>
          <template #footer>
            <el-button type="primary" @click="showHelp = false">关闭</el-button>
          </template>
        </el-dialog>

      <el-dialog v-model="showAbout" title="关于" width="560px">
          <div class="about-content">
            <div class="about-logo">
              <img :src="logoUrl" class="about-logo-img" alt="logo" />
            </div>
            <h3 class="about-title">浮栈 (Fuzhan)</h3>
            <p class="about-tagline">一座文件客栈，纳四方文件，可暂歇，可长驻</p>
            <p class="description">基于 Go 的轻量级文件共享工具，无需复杂数据库或服务器配置，直接启动即可通过浏览器访问。</p>
            <div class="about-info">
              <div class="info-row">
                <span class="info-label">版本</span>
                <span class="info-value">{{ aboutInfo.version || '—' }}</span>
              </div>
              <div class="info-row">
                <span class="info-label">服务状态</span>
                <span class="info-value about-status">
                  <span class="status-dot" :class="statusClass"></span>{{ statusText }}
                </span>
              </div>
            </div>
            <div class="about-links">
              <div class="info-row">
                <span class="info-label">项目地址</span>
                <span class="info-value">
                  <a href="https://gitee.com/hyjiacan/fuzhan" target="_blank">Gitee</a>
                  <span class="link-sep">·</span>
                  <a href="https://github.com/hyjiacan/fuzhan" target="_blank">GitHub</a>
                </span>
              </div>
              <div class="info-row">
                <span class="info-label">开源协议</span>
                <a href="https://www.gnu.org/licenses/gpl-3.0.html" target="_blank">GPLv3 许可证</a>
              </div>
              <div class="info-row">
                <span class="info-label">反馈建议</span>
                <a href="https://gitee.com/hyjiacan/fuzhan/issues/new" target="_blank">提交 Issue</a>
              </div>
            </div>
          </div>
          <template #footer>
            <el-button type="primary" plain @click="showAbout = false">关闭</el-button>
          </template>
        </el-dialog>
    </footer>
</template>

<script setup>
import { ref, computed, onMounted } from 'vue'
import { UploadFilled } from '@element-plus/icons-vue'
import store from '@/store'
import IndexStatusBar from './IndexStatusBar.vue'
import UploadStatusDialog from '@/components/upload/UploadStatusDialog.vue'

const openApiEnabled = computed(() => store.state.config.openApiEnabled)
// 自定义 logo：未上传时回落到内置图标
const logoUrl = computed(() => store.state.config.logoUrl || '/assets/icons/logo.svg')

const cliBase = computed(() => window.location.origin)

// FTP / WebDAV 帮助信息（仅在对应对服务启用时展示 tab）
const ftpEnabled = computed(() => store.state.config.ftpEnabled)
const webdavEnabled = computed(() => store.state.config.webdavEnabled)
const ftpPort = computed(() => store.state.config.ftpPort || 2121)
const anonymousUsername = computed(() => store.state.config.anonymousUsername || 'public')
const serverHost = computed(() => window.location.hostname || 'localhost')
const webdavUrl = computed(() => `${window.location.origin}/webdav`)

// MCP：端点与客户端配置片段（仅在 MCP 开启时展示帮助 tab）
const mcpEnabled = computed(() => store.state.config.mcpEnabled)
const mcpEndpoint = computed(() => `${window.location.origin}/api/v1/mcp`)
const mcpConfigSnippet = computed(() => JSON.stringify({
  mcpServers: {
    fuzhan: {
      url: mcpEndpoint.value,
      headers: { Authorization: 'Bearer <keyId>:<secret>' }
    }
  }
}, null, 2))

const showUploadStatus = ref(false)

const showHelp = ref(false)
const activeHelpTab = ref('basic')
const showAbout = ref(false)

// 复用 App.vue 启动时拉取的健康检查结果，避免重复请求同一接口
const aboutInfo = computed(() => store.state.health || {})

// App.vue 的健康检查延迟到浏览器空闲时执行（最长 8s），在此之前页脚会显示"未知"。
// 若进入页面时 store 尚无健康数据，由页脚兜底拉取一次，保证状态尽早可见。
// 统一走 store 的在途请求去重入口，避免与 App.vue 的空闲检查并发各发一次 /health。
onMounted(async () => {
  if (store.state.health) return
  try {
    await store.actions.loadHealth({ silent: true })
  } catch (e) {
    // 静默失败：App.vue 的兜底检查会再次尝试并给出提示
  }
})

const statusText = computed(() => {
  const s = aboutInfo.value.status
  if (s === 'healthy') return '运行正常'
  if (s === 'degraded') return '部分异常'
  if (s === 'unhealthy') return '异常'
  return '未知'
})

const statusClass = computed(() => {
  const s = aboutInfo.value.status
  if (s === 'healthy') return 'ok'
  if (s === 'degraded') return 'warn'
  if (s === 'unhealthy') return 'bad'
  return 'unknown'
})
</script>

<style lang="less">
@import '@/styles/variables.less';

.app-footer {
  height: 40px;
  padding: 6px 20px;
  background: transparent;
  display: flex;
  justify-content: space-between;
  align-items: center;
  border-top: 1px solid @border-color-light;
  flex-shrink: 0;

  .footer-left {
    display: flex;
    align-items: center;
    gap: 12px;

    .link-button {
      cursor: pointer;
      background: none;
      border: none;
      padding: 0;
      color: @text-color-secondary;
      font-size: @font-size-sm;
      font-family: inherit;
      display: inline-flex;
      align-items: center;
      gap: 4px;
      transition: color 0.2s;

      &:hover {
        color: var(--el-color-primary);
      }
    }
  }

  .footer-right {
    color: @text-color-secondary;
    font-size: @font-size-sm;
    display: flex;
    align-items: center;
    gap: 12px;

    .link-button {
      cursor: pointer;
      transition: color 0.2s;

      &:hover {
        color: var(--el-color-primary);
      }
    }

    .divider {
      margin: 0 8px;
    }
  }

    .help-content {
      h4 {
        margin: 16px 0 8px;
        color: @text-color;
        font-size: @font-size-base;
      }
      h4:first-child {
        margin-top: 0;
      }
      ul {
        padding-left: 20px;
        margin: 0;
        li {
          margin: 4px 0;
          color: @text-color-secondary;
          font-size: @font-size-sm;
        }
      }
      p {
        margin: 8px 0 0;
        a {
          color: var(--el-color-primary);
        }
      }
      code {
        padding: 1px 5px;
        margin: 0 2px;
        border-radius: 3px;
        font-family: 'SFMono-Regular', Consolas, 'Liberation Mono', Menlo, monospace;
        font-size: 12px;
        background: @bg-color-secondary;
        color: @text-color;
      }
      .cli-install {
        font-size: @font-size-sm;
        margin-top: 10px;
      }
      pre {
        margin: 6px 0;
        padding: 8px 12px;
        overflow-x: auto;
        border-radius: 4px;
        background: @bg-color-secondary;
        border: 1px solid @border-color-light;
        code {
          margin: 0;
          padding: 0;
          background: transparent;
          font-size: 12px;
          line-height: 1.6;
          white-space: pre;
        }
      }
      .tab-scroll {
        max-height: 42vh;
        overflow-y: auto;
        padding-right: 4px;
      }
      .el-tabs__content {
        padding-top: 8px;
      }
    }

    .about-content {
      text-align: center;
      padding: 8px 0;

      .about-logo {
        margin-bottom: 12px;
      }

      .about-logo-img {
        width: 56px;
        height: 56px;
      }

      .about-title {
        margin: 0 0 2px;
        font-size: 20px;
        color: @text-color;
      }

      .about-tagline {
        margin: 0 0 10px;
        color: @text-color-secondary;
        font-size: @font-size-sm;
        font-style: italic;
      }

      .description {
        margin: 0 0 16px;
        color: @text-color-secondary;
        font-size: @font-size-sm;
        line-height: 1.7;
      }

      .about-info,
      .about-links {
        text-align: left;
        border-top: 1px solid @border-color-light;
        padding-top: 12px;
        margin-top: 14px;
      }

      .info-row {
        display: flex;
        justify-content: space-between;
        align-items: center;
        padding: 4px 0;
        font-size: @font-size-sm;

        .info-label {
          color: @text-color-secondary;
          flex-shrink: 0;
          margin-right: 12px;
        }

        .info-value {
          color: @text-color;
          display: flex;
          align-items: center;
          gap: 6px;
          text-align: right;
        }

        a {
          color: var(--el-color-primary);
        }

        .link-sep {
          color: @text-color-placeholder;
        }
      }

      .about-status {
          .status-dot {
            width: 8px;
            height: 8px;
            border-radius: 50%;
            display: inline-block;

            &.ok {
              background: var(--el-color-success);
            }
            &.warn {
              background: var(--el-color-warning);
            }
            &.bad {
              background: var(--el-color-danger);
            }
            &.unknown {
              background: @text-color-placeholder;
            }
          }
        }
      }
    }
</style>
