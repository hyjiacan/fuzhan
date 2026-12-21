<template>
  <div class="admin-files page-container page-container--fill">
    <!-- Header -->
    <div class="header-section">
      <div class="header-left">
        <h2>文件管理</h2>
      </div>
      <div class="header-right">
        <div class="header-actions">
          <el-input ref="searchInputRef" v-model="searchQuery" :maxlength="200" placeholder="搜索文件..."
            class="search-input" clearable name="search-query" @keydown.enter="searchFiles" />
          <el-button @click="handleRefresh" :loading="loading">刷新</el-button>
          <el-button v-if="checkedRowKeys.length > 0" @click="openBatchMoveModal">
            移动选中 ({{ checkedRowKeys.length }})
          </el-button>
          <el-button v-if="checkedRowKeys.length > 0" type="danger" @click="handleBatchDelete">
            删除选中 ({{ checkedRowKeys.length }})
          </el-button>
          <el-divider direction="vertical" class="action-divider" />
          <el-button type="primary" @click="handleScan" :loading="scanning" size="small">
            触发全量扫描
          </el-button>
          <span v-if="scanProgress.status === 'running'" class="scan-progress-text">
            扫描中: {{ scanProgress.scanned_files }} / {{ scanProgress.total_files }}
          </span>
          <span v-else-if="scanProgress.status === 'completed'" class="scan-progress-text completed">
            扫描完成
          </span>
          <span v-else-if="scanProgress.status === 'failed'" class="scan-progress-text failed">
            扫描失败: {{ scanProgress.error_message }}
          </span>
        </div>
      </div>
    </div>
    <div class="content-header">
      <div class="breadcrumb-actions">
        <!-- 搜索状态显示（与 HomeView 一致） -->
        <div v-if="isSearching || searchCompleted" class="search-status">
          <el-icon v-if="isSearching && searchResultCount < 0" class="is-loading" size="14"><Loading /></el-icon>
          <template v-else>
            <span v-if="isSearching">搜索中...</span>
            <span v-else>搜索完成</span>
            <span class="search-count">{{ searchResultCount }} 个结果</span>
            <span class="search-time">耗时 {{ searchTime }}ms</span>
          </template>
          <el-button v-if="!isSearching" size="small" link @click="clearSearch" title="清除搜索">
            ×
          </el-button>
        </div>
        <el-breadcrumb v-else-if="breadcrumb.length > 1" class="breadcrumb" separator="/">
          <el-breadcrumb-item v-for="(item, index) in breadcrumb" :key="index">
            <span class="breadcrumb-link" @click="navigateToBreadcrumb(index)">{{ item.name }}</span>
          </el-breadcrumb-item>
        </el-breadcrumb>
      </div>
      </div>

      <!-- 文件浏览 -->
    <div class="content-table">
      <div ref="tableWrapRef" class="table-v2-wrap" v-loading="loading || isSearching">
        <el-table-v2
          :columns="columns"
          :data="displayList"
          :width="tableWidth"
          :height="tableHeight"
          :row-height="TableConst.ROW_HEIGHT"
          row-key="path"
          @row-dblclick="handleDblClick"
        />
      </div>
    </div>

    <!-- 移动/重命名对话框（类似 Linux mv 命令） -->
    <el-dialog v-model="moveModalVisible" title="移动或重命名" :width="moveDialogWidth">
      <el-form label-width="100px">
        <el-form-item label="文件名">
          <el-input :model-value="currentFile?.name" disabled />
        </el-form-item>
        <el-form-item label="当前路径">
          <el-input :model-value="currentFile?.path" disabled />
        </el-form-item>
        <el-form-item label="目标路径">
          <div class="target-path-input">
            <el-input :model-value="targetRootName" disabled placeholder="根目录" class="root-input" />
            <span class="path-separator">/</span>
            <el-input v-model="targetSubPath" :maxlength="1024" placeholder="输入子目录/文件名" class="sub-path-input" />
          </div>
          <div class="help-text">
            <p>输入目标路径（相对于根目录），如 <code>newname.pdf</code> 或 <code>subdir/newname.pdf</code></p>
          </div>
        </el-form-item>
      </el-form>
      <template #footer>
        <el-space>
          <el-button @click="moveModalVisible = false">取消</el-button>
          <el-button type="primary" :loading="moving" @click="handleMove">确定</el-button>
        </el-space>
      </template>
    </el-dialog>

    <!-- 批量移动对话框：将选中的文件移动到同一子目录 -->
    <el-dialog v-model="batchMoveModalVisible" title="批量移动文件" :width="moveDialogWidth">
      <el-form label-width="100px">
        <el-form-item label="已选文件">
          <span>
            共 {{ checkedRowKeys.length }} 项，可移动文件 {{ selectedFileCount }} 个
            <template v-if="selectedDirCount > 0">（{{ selectedDirCount }} 个目录不支持移动，将被忽略）</template>
          </span>
        </el-form-item>
        <el-form-item label="目标目录">
          <el-input v-model="batchMoveSubPath" :maxlength="1024" placeholder="输入目标子目录（相对各文件所属根目录），留空表示根目录" />
          <div class="help-text">
            <p>文件保持所属根目录与文件名不变，如 <code>subdir</code> 或 <code>a/b</code>；目标目录已存在同名文件时将移动失败。</p>
          </div>
        </el-form-item>
      </el-form>
      <template #footer>
        <el-space>
          <el-button @click="batchMoveModalVisible = false">取消</el-button>
          <el-button type="primary" :loading="batchMoving" @click="handleBatchMove">确定移动</el-button>
        </el-space>
      </template>
    </el-dialog>

    <!-- 备注编辑弹窗（与文件页面一致） -->
    <el-dialog v-model="notesModalVisible" title="编辑备注" width="500px" :class="notesMaximized ? 'preview-maximized' : ''">
      <el-input v-model="editNotes" type="textarea" :rows="4" maxlength="4096" placeholder="输入备注内容..." />
      <template #footer>
        <div style="display: flex; justify-content: flex-end; gap: 8px;">
          <el-button @click="notesMaximized = !notesMaximized">{{ notesMaximized ? '还原' : '最大化' }}</el-button>
          <el-button @click="notesModalVisible = false">取消</el-button>
          <el-button type="primary" :loading="savingNotes" @click="saveNotes">保存</el-button>
        </div>
      </template>
    </el-dialog>

    <!-- 下载记录明细弹窗（分页） -->
    <el-dialog v-model="downloadRecordsVisible" :title="downloadRecordsTitle" width="880px">
      <el-table :data="downloadRecords" v-loading="downloadRecordsLoading" size="small" max-height="420">
        <el-table-column label="下载时间" width="180">
          <template #default="{ row }">{{ TimeUtils.formatDateTime(row.created_at) }}</template>
        </el-table-column>
        <el-table-column prop="client_ip" label="客户端 IP" width="150" />
        <el-table-column label="状态" width="90">
          <template #default="{ row }">
            <el-tag :type="row.status === 'failed' ? 'danger' : 'success'" size="small">
              {{ row.status === 'failed' ? '失败' : '成功' }}
            </el-tag>
          </template>
        </el-table-column>
        <el-table-column label="来源" width="100">
          <template #default="{ row }">{{ sourceTypeLabel(row.source_type) }}</template>
        </el-table-column>
        <el-table-column label="渠道" width="110">
          <template #default="{ row }">
            <el-tag
              v-if="ChannelUtils.META[row.channel]"
              :type="ChannelUtils.META[row.channel].type"
              size="small"
              effect="plain"
            >{{ ChannelUtils.META[row.channel].label }}</el-tag>
            <span v-else class="channel-empty">-</span>
          </template>
        </el-table-column>
        <el-table-column label="用户" min-width="120">
          <template #default="{ row }">{{ row.user_id || '-' }}</template>
        </el-table-column>
      </el-table>
      <AppPagination
        v-if="downloadRecordsTotal > 0"
        style="margin-top: 12px"
        v-model:page="downloadRecordsPage"
        v-model:page-size="downloadRecordsPageSize"
        :total="downloadRecordsTotal"
        :page-sizes="[10, 20, 50, 100]"
        layout="total, sizes, prev, pager, next"
        :background="false"
        @update:page="loadDownloadRecords"
        @update:page-size="handleDownloadRecordsSizeChange"
      />
      <template #footer>
        <el-button @click="downloadRecordsVisible = false">关闭</el-button>
      </template>
    </el-dialog>

    <!-- 预览对话框（dialog 集成在 FilePreview 组件内） -->
    <file-preview v-model="previewDialogVisible" :file="previewFileData" :download="downloadFile" />
  </div>
</template>

<script setup>
import { TableConst, TimeUtils, ChannelUtils } from '@/utils'
import { ref, computed, watch, onUnmounted, onMounted } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { ElMessage } from 'element-plus'
import { Loading } from '@element-plus/icons-vue'
import FilePreview from '@/components/file/FilePreview.vue'
import store from '@/store'
import { FileRecordApi, AdminApi } from '@/api'
import { formatErrorMessage } from '@/utils/error'
import { useFilesTable } from './admin/useFilesTable'
import { useFilesSearch } from './admin/useFilesSearch'
import { useFileActions } from './admin/useFileActions'
import { buildFileColumns, isDir } from './admin/fileTableColumns'

const route = useRoute()
const router = useRouter()

const table = useFilesTable(router)
const search = useFilesSearch({
  store,
  router,
  fileList: table.fileList,
  checkedRowKeys: table.checkedRowKeys,
  loadCurrentDir: table.loadCurrentDir
})
// 勾选应基于当前显示列表（搜索时即搜索结果），此处注入 displayList 源
table.setListSource(() => search.displayList.value)

const actions = useFileActions({
  currentPath: table.currentPath,
  currentFile: table.currentFile,
  checkedRowKeys: table.checkedRowKeys,
  loadCurrentDir: table.loadCurrentDir,
  // 操作后刷新：搜索态重跑搜索，浏览态重载目录
  refreshList: () => handleRefresh(),
  displayList: search.displayList
})

// ============ 备注编辑 ============
const notesModalVisible = ref(false)
const notesMaximized = ref(false)
const editNotes = ref('')
const editNotesRow = ref(null)
const savingNotes = ref(false)

const openNotesEditor = (row) => {
  editNotesRow.value = row
  editNotes.value = row.notes || ''
  notesModalVisible.value = true
}

const saveNotes = async () => {
  const row = editNotesRow.value
  if (!row) {
    ElMessage.warning('无法获取文件记录')
    return
  }
  savingNotes.value = true
  try {
    let recordId = row.record_id
    if (!recordId) {
      const fullPath = row.path || ''
      const rootName = row.root_name || ''
      const fileName = row.name || ''
      const indexPath = rootName ? fullPath.slice(rootName.length + 1) : fullPath
      const findRes = await FileRecordApi.findRecord(fileName, rootName, indexPath)
      if (!findRes.success || !findRes.data?.record) {
        ElMessage.warning('未找到文件索引记录，请稍后重试')
        return
      }
      recordId = findRes.data.record.id
    }
    const res = await FileRecordApi.updateNotes(recordId, editNotes.value)
    if (res.success) {
      ElMessage.success('备注已更新')
      row.notes = editNotes.value
      store.setFileNotes(row.path, editNotes.value, recordId)
      notesModalVisible.value = false
    } else {
      ElMessage.error(res.message || '更新备注失败')
    }
  } catch (e) {
    ElMessage.error(formatErrorMessage(e, '更新备注失败'))
  } finally {
    savingNotes.value = false
  }
}

// ============ 下载记录明细 ============
const downloadRecordsVisible = ref(false)
const downloadRecordsLoading = ref(false)
const downloadRecords = ref([])
const downloadRecordsTotal = ref(0)
const downloadRecordsPage = ref(1)
const downloadRecordsPageSize = ref(10)
const downloadRecordsFile = ref(null)

const downloadRecordsTitle = computed(() => {
  const name = downloadRecordsFile.value?.name
  return name ? `下载记录 - ${name}` : '下载记录'
})

const sourceTypeLabel = (type) => ({ public: '公开', private: '私有', temp: '临时' }[type] || type || '-')

const loadDownloadRecords = async () => {
  const row = downloadRecordsFile.value
  if (!row) return
  downloadRecordsLoading.value = true
  try {
    const res = await AdminApi.listDownloadRecords({
      path: row.path || '',
      recordId: row.record_id || 0,
      page: downloadRecordsPage.value,
      pageSize: downloadRecordsPageSize.value
    })
    if (res.success) {
      downloadRecords.value = res.data?.items || []
      downloadRecordsTotal.value = res.data?.pagination?.total || 0
    } else {
      ElMessage.error(res.message || '查询下载记录失败')
    }
  } catch (e) {
    ElMessage.error(formatErrorMessage(e, '查询下载记录失败'))
  } finally {
    downloadRecordsLoading.value = false
  }
}

const openDownloadRecords = (row) => {
  downloadRecordsFile.value = row
  downloadRecords.value = []
  downloadRecordsTotal.value = 0
  downloadRecordsPage.value = 1
  downloadRecordsVisible.value = true
  loadDownloadRecords()
}

const handleDownloadRecordsSizeChange = () => {
  downloadRecordsPage.value = 1
  loadDownloadRecords()
}

// 列定义由独立模块构建，渲染回调从复合式取用
const columns = buildFileColumns({
  ...table, ...search, ...actions, router,
  openNotesEditor, openDownloadRecords
})

// 解构给模板使用的绑定（<script setup> 仅顶层绑定可被模板访问）
const { loading, breadcrumb, currentFile, checkedRowKeys, tableWrapRef, tableWidth, tableHeight, loadCurrentDir, navigateToBreadcrumb } = table
const { searchQuery, searchInputRef, isSearching, searchCompleted, searchResultCount, searchTime, displayList, searchFiles, clearSearch } = search
const {
  scanning, scanProgress, handleScan,
  moveModalVisible, targetRootName, targetSubPath, moving, moveDialogWidth, handleMove,
  selectedFileCount, selectedDirCount,
  batchMoveModalVisible, batchMoveSubPath, batchMoving, openBatchMoveModal, handleBatchMove,
  previewDialogVisible, previewFileData, downloadFile,
  handleBatchDelete
} = actions

// 刷新：若搜索框有关键字则重跑搜索，否则刷新当前目录
function handleRefresh() {
  if (searchQuery.value.trim()) {
    searchFiles()
    return
  }
  // 搜索框已清空但搜索态仍残留时，displayList 仍指向 store.state.fileList，
  // 只更新本地 fileList 不会生效，需先清掉搜索态
  if (isSearching.value || searchCompleted.value) {
    store.clearSearchState()
  }
  loadCurrentDir()
}

// 双击行
const handleDblClick = (row) => {
  if (isDir(row)) {
    table.enterDir(row)
  }
}

// 路由变化：清空搜索态并切换目录
watch(
  () => route.params.pathMatch,
  async (newPathMatch) => {
    search.resetFromRoute()
    await table.handleRouteChange(newPathMatch)
  },
  { immediate: true }
)

onMounted(() => {
  actions.updateMoveDialogWidth()
  window.addEventListener('resize', actions.updateMoveDialogWidth)
})

onUnmounted(() => {
  actions.stopPollProgress()
  window.removeEventListener('resize', actions.updateMoveDialogWidth)
})
</script>

<style lang="less" scoped>
@import '@/styles/variables.less';

.admin-files {
  .content-header {
    margin-bottom: 12px;
    flex-shrink: 0;
  }

  .scan-progress-text {
    font-size: @font-size-sm;
    color: @text-color-secondary;
    word-break: keep-all;

    &.completed {
      color: var(--el-color-success);
    }

    &.failed {
      color: var(--el-color-danger);
    }
  }

  .action-divider {
    height: 24px;
  }

  .content-table {
    min-height: 0;

    .table-v2-wrap {
      height: 100%;
    }
  }
}

.icon-filetype {
  font-size: 20px;
}

.dir-link {
  cursor: pointer;
  color: @text-color;

  &:hover {
    color: var(--el-color-primary);
  }
}

.help-text {
  font-size: 13px;
  color: @text-color-secondary;
  line-height: 1.8;
  padding: 8px 12px;
  background: @bg-color-secondary;
  border-radius: 4px;
  border-left: 3px solid var(--el-color-primary);
  margin-top: 8px;

  p {
    margin: 4px 0;
  }

  strong {
    color: @text-color;
  }

  code {
    background: @bg-color-tertiary;
    padding: 1px 6px;
    border-radius: 3px;
    font-family: monospace;
    color: var(--el-color-primary);
  }
}

.target-path-input {
  display: flex;
  align-items: center;
  gap: 8px;
  width: 100%;

  .root-input {
    width: 120px;
    flex-shrink: 0;
  }

  .path-separator {
    color: @text-color-secondary;
    font-size: 16px;
    flex-shrink: 0;
  }

  .sub-path-input {
    flex: 1;
  }
}

@media @tablet {
  .breadcrumb-actions {
    flex-wrap: wrap;

    .header-actions {
      width: 100%;
      .search-input {
        flex: 1;
        min-width: 0;
      }
    }
  }
}

.channel-empty {
  color: var(--el-text-color-placeholder);
}
</style>
