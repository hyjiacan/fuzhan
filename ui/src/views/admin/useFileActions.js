import { ref, computed } from 'vue'
import { ElMessage, ElMessageBox } from 'element-plus'
import { AdminApi, IndexApi } from '@/api'
import { PathUtils, NumberUtils } from '@/utils'
import { downloadWithTicket } from '@/utils/download'
import { formatErrorMessage } from '@/utils/error'
import { isDir } from './fileTableColumns'

// 移动/重命名弹框宽度：桌面 800px，小屏按百分比自适应
const MOVE_DIALOG_MAX_WINDOW = 860

/**
 * 文件操作：索引扫描、移动/重命名、预览/下载、删除。
 * currentPath/currentFile/checkedRowKeys/loadCurrentDir/displayList 由视图注入；
 * refreshList 用于操作后刷新（搜索态重跑搜索，浏览态重载目录），缺省回退 loadCurrentDir。
 */
export const useFileActions = ({
  currentPath, currentFile, checkedRowKeys, loadCurrentDir, displayList, refreshList
}) => {
  const refresh = refreshList || loadCurrentDir

  // ============ 索引扫描 ============
  const scanning = ref(false)
  const scanProgress = ref({ status: 'idle', scanned_files: 0, total_files: 0, current_file: '', error_message: '' })
  let progressTimer = null

  async function loadScanProgress() {
    try {
      const res = await IndexApi.getScanProgress()
      if (res.success) {
        scanProgress.value = res.data
      }
    } catch (err) {
      // 静默失败
    }
  }

  function startPollProgress() {
    loadScanProgress()
    progressTimer = setInterval(() => {
      loadScanProgress()
    }, 3000)
  }

  function stopPollProgress() {
    if (progressTimer) {
      clearInterval(progressTimer)
      progressTimer = null
    }
  }

  async function handleScan() {
    scanning.value = true
    try {
      const res = await IndexApi.triggerScan()
      if (res.success) {
        ElMessage.success('扫描已启动')
        startPollProgress()
      }
    } catch (err) {
      ElMessage.error(formatErrorMessage(err, '启动扫描失败'))
    } finally {
      scanning.value = false
    }
  }

  // ============ 移动/重命名 ============
  const moveModalVisible = ref(false)
  const targetRootName = ref('')
  const targetSubPath = ref('')
  const moving = ref(false)
  const moveDialogWidth = ref('800px')
  const updateMoveDialogWidth = () => {
    moveDialogWidth.value = window.innerWidth < MOVE_DIALOG_MAX_WINDOW ? '92%' : '800px'
  }

  const openMoveModal = (file) => {
    currentFile.value = file
    targetRootName.value = file.root_name || ''
    // 预填相对根目录的路径（去除 rootName 前缀），避免与 handleMove 拼接时出现重复嵌套
    let rel = file.path || ''
    const prefix = '/' + (file.root_name || '')
    if (rel.startsWith(prefix + '/')) {
      rel = rel.slice(prefix.length + 1)
    }
    targetSubPath.value = rel
    moveModalVisible.value = true
  }

  // 目录移动会递归影响其下所有子目录与文件，执行前用二次确认提示影响范围
  const confirmDirMove = async (message) => {
    try {
      await ElMessageBox.confirm(message, '确认移动目录', {
        type: 'warning',
        confirmButtonText: '继续移动',
        cancelButtonText: '取消'
      })
      return true
    } catch {
      return false
    }
  }

  // 统计若干目录的影响范围；统计失败返回 null（仅降级提示文案，不阻断操作）
  const loadDirMoveStats = async (paths) => {
    try {
      const res = await AdminApi.getDirStats(paths)
      if (res.success && res.data) {
        return {
          dirCount: Number(res.data.dir_count) || 0,
          fileCount: Number(res.data.file_count) || 0,
          totalSize: Number(res.data.total_size) || 0
        }
      }
    } catch {
      // 统计失败按无数据处理
    }
    return null
  }

  const dirImpactText = (stats) => stats
    ? `其下还有 ${stats.dirCount} 个文件夹、${stats.fileCount} 个文件（共 ${NumberUtils.formatFileSize(stats.totalSize)}），将一并移动。`
    : '其下所有子目录与文件将一并移动。'

  const handleMove = async () => {
    if (!targetSubPath.value || !targetSubPath.value.trim()) {
      ElMessage.warning('请输入目标路径（子目录或新文件名）')
      return
    }

    // 验证目标路径不能包含 .. 等越权路径
    const subPath = targetSubPath.value.trim()
    if (subPath.includes('..')) {
      ElMessage.error('目标路径无效，不能包含 ..')
      return
    }

    // 目标路径 = 根目录名 + 子路径
    const target = targetRootName.value + '/' + subPath
    // 源路径 = 根目录名 + 原相对路径
    const oldFullPath = currentFile.value.path

    // 目录移动会递归影响整棵子树，执行前提示影响范围
    if (isDir(currentFile.value)) {
      const stats = await loadDirMoveStats([oldFullPath])
      const name = currentFile.value.name || ''
      if (!(await confirmDirMove(`目录 "${name}" ${dirImpactText(stats)}是否继续？`))) return
    }

    moving.value = true
    try {
      const data = await AdminApi.move(oldFullPath, target)
      if (data.success) {
        ElMessage.success('操作成功')
        moveModalVisible.value = false
        targetSubPath.value = ''
        refresh()
      } else {
        ElMessage.error(data.message || '操作失败')
      }
    } catch (e) {
      ElMessage.error('操作失败')
    } finally {
      moving.value = false
    }
  }

  // ============ 批量移动 ============
  // 勾选基于当前显示列表（搜索时为搜索结果）
  const selectedRows = computed(() =>
    displayList.value.filter(f => checkedRowKeys.value.includes(f.path))
  )
  const selectedFileCount = computed(() => selectedRows.value.filter(f => !isDir(f)).length)
  const selectedDirCount = computed(() => selectedRows.value.filter(f => isDir(f)).length)

  const batchMoveModalVisible = ref(false)
  const batchMoveSubPath = ref('')
  const batchMoving = ref(false)

  // 打开批量移动：文件与目录都可移动（后端 MoveFile 已支持目录）
  const openBatchMoveModal = () => {
    if (selectedRows.value.length === 0) {
      ElMessage.warning('请选择要移动的条目')
      return
    }
    // 预填当前目录相对根目录的子路径（currentPath 形如 rootName/sub/dir）
    const parts = (currentPath.value || '').split('/').filter(Boolean)
    batchMoveSubPath.value = parts.length > 1 ? parts.slice(1).join('/') : ''
    batchMoveModalVisible.value = true
  }

  const handleBatchMove = async () => {
    const items = selectedRows.value
    if (items.length === 0) return
    const sub = batchMoveSubPath.value.trim().replace(/^\/+/, '').replace(/\/+$/, '')
    if (sub.includes('..')) {
      ElMessage.error('目标路径无效，不能包含 ..')
      return
    }

    // 选中项包含目录时，提示整棵子树的影响范围
    const dirs = items.filter(f => isDir(f))
    if (dirs.length > 0) {
      const stats = await loadDirMoveStats(dirs.map(f => f.path))
      const msg = `已选 ${items.length} 项（其中目录 ${dirs.length} 个），${dirImpactText(stats)}是否继续？`
      if (!(await confirmDirMove(msg))) return
    }

    batchMoving.value = true
    let successCount = 0
    let skippedCount = 0
    const failures = []
    try {
      for (const file of items) {
        const rootName = file.root_name || (file.path || '').split('/').filter(Boolean)[0] || ''
        if (!rootName) {
          failures.push(`${file.name}: 无法确定根目录`)
          continue
        }
        const target = [rootName, sub, file.name].filter(Boolean).join('/')
        // 已在目标目录，无需移动（path 带前导 /，比较前统一去除）
        if (target === (file.path || '').replace(/^\/+/, '')) {
          skippedCount++
          continue
        }
        try {
          const data = await AdminApi.move(file.path, target)
          if (data.success) {
            successCount++
          } else {
            failures.push(`${file.name}: ${data.message || '移动失败'}`)
          }
        } catch (e) {
          failures.push(`${file.name}: ${formatErrorMessage(e, '移动失败')}`)
        }
      }

      if (failures.length === 0) {
        const skippedText = skippedCount > 0 ? `，${skippedCount} 个已在目标目录` : ''
        ElMessage.success(`已移动 ${successCount} 项${skippedText}`)
      } else {
        ElMessage.error(`${failures.length} 个条目移动失败：${failures.join('；')}`)
      }
      batchMoveModalVisible.value = false
      checkedRowKeys.value = []
      refresh()
    } finally {
      batchMoving.value = false
    }
  }

  // ============ 预览/下载 ============
  const previewDialogVisible = ref(false)
  const previewFileData = ref({})

  // 管理下载走 /admin/download（带鉴权）；换一次性票据后在 URL 带 t=（登录凭证不进 URL）
  const adminDownloadHref = (fullPath) => {
    const p = PathUtils.encodeFilePath(fullPath)
    return `/api/v1/web/admin/download/${p}`
  }

  const previewFile = (file) => {
    previewFileData.value = file
    previewDialogVisible.value = true
  }

  const downloadFile = async (file) => {
    if (file?.path) {
      const fullPath = file.path
      await downloadWithTicket(adminDownloadHref(fullPath))
    }
  }

  // ============ 删除 ============
  const deleting = ref(false)
  const handleDelete = async (file) => {
    const isDirectory = isDir(file)
    try {
      await ElMessageBox.confirm(
        isDirectory
          ? `确定要删除目录 "${file.name}" 及其所有内容吗？此操作不可恢复。`
          : `确定要删除文件 "${file.name}" 吗？此操作不可恢复。`,
        '确认删除',
        {
          type: 'warning',
          confirmButtonText: '删除',
          cancelButtonText: '取消'
        }
      )
    } catch {
      return
    }
    deleting.value = true
    try {
      const deletePath = file.path
      const data = await AdminApi.delete(deletePath)
      if (data.success) {
        ElMessage.success('删除成功')
        refresh()
      } else {
        ElMessage.error(data.message || '删除失败')
      }
    } catch (e) {
      ElMessage.error('删除失败')
    } finally {
      deleting.value = false
    }
  }

  const handleBatchDelete = async () => {
    const selected = displayList.value.filter(f => checkedRowKeys.value.includes(f.path))
    if (selected.length === 0) return
    const dirCount = selected.filter(f => isDir(f)).length
    const fileCount = selected.length - dirCount
    let contentText
    if (dirCount > 0 && fileCount > 0) {
      contentText = `确定要删除选中的 ${fileCount} 个文件和 ${dirCount} 个目录（含目录下所有内容）吗？此操作不可恢复。`
    } else if (dirCount > 0) {
      contentText = `确定要删除选中的 ${dirCount} 个目录（含目录下所有内容）吗？此操作不可恢复。`
    } else {
      contentText = `确定要删除选中的 ${fileCount} 个文件吗？此操作不可恢复。`
    }
    try {
      await ElMessageBox.confirm(contentText, '确认删除', {
        type: 'warning',
        confirmButtonText: '删除',
        cancelButtonText: '取消'
      })
    } catch {
      return
    }
    deleting.value = true
    try {
      let successCount = 0
      for (const file of selected) {
        const data = await AdminApi.delete(file.path)
        if (data.success) {
          successCount++
        }
      }
      ElMessage.success(`已删除 ${successCount} 个文件`)
      checkedRowKeys.value = []
      refresh()
    } catch (e) {
      ElMessage.error('删除失败')
    } finally {
      deleting.value = false
    }
  }

  return {
    scanning, scanProgress, loadScanProgress, startPollProgress, stopPollProgress, handleScan,
    moveModalVisible, targetRootName, targetSubPath, moving, moveDialogWidth,
    updateMoveDialogWidth, openMoveModal, handleMove,
    selectedFileCount, selectedDirCount,
    batchMoveModalVisible, batchMoveSubPath, batchMoving, openBatchMoveModal, handleBatchMove,
    previewDialogVisible, previewFileData, adminDownloadHref, previewFile, downloadFile,
    deleting, handleDelete, handleBatchDelete
  }
}