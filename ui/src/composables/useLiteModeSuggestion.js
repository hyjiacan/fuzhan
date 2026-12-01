import { h } from 'vue'
import { ElMessageBox } from 'element-plus/es/components/message-box/index'
import { safeStorage } from '@/utils/storage'
import { fallbackToLite, readAutoJumpPref, writeAutoJumpPref } from '@/utils/compat'
import { reportLiteFallback } from '@/utils/telemetry'

// 简洁模式（/lite）卡顿提醒。
//
// 判定口径（"卡顿"= 主线程被长任务长时间占用，导致交互无响应）：
// 1) 优先使用 Long Task API：只统计单次 ≥ MIN_TASK_MS 的长任务，
//    在 WINDOW_MS 滑动窗口内按「单次严重」或「多次累计」两条规则判定；
// 2) 浏览器不支持 longtask（如旧版 Safari）时退回 500ms 心跳测量，
//    只在页面可见时统计，避免后台标签页定时器节流造成的假卡顿。
// 用户的选择存 localStorage：'yes'/'no' 表示已明确表态，不再打扰。

const CHOICE_KEY = 'lite_mode_choice' // 卡顿提示的用户选择：yes=已切换过 / no=不再提示
const PROMPT_TITLE = '页面响应缓慢'

// —— 判定阈值 ——
const WINDOW_MS = 15000 // 滑动观测窗口
const MIN_TASK_MS = 200 // 计入统计的单次长任务下限（Long Task API 本身以 50ms 为门槛，太宽松会误报）
const SEVERE_TASK_MS = 2000 // 单次阻塞达到该值：高置信
const CUMULATIVE_MS = 1500 // 窗口内累计阻塞达到该值…
const CUMULATIVE_COUNT = 3 // …且不少于该次数：中置信
const HEARTBEAT_MS = 500
const STALL_MS = 5000 // 心跳兜底：页面可见时主线程停滞 5s 以上

// 模块级标记：避免重复安装观测（多处以 useLiteModeSuggestion 调用时仍只观测一次）
let installed = false

export function useLiteModeSuggestion() {
  // 观测资源句柄：统一由 dispose 清理，避免长期常驻
  let observer = null
  let heartbeatTimer = null
  let startTimer = null
  // 长任务样本：{ t: 开始时间, d: 持续时间 }
  let samples = []
  // 本次会话是否已做出决策（提示过或已跳转）
  let decided = false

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
    document.removeEventListener('visibilitychange', onVisibilityChange)
    installed = false
  }

  // 后台标签页的定时器会被节流，切回前台必须先重置心跳基准（仅观测期间注册）
  let resetHeartbeat = () => {}
  const onVisibilityChange = () => resetHeartbeat()

  // 按滑动窗口汇总样本，返回 null 表示证据不足
  const evaluate = () => {
    const now = performance.now()
    while (samples.length && now - samples[0].t > WINDOW_MS) samples.shift()
    if (!samples.length) return null
    let max = 0
    let total = 0
    for (const s of samples) {
      if (s.d > max) max = s.d
      total += s.d
    }
    if (max >= SEVERE_TASK_MS) {
      return { confidence: '高', count: samples.length, max, total, severe: true }
    }
    if (samples.length >= CUMULATIVE_COUNT && total >= CUMULATIVE_MS) {
      return { confidence: '中', count: samples.length, max, total, severe: false }
    }
    return null
  }

  // 判定依据说明：把"为什么觉得卡"讲清楚，避免用户只看到一句笼统的"页面卡顿"
  const describe = (v) => {
    const win = Math.round(WINDOW_MS / 1000)
    const sec = (ms) => (ms / 1000).toFixed(1)
    return (
      '判定依据：最近 ' + win + ' 秒内检测到 ' + v.count + ' 次主线程阻塞，最长 ' +
      Math.round(v.max) + ' 毫秒、累计 ' + Math.round(v.total) + ' 毫秒（约 ' + sec(v.total) +
      ' 秒），置信度' + v.confidence + (v.severe ? '（单次阻塞已超过 ' + sec(SEVERE_TASK_MS) + ' 秒）' : '')
    )
  }

  // 提示用户切换；用户此前已勾选「下次自动跳转」时直接跳转
  const maybePrompt = (verdict) => {
    if (decided) return
    if (safeStorage.get(CHOICE_KEY) === 'yes' || safeStorage.get(CHOICE_KEY) === 'no') return
    // 后台标签页不做判定：此时用户并未感知卡顿
    if (typeof document !== 'undefined' && document.visibilityState === 'hidden') return
    decided = true

    // 埋点：卡顿判定的证据随事件一起上报，供后续核对「是否误报」
    const evidence = {
      reason: 'jank',
      confidence: verdict.confidence === '高' ? 'high' : 'medium',
      blockCount: verdict.count,
      blockMaxMs: Math.round(verdict.max),
      blockTotalMs: Math.round(verdict.total),
      detail: describe(verdict),
      pref: readAutoJumpPref()
    }

    if (readAutoJumpPref() === 'yes') {
      // 已授权自动跳转：直接跳转，不再弹窗（跳过守卫提示层，避免二次提示）
      reportLiteFallback('auto_jump', { ...evidence, autoJump: true })
      dispose()
      fallbackToLite('jank', { direct: true })
      return
    }

    let autoNext = false
    // 提示展示即上报（接受率/否决率的分母）
    reportLiteFallback('prompt_shown', { ...evidence, autoJump: false })
    const content = h('div', [
      h(
        'p',
        { style: 'margin:0 0 8px' },
        '可能原因：当前目录文件数量过多、预览/缩略图解码较重，或设备性能不足。简洁模式的列表由服务器直接渲染，交互开销更低。'
      ),
      h('p', { style: 'margin:0 0 12px;color:#909399;font-size:12px;line-height:1.6' }, describe(verdict)),
      h('label', { style: 'display:flex;align-items:center;gap:6px;font-size:13px;cursor:pointer' }, [
        h('input', {
          type: 'checkbox',
          checked: autoNext,
          onChange: (e) => {
            // 仅在确认切换时才写入偏好：选择「暂不」不应该顺手改掉全局设置
            autoNext = !!e.target.checked
          }
        }),
        h('span', null, '下次出现同类问题时自动切换，不再询问')
      ])
    ])

    ElMessageBox.confirm(content, PROMPT_TITLE, {
      confirmButtonText: '切换到简洁模式',
      cancelButtonText: '暂不',
      type: 'warning',
      closeOnClickModal: false,
      closeOnPressEscape: false
    })
      .then(() => {
        reportLiteFallback('switch_confirmed', { ...evidence, autoJump: false })
        if (autoNext) {
          writeAutoJumpPref('yes')
          reportLiteFallback('pref_changed', { ...evidence, autoJump: false, pref: 'yes' })
        }
        safeStorage.set(CHOICE_KEY, 'yes')
        // 跳转前先停止观测，避免跳转动画/等待期间继续消耗
        dispose()
        // 同一出口（reason=jank），direct 跳过守卫提示层：用户已在上一步确认
        fallbackToLite('jank', { direct: true })
      })
      .catch(() => {
        reportLiteFallback('dismissed', { ...evidence, autoJump: false })
        safeStorage.set(CHOICE_KEY, 'no')
        // 用户选择「暂不」后不再观测：原实现仅置 prompted 仍继续观测，白白消耗
        dispose()
      })
  }

  const start = (delayMs = 10000) => {
    if (installed) return
    installed = true
    document.addEventListener('visibilitychange', onVisibilityChange)

    startTimer = setTimeout(() => {
      startTimer = null
      // 用户已明确选择过，不再干预
      const choice = safeStorage.get(CHOICE_KEY)
      if (choice === 'yes' || choice === 'no') {
        dispose()
        return
      }

      // 优先使用 Long Task API 观测长任务；不可用时退回心跳测量
      if (typeof PerformanceObserver !== 'undefined' &&
          Array.isArray(PerformanceObserver.supportedEntryTypes) &&
          PerformanceObserver.supportedEntryTypes.indexOf('longtask') !== -1) {
        try {
          observer = new PerformanceObserver((list) => {
            for (const entry of list.getEntries()) {
              if (entry.duration < MIN_TASK_MS) continue
              samples.push({ t: entry.startTime, d: entry.duration })
            }
            const verdict = evaluate()
            if (verdict) maybePrompt(verdict)
          })
          observer.observe({ entryTypes: ['longtask'], buffered: false })
        } catch (e) {
          observer = null
        }
      }
      if (!observer) {
        let last = performance.now()
        resetHeartbeat = () => {
          last = performance.now()
        }
        heartbeatTimer = setInterval(() => {
          if (document.visibilityState === 'hidden') {
            last = performance.now()
            return
          }
          const now = performance.now()
          const stall = now - last - HEARTBEAT_MS
          last = now
          if (stall < STALL_MS) return
          maybePrompt({
            confidence: '中',
            count: 1,
            max: stall,
            total: stall,
            severe: stall >= SEVERE_TASK_MS
          })
        }, HEARTBEAT_MS)
      }
    }, delayMs)
  }

  // 允许用户/设置页重置选择（例如某个页面正常后续需要再提醒）
  const clearChoice = () => safeStorage.remove(CHOICE_KEY)

  return { start, clearChoice, dispose }
}
