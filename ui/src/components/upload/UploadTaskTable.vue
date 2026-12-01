<template>
  <div class="upload-task-table" v-loading="loading">
    <el-table
      :data="tasks"
      size="small"
      stripe
    >
      <el-table-column prop="file_name" label="文件名" show-overflow-tooltip />
      <el-table-column prop="_type" label="上传类型" width="105">
        <template #default="{ row }">
          <el-tag :type="elTagType(typeMap[row._type]?.type || 'default')" size="small">{{ typeMap[row._type]?.text || '-' }}</el-tag>
        </template>
      </el-table-column>
      <el-table-column prop="progress" label="进度" width="120">
        <template #default="{ row }">
          <el-progress
            v-if="getProgress(row) !== null"
            :percentage="getProgress(row)"
            :stroke-width="20"
            :text-inside="true"
            :status="row.status === 'completed' ? 'success' : undefined"
          />
          <span v-else>-</span>
        </template>
      </el-table-column>
      <el-table-column prop="file_size" label="文件大小" width="100">
        <template #default="{ row }">{{ row.file_size ? formatSize(row.file_size) : '-' }}</template>
      </el-table-column>
      <el-table-column prop="completed_at" label="完成时间" width="155">
        <template #default="{ row }">
          <span>{{ TimeUtils.formatDateTime(row.completed_at) }} </span>
        </template>
      </el-table-column>
      <el-table-column label="操作" width="180">
        <template #default="{ row }">
        <el-button :disabled="!['failed', 'cancelled'].includes(row.status)" size="small" type="primary" @click="handleRetry(row)">重试</el-button>
          <el-button :disabled="!['pending', 'downloading', 'uploading', 'in_progress'].includes(row.status)" size="small" type="warning" @click="handleCancel(row)">取消</el-button>
        </template>
      </el-table-column>
    </el-table>
    <AppPagination
      v-model:page="pagination.page"
      v-model:page-size="pagination.pageSize"
      :page-sizes="pagination.pageSizes"
      :total="allTasks.length"
      layout="total, sizes, prev, pager, next, jumper"
      :background="false"
      @update:page-size="onSizeChange"
    />
  </div>
</template>

<script setup>
import { ref, computed, onMounted, onUnmounted, watch } from 'vue'
import { ElMessage } from 'element-plus'
import { UploadApi } from '../../api'
import { TimeUtils } from '../../utils'

const props = defineProps({
  type: { type: String, required: true },
  // 所属弹框是否可见：每次弹框打开时重新拉取，避免内容只挂载一次导致新任务看不到
  visible: { type: Boolean, default: true }
})

const loading = ref(false)
const allTasks = ref([])
const pagination = ref({ page: 1, pageSize: 10, pageSizes: [10, 20, 50, 100] })

// 表格数据为「上传会话 + URL 任务」合并后的当前页切片（客户端分页）
const tasks = computed(() => {
  const start = (pagination.value.page - 1) * pagination.value.pageSize
  return allTasks.value.slice(start, start + pagination.value.pageSize)
})

function onSizeChange() {
  pagination.value.page = 1
}

const statusMap = {
  'in_progress': { type: 'info', text: '上传中' },
  'uploading': { type: 'info', text: '上传中' },
  'pending': { type: 'warning', text: '等待中' },
  'downloading': { type: 'info', text: '上传中' },
  'completed': { type: 'success', text: '已完成' },
  'failed': { type: 'error', text: '失败' },
  'cancelled': { type: 'default', text: '已取消' },
  'expired': { type: 'default', text: '已过期' },
}

const typeMap = {
  session: { type: 'info', text: '本地上传' },
  url: { type: 'warning', text: 'URL 上传' },
}

const tagTypeMap = { info: 'info', warning: 'warning', success: 'success', error: 'danger', default: '' }
function elTagType(type) {
  return tagTypeMap[type] ?? ''
}

function getProgress(row) {
  const total = row.file_size || 0
  const downloaded = row.downloaded_bytes || row.uploaded_size || 0
  if (total > 0) return Math.round(downloaded / total * 100)
  return null
}

function formatSize(bytes) {
  if (!bytes) return '0 B'
  const units = ['B', 'KB', 'MB', 'GB']
  let i = 0
  let size = bytes
  while (size >= 1024 && i < units.length - 1) { size /= 1024; i++ }
  return `${size.toFixed(1)} ${units[i]}`
}

// 判断是否为 session（id 为数字的是 session，UUID 字符串的是 url task）
function isSession(row) {
  return typeof row.id === 'number'
}

async function handleCancel(row) {
  try {
    if (isSession(row)) {
      await UploadApi.session.cancel(row.id)
    } else {
      await UploadApi.cancelURLTask(row.id)
    }
    ElMessage.success('已取消')
    await loadData()
  } catch (e) {
    ElMessage.error('取消失败')
  }
}

async function handleRetry(row) {
  try {
    await UploadApi.retryURLTask(row.id)
    ElMessage.success('已重试')
    await loadData()
  } catch (e) {
    ElMessage.error('重试失败')
  }
}

// 逐页拉取直到取完（后端 pageSize 上限 100），保证客户端分页数据完整
async function fetchAllPages(fetcher, key) {
  const pageSize = 100
  const items = []
  for (let page = 1; ; page++) {
    const res = await fetcher(page, pageSize)
    const batch = res?.data?.[key] || []
    items.push(...batch)
    const total = res?.data?.total ?? items.length
    if (items.length >= total || batch.length === 0) break
  }
  return items
}

async function loadData() {
  loading.value = true
  try {
    const [sessions, urlTasks] = await Promise.all([
      fetchAllPages((page, pageSize) => UploadApi.listSessions(props.type, page, pageSize), 'sessions'),
      fetchAllPages((page, pageSize) => UploadApi.listURLTasks(props.type, page, pageSize), 'tasks')
    ])
    allTasks.value = [
      ...sessions.map(s => ({ ...s, _type: 'session' })),
      ...urlTasks.map(t => ({ ...t, _type: 'url' }))
    ].sort((a, b) => new Date(b.created_at) - new Date(a.created_at))
    // 数据变少导致当前页越界时回退到最后一页
    const maxPage = Math.max(1, Math.ceil(allTasks.value.length / pagination.value.pageSize))
    if (pagination.value.page > maxPage) pagination.value.page = maxPage
  } catch (e) {
    ElMessage.error('加载失败')
  } finally {
    loading.value = false
  }
  scheduleNextPoll()
}

// 是否有进行中的任务（上传中、等待中）
function hasActiveTasks(list) {
  return list.some(row => ['pending', 'downloading', 'uploading', 'in_progress'].includes(row.status))
}

const POLL_INTERVAL = 60000 // 有进行中任务时 1 分钟轮询一次

let pollTimer = null
function stopPolling() {
  if (pollTimer) {
    clearTimeout(pollTimer)
    pollTimer = null
  }
}

// 仅当存在进行中的任务时，才安排下一次轮询；空闲时停止发请求
function scheduleNextPoll() {
  stopPolling()
  if (!hasActiveTasks(allTasks.value)) return
  pollTimer = setTimeout(async () => {
    await loadData()
  }, POLL_INTERVAL)
}

onMounted(async () => {
  if (!props.visible) {
    return
  }
  await loadData()
})

watch(() => props.visible, (v) => {
  if (v) loadData()
})

onUnmounted(() => {
  stopPolling()
})
</script>

<style scoped>
.upload-task-table {
  min-height: 200px;
}
</style>
