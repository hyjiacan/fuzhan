// 列定义的唯一实现位于 @/utils/fileColumns；此处保留原 import 路径的兼容转发。
// Home 侧未直接注入 highlightKeyword，故在此按原实现构造（依赖搜索态的高亮闭包）。
import { buildFileColumns } from '@/utils/fileColumns'
import { highlightKeyword } from './highlight'

export * from '@/utils/fileColumns'

export const createColumns = (ctx) => buildFileColumns({
  ...ctx,
  highlightKeyword: (text) => highlightKeyword(
    text,
    ctx.searchQuery.value,
    ctx.isSearching.value || ctx.searchCompleted.value
  )
})
