<template>
  <div class="app-pagination">
    <!-- 统一分页条：内部受控绑定页码/每页条数，变更只通过事件通知父组件写回 -->
    <el-pagination
      :current-page="page"
      :page-size="pageSize"
      :total="total"
      :page-sizes="pageSizes"
      :layout="layout"
      :background="background"
      :hide-on-single-page="hideOnSinglePage"
      @update:current-page="handlePageChange"
      @update:page-size="handlePageSizeChange"
    />
  </div>
</template>

<script setup>
// 分页条统一封装：右对齐并留出上下间距，避免各页面重复写同样的 el-pagination 配置
defineProps({
  // 数据总条数
  total: { type: Number, required: true },
  // 当前页码
  page: { type: Number, default: 1 },
  // 每页条数
  pageSize: { type: Number, default: 20 },
  // 可选的每页条数列表
  pageSizes: { type: Array, default: () => [10, 20, 50, 100] },
  // 分页布局
  layout: { type: String, default: 'total, sizes, prev, pager, next, jumper' },
  // 是否使用带背景色的页码按钮
  background: { type: Boolean, default: true },
  // 只有一页时是否隐藏
  hideOnSinglePage: { type: Boolean, default: false }
})

const emit = defineEmits(['update:page', 'update:pageSize'])

// 页码变化：只通知父组件，由父组件决定是否重新加载数据
const handlePageChange = (val) => emit('update:page', val)
// 每页条数变化：同样只通知父组件
const handlePageSizeChange = (val) => emit('update:pageSize', val)
</script>

<style lang="less" scoped>
.app-pagination {
  display: flex;
  justify-content: flex-end;
  padding: 8px 0;
}
</style>
