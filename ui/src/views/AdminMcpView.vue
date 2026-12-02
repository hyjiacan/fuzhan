<template>
  <div class="admin-mcp page-container page-container--scroll">
    <div class="header-section">
      <div class="header-left">
        <h2>AI 集成</h2>
        <p class="description">通过 MCP（Model Context Protocol）让 AI 客户端直接调用文件操作与管理能力</p>
      </div>
      <div class="header-right">
        <div class="dirty-tip" v-if="dirty">
          <span class="dot"></span>有未保存的更改
        </div>
        <el-button type="primary" :loading="saving" :disabled="!loaded || !dirty" @click="saveConfig">
          保存配置{{ dirty ? '' : ' ✓' }}
        </el-button>
      </div>
    </div>

    <el-skeleton v-if="!loaded && !loadError" :rows="6" animated style="padding: 24px;" />
    <el-empty v-else-if="loadError" description="配置加载失败，请稍后重试">
      <el-button type="primary" @click="loadConfig">重新加载</el-button>
    </el-empty>

    <template v-else>
      <el-card>
        <template #header><span>服务开关</span></template>
        <el-form autocomplete="off" label-width="120px">
          <el-form-item label="启用 MCP">
            <el-switch v-model="enabled" />
            <div class="field-hint">关闭后端点返回 404，对外表现为接口不存在；修改后需点击右上角保存才会生效</div>
          </el-form-item>
          <el-form-item label="身份与授权">
            <div class="field-hint">
              完全复用 Open API：鉴权方式（<code>auth_mode</code>）、IP 访问控制、频率限制、API Key scope 与允许路径均与
              <router-link to="/admin/openapi">Open API 管理</router-link> 中的配置一致，不单独维护第二套鉴权。
            </div>
          </el-form-item>
        </el-form>
      </el-card>

      <el-card>
        <template #header>
          <div class="card-head">
            <span>接入地址</span>
            <span class="card-sub">仅支持 streamable-HTTP（非流式）</span>
          </div>
        </template>
        <el-form label-width="120px">
          <el-form-item label="服务端点">
            <div class="copy-row">
              <el-input :model-value="endpoint" readonly />
              <el-button @click="copy(endpoint)">复制</el-button>
            </div>
          </el-form-item>
          <el-form-item label="客户端配置">
            <div class="snippet-wrap">
              <pre class="snippet">{{ configSnippet }}</pre>
              <el-button class="snippet-copy" size="small" @click="copy(configSnippet)">复制</el-button>
            </div>
            <div class="field-hint">
              凭证可以是管理后台签发的 API Key（<code>Authorization: Bearer &lt;keyId&gt;:&lt;secret&gt;</code>），
              也可以是登录后的 Web 会话；<strong>不支持匿名访问</strong>。
            </div>
          </el-form-item>
        </el-form>
      </el-card>

      <el-card>
        <template #header>
          <div class="card-head">
            <span>可用工具</span>
            <span class="card-sub">共 25 个</span>
          </div>
        </template>
        <div class="tool-groups">
          <div v-for="group in toolGroups" :key="group.title" class="tool-group">
            <div class="tool-group-head">
              <span class="tool-group-title">{{ group.title }}</span>
              <span class="tool-group-count">{{ group.items.length }} 个</span>
            </div>
            <div class="tool-tags">
              <el-tag v-for="item in group.items" :key="item.name" type="info" effect="plain">
                {{ item.name }}
              </el-tag>
            </div>
            <div class="field-hint">{{ group.desc }}</div>
          </div>
        </div>
      </el-card>

      <el-card>
        <template #header><span>使用约束</span></template>
        <ul class="constraint-list">
          <li>批量移动 / 批量删除默认 <code>dry_run=true</code>，只返回执行计划；确认无误后传 <code>dry_run=false</code> 才会真正落盘。</li>
          <li>批量写单批最多 500 条，逐条独立成功或失败，不回滚整批；AI 的分类建议通过目录结构（批量移动）落地。</li>
          <li>批量写备注需要 scope <code>open_api:files:notes</code>，<code>writer</code> 及以上权限默认包含。</li>
          <li><code>admin_*</code> 工具要求管理员 Web 会话，API Key 无法授予该权限。</li>
          <li>文件上传与二进制下载无法通过 MCP 传输，请直接调用 Open API。</li>
          <li>端点为非流式：<code>POST</code> 返回普通 JSON，<code>GET</code> 监听流返回 405；服务端不推送通知，不影响工具调用。</li>
        </ul>
      </el-card>
    </template>
  </div>
</template>

<script setup>
import { ref, computed, onMounted } from 'vue'
import { ElMessage } from 'element-plus'
import { ConfigApi } from '@/api'
import { formatErrorMessage } from '@/utils/error'
import { copyToClipboard } from '@/utils/clipboard'
import store from '@/store'

// 当前配置（服务端值）与实际开关值分开保存，用于计算是否有未保存更改
const loaded = ref(false)
const loadError = ref(false)
const saving = ref(false)
const savedEnabled = ref(false)
const enabled = ref(false)

const dirty = computed(() => loaded.value && enabled.value !== savedEnabled.value)

const endpoint = computed(() => `${window.location.origin}/api/v1/mcp`)

const configSnippet = computed(() => JSON.stringify({
  mcpServers: {
    fuzhan: {
      url: endpoint.value,
      headers: { Authorization: 'Bearer <keyId>:<secret>' }
    }
  }
}, null, 2))

// 工具清单与后端 internal/mcp/mcp.go 保持一致（后端未提供工具列表接口，此处静态展示）
const toolGroups = [
  {
    title: '文件操作',
    desc: '需要对应的读取或写入 scope；删除文件需 open_api:files:delete，删除目录需 open_api:files:delete_dir。',
    items: [
      { name: 'files_list' }, { name: 'files_search' }, { name: 'files_info' },
      { name: 'files_exists' }, { name: 'files_duplicates' },
      { name: 'files_rename' }, { name: 'files_delete' }
    ]
  },
  {
    title: '批量整理',
    desc: '用于整目录盘点与分类：导出全部元数据、汇总分布，再按分类批量移动或清理。',
    items: [
      { name: 'files_export' }, { name: 'files_stats' }, { name: 'files_batch_move' },
      { name: 'files_batch_delete' }, { name: 'files_batch_notes' }
    ]
  },
  {
    title: '程序管理',
    desc: '系统统计、索引扫描、用户与任务查询、API Key 管理；仅管理员 Web 会话可用。',
    items: [
      { name: 'admin_system_stats' }, { name: 'admin_index_scan' },
      { name: 'admin_list_users' }, { name: 'admin_list_tasks' },
      { name: 'admin_get_task' }, { name: 'admin_cancel_task' },
      { name: 'admin_api_key_list' }, { name: 'admin_api_key_create' },
      { name: 'admin_api_key_set_status' }, { name: 'admin_api_key_delete' }
    ]
  },
  {
    title: '接入支持',
    desc: '读取 OpenAPI 规范、权限目录与接入示例，方便 AI 自行拼装 HTTP 调用。',
    items: [
      { name: 'openapi_spec' }, { name: 'openapi_scopes' }, { name: 'openapi_integration_guide' }
    ]
  }
]

async function loadConfig() {
  loadError.value = false
  try {
    const res = await ConfigApi.get()
    if (res.success && res.data) {
      enabled.value = res.data.mcp?.enabled ?? false
      savedEnabled.value = enabled.value
      loaded.value = true
    } else {
      loadError.value = true
    }
  } catch (e) {
    console.error('加载 MCP 配置失败', e)
    loadError.value = true
  }
}

async function saveConfig() {
  saving.value = true
  try {
    const res = await ConfigApi.save({ mcp: { enabled: enabled.value } })
    if (res.success) {
      savedEnabled.value = enabled.value
      ElMessage.success('MCP 配置已保存并生效')
      // 同步全局开关：页脚帮助中的 MCP 入口随之显示或隐藏
      store.setConfig({ mcpEnabled: enabled.value })
    } else {
      ElMessage.error(res.message || '保存失败')
    }
  } catch (e) {
    ElMessage.error(formatErrorMessage(e, '保存失败'))
  } finally {
    saving.value = false
  }
}

async function copy(text) {
  ElMessage.success(await copyToClipboard(text) ? '已复制' : '复制失败，请手动选择复制')
}

onMounted(loadConfig)
</script>

<style lang="less" scoped>
@import '@/styles/variables.less';

.admin-mcp {
  gap: 16px;

  .header-section {
    display: flex;
    justify-content: space-between;
    align-items: flex-start;

    h2 {
      margin: 0 0 4px;
      font-size: 20px;
    }

    .description {
      margin: 0;
      color: @text-color-secondary;
      font-size: 13px;
    }
  }

  .header-right {
    display: flex;
    align-items: center;
    gap: 12px;
  }

  .dirty-tip {
    display: flex;
    align-items: center;
    gap: 6px;
    font-size: 12px;
    color: @text-color-secondary;

    .dot {
      width: 6px;
      height: 6px;
      border-radius: 50%;
      background: var(--el-color-warning);
    }
  }

  .card-head {
    display: flex;
    align-items: baseline;
    gap: 8px;
  }

  .card-sub {
    font-size: 12px;
    color: @text-color-secondary;
  }

  .copy-row {
    display: flex;
    align-items: center;
    gap: 8px;
    width: 100%;
  }

  .snippet-wrap {
    position: relative;
    width: 100%;
  }

  .snippet {
    margin: 0;
    padding: 12px;
    background: var(--el-fill-color-light);
    border-radius: 4px;
    font-size: 12px;
    line-height: 1.6;
    overflow: auto;
  }

  .snippet-copy {
    position: absolute;
    top: 8px;
    right: 8px;
  }

  .tool-groups {
    display: flex;
    flex-direction: column;
    gap: 16px;
  }

  .tool-group-head {
    display: flex;
    align-items: baseline;
    gap: 8px;
    margin-bottom: 8px;
  }

  .tool-group-title {
    font-weight: 600;
  }

  .tool-group-count {
    font-size: 12px;
    color: @text-color-secondary;
  }

  .tool-tags {
    display: flex;
    flex-wrap: wrap;
    gap: 8px;
    margin-bottom: 6px;
  }

  .constraint-list {
    margin: 0;
    padding-left: 20px;
    line-height: 2;
    font-size: 13px;
  }
}
</style>
