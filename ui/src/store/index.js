import { reactive, readonly } from 'vue'
import { useToast } from '@/composables/useToast'
import { FileApi, AdminApi, SearchApi, AuthApi, SecurityApi, SystemApi } from '@/api'
import { compareFileNames } from '@/utils'
import { ErrorCode } from '@/utils/error'
import router from '@/router'

// 检查是否有保存的登录状态（登录凭证由后端 HttpOnly Cookie 承载，
// 本地 token/uuid/username 仅作为界面登录态的标志，供 isLoggedIn 等判断）

// Toast 实例
const toast = useToast()

// 应用状态
const state = reactive({
  // 用户信息
  user: {
    authenticated: AuthApi.isLoggedIn(),
    name: localStorage.getItem('username') || '',
    avatar: '',
    token: localStorage.getItem('token') || ''
  },

  // 系统配置
  config: {
    appName: '',
    // 自定义站点 logo / favicon 地址（空串表示使用内置默认图）
    logoUrl: '',
    faviconUrl: '',
    version: '',
    privateStorageEnabled: false,
    tempFilesEnabled: false,
    ftpEnabled: false,
    ftpPort: null,
    webdavEnabled: false,
    openApiEnabled: false,
    // MCP 服务开关（仅影响帮助入口展示；端点鉴权全部复用 Open API）
    mcpEnabled: false,
    searchSuggestEnabled: true,
    // URL 上传总开关（关闭时上传面板不显示「从 URL 上传」）
    urlUploadEnabled: false,
    allowRegistration: false,
    requireLogin: false,
    anonymousUsername: '',
    // 登录/注册图形验证码：mode 为服务端配置（disabled/always/after_n），
    // triggerAfter 为「失败 n 次后开启」阈值，required 为当前 IP 是否必须输入验证码
    captchaMode: 'disabled',
    captchaTriggerAfter: 3,
    captchaRequired: false,
    // 用户名/密码强度策略（后端 /options 下发，未加载时为 null，由工具函数回落默认值）
    usernamePolicy: null,
    passwordPolicy: null
  },

  // 配置是否已从后端成功加载（成功后为 true；失败时后端被视为异常，配置不可信）
  configLoaded: false,

  // 启动级错误：配置/初始化请求失败时置 true，不再渲染正常应用
  startupError: false,

  // 当前浏览路径
  currentPath: '/',

  // 文件列表
  fileList: [],

  // 加载状态
  loading: false,

  // 面包屑导航
  breadcrumb: [],

  // 消息提示（保留兼容性，逐步迁移）
  message: {
    text: '',
    type: '' // info, success, warning, error
  },

  // 搜索状态
  searchState: {
    isSearching: false,
    isCompleted: false,
    query: '',
    searchTime: 0
  },

  // 是否存在活跃的 URL 下载任务（用于切换路由时避免误中断轮询）
  activeUrlTasks: false,

  // 健康检查结果（由 App.vue 启动时统一拉取一次，供页脚等组件复用，避免重复请求）
  health: null,

  // 未读安全事件总数（侧边栏菜单角标，标记已读后需全局同步）
  securityUnread: 0,

  // 未读高危安全事件数（安全事件统计卡片使用，同一次请求一并下发）
  securityUnreadHigh: 0,

  // 最近未读安全事件（登录后强提醒弹窗使用）
  securityUnreadRecent: [],

  // 未读安全事件汇总是否拉取失败（失败时页面展示「未知」而非「0」）
  securityUnreadError: false,

  // 未读消息总数（消息中心角标，标记已读后需全局同步）
  messageUnread: 0
})

// 状态变更方法
const mutations = {
  // 设置用户信息
  setUser(user) {
    state.user = { ...state.user, ...user }
  },

  // 设置认证状态
  setAuthenticated(authenticated) {
    state.user.authenticated = authenticated
  },

  // 设置应用配置
  setConfig(config) {
    state.config = { ...state.config, ...config }
  },

  // 标记配置是否已从后端成功加载
  setConfigLoaded(loaded) {
    state.configLoaded = loaded
  },

  // 设置启动级错误状态（后端不可用）
  setStartupError(value) {
    state.startupError = value
  },

  // 设置文件列表
  setLoading(loading) {
    state.loading = loading
  },

  setFileList(files) {
    if (!Array.isArray(files)) {
      files = []
    }
    // 排序：文件夹在前，文件在后，按名称排序（英文在中文前）
    state.fileList = files.sort((a, b) => {
      const aIsDir = a.type === 'dir' || a.type === 'directory'
      const bIsDir = b.type === 'dir' || b.type === 'directory'
      if (aIsDir && !bIsDir) return -1
      if (!aIsDir && bIsDir) return 1
      return compareFileNames(a.name, b.name)
    })
  },

  // 设置当前路径
  setCurrentPath(path) {
    // 标准化路径分隔符为正斜杠
    const normalizedPath = path.replace(/\\/g, '/')
    state.currentPath = normalizedPath
    // 更新页面标题：显示当前所在的完整路径，便于多标签页区分
    const displayPath = normalizedPath.replace(/^\/+|\/+$/g, '')
    document.title = displayPath
      ? `${displayPath} - ${state.config.appName}`
      : state.config.appName
  },

  // 添加文件到列表
  addFile(file) {
    state.fileList.push(file)
  },

  // 更新文件
  updateFile(oldName, newFile) {
    const index = state.fileList.findIndex(f => f.name === oldName)
    if (index !== -1) {
      state.fileList[index] = newFile
    }
  },

  // 删除文件
  removeFile(fileName) {
    const index = state.fileList.findIndex(f => f.name === fileName)
    if (index !== -1) {
      state.fileList.splice(index, 1)
    }
  },

  // 更新文件备注（同时可缓存 recordId 用于后续编辑）
  setFileNotes(filePath, notes, recordId = null) {
    const index = state.fileList.findIndex(f => f.path === filePath)
    if (index !== -1) {
      const update = { ...state.fileList[index], notes }
      if (recordId != null) {
        update.recordId = recordId
      }
      state.fileList[index] = update
    }
  },

  // 设置面包屑导航
  setBreadcrumb(breadcrumb) {
    state.breadcrumb = breadcrumb
  },

  // 设置消息提示（使用 Toast 显示）
  setMessage(text, type = 'info') {
    state.message.text = text
    state.message.type = type
    // 使用 Toast 显示
    toast.show({ message: text, type })
  },

  // 清除消息提示
  clearMessage() {
    state.message.text = ''
    state.message.type = ''
  },

  // 设置搜索状态
  setSearchState(searching, completed = false, query = '', searchTime = 0) {
    state.searchState.isSearching = searching
    state.searchState.isCompleted = completed
    state.searchState.query = query
    state.searchState.searchTime = searchTime
  },

  // 清除搜索状态
  clearSearchState() {
    state.searchState.isSearching = false
    state.searchState.isCompleted = false
    state.searchState.query = ''
    state.searchState.searchTime = 0
  },

  // 设置活跃任务状态
  setActiveUrlTasks(active) {
    state.activeUrlTasks = active
  },

  // 设置健康检查结果
  setHealth(health) {
    state.health = health || null
  },

  // 设置未读安全事件数
  setSecurityUnread(count) {
    state.securityUnread = Math.max(0, Number(count) || 0)
    // 清零时同步清理高危数与最近事件，避免角标已清空但提醒仍残留
    if (state.securityUnread === 0) {
      state.securityUnreadHigh = 0
      state.securityUnreadRecent = []
    }
  },

  // 一次性写入未读安全事件汇总（总数/高危数/最近事件）
  setSecurityUnreadSummary(data) {
    const total = Math.max(0, Number(data?.total) || 0)
    state.securityUnread = total
    state.securityUnreadHigh = total === 0 ? 0 : Math.max(0, Number(data?.high) || 0)
    state.securityUnreadRecent = total === 0 ? [] : (Array.isArray(data?.recent) ? data.recent : [])
    state.securityUnreadError = false
  },

  // 标记未读安全事件汇总拉取失败（页面据此展示「未知」而非「0」）
  setSecurityUnreadError(value) {
    state.securityUnreadError = !!value
  },

  // 设置未读消息数（消息中心角标）
  setMessageUnread(count) {
    state.messageUnread = Math.max(0, Number(count) || 0)
  }
}

// 搜索请求序号（searchFiles / adminSearchFiles 共用）：过期响应直接丢弃
let searchSeq = 0

// 未读安全事件汇总的在途请求（并发调用复用之）
let securityUnreadPending = null

// 健康检查的在途请求（App.vue 与页脚都会兜底拉取，并发时复用同一次请求）
let healthPending = null

// 异步操作方法
const actions = {
  // 初始化应用
  async initialize() {
    try {
      // 设置默认面包屑
      mutations.setBreadcrumb([{ name: '文件', path: '/' }])
    } catch (error) {
      console.error('初始化应用失败:', error)
    }
  },

  // 验证登录状态（由 main.js 启动时请求服务器以 Cookie 验证，此处仅做本地检查）。
  // 登录凭证由后端 HttpOnly Cookie 承载，本地是否有 token 标志即代表前端登录态；
  // 无需本地解析 JWT（Cookie 失效时后端会以 401 反馈并通过响应拦截器清理本地状态）。
  async validateAuth() {
    const authenticated = AuthApi.isLoggedIn()
    mutations.setAuthenticated(authenticated)
    return authenticated
  },

  // 拉取未读安全事件汇总（总数/高危数/最近事件）。
  // 全局仅此一处请求入口：AdminLayout 负责轮询，其他页面/组件读取同一份状态。
  // 并发调用（如进入安全事件页时布局与页面同时触发）复用同一个在途请求，避免重复打后端。
  // options 透传给接口：后台轮询传 { silent: true } 跳过顶部全局进度条。
  async loadSecurityUnread(options = {}) {
    if (securityUnreadPending) return securityUnreadPending
    const task = (async () => {
      try {
        const res = await SecurityApi.unreadSummary(options)
        if (res?.success && res.data) {
          mutations.setSecurityUnreadSummary(res.data)
          return res.data
        }
        mutations.setSecurityUnreadError(true)
      } catch (e) {
        // 拉取失败保留上次数值，同时标记未知，避免页面把失败显示成 0
        mutations.setSecurityUnreadError(true)
      }
      return null
    })()
    securityUnreadPending = task
    task.finally(() => {
      if (securityUnreadPending === task) securityUnreadPending = null
    })
    return task
  },

  // 拉取服务健康状态。全局仅此一处请求入口（App.vue 启动时调用，页脚只在
  // store 尚无数据时兜底），并发调用复用同一个在途请求，避免 /health 重复请求。
  async loadHealth(options = {}) {
    if (healthPending) return healthPending
    const task = (async () => {
      const res = await SystemApi.health(options)
      if (res?.success && res.data) {
        mutations.setHealth(res.data)
        return res.data
      }
      return null
    })()
    healthPending = task
    task.finally(() => {
      if (healthPending === task) healthPending = null
    })
    return task
  },

  // 加载文件列表
  async loadFileList(path = '') {
    try {
      mutations.setLoading(true)
      // 转换路径格式：空或 "/" 转为空传给 API，API 会列出所有根目录
      const apiPath = path === '/' ? '' : path

      // 错误提示由下方 catch 统一给出，跳过全局提示避免重复
      const result = await FileApi.list(apiPath, { skipGlobalError: true })

      if (result.success && result.data) {
        mutations.setFileList(result.data)
        mutations.setCurrentPath(path)
        mutations.clearMessage()

        // 面包屑只在加载成功后更新，避免把不存在的目录显示成有效路径
        if (path === '' || path === '/') {
          mutations.setBreadcrumb([{ name: '文件', path: '/' }])
        } else {
          // 构建面包屑：文件 > 一级 > 二级 > ... > 当前目录
          const parts = path.replace(/^\//, '').split('/')
          const breadcrumbItems = [{ name: '文件', path: '/' }]
          for (let i = 0; i < parts.length; i++) {
            const itemPath = '/' + parts.slice(0, i + 1).join('/')
            breadcrumbItems.push({ name: parts[i], path: itemPath })
          }
          mutations.setBreadcrumb(breadcrumbItems)
        }
      } else {
        toast.error(result.message || '加载文件列表失败')
      }
    } catch (error) {
      // 目录不存在：明确提示并返回首页，避免停在“目录为空”的假象上。
      // 用 replace 而非 push，防止浏览器「后退」回到不存在的地址后重复触发。
      if (error?.code === ErrorCode.NOT_FOUND) {
        // 根目录本身也不存在时无处可退，只提示不跳转
        if (path && path !== '/') {
          toast.error(`目录「${path}」不存在，已返回首页`)
          router.replace('/files')
        } else {
          toast.error('文件列表加载失败：根目录不存在')
        }
      } else {
        toast.error(error?.message || '加载文件列表失败')
      }
    } finally {
      mutations.setLoading(false)
    }
  },

  // 搜索文件
  async searchFiles(query) {
    if (!query.trim()) {
      toast.warning('请输入搜索关键词')
      return
    }

    const startTime = Date.now()
    const seq = ++searchSeq

    mutations.setLoading(true)
    // 新结果到达前保留旧列表，避免闪空白
    mutations.setSearchState(true, false, query)

    try {
      const result = await SearchApi.search(query)
      if (seq !== searchSeq) return

      if (result.success && result.data) {
        mutations.setFileList(result.data)
        mutations.setSearchState(false, true, query, Date.now() - startTime)
      } else {
        toast.error(result.message || '搜索失败')
        mutations.setSearchState(false, false, query)
      }
    } catch (error) {
      if (seq !== searchSeq) return
      toast.error('搜索失败')
      mutations.setSearchState(false, false, query)
    } finally {
      if (seq === searchSeq) mutations.setLoading(false)
    }
  },

  // 管理页面搜索（不记录历史）
  async adminSearchFiles(query) {
    if (!query.trim()) {
      toast.warning('请输入搜索关键词')
      return
    }

    const startTime = Date.now()
    const seq = ++searchSeq

    mutations.setLoading(true)
    // 新结果到达前保留旧列表，避免闪空白
    mutations.setSearchState(true, false, query)

    try {
      const result = await AdminApi.search(query)
      if (seq !== searchSeq) return

      if (result.success && result.data) {
        mutations.setFileList(result.data)
        mutations.setSearchState(false, true, query, Date.now() - startTime)
      } else {
        toast.error(result.message || '搜索失败')
        mutations.setSearchState(false, false, query)
      }
    } catch (error) {
      if (seq !== searchSeq) return
      toast.error('搜索失败')
      mutations.setSearchState(false, false, query)
    } finally {
      if (seq === searchSeq) mutations.setLoading(false)
    }
  }
}

// 创建actions对象
const storeActions = { ...actions }

// 导出只读状态和方法
export default {
  state: readonly(state),
  ...mutations,
  actions: storeActions
}
