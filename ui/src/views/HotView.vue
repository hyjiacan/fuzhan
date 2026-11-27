<template>
  <div class="hot-view page-container">
    <div class="hot-cards">
      <!-- 热门搜索关键词 -->
      <el-card class="hot-card hover-card">
        <template #header>热门搜索关键词</template>
        <div v-if="keywords.length > 0" class="keyword-badges">
          <el-badge v-for="kw in keywords" :key="kw.word" :value="kw.count" :max="999" type="warning" class="keyword-badge">
            <el-tag @click="searchKeyword(kw.word)">{{ kw.word }}</el-tag>
          </el-badge>
        </div>
        <el-empty v-else description="暂无搜索数据">
          <el-button type="primary" plain @click="goFiles">
            <el-icon><component :is="SearchIcon" /></el-icon>
            去文件页搜索
          </el-button>
        </el-empty>
      </el-card>

      <!-- 热门下载文件 -->
      <el-card class="hot-card hover-card">
        <template #header>热门下载文件</template>
        <div ref="tableWrapRef" class="table-v2-wrap" v-loading="loading">
          <el-table-v2
            :columns="downloadColumns"
            :data="hotDownloads"
            :width="tableWidth"
            :height="tableHeight"
            :row-height="TableConst.ROW_HEIGHT">
            <template #empty>
              <div class="empty-state">
                <el-empty description="暂无热门下载" :image-size="72">
                  <el-button type="primary" plain @click="goFiles">
                    <el-icon><component :is="SearchIcon" /></el-icon>
                    去文件页看看
                  </el-button>
                </el-empty>
              </div>
            </template>
          </el-table-v2>
        </div>
        <div v-if="hotDownloads.length > 0" class="pagination-wrapper">
          <el-pagination
            v-model:current-page="currentPage"
            v-model:page-size="pageSize"
            :total="total"
            :page-sizes="[10, 20, 50]"
            layout="total, sizes, prev, pager, next"
            @current-change="onPageChange"
            @size-change="onPageSizeChange"
          />
          <span class="total-info">共 {{ total }} 个文件</span>
        </div>
      </el-card>
    </div>
  </div>
</template>

<script setup>
import { ref, h, onMounted, onUnmounted } from 'vue'
import { useRouter } from 'vue-router'
import { ElMessage } from 'element-plus'
import { MonitorApi } from '@/api'
import { TableConst, TimeUtils, PathUtils } from '@/utils'
import { downloadWithTicket } from '@/utils/download'
import { keyNav } from '@/utils/a11y'

const router = useRouter()

// 搜索图标
const SearchIcon = () => h('svg', { xmlns: 'http://www.w3.org/2000/svg', viewBox: '0 0 24 24', fill: 'currentColor' }, [
  h('path', { d: 'M15.5 14h-.79l-.28-.27a6.5 6.5 0 1 0-.7.7l.27.28v.79l5 4.99L20.49 19l-4.99-5zm-6 0A4.5 4.5 0 1 1 14 9.5 4.5 4.5 0 0 1 9.5 14z' })
])

// 跳转到文件页搜索
const goFiles = () => {
  router.push('/files')
}

// 热门搜索关键词
const keywords = ref([])

// 热门下载
const hotDownloads = ref([])
const total = ref(0)
const currentPage = ref(1)
const pageSize = ref(20)
const loading = ref(false)

// el-table-v2 需要数值宽高：宽度实时测量容器，高度按行数自适应
const tableWrapRef = ref(null)
const tableWidth = ref(600)
const MIN_TABLE_HEIGHT = 360
const tableHeight = ref(MIN_TABLE_HEIGHT)
let tableResizeObs = null

// 根据当前行数计算高度：行数少则表格变矮，行数多则随内容增高
const updateTableHeight = () => {
  const rows = hotDownloads.value.length
  tableHeight.value = rows * TableConst.ROW_HEIGHT
  if (tableHeight.value < MIN_TABLE_HEIGHT) tableHeight.value = MIN_TABLE_HEIGHT
}

const updateTableWidth = () => {
  const el = tableWrapRef.value
  if (el) {
    tableWidth.value = el.clientWidth || 600
  }
}

// 格式化
const formatFileSize = (bytes) => {
  if (!bytes || bytes === 0) return '-'
  const units = ['B', 'KB', 'MB', 'GB', 'TB']
  let i = 0
  let size = bytes
  while (size >= 1024 && i < units.length - 1) {
    size /= 1024
    i++
  }
  return size.toFixed(i > 0 ? 1 : 0) + ' ' + units[i]
}

// 判断是否为目录
const isDir = (row) => row.type === 'dir' || row.type === 'directory'

// 目录跳转地址（hash 路由），供 <a href> 使用，便于悬停显示与右键复制
const dirHref = (dirPath) => '#/files/' + dirPath.split('/').filter(Boolean).map(p => encodeURIComponent(p)).join('/')

// 获取文件类型图标类名
const getFileIconClass = (row) => {
  if (isDir(row)) return 'icon-filetype-folder'
  const ext = row.file_name?.split('.').pop()?.toLowerCase() || ''
  return `icon-filetype-${ext}`
}

// 下载列表列
const downloadColumns = [
  {
    title: '#',
    key: 'index',
    width: 50,
    cellRenderer: ({ rowIndex }) => rowIndex + 1 + (currentPage.value - 1) * pageSize.value
  },
  {
    title: '文件名',
    key: 'file_name',
    minWidth: 220,
    flexGrow: 1,
    cellRenderer: ({ rowData: row }) => {
      const fullPath = row.full_path || row.path || ''
      const segments = fullPath.split('/').filter(Boolean)
      const fileName = segments[segments.length - 1] || row.file_name || '未知文件'
      const pathSegments = segments.slice(0, -1)
      const iconClass = `icon-filetype ${getFileIconClass(row)}`
      const dirPath = row.full_path || row.path || ''

      return h('div', {
        class: 'file-name-cell',
        title: fileName
      }, [
        h('div', { class: 'file-icon-wrapper' }, [
          h('span', { class: iconClass })
        ]),
        h('span', { class: 'file-path-content' }, [
          ...pathSegments.map((seg, idx) => {
            const segPath = '/' + pathSegments.slice(0, idx + 1).join('/')
            return [
              h('a', {
                href: dirHref(segPath),
                class: 'path-segment',
                tabindex: '0',
                onKeydown: keyNav(() => router.push('/files/' + segPath.split('/').filter(Boolean).map(p => encodeURIComponent(p)).join('/'))),
                onClick: (e) => {
                  e.preventDefault()
                  e.stopPropagation()
                  router.push('/files/' + segPath.split('/').filter(Boolean).map(p => encodeURIComponent(p)).join('/'))
                }
              }, seg),
              '/'
            ]
          }).flat(),
          isDir(row)
            ? h('a', {
                href: dirHref(dirPath),
                class: 'file-link',
                tabindex: '0',
                onKeydown: keyNav(() => router.push('/files/' + dirPath.split('/').filter(Boolean).map(p => encodeURIComponent(p)).join('/'))),
                onClick: (e) => {
                  e.preventDefault()
                  router.push('/files/' + dirPath.split('/').filter(Boolean).map(p => encodeURIComponent(p)).join('/'))
                }
              }, fileName)
            : h('a', {
                href: `/download/${PathUtils.encodeFilePath(fullPath)}`,
                class: 'file-link',
                onClick: (e) => {
                  e.preventDefault()
                  downloadWithTicket(`/download/${PathUtils.encodeFilePath(fullPath)}`)
                }
              }, fileName)
        ])
      ])
    }
  },
  {
    title: '大小',
    key: 'file_size',
    width: 140,
    cellRenderer: ({ rowData: row }) => formatFileSize(row.file_size || 0)
  },
  {
    title: '备注',
    key: 'notes',
    width: 150,
    cellRenderer: ({ rowData: row }) => row.notes
      ? h('span', { title: row.notes, style: 'color:var(--el-text-color-regular); text-align:left; overflow:hidden; text-overflow:ellipsis; white-space:nowrap; display:block;' }, row.notes)
      : h('span', { style: 'color:var(--el-text-color-placeholder);' }, '-')
  },
  {
    title: '上传时间',
    key: 'upload_time',
    width: 180,
    cellRenderer: ({ rowData: row }) => (row.upload_time && !String(row.upload_time).startsWith('0001')) ? renderUploadTime(row.upload_time) : '-'
  },
  {
    title: '下载次数',
    key: 'count',
    width: 90,
    cellRenderer: ({ rowData: row }) => row.count || 0
  }
]

// 上传时间列渲染：最近 24h 内的新记录显示为绿色
const renderUploadTime = (time) => {
  const text = TimeUtils.formatDateTime(time)
  if (TimeUtils.isRecent24h(time)) {
    return h('span', { class: 'text-success' }, text)
  }
  return text
}

// 分页事件
const onPageChange = (page) => {
  currentPage.value = page
  loadHotDownloads()
}

const onPageSizeChange = (size) => {
  pageSize.value = size
  currentPage.value = 1
  loadHotDownloads()
}

// 点击关键词跳转到文件页并搜索
const searchKeyword = (keyword) => {
  router.push({ path: '/files', query: { q: keyword } })
}

// 加载热门搜索关键词
const loadKeywords = async () => {
  try {
    const data = await MonitorApi.getKeywords(20)
    if (data.success) {
      keywords.value = data.data || []
    }
  } catch (error) {
    console.error('获取热门搜索词失败:', error)
  }
}

// 加载热门下载
const loadHotDownloads = async () => {
  loading.value = true
  try {
    const data = await MonitorApi.getHotDownloads(currentPage.value, pageSize.value)
    if (data.success && data.data) {
      hotDownloads.value = data.data.records || []
      total.value = data.data.total || 0
      updateTableHeight()
    }
  } catch (error) {
    ElMessage.error('获取热门下载失败')
    console.error(error)
  } finally {
    loading.value = false
  }
}

onMounted(() => {
  loadKeywords()
  loadHotDownloads()
  updateTableHeight()
  updateTableWidth()
  tableResizeObs = new ResizeObserver(updateTableWidth)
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

.hot-view {
  .hot-cards {
    display: flex;
    flex-direction: column;
    gap: 24px;
  }

  .keyword-badge :deep(.el-badge__content) {
    right: -3px;
    top: -3px;
  }

  .table-v2-wrap {
    min-height: 360px;
  }

  .pagination-wrapper {
    display: flex;
    justify-content: center;
    align-items: center;
    gap: 16px;
    padding: 16px 0 0 0;

    .total-info {
      font-size: @font-size-sm;
      color: @text-color-secondary;
    }
  }
}

@media @mobile {
  .pagination-wrapper {
    flex-direction: column;
    gap: 8px;
  }
}
</style>
