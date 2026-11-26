// 兼容兜底统一出口。
// 判定规则与 index.html 内联守卫保持一致，避免两处判定漂移。
// 兜底动作统一跳转到简洁模式（/lite），便于按 reason 归因。

// 已知兼容性错误特征：
// 1) 语法/模块加载层失败（老浏览器无法解析或加载现代产物）；
// 2) 动态 import 分块加载失败（部署更新后旧 chunk 失效等）。
// 注意：`xxx is not a function|is not a constructor` 这类宽泛匹配会误伤真实业务 bug，
// 因此这里只匹配「App 真正依赖、缺失必然崩溃」的已知 API 名白名单。
const COMPAT_PATTERNS = [
  /SyntaxError|Unexpected token/i,
  /Importing a module script failed/i,
  /dynamically imported module|Loading chunk|ChunkLoadError/i,
  /(Proxy|ResizeObserver|IntersectionObserver|structuredClone|Promise|Symbol|Map|Set|fetch|URL|crypto\.randomUUID) is not (a function|a constructor|defined)/i
]

/**
 * 判断错误是否属于「浏览器不兼容 / 产物加载失败」类问题。
 * @param {*} err 捕获到的异常
 * @returns {boolean}
 */
export function isCompatError(err) {
  const msg = String((err && (err.message || err)) || '') + ' ' + ((err && err.stack) || '')
  return COMPAT_PATTERNS.some((re) => re.test(msg))
}

/**
 * 统一降级到简洁模式。
 * 优先复用 index.html 内联守卫（带防循环与倒计时提示），
 * 守卫不可用时（理论上极少，例如被 CSP 拦截）直接 location.replace。
 * @param {string} reason 降级原因（asset/chunk/cap/runtime/timeout/jank/nomodule 等）
 */
export function fallbackToLite(reason = 'runtime') {
  if (typeof window === 'undefined') return
  if (typeof window.__FUZHAN_FALLBACK === 'function') {
    window.__FUZHAN_FALLBACK(reason)
    return
  }
  window.location.replace('/lite?from=spa-compat&reason=' + reason)
}
