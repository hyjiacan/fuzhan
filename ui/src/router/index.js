import { createRouter, createWebHashHistory } from 'vue-router'
import { AuthApi } from '../api'
import store from '../store'

// 路由级代码分割 - 动态导入
const HomeView = () => import('../views/HomeView.vue')
const SetupView = () => import('../views/SetupView.vue')
const TempView = () => import('../views/TempView.vue')
const RecentView = () => import('../views/RecentView.vue')
const HotView = () => import('../views/HotView.vue')
const LoginView = () => import('../views/LoginView.vue')

// Layouts
const PersonalLayout = () => import(/* webpackChunkName: "layouts-personal" */ '../layouts/PersonalLayout.vue')
const AdminLayout = () => import('../layouts/AdminLayout.vue')

// Personal sub-views
const UserInfoSection = () => import(/* webpackChunkName: "views-user-info" */ '../components/user/UserInfoSection.vue')
const UserStorageSection = () => import(/* webpackChunkName: "views-user-storage" */ '../components/user/UserStorageSection.vue')
const PrivateStorageView = () => import(/* webpackChunkName: "views-private" */ '../views/PrivateStorageView.vue')
const UserLoginLogsSection = () => import(/* webpackChunkName: "views-user-login-logs" */ '../components/user/UserLoginLogsSection.vue')
const UserRecordsSection = () => import(/* webpackChunkName: "views-user-records" */ '../components/user/UserRecordsSection.vue')

// Admin sub-views
const AdminDashboardView = () => import(/* webpackChunkName: "views-admin-dashboard" */ '../views/AdminDashboardView.vue')
const AdminFilesView = () => import(/* webpackChunkName: "views-admin-files" */ '../views/AdminFilesView.vue')
const AdminUsersView = () => import('../views/AdminUsersView.vue')
const AdminUploadsView = () => import(/* webpackChunkName: "views-admin-uploads" */ '../views/AdminUploadsView.vue')
const AdminTasksView = () => import(/* webpackChunkName: "views-admin-tasks" */ '../views/AdminTasksView.vue')
const AdminOpenApiView = () => import(/* webpackChunkName: "views-admin-openapi" */ '../views/AdminOpenApiView.vue')
const AdminMcpView = () => import(/* webpackChunkName: "views-admin-mcp" */ '../views/AdminMcpView.vue')
const AdminDuplicatesView = () => import(/* webpackChunkName: "views-admin-duplicates" */ '../views/AdminDuplicatesView.vue')
const AdminOnlineView = () => import(/* webpackChunkName: "views-admin-online" */ '../views/AdminOnlineView.vue')
const AdminResourceView = () => import(/* webpackChunkName: "views-admin-resource" */ '../views/AdminResourceView.vue')
const AdminBehaviorAnalyticsView = () => import(/* webpackChunkName: "views-admin-behavior-analytics" */ '../views/AdminBehaviorAnalyticsView.vue')
const AdminSecurityView = () => import(/* webpackChunkName: "views-admin-security" */ '../views/AdminSecurityView.vue')
const MessageCenterView = () => import(/* webpackChunkName: "views-message-center" */ '../views/MessageCenterView.vue')
const AdminLogsView = () => import(/* webpackChunkName: "views-admin-logs" */ '../views/AdminLogsView.vue')
const AdminWebhookView = () => import(/* webpackChunkName: "views-admin-webhook" */ '../views/AdminWebhookView.vue')
const AdminMimeView = () => import(/* webpackChunkName: "views-admin-mime" */ '../views/AdminMimeView.vue')
const SettingsView = () => import('../views/SettingsView.vue')
const OAuth2CallbackView = () => import('../views/OAuth2CallbackView.vue')

// 登录/注册弹框触发事件
export const showLoginDialogEvent = new EventTarget()
export const showRegisterDialogEvent = new EventTarget()

const router = createRouter({
  history: createWebHashHistory(),
  routes: [
    // ========== 匿名公共路由 ==========
    {
      path: '/files',
      name: 'files',
      component: HomeView,
      meta: { navName: '文件' }
    },
    {
      path: '/files/:pathMatch(.*)*',
      name: 'files-sub',
      component: HomeView
    },
    {
      path: '/setup',
      name: 'setup',
      component: SetupView
    },
    {
      // 「强制登录」模式下未登录用户的登录/注册/外部认证页面
      path: '/login',
      name: 'login',
      component: LoginView,
      // 登录页使用独立布局，不渲染公共 header/footer
      meta: { standalone: true }
    },
    {
      path: '/temp',
      name: 'temp',
      component: TempView,
      meta: { navName: '临时' }
    },
    {
      path: '/recent',
      name: 'recent',
      component: RecentView,
      meta: { navName: '最近' }
    },
    {
      path: '/hot',
      name: 'hot',
      component: HotView,
      meta: { navName: '热门' }
    },
    {
      // 外部 OAuth2/OIDC 认证回调：后端校验后跳回此处并携带令牌
      path: '/oauth2/callback',
      name: 'oauth2-callback',
      component: OAuth2CallbackView
    },

    // ========== 个人路由（普通用户） ==========
    {
      path: '/user',
      component: PersonalLayout,
      meta: { requiresAuth: true, navName: '个人' },
      children: [
        { path: '', redirect: { name: 'user-info' } },
        {
          path: 'info',
          name: 'user-info',
          component: UserInfoSection
        },
        {
          path: 'storage',
          name: 'user-storage',
          component: UserStorageSection
        },
        {
          path: 'files',
          name: 'user-files',
          component: PrivateStorageView
        },
        {
          path: 'login-logs',
          name: 'user-login-logs',
          component: UserLoginLogsSection
        },
        {
          path: 'records',
          name: 'user-records',
          component: UserRecordsSection
        },
        {
          path: 'messages',
          name: 'user-messages',
          component: MessageCenterView,
          meta: { title: '消息', messageAudience: 'user' }
        }
      ]
    },

    // ========== 管理路由（管理员） ==========
    {
      path: '/admin',
      component: AdminLayout,
      meta: { requiresAuth: true, requiresAdmin: true, navName: '管理' },
      children: [
        { path: '', redirect: { name: 'admin-dashboard' } },
        {
          path: 'dashboard',
          name: 'admin-dashboard',
          component: AdminDashboardView
        },
        {
          path: 'files',
          name: 'admin-files',
          component: AdminFilesView
        },
        {
          path: 'files/:pathMatch(.*)*',
          name: 'admin-files-sub',
          component: AdminFilesView
        },
        {
          path: 'uploads',
          name: 'admin-uploads',
          component: AdminUploadsView
        },
        {
          path: 'tasks',
          name: 'admin-tasks',
          component: AdminTasksView
        },
        {
          path: 'openapi',
          name: 'admin-openapi',
          component: AdminOpenApiView
        },
        {
          path: 'mcp',
          name: 'admin-mcp',
          component: AdminMcpView,
          meta: { title: 'AI 集成' }
        },
        {
          path: 'duplicates',
          name: 'admin-duplicates',
          component: AdminDuplicatesView
        },
        {
          path: 'records',
          name: 'admin-records',
          component: () => import('@/views/AdminRecordsView.vue')
        },
        {
          path: 'online',
          name: 'admin-online',
          component: AdminOnlineView,
          meta: { title: '在线IP' }
        },
        {
          path: 'resource',
          name: 'admin-resource',
          component: AdminResourceView,
          meta: { title: '资源监控' }
        },
        {
          path: 'behavior-analytics',
          name: 'admin-behavior-analytics',
          component: AdminBehaviorAnalyticsView,
          meta: { title: '行为分析' }
        },
        {
          path: 'users',
          name: 'admin-users',
          component: AdminUsersView
        },
        {
          path: 'messages',
          name: 'admin-messages',
          component: MessageCenterView,
          meta: { title: '消息中心', messageAudience: 'admin' }
        },
        {
          path: 'security',
          name: 'admin-security',
          component: AdminSecurityView,
          meta: { title: '安全事件' }
        },
        {
          path: 'logs',
          name: 'admin-logs',
          component: AdminLogsView,
          meta: { title: '日志' }
        },
        {
          path: 'webhook',
          name: 'admin-webhook',
          component: AdminWebhookView,
          meta: { title: 'Webhook 推送' }
        },
        {
          path: 'mime',
          name: 'admin-mime',
          component: AdminMimeView,
          meta: { title: 'MIME 映射' }
        },
        {
          path: 'settings',
          name: 'admin-settings',
          component: SettingsView
        }
      ]
    },

    // 旧路由重定向
    { path: '/private', redirect: '/user/files' },
    { path: '/settings', redirect: '/admin/settings' },
    { path: '/admin/api-keys', redirect: '/admin/openapi' },

    // 默认重定向
    {
      path: '/:pathMatch(.*)*',
      redirect: '/files'
    }
  ]
})

// 外部标志（由 main.js 设置）
let shouldRedirectToSetup = false
// 后端是否已明确返回初始化状态：用于区分「已初始化」与「状态未知（请求异常/字段缺失）」，
// 状态未知时不对初始化页做任何拦截，避免探测失败把用户挡在部署向导之外。
let setupStateKnown = false
export function setSetupRedirect(value) {
  shouldRedirectToSetup = value
  setupStateKnown = true
}

// 首屏挂载后仍在进行的「登录态 + 完整运行时配置」补全任务。
// 首屏为了尽早出骨架只等 /options 的最小配置就挂载，此时业务开关（私有存储等）
// 与用户角色尚不可信；依赖它们的导航先 await 该任务，避免误判后误重定向。
let bootRestorePromise = null
export function setBootRestorePromise(promise) {
  bootRestorePromise = promise
}

// 路由守卫（Vue Router 4 推荐返回式，不依赖 next 回调）
router.beforeEach(async (to, from) => {
  // 未初始化时重定向到 setup
  if (shouldRedirectToSetup && to.name !== 'setup') {
    return { name: 'setup' }
  }

  // 已确认初始化完成：部署向导不再可达（覆盖初始化完成后的站内跳转、地址栏直链与历史回退）
  if (setupStateKnown && !shouldRedirectToSetup && to.name === 'setup') {
    return { name: 'files' }
  }

  // 「强制登录」模式：整个界面仅登录用户可交互。
  // 例外：初始化引导（setup）、临时文件分享（temp，匿名例外）、外部认证回调（oauth2/callback）。
  // 未登录访问其余页面一律重定向到登录页。
  const requireLogin = store?.state?.config?.requireLogin === true
  if (requireLogin && !AuthApi.isLoggedIn()) {
    const isAnonymousExempt =
      to.name === 'login' ||
      to.name === 'setup' ||
      to.name === 'temp' ||
      to.name === 'oauth2-callback'
    if (!isAnonymousExempt) {
      return { name: 'login', query: { redirect: to.fullPath } }
    }
  }

  // 需要依据「完整配置」或「用户角色」做判断的导航，先等待首屏补全任务完成。
  // 首屏只等 /options 挂载，此时 privateStorageEnabled 等业务开关仍是默认值 false，
  // 直接判断会把 /user/files 深链误跳到 /files；同理 Cookie-only 登录场景下
  // userRole 也尚未写入 localStorage，会导致管理员深链被误拦。
  const isPrivateFilesPath = to.path === '/user/files' || to.path.startsWith('/user/files/')
  const needRuntimeConfig = isPrivateFilesPath || to.meta.requiresAdmin === true
  if (bootRestorePromise && needRuntimeConfig) {
    try {
      await bootRestorePromise
    } catch (e) {
      // 补全任务自身已吞掉异常，这里只是兜底
    }
  }

  if (store?.state?.config?.privateStorageEnabled === false) {
    // 私有存储未启用时，仅禁止访问「私有文件」子页，个人中心其余功能
    //（信息/存储配额/修改密码）不受私有存储开关影响，仍保持可用
    if (isPrivateFilesPath) {
      return { name: 'files' }
    }
  }

  if (to.meta.requiresAuth) {
    const isValid = await store.actions.validateAuth()
    if (!isValid) {
      showLoginDialogEvent.dispatchEvent(new CustomEvent('show'))
      return { name: 'files' }
    }
  }

  if (to.meta.requiresAdmin) {
    const role = localStorage.getItem('userRole')
    if (role !== 'admin') {
      return { name: 'files' }
    }
  }
})

export default router
