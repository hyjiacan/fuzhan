import { createApp } from 'vue'
import App from './App.vue'
import router, { setSetupRedirect, setBootRestorePromise } from './router'
import { loadPreviewConfig } from '@/config/preview'
import store from '@/store'
import { SetupApi, SystemApi, AuthApi } from '@/api'
import { promptIdentityNotice } from '@/utils/identityNotice'
import { AppError, ErrorCategory } from '@/utils/error'
import { isCompatError, isAssetLoadError, fallbackToLite } from '@/utils/compat'
import { reportReferrer } from '@/utils/telemetry'

// ElMessage / ElMessageBox 为 JS 函数式调用，不会被 unplugin-vue-components 的
// ElementPlusResolver 自动注入样式，需在此按需导入，否则弹层无样式
import 'element-plus/es/components/message/style/css'
import 'element-plus/es/components/message-box/style/css'

// Element Plus 官方深色主题 CSS 变量（html.dark 下生效）
import 'element-plus/theme-chalk/dark/css-vars.css'

const app = createApp(App)

// 导出初始化状态供其他组件使用，避免重复请求
export let isAppInitialized = false
export let initializationComplete = false
// 导出错误态，供 App.vue 渲染启动失败占位页
export let isStartupError = false

// 挂载幂等标记：`app.use(router)` 只能执行一次（重复调用会告警），
// 且成功路径与失败路径、以及 finally 兜底都需要确保挂载发生过。
let mounted = false
// 已判定为浏览器不兼容并降级到简洁模式：不再挂载 Vue（避免挂出半残页面，也与守卫提示冲突）
let compatFallbackTriggered = false
function ensureMounted() {
  if (mounted || compatFallbackTriggered) return
  mounted = true
  try {
    // `app.use(router)` 会触发首次路由导航，此时 store 中已写入真实的
    // requireLogin 等配置（见 applyConfig），登录门禁守卫才能正确将未登录用户
    // （含访问站点根路径 /）重定向到登录页。
    app.use(router)
    app.mount('#app')
    // 通知 index.html 的兼容守卫：SPA 已成功挂载，取消 15s 超时看门狗
    if (window.__FUZHAN_BOOT) window.__FUZHAN_BOOT.mounted = true
  } catch (e) {
    // 挂载自身就失败（如根组件渲染时命中不兼容 API）：不再抛出，
    // 交给 index.html 内联守卫统一降级，避免产生未处理的 Promise 拒绝
    console.error('应用挂载失败:', e)
    fallbackToLite('runtime')
  }
}

// 初始化 AnonymousID（首次访问页面时生成）
initAnonymousId()

// 首次加载上报外部引流来源（引用页分析）：仅 document.referrer 指向其他站点时发送，
// SPA 内路由跳转不改变 referrer，因此整页只上报一次。
reportReferrer()

// 先加载公开配置与初始化状态（在 mount 之前完成，确保首屏路由守卫能读到 requireLogin 等配置），
// 因此「强制登录」模式下可正确将未登录用户重定向到登录页。
// 登录态探测（HttpOnly Cookie）依赖 options 返回的服务端判定，
// 仅在判定为已登录时才请求 /auth/user 恢复用户信息。
loadConfigAndCheckSetup()

// 首屏只让 options + status 阻塞挂载：拿到配置后立即挂载骨架，
// 登录态探测（/auth/user）与完整配置（/runtime-config）改为挂载后异步补齐，
// 避免弱网下三次串行往返造成的长时间白屏。
async function loadConfigAndCheckSetup() {
  try {
    // 并行请求配置与初始化状态。options 会返回服务端对本次请求的登录态判定
    //（authenticated），且其字段随登录态裁剪，因此不能与登录态探测并行后各自使用。
    const [optionsRes, statusRes] = await Promise.all([
      SystemApi.getOptions(),
      SetupApi.getStatus()
    ])

    // 处理公开的最小配置
    if (optionsRes.data) {
      applyConfig(optionsRes.data)
    } else {
      // 后端未返回配置数据，视为配置加载失败
      throw new Error('配置数据为空')
    }

    // 挂载前先让本地登录哨兵与 options 判定对齐：路由守卫读的是 AuthApi.isLoggedIn()，
    // 若二者不一致会导致门禁误判。
    if (optionsRes.data.authenticated === true) {
      if (!AuthApi.isLoggedIn()) {
        // 服务端 Cookie 有效但本地无标记（例如在 /lite 以 Cookie 登录后打开本页）：
        // 先补写哨兵，避免强制登录模式下被守卫误判为未登录而跳转登录页；
        // 真实用户信息随后由 validateTokenOnServer 恢复。
        localStorage.setItem('token', '__cookie__')
      }
    } else {
      // 服务端判定未登录：清理本地残留标记，避免强制登录守卫误放行。
      // 放在挂载前，确保首次路由导航读到的就是正确的登录态。
      clearStaleAuth()
    }

    // 初始化状态处理（纯同步，不产生任何网络等待，因此不会推迟挂载）：
    // setup 重定向标记必须在首次路由导航（app.use(router)）之前就位，
    // 否则首屏会先进业务页再补救跳转。
    // 检查初始化状态：只有后端明确返回「未初始化」（initialized === false）才跳转初始化页，
    // 其他情况（已初始化 / 字段缺失 / 请求异常）一律视为已初始化，避免误跳转
    if (statusRes.data && statusRes.data.initialized === false) {
      setSetupRedirect(true)
    } else {
      isAppInitialized = true
      // 后端明确返回「已初始化」时同步关掉初始化重定向标记：否则初始化完成后的站内
      // 跳转（如保存成功后 router.push('/')）会被守卫再拉回部署向导。
      // 请求异常或字段缺失时保持「未知」，不拦截初始化页。
      if (statusRes.data && statusRes.data.initialized === true) {
        setSetupRedirect(false)
      }
    }

    // 挂载后异步补全登录态与业务配置。此段失败不应被视为启动错误
    //（只有 options/status 失败才是），因此单独 try/catch，仅打日志。
    // 该 Promise 同时交给路由守卫：依赖业务开关（私有文件页）或用户角色
    //（管理后台）的导航会等待它完成，避免用最小配置的默认值误判并误重定向。
    // 必须先登记再挂载：挂载会同步触发首次路由导航，守卫在此之前就要能拿到该 Promise。
    const restorePromise = (async () => {
      try {
        if (optionsRes.data.authenticated === true) {
          await validateTokenOnServer()
          await loadFullConfig()
        } else if (!store.state.config.requireLogin) {
          // 未开启强制登录时，匿名访客仍可匿名访问完整运行时配置，
          // 需据此获得共享目录列表与业务开关（上传目录选择、URL 上传、预览 MIME 表等）。
          // 强制登录下匿名访客无法访问业务接口，故跳过。
          await loadFullConfig()
        }
      } catch (e) {
        console.error('补全登录态或完整配置失败:', e)
      }
    })()
    setBootRestorePromise(restorePromise)

    // 配置（requireLogin）与登录哨兵、setup 标记均已就绪，立即挂载：
    // 路由守卫此刻已能正确判定登录门禁与初始化跳转，
    // 首屏骨架不必再等待登录态探测与完整配置。
    ensureMounted()
  } catch (e) {
    // options/status 阶段失败：区分三类原因，避免「代码层不兼容」也被渲染成
    // 「后端不可用」的 Vue 占位页（此时 Vue 自身可能已经崩溃，占位页根本渲染不出来）。
    if (isAssetLoadError(e)) {
      // 静态资源/分块 404：通常是前后端版本不一致，刷新即可恢复。
      // 交给 index.html 守卫展示「仅刷新」提示，不引导降级到简洁模式。
      if (typeof window.__FUZHAN_FALLBACK === 'function') {
        compatFallbackTriggered = true
        window.__FUZHAN_FALLBACK('chunk')
      } else {
        // 守卫不可用（理论上极少）时退回启动异常占位页，由用户手动刷新
        isStartupError = true
        store.setStartupError(true)
        ensureMounted()
      }
    } else if (isCompatError(e)) {
      // 兼容/代码层错误：交给 index.html 内联守卫统一降级到简洁模式，不设置启动错误态。
      // 标记后 finally 不再兜底挂载：此时 Vue 可能已无法正常工作，挂载只会得到半残页面。
      compatFallbackTriggered = true
      fallbackToLite('runtime')
    } else {
      // 网络错误 / 后端不可用：进入启动异常态，渲染 Vue 占位页供用户重试。
      // 注意占位页由 App.vue 渲染，必须先挂载才能看到，因此这里也要 ensureMounted。
      console.error('加载配置或初始化状态失败:', e)
      isStartupError = true
      store.setStartupError(true)
      ensureMounted()
    }
  } finally {
    // 初始化检查完成标记（HomeView 等据此避免重复请求 setup/status）。
    // 必须保持在整个网络初始化流程结束后置位，不能随挂载提前。
    initializationComplete = true
    // 兜底：无论走哪条分支都确保应用已挂载（幂等，不会重复 mount）
    ensureMounted()
    // 登录态变化后重新加载配置。此监听在挂载后注册，避免启动阶段的
    // 登录态探测触发重复请求。
    // 基线取注册时的登录态：只有登录态确实翻转才需要刷新，
    // 凭证失效时拦截器会先清本地标记再派发事件，无条件刷新会让
    // 「401 → 派发 → 再请求 → 又 401」形成请求风暴。
    knownLoggedIn = AuthApi.isLoggedIn()
    window.addEventListener('auth:changed', handleAuthChanged)
  }
}

// 应用配置到 store。入参可能是公开的最小配置（/options）或完整配置（/config），
// 缺失的业务字段按关闭处理，因此两种数据源可共用同一段映射逻辑。
function applyConfig(d) {
  store.setConfig({
    appName: d.app?.name || '',
    logoUrl: d.app?.logo_url || '',
    faviconUrl: d.app?.favicon_url || '',
    version: d.app?.version || '',
    privateStorageEnabled: d.private_storage?.enabled ?? false,
    tempFilesEnabled: d.temp_files?.enabled ?? false,
    ftpEnabled: d.ftp?.enabled ?? false,
    ftpPort: d.ftp?.port ?? null,
    webdavEnabled: d.webdav?.enabled ?? false,
    openApiEnabled: d.open_api?.enabled ?? false,
    mcpEnabled: d.mcp?.enabled ?? false,
    // 文件名检索建议开关：分词关闭时后端不下发建议，前端也不再请求
    searchSuggestEnabled: d.search?.suggest_enabled ?? true,
    urlUploadEnabled: d.upload?.url_upload?.enabled ?? false,
    allowRegistration: d.account?.allow_registration ?? false,
    requireLogin: d.account?.require_login ?? false,
    anonymousUsername: d.webdav?.public_username || d.account?.anonymous?.username || '',
    captchaMode: d.account?.captcha?.mode ?? 'disabled',
    captchaTriggerAfter: d.account?.captcha?.trigger_after ?? 3,
    // 服务端按当前 IP 判定的是否需要验证码，用作登录页初始值；验证码错误时再动态置位
    captchaRequired: d.account?.captcha?.required ?? false,
    // 用户名/密码强度策略：所有设密入口据此生成提示与前端校验
    usernamePolicy: d.account?.username_policy ?? null,
    passwordPolicy: d.account?.password_policy ?? null
  })
  store.setConfigLoaded(true)
  // 更新页面标题
  if (d.app?.name) {
    document.title = d.app.name
  }
  // 同步浏览器 favicon（后端已按自定义图渲染 HTML 占位符，此处覆盖运行时变更）
  applyFavicon(d.app?.favicon_url)
  // 加载预览配置（完整配置才含 preview/mime_table；最小配置下为 no-op）
  loadPreviewConfig(d)
}

// applyFavicon 把自定义 favicon 写入 <link rel="icon">；未配置时回落到 /branding/favicon
// （该地址由服务端按配置重定向到内置图标）。
function applyFavicon(url) {
  const href = url || '/branding/favicon'
  let link = document.querySelector('link[rel~="icon"]')
  if (!link) {
    link = document.createElement('link')
    link.rel = 'icon'
    document.head.appendChild(link)
  }
  if (link.getAttribute('href') !== href) {
    link.setAttribute('href', href)
  }
}

// 当前已知的登录态基线，用于判断 auth:changed 是否代表登录态真实翻转
let knownLoggedIn = false

// 处理登录态变化：只有「未登录 → 已登录」这一方向才需要补齐完整配置。
// 凭证失效时拦截器会先清本地标记再派发事件，若无条件刷新会形成
// 「401 → 派发 → 再请求 → 又 401」的请求风暴；登出本身也不必刷新：
// 强制登录下用户随即被送到登录页，非强制登录下保留既有配置即可。
function handleAuthChanged() {
  const loggedIn = AuthApi.isLoggedIn()
  const promoted = loggedIn && !knownLoggedIn
  knownLoggedIn = loggedIn
  if (promoted) scheduleLoadFullConfig()
}

// 加载完整运行时配置（业务配置 + 共享目录）：仅在已登录时调用。
// 登录前 store 里是最小字段集，登录成功后需补齐私有存储/临时文件/上传/
// FTP/WebDAV/OpenAPI/预览等配置；强制登录下登出后调用可让 store 退回最小集。
// 挂载后补全与 auth:changed 监听可能同时触发，用同一个在途 Promise 去重。
let fullConfigPromise = null
async function loadFullConfig() {
  if (fullConfigPromise) return fullConfigPromise
  fullConfigPromise = (async () => {
    try {
      const res = await SystemApi.getConfig()
      if (res?.data) applyConfig(res.data)
    } catch (e) {
      // 失败不阻断登录后的页面跳转，后续业务接口仍会各自校验登录态
      console.error('加载完整配置失败:', e)
    } finally {
      fullConfigPromise = null
    }
  })()
  return fullConfigPromise
}

// 完整配置刷新的 1s 节流：多个组件几乎同时派发 auth:changed 时合并为一次请求
let lastFullConfigAt = 0
let fullConfigThrottleTimer = null
function scheduleLoadFullConfig() {
  const wait = 1000 - (Date.now() - lastFullConfigAt)
  if (wait <= 0) {
    lastFullConfigAt = Date.now()
    loadFullConfig()
    return
  }
  if (fullConfigThrottleTimer) return
  fullConfigThrottleTimer = setTimeout(() => {
    fullConfigThrottleTimer = null
    lastFullConfigAt = Date.now()
    loadFullConfig()
  }, wait)
}

// 初始化匿名身份标识
function initAnonymousId() {
  if (!localStorage.getItem('anonymous_id')) {
    const id = crypto.randomUUID ? crypto.randomUUID() : 'xxxxxxxx-xxxx-4xxx-yxxx-xxxxxxxxxxxx'.replace(/[xy]/g, (c) => {
      const r = (Math.random() * 16) | 0
      return (c === 'x' ? r : (r & 0x3) | 0x8).toString(16)
    })
    localStorage.setItem('anonymous_id', id)
  }
}

// 启动时验证服务器端登录态（HttpOnly Cookie 承载），并恢复前端登录状态。
// 与 lite 共享同一 Cookie 会话：lite 端登录后打开 Vue 页也能感知登录。
async function validateTokenOnServer() {
  try {
    const data = await AuthApi.getUserInfo()
    if (data.success && data.data) {
      // 后端以 Cookie 放行 → 恢复前端登录态（lite 端 Cookie 登录后打开 Vue 页的场景）
      const userData = data.data
      AuthApi.restoreSession(userData)
      store.setAuthenticated(true)
      if (userData.role) {
        localStorage.setItem('userRole', userData.role)
      }
      // 先同步登录态基线再派发事件：本次恢复的完整配置由调用方紧接着加载，
      // 监听器不应把同一次变化再当成「新的翻转」重复请求
      knownLoggedIn = true
      window.dispatchEvent(new CustomEvent('auth:changed'))
      // 管理员完成外部身份绑定后，未重新登录的会话在下次进入页面时也提示一次
      promptIdentityNotice(userData.identity_notice_pending, userData.identity_notice_provider)
    } else {
      clearStaleAuth()
    }
    // 若服务端刷新了 token，response_wrapper 中间件会同步更新 Cookie，
    // 无需前端额外处理 local token
  } catch (e) {
    // 认证错误（401/403，无 Cookie 或失效）：清除本地残留的登录态。
    // 拦截器拒绝的是 AppError（无 response 字段），按 category === 'auth' 判断。
    if (e instanceof AppError && e.category === ErrorCategory.AUTH) {
      clearStaleAuth()
      return
    }
    // 网络错误（无响应）：后端不可用，保持当前状态，不打扰用户
    if (e && e.response) {
      // 后端已响应但既非认证错误也非 2xx：记录但不打扰用户
      console.error('验证登录态失败:', e)
    } else {
      console.error('验证登录态失败（网络错误）:', e)
    }
  }
}

// 清除本地失效身份信息，并通知界面刷新登录态（不弹提示）
function clearStaleAuth() {
  AuthApi.clearAuth()
  localStorage.removeItem('userRole')
  store.setAuthenticated(false)
  window.dispatchEvent(new CustomEvent('auth:changed'))
}
