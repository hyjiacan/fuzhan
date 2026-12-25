import { ref, computed, nextTick, markRaw } from 'vue'
import { FileRecordApi, DependencyApi, FileApi, request, CHUNK_UPLOAD_TIMEOUT, FINALIZE_TIMEOUT } from '@/api'
import { NumberUtils, xxh3Hash } from '@/utils'
import { formatErrorMessage } from '@/utils/error'
import { safeStorage } from '@/utils/storage'
import { SESSION_KEY_PREFIX } from '../constants'

// 分片上传池的固定并发数：多片并行，让「读盘/哈希」与「网络」重叠
const CHUNK_CONCURRENCY = 3
// 已完成项保留上限：超出后移除最早完成的条目，避免队列与内存无限增长
const MAX_COMPLETED_ITEMS = 200
// 上传进度写入节流间隔（毫秒）：避免每个分片都写响应式字段导致整列表重渲染
const PROGRESS_THROTTLE_MS = 300

// 本地分片上传队列：入队/移除/暂停/重试/续传/会话持久化、分片池上传与进度、备注依赖提交
export function useUploadQueue({
  form,
  getApiUrl,
  needsRootSelection,
  props,
  message,
  dialog,
  emit
}) {
  const uploadQueue = ref([])
  const uploading = ref(false)
  const queueItemRefs = {}
  let queueIdCounter = 0
  // 本轮是否发生取消：取消后队列清空时不应误报 upload-success（与旧流程语义保持一致）
  let cancelledInBatch = false

  // ===== 上传会话持久化：每个会话独立 key（按 uploadId），只写自己的 key，不清理其它会话，
  //      避免多页面同时上传时互相覆盖或误删其它页签的会话 =====
  const saveUploadSessions = () => {
    const filtered = uploadQueue.value.filter(item => item.status === 'uploading' || item.status === 'pending' || item.status === 'paused')
    for (const item of filtered) {
      if (!item.uploadId) continue
      const session = {
        id: item.id,
        name: item.name,
        size: item.size,
        uploadId: item.uploadId,
        status: item.status,
        progress: item.progress,
        speed: item.speed,
        elapsed: item.elapsed,
        remaining: item.remaining,
        displayText: item.displayText,
        rootName: item.rootName || form.rootName,
        uploadDir: item.uploadDir || form.uploadDir
      }
      safeStorage.set(SESSION_KEY_PREFIX + item.uploadId, JSON.stringify(session))
    }
  }

  const loadUploadSessions = () => {
    const sessions = []
    let keys = []
    try {
      keys = Object.keys(localStorage)
    } catch {
      return sessions
    }
    for (const key of keys) {
      if (!key.startsWith(SESSION_KEY_PREFIX)) continue
      const saved = safeStorage.get(key)
      if (!saved) continue
      try {
        const session = JSON.parse(saved)
        if (session && session.uploadId) sessions.push(session)
      } catch (e) {
        safeStorage.remove(key)
      }
    }
    return sessions
  }

  const removeUploadSession = (uploadId) => {
    if (!uploadId) return
    safeStorage.remove(SESSION_KEY_PREFIX + uploadId)
  }

  const clearUploadSessions = () => {
    let keys = []
    try {
      keys = Object.keys(localStorage)
    } catch {
      return
    }
    for (const key of keys) {
      if (key.startsWith(SESSION_KEY_PREFIX)) {
        safeStorage.remove(key)
      }
    }
  }

  const restoreUploadSessions = async () => {
    const savedSessions = loadUploadSessions()

    if (savedSessions.length === 0) {
      return
    }

    for (const saved of savedSessions) {
      if (!saved.uploadId) continue

      try {
        const getSessionUrl = getApiUrl('getSession', saved.uploadId)
        if (!getSessionUrl) {
          continue
        }
        const sessionStatusData = await request.get(getSessionUrl, { baseURL: '' })

        if (sessionStatusData.success && sessionStatusData.data?.session) {
          const session = sessionStatusData.data.session
          if (session.status !== 'completed' && session.status !== 'cancelled') {
            let restoreStatus = saved.status
            if (restoreStatus === 'paused' && !saved.file) {
              restoreStatus = 'needFile'
            }
            const queueItem = {
              id: saved.id,
              name: saved.name,
              size: saved.size,
              uploadId: saved.uploadId,
              status: restoreStatus,
              progress: session.uploaded_indexes?.length
                ? Math.round((session.uploaded_indexes.length / session.total_chunks) * 100)
                : 0,
              error: '',
              speed: saved.speed || '',
              elapsed: saved.elapsed || '',
              remaining: saved.remaining || '',
              displayText: saved.displayText || '',
              rootName: saved.rootName,
              uploadDir: saved.uploadDir,
              // 取消用控制器：上传开始时创建，结束时清理（见 processQueue）
              abortController: null,
              // 校验值：算法勾选、结果、加载/错误状态与服务器定位信息（仅内存回显，不落库）
              checksumAlgorithms: [],
              checksums: null,
              checksumLoading: false,
              checksumError: '',
              checksumStorageType: '',
              checksumRootName: '',
              checksumPath: '',
              checksumCode: ''
            }
            uploadQueue.value.push(queueItem)
            const statusText = restoreStatus === 'needFile' ? '，请重新选择文件' : (restoreStatus === 'paused' ? '（已暂停）' : '')
            message.info(`已恢复上传会话: ${saved.name}${statusText}`)
          } else {
            removeUploadSession(saved.uploadId)
          }
        }
      } catch (e) {
        console.error('恢复上传会话失败:', e)
        removeUploadSession(saved.uploadId)
      }
    }
  }

  const calculateXXH3 = async (buffer) => xxh3Hash(buffer)
  const formatFileSize = (bytes) => NumberUtils.formatFileSize(bytes)

  // 判定当前上传的存储类型（用于服务器端校验值定位）
  const getStorageType = () => {
    const url = getApiUrl('createSession') || ''
    if (url.includes('/private/')) return 'private'
    if (url.includes('/temp/')) return 'temp'
    return 'public'
  }

  // 计算校验值：由服务器对已存储的文件计算（MD5/SHA1/SHA256），与 URL 上传一致
  const computeChecksum = async (item) => {
    const algorithms = item.checksumAlgorithms || []
    if (algorithms.length === 0) {
      message.warning('请至少选择一种校验算法')
      return
    }
    if (!item.checksumStorageType) {
      message.warning('该文件暂不支持计算校验值')
      return
    }
    const payload = { storage_type: item.checksumStorageType, algorithms }
    if (item.checksumStorageType === 'public') {
      payload.root_name = item.checksumRootName
      payload.path = item.checksumPath
    } else {
      payload.code = item.checksumCode
    }
    item.checksumLoading = true
    item.checksumError = ''
    try {
      const res = await FileApi.computeChecksum(payload)
      item.checksums = res?.data?.checksums || null
    } catch (e) {
      item.checksumError = formatErrorMessage(e, '计算校验值失败')
      message.error(item.checksumError)
    } finally {
      item.checksumLoading = false
    }
  }

  const scrollToQueueItem = (itemId) => {
    nextTick(() => {
      const el = queueItemRefs[itemId]
      if (el) {
        el.scrollIntoView({ block: 'nearest', behavior: 'smooth' })
      }
    })
  }

  // 已完成项保留上限：从队首开始移除超出上限的最早完成项（同步清理 DOM ref，避免内存残留）
  const trimCompletedItems = () => {
    const completed = uploadQueue.value.filter(item => item.status === 'completed')
    let overflow = completed.length - MAX_COMPLETED_ITEMS
    if (overflow <= 0) return
    let removed = 0
    // 按队列顺序（最早完成的排在前面）逐个移除
    for (let i = 0; i < uploadQueue.value.length && overflow > 0; i++) {
      const item = uploadQueue.value[i]
      if (item.status !== 'completed') continue
      uploadQueue.value.splice(i, 1)
      delete queueItemRefs[item.id]
      i--
      overflow--
      removed++
    }
    if (removed > 0) {
      emit('upload-change', uploadQueue.value.length)
    }
  }

  const addFileToQueue = (fileData) => {
    const queueItem = {
      id: ++queueIdCounter,
      name: fileData.name,
      size: fileData.size,
      status: 'pending',
      progress: 0,
      error: '',
      file: fileData.file,
      rootName: form.rootName,
      uploadDir: form.uploadDir,
      notes: fileData.notes || '',
      depFileName: fileData.depFileName || '',
      depFileRecordId: fileData.depFileRecordId || null,
      depRelation: fileData.depRelation || 'requires',
      depDescription: fileData.depDescription || '',
      showNotes: false,
      showDeps: false,
      uploadDirPath: form.uploadDir,
      // 取消用控制器：上传开始时创建，结束时清理（见 processQueue）
      abortController: null,
      // 校验值：算法勾选、结果、加载/错误状态与服务器定位信息（仅内存回显，不落库）
      checksumAlgorithms: [],
      checksums: null,
      checksumLoading: false,
      checksumError: '',
      checksumStorageType: '',
      checksumRootName: '',
      checksumPath: '',
      checksumCode: ''
    }
    uploadQueue.value.push(queueItem)
    emit('upload-change', uploadQueue.value.length)
    scrollToQueueItem(queueItem.id)
  }

  const removeFromQueue = async (id) => {
    const index = uploadQueue.value.findIndex(item => item.id === id)
    if (index === -1) return

    const item = uploadQueue.value[index]

    if (item.status === 'uploading') {
      dialog.warning({
        title: '取消上传',
        content: `确定要取消上传 "${item.name}" 吗？`,
        positiveText: '确定取消',
        negativeText: '继续上传',
        onPositiveClick: async () => {
          // 显式信号：先中断在途分片请求，再置取消状态，让分片池在下一片开始前退出
          // （旧实现用 setInterval 轮询等待上传循环退出，定时器无法清理，已删除）
          cancelledInBatch = true
          item.status = 'cancelled'
          if (item.abortController) {
            // 只 abort 不置空：在途分片请求需要仍持有该 signal 才能被中断，
            // 控制器由 processQueue 在收尾时统一清理
            item.abortController.abort()
          }
          // 立即通知服务端取消会话，不等待上传循环退出
          if (item.uploadId) {
            const cancelUrl = getApiUrl('cancel', item.uploadId)
            if (cancelUrl) {
              request.delete(cancelUrl, { baseURL: '' }).catch((e) => {
                console.error('取消上传请求失败:', e)
              })
            }
          }
          const idx = uploadQueue.value.findIndex(i => i.id === id)
          if (idx !== -1) {
            uploadQueue.value.splice(idx, 1)
            delete queueItemRefs[id]
            saveUploadSessions()
            emit('upload-change', uploadQueue.value.length)
          }
          message.info(`${item.name} 已取消`)
        }
      })
      return
    }

    if (item.uploadId) {
      try {
        const cancelUrl = getApiUrl('cancel', item.uploadId)
        if (cancelUrl) {
          await request.delete(cancelUrl, { baseURL: '' })
        }
      } catch (e) {
        console.error('取消上传会话失败:', e)
      }
    }

    uploadQueue.value.splice(index, 1)
    delete queueItemRefs[id]
    saveUploadSessions()
    emit('upload-change', uploadQueue.value.length)
  }

  const retryUpload = (item) => {
    item.status = 'pending'
    item.error = ''
    item.progress = 0
    processQueue()
  }

  const pauseUpload = (item) => {
    item.status = 'paused'
    saveUploadSessions()
    message.info(`${item.name} 已暂停，可点击继续恢复上传`)
  }

  const resumeUpload = (item) => {
    if (!item.file) {
      item.status = 'needFile'
      message.warning('请先选择文件')
      return
    }
    item.status = 'pending'
    processQueue()
  }

  const selectFileForItem = (item) => {
    const input = document.createElement('input')
    input.type = 'file'
    input.onchange = (e) => {
      const file = e.target.files[0]
      if (file) {
        item.file = file
        item.name = file.name
        item.size = file.size
        item.status = 'pending'
        processQueue()
      }
    }
    input.click()
  }

  const processQueue = async () => {
    const nextItem = uploadQueue.value.find(item => item.status === 'pending')
    if (!nextItem) {
      if (uploading.value) {
        uploading.value = false
        const hasActiveItems = uploadQueue.value.some(item =>
          item.status === 'uploading' || item.status === 'paused'
        )
        if (hasActiveItems) {
          return
        }
        // 取消导致的队列结束不算「上传成功」，静默收尾（旧流程取消后同样不会触发）
        if (cancelledInBatch) {
          cancelledInBatch = false
          return
        }
        emit('upload-success')
        clearUploadSessions()
      }
      return
    }

    uploading.value = true
    // 有新的条目转入上传态，说明取消后批量仍在推进，重置取消标记
    cancelledInBatch = false
    nextItem.status = 'uploading'
    nextItem.progress = 0
    nextItem.error = ''
    // 取消：为该条目挂 AbortController，取消时 abort 在途分片请求；markRaw 避免被响应式代理。
    // 若上一轮仍在收尾（暂停后立即「继续」），先中断上一轮，避免两轮同时上传产生重复分片
    if (nextItem.abortController) {
      nextItem.abortController.abort()
    }
    nextItem.abortController = markRaw(new AbortController())
    // 本轮持有的控制器引用：暂停后立即「继续」会被新一轮替换，收尾时只清理属于自己的那个
    const runAbortController = nextItem.abortController
    scrollToQueueItem(nextItem.id)

    try {
      const result = await uploadSingleFile(nextItem, runAbortController)
      // 已被新一轮接管（暂停后立即继续）：本轮让位，由新一轮负责推进该条目
      if (result === 'stale') {
        return
      }
      if (result === 'paused') {
        // 暂停：只清理自己的控制器（若已被新一轮替换则保留新的）
        if (nextItem.abortController === runAbortController) {
          nextItem.abortController = null
        }
        return
      }
      // 取消：条目已被 removeFromQueue 出队（或即将出队），不标记失败、不报错，直接处理下一个
      if (result === 'cancelled' || nextItem.status === 'cancelled') {
        if (nextItem.abortController === runAbortController) {
          nextItem.abortController = null
        }
        if (uploadQueue.value.includes(nextItem)) {
          // 兜底：若取消分支未出队（例如外部直接置状态），此处补删
          const idx = uploadQueue.value.indexOf(nextItem)
          uploadQueue.value.splice(idx, 1)
          delete queueItemRefs[nextItem.id]
          emit('upload-change', uploadQueue.value.length)
        }
        processQueue()
        return
      }
      nextItem.status = 'completed'
      nextItem.progress = 100
      nextItem.abortController = null
      removeUploadSession(nextItem.uploadId)
      // 记录服务器端校验值定位信息：文件已落盘，校验值由服务器计算
      const storageType = getStorageType()
      nextItem.checksumStorageType = storageType
      if (storageType === 'public') {
        const dir = nextItem.uploadDir && nextItem.uploadDir !== '/' ? nextItem.uploadDir.replace(/^\/+/, '') : ''
        nextItem.checksumRootName = nextItem.rootName || ''
        nextItem.checksumPath = dir ? '/' + dir + '/' + nextItem.name : '/' + nextItem.name
      } else {
        nextItem.checksumCode = result?.code || ''
      }
      // 文件已落盘，前端不再需要 File/Blob 引用（大文件长期持有会导致内存暴涨）
      nextItem.file = null
      if (nextItem.previewUrl) {
        URL.revokeObjectURL(nextItem.previewUrl)
        nextItem.previewUrl = ''
      }
      trimCompletedItems()
    } catch (e) {
      // 本轮已被新一轮接管（暂停后立即继续）：不把旧轮的异常记到条目上
      const takenOver = nextItem.abortController && nextItem.abortController !== runAbortController
      if (takenOver) {
        return
      }
      nextItem.abortController = null
      // 暂停期间出现的异常不记为失败：保留 paused 状态，等待用户「继续」再重试
      if (nextItem.status === 'paused') {
        return
      }
      // 取消导致的异常（axios 中止）不视为失败，直接静默结束
      if (nextItem.status === 'cancelled' || e?.code === 'ERR_CANCELED' || e?.name === 'CanceledError') {
        if (uploadQueue.value.includes(nextItem)) {
          const idx = uploadQueue.value.indexOf(nextItem)
          uploadQueue.value.splice(idx, 1)
          delete queueItemRefs[nextItem.id]
          emit('upload-change', uploadQueue.value.length)
        }
        processQueue()
        return
      }
      nextItem.status = 'failed'
      nextItem.error = formatErrorMessage(e, '上传失败')
      // 保留原始异常到控制台：formatErrorMessage 会把英文技术异常收敛成泛化文案，
      // 无控制台输出时无法判断真实失败原因（后端此时通常收不到任何请求）
      console.error('上传失败:', { name: nextItem.name, uploadId: nextItem.uploadId, error: e })
      emit('upload-error', e)
      saveUploadSessions()
    }

    processQueue()
  }

  const startUpload = () => {
    if (uploadQueue.value.length === 0) return
    emit('upload-start')
    processQueue()
  }

  const pendingCount = computed(() =>
    uploadQueue.value.filter(item => item.status === 'pending').length
  )

  const hasActiveUploads = computed(() =>
    uploadQueue.value.some(item => item.status === 'uploading')
  )

  const uploadSingleFile = async (queueItem, runAbortController = queueItem.abortController) => {
    const { file, name, size, uploadId: savedUploadId } = queueItem
    // 本地文件引用丢失（如恢复会话后未重新选择文件）时提前报错，
    // 避免后续 file.slice 抛英文 TypeError 被格式化成泛化的「上传失败」
    if (!file) {
      throw new Error('本地文件已不可用，请重新选择文件后再上传')
    }
    // 未创建会话的条目使用当前表单中的上传目录（用户可能在入队后修改了路径框）；
    // 已创建会话的条目沿用创建会话时的路径，避免续传落到其它目录
    const itemRootName = savedUploadId ? queueItem.rootName : form.rootName
    const itemUploadDir = savedUploadId ? queueItem.uploadDir : form.uploadDir
    if (!savedUploadId) {
      queueItem.rootName = itemRootName
      queueItem.uploadDir = itemUploadDir
      queueItem.uploadDirPath = itemUploadDir
    }
    const createSessionUrl = getApiUrl('createSession')
    const isPrivate = createSessionUrl?.includes('/private/')

    if (savedUploadId) {
      queueItem.uploadId = savedUploadId
    }

    // Step 1: Create upload session（或跳过如果已存在）
    const uploadId = savedUploadId || await (async () => {
      const createSessionBody = isPrivate
        ? { filename: name, file_size: size, path: itemUploadDir || '' }
        : needsRootSelection.value
          ? { filename: name, file_size: size, path: `/${itemRootName || '_apps'}${itemUploadDir && itemUploadDir !== '/' ? '/' + itemUploadDir.replace(/^\/+/, '') : ''}`, target_type: 'local' }
          : { filename: name, file_size: size, path: itemUploadDir || '', delete_on_download: props.deleteOnDownload, extend_on_download: props.extendOnDownload, ...(Number(form.expireDays) > 0 ? { expire_days: Number(form.expireDays) } : {}) }

      const response = await request.post(createSessionUrl, createSessionBody, {
        baseURL: '',
        skipSuccessToast: true,
        headers: { 'Content-Type': 'application/json' }
      })

      if (!response.success) {
        throw new Error(response.message || '创建上传会话失败')
      }

      const {
        upload_id: newUploadId,
        total_chunks: totalChunks,
        chunk_size: chunkSize,
        overwrite_required: overwriteRequired
      } = response.data
      if (!chunkSize) {
        throw new Error('服务器未返回分片大小配置')
      }

      if (overwriteRequired) {
        let confirmed = false
        await new Promise((resolve, reject) => {
          dialog.warning({
            title: '文件已存在',
            content: `文件 "${name}" 已存在，是否覆盖？`,
            positiveText: '覆盖',
            negativeText: '取消',
            onPositiveClick: () => {
              if (confirmed) return
              confirmed = true
              resolve()
            },
            onNegativeClick: () => {
              if (confirmed) return
              confirmed = true
              const cancelUrl = getApiUrl('cancel', newUploadId)
              request.delete(cancelUrl, { baseURL: '' }).catch(() => {})
              reject(new Error('用户取消了上传'))
            },
            onMaskClick: () => {
              if (confirmed) return
              confirmed = true
              const cancelUrl = getApiUrl('cancel', newUploadId)
              request.delete(cancelUrl, { baseURL: '' }).catch(() => {})
              reject(new Error('用户取消了上传'))
            }
          })
        })
      }

      queueItem.uploadId = newUploadId
      queueItem.totalChunks = totalChunks
      queueItem.chunkSize = chunkSize
      saveUploadSessions()

      return newUploadId
    })()

    // 恢复的会话需从服务端获取 chunkSize
    if (!queueItem.chunkSize) {
      const getSessionUrl = getApiUrl('getSession', uploadId)
      const sessionStatusData = await request.get(getSessionUrl, { baseURL: '' })
      if (!sessionStatusData.success) {
        throw new Error(sessionStatusData.message || '获取上传状态失败')
      }
      const session = sessionStatusData.data.session
      if (!session.chunk_size) {
        throw new Error('服务器未返回分片大小配置')
      }
      queueItem.chunkSize = session.chunk_size
      queueItem.totalChunks = session.total_chunks
    }

    const CHUNK_SIZE = queueItem.chunkSize
    const { totalChunks } = queueItem

    // 进度追踪
    const uploadData = []
    let lastUploadTime = Date.now()
    let lastUploadedBytes = 0
    const uploadStartTime = Date.now()
    // 最近一次写入响应式进度字段的时间（节流用）
    let lastProgressWrite = 0
    // 进度写入节流：距上次写入不足 PROGRESS_THROTTLE_MS 时只累加本地字节数，不写响应式字段；
    // 100% / 暂停 / 失败 / 完成 / 续传初始值等关键节点通过 force=true 绕过节流
    const updateProgress = (uploadedBytes, { force = false } = {}) => {
      const currentTime = Date.now()
      if (!force && currentTime - lastProgressWrite < PROGRESS_THROTTLE_MS) {
        return
      }
      lastProgressWrite = currentTime

      uploadData.push({ time: currentTime, size: uploadedBytes })
      const fiveSecondsAgo = currentTime - 5000
      while (uploadData.length > 0 && uploadData[0].time < fiveSecondsAgo) {
        uploadData.shift()
      }

      let uploadSpeed = 0
      if (uploadData.length >= 2) {
        const first = uploadData[0]
        const last = uploadData[uploadData.length - 1]
        uploadSpeed = (last.size - first.size) / ((last.time - first.time) / 1000)
      } else {
        const elapsed = currentTime - lastUploadTime
        if (elapsed > 0) {
          uploadSpeed = (uploadedBytes - lastUploadedBytes) / (elapsed / 1000)
        }
      }

      lastUploadTime = currentTime
      lastUploadedBytes = uploadedBytes

      const percentage = ((uploadedBytes / size) * 100).toFixed(1)
      const uploadedSize = NumberUtils.formatFileSize(uploadedBytes)
      const totalSize = NumberUtils.formatFileSize(size)
      const speedStr = NumberUtils.formatFileSize(uploadSpeed) + '/s'

      const elapsedSeconds = (currentTime - uploadStartTime) / 1000
      let elapsedStr = ''
      if (elapsedSeconds > 3600) {
        elapsedStr = (elapsedSeconds / 3600).toFixed(1) + ' 时'
      } else if (elapsedSeconds > 60) {
        elapsedStr = (elapsedSeconds / 60).toFixed(1) + ' 分'
      } else {
        elapsedStr = elapsedSeconds.toFixed(1) + ' 秒'
      }

      let remainingStr = '-'
      if (uploadSpeed > 0 && uploadedBytes < size) {
        const remainingBytes = size - uploadedBytes
        const remainingTime = remainingBytes / uploadSpeed
        if (remainingTime > 3600) {
          remainingStr = (remainingTime / 3600).toFixed(1) + ' 时'
        } else if (remainingTime > 60) {
          remainingStr = (remainingTime / 60).toFixed(1) + ' 分'
        } else {
          remainingStr = remainingTime.toFixed(1) + ' 秒'
        }
      }

      queueItem.progress = Math.round(uploadedBytes / size * 100)
      queueItem.speed = speedStr
      queueItem.remaining = remainingStr
      queueItem.elapsed = elapsedStr
      queueItem.displayText = `${uploadedSize}/${totalSize} (${percentage}%) ${speedStr} | 已耗时 ${elapsedStr} | 剩余 ${remainingStr}`
    }

    // Step 2: 获取已上传分片并续传
    let uploadedIndexes = new Set()
    let uploadedBytes = 0

    const getSessionUrl = getApiUrl('getSession', uploadId)
    const sessionStatusData = await request.get(getSessionUrl, { baseURL: '' })

    if (sessionStatusData.success && sessionStatusData.data?.session) {
      const session = sessionStatusData.data.session
      const serverChunkSize = session.chunk_size
      if (!serverChunkSize) {
        throw new Error('服务器未返回分片大小配置')
      }
      if (serverChunkSize !== CHUNK_SIZE) {
        throw new Error('分片大小不匹配：服务器配置已更改，请重新开始上传')
      }
      if (session.uploaded_indexes) {
        session.uploaded_indexes.forEach(i => uploadedIndexes.add(i))
        uploadedBytes = uploadedIndexes.size * CHUNK_SIZE
        if (uploadedBytes > size) uploadedBytes = size
        // 续传初始值属于关键节点，强制写入（绕过节流）
        updateProgress(uploadedBytes, { force: true })
      }
    } else if (!sessionStatusData.success) {
      removeUploadSession(queueItem.uploadId)
      delete queueItem.uploadId
      throw new Error(sessionStatusData.message || '上传会话已失效，请重新开始上传')
    }

    // 续传：已完成分片计入进度基数（不要用 (index+1)*CHUNK_SIZE 直接赋值，并发下会乱序回退）
    let completedChunks = uploadedIndexes.size

    const uploadChunk = async (index) => {
      const start = index * CHUNK_SIZE
      const end = Math.min(start + CHUNK_SIZE, size)
      const chunk = file.slice(start, end)

      // 读盘 + 哈希与网络上传由并发池自然重叠：多个 runner 同时处于不同阶段
      let chunkBuffer
      try {
        chunkBuffer = await chunk.arrayBuffer()
      } catch (readError) {
        // 文件被移动/删除、来源为网络盘或移动介质时，浏览器只抛英文异常，
        // 这里转成可操作提示并保留原始错误，避免只显示泛化的「上传失败」
        console.error('读取本地文件分片失败:', { index, name: queueItem.name, error: readError })
        throw new Error('读取本地文件失败：文件可能已被移动或删除，请重新选择文件')
      }
      let checksum
      try {
        checksum = await calculateXXH3(chunkBuffer)
      } catch (hashError) {
        console.error('计算分片校验值失败:', { index, name: queueItem.name, error: hashError })
        throw new Error('计算文件校验值失败，请刷新页面后重试')
      }

      // 哈希期间可能已被取消/暂停/接管，发请求前再确认一次状态
      if (queueItem.status === 'cancelled') return 'cancelled'
      if (queueItem.status === 'paused') return 'paused'
      if (queueItem.abortController !== runAbortController) return 'stale'

      const formData = new FormData()
      formData.append('upload_id', String(uploadId))
      formData.append('chunk_index', String(index))
      formData.append('chunk', chunk)
      formData.append('checksum', checksum)

      // 传入本轮 AbortController 的 signal，取消时可中断在途分片请求（axios 支持 signal）；
      // 主动取消会以网络错误形式 reject，用 skipGlobalError 抑制误报「网络连接失败」
      const data = await request.post(getApiUrl('uploadChunk'), formData, {
        baseURL: '',
        skipSuccessToast: true,
        skipGlobalError: true,
        // 分片 10MB 在慢网下可能远超全局 30s，改用无限超时并由本轮 AbortController 取消
        timeout: CHUNK_UPLOAD_TIMEOUT,
        signal: runAbortController?.signal
      })
      if (!data.success) {
        throw new Error(data.message || `分片 ${index} 上传失败`)
      }

      // 响应返回期间可能已被新一轮接管：不再写入进度，避免旧池把新池的进度写回退
      if (queueItem.abortController !== runAbortController) return 'stale'

      uploadedIndexes.add(index)
      completedChunks++
      uploadedBytes = Math.min(completedChunks * CHUNK_SIZE, size)
      updateProgress(uploadedBytes)
    }

    // 固定并发分片池：共享游标 + N 个 runner，任一分片失败/取消/暂停即中断整个池
    let cursor = 0
    let failure = null
    let poolState = null // 'paused' | 'cancelled' | 'stale' | null
    const runners = Array.from({ length: CHUNK_CONCURRENCY }, async () => {
      while (true) {
        if (failure) return
        if (queueItem.status === 'cancelled') { poolState = 'cancelled'; return }
        if (queueItem.status === 'paused') { poolState = 'paused'; return }
        if (queueItem.abortController !== runAbortController) { poolState = 'stale'; return }
        if (cursor >= totalChunks) return
        const index = cursor++
        if (uploadedIndexes.has(index)) continue
        try {
          const chunkResult = await uploadChunk(index)
          if (chunkResult === 'cancelled') { poolState = 'cancelled'; return }
          if (chunkResult === 'paused') { poolState = 'paused'; return }
          if (chunkResult === 'stale') { poolState = 'stale'; return }
        } catch (e) {
          // 先看条目状态：暂停/取消优先（避免把 abort 的 ERR_CANCELED 误判为「取消」）
          if (queueItem.status === 'cancelled') { poolState = 'cancelled'; return }
          if (queueItem.status === 'paused') { poolState = 'paused'; return }
          if (e?.code === 'ERR_CANCELED' || e?.name === 'CanceledError') { poolState = 'cancelled'; return }
          if (!failure) failure = e
          return
        }
      }
    })

    await Promise.all(runners)

    // 已被新一轮接管：旧池不再写进度/会话，静默退出
    if (poolState === 'stale' || queueItem.abortController !== runAbortController) {
      return 'stale'
    }

    if (failure) {
      // 失败属关键节点：强制写入当前进度，避免因节流停留在旧值
      updateProgress(uploadedBytes, { force: true })
      throw failure
    }
    if (poolState === 'cancelled' || queueItem.status === 'cancelled') {
      return 'cancelled'
    }
    if (poolState === 'paused' || queueItem.status === 'paused') {
      // 暂停：强制写入当前进度后再持久化会话
      updateProgress(uploadedBytes, { force: true })
      saveUploadSessions()
      return 'paused'
    }

    // 分片全部完成：强制写入 100%，保证 UI 与后续完成态一致
    updateProgress(size, { force: true })

    // 取消可能发生在最后一片之后：不再提交 finalize
    if (queueItem.status === 'cancelled') {
      return 'cancelled'
    }

    // Step 3: Finalize
    const finalizeUrl = getApiUrl('finalize')
    const finalizeData = await request.post(finalizeUrl, { upload_id: uploadId }, {
      baseURL: '',
      skipSuccessToast: true,
      // finalize 需等待后端合并所有分片，超大文件耗时远超全局 30s
      timeout: FINALIZE_TIMEOUT,
      headers: { 'Content-Type': 'application/json' }
    })
    if (!finalizeData.success) {
      throw new Error(finalizeData.message || '完成上传失败')
    }

    // finalize 期间被取消：不再提交备注与依赖
    if (queueItem.status === 'cancelled') {
      return 'cancelled'
    }

    // 上传成功后提交备注和依赖
    await submitNotesAndDeps(queueItem, name, itemRootName, itemUploadDir, finalizeData.data)

    return finalizeData.data
  }

  // 上传成功后提交备注和依赖
  const submitNotesAndDeps = async (queueItem, fileName, rootName, uploadDir, finalizeResult) => {
    if (!queueItem.notes && !queueItem.depFileRecordId) return

    try {
      await new Promise(r => setTimeout(r, 2000))

      // 临时文件：上传结果里直接带访问码，备注按访问码写入（临时文件不支持依赖）
      const updateNotes = props.uploadApi?.updateNotes
      if (typeof updateNotes === 'function') {
        if (queueItem.notes && finalizeResult?.code) {
          await updateNotes(finalizeResult.code, queueItem.notes)
        }
        return
      }

      const dir = uploadDir && uploadDir !== '/' ? uploadDir.replace(/^\/+/, '') : ''
      const filePath = dir ? '/' + dir + '/' + fileName : '/' + fileName

      let res = await FileRecordApi.findRecord(fileName, rootName, filePath)
      let record
      if (!res.success || !res.data.record) {
        await new Promise(r => setTimeout(r, 3000))
        const retry = await FileRecordApi.findRecord(fileName, rootName, filePath)
        if (!retry.success || !retry.data.record) {
          console.warn('未找到文件记录，无法设置备注/依赖:', fileName)
          return
        }
        record = retry.data.record
      } else {
        record = res.data.record
      }
      if (queueItem.notes) {
        await FileRecordApi.updateNotes(record.id, queueItem.notes)
      }
      if (queueItem.depFileRecordId) {
        await DependencyApi.createPublic(record.id, queueItem.depFileRecordId, queueItem.depRelation, queueItem.depDescription)
      }
    } catch (e) {
      console.warn('提交备注/依赖失败:', e)
    }
  }

  return {
    uploadQueue,
    uploading,
    queueItemRefs,
    pendingCount,
    hasActiveUploads,
    formatFileSize,
    scrollToQueueItem,
    addFileToQueue,
    removeFromQueue,
    retryUpload,
    pauseUpload,
    resumeUpload,
    selectFileForItem,
    processQueue,
    startUpload,
    restoreUploadSessions,
    saveUploadSessions,
    clearUploadSessions,
    computeChecksum
  }
}