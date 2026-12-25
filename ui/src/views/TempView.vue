<template>
  <div class="temp-files page-container page-container--gap" @dragenter.prevent="handlePageDragEnter"
    @dragover.prevent="handlePageDragOver" @dragleave.prevent="handlePageDragLeave" @drop.prevent="handlePageDrop">
    <div class="header-section">
      <div class="header-left">
        <h2>临时文件</h2>
        <span class="temp-description description">
          <span>个人的临时文件，仅自己可见，文件到期自动删除，</span>
          <span>根据你的IP</span>
          <span class="ip-badge">{{ clientIP || '加载中...' }}</span>
          <span>执行数据隔离</span>
        </span>
      </div>
      <div class="header-right">
        <span class="quota-badge">
          用量: {{ quota == null ? '—' : formatSize(used) }} / {{ quota == null ? '—' : (quota > 0 ? formatSize(quota) : '无限制') }}
        </span>
      </div>
    </div>

    <div class="toolbar-row">
        <!-- 左侧：访问码入口 -->
        <div class="access-code-section">
          <el-input
            v-model="accessCodeInput"
            placeholder="输入访问码"
            style="width: 200px"
            @keydown.enter="handleAccessCode"
          >
            <template #append>
              <el-button type="primary" @click="handleAccessCode" :loading="accessingCode">
                访问
              </el-button>
            </template>
          </el-input>
        </div>
        <!-- 右侧：搜索和上传 -->
        <div class="toolbar-right">
          <el-input
            ref="searchInputRef"
            v-model="searchQuery"
            placeholder="搜索文件..."
            class="search-input"
            clearable
          />
          <el-button @click="loadFiles(currentDir)" :loading="loading">
            <el-icon><RefreshIcon /></el-icon>
            刷新
          </el-button>
          <el-button type="primary" @click="showUploadDialog">
            <el-icon><UploadIcon /></el-icon>
            上传文件
          </el-button>
        </div>
    </div>
    <!-- Breadcrumb -->
    <div class="breadcrumb-row">
      <div class="breadcrumb-left">
        <el-breadcrumb v-if="breadcrumb.length > 1" separator="/">
          <el-breadcrumb-item v-for="(item, index) in breadcrumb" :key="index">
            <a href="#" class="breadcrumb-link" @click.prevent="navigateToDir(item.path)">{{ item.name }}</a>
          </el-breadcrumb-item>
        </el-breadcrumb>
      </div>
    </div>

    <!-- 文件列表 -->
    <div class="content-table">
      <div ref="tableWrapRef" class="table-v2-wrap" v-loading="loading">
        <el-table-v2
          :columns="columns"
          :data="pagedData"
          :width="tableWidth"
          :height="tableHeight"
          row-key="_key"
        :row-height="TableConst.ROW_HEIGHT">
          <template #empty>
            <div class="empty-state">
              <el-empty description="暂无临时文件" :image-size="72">
                <template #default>
                  <el-button type="primary" @click="showUploadDialog">
                    <el-icon><component :is="UploadIcon" /></el-icon>
                    上传临时文件
                  </el-button>
                </template>
              </el-empty>
            </div>
          </template>
        </el-table-v2>
      </div>
      <div v-if="tableData.length > pageSize" class="table-pagination">
        <AppPagination
          v-model:page="currentPage"
          v-model:page-size="pageSize"
          :total="tableData.length"
          :page-sizes="[10, 20, 50]"
          layout="total, sizes, prev, pager, next"
          :background="false"
          @update:page-size="currentPage = 1"
        />
      </div>
    </div>

    <!-- 上传弹窗（dialog 集成在 UploadManager 组件内） -->
    <upload-manager v-model="uploadDialogVisible" title="上传临时文件" :upload-api="tempUploadApi" :default-dir="currentDir"
      :features="tempUploadFeatures" @upload-success="onUploadSuccess" ref="uploadManagerRef"
      :delete-on-download="deleteOnDownload" @update:delete-on-download="deleteOnDownload = $event"
      :extend-on-download="extendOnDownload" @update:extend-on-download="extendOnDownload = $event" />

    <!-- 预览弹窗（dialog 集成在 FilePreview 组件内） -->
    <file-preview v-model="previewDialogVisible" :file="previewFileData"
      :download-api="() => TempApi.download(previewFileData.code)"
      :download="(file) => downloadFile(file.code)" />

    <!-- 访问码查询结果弹窗 -->
    <el-dialog v-model="showAccessCodeDialog" title="文件信息" width="400px">
      <el-descriptions :column="1" v-if="accessedFile">
        <el-descriptions-item label="文件名">
          <span :class="getFileIconClass(accessedFile)"></span>
          {{ accessedFile.filename }}
        </el-descriptions-item>
        <el-descriptions-item label="文件大小">
          {{ formatSize(accessedFile.file_size) }}
        </el-descriptions-item>
        <el-descriptions-item label="访问码">
          <el-tag type="info">{{ accessedFile.code }}</el-tag>
        </el-descriptions-item>
        <el-descriptions-item label="过期时间">
          {{ TimeUtils.formatDateTime(accessedFile.expired_at) }}
        </el-descriptions-item>
      </el-descriptions>
      <template #footer>
        <div class="dialog-footer">
          <el-button @click="showAccessCodeDialog = false; accessedFile = null; accessCodeInput = ''">关闭</el-button>
          <el-button type="primary" @click="downloadFile(accessedFile.code)">下载</el-button>
        </div>
      </template>
    </el-dialog>

      <!-- 删除确认弹窗 -->
      <el-dialog v-model="showDeleteConfirm" title="确认删除" width="400px">
        <p>确定要删除文件「{{ deleteTarget?.filename }}」吗？此操作不可恢复。</p>
        <template #footer>
          <div class="dialog-footer">
            <el-button @click="showDeleteConfirm = false; deleteTarget = null">取消</el-button>
            <el-button type="danger" :loading="deleting" @click="confirmDelete">删除</el-button>
          </div>
        </template>
      </el-dialog>

    <!-- 页面级拖放上传提醒（与公共文件页一致） -->
    <transition name="drop-overlay-fade">
      <div v-if="isPageDragging" class="global-drop-overlay">
        <div class="global-drop-overlay-content">
          <el-icon :size="64" color="#fff"><component :is="UploadIcon" /></el-icon>
          <div class="overlay-title">松开以上传文件</div>
          <div class="overlay-sub">{{ dragFileCount }} 个文件即将上传</div>
        </div>
      </div>
    </transition>
    </div>
  </template>

<script setup>
import { ref, computed, onMounted, onUnmounted, h, watch } from 'vue'
import { useTableSize } from '@/composables/useTableSize'
import { ElMessage, ElMessageBox, ElButton, ElTag, ElIcon } from 'element-plus'
import { TempApi } from '@/api'
import { TableConst, NumberUtils, TimeUtils } from '@/utils'
import { keyNav } from '@/utils/a11y'
import { isPreviewable } from '@/config/preview'
import { copyToClipboard } from '@/utils/clipboard'
import UploadManager from '@/components/upload/UploadManager.vue'
import FilePreview from '@/components/file/FilePreview.vue'
import { useHomeDragDrop } from './home/useHomeDragDrop'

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

// 上传相关
const deleteOnDownload = ref(false)
// 下载后按最后下载时间自动延期（单文件开关，上传时勾选）
const extendOnDownload = ref(false)
const showAccessCodeDialog = ref(false)
const previewDialogVisible = ref(false)
const previewFileData = ref({})
const uploadManagerRef = ref(null)
// 页面级拖放上传：拖文件到页面任意位置即打开上传弹框并注入队列（与公共文件页共用同一套逻辑）
const {
  uploadDialogVisible,
  isPageDragging,
  dragFileCount,
  handlePageDragEnter,
  handlePageDragOver,
  handlePageDragLeave,
  handlePageDrop,
  showUploadDialog
} = useHomeDragDrop(uploadManagerRef)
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

// 当前时间戳：每 30s 刷新一次，供渲染函数判断过期状态，避免每个单元格 new Date()
const nowMs = ref(Date.now())
let nowTimer = null
const searchInputRef = ref(null)

// State
const loading = ref(false)
const files = ref([])
const subdirs = ref([])
const currentDir = ref('')
// 配额与用量：null 表示后端未返回（未知），0 表示无限制
const quota = ref(null)
const used = ref(null)
const clientIP = ref('')
const accessCodeInput = ref('')
const accessingCode = ref(false)
const accessedFile = ref(null)

// 客户端分页（原 naive 表格内置分页 pageSize=10）
const pageSize = ref(10)
const currentPage = ref(1)

// el-table-v2 需要数值宽高，实时测量容器
const { containerRef: tableWrapRef, tableWidth, tableHeight } = useTableSize({ minHeight: 0, fallbackWidth: 600, fallbackHeight: 400 })

// 面包屑
const breadcrumb = computed(() => {
  const crumbs = [{ name: '临时文件', path: '' }]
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
    file_size: 0,
    code: '',
    created_at: '',
    expired_at: '',
    dirName: name
  }))
  let fileRows = files.value.map(f => ({
    ...f,
    _key: 'file:' + f.code,
    _type: 'file',
    // 过期判定在数据层算一次，避免每个单元格各自 new Date()
    _expired: !!f.expired_at && new Date(f.expired_at).getTime() < nowMs.value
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

// 格式化
const formatSize = (bytes) => (bytes == null || bytes === 0) ? '-' : NumberUtils.formatFileSize(bytes)

// 计算配额颜色
const quotaColor = computed(() => {
  if (quota.value == null || quota.value <= 0) return 'var(--el-color-success)'
  const percent = (used.value / quota.value) * 100
  if (percent >= 90) return 'var(--el-color-danger)'
  if (percent >= 70) return 'var(--el-color-warning)'
  return 'var(--el-color-success)'
})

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

// 上传 API
const tempUploadApi = {
  type: 'chunked',
  createSession: () => '/api/v1/web/temp/uploads/sessions',
  getSession: (uploadId) => `/api/v1/web/temp/uploads/sessions/${uploadId}`,
  cancel: (uploadId) => `/api/v1/web/temp/uploads/sessions/${uploadId}`,
  uploadChunk: () => '/api/v1/web/temp/uploads/chunks',
  finalize: () => '/api/v1/web/temp/uploads/finalize',
  // 临时文件上传完成后按访问码写备注（临时文件没有依赖概念）
  updateNotes: (code, notes) => TempApi.updateNotes(code, notes)
}

// 临时上传框能力：备注可用、依赖不可用、支持按文件设置有效期
const tempUploadFeatures = { notes: true, deps: false, expiry: true }

const onUploadSuccess = () => {
  // 上传成功后不关闭弹框，保持打开以便继续上传
  loadFiles(currentDir.value)
}

// 预览文件
const previewFile = (file) => {
  previewFileData.value = file
  previewDialogVisible.value = true
}

// 表格列配置
const columns = computed(() => [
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
      const fileHref = TempApi.download(row.code)
      const isPreview = canPreview(row)
      // 过期状态由数据层统一算好，这里直接复用
      const isExpired = row._expired

      return h('div', { class: 'file-name-cell' }, [
        h('div', { class: 'file-icon-wrapper' }, [
          h('span', { class: iconClass }),
          isPreview ? h('span', { class: 'preview-icon' }) : null
        ]),
        h('div', { class: 'file-name-text' }, [
          isExpired
            ? h('span', { class: 'file-link expired' }, row.filename)
            : h('a', {
                href: fileHref,
                class: 'file-link',
                target: '_blank',
                onClick: (e) => {
                  if (isPreview) {
                    e.preventDefault()
                    previewFile(row)
                  }
                }
              }, row.filename),
          // 备注由上传时的填写内容带出，单行省略展示，完整内容见 title
          row.notes ? h('div', { class: 'file-notes', title: row.notes }, row.notes) : null
        ])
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
    key: 'created_at',
    width: 180,
    cellRenderer: ({ rowData: row }) => {
      if (row._type === 'dir') return null
      const text = TimeUtils.formatDateTime(row.created_at)
      if (TimeUtils.isRecent24h(row.created_at)) {
        return h('span', { class: 'text-success' }, text)
      }
      return text
    }
  },
  {
    title: '过期时间',
    key: 'expired_at',
    width: 180,
    cellRenderer: ({ rowData: row }) => {
      if (row._type === 'dir') return null
      if (row._expired) return h(ElTag, { type: 'danger', size: 'small' }, () => '已过期')
      const text = TimeUtils.formatDateTime(row.expired_at)
      // 顺延开关与最后下载时间作为「为什么到期时间变了」的说明展示
      const tips = []
      if (row.extend_on_download) tips.push('已开启「下载后自动延期」')
      if (row.last_download_at) tips.push(`最后下载：${TimeUtils.formatDateTime(row.last_download_at)}（开启自动延期后按该时间重算到期）`)
      if (!tips.length) return text
      return h('span', { title: tips.join('\n') }, text)
    }
  },
  {
    title: '操作',
    key: 'actions',
    width: 210,
    cellRenderer: ({ rowData: row }) => {
      if (row._type === 'dir') return null
      return h('div', { class: 'action-buttons' }, [
        !row._expired && h(ElButton, {
          size: 'small',
          type: 'primary',
          onClick: () => downloadFile(row.code)
        }, () => '下载'),
        !row._expired && h(ElButton, {
          size: 'small',
          type: 'warning',
          onClick: () => handleExtend(row)
        }, () => '延期'),
        h(ElButton, {
          size: 'small',
          type: 'danger',
          onClick: () => handleDelete(row)
        }, () => '删除')
      ])
    }
  }
])

// Methods
const loadClientIP = async () => {
  try {
    const data = await TempApi.getClientIP()
    if (data.success) {
      clientIP.value = data.data?.ip || ''
    }
  } catch (e) {
    console.error('获取客户端IP失败:', e)
  }
}

const loadFiles = async (dir) => {
  loading.value = true
  try {
    const data = await TempApi.list(dir || '')
    if (data.success) {
      files.value = data.data?.files || []
      subdirs.value = data.data?.subdirs || []
      quota.value = data.data?.quota?.limit ?? null
      used.value = data.data?.quota?.used ?? null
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
  window.open(TempApi.download(code), '_blank')
}

// 删除确认弹窗
const showDeleteConfirm = ref(false)
const deleteTarget = ref(null)
const deleting = ref(false)

const handleDelete = (file) => {
  deleteTarget.value = file
  showDeleteConfirm.value = true
}

const confirmDelete = async () => {
  const file = deleteTarget.value
  if (!file) return
  deleting.value = true
  try {
    const data = await TempApi.delete(file.code)
    if (data.success) {
      ElMessage.success('删除成功')
      loadFiles(currentDir.value)
    } else {
      ElMessage.error(data.message || '删除失败')
    }
  } catch (error) {
    ElMessage.error('删除失败')
    console.error(error)
  } finally {
    deleting.value = false
    showDeleteConfirm.value = false
    deleteTarget.value = null
  }
}

// 延期：仅未过期文件可操作，天数范围与服务端一致（1~365）
const handleExtend = async (file) => {
  let days
  try {
    const { value } = await ElMessageBox.prompt(
      `当前到期时间：${TimeUtils.formatDateTime(file.expired_at)}，请输入延期天数（1~365）`,
      '延长有效期',
      {
        confirmButtonText: '确定',
        cancelButtonText: '取消',
        inputValue: String(file.expire_days > 0 ? file.expire_days : 7),
        inputPattern: /^([1-9]|[1-9]\d|[12]\d{2}|3[0-5]\d|36[0-5])$/,
        inputErrorMessage: '请输入 1~365 之间的整数'
      }
    )
    days = Number(value)
  } catch {
    return // 用户取消
  }

  try {
    const data = await TempApi.extend(file.code, days)
    if (data.success) {
      ElMessage.success('已延长有效期')
      loadFiles(currentDir.value)
    } else {
      ElMessage.error(data.message || '延期失败')
    }
  } catch (error) {
    ElMessage.error('延期失败')
    console.error(error)
  }
}

// 访问码查询
const handleAccessCode = async () => {
  const code = accessCodeInput.value.trim().toUpperCase()
  if (!code) {
    ElMessage.warning('请输入访问码')
    return
  }
  accessingCode.value = true
  try {
    const data = await TempApi.getInfo(code)
    if (data.success) {
      accessedFile.value = data.data
      showAccessCodeDialog.value = true
    } else {
      ElMessage.error(data.message || '访问码无效或文件已过期')
    }
  } catch (error) {
    ElMessage.error('获取文件信息失败')
    console.error(error)
  } finally {
    accessingCode.value = false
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
  loadClientIP()
  loadFiles('')
  window.addEventListener('keydown', handleKeydown)
  // 定时刷新「当前时间」，驱动过期状态重算（替代每单元格 new Date()）
  nowTimer = setInterval(() => { nowMs.value = Date.now() }, 30000)
})

onUnmounted(() => {
  window.removeEventListener('keydown', handleKeydown)
  if (searchDebounceTimer) clearTimeout(searchDebounceTimer)
  if (nowTimer) clearInterval(nowTimer)
})
</script>

<style lang="less" scoped>
@import '@/styles/variables.less';

.temp-files {
  .breadcrumb-left {
    display: flex;
    align-items: center;
    gap: 12px;

    .temp-description {
      font-size: @font-size-sm;
      color: @text-color-secondary;
      white-space: nowrap;
    }
  }

  .breadcrumb-root {
    font-size: @font-size-lg;
    font-weight: 600;
  }

  .breadcrumb-right {
    display: flex;
    align-items: center;
    gap: 8px;
    font-size: @font-size-sm;
    color: @text-color-secondary;
  }

  .toolbar-row {
    .access-code-section {
      flex: 1;

      .el-input-group {
        max-width: 360px;
      }
    }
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

.dialog-footer {
  display: flex;
  justify-content: flex-end;
  gap: 8px;
}

@media @tablet {
  .toolbar-row {
    flex-direction: column;
    align-items: stretch;

    .toolbar-right {
      flex-wrap: wrap;
      gap: 8px;

      .search-input {
        flex: 1;
        min-width: 120px;
      }

      .quota-info {
        width: 100%;
        justify-content: flex-end;
      }
    }
  }
}

@media @mobile {
  .toolbar-row {
    .toolbar-right {
      .quota-info-text {
        display: none;
      }
    }
  }
}

// 页面级拖放上传遮罩（与公共文件页保持一致）
.global-drop-overlay {
  position: fixed;
  inset: 0;
  z-index: 3000;
  display: flex;
  align-items: center;
  justify-content: center;
  background: rgba(33, 33, 33, 0.72);
  animation: dropOverlayIn 0.18s ease-out;

  .global-drop-overlay-content {
    display: flex;
    flex-direction: column;
    align-items: center;
    gap: 12px;
    padding: 40px 56px;
    background: rgba(0, 0, 0, 0.55);
    border: 2px dashed rgba(255, 255, 255, 0.6);
    border-radius: 12px;
    color: #fff;

    .overlay-title {
      font-size: 18px;
      font-weight: 600;
    }

    .overlay-sub {
      font-size: 13px;
      color: rgba(255, 255, 255, 0.75);
    }
  }
}

.drop-overlay-fade-enter-active,
.drop-overlay-fade-leave-active {
  transition: opacity 0.15s ease;
}

.drop-overlay-fade-enter-from,
.drop-overlay-fade-leave-to {
  opacity: 0;
}

@keyframes dropOverlayIn {
  from {
    opacity: 0;
  }
  to {
    opacity: 1;
  }
}
</style>

<style lang="less">
@import '@/styles/variables.less';
// el-table-v2 的单元格由 h() 动态渲染，不携带 scoped 的 data-v 属性，
// 备注文本样式必须放在非 scoped 区块才能命中。
.temp-files .file-name-cell .file-name-text {
  display: flex;
  flex-direction: column;
  min-width: 0;

  .file-notes {
    font-size: @font-size-sm;
    color: var(--el-text-color-secondary);
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
}
</style>
