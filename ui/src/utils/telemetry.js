// 客户端降级/卡顿埋点：把「为什么降级、判定依据、用户怎么选」上报后端，
// 用于量化提示触发频次与卡顿判定的误报水平。
// 一律「尽力而为」：任何异常都静默忽略，绝不阻塞或打断用户操作。

const ENDPOINT = '/api/v1/web/telemetry/lite-fallback'
const REFERRER_ENDPOINT = '/api/v1/web/telemetry/referrer'
const SESSION_KEY = 'lite_fallback_session'
// 本次页面生命周期内已上报的键：避免同一事件重复发送（后端也有唯一索引去重）
const sent = new Set()

// 会话标识：sessionStorage 维度，刷新页面仍是同一会话，关掉标签页后重新计数
function sessionId() {
  try {
    let id = sessionStorage.getItem(SESSION_KEY)
    if (!id) {
      id = typeof crypto !== 'undefined' && crypto.randomUUID
        ? crypto.randomUUID()
        : String(Date.now()) + Math.random().toString(16).slice(2, 10)
      sessionStorage.setItem(SESSION_KEY, id)
    }
    return id
  } catch (e) {
    return ''
  }
}

/**
 * 上报一次降级/卡顿事件。
 * @param {string} event 事件类型：prompt_shown / auto_jump / switch_confirmed / dismissed
 * @param {object} [payload] 附加信息
 * @param {string} [payload.reason] 降级原因 code
 * @param {'high'|'medium'|''} [payload.confidence] 卡顿判定置信度
 * @param {number} [payload.blockCount] 窗口内阻塞次数
 * @param {number} [payload.blockMaxMs] 单次最长阻塞（毫秒）
 * @param {number} [payload.blockTotalMs] 累计阻塞（毫秒）
 * @param {string} [payload.detail] 具体判定依据
 * @param {boolean} [payload.autoJump] 当时是否处于自动跳转状态
 * @param {string} [payload.pref] 当时的自动跳转偏好 yes/no/空
 */
export function reportLiteFallback(event, payload = {}) {
  if (typeof window === 'undefined' || !event) return
  const pref = payload.pref || ''
  const key = event + '|' + (payload.reason || '') + '|' + pref
  if (sent.has(key)) return
  sent.add(key)

  let body
  try {
    body = JSON.stringify({
      session_id: sessionId(),
      reason: payload.reason || '',
      event,
      confidence: payload.confidence || '',
      block_count: payload.blockCount || 0,
      block_max_ms: payload.blockMaxMs || 0,
      block_total_ms: payload.blockTotalMs || 0,
      detail: String(payload.detail || '').slice(0, 400),
      auto_jump: !!payload.autoJump,
      pref
    })
  } catch (e) {
    return
  }

  // 优先 fetch + keepalive：跳转/关闭页面时也能把请求发出去
  try {
    if (typeof fetch === 'function') {
      fetch(ENDPOINT, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body,
        keepalive: true,
        credentials: 'same-origin'
      }).catch(() => {})
      return
    }
  } catch (e) {
    /* 继续走 XHR 兜底 */
  }
  try {
    const xhr = new XMLHttpRequest()
    xhr.open('POST', ENDPOINT, true)
    xhr.setRequestHeader('Content-Type', 'application/json')
    xhr.send(body)
  } catch (e) {
    /* 埋点失败不影响功能 */
  }
}

// 引流通路上报是否已尝试：外部来源只可能出现在首次加载，SPA 内路由跳转不会改变
// document.referrer，因此整个页面生命周期只上报一次。
let referrerReported = false

// 落地路径：hash 路由下取 hash 内的站内路径（/#/files → /files），否则取 pathname
function landingPath() {
  try {
    const hash = window.location.hash || ''
    if (hash.charAt(1) === '/') return hash.slice(1)
    return window.location.pathname || '/'
  } catch (e) {
    return ''
  }
}

/**
 * 上报一次外部引流来源（引用页分析）。
 * 仅当 document.referrer 非空时上报；站内跳转与同源引用由后端比对 Host 后丢弃，
 * 这里再做一次同源预判，避免无意义的请求。
 */
export function reportReferrer() {
  if (typeof window === 'undefined' || typeof document === 'undefined') return
  if (referrerReported) return
  referrerReported = true

  const ref = document.referrer || ''
  if (!ref) return
  try {
    const refUrl = new URL(ref)
    // 同源引用不算外部引流
    if (refUrl.host === window.location.host) return
  } catch (e) {
    return
  }

  let body
  try {
    body = JSON.stringify({ referrer: ref, path: landingPath() })
  } catch (e) {
    return
  }
  try {
    if (typeof fetch === 'function') {
      fetch(REFERRER_ENDPOINT, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body,
        keepalive: true,
        credentials: 'same-origin'
      }).catch(() => {})
      return
    }
  } catch (e) {
    /* 继续走 XHR 兜底 */
  }
  try {
    const xhr = new XMLHttpRequest()
    xhr.open('POST', REFERRER_ENDPOINT, true)
    xhr.setRequestHeader('Content-Type', 'application/json')
    xhr.send(body)
  } catch (e) {
    /* 埋点失败不影响功能 */
  }
}
