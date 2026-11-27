<template>
  <div class="private-storage page-container page-container--gap">
    <div class="header-section">
      <div class="header-left">
        <h2>私有存储</h2>
        <p class="description">上传个人文件，安全存储在你的账号下。</p>
      </div>
      <div class="header-right" v-if="quota > 0">
        <span class="quota-badge">用量: {{ formatSize(used) }} / {{ formatSize(quota) }}</span>
      </div>
    </div>
    <div class="toolbar-row">
      <div class="toolbar-left">
        <!-- Breadcrumb -->
        <div class="breadcrumb-row">
          <el-breadcrumb v-if="breadcrumb.length > 1" separator="/">
            <el-breadcrumb-item v-for="(item, index) in breadcrumb" :key="index">
              <a href="#" class="breadcrumb-link" @click.prevent="navigateToDir(item.path)">{{ item.name }}</a>
            </el-breadcrumb-item>
          </el-breadcrumb>
          <span v-else class="breadcrumb-root">私有存储</span>
        </div>
      </div>
      <el-input ref="searchInputRef" v-model="searchQuery" :maxlength="200" placeholder="搜索文件..."
        class="search-input" clearable />
      <div class="toolbar-right">
        <el-button @click="loadFiles(currentDir)" :loading="loading">
          <el-icon>
            <RefreshIcon />
          </el-icon>
          刷新
        </el-button>
        <el-button type="primary" @click="showUploadDialog = true">
          <el-icon>
            <UploadIcon />
          </el-icon>
          上传文件
        </el-button>
      </div>
    </div>

    <!-- 文件列表 -->
    <div class="content-table">
      <div ref="tableWrapRef" class="table-v2-wrap" v-loading="loading">
        <el-table-v2 :columns="columns" :data="pagedData" :width="tableWidth" :height="tableHeight" row-key="_key"
          :row-height="TableConst.ROW_HEIGHT">
          <template #empty>
            <div class="empty-state">
              <el-empty description="私有存储暂无文件" :image-size="72">
                <template #default>
                  <el-button type="primary" @click="showUploadDialog = true">
                    <el-icon>
                      <component :is="UploadIcon" />
                    </el-icon>
                    上传第一个文件
                  </el-button>
                </template>
              </el-empty>
            </div>
          </template>
        </el-table-v2>
      </div>
      <div v-if="tableData.length > pageSize" class="table-pagination">
        <el-pagination v-model:current-page="currentPage" v-model:page-size="pageSize" :total="tableData.length"
          :page-sizes="[10, 20, 50]" layout="total, sizes, prev, pager, next" @size-change="currentPage = 1" />
      </div>
    </div>

    <!-- 上传弹窗（dialog 集成在 UploadManager 组件内） -->
    <upload-manager v-model="showUploadDialog" title="上传文件" :upload-api="privateUploadApi" :default-dir="currentDir"
      @upload-success="onUploadSuccess" @upload-error="onUploadError" />

    <!-- 预览弹窗（dialog 集成在 FilePreview 组件内） -->
    <file-preview v-model="previewDialogVisible" :file="previewFileData"
      :download-api="() => PrivateApi.download(previewFileData.code)" :download="(file) => downloadFile(file.code)" />
  </div>
</template>

<script setup>
import { ref, computed, shallowRef, onMounted, onUnmounted, h, watch } from 'vue'
import { useRouter } from 'vue-router'
import { ElMessage, ElMessageBox, ElButton, ElTag, ElIcon } from 'element-plus'
import { PrivateApi, AuthApi } from '@/api'
import { TableConst, NumberUtils, TimeUtils } from '@/utils'
import { keyNav } from '@/utils/a11y'
import { isPreviewable } from '@/config/preview'
import { copyToClipboard } from '@/utils/clipboard'
import { formatErrorMessage } from '@/utils/error'
import UploadManager from '@/components/upload/UploadManager.vue'
import FilePreview from '@/components/file/FilePreview.vue'

const router = useRouter()

// Icons
const UploadIcon = () => h('svg', { xmlns: 'http://www.w3.org/2000/svg', viewBox: '0 0 24 24', fill: 'currentColor' }, [
  h('path', { d: 'M9 16h6v-6h4l-7-7-7 7h4zm-4 2h14v2H5z' })
])
const RefreshIcon = () => h('svg', { xmlns: 'http://www.w3.org/2000/svg', viewBox: '0 0 24 24', fill: 'currentColor' }, [
  h('path', { d: 'M17.65 6.35C16.2 4.9 14.21 4 12 4c-4.42 0-7.99 3.58-7.99 8s3.57 8 7.99 8c3.73 0 6.84-2.55 7.73-6h-2.08c-.82 2.33-3.04 4-5.65 4-3.31 0-6-2.69-6-6s2.69-6 6-6c1.66 0 3.14.69 4.22 1.78L13 11h7V4l-2.35 2.35z' })
])
const FolderIcon = () => h('svg', { xmlns: 'http://www.w3.org/2000/svg', viewBox: '0 0 24 24', fill: 'currentColor', width: 16, height: 16 }, [
  h('path', { d: 'M10 4H4c-1.1 0-1.99.9-1.99 2L2 18c0 1.1.9 2 2 2h16c1.1 0 2-.9 2-2V8c0-1.1-.9-2-2-2h-8l-2-2z' })
])

// State
const loading = ref(false)
const files = ref([])
const subdirs = ref([])
const currentDir = ref('')
const quota = ref(0)
const used = ref(0)
const showUploadDialog = ref(false)
const previewDialogVisible = ref(false)
const previewFileData = ref({})
const uploadQueueCount = ref(0)
const searchQuery = ref('')
// 防抖后的搜索词：输入停顿 200ms 才参与过滤，避免每次击键遍历全量目录+文件
const debouncedQuery = ref('')
let searchDebounceTimer = null
watch(searchQuery, (val) => {
  if (searchDebounceTimer) clearTimeout(searchDebounceTimer)
  // 清空搜索立即生效，避免点清除后列表延迟 200ms 才恢复
  if (!val) {
    debouncedQuery.value = ''
    return
  }
  searchDebounceTimer = setTimeout(() => {
    debouncedQuery.value = val
  }, 200)
})
const searchInputRef = ref(null)

// 客户端分页（原 naive 表格内置分页 pageSize=10）
const pageSize = ref(10)
const currentPage = ref(1)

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

// 面包屑
const breadcrumb = computed(() => {
  const crumbs = [{ name: '私有存储', path: '' }]
  if (currentDir.value) {
    const segments = currentDir.value.split('/').filter(Boolean)
    let accumulated = ''
    segments.forEach(seg => {
      accumulated = accumulated ? accumulated + '/' + seg : seg
      crumbs.push({ name: seg, path: accumulated })
    })
  }
  return crumbs
})

// 合并目录和文件为表格数据
const tableData = computed(() => {
  let dirRows = subdirs.value.map(name => ({
    _key: 'dir:' + name,
    _type: 'dir',
    name: name,
    filename: name,
    fileSize: 0,
    code: '',
    uploadTime: '',
    dirName: name
  }))
  let fileRows = files.value.map(f => ({
    ...f,
    _key: 'file:' + f.code,
    _type: 'file'
  }))
  // 搜索过滤（目录和文件均按名称匹配）
  if (debouncedQuery.value.trim()) {
    const keywords = debouncedQuery.value.trim().toLowerCase().split(/\s+/)
    dirRows = dirRows.filter(row => {
      const name = row.filename?.toLowerCase() || ''
      return keywords.every(kw => name.includes(kw))
    })
    fileRows = fileRows.filter(row => {
      const name = row.filename?.toLowerCase() || ''
      const code = row.code?.toLowerCase() || ''
      return keywords.every(kw => name.includes(kw) || code.includes(kw))
    })
  }
  return [...dirRows, ...fileRows]
})

// 当前页数据
const pagedData = computed(() => {
  const start = (currentPage.value - 1) * pageSize.value
  return tableData.value.slice(start, start + pageSize.value)
})

// 私有存储上传 API 配置
const privateUploadApi = {
  type: 'chunked',
  createSession: () => '/api/v1/web/private/uploads/sessions',
  getSession: (uploadId) => `/api/v1/web/private/uploads/sessions/${uploadId}`,
  cancel: (uploadId) => `/api/v1/web/private/uploads/sessions/${uploadId}`,
  uploadChunk: () => '/api/v1/web/private/uploads/chunks',
  finalize: () => '/api/v1/web/private/uploads/finalize'
}

// 格式化
const formatSize = (bytes) => bytes === 0 ? '-' : NumberUtils.formatFileSize(bytes)

// 获取文件图标类名
const getFileIconClass = (row) => {
  const ext = row.filename?.split('.').pop()?.toLowerCase() || ''
  return `icon-filetype icon-filetype-${ext}`
}

// 是否可预览（与公共列表同源：按配置的 MIME/扩展名取并集判定）
const canPreview = (row) => isPreviewable(row.filename)

// 导航到子目录
const navigateToDir = (dir) => {
  currentDir.value = dir
  searchQuery.value = ''
  // 目录切换立即清空过滤词，不等防抖，避免新目录短暂套用旧搜索词
  if (searchDebounceTimer) clearTimeout(searchDebounceTimer)
  debouncedQuery.value = ''
  currentPage.value = 1
  loadFiles(dir)
}

// 返回上级目录
const goUp = () => {
  if (!currentDir.value) return
  const segments = currentDir.value.split('/').filter(Boolean)
  segments.pop()
  const parent = segments.join('/')
  navigateToDir(parent)
}

// Methods
// 上传弹框关闭保护已内聚到 UploadManager 组件内部（before-close 处理）
const onUploadSuccess = () => {
  ElMessage.success('上传成功')
  showUploadDialog.value = false
  loadFiles(currentDir.value)
}

const onUploadError = (error) => {
  ElMessage.error(formatErrorMessage(error, '上传失败'))
}

// 预览文件
const previewFile = (file) => {
  previewFileData.value = file
  previewDialogVisible.value = true
}

// 表格列配置：列定义内含 h() 渲染函数，且渲染时按行数据取值，
// 与响应式数据无关，故用 shallowRef 一次性固化，避免任何依赖变化都重建全部列
const columns = shallowRef([
  {
    title: '文件名',
    key: 'filename',
    minWidth: 220,
    flexGrow: 1,
    cellRenderer: ({ rowData: row }) => {
      if (row._type === 'dir') {
        return h('div', { class: 'file-name-cell', style: 'cursor: pointer;' }, [
          h(ElIcon, { size: 18, style: 'color: var(--el-color-warning); margin-right: 8px;' }, () => h(FolderIcon)),
          h('span', {
            class: 'file-link',
            style: 'color: var(--el-color-primary);',
            role: 'link',
            tabindex: '0',
            onKeydown: keyNav(() => navigateToDir(currentDir.value ? currentDir.value + '/' + row.dirName : row.dirName)),
            onClick: () => navigateToDir(currentDir.value ? currentDir.value + '/' + row.dirName : row.dirName)
          }, row.dirName)
        ])
      }
      const iconClass = `icon-filetype ${getFileIconClass(row)}`
      const fileHref = PrivateApi.download(row.code)
      const isPreview = canPreview(row)

      return h('div', { class: 'file-name-cell' }, [
        h('div', { class: 'file-icon-wrapper' }, [
          h('span', { class: iconClass }),
          isPreview ? h('span', { class: 'preview-icon' }) : null
        ]),
        isPreview
          ? h('span', {
            class: 'file-link',
            style: 'cursor: pointer; color: var(--el-color-primary);',
            onClick: () => previewFile(row)
          }, row.filename)
          : h('a', {
            href: fileHref,
            class: 'file-link',
            target: '_blank'
          }, row.filename)
      ])
    }
  },
  {
    title: '大小',
    key: 'file_size',
    width: 100,
    cellRenderer: ({ rowData: row }) => row._type === 'dir' ? h('span', { style: 'color: var(--el-text-color-secondary);' }, '-') : formatSize(row.file_size)
  },
  {
    title: '访问码',
    key: 'code',
    width: 100,
    cellRenderer: ({ rowData: row }) => row._type === 'dir' ? null : h(ElTag, { size: 'small', type: 'info', style: 'cursor: pointer', onClick: () => copyCode(row.code) }, () => row.code)
  },
  {
    title: '上传时间',
    key: 'upload_time',
    width: 180,
    cellRenderer: ({ rowData: row }) => {
      if (row._type === 'dir') return null
      const text = TimeUtils.formatDateTime(row.upload_time)
      if (TimeUtils.isRecent24h(row.upload_time)) {
        return h('span', { class: 'text-success' }, text)
      }
      return text
    }
  },
  {
    title: '操作',
    key: 'actions',
    width: 120,
    cellRenderer: ({ rowData: row }) => {
      if (row._type === 'dir') return null
      return h('div', { class: 'action-buttons' }, [
        h(ElButton, {
          size: 'small',
          type: 'primary',
          onClick: () => downloadFile(row.code)
        }, () => '下载'),
        h(ElButton, {
          size: 'small',
          type: 'danger',
          onClick: () => handleDelete(row)
        }, () => '删除')
      ])
    }
  }
])

const loadFiles = async (dir) => {
  loading.value = true
  try {
    const data = await PrivateApi.list(dir || '')
    if (data.success) {
      files.value = data.data?.files || []
      subdirs.value = data.data?.subdirs || []
      quota.value = data.data?.quota?.user || 0
      used.value = data.data?.used || 0
    }
  } catch (error) {
    ElMessage.error('加载文件列表失败')
    console.error(error)
  } finally {
    loading.value = false
  }
}

const copyCode = async (code) => {
  const ok = await copyToClipboard(code)
  if (ok) {
    ElMessage.success('访问码已复制')
  } else {
    ElMessage.error('复制失败')
  }
}

const downloadFile = (code) => {
  window.open(PrivateApi.download(code), '_blank')
}

const handleDelete = async (file) => {
  try {
    await ElMessageBox.confirm(`确定要删除文件「${file.filename}」吗？此操作不可恢复。`, '确认删除', {
      confirmButtonText: '删除',
      cancelButtonText: '取消',
      type: 'warning'
    })
  } catch (e) {
    return
  }
  try {
    const data = await PrivateApi.delete(file.code)
    if (data.success) {
      ElMessage.success('删除成功')
      loadFiles(currentDir.value)
    } else {
      ElMessage.error(data.message || '删除失败')
    }
  } catch (error) {
    ElMessage.error('删除失败')
    console.error(error)
  }
}

// 键盘快捷键
const handleKeydown = (e) => {
  if ((e.ctrlKey || e.metaKey) && e.key === 'f') {
    e.preventDefault()
    searchInputRef.value?.focus()
  }
}

// Lifecycle
onMounted(() => {
  loadFiles('')
  window.addEventListener('keydown', handleKeydown)
  updateTableSize()
  tableResizeObs = new ResizeObserver(updateTableSize)
  if (tableWrapRef.value) {
    tableResizeObs.observe(tableWrapRef.value)
  }
})

onUnmounted(() => {
  window.removeEventListener('keydown', handleKeydown)
  tableResizeObs?.disconnect()
  if (searchDebounceTimer) clearTimeout(searchDebounceTimer)
})
</script>

<style lang="less" scoped>
@import '@/styles/variables.less';

.private-storage {
  .breadcrumb-row {
    margin-bottom: 8px;
  }

  .breadcrumb-root {
    display: block;
    margin-bottom: 8px;
  }

  .content-table {
    .table-v2-wrap {
      height: 400px;
    }

    :deep(.el-table-v2) {
      @media @mobile {
        overflow-x: auto;

        .el-table-v2__row-cell {
          white-space: nowrap;
        }
      }
    }
  }
}

@media @tablet {
  .toolbar-row {
    .search-input {
      width: 150px;
    }
  }
}

@media @mobile {
  .toolbar-row {
    flex-direction: column;
    align-items: stretch;

    .toolbar-left {
      .search-input {
        width: 100%;
      }
    }

    .toolbar-right {
      justify-content: flex-end;
    }
  }
}
</style>
