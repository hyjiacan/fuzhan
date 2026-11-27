<template>
  <el-container class="personal-layout app-layout">
    <!-- Sidebar -->
    <el-aside :width="siderWidth" class="layout-sider">
      <!-- User info at top of sidebar -->
      <div class="sider-header" @click="toggleCollapse" :title="menuCollapsed ? '展开侧边栏' : '折叠侧边栏'">
        <span class="sider-brand-dot" :class="{ 'is-collapsed': menuCollapsed }"></span>
        <transition name="fade">
          <span v-if="!menuCollapsed" class="sider-title">个人中心</span>
        </transition>
        <el-icon v-if="menuCollapsed" :size="20"><User /></el-icon>
      </div>

      <el-menu
        :collapse="menuCollapsed"
        :collapse-transition="false"
        :default-active="activeKey"
        router
        class="layout-menu"
      >
        <el-menu-item v-for="opt in menuOptions" :key="opt.key" :index="opt.key">
          <el-icon><component :is="opt.icon" /></el-icon>
          <template #title>
            <span class="menu-item-label">{{ opt.label }}</span>
            <el-badge
              v-if="opt.key === MESSAGE_KEY && messageUnread > 0"
              :value="messageUnread > 99 ? '99+' : messageUnread"
              type="danger"
              class="menu-badge"
            />
          </template>
        </el-menu-item>
      </el-menu>
    </el-aside>

    <!-- Content -->
    <el-main class="layout-content">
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
import { User, InfoFilled, Coin, Folder, Clock, List, ChatDotRound } from '@element-plus/icons-vue'
import { AuthApi, MessageApi } from '@/api'
import store from '@/store'

const router = useRouter()
const route = useRoute()
// 用户手动折叠意图（宽屏下生效）
const userCollapsed = ref(false)
// 视口窄（<1024px）时侧栏强制收起为图标栏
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

onMounted(() => {
  syncViewport()
  window.addEventListener('resize', syncViewport)
  if (AuthApi.isLoggedIn()) {
    loadMessageUnread()
    unreadTimer = setInterval(loadMessageUnread, 60000)
  }
})

onUnmounted(() => {
  window.removeEventListener('resize', syncViewport)
  if (unreadTimer) {
    clearInterval(unreadTimer)
    unreadTimer = null
  }
})

// 消息中心未读数（个人消息，登录用户视角）
const MESSAGE_KEY = '/user/messages'
const messageUnread = computed(() => store.state.messageUnread)
let unreadTimer = null

const loadMessageUnread = async () => {
  if (!AuthApi.isLoggedIn()) {
    if (unreadTimer) {
      clearInterval(unreadTimer)
      unreadTimer = null
    }
    return
  }
  try {
    // silent：后台轮询不驱动顶部全局进度条
    const res = await MessageApi.unreadCount({ audience: 'user' }, { silent: true })
    if (res.success && res.data) {
      store.setMessageUnread(res.data.unread || 0)
    }
  } catch (e) {
    // 静默处理，保留上次数值
  }
}

// 进入消息页后刷新角标，保证已读后立即同步
watch(
  () => route.path,
  (p) => {
    if (p === MESSAGE_KEY) loadMessageUnread()
  }
)

// 私有存储仅在启用时显示「私有文件」入口
const privateStorageEnabled = computed(() => store.state.config.privateStorageEnabled !== false)

const menuOptions = computed(() => {
  const options = [
    { label: '信息', key: '/user/info', icon: InfoFilled },
    { label: '消息', key: '/user/messages', icon: ChatDotRound },
    { label: '存储', key: '/user/storage', icon: Coin },
    { label: '登录记录', key: '/user/login-logs', icon: Clock },
    { label: '操作记录', key: '/user/records', icon: List }
  ]
  if (privateStorageEnabled.value) {
    options.splice(3, 0, { label: '私有文件', key: '/user/files', icon: Folder })
  }
  return options
})

// Active key matches current route
const activeKey = computed(() => {
  const path = route.path
  for (const opt of menuOptions.value) {
    if (path.startsWith(opt.key)) {
      return opt.key
    }
  }
  return '/user/info'
})

const handleMenuSelect = (key) => {
  router.push(key)
}
</script>