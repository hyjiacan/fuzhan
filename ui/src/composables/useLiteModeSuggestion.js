import { ElMessageBox } from 'element-plus/es/components/message-box/index'
import { safeStorage } from '@/utils/storage'
import { fallbackToLite } from '@/utils/compat'

// 简洁模式（/lite）卡顿提醒。
// 检测主线程长时间阻塞（页面卡顿）后，询问用户是否切换到简洁模式；
// 用户的选择存储到 localStorage，避免反复打扰。"yes"/"no" 即不再提醒。
const STORAGE_KEY = 'lite_mode_choice'
const JANK_THRESHOLD_MS = 5000 // 主线程阻塞超过该时长视为一次卡顿
const HEARTBEAT_MS = 500
const PROMPT_TITLE = '页面响应缓慢'
const PROMPT_TEXT = '检测到当前页面较为卡顿，可能是因为文件较多或设备性能较低。是否切换到简洁模式（服务器渲染的精简列表，更适合老旧或低性能设备）？'

// 模块级标记：避免重复安装观测（多处以 useLiteModeSuggestion 调用时仍只观测一次）
let installed = false

export function useLiteModeSuggestion() {
  // 观测资源句柄：统一由 dispose 清理，避免长期常驻
  let observer = null
  let heartbeatTimer = null
  let startTimer = null

  // 停止观测并释放资源（可安全重复调用）
  const dispose = () => {
    if (observer) {
      observer.disconnect()
      observer = null
    }
    if (heartbeatTimer) {
      clearInterval(heartbeatTimer)
      heartbeatTimer = null
    }
    if (startTimer) {
      clearTimeout(startTimer)
      startTimer = null
    }
    installed = false
  }

  const start = (delayMs = 10000) => {
    if (installed) return
    installed = true

    startTimer = setTimeout(() => {
      startTimer = null
      // 用户已明确选择过，不再干预
      const choice = safeStorage.get(STORAGE_KEY)
      if (choice === 'yes' || choice === 'no') {
        dispose()
        return
      }

      let prompted = false
      const maybePrompt = () => {
        if (prompted) return
        if (safeStorage.get(STORAGE_KEY) === 'yes' || safeStorage.get(STORAGE_KEY) === 'no') return
        prompted = true // 每会话仅询问一次，避免重复打扰
        ElMessageBox.confirm(PROMPT_TEXT, PROMPT_TITLE, {
          confirmButtonText: '切换到简洁模式',
          cancelButtonText: '暂不',
          type: 'warning',
          closeOnClickModal: false,
          closeOnPressEscape: false
        }).then(() => {
          safeStorage.set(STORAGE_KEY, 'yes')
          // 跳转前先停止观测，避免跳转动画/等待期间继续消耗
          dispose()
          // 与兼容兜底共用同一出口（reason=jank），带原因便于归因
          fallbackToLite('jank')
        }).catch(() => {
          safeStorage.set(STORAGE_KEY, 'no')
          // 用户选择「暂不」后不再观测：原实现仅置 prompted 仍继续观测，白白消耗
          dispose()
        })
      }

      // 优先使用 Long Task API 观测长任务；不可用时退回心跳测量
      if (typeof PerformanceObserver !== 'undefined' &&
          Array.isArray(PerformanceObserver.supportedEntryTypes) &&
          PerformanceObserver.supportedEntryTypes.indexOf('longtask') !== -1) {
        try {
          observer = new PerformanceObserver(() => maybePrompt())
          observer.observe({ entryTypes: ['longtask'], buffered: false })
        } catch (e) {
          observer = null
        }
      }
      if (!observer) {
        let last = performance.now()
        heartbeatTimer = setInterval(() => {
          const now = performance.now()
          const delay = now - last - HEARTBEAT_MS
          last = now
          if (delay > JANK_THRESHOLD_MS) maybePrompt()
        }, HEARTBEAT_MS)
      }
    }, delayMs)
  }

  // 允许用户/设置页重置选择（例如某个页面正常后续需要再提醒）
  const clearChoice = () => safeStorage.remove(STORAGE_KEY)

  return { start, clearChoice, dispose }
}
