<template>
  <div class="admin-api-key page-container">
    <div class="header-section">
      <div class="header-left">
        <h2>API Key 管理</h2>
        <p class="description">管理 Open API 访问密钥，用于外部程序访问</p>
      </div>
    </div>

    <!-- 统计卡片 -->
    <el-row :gutter="16" style="margin-bottom: 16px;">
      <el-col :span="8">
        <el-card class="stat-card" shadow="never">
          <div class="stat-content">
            <div class="stat-value" style="color: var(--el-color-primary);">{{ stats.active }}</div>
            <div class="stat-label">活跃 Key</div>
          </div>
        </el-card>
      </el-col>
      <el-col :span="8">
        <el-card class="stat-card" shadow="never">
          <div class="stat-content">
            <div class="stat-value" style="color: var(--el-color-warning);">{{ stats.total }}</div>
            <div class="stat-label">总计</div>
          </div>
        </el-card>
      </el-col>
      <el-col :span="8">
        <el-card class="stat-card" shadow="never">
          <div class="stat-content">
            <div class="stat-value" style="color: var(--el-color-danger);">{{ stats.expired }}</div>
            <div class="stat-label">已过期</div>
          </div>
        </el-card>
      </el-col>
    </el-row>

    <!-- 操作栏 -->
    <el-space style="margin-bottom: 16px;">
      <el-button type="primary" @click="showCreateModal = true">
        <el-icon class="el-icon--left"><component :is="AddIcon" /></el-icon>
        创建 API Key
      </el-button>
      <el-button @click="loadApiKeys" :loading="loading">刷新</el-button>
    </el-space>

    <!-- API Key 列表 -->
    <el-card shadow="never">
      <div ref="tableWrapRef" class="table-v2-wrap">
        <el-table-v2
          :columns="columns"
          :data="apiKeys"
          :width="tableWidth"
          :height="tableHeight"
          row-key="id"
        :row-height="TableConst.ROW_HEIGHT" />
        <div v-if="loading" class="table-loading-mask">
          <el-icon class="is-loading" :size="22"><Loading /></el-icon>
        </div>
      </div>
      <div class="pagination-wrap">
        <el-pagination
          v-if="pagination.itemCount > 0"
          v-model:current-page="pagination.page"
          v-model:page-size="pagination.pageSize"
          :total="pagination.itemCount"
          :page-sizes="[10, 20, 50]"
          layout="total, sizes, prev, pager, next, jumper"
          @current-change="handlePageChange"
          @size-change="handlePageSizeChange"
        />
      </div>
    </el-card>

    <!-- 创建 API Key 弹窗 -->
    <el-dialog v-model="showCreateModal" title="创建 API Key" width="900px">
      <el-form ref="createFormRef" :model="createForm" :rules="createRules" label-width="100px">
        <el-form-item label="名称" prop="name">
          <el-input v-model="createForm.name" :maxlength="128" placeholder="给这个 Key 起个名字" />
        </el-form-item>
        <el-form-item label="权限范围" prop="scopes">
          <el-select v-model="createForm.scopes" placeholder="选择权限范围" style="width: 100%;">
            <el-option
              v-for="opt in scopeOptions"
              :key="opt.value"
              :label="opt.label"
              :value="opt.value"
            />
          </el-select>
          <span class="field-hint">open_api:reader - 读取文件列表、搜索、下载、详情、存在性查询<br>
            open_api:writer - 额外包含上传、覆盖、删除、重命名（备注与依赖树已并入文件详情）</span>
        </el-form-item>
        <el-form-item label="允许路径" prop="allowedPaths">
          <div class="path-field">
            <el-input
              v-model="createForm.allowedPaths"
              type="textarea"
              :rows="3"
              placeholder="每行一个路径，如 /docs；留空或 * 表示所有路径"
            />
            <el-button class="path-field-btn" size="small" @click="showPathPicker = true">从目录选择</el-button>
          </div>
          <span class="field-hint">仅约束公开目录操作；配置为目录时包含其所有子路径</span>
        </el-form-item>
        <el-form-item label="允许来源 IP" prop="allowedIPs">
          <el-input
            v-model="createForm.allowedIPs"
            type="textarea"
            :rows="3"
            placeholder="每行一个 IP 或网段，如 192.168.1.10 或 10.0.0.0/8；留空或 * 表示不限制来源 IP"
          />
          <span class="field-hint">支持单个 IP、IP 段（CIDR）、IPv4/IPv6；填写后仅允许列表内的来源地址调用该 Key</span>
        </el-form-item>
        <el-form-item label="过期时间" prop="expiresIn">
          <el-select v-model="createForm.expiresIn" placeholder="选择过期时间" style="width: 100%;">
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
        <div style="display: flex; justify-content: flex-end; gap: 8px;">
          <el-button @click="showCreateModal = false">取消</el-button>
          <el-button type="primary" :loading="creating" @click="handleCreate">创建</el-button>
        </div>
      </template>
    </el-dialog>

    <!-- 显示新创建的 Key 弹窗 -->
    <el-dialog v-model="showRawKeyModal" title="API Key 已创建" width="600px">
      <el-alert type="warning" :show-icon="false">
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
        <div style="display: flex; justify-content: flex-end; gap: 8px;">
          <el-button @click="copyRawKey">复制</el-button>
          <el-button type="primary" @click="showRawKeyModal = false">关闭</el-button>
        </div>
      </template>
    </el-dialog>

    <!-- 确认删除对话框 -->
    <el-dialog v-model="showDeleteModal" title="确认删除" width="400px">
      <el-alert type="error" :closable="false">
        确定要删除 API Key「{{ deleteTarget?.name }}」吗？此操作不可恢复。
      </el-alert>
      <template #footer>
        <div style="display: flex; justify-content: flex-end; gap: 8px;">
          <el-button @click="showDeleteModal = false">取消</el-button>
          <el-button type="danger" :loading="deleting" @click="handleDelete">删除</el-button>
        </div>
      </template>
    </el-dialog>

    <!-- 允许路径辅助选择弹框 -->
    <PathPickerDialog
      v-model="showPathPicker"
      :paths="splitLines(createForm.allowedPaths)"
      @confirm="(paths) => { createForm.allowedPaths = paths.join('\n') }"
    />
  </div>
</template>

<script setup>
import { ref, computed, h, onMounted, onUnmounted } from 'vue'
import { ElMessage, ElMessageBox, ElTag, ElButton, ElPopconfirm } from 'element-plus'
import { Loading } from '@element-plus/icons-vue'
import { ApiKeyApi, AuthApi } from '../api'
import { TableConst, TimeUtils } from '@/utils'
import { formatErrorMessage } from '@/utils/error'
import { copyToClipboard } from '@/utils/clipboard'
import PathPickerDialog from '@/components/common/PathPickerDialog.vue'

// Icons
const AddIcon = () => h('svg', { xmlns: 'http://www.w3.org/2000/svg', viewBox: '0 0 24 24', fill: 'currentColor' }, [
  h('path', { d: 'M19 13h-6v6h-2v-6H5v-2h6V5h2v6h6v2z' })
])

// State
const loading = ref(false)
const creating = ref(false)
const deleting = ref(false)
const apiKeys = ref([])
const showCreateModal = ref(false)
const showRawKeyModal = ref(false)
const showDeleteModal = ref(false)
const rawKey = ref('')
const deleteTarget = ref(null)
const createFormRef = ref(null)
const currentUserId = ref(0)

// 允许路径辅助选择弹框
const showPathPicker = ref(false)
const splitLines = (v) => (v || '').split(/[\n,]/).map((s) => s.trim()).filter(Boolean)

const createForm = ref({
  name: '',
  scopes: 'open_api:reader',
  allowedPaths: '',
  allowedIPs: '',
  expiresIn: 0
})

const createRules = {
  name: [{ required: true, message: '请输入名称', trigger: 'blur' }]
}

const pagination = ref({
  page: 1,
  pageSize: 20,
  pageSizes: [10, 20, 50],
  showSizePicker: true,
  itemCount: 0
})

const scopeOptions = [
  { label: '读取 (open_api:reader)', value: 'open_api:reader' },
  { label: '读写 (open_api:writer)', value: 'open_api:writer' }
]

const expiryOptions = [
  { label: '永不过期', value: 0 },
  { label: '7 天', value: 7 * 24 * 60 * 60 },
  { label: '30 天', value: 30 * 24 * 60 * 60 },
  { label: '90 天', value: 90 * 24 * 60 * 60 },
  { label: '1 年', value: 365 * 24 * 60 * 60 }
]

// Stats
const stats = computed(() => {
  const total = apiKeys.value.length
  const active = apiKeys.value.filter(k => k.status === 'active').length
  const now = new Date()
  const expired = apiKeys.value.filter(k => k.expires_at && new Date(k.expires_at) < now).length
  return { total, active, expired }
})

// el-table-v2 需要数值宽高，实时测量容器
const tableWrapRef = ref(null)
const tableWidth = ref(600)
const tableHeight = ref(400)
let tableResizeObs = null
const updateTableSize = () => {
  const el = tableWrapRef.value
  if (el) {
    tableWidth.value = el.clientWidth || 600
    tableHeight.value = el.clientHeight || 400
  }
}

// Columns (el-table-v2)
const columns = [
  { key: 'id', dataKey: 'id', title: 'ID', width: 60 },
  { key: 'name', dataKey: 'name', title: '名称', minWidth: 180, flexGrow: 1,
    cellRenderer: ({ rowData: row }) => h('div', { class: 'file-name-cell', title: row.name || '' }, [
      h('span', { class: 'file-link' }, row.name || '-')
    ]) },
  { key: 'key_id', dataKey: 'key_id', title: 'Key ID', width: 140 },
  {
    key: 'scopes', title: '权限', width: 160,
    cellRenderer: ({ rowData: row }) => h(ElTag, { size: 'small', type: row.scopes === 'open_api:writer' ? 'success' : 'info' },
      () => row.scopes)
  },
  {
    key: 'allowed_paths', title: '允许路径', width: 180,
    cellRenderer: ({ rowData: row }) => {
      const paths = (row.allowed_paths || '').split('\n').filter(Boolean)
      const text = paths.length ? paths.join(', ') : '所有路径'
      return h('div', { title: text, style: 'overflow: hidden; text-overflow: ellipsis; white-space: nowrap;' }, text)
    }
  },
  {
    key: 'allowed_ips', title: '允许来源 IP', width: 180,
    cellRenderer: ({ rowData: row }) => {
      const ips = (row.allowed_ips || '').split('\n').filter(Boolean)
      const text = ips.length ? ips.join(', ') : '不限制'
      return h('div', { title: text, style: 'overflow: hidden; text-overflow: ellipsis; white-space: nowrap;' }, text)
    }
  },
  {
    key: 'status', title: '状态', width: 80,
    cellRenderer: ({ rowData: row }) => {
      const now = new Date()
      const isExpired = row.expires_at && new Date(row.expires_at) < now
      if (isExpired) return h(ElTag, { size: 'small', type: 'danger' }, () => '已过期')
      return h(ElTag, { size: 'small', type: row.status === 'active' ? 'success' : 'info' },
        () => row.status === 'active' ? '活跃' : '禁用')
    }
  },
  {
    key: 'created_at', title: '创建时间', width: 170,
    cellRenderer: ({ rowData: row }) => row.created_at ? TimeUtils.formatDateTime(row.created_at) : '-'
  },
  {
    key: 'expires_at', title: '过期时间', width: 170,
    cellRenderer: ({ rowData: row }) => {
      if (!row.expires_at) return '永不过期'
      return TimeUtils.formatDateTime(row.expires_at)
    }
  },
  {
    key: 'actions',
    title: '操作',
    width: 200,
    fixed: 'right',
    cellRenderer: ({ rowData: row }) => {
      const now = new Date()
      const isExpired = row.expires_at && new Date(row.expires_at) < now

      return h('div', { style: 'display:flex;align-items:center;gap:8px;' }, [
        h(ElButton, {
          size: 'small',
          link: true,
          type: isExpired || row.status === 'disabled' ? 'success' : 'warning',
          disabled: isExpired,
          onClick: () => toggleStatus(row)
        }, () => isExpired ? '已过期' : (row.status === 'active' ? '禁用' : '启用')),
        h(ElPopconfirm, {
          title: '确定删除？',
          confirmButtonText: '删除',
          cancelButtonText: '取消',
          width: 160,
          onConfirm: () => confirmDelete(row)
        }, {
          reference: () => h(ElButton, { size: 'small', link: true, type: 'danger' }, () => '删除')
        })
      ])
    }
  }
]

// Methods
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
      // 获取用户列表来找到 userId
      const usersRes = await (await import('../api')).AdminApi.getUsers(1, 1000)
      if (usersRes.success) {
        const user = usersRes.data?.users?.find(u => u.uuid === res.data.uuid)
        if (user) {
          currentUserId.value = user.id
        }
      }
    }
  } catch (e) {
    console.error('获取当前用户失败', e)
  }
}

async function handleCreate() {
  try {
    await createFormRef.value?.validate()
  } catch {
    return
  }

  creating.value = true
  try {
    const res = await ApiKeyApi.create({
      name: createForm.value.name,
      user_id: currentUserId.value || 1,
      scopes: createForm.value.scopes,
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
      // 重置表单
      createForm.value = { name: '', scopes: 'open_api:reader', allowedPaths: '', allowedIPs: '', expiresIn: 0 }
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
  try {
    const newStatus = row.status === 'active' ? 'disabled' : 'active'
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

function handlePageChange(page) {
  pagination.value.page = page
  loadApiKeys()
}

function handlePageSizeChange(size) {
  pagination.value.pageSize = size
  pagination.value.page = 1
  loadApiKeys()
}

onMounted(() => {
  loadApiKeys()
  loadCurrentUser()
  updateTableSize()
  tableResizeObs = new ResizeObserver(updateTableSize)
  if (tableWrapRef.value) {
    tableResizeObs.observe(tableWrapRef.value)
  }
})

onUnmounted(() => {
  tableResizeObs?.disconnect()
})
</script>

<style lang="less" scoped>
@import '@/styles/variables.less';

.admin-api-key {
  .stat-card .stat-content {
    gap: 12px;
  }

  .stat-card .stat-value {
    font-size: @font-size-xxl;
    font-weight: 700;
  }

  .table-v2-wrap {
    height: 480px;
  }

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
}
</style>
