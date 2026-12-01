import { shallowRef, onMounted, onBeforeUnmount } from 'vue'

/**
 * 表格容器自适应尺寸。
 * 用 ResizeObserver 监听容器尺寸，向 el-table / el-table-v2 提供数值宽高；
 * 组件卸载时自动断开监听，同一容器重复测量不会产生多个观察实例。
 *
 * @param {Object} options
 * @param {number} [options.offsetHeight=0] 容器高度需减去的固定偏移（分页/工具栏等）
 * @param {number} [options.minHeight=200] 表格高度下限，避免容器不可见时出现 0 或负值
 * @param {number} [options.maxWidth] 表格宽度上限，不传则不限制
 * @param {number} [options.fallbackWidth=0] 容器宽度为 0 时的兜底值（同时作为初始值）
 * @param {number} [options.fallbackHeight=0] 容器高度为 0 时的兜底值（同时作为初始值）
 * @param {(size: { width: number, height: number }) => void} [options.onResize] 测量后的额外回调
 * @returns {{ containerRef: import('vue').ShallowRef, tableHeight: import('vue').ShallowRef, tableWidth: import('vue').ShallowRef, updateTableSize: () => void }}
 */
export function useTableSize(options = {}) {
  const {
    offsetHeight = 0,
    minHeight = 200,
    maxWidth,
    fallbackWidth = 0,
    fallbackHeight = 0,
    onResize
  } = options

  // 容器节点与尺寸都用 shallowRef，避免对大对象做深层响应式
  const containerRef = shallowRef(null)
  const tableWidth = shallowRef(fallbackWidth)
  const tableHeight = shallowRef(fallbackHeight)

  let observer = null

  // 测量容器：宽高取容器实际尺寸（为 0 时用兜底值），高度减去固定偏移并做下限保护
  const measure = () => {
    const el = containerRef.value
    if (!el) return
    let width = el.clientWidth || fallbackWidth
    if (maxWidth) width = Math.min(width, maxWidth)
    let height = el.clientHeight || fallbackHeight
    // 容器比偏移量还小时不扣减，避免算出负高度
    if (offsetHeight && height > offsetHeight - 1) height -= offsetHeight
    height = Math.max(minHeight, height)
    tableWidth.value = width
    tableHeight.value = height
    if (onResize) onResize({ width, height })
  }

  // 绑定容器：重复调用先断开旧监听，保证同一容器只有一个观察实例
  const updateTableSize = () => {
    const el = containerRef.value
    if (!el) {
      // 容器尚未渲染（如 v-if 切换）时安全跳过
      observer?.disconnect()
      observer = null
      return
    }
    if (!observer) observer = new ResizeObserver(measure)
    observer.disconnect()
    observer.observe(el)
    measure()
  }

  onMounted(updateTableSize)

  onBeforeUnmount(() => {
    observer?.disconnect()
    observer = null
  })

  return { containerRef, tableHeight, tableWidth, updateTableSize }
}
