<template>
  <el-container class="admin-layout app-layout">
    <!-- Sidebar -->
    <el-aside :width="siderWidth" class="layout-sider">
      <div class="sider-header" @click="toggleCollapse" :title="menuCollapsed ? '展开侧边栏' : '折叠侧边栏'">
        <span class="sider-brand-dot" :class="{ 'is-collapsed': menuCollapsed }"></span>
        <transition name="fade">
          <span v-if="!menuCollapsed" class="sider-title">系统管理</span>
        </transition>
        <el-icon v-if="menuCollapsed" :size="20"><Setting /></el-icon>
      </div>

      <el-menu
        :collapse="menuCollapsed"
        :collapse-transition="false"
        :default-active="activeKey"
        router
        class="layout-menu"
      >
        <el-menu-item-group v-for="group in menuGroups" :key="group.title">
          <template #title>
            <span class="menu-group-title">{{ group.title }}</span>
          </template>
          <el-menu-item v-for="opt in group.items" :key="opt.key" :index="opt.key">
            <el-icon><component :is="opt.icon" /></el-icon>
            <template #title>
              <span class="menu-item-label">{{ opt.label }}</span>
              <el-badge
                v-if="opt.key === SECURITY_KEY && securityUnread > 0"
                :value="securityUnread > 99 ? '99+' : securityUnread"
                type="danger"
                class="menu-badge"
              />
              <el-badge
                v-else-if="opt.key === MESSAGE_KEY && messageUnread > 0"
                :value="messageUnread > 99 ? '99+' : messageUnread"
                type="danger"
                class="menu-badge"
              />
            </template>
          </el-menu-item>
        </el-menu-item-group>
      </el-menu>
    </el-aside>

    <!-- Content -->
    <el-main class="layout-content">
      <div v-if="showWideTip" class="wide-tip">
        <el-icon class="wide-tip-icon"><Monitor /></el-icon>
        <span class="wide-tip-text">部分管理页表格在窄屏幕下可能显示不完整，建议使用更宽的屏幕以获得最佳体验</span>
        <el-icon class="wide-tip-close" @click="dismissWideTip" title="关闭提示"><Close /></el-icon>
      </div>
      <div class="layout-router">
        <router-view v-slot="{ Component }">
          <transition name="page-fade" mode="out-in">
            <component :is="Component" />
          </transition>
        </router-view>
      </div>
    </el-main>
  </el-container>
</template>

<script setup>
import { ref, computed, onMounted, onUnmounted, watch } from 'vue'
import { useRouter, useRoute } from 'vue-router'
import { safeStorage } from '@/utils/storage'
import { SecurityApi, AuthApi, MessageApi } from '@/api'
import store from '@/store'
import {
  Setting, DataBoard, Folder, UploadFilled, List, CopyDocument, Clock, User, Key, Monitor, Odometer, TrendCharts, Warning, Close, Document, Bell, Grid, Connection, ChatDotRound
} from '@element-plus/icons-vue'

const router = useRouter()
const route = useRoute()
// 用户手动折叠意图（宽屏下生效）
const userCollapsed = ref(false)
// 视口是否窄（<1024px 时侧栏强制折叠为图标栏，把宽度让给表格）
const isNarrow = ref(typeof window !== 'undefined' ? window.innerWidth < 1024 : false)
const menuCollapsed = computed(() => isNarrow.value || userCollapsed.value)
const siderWidth = computed(() => (menuCollapsed.value ? '64px' : '200px'))

const syncViewport = () => {
  isNarrow.value = window.innerWidth < 1024
}

const toggleCollapse = () => {
  if (isNarrow.value) return
  userCollapsed.value = !userCollapsed.value
}

// 窄屏宽屏提示（可关闭，持久化到本地）
const WIDE_TIP_KEY = 'admin_wide_tip_closed'
const showWideTip = ref(true)

const dismissWideTip = () => {
  showWideTip.value = false
  safeStorage.set(WIDE_TIP_KEY, '1')
}

const menuGroups = [
  {
    title: '概览',
    items: [
      { label: '看板', key: '/admin/dashboard', icon: DataBoard },
      { label: '资源监控', key: '/admin/resource', icon: Odometer },
      { label: '行为分析', key: '/admin/behavior-analytics', icon: TrendCharts },
      { label: '在线IP', key: '/admin/online', icon: Monitor }
    ]
  },
  {
    title: '内容',
    items: [
      { label: '文件管理', key: '/admin/files', icon: Folder },
      { label: '重复文件', key: '/admin/duplicates', icon: CopyDocument },
      { label: '操作记录', key: '/admin/records', icon: Clock },
      { label: '上传任务', key: '/admin/uploads', icon: UploadFilled },
    ],
  },
  {
    title: '系统',
    items: [
      { label: '系统作业', key: '/admin/tasks', icon: List },
      { label: '用户管理', key: '/admin/users', icon: User },
      { label: '消息中心', key: '/admin/messages', icon: ChatDotRound },
      { label: '安全事件', key: '/admin/security', icon: Warning },
      { label: '日志', key: '/admin/logs', icon: Document },
      { label: 'OpenAPI', key: '/admin/openapi', icon: Key },
      { label: 'AI 集成', key: '/admin/mcp', icon: Connection },
      { label: 'Webhook 推送', key: '/admin/webhook', icon: Bell },
      { label: 'MIME 映射', key: '/admin/mime', icon: Grid },
      { label: '设置', key: '/admin/settings', icon: Setting }
    ]
  }
]

// 扁平索引，供路由激活匹配
const menuOptions = menuGroups.flatMap(g => g.items)

// 安全事件菜单入口（用于红点标识）
const SECURITY_KEY = '/admin/security'
// 消息中心菜单入口（用于红点标识）
const MESSAGE_KEY = '/admin/messages'
// 未读数取自全局 store，页面内标记已读后可立即清除角标
const securityUnread = computed(() => store.state.securityUnread)
// 消息中心未读数（系统类消息，管理员视角）
const messageUnread = computed(() => store.state.messageUnread)
let securityTimer = null

// 加载未读数（安全事件 + 消息中心），供侧边栏红点使用。
// 未登录（含登录态失效）时不再发起请求，并停止轮询，避免持续产生必然 401。
const loadUnreadBadges = async () => {
  if (!AuthApi.isLoggedIn()) {
    stopSecurityPolling()
    return
  }
  try {
    const res = await SecurityApi.unreadSummary()
    if (res.success && res.data) {
      store.setSecurityUnread(res.data.total || 0)
    }
  } catch (e) {
    // 拉取失败时保留上次数值，静默处理
  }
  try {
    const res = await MessageApi.unreadCount({ audience: 'admin' })
    if (res.success && res.data) {
      store.setMessageUnread(res.data.unread || 0)
    }
  } catch (e) {
    // 同上，静默处理
  }
}

const stopSecurityPolling = () => {
  if (securityTimer) {
    clearInterval(securityTimer)
    securityTimer = null
  }
}

// 登录态失效（如 401 触发 auth:changed）后停止轮询
const handleAuthChanged = () => {
  if (!AuthApi.isLoggedIn()) stopSecurityPolling()
  else if (!securityTimer) securityTimer = setInterval(loadUnreadBadges, 60000)
}

onMounted(() => {
  showWideTip.value = !safeStorage.get(WIDE_TIP_KEY)
  // 仅在已登录时启动轮询（未登录访问管理端会必然 401）
  if (AuthApi.isLoggedIn()) {
    loadUnreadBadges()
    securityTimer = setInterval(loadUnreadBadges, 60000)
  }
  window.addEventListener('auth:changed', handleAuthChanged)
  syncViewport()
  window.addEventListener('resize', syncViewport)
})

onUnmounted(() => {
  stopSecurityPolling()
  window.removeEventListener('auth:changed', handleAuthChanged)
  window.removeEventListener('resize', syncViewport)
})

// 进入安全事件页 / 消息中心或标记已读后刷新，保证红点实时一致
watch(
  () => route.path,
  (p) => {
    if (p === SECURITY_KEY || p === MESSAGE_KEY) loadUnreadBadges()
  }
)

// Active key matches current route
const activeKey = computed(() => {
  const path = route.path
  for (const opt of menuOptions) {
    if (path.startsWith(opt.key)) {
      return opt.key
    }
  }
  return '/admin/dashboard'
})

const handleMenuSelect = (key) => {
  router.push(key)
}
</script>

<style lang="less" scoped>
@import '@/styles/variables.less';

.admin-layout {
  position: relative;
  height: 100%;

  .layout-sider {
    .layout-menu {
      padding: 4px 0 16px;

      .menu-item-label {
        overflow: hidden;
        text-overflow: ellipsis;
      }

      .menu-badge {
        margin-left: 8px;
        display: flex;

        :deep(.el-badge__content) {
          position: static;
          transform: none;
          line-height: 14px;
          height: 16px;
        }
      }
    }
  }

  .layout-menu {
    border-right: none;

    --el-menu-item-height: 40px;

    :deep(.el-menu-item-group__title) {
      padding: 14px 20px 6px;
      font-size: @font-size-xs;
      font-weight: 500;
      color: @text-color-placeholder;
      letter-spacing: 1px;
      transition: color @transition-fast;

      &:hover {
        color: @text-color-secondary;
      }
    }

    :deep(.el-menu-item-group:first-child .el-menu-item-group__title) {
      padding-top: 8px;
    }

    // 折叠态：隐藏分组标题，避免残留空白
    :deep(.el-menu--collapse .el-menu-item-group__title) {
      padding: 0;
      height: 0;
      overflow: hidden;
      opacity: 0;
    }
  }

  .layout-content {
    .layout-router {
      height: 100%;
    }
  }

  // 窄屏宽屏提示（仅窄屏显示）
  .wide-tip {
    display: none;
    align-items: center;
    gap: 8px;
    padding: 8px 16px;
    margin: 8px 12px 0;
    font-size: @font-size-sm;
    color: @text-color-secondary;
    background: @bg-color-tertiary;
    border-radius: @border-radius;
    border: 1px solid @border-color-light;

    .wide-tip-icon {
      color: var(--el-color-warning);
      flex-shrink: 0;
    }

    .wide-tip-close {
      margin-left: auto;
      cursor: pointer;
      color: @text-color-placeholder;
      flex-shrink: 0;

      &:hover {
        color: @text-color;
      }
    }
  }

  // 窄屏提示：与管理页表格实际挤压点对齐（<1024 侧栏已自动折叠，仍提示横向滚动建议）
  @media @tablet {
    .wide-tip {
      display: flex;
    }
  }
}
</style>
