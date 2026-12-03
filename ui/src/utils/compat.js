// 兼容兜底统一出口。
// 判定规则与 index.html 内联守卫保持一致，避免两处判定漂移。
// 兜底动作统一跳转到简洁模式（/lite），便于按 reason 归因。

// 已知兼容性错误特征（仅「浏览器跑不动」类，会导致完整版无法启动）。
// 注意：`xxx is not a function|is not a constructor` 这类宽泛匹配会误伤真实业务 bug，
// 因此这里只匹配「App 真正依赖、缺失必然崩溃」的已知 API 名白名单。
const COMPAT_PATTERNS = [
  /SyntaxError|Unexpected token/i,
  /Importing a module script failed/i,
  /(Proxy|ResizeObserver|IntersectionObserver|structuredClone|Promise|Symbol|Map|Set|fetch|URL|crypto\.randomUUID) is not (a function|a constructor|defined)/i
]

// 资源加载失败特征：静态资源/分块 404，通常是前后端版本不一致或发布期间网络中断。
// 这类问题刷新页面即可恢复，与浏览器能力无关，因此不降级到简洁模式。
const ASSET_LOAD_PATTERNS = [
  /dynamically imported module|Loading chunk|ChunkLoadError/i
]

// 自动跳转偏好（localStorage）：'yes' 表示下次命中降级条件时直接跳转不再询问，
// 'no' 表示只提示入口由用户手动选择。key 与 index.html 内联守卫保持一致。
export const LITE_AUTO_JUMP_KEY = 'lite_auto_jump'

// 降级原因目录：code 必须与 ui/index.html 的 REASONS、server/internal/lite/lite.go 的
// compatReasons 保持一致；kind 用于把「浏览器兼容」「资源加载」「性能」三类分开提示。
export const LITE_REASONS = {
  cap: { kind: '浏览器兼容', title: '浏览器版本过低' },
  nomodule: { kind: '浏览器兼容', title: '浏览器内核过旧' },
  ua: { kind: '浏览器兼容', title: '浏览器内核过旧' },
  runtime: { kind: '浏览器兼容', title: '页面脚本运行出错' },
  asset: { kind: '资源加载', title: '页面资源加载失败' },
  chunk: { kind: '资源加载', title: '页面资源版本不一致' },
  timeout: { kind: '性能', title: '页面加载超时' },
  jank: { kind: '性能', title: '页面响应缓慢' }
}

/**
 * 判断错误是否属于「浏览器不兼容 / 产物加载失败」类问题。
 * @param {*} err 捕获到的异常
 * @returns {boolean}
 */
export function isCompatError(err) {
  const msg = String((err && (err.message || err)) || '') + ' ' + ((err && err.stack) || '')
  // 资源加载失败不属于浏览器能力问题，交由 isAssetLoadError 单独处理
  if (ASSET_LOAD_PATTERNS.some((re) => re.test(msg))) return false
  return COMPAT_PATTERNS.some((re) => re.test(msg))
}

/**
 * 判断错误是否属于「静态资源 / 分块加载失败」（前后端版本不一致、资源 404）。
 * 这类问题刷新页面即可恢复，不引导用户降级到简洁模式。
 * @param {*} err 捕获到的异常
 * @returns {boolean}
 */
export function isAssetLoadError(err) {
  const msg = String((err && (err.message || err)) || '') + ' ' + ((err && err.stack) || '')
  return ASSET_LOAD_PATTERNS.some((re) => re.test(msg))
}

/**
 * 读取「下次自动跳转」偏好。
 * @returns {'yes'|'no'|''} 未设置时返回空串（表示用户还没选过）
 */
export function readAutoJumpPref() {
  try {
    const v = localStorage.getItem(LITE_AUTO_JUMP_KEY)
    return v === 'yes' || v === 'no' ? v : ''
  } catch (e) {
    return ''
  }
}

/**
 * 写入「下次自动跳转」偏好。
 * @param {'yes'|'no'} value
 */
export function writeAutoJumpPref(value) {
  try {
    localStorage.setItem(LITE_AUTO_JUMP_KEY, value === 'yes' ? 'yes' : 'no')
  } catch (e) {
    /* 隐私模式下写入失败按「无存储」处理 */
  }
}

/**
 * 统一降级到简洁模式。
 * 默认复用 index.html 内联守卫（带原因提示、倒计时与防循环），
 * 守卫不可用时（理论上极少，例如被 CSP 拦截）直接 location.replace。
 * @param {string} reason 降级原因（cap/nomodule/ua/asset/chunk/runtime/timeout/jank）
 * @param {{direct?: boolean}} [options] direct=true 时跳过守卫提示层直接跳转，
 *   用于用户已在 App 内确认切换（或已选择自动跳转）的场景，避免重复提示。
 */
export function fallbackToLite(reason = 'runtime', options = {}) {
  if (typeof window === 'undefined') return
  const target = '/lite?from=spa-compat&reason=' + encodeURIComponent(reason)
  if (!options.direct && typeof window.__FUZHAN_FALLBACK === 'function') {
    window.__FUZHAN_FALLBACK(reason)
    return
  }
  window.location.replace(target)
}
