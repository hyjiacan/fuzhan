<template>
  <div class="message-center page-container page-container--fill page-container--scroll">
    <!-- 头部 -->
    <div class="header-section">
      <div class="header-left">
        <h2>消息中心</h2>
        <p class="description">
          {{ isAdmin ? '系统告警、安全事件与运行状态通知集中在此' : '你的下载任务、账号与文件变动通知集中在此' }}
        </p>
      </div>
      <div class="header-right">
        <el-button v-if="unread > 0" size="small" :loading="marking" @click="markAllRead">
          <el-icon><Check /></el-icon>
          全部标记已读
        </el-button>
        <el-button type="primary" size="small" :loading="loading" @click="loadAll">
          <el-icon><Refresh /></el-icon>
          刷新
        </el-button>
      </div>
    </div>

    <!-- 未读分类统计 -->
    <div class="stat-cards">
      <div
        class="stat-card hover-elevate"
        :class="{ active: !filters.category }"
        @click="applyCategory('')"
      >
        <div class="stat-label">未读总数</div>
        <div class="stat-value">{{ unread }}</div>
      </div>
      <div
        v-for="c in categoryCards"
        :key="c.key"
        class="stat-card hover-elevate"
        :class="{ active: filters.category === c.key }"
        @click="applyCategory(c.key)"
      >
        <div class="stat-label">{{ c.label }}</div>
        <div class="stat-value" :class="c.key">{{ c.value }}</div>
      </div>
    </div>

    <!-- 筛选区 -->
    <div class="filter-section">
      <el-select v-model="filters.category" placeholder="消息分类" clearable size="small" style="width: 150px">
        <el-option v-for="(m, k) in categoryMeta" :key="k" :label="m.label" :value="k" />
      </el-select>
      <el-checkbox v-model="filters.unreadOnly" size="small">仅未读</el-checkbox>
      <div class="filter-actions">
        <el-button size="small" type="primary" :loading="loading" @click="onSearch">查询</el-button>
        <el-button size="small" @click="onReset">重置</el-button>
      </div>
    </div>

    <div ref="wrapRef" class="table-wrap table-panel" v-loading="loading">
      <el-table :data="list" size="small" :border="false" :max-height="tableHeight" @row-click="openDetail">
        <el-table-column label="状态" width="70">
          <template #default="{ row }">
            <span class="read-dot" :class="{ unread: !row.read }" :title="row.read ? '已读' : '未读'"></span>
          </template>
        </el-table-column>
        <el-table-column label="时间" width="170">
          <template #default="{ row }">{{ formatTime(row.last_seen_at || row.created_at) }}</template>
        </el-table-column>
        <el-table-column label="分类" width="110">
          <template #default="{ row }">
            <el-tag :type="categoryMeta[row.category]?.type || 'info'" size="small" effect="light">
              {{ categoryMeta[row.category]?.label || row.category }}
            </el-tag>
          </template>
        </el-table-column>
        <el-table-column label="级别" width="80">
          <template #default="{ row }">
            <el-tag :type="levelMeta[row.level]?.type || 'info'" size="small" effect="plain">
              {{ levelMeta[row.level]?.label || row.level }}
            </el-tag>
          </template>
        </el-table-column>
        <el-table-column label="标题" min-width="240">
          <template #default="{ row }">
            <span class="msg-title" :class="{ unread: !row.read }">{{ row.title }}</span>
            <el-tag v-if="row.count > 1" size="small" type="info" effect="plain" class="count-tag">×{{ row.count }}</el-tag>
          </template>
        </el-table-column>
        <el-table-column label="内容" min-width="260">
          <template #default="{ row }">
            <span class="msg-content" :title="row.content || ''">{{ oneLine(row.content) }}</span>
          </template>
        </el-table-column>
        <el-table-column label="操作" width="150" fixed="right">
          <template #default="{ row }">
            <el-button v-if="row.link" link type="primary" size="small" @click.stop="goLink(row)">查看详情</el-button>
            <el-button v-if="!row.read" link size="small" @click.stop="markOne(row)">标记已读</el-button>
          </template>
        </el-table-column>
      </el-table>
      <el-empty v-if="!loading && listError" description="消息加载失败" :image-size="80">
        <el-button size="small" @click="loadList">重试</el-button>
      </el-empty>
      <el-empty v-else-if="!loading && list.length === 0" description="暂无消息" :image-size="80" />
      <div class="pagination-wrap" v-if="total > 0">
        <el-pagination
          v-model:current-page="page"
          v-model:page-size="pageSize"
          :total="total"
          :page-sizes="[10, 20, 50, 100]"
          layout="total, sizes, prev, pager, next"
          @current-change="loadList"
          @size-change="onPageSizeChange"
        />
      </div>
    </div>

    <!-- 消息详情 -->
    <el-dialog v-model="detailVisible" title="消息详情" width="720px" append-to-body>
      <el-descriptions v-if="current" :column="2" border size="small">
        <el-descriptions-item label="分类">
          <el-tag :type="categoryMeta[current.category]?.type || 'info'" size="small">
            {{ categoryMeta[current.category]?.label || current.category }}
          </el-tag>
        </el-descriptions-item>
        <el-descriptions-item label="级别">
          <el-tag :type="levelMeta[current.level]?.type || 'info'" size="small">
            {{ levelMeta[current.level]?.label || current.level }}
          </el-tag>
        </el-descriptions-item>
        <el-descriptions-item label="首次时间">{{ formatTime(current.created_at) }}</el-descriptions-item>
        <el-descriptions-item label="最近时间">{{ formatTime(current.last_seen_at || current.created_at) }}</el-descriptions-item>
        <el-descriptions-item label="重复次数">{{ current.count || 1 }}</el-descriptions-item>
        <el-descriptions-item label="状态">{{ current.read ? '已读' : '未读' }}</el-descriptions-item>
        <el-descriptions-item label="标题" :span="2">
          <span class="wrap">{{ current.title }}</span>
        </el-descriptions-item>
        <el-descriptions-item label="内容" :span="2">
          <span class="wrap break">{{ current.content || '-' }}</span>
        </el-descriptions-item>
      </el-descriptions>
      <template #footer>
        <el-button size="small" @click="detailVisible = false">关闭</el-button>
        <el-button v-if="current && current.link" size="small" type="primary" @click="goLink(current)">
          前往查看
        </el-button>
      </template>
    </el-dialog>
  </div>
</template>

<script setup>
import { ref, computed, onMounted, onUnmounted } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { Check, Refresh } from '@element-plus/icons-vue'
import { MessageApi } from '@/api'
import store from '@/store'

const route = useRoute()
const router = useRouter()

// 受众由路由 meta 决定：/admin/messages → admin，/user/messages → user
const audience = computed(() => route.meta.messageAudience || 'admin')
const isAdmin = computed(() => audience.value === 'admin')

const categoryMeta = {
  storage_alert: { label: '存储告警', type: 'danger' },
  security: { label: '安全事件', type: 'danger' },
  url_download: { label: 'URL 下载', type: 'primary' },
  quota: { label: '容量配额', type: 'warning' },
  account: { label: '账号变动', type: 'info' }
}

const levelMeta = {
  info: { label: '提示', type: 'info' },
  warning: { label: '警告', type: 'warning' },
  critical: { label: '严重', type: 'danger' }
}

// ============ 列表 ============
const loading = ref(false)
const marking = ref(false)
const listError = ref(false)
const list = ref([])
const total = ref(0)
const unread = ref(0)
const byCategory = ref({})
const page = ref(1)
const pageSize = ref(20)
const filters = ref({ category: '', unreadOnly: false })

const categoryCards = computed(() => Object.entries(categoryMeta).map(([key, meta]) => ({
  key,
  label: meta.label,
  value: byCategory.value[key] || 0
})))

const buildParams = () => {
  const p = { page: page.value, pageSize: pageSize.value, audience: audience.value }
  if (filters.value.category) p.category = filters.value.category
  if (filters.value.unreadOnly) p.unreadOnly = true
  return p
}

const loadList = async () => {
  loading.value = true
  listError.value = false
  try {
    const res = await MessageApi.list(buildParams())
    if (res.success && res.data) {
      list.value = res.data.list || []
      total.value = res.data.total || 0
      unread.value = res.data.unread || 0
      byCategory.value = res.data.by_category || {}
      if (isAdmin.value) store.setMessageUnread(unread.value)
    } else {
      listError.value = true
    }
  } catch {
    list.value = []
    total.value = 0
    listError.value = true
  } finally {
    loading.value = false
  }
}

const loadAll = () => {
  loadList()
}

const onSearch = () => {
  page.value = 1
  loadList()
}

const onReset = () => {
  filters.value = { category: '', unreadOnly: false }
  page.value = 1
  loadList()
}

const onPageSizeChange = () => {
  page.value = 1
  loadList()
}

const applyCategory = (key) => {
  filters.value.category = key
  onSearch()
}

// ============ 已读 ============
const markOne = async (row) => {
  await MessageApi.markRead([row.id], { audience: audience.value })
  await loadList()
}

const markAllRead = async () => {
  marking.value = true
  try {
    const params = { audience: audience.value }
    if (filters.value.category) params.category = filters.value.category
    await MessageApi.markAllRead(params)
    unread.value = 0
    if (isAdmin.value) store.setMessageUnread(0)
    await loadList()
  } finally {
    marking.value = false
  }
}

// ============ 详情 ============
const detailVisible = ref(false)
const current = ref(null)

const openDetail = async (row) => {
  current.value = row
  detailVisible.value = true
  if (!row.read) {
    row.read = true
    MessageApi.markRead([row.id], { audience: audience.value }).then(() => loadList()).catch(() => {})
  }
}

const goLink = (row) => {
  if (!row?.link) return
  detailVisible.value = false
  router.push(row.link)
}

// ============ 展示辅助 ============
const oneLine = (text) => (text || '').replace(/\s+/g, ' ').trim()

const formatTime = (iso) => {
  if (!iso) return '-'
  try {
    return new Date(iso).toLocaleString()
  } catch {
    return iso
  }
}

// ============ 表格高度 ============
const wrapRef = ref(null)
const tableHeight = ref(400)
let tableResizeObs = null
const updateTableSize = () => {
  const el = wrapRef.value
  if (el) {
    const height = el.clientHeight || 400
    tableHeight.value = height > 60 ? height - 61 : height
  }
}

onMounted(() => {
  updateTableSize()
  tableResizeObs = new ResizeObserver(updateTableSize)
  if (wrapRef.value) tableResizeObs.observe(wrapRef.value)
  loadAll()
})

onUnmounted(() => {
  tableResizeObs?.disconnect()
})
</script>

<style lang="less" scoped>
@import '@/styles/variables.less';

.message-center {
  .stat-cards {
    display: grid;
    grid-template-columns: repeat(auto-fit, minmax(140px, 1fr));
    gap: 12px;
    margin-bottom: 16px;

    .stat-card {
      padding: 14px 16px;
      background: @bg-color;
      border-radius: @content-radius;
      box-shadow: @shadow-sm;
      cursor: pointer;
      border: 1px solid transparent;

      &.active {
        border-color: var(--el-color-primary-light-5);
      }

      .stat-label {
        font-size: @font-size-xs;
        color: @text-color-secondary;
        margin-bottom: 6px;
      }

      .stat-value {
        font-size: @font-size-xxl;
        font-weight: 600;
        line-height: 1.2;

        &.storage_alert,
        &.security {
          color: var(--el-color-danger);
        }

        &.quota {
          color: var(--el-color-warning);
        }

        &.url_download {
          color: var(--el-color-primary);
        }
      }
    }
  }

  .filter-section {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: 8px;
    padding: 12px;
    margin-bottom: 12px;
    background: @bg-color;
    border-radius: @content-radius;
    box-shadow: @shadow-sm;

    .filter-actions {
      margin-left: auto;
      display: flex;
      gap: 8px;
    }
  }

  .table-wrap {
    :deep(.el-table .el-table__row) {
      cursor: pointer;
    }
  }

  .read-dot {
    display: inline-block;
    width: 8px;
    height: 8px;
    border-radius: 50%;
    background: @border-color;

    &.unread {
      background: var(--el-color-danger);
      box-shadow: 0 0 4px var(--el-color-danger-light-5);
    }
  }

  .msg-title {
    color: @text-color-secondary;

    &.unread {
      color: @text-color;
      font-weight: 600;
    }
  }

  .count-tag {
    margin-left: 6px;
  }

  .msg-content {
    display: block;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
    color: @text-color-secondary;
  }

  .wrap {
    white-space: pre-wrap;
    word-break: break-word;
  }

  .break {
    word-break: break-all;
  }
}
</style>
