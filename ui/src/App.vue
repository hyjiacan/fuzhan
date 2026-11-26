<template>
  <el-config-provider :locale="zhCn">
    <!-- 启动级错误：配置/初始化加载失败时后端被视为不可用，渲染占位页而非正常应用 -->
    <StartupErrorPage v-if="startupError" />
    <AppShell v-else />
    <ToastContainer />
    <GlobalLoadingBar />
  </el-config-provider>
</template>

<script setup>
import { computed, onMounted } from 'vue'
import zhCn from 'element-plus/es/locale/lang/zh-cn'
import '@/styles/global.less'
import AppShell from '@/components/common/AppShell.vue'
import StartupErrorPage from '@/components/common/StartupErrorPage.vue'
import ToastContainer from '@/components/ToastContainer.vue'
import GlobalLoadingBar from '@/components/common/GlobalLoadingBar.vue'
import { setGlobalErrorHandler, SystemApi, AuthApi } from '@/api/index.js'
import { useToast } from '@/composables/useToast.js'
import { useLiteModeSuggestion } from '@/composables/useLiteModeSuggestion'
import { useTheme } from '@/composables/useTheme'
import store from '@/store'

// 启动级错误态（store 中的响应式状态，后端不可用时为 true）
const startupError = computed(() => store.state.startupError)

// 初始化主题（配合 index.html 首屏脚本，跟随系统 + 手动切换 + 持久化）
const { init: initTheme } = useTheme()
initTheme()

// 设置全局错误处理器
const toast = useToast()
setGlobalErrorHandler((error) => {
  toast.fromError(error)
})

// 健康检查（全局仅此一处发起，结果写入 store 供其他组件复用）
const checkHealth = async () => {
  try {
    const res = await SystemApi.health()
    if (res.success && res.data) {
      store.setHealth(res.data)
      if (res.data.status !== 'healthy') {
        const checks = res.data.checks || {}

        if (checks.database?.status !== 'ok') {
          toast.warning('数据库: ' + (checks.database?.message || '连接失败'))
        }
        if (checks.storage?.status !== 'ok') {
          toast.warning('存储: ' + (checks.storage?.message || '不可用'))
        }
      }
    }
  } catch (e) {
    toast.error('无法连接到服务器')
  }
}

onMounted(() => {
  // 页面卡顿检测：提示用户是否切换到简洁模式（选择存 localStorage）
  useLiteModeSuggestion().start(10000)

  // 启动级失败（后端不可用）时不再发起健康检查
  if (store.state.startupError) return

  // 强制登录下未登录时用户只会停留在登录页（standalone 布局，无 header/footer），
  // 页面不展示任何健康状态，健康检查属于无意义请求，跳过。
  // 登录成功后 auth:changed 会触发配置刷新，但健康检查仅在下次页面加载时执行。
  if (store.state.config.requireLogin && !AuthApi.isLoggedIn()) return

  // 健康检查延迟到浏览器空闲时执行（非首屏关键请求），避免与首屏关键请求争抢带宽。
  // requestIdleCallback 不支持的浏览器回退到 8 秒后执行。
  const runHealthCheck = () => checkHealth()
  if ('requestIdleCallback' in window) {
    window.requestIdleCallback(runHealthCheck, { timeout: 8000 })
  } else {
    setTimeout(runHealthCheck, 8000)
  }
})
</script>

<style lang="less">
@import '@/styles/variables.less';

html,
body {
  width: 100%;
  height: 100%;
  margin: 0;
  padding: 0;
}

/* element-plus 主色主题覆盖（可读主色加深以满足 WCAG AA：白色文字对比度 ≥4.5:1） */
:root {
  --el-color-primary: #b25a00;
  --el-color-primary-light-3: #c98c4d;
  --el-color-primary-light-5: #d8ad80;
  --el-color-primary-light-7: #e8ceb3;
  --el-color-primary-light-8: #f0decc;
  --el-color-primary-light-9: #f7efe6;
  --el-color-primary-dark-2: #8f4800;

  /* 品牌状态色语义统一：覆盖 Element Plus 默认 success/warning/danger/info，
  避免 el-tag / el-badge / el-progress 出现两套绿/橙/红/蓝 */
  --el-color-success: #18a058;
  --el-color-success-light-3: #5dbd8a;
  --el-color-success-light-5: #8cd0ac;
  --el-color-success-light-7: #bae3cd;
  --el-color-success-light-8: #d1ecde;
  --el-color-success-light-9: #e8f6ee;
  --el-color-success-dark-2: #138046;

  --el-color-warning: #f0a020;
  --el-color-warning-light-3: #f5bd63;
  --el-color-warning-light-5: #f8d090;
  --el-color-warning-light-7: #fbe3bc;
  --el-color-warning-light-8: #fcecd2;
  --el-color-warning-light-9: #fef6e9;
  --el-color-warning-dark-2: #c0801a;

  --el-color-danger: #d03050;
  --el-color-danger-light-3: #de6e85;
  --el-color-danger-light-5: #e898a8;
  --el-color-danger-light-7: #f1c1cb;
  --el-color-danger-light-8: #f6d6dc;
  --el-color-danger-light-9: #faeeee;
  --el-color-danger-dark-2: #a62640;

  --el-color-info: #2080f0;
  --el-color-info-light-3: #63a6f5;
  --el-color-info-light-5: #90c0f8;
  --el-color-info-light-7: #bcd9fb;
  --el-color-info-light-8: #d2e6fc;
  --el-color-info-light-9: #e9f2fe;
  --el-color-info-dark-2: #1a66c0;
}

/* 暗色主题：Element Plus 的 html.dark 规则优先级高于 :root，
   不在此显式覆盖会导致品牌橙在暗色下退回默认蓝 #409eff */
html.dark {
  --el-color-primary: #ffa500;
  --el-color-primary-light-3: #cc8400;
  --el-color-primary-light-5: #996300;
  --el-color-primary-light-7: #664200;
  --el-color-primary-light-8: #4d3200;
  --el-color-primary-light-9: #331f00;
  --el-color-primary-dark-2: #ffb733;

  --el-color-success: #36ad6a;
  --el-color-warning: #f7b535;
  --el-color-danger: #de4a64;
  --el-color-info: #4591f0;

  /* 暗色下的区域遮罩：半透明黑 */
  --app-surface-mask: rgba(0, 0, 0, 0.55);
}

/* 暗色主按钮：暗色下改用品牌亮橙底 + 深色文字，避免深棕底在暗背景上发闷 */
html.dark .el-button--primary {
  --el-button-bg-color: #ffa500;
  --el-button-border-color: #ffa500;
  --el-button-hover-bg-color: #ffb733;
  --el-button-hover-border-color: #ffb733;
  --el-button-active-bg-color: #e69500;
  --el-button-active-border-color: #e69500;
  --el-button-text-color: #1a1a1a;
  --el-button-hover-text-color: #1a1a1a;
  --el-button-active-text-color: #1a1a1a;
}

/* 主按钮：hover/active 加深而非变浅，保证白色文字在 AA 对比度线上 */
.el-button--primary {
  --el-button-bg-color: #b25a00;
  --el-button-border-color: #b25a00;
  --el-button-hover-bg-color: #9c4f00;
  --el-button-hover-border-color: #9c4f00;
  --el-button-active-bg-color: #7a3c00;
  --el-button-active-border-color: #7a3c00;
  --el-button-text-color: #ffffff;
  --el-button-hover-text-color: #ffffff;
  --el-button-active-text-color: #ffffff;
}
</style>
