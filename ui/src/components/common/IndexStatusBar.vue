<template>
  <div class="index-status-bar">
    <!-- 正在扫描 -->
    <el-tooltip v-if="status.is_scanning">
      <template #default>
        <span class="status-item scanning">
          <el-icon class="icon is-spinning"><Loading /></el-icon>
          正在扫描 {{ status.scan_scope }}
          <span v-if="status.scan_total > 0" class="progress">
            {{ status.scan_progress }} / {{ status.scan_total }}
          </span>
        </span>
      </template>
      <template #content>索引扫描进行中，请勿在页面上重复触发</template>
    </el-tooltip>

    <!-- 加载失败：未知态，不冒充「尚未扫描」 -->
    <span v-else-if="loadError" class="status-item idle">
      <el-icon class="icon"><Warning /></el-icon>
      索引状态未知
    </span>

    <!-- 空闲状态 -->
    <template v-else>
      <span class="status-item idle">
        <el-icon class="icon"><FolderChecked /></el-icon>
        索引:
        <span v-if="status.last_scan_time" class="time">
          上次 {{ formatTime(status.last_scan_time) }}
        </span>
        <span v-else class="time">尚未扫描</span>
        <span v-if="status.next_scan_time" class="time next">
          · 下次 {{ formatTime(status.next_scan_time) }}
        </span>
        <span v-if="!status.scan_cron_expression" class="time warn">
          · 定时扫描未配置
        </span>
      </span>
    </template>
  </div>
</template>

<script setup>
import { ref, onMounted } from 'vue'
import { Loading, FolderChecked, Warning } from '@element-plus/icons-vue'
import { IndexApi } from '@/api'
import { TimeUtils } from '@/utils'

const props = defineProps({
  // 是否在挂载时加载一次扫描状态（底部扫描时间不做自动轮询）
  autoPoll: {
    type: Boolean,
    default: true
  }
})

const status = ref({
  last_scan_time: null,
  next_scan_time: null,
  is_scanning: false,
  scan_scope: '',
  scan_progress: 0,
  scan_total: 0,
})
// 后端接口是否加载成功；失败时状态条显示未知，不展示「尚未扫描」等误导状态
const loadError = ref(false)

const fetchStatus = async () => {
  try {
    const res = await IndexApi.getScanStatus()
    if (res && res.data) {
      status.value = res.data
      loadError.value = false
    } else {
      loadError.value = true
    }
  } catch (e) {
    // 静默失败，Footer 不弹错误；标记为未知态
    loadError.value = true
  }
}

const formatTime = (t) => TimeUtils.formatDateTime(t)

onMounted(() => {
  // 底部扫描时间不需要自动轮询更新，仅在进入页面时加载一次
  if (props.autoPoll) {
    fetchStatus()
  }
})
</script>

<style lang="less" scoped>
@import '@/styles/variables.less';

.index-status-bar {
  display: flex;
  align-items: center;

  @keyframes index-status-spin {
    from {
      transform: rotate(0deg);
    }
    to {
      transform: rotate(360deg);
    }
  }

  .status-item {
    font-size: 12px;
    color: @text-color-secondary;
    display: flex;
    align-items: center;
    gap: 4px;

    .icon {
      font-size: 13px;
      flex-shrink: 0;

      &.is-spinning {
        animation: index-status-spin 1s linear infinite;
        color: var(--el-color-primary);
      }
    }

    .time {
      &.next {
        color: @text-color-disabled;
      }

      &.warn {
        color: var(--el-color-warning);
      }
    }

    .progress {
      color: var(--el-color-primary);
      font-variant-numeric: tabular-nums;
    }

    &.scanning {
      color: var(--el-color-primary);
    }

    &.idle {
      &:hover {
        color: @text-color;
      }
    }
  }
}
</style>
