<template>
  <div class="admin-openapi page-container">
    <div class="header-section">
      <div class="header-left">
        <h2>Open API 管理</h2>
        <p class="description">管理 Open API 服务配置和访问密钥</p>
      </div>
      <div class="header-right">
        <el-space>
          <el-button :disabled="!openApiConfig.enabled" @click="openDocs">
            <el-icon><Document /></el-icon>
            API 文档
          </el-button>
          <el-button type="primary" @click="openConfigModal">
            <el-icon><Setting /></el-icon>
            服务配置
          </el-button>
        </el-space>
      </div>
    </div>

    <!-- API Key 管理 -->
    <el-card header="API Key 管理">
      <template #header>
        <div style="display: flex; justify-content: space-between; align-items: center;">
          <span>API Key 管理</span>
          <el-space>
            <el-button size="small" @click="loadApiKeys" :loading="loading">刷新</el-button>
            <el-button size="small" type="primary" @click="showCreateModal = true">
              <el-icon><component :is="AddIcon" /></el-icon>
              创建 Key
            </el-button>
          </el-space>
        </div>
      </template>

      <div ref="tableWrapRef" class="table-v2-wrap" v-loading="loading">
        <el-table-v2
          :columns="columns"
          :data="apiKeys"
          :width="tableWidth"
          :height="tableHeight"
          :row-height="TableConst.ROW_HEIGHT"
          row-key="id"
        />
      </div>
      <div class="pagination-wrap" v-if="pagination.itemCount > 0">
        <AppPagination
          v-model:page="pagination.page"
          v-model:page-size="pagination.pageSize"
          :total="pagination.itemCount"
          :page-sizes="[10, 20, 50, 100]"
          layout="total, sizes, prev, pager, next"
          :background="false"
          @update:page="handlePageChange"
          @update:page-size="handlePageSizeChange"
        />
      </div>
    </el-card>

    <!-- API Key 调用审计 -->
    <el-card class="audit-card">
      <template #header>
        <div style="display: flex; justify-content: space-between; align-items: center;">
          <span>API Key 调用审计</span>
          <el-space>
            <el-button size="small" :loading="callLogLoading" @click="refreshCallAudit">刷新</el-button>
          </el-space>
        </div>
      </template>

      <div class="audit-summary">
        <div class="audit-stat">
          <span class="audit-stat-label">调用次数</span>
          <span class="audit-stat-value">{{ callAgg.summary.total }}</span>
        </div>
        <div class="audit-stat">
          <span class="audit-stat-label">成功</span>
          <span class="audit-stat-value">{{ callAgg.summary.success }}</span>
        </div>
        <div class="audit-stat">
          <span class="audit-stat-label">拒绝</span>
          <span class="audit-stat-value audit-stat-danger">{{ callAgg.summary.denied }}</span>
        </div>
        <div class="audit-stat">
          <span class="audit-stat-label">平均耗时</span>
          <span class="audit-stat-value">{{ callAgg.summary.avg_ms.toFixed(1) }} ms</span>
        </div>
        <div class="audit-stat">
          <span class="audit-stat-label">涉及 Key</span>
          <span class="audit-stat-value">{{ callAgg.summary.key_count }}</span>
        </div>
        <div class="audit-stat-actions">
          <el-radio-group v-model="callAggGranularity" size="small" @change="loadCallAggregate">
            <el-radio-button label="hour">按小时</el-radio-button>
            <el-radio-button label="day">按天</el-radio-button>
          </el-radio-group>
        </div>
      </div>

      <div class="audit-series" v-if="callAgg.series.length">
        <div
          v-for="p in callAgg.series"
          :key="p.label"
          class="audit-series-bar"
          :title="`${p.label}　调用 ${p.total}　拒绝 ${p.denied}`"
        >
          <span class="audit-series-fill" :style="{ height: seriesHeight(p) }"></span>
        </div>
      </div>

      <div class="audit-by-key" v-if="callAgg.by_key.length">
        <div class="audit-by-key-title">按 Key 调用排行</div>
        <el-table :data="callAgg.by_key" size="small" style="width: 100%;">
          <el-table-column label="Key" min-width="180">
            <template #default="{ row }">
              <div class="audit-key-cell">
                <span>{{ row.key_name || '-' }}</span>
                <span class="audit-key-id">{{ row.key_id }}</span>
              </div>
            </template>
          </el-table-column>
          <el-table-column prop="total" label="调用次数" width="110" />
          <el-table-column label="拒绝" width="110">
            <template #default="{ row }">
              <span :class="{ 'audit-stat-danger': row.denied > 0 }">{{ row.denied }}</span>
            </template>
          </el-table-column>
          <el-table-column label="拒绝率" width="110">
            <template #default="{ row }">{{ row.total ? ((row.denied / row.total) * 100).toFixed(1) + '%' : '-' }}</template>
          </el-table-column>
          <el-table-column label="平均耗时" width="120">
            <template #default="{ row }">{{ row.avg_ms.toFixed(1) }} ms</template>
          </el-table-column>
        </el-table>
      </div>

      <div class="audit-filters">
        <el-select v-model="callLogFilters.key_id" placeholder="全部 Key" clearable style="width: 200px;">
          <el-option v-for="k in apiKeys" :key="k.key_id" :label="`${k.name}（${k.key_id}）`" :value="k.key_id" />
        </el-select>
        <el-select v-model="callLogFilters.result" placeholder="全部结果" clearable style="width: 130px;">
          <el-option label="成功" value="success" />
          <el-option label="拒绝" value="denied" />
        </el-select>
        <el-input v-model="callLogFilters.client_ip" placeholder="来源 IP" clearable style="width: 150px;" />
        <el-input v-model="callLogFilters.query" placeholder="路径 / 原因关键字" clearable style="width: 180px;" />
        <el-date-picker
          v-model="callLogRange"
          type="datetimerange"
          value-format="x"
          start-placeholder="开始时间"
          end-placeholder="结束时间"
          style="width: 340px;"
        />
        <el-button type="primary" size="small" @click="handleCallLogSearch">查询</el-button>
        <el-button size="small" @click="resetCallLogFilters">重置</el-button>
      </div>

      <div class="audit-list-hint">
        列表按合并行分页：一行代表同一时间窗口内的相同调用；上方「调用次数」按实际发生次数统计。
      </div>

      <el-table :data="callLogs" v-loading="callLogLoading" size="small" style="width: 100%;">
        <el-table-column prop="created_at" label="时间" width="180">
          <template #default="{ row }">
            <span :title="row.repeat_count > 1 ? '末次调用：' + TimeUtils.formatDateTime(row.last_seen_at) : ''">
              {{ row.created_at ? TimeUtils.formatDateTime(row.created_at) : '-' }}
            </span>
          </template>
        </el-table-column>
        <el-table-column label="次数" width="80">
          <template #default="{ row }">
            <el-tag v-if="row.repeat_count > 1" size="small" type="warning" effect="plain">
              ×{{ row.repeat_count }}
            </el-tag>
            <span v-else>1</span>
          </template>
        </el-table-column>
        <el-table-column label="Key" min-width="180">
          <template #default="{ row }">
            <div class="audit-key-cell">
              <span>{{ row.key_name || '-' }}</span>
              <span class="audit-key-id">{{ row.key_id }}</span>
            </div>
          </template>
        </el-table-column>
        <el-table-column prop="user_id" label="用户 ID" width="90" />
        <el-table-column label="请求" min-width="240">
          <template #default="{ row }">
            <span class="audit-method">{{ row.method }}</span>
            <span :title="row.path">{{ row.path }}</span>
          </template>
        </el-table-column>
        <el-table-column prop="client_ip" label="来源 IP" width="140" />
        <el-table-column prop="status_code" label="状态码" width="90" />
        <el-table-column label="耗时" width="90">
          <template #default="{ row }">{{ row.duration_ms }} ms</template>
        </el-table-column>
        <el-table-column label="结果" width="100">
          <template #default="{ row }">
            <el-tag size="small" :type="row.result === 'success' ? 'success' : 'danger'">
              {{ row.result === 'success' ? '成功' : '拒绝' }}
            </el-tag>
          </template>
        </el-table-column>
        <el-table-column prop="reason" label="拒绝原因" min-width="180" show-overflow-tooltip />
      </el-table>

      <div class="pagination-wrap" v-if="callLogPagination.itemCount > 0">
        <AppPagination
          v-model:page="callLogPagination.page"
          v-model:page-size="callLogPagination.pageSize"
          :total="callLogPagination.itemCount"
          :page-sizes="[10, 20, 50, 100]"
          layout="total, sizes, prev, pager, next"
          :background="false"
          @update:page="loadCallLogs"
          @update:page-size="handleCallLogSizeChange"
        />
      </div>
    </el-card>

    <!-- 创建 API Key 弹窗 -->
    <el-dialog v-model="showCreateModal" title="创建 API Key" width="900px">
      <el-form ref="createFormRef" :model="createForm" :rules="createRules" label-width="100px">
        <el-form-item label="名称" prop="name">
          <el-input v-model="createForm.name" :maxlength="128" placeholder="给这个 Key 起个名字" />
        </el-form-item>
        <el-form-item label="接口权限" prop="scopes">
          <div class="scope-groups">
            <div v-for="group in scopeGroups" :key="group.label" class="scope-group">
              <div class="scope-group-head">
                <span class="scope-group-title">{{ group.label }}</span>
                <div class="scope-group-actions">
                  <el-button link size="small" @click="setGroupScopes(group, true)">全选</el-button>
                  <el-button link size="small" @click="setGroupScopes(group, false)">清空</el-button>
                </div>
              </div>
              <el-checkbox-group v-model="createForm.scopes">
                <el-checkbox v-for="item in group.items" :key="item.scope" :label="item.scope">
                  <span class="scope-name">{{ item.desc }}</span>
                  <span class="scope-code">{{ item.scope }}</span>
                </el-checkbox>
              </el-checkbox-group>
            </div>
          </div>
          <div class="field-hint">
            列表 / 搜索 / 下载 / 详情属于读取类接口，勾选「读取」即可全部授权；上传需勾选「写入」或「文件上传」。
          </div>
        </el-form-item>
        <el-form-item label="允许路径" prop="allowedPaths">
          <div class="path-field">
            <el-input
              v-model="createForm.allowedPaths"
              type="textarea"
              :rows="3"
              placeholder="每行一个路径，如 /docs 或 /docs/public；留空或 * 表示所有路径"
            />
            <el-button class="path-field-btn" size="small" @click="openPathPicker('create')">从目录选择</el-button>
          </div>
          <div class="field-hint">
            仅约束公开目录操作（列表、搜索、下载、详情、存在性、重复文件、上传、重命名、删除）；配置为目录时包含其所有子路径。
          </div>
        </el-form-item>
        <el-form-item label="允许来源 IP" prop="allowedIPs">
          <el-input
            v-model="createForm.allowedIPs"
            type="textarea"
            :rows="3"
            placeholder="每行一个 IP 或网段，如 192.168.1.10 或 10.0.0.0/8；留空或 * 表示不限制来源 IP"
          />
          <div class="field-hint">
            支持单个 IP、IP 段（CIDR）、IPv4/IPv6，换行或逗号分隔；填写后仅允许列表内的来源地址调用该 Key，其余请求将被拒绝。
          </div>
        </el-form-item>
        <el-form-item label="过期时间" prop="expiresIn">
          <el-select v-model="createForm.expiresIn" placeholder="选择过期时间">
            <el-option
              v-for="opt in expiryOptions"
              :key="opt.value"
              :label="opt.label"
              :value="opt.value"
            />
          </el-select>
        </el-form-item>
      </el-form>
      <template #footer>
        <el-space>
          <el-button @click="showCreateModal = false">取消</el-button>
          <el-button type="primary" :loading="creating" @click="handleCreate">创建</el-button>
        </el-space>
      </template>
    </el-dialog>

    <!-- 显示新创建的 Key 弹窗 -->
    <el-dialog v-model="showRawKeyModal" title="API Key 已创建" width="600px">
      <el-alert type="warning" :closable="false">
        请立即复制保存此 Key，它只会显示这一次！
      </el-alert>
      <el-input
        :model-value="rawKey"
        type="textarea"
        readonly
        :rows="3"
        style="margin-top: 16px; font-family: monospace;"
      />
      <template #footer>
        <el-space>
          <el-button @click="copyRawKey">复制</el-button>
          <el-button type="primary" @click="showRawKeyModal = false">关闭</el-button>
        </el-space>
      </template>
    </el-dialog>

    <!-- 确认删除对话框 -->
    <el-dialog v-model="showDeleteModal" title="确认删除" width="400px">
      <el-alert type="error" :closable="false">
        确定要删除 API Key「{{ deleteTarget?.name }}」吗？此操作不可恢复。
      </el-alert>
      <template #footer>
        <el-space>
          <el-button @click="showDeleteModal = false">取消</el-button>
          <el-button type="danger" :loading="deleting" @click="handleDelete">删除</el-button>
        </el-space>
      </template>
    </el-dialog>

    <!-- API Key 详情 / 编辑弹窗：左侧只读信息，右侧编辑 -->
    <el-dialog v-model="showDetailModal" title="API Key 详情" width="980px" :close-on-click-modal="false">
      <div v-loading="detailLoading" class="detail-layout">
        <div class="detail-side">
          <div class="detail-side-title">基本信息</div>
          <el-descriptions :column="1" border size="small" class="detail-meta">
            <el-descriptions-item label="Key ID">
              <span class="mono break-all">{{ detailKey?.key_id || '-' }}</span>
            </el-descriptions-item>
            <el-descriptions-item label="名称">{{ detailKey?.name || '-' }}</el-descriptions-item>
            <el-descriptions-item label="状态">
              <el-tag size="small" :type="detailStatus.type">{{ detailStatus.text }}</el-tag>
            </el-descriptions-item>
            <el-descriptions-item label="所属用户 ID">{{ detailKey?.user_id ?? '-' }}</el-descriptions-item>
            <el-descriptions-item label="创建时间">{{ formatTime(detailKey?.created_at) }}</el-descriptions-item>
            <el-descriptions-item label="更新时间">{{ formatTime(detailKey?.updated_at) }}</el-descriptions-item>
            <el-descriptions-item label="过期时间">{{ detailKey?.expires_at ? formatTime(detailKey.expires_at) : '永不过期' }}</el-descriptions-item>
            <el-descriptions-item label="最后使用">{{ formatTime(detailKey?.last_used_at) }}</el-descriptions-item>
          </el-descriptions>

          <div class="detail-side-title">当前权限</div>
          <div class="detail-current-scopes">
            <el-tag
              v-for="s in detailCurrentScopes"
              :key="s.scope"
              size="small"
              :type="s.type"
              class="detail-scope-tag"
            >{{ s.label }}</el-tag>
            <span v-if="!detailCurrentScopes.length" class="field-hint">无</span>
          </div>
          <el-descriptions :column="1" border size="small" class="detail-meta detail-meta-gap">
            <el-descriptions-item label="允许路径">
              <div v-if="detailCurrentPaths.length" class="detail-list">
                <div v-for="p in detailCurrentPaths" :key="p" class="mono break-all">{{ p }}</div>
              </div>
              <span v-else>所有路径</span>
            </el-descriptions-item>
            <el-descriptions-item label="允许来源 IP">
              <div v-if="detailCurrentIPs.length" class="detail-list">
                <div v-for="ip in detailCurrentIPs" :key="ip" class="mono break-all">{{ ip }}</div>
              </div>
              <span v-else>不限制</span>
            </el-descriptions-item>
          </el-descriptions>
        </div>

        <div class="detail-main">
          <div class="detail-side-title">编辑配置</div>
          <el-form ref="detailFormRef" :model="detailForm" :rules="detailRules" label-width="100px" class="detail-form">
            <el-form-item label="名称" prop="name">
              <el-input v-model="detailForm.name" :maxlength="128" placeholder="给这个 Key 起个名字" />
            </el-form-item>
            <el-form-item label="接口权限" prop="scopes">
              <div class="scope-groups">
                <div v-for="group in scopeGroups" :key="group.label" class="scope-group">
                  <div class="scope-group-head">
                    <span class="scope-group-title">{{ group.label }}</span>
                    <div class="scope-group-actions">
                      <el-button link size="small" @click="setDetailGroupScopes(group, true)">全选</el-button>
                      <el-button link size="small" @click="setDetailGroupScopes(group, false)">清空</el-button>
                    </div>
                  </div>
                  <el-checkbox-group v-model="detailForm.scopes">
                    <el-checkbox v-for="item in group.items" :key="item.scope" :label="item.scope">
                      <span class="scope-name">{{ item.desc }}</span>
                      <span class="scope-code">{{ item.scope }}</span>
                    </el-checkbox>
                  </el-checkbox-group>
                </div>
              </div>
            </el-form-item>
            <el-form-item label="允许路径" prop="allowedPaths">
              <div class="path-field">
                <el-input
                  v-model="detailForm.allowedPaths"
                  type="textarea"
                  :rows="3"
                  placeholder="每行一个路径，如 /docs；留空或 * 表示所有路径"
                />
                <el-button class="path-field-btn" size="small" @click="openPathPicker('detail')">从目录选择</el-button>
              </div>
            </el-form-item>
            <el-form-item label="允许来源 IP" prop="allowedIPs">
              <el-input
                v-model="detailForm.allowedIPs"
                type="textarea"
                :rows="3"
                placeholder="每行一个 IP 或网段，如 192.168.1.10 或 10.0.0.0/8；留空或 * 表示不限制"
              />
            </el-form-item>
            <el-form-item label="过期时间" prop="expiresIn">
              <el-select v-model="detailForm.expiresIn" placeholder="选择过期时间" style="width: 240px;">
                <el-option v-for="opt in detailExpiryOptions" :key="opt.value" :label="opt.label" :value="opt.value" />
              </el-select>
              <div class="field-hint">修改后立即生效，正在使用该 Key 的请求会按新配置校验。</div>
            </el-form-item>
          </el-form>
        </div>
      </div>
      <template #footer>
        <el-space>
          <el-button @click="showDetailModal = false">取消</el-button>
          <el-button type="primary" :loading="detailSaving" @click="handleSaveDetail">保存</el-button>
        </el-space>
      </template>
    </el-dialog>

    <!-- OpenAPI 服务配置弹窗 -->
    <el-dialog v-model="showConfigModal" title="Open API 服务配置" width="640px" :close-on-click-modal="false">
      <el-form label-width="120px">
        <el-form-item label="启用 Open API">
          <el-switch v-model="configDraft.enabled" />
          <div class="field-hint">开启后可通过 /api/v1/open 端点提供文件访问 API</div>
        </el-form-item>
        <el-form-item label="鉴权方式">
          <el-radio-group v-model="configDraft.authMode">
            <el-radio label="none">凭证访问</el-radio>
            <el-radio label="api_key">API Key</el-radio>
          </el-radio-group>
          <div class="field-hint">
            凭证访问：接受有效的 Web 会话 JWT 或 API Key；API Key：仅接受管理端「API Key 管理」签发且带 scope 的 Key
          </div>
        </el-form-item>
        <el-form-item label="启用频率限制">
          <el-switch v-model="configDraft.rateLimitEnabled" />
          <div class="field-hint">限制 API 调用频率，防止滥用</div>
        </el-form-item>
        <el-form-item v-if="configDraft.rateLimitEnabled" label="请求频率">
          <el-input-number v-model="configDraft.requestsPerMinute" :min="1" :max="10000" />
          <span style="margin-left: 8px;">次/分钟</span>
        </el-form-item>
        <el-form-item label="访问模式">
          <el-radio-group v-model="configDraft.ipAccessMode">
            <el-radio label="allow">白名单模式</el-radio>
            <el-radio label="deny">黑名单模式</el-radio>
            <el-radio label="none">不限制</el-radio>
          </el-radio-group>
          <div class="field-hint">白名单和黑名单不能同时生效</div>
        </el-form-item>
        <el-form-item
          v-if="configDraft.ipAccessMode !== 'none'"
          :label="configDraft.ipAccessMode === 'allow' ? 'IP 白名单' : 'IP 黑名单'"
        >
          <el-input
            v-model="ipAccessListDisplay"
            type="textarea"
            :placeholder="configDraft.ipAccessMode === 'allow' ? '每行一个 IP 或 CIDR，如 192.168.1.0/24' : '每行一个 IP 或 CIDR'"
            :rows="4"
          />
        </el-form-item>
        <el-form-item v-if="configDraft.ipAccessMode === 'allow'" label="域名白名单">
          <el-input
            v-model="domainWhitelistDisplay"
            type="textarea"
            placeholder="每行一个域名，如 example.com（自动匹配其所有子域）"
            :rows="4"
          />
          <div class="field-hint">除 IP/CIDR 外，来源于这些域名（含子域）的请求也允许访问</div>
        </el-form-item>
      </el-form>
      <template #footer>
        <el-space>
          <el-button @click="showConfigModal = false">取消</el-button>
          <el-button type="primary" :loading="savingConfig" @click="saveConfig">保存配置</el-button>
        </el-space>
      </template>
    </el-dialog>

    <!-- 允许路径辅助选择：复用同一弹框，按来源写回创建/详情表单 -->
    <PathPickerDialog
      v-model="showPathPicker"
      :paths="pathPickerPaths"
      @confirm="applyPickedPaths"
    />
  </div>
</template>

<script setup>
import { ref, computed, h, onMounted } from 'vue'
import { useTableSize } from '@/composables/useTableSize'
import { ElMessage, ElMessageBox, ElButton, ElTag } from 'element-plus'
import { Setting, Document } from '@element-plus/icons-vue'
import { AdminApi, ApiKeyApi, ConfigApi, AuthApi } from '@/api'
import { TableConst, TimeUtils } from '@/utils'
import { formatErrorMessage } from '@/utils/error'
import { copyToClipboard } from '@/utils/clipboard'
import store from '@/store'
import PathPickerDialog from '@/components/common/PathPickerDialog.vue'

// Icons
const AddIcon = () => h('svg', { xmlns: 'http://www.w3.org/2000/svg', viewBox: '0 0 24 24', fill: 'currentColor' }, [
  h('path', { d: 'M19 13h-6v6h-2v-6H5v-2h6V5h2v6h6v2z' })
])

// State
const loading = ref(false)
const creating = ref(false)
const deleting = ref(false)
const savingConfig = ref(false)
const apiKeys = ref([])
const showCreateModal = ref(false)
const showRawKeyModal = ref(false)
const showDeleteModal = ref(false)
const rawKey = ref('')
const deleteTarget = ref(null)
const createFormRef = ref(null)
const currentUserId = ref(0)

const createForm = ref({
  name: '',
  scopes: [],
  allowedPaths: '',
  allowedIPs: '',
  expiresIn: 0
})

const createRules = {
  name: [{ required: true, message: '请输入名称', trigger: 'blur' }],
  scopes: [{ type: 'array', required: true, min: 1, message: '请至少勾选一项接口权限', trigger: 'change' }]
}

const openApiConfig = ref({
  enabled: false,
  authMode: 'none',
  ipAccessMode: 'none',
  ipWhitelist: '',
  ipBlacklist: '',
  domainWhitelist: '',
  rateLimitEnabled: true,
  requestsPerMinute: 60
})

// 弹窗内的临时配置副本，取消时丢弃修改
const showConfigModal = ref(false)
const configDraft = ref({ ...openApiConfig.value })
const openConfigModal = () => {
  configDraft.value = { ...openApiConfig.value }
  showConfigModal.value = true
}

// 在新标签页打开 OpenAPI 文档页（/api/v1/open/docs 会重定向到 Scalar 页面）
const openDocs = () => {
  window.open('/api/v1/open/docs', '_blank', 'noopener,noreferrer')
}

const domainWhitelistDisplay = computed({
  get: () => (configDraft.value.domainWhitelist || '').split('\n').filter(s => s.trim()).join('\n'),
  set: (val) => {
    configDraft.value.domainWhitelist = val.split('\n').map(s => s.trim()).filter(Boolean).join('\n')
  }
})

const ipAccessListDisplay = computed({
  get: () => {
    if (configDraft.value.ipAccessMode === 'allow') return configDraft.value.ipWhitelist
    if (configDraft.value.ipAccessMode === 'deny') return configDraft.value.ipBlacklist
    return ''
  },
  set: (val) => {
    if (configDraft.value.ipAccessMode === 'allow') {
      configDraft.value.ipWhitelist = val
    } else if (configDraft.value.ipAccessMode === 'deny') {
      configDraft.value.ipBlacklist = val
    }
  }
})

const pagination = ref({
  page: 1,
  pageSize: 20,
  pageSizes: [10, 20, 50],
  showSizePicker: true,
  itemCount: 0
})

// ===== API Key 调用审计 =====
const callLogLoading = ref(false)
const callLogs = ref([])
const callLogRange = ref([])
const callLogFilters = ref({ key_id: '', result: '', client_ip: '', query: '' })
const callLogPagination = ref({ page: 1, pageSize: 20, itemCount: 0 })

async function loadCallLogs() {
  callLogLoading.value = true
  try {
    const filters = { ...callLogFilters.value }
    const [from, to] = callLogRange.value || []
    if (from) filters.from = from
    if (to) filters.to = to
    const res = await ApiKeyApi.listCallLogs(callLogPagination.value.page, callLogPagination.value.pageSize, filters)
    if (res.success) {
      callLogs.value = res.data?.list || []
      callLogPagination.value.itemCount = res.data?.pagination?.total || 0
    }
  } catch (err) {
    ElMessage.error(formatErrorMessage(err, '加载调用审计失败'))
  } finally {
    callLogLoading.value = false
  }
}

// 聚合统计：按 Key 维度 + 时间序列（由后端 SQL 下推聚合，前端仅展示）
const callAggGranularity = ref('hour')
const callAgg = ref({
  summary: { total: 0, success: 0, denied: 0, avg_ms: 0, key_count: 0 },
  by_key: [],
  series: []
})

async function loadCallAggregate() {
  try {
    const filters = { ...callLogFilters.value }
    const [from, to] = callLogRange.value || []
    if (from) filters.from = from
    if (to) filters.to = to
    const res = await ApiKeyApi.aggregateCallLogs(callAggGranularity.value, filters)
    if (res.success) {
      const d = res.data || {}
      callAgg.value = {
        summary: d.summary || { total: 0, success: 0, denied: 0, avg_ms: 0, key_count: 0 },
        by_key: d.by_key || [],
        series: d.series || []
      }
    }
  } catch (err) {
    ElMessage.error(formatErrorMessage(err, '加载调用聚合失败'))
  }
}

// 柱状高度按当前序列最大值归一，保证最小可见高度
function seriesHeight(p) {
  const max = Math.max(1, ...callAgg.value.series.map((s) => s.total))
  return Math.max(2, Math.round((p.total / max) * 100)) + '%'
}

function handleCallLogSearch() {
  callLogPagination.value.page = 1
  refreshCallAudit()
}

// 明细与聚合共用同一套过滤条件，刷新时一起拉取，避免两块数据口径不一致
function refreshCallAudit() {
  loadCallLogs()
  loadCallAggregate()
}

function handleCallLogSizeChange() {
  callLogPagination.value.page = 1
  loadCallLogs()
}

function resetCallLogFilters() {
  callLogFilters.value = { key_id: '', result: '', client_ip: '', query: '' }
  callLogRange.value = []
  callLogPagination.value.page = 1
  refreshCallAudit()
}

// 可授予的接口权限目录（由后端 /admin/open-api/scopes 提供；
// 加载失败时保持为空，不回退到前端内置清单——目录缺失即后端异常态）
const scopeCatalog = ref([])

// 按分组聚合权限项，供创建弹窗分组渲染
const scopeGroups = computed(() => {
  const groups = []
  const map = new Map()
  for (const item of scopeCatalog.value) {
    if (!map.has(item.group)) {
      const g = { label: item.group, items: [] }
      map.set(item.group, g)
      groups.push(g)
    }
    map.get(item.group).items.push(item)
  }
  return groups
})

// 整组全选 / 清空
const applyGroupScopes = (group, checked, state) => {
  const names = group.items.map((i) => i.scope)
  const rest = state.scopes.filter((s) => !names.includes(s))
  state.scopes = checked ? [...rest, ...names] : rest
}
const setGroupScopes = (group, checked) => applyGroupScopes(group, checked, createForm.value)
const setDetailGroupScopes = (group, checked) => applyGroupScopes(group, checked, detailForm.value)

// 权限展示：兼容旧版 reader/writer 等合并权限
const scopeLabels = (scopes) => (scopes || '').split(',').map((s) => s.trim()).filter(Boolean)

const expiryOptions = [
  { label: '永不过期', value: 0 },
  { label: '7 天', value: 7 * 24 * 60 * 60 },
  { label: '30 天', value: 30 * 24 * 60 * 60 },
  { label: '90 天', value: 90 * 24 * 60 * 60 },
  { label: '1 年', value: 365 * 24 * 60 * 60 }
]

// ===== API Key 详情 / 编辑 =====
const showDetailModal = ref(false)
const detailLoading = ref(false)
const detailSaving = ref(false)
const detailKey = ref(null)
const detailFormRef = ref(null)
// expiresIn 为 -1 表示保持当前过期时间不变
const detailForm = ref({ name: '', scopes: [], allowedPaths: '', allowedIPs: '', expiresIn: -1 })
const detailRules = {
  name: [{ required: true, message: '请输入名称', trigger: 'blur' }],
  scopes: [{ type: 'array', required: true, min: 1, message: '请至少勾选一项接口权限', trigger: 'change' }]
}
const detailExpiryOptions = computed(() => [
  { label: '保持当前过期时间', value: -1 },
  ...expiryOptions
])

const detailStatus = computed(() => {
  const row = detailKey.value
  if (!row) return { text: '-', type: 'info' }
  if (row.expires_at && new Date(row.expires_at) < new Date()) return { text: '已过期', type: 'danger' }
  return row.status === 'active' ? { text: '启用', type: 'success' } : { text: '禁用', type: 'info' }
})

const formatTime = (v) => (v ? TimeUtils.formatDateTime(v) : '-')

// 左侧只读信息：当前权限 / 路径 / 来源 IP（反映已保存的值，不随右侧编辑草稿变化）
const splitLines = (v) => (v || '').split(/[\n,]/).map((s) => s.trim()).filter(Boolean)

const detailCurrentScopes = computed(() => scopeLabels(detailKey.value?.scopes).map((scope) => {
  const item = scopeCatalog.value.find((i) => i.scope === scope)
  return { scope, label: item ? item.desc : scope, type: item ? '' : 'success' }
}))
const detailCurrentPaths = computed(() => splitLines(detailKey.value?.allowed_paths))
const detailCurrentIPs = computed(() => splitLines(detailKey.value?.allowed_ips))

// ===== 允许路径：辅助选择目录弹框（创建与详情编辑共用） =====
const showPathPicker = ref(false)
const pathPickerTarget = ref('create')
const pathPickerPaths = computed(() => splitLines(
  pathPickerTarget.value === 'detail' ? detailForm.value.allowedPaths : createForm.value.allowedPaths
))
const openPathPicker = (target) => {
  pathPickerTarget.value = target
  showPathPicker.value = true
}
const applyPickedPaths = (paths) => {
  const value = paths.join('\n')
  if (pathPickerTarget.value === 'detail') {
    detailForm.value.allowedPaths = value
  } else {
    createForm.value.allowedPaths = value
  }
}

// 允许路径中的通配值：留空或 * / 表示不限制
const ALLOW_ALL_PATHS = new Set(['*', '/'])

// 保存前检查允许路径是否存在；不存在的目录经用户确认后自动创建
const ensureAllowedPathsExist = async (raw) => {
  const paths = splitLines(raw).filter((p) => !ALLOW_ALL_PATHS.has(p))
  if (!paths.length) return true

  let missing = []
  try {
    const res = await AdminApi.checkDirectories(paths)
    if (!res.success) {
      ElMessage.error(res.message || '检查目录失败')
      return false
    }
    missing = res.data?.missing || []
  } catch (err) {
    ElMessage.error(formatErrorMessage(err, '检查目录失败'))
    return false
  }
  if (!missing.length) return true

  try {
    await ElMessageBox.confirm(
      `以下目录不存在：${missing.join('、')}。是否自动创建后继续保存？`,
      '目录不存在',
      { type: 'warning', confirmButtonText: '创建并保存', cancelButtonText: '返回修改' }
    )
  } catch {
    return false
  }

  try {
    const res = await AdminApi.createDirectories(missing)
    if (!res.success) {
      ElMessage.error(res.message || '创建目录失败')
      return false
    }
    const failed = res.data?.failed || []
    if (failed.length) {
      ElMessage.error(`目录创建失败：${failed.map((f) => `${f.path}（${f.message}）`).join('、')}`)
      return false
    }
    return true
  } catch (err) {
    ElMessage.error(formatErrorMessage(err, '创建目录失败'))
    return false
  }
}

async function openDetail(row) {
  showDetailModal.value = true
  detailLoading.value = true
  detailKey.value = row
  try {
    const res = await ApiKeyApi.get(row.id)
    if (res.success && res.data) detailKey.value = res.data
  } catch (err) {
    ElMessage.error(formatErrorMessage(err, '加载详情失败'))
    showDetailModal.value = false
    return
  } finally {
    detailLoading.value = false
  }
  const key = detailKey.value || row
  detailForm.value = {
    name: key.name || '',
    scopes: scopeLabels(key.scopes),
    allowedPaths: key.allowed_paths || '',
    allowedIPs: key.allowed_ips || '',
    expiresIn: -1
  }
}

async function handleSaveDetail() {
  try { await detailFormRef.value?.validate() } catch { return }
  if (!detailKey.value) return
  if (!(await ensureAllowedPathsExist(detailForm.value.allowedPaths))) return

  detailSaving.value = true
  try {
    const payload = {
      name: detailForm.value.name.trim(),
      scopes: detailForm.value.scopes.join(','),
      allowed_paths: detailForm.value.allowedPaths.trim(),
      allowed_ips: detailForm.value.allowedIPs.trim()
    }
    if (detailForm.value.expiresIn >= 0) payload.expires_in = detailForm.value.expiresIn
    const res = await ApiKeyApi.update(detailKey.value.id, payload)
    if (res.success) {
      ElMessage.success('已保存，配置对新请求立即生效')
      showDetailModal.value = false
      loadApiKeys()
    } else {
      ElMessage.error(res.message || '保存失败')
    }
  } catch (err) {
    ElMessage.error(formatErrorMessage(err, '保存失败'))
  } finally {
    detailSaving.value = false
  }
}

// el-table-v2 需要数值宽高，实时测量容器
const { containerRef: tableWrapRef, tableWidth, tableHeight, updateTableSize } = useTableSize({ minHeight: 0, fallbackWidth: 600, fallbackHeight: 400 })

// Columns
const columns = computed(() => [
  { title: '名称', key: 'name', minWidth: 180, flexGrow: 1,
    cellRenderer: ({ rowData: row }) => h('div', { class: 'file-name-cell', title: row.name || '' }, [
      h('span', { class: 'file-link' }, row.name || '-')
    ]) },
  { title: 'Key ID', key: 'key_id', dataKey: 'key_id', width: 250,
    cellRenderer: ({ rowData }) => h('span', { class: 'mono', title: rowData.key_id || '' }, rowData.key_id || '-') },
  {
    title: '状态', key: 'status', width: 80,
    cellRenderer: ({ rowData: row }) => {
      const now = new Date()
      const isExpired = row.expires_at && new Date(row.expires_at) < now
      if (isExpired) return h(ElTag, { size: 'small', type: 'danger' }, () => '已过期')
      return h(ElTag, { size: 'small', type: row.status === 'active' ? 'success' : 'info' },
        () => row.status === 'active' ? '启用' : '禁用')
    }
  },
  {
    title: '创建时间', key: 'created_at', width: 170,
    cellRenderer: ({ rowData: row }) => row.created_at ? TimeUtils.formatDateTime(row.created_at) : '-'
  },
  {
    title: '过期时间', key: 'expires_at', width: 170,
    cellRenderer: ({ rowData: row }) => {
      if (!row.expires_at) return '永不过期'
      return TimeUtils.formatDateTime(row.expires_at)
    }
  },
  {
    title: '操作',
    key: 'actions',
    width: 240,
    fixed: 'right',
    cellRenderer: ({ rowData: row }) => {
      const now = new Date()
      const isExpired = row.expires_at && new Date(row.expires_at) < now

      return h('div', { style: 'display: flex; gap: 8px;' }, [
        h(ElButton, { size: 'small', link: true, type: 'primary', onClick: () => openDetail(row) }, () => '详情'),
        h(ElButton, {
          size: 'small',
          link: true,
          type: isExpired || row.status === 'disabled' ? 'success' : 'warning',
          disabled: isExpired,
          onClick: () => toggleStatus(row)
        }, () => isExpired ? '已过期' : (row.status === 'active' ? '禁用' : '启用')),
        h(ElButton, { size: 'small', link: true, type: 'danger', onClick: () => confirmDelete(row) }, () => '删除')
      ])
    }
  }
])

// Methods
async function loadConfig() {
  try {
    const data = await ConfigApi.get()
    if (data.success && data.data) {
      const cfg = data.data.open_api || {}
      openApiConfig.value = {
        enabled: cfg.enabled ?? false,
        authMode: cfg.auth_mode || 'none',
        ipAccessMode: cfg.ip_access_mode || 'none',
        ipWhitelist: (cfg.ip_whitelist || []).join('\n'),
        ipBlacklist: (cfg.ip_blacklist || []).join('\n'),
        domainWhitelist: (cfg.domain_whitelist || []).join('\n'),
        rateLimitEnabled: cfg.rate_limit_enabled ?? true,
        requestsPerMinute: cfg.requests_per_minute || 60
      }
    }
  } catch (e) {
    console.error('加载配置失败', e)
  }
}

async function saveConfig() {
  savingConfig.value = true
  try {
    const draft = configDraft.value
    const data = await ConfigApi.save({
      open_api: {
        enabled: draft.enabled,
        auth_mode: draft.authMode,
        ip_access_mode: draft.ipAccessMode,
        ip_whitelist: draft.ipWhitelist.split('\n').filter(ip => ip.trim()),
        ip_blacklist: draft.ipBlacklist.split('\n').filter(ip => ip.trim()),
        domain_whitelist: draft.domainWhitelist.split('\n').filter(d => d.trim()),
        rate_limit_enabled: draft.rateLimitEnabled,
        requests_per_minute: draft.requestsPerMinute
      }
    })
    if (data.success) {
      openApiConfig.value = { ...draft }
      showConfigModal.value = false
      ElMessage.success('配置已保存')
      // 更新 store 中的 openApiEnabled
      store.setConfig({ openApiEnabled: draft.enabled })
    } else {
      ElMessage.error(data.message || '保存失败')
    }
  } catch (e) {
    ElMessage.error(formatErrorMessage(e, '保存失败'))
  } finally {
    savingConfig.value = false
  }
}

function handlePageChange() {
  loadApiKeys()
}

function handlePageSizeChange() {
  pagination.value.page = 1
  loadApiKeys()
}

async function loadScopeCatalog() {
  try {
    const res = await ApiKeyApi.listScopes()
    if (res.success && Array.isArray(res.data?.scopes) && res.data.scopes.length) {
      scopeCatalog.value = res.data.scopes
    }
    // 空目录亦为后端返回的真实结果，保持为空而非填充内置清单
  } catch (e) {
    // 加载失败保持为空：权限目录缺失时创建 Key 的权限勾选不可用，
    // 属后端异常态，不再回退到前端内置清单
    console.error('加载接口权限目录失败:', e)
  }
}

async function loadApiKeys() {
  loading.value = true
  try {
    const res = await ApiKeyApi.list(pagination.value.page, pagination.value.pageSize)
    if (res.success) {
      apiKeys.value = res.data?.keys || []
      pagination.value.itemCount = res.data?.total || 0
    }
  } catch (err) {
    ElMessage.error(formatErrorMessage(err, '加载失败'))
  } finally {
    loading.value = false
  }
}

async function loadCurrentUser() {
  try {
    const res = await AuthApi.getUserInfo()
    if (res.success && res.data?.uuid) {
      const usersRes = await (await import('@/api')).AdminApi.getUsers(1, 1000)
      if (usersRes.success) {
        const user = usersRes.data?.users?.find(u => u.uuid === res.data.uuid)
        if (user) currentUserId.value = user.id
      }
    }
  } catch (e) {
    console.error('获取当前用户失败', e)
  }
}

async function handleCreate() {
  try { await createFormRef.value?.validate() } catch { return }
  if (!(await ensureAllowedPathsExist(createForm.value.allowedPaths))) return

  creating.value = true
  try {
    const res = await ApiKeyApi.create({
      name: createForm.value.name,
      user_id: currentUserId.value || 1,
      scopes: createForm.value.scopes.join(','),
      allowed_paths: createForm.value.allowedPaths.trim(),
      allowed_ips: createForm.value.allowedIPs.trim(),
      expires_in: createForm.value.expiresIn
    })
    if (res.success) {
      ElMessage.success('API Key 创建成功')
      showCreateModal.value = false
      rawKey.value = res.data?.raw_key || ''
      showRawKeyModal.value = true
      loadApiKeys()
      createForm.value = { name: '', scopes: [], allowedPaths: '', allowedIPs: '', expiresIn: 0 }
    } else {
      ElMessage.error(res.message || '创建失败')
    }
  } catch (err) {
    ElMessage.error(formatErrorMessage(err, '创建失败'))
  } finally {
    creating.value = false
  }
}

async function copyRawKey() {
  const ok = await copyToClipboard(rawKey.value)
  if (ok) {
    ElMessage.success('已复制到剪贴板')
  } else {
    ElMessage.error('复制失败')
  }
}

async function toggleStatus(row) {
  const newStatus = row.status === 'active' ? 'disabled' : 'active'
  const action = newStatus === 'active' ? '启用' : '禁用'
  try {
    await ElMessageBox.confirm(
      `确定要${action} API Key「${row.name}」吗？${newStatus === 'disabled' ? '禁用后该 Key 的请求将立即被拒绝。' : '启用后该 Key 可立即恢复调用。'}`,
      `确认${action}`,
      { type: 'warning', confirmButtonText: action, cancelButtonText: '取消' }
    )
  } catch {
    return
  }

  try {
    const res = await ApiKeyApi.updateStatus(row.id, newStatus)
    if (res.success) {
      ElMessage.success(newStatus === 'active' ? '已启用' : '已禁用')
      loadApiKeys()
    } else {
      ElMessage.error(res.message || '操作失败')
    }
  } catch (err) {
    ElMessage.error(formatErrorMessage(err, '操作失败'))
  }
}

function confirmDelete(row) {
  deleteTarget.value = row
  showDeleteModal.value = true
}

async function handleDelete() {
  if (!deleteTarget.value) return
  deleting.value = true
  try {
    const res = await ApiKeyApi.delete(deleteTarget.value.id)
    if (res.success) {
      ElMessage.success('已删除')
      showDeleteModal.value = false
      loadApiKeys()
    } else {
      ElMessage.error(res.message || '删除失败')
    }
  } catch (err) {
    ElMessage.error(formatErrorMessage(err, '删除失败'))
  } finally {
    deleting.value = false
  }
}

onMounted(() => {
  loadConfig()
  loadScopeCatalog()
  loadApiKeys()
  loadCallLogs()
  loadCallAggregate()
  loadCurrentUser()
})
</script>

<style lang="less" scoped>
@import '@/styles/variables.less';

.admin-openapi {
  .table-v2-wrap {
    height: 420px;
  }

  .audit-card {
    margin-top: 16px;
  }

  .audit-summary {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: 24px;
    padding: 4px 0 12px;
  }

  .audit-stat {
    display: flex;
    flex-direction: column;
    line-height: 1.4;
  }

  .audit-stat-label {
    font-size: @font-size-xs;
    color: @text-color-secondary;
  }

  .audit-stat-value {
    font-size: 20px;
    font-weight: 600;
    color: @text-color;
  }

  .audit-stat-danger {
    color: @error-color;
  }

  .audit-stat-actions {
    margin-left: auto;
  }

  .audit-series {
    display: flex;
    align-items: flex-end;
    gap: 2px;
    height: 96px;
    padding: 8px 0 0;
    margin-bottom: 12px;
    border-bottom: 1px solid @border-color-light;
    overflow: hidden;
  }

  .audit-series-bar {
    flex: 1 1 0;
    display: flex;
    align-items: flex-end;
    min-width: 2px;
    height: 100%;
  }

  .audit-series-fill {
    display: block;
    width: 100%;
    background: @primary-color;
    border-radius: 2px 2px 0 0;
    opacity: 0.75;
    transition: height 0.2s ease;
  }

  .audit-by-key {
    margin-bottom: 16px;
  }

  .audit-by-key-title {
    margin-bottom: 8px;
    font-size: @font-size-sm;
    font-weight: 600;
    color: @text-color;
  }

  .audit-filters {
    display: flex;
    flex-wrap: wrap;
    gap: 8px;
    margin-bottom: 12px;
  }

  .audit-list-hint {
    margin-bottom: 8px;
    font-size: @font-size-xs;
    color: @text-color-secondary;
  }

  .audit-key-cell {
    display: flex;
    flex-direction: column;
    line-height: 1.4;
  }

  .audit-key-id {
    font-family: @font-family-mono;
    font-size: @font-size-xs;
    color: @text-color-secondary;
  }

  .audit-method {
    display: inline-block;
    min-width: 48px;
    margin-right: 6px;
    font-family: @font-family-mono;
    color: @text-color-secondary;
  }
}

// 以下样式用于创建弹窗（Element Plus 会 Teleport 到 body，不能嵌套在 .admin-openapi 下）
.scope-groups {
  display: flex;
  flex-direction: column;
  gap: 8px;
  width: 100%;
}

.scope-group {
  border: 1px solid @border-color-light;
  border-radius: @border-radius-sm;
  padding: 6px 10px 8px;

  :deep(.el-checkbox-group) {
    display: flex;
    flex-direction: column;
    gap: 2px;
  }

  :deep(.el-checkbox) {
    height: auto;
    margin-right: 0;
  }

  :deep(.el-checkbox__label) {
    display: inline-flex;
    align-items: baseline;
    gap: 8px;
    white-space: normal;
    line-height: 1.6;
  }
}

.scope-group-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
}

.scope-group-title {
  font-size: @font-size-xs;
  font-weight: 600;
  color: @text-color;
}

.scope-group-actions {
  display: flex;
  align-items: center;
  gap: 4px;
}

.scope-name {
  font-size: @font-size-xs;
  color: @text-color;
}

.scope-code {
  font-family: @font-family-mono;
  font-size: @font-size-xs;
  color: @text-color-secondary;
}

// 详情弹窗（同样 Teleport 到 body）：左信息 / 右编辑
.detail-layout {
  display: flex;
  gap: 16px;
  align-items: flex-start;
}

.detail-side {
  flex: 0 0 320px;
  min-width: 0;
}

.detail-main {
  flex: 1;
  min-width: 0;
}

.detail-side-title {
  font-size: @font-size-base;
  font-weight: 600;
  margin-bottom: 8px;
}

.detail-meta {
  margin-bottom: 16px;

  :deep(.el-descriptions__label) {
    width: 90px;
  }
}

.detail-meta-gap {
  margin-top: 8px;
}

// 允许路径输入框 + 辅助选择按钮
.path-field {
  display: flex;
  align-items: flex-start;
  gap: 8px;
  width: 100%;

  .el-textarea {
    flex: 1;
    min-width: 0;
  }
}

.path-field-btn {
  flex: 0 0 auto;
}

.detail-current-scopes {
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
}

.detail-scope-tag {
  max-width: 100%;
}

.detail-list {
  display: flex;
  flex-direction: column;
  gap: 2px;
}

.break-all {
  word-break: break-all;
}

@media (max-width: 900px) {
  .detail-layout {
    flex-direction: column;
  }

  .detail-side {
    flex: 1 1 auto;
    width: 100%;
  }
}

.detail-form {
  .el-form-item {
    margin-bottom: 14px;
  }
}

.mono {
  font-family: @font-family-mono;
}
</style>
