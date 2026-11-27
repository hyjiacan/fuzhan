import { ref, computed } from 'vue'

// 全局请求计数：>0 表示有请求在途，驱动页面顶部的全局 loading 条
const pending = ref(0)

// 真实计数与响应式值分离：同一微任务内的多次增减合并成一次赋值，
// 避免并发请求逐次抖动 pending 触发无关组件重渲染
let pendingCount = 0
let flushScheduled = false

function scheduleFlush() {
  if (flushScheduled) return
  flushScheduled = true
  queueMicrotask(() => {
    flushScheduled = false
    if (pending.value !== pendingCount) {
      pending.value = pendingCount
    }
  })
}

export function beginRequest() {
  pendingCount++
  scheduleFlush()
}

export function endRequest() {
  if (pendingCount > 0) {
    pendingCount--
  }
  scheduleFlush()
}

export const isLoading = computed(() => pending.value > 0)

export function useRequestLoading() {
  return { pending, isLoading }
}
