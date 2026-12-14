<template>
  <div class="settings-view page-container">
    <div class="header-section">
      <div class="header-left">
        <h2>系统设置</h2>
        <p class="description">管理系统配置和参数调整</p>
      </div>
      <div class="header-right">
        <div class="dirty-tip dirty-tip--chip" v-if="isDirty" @click="openChanges">
          <span class="dot"></span>有未保存的更改（{{ dirtyKeys.length }} 个分组）
          <span class="dirty-link">查看更改</span>
        </div>
      </div>
    </div>

    <div class="settings-body">
      <!-- 侧栏分节导航 -->
      <aside class="settings-sider" :class="{ collapsed }">
        <!-- <button class="sider-toggle" :title="collapsed ? '展开导航' : '收起导航'" @click="collapsed = !collapsed">
          <el-icon><component :is="collapsed ? Expand : Fold" /></el-icon>
        </button> -->
        <el-menu
          :default-active="activePanel"
          :collapse="collapsed"
          :collapse-transition="false"
          class="settings-menu"
          @select="handleSelect"
        >
          <template v-for="group in navGroups" :key="group.title">
            <div class="menu-group-title" v-if="!collapsed">{{ group.title }}</div>
            <el-menu-item v-for="item in group.items" :key="item.key" :index="item.key">
              <el-icon><component :is="item.icon" /></el-icon>
              <template #title>
                <span class="menu-item-label">{{ item.label }}</span>
              </template>
            </el-menu-item>
          </template>
        </el-menu>
      </aside>

      <!-- 内容面板 -->
      <div class="settings-content">
        <el-skeleton v-if="!settingsLoaded && !settingsLoadError" :rows="8" animated style="padding: 24px;" />
        <el-empty v-else-if="settingsLoadError" description="配置加载失败，请稍后重试">
          <el-button type="primary" @click="loadSettings">重新加载</el-button>
        </el-empty>
        <transition v-else name="panel-fade" mode="out-in">
          <keep-alive>
            <component :is="currentComponent" :key="activePanel" :settings="settings" />
          </keep-alive>
        </transition>
      </div>
    </div>

    <div class="actions-bar">
      <div class="actions-inner">
        <div class="actions-status">
          <template v-if="isDirty"><span class="dot warning"></span>当前有未保存的更改</template>
        </div>
        <div class="actions-btns">
          <el-button :disabled="!settingsLoaded || !isDirty" @click="openChanges">
            查看更改{{ dirtyKeys.length ? `（${dirtyKeys.length} 个分组）` : '' }}
          </el-button>
          <el-button :disabled="!settingsLoaded || !isDirty" @click="handleReset">重置</el-button>
          <el-button type="primary" :loading="saving" :disabled="!settingsLoaded || !isDirty" @click="saveSettings">
            保存配置{{ isDirty ? '' : ' ✓' }}
          </el-button>
        </div>
      </div>
    </div>

    <SettingsChangesDrawer v-model="showChanges" :changes="changeList" @navigate="handleNavigateToPanel" />
  </div>
</template>

<script setup>
import { ref, reactive, shallowRef, computed, defineAsyncComponent, onMounted } from 'vue'
import { ElMessage, ElMessageBox } from 'element-plus'
import { onBeforeRouteLeave } from 'vue-router'
import { Setting, FolderOpened, Files, UploadFilled, Cpu, PictureRounded, Coin, Lock, Key, Expand, Fold } from '@element-plus/icons-vue'
import { NumberUtils } from '@/utils'
import { ConfigApi, SystemApi } from '@/api'
import store from '@/store'
import SettingsChangesDrawer from './settings/SettingsChangesDrawer.vue'
import { diffSettings } from './settings/useSettingsDiff'
import { formatToUnit } from './settings/useSettingsUtils'

const message = ElMessage

// 预览分组键列表（UI 结构，与后端分组定义一一对应）；
// 生效值与默认值均以后端为唯一来源，前端不内置默认表
const PREVIEW_GROUP_KEYS = ['image', 'text', 'audio', 'video', 'document', 'custom']

// normalizePreviewGroups 将后端预览分组配置归一化为设置页结构：
// 后端 config 接口输出的是已解析默认值的生效配置，前端直接展示；文本组大小解析为字节数值。
const normalizePreviewGroups = (cfgGroups) => {
  const groups = {}
  for (const name of PREVIEW_GROUP_KEYS) {
    const src = cfgGroups?.[name] || {}
    groups[name] = {
      enabled: src.enabled === true,
      mimes: src.mimes ?? '',
      exts: src.exts ?? ''
    }
  }
  groups.text.maxInlineSize = NumberUtils.parseFileSize(cfgGroups?.text?.max_inline_size || '1M')
  groups.text.textChunkSize = NumberUtils.parseFileSize(cfgGroups?.text?.text_chunk_size || '100K')
  return groups
}

// buildPreviewPayload 组装预览提交 payload：分组开关与列表原样提交，
// 文本组大小转为单位字符串（后端按 1M/100K 格式解析）。
const buildPreviewPayload = () => {
  const groups = {}
  for (const [name, g] of Object.entries(settings.preview.groups)) {
    const item = { enabled: g.enabled, mimes: g.mimes, exts: g.exts }
    if (name === 'text') {
      item.max_inline_size = formatToUnit(g.maxInlineSize)
      item.text_chunk_size = formatToUnit(g.textChunkSize)
    }
    groups[name] = item
  }
  return { enabled: settings.preview.enabled, groups }
}

const saving = ref(false)
const activePanel = shallowRef('appInfo')
const collapsed = ref(false)
// 变更预览抽屉开关
const showChanges = ref(false)
// 配置是否已从后端加载成功；成功前不渲染表单面板，避免以默认值冒充真实配置
const settingsLoaded = ref(false)
const settingsLoadError = ref(false)

// 侧栏分节分组：基础 / 服务存储 / 预览类型 / 数据安全（webhook/mime/resource 已迁至「系统管理」独立页）
const navGroups = [
  {
    title: '基础信息',
    items: [
      { key: 'appInfo', label: '应用与共享目录', icon: Setting },
      { key: 'filesQuota', label: '私有与临时文件', icon: FolderOpened },
      { key: 'upload', label: '上传配置', icon: UploadFilled }
    ]
  },
  {
    title: '服务与存储',
    items: [
      { key: 'service', label: '服务配置', icon: Cpu },
      { key: 'storage', label: '存储与索引', icon: Files }
    ]
  },
  {
    title: '预览与类型',
    items: [
      { key: 'preview', label: '预览配置', icon: PictureRounded }
    ]
  },
  {
    title: '数据与安全',
    items: [
      { key: 'database', label: '数据库', icon: Coin },
      { key: 'access', label: '访问控制', icon: Lock },
      { key: 'auth', label: '身份认证', icon: Key }
    ]
  }
]

// 分区组件异步加载：每个分区独立成 chunk，首屏只加载当前面板
const SettingsAppInfo = defineAsyncComponent(() => import('./settings/SettingsAppInfo.vue'))
const SettingsFilesQuota = defineAsyncComponent(() => import('./settings/SettingsFilesQuota.vue'))
const SettingsUploadConfig = defineAsyncComponent(() => import('./settings/SettingsUploadConfig.vue'))
const SettingsService = defineAsyncComponent(() => import('./settings/SettingsService.vue'))
const SettingsStorage = defineAsyncComponent(() => import('./settings/SettingsStorage.vue'))
const SettingsPreview = defineAsyncComponent(() => import('./settings/SettingsPreview.vue'))
const SettingsDatabase = defineAsyncComponent(() => import('./settings/SettingsDatabase.vue'))
const SettingsAccess = defineAsyncComponent(() => import('./settings/SettingsAccess.vue'))
const SettingsAuth = defineAsyncComponent(() => import('./settings/SettingsAuth.vue'))

const panelMap = {
  appInfo: SettingsAppInfo,
  filesQuota: SettingsFilesQuota,
  upload: SettingsUploadConfig,
  service: SettingsService,
  storage: SettingsStorage,
  preview: SettingsPreview,
  database: SettingsDatabase,
  access: SettingsAccess,
  auth: SettingsAuth
}

const currentComponent = computed(() => panelMap[activePanel.value])

// 脏标记：以 settings 各顶层节的基线快照为基准，判断是否存在未保存更改。
// 基线在 markClean 时做一次深拷贝，脏判断逐字段做引用比较，不再每次击键 JSON.stringify 全量配置。
const baseline = shallowRef(null)
// 变更明细惰性计算：仅在打开变更抽屉时计算一次，避免逐键全量 diff
const changeList = ref([])

// 剔除以下划线开头的 UI 临时字段后序列化（仅用于建立分节基线与生成变更明细）
const serialize = (v) => JSON.stringify(v, (key, value) => (key.startsWith('_') ? undefined : value))

// 深拷贝配置（同时剔除 `_` 前缀的 UI 临时字段），仅在 markClean 时执行一次
const cloneSettings = (v) => {
  if (Array.isArray(v)) return v.map(cloneSettings)
  if (v && typeof v === 'object') {
    const out = {}
    for (const k of Object.keys(v)) {
      if (k.startsWith('_')) continue
      out[k] = cloneSettings(v[k])
    }
    return out
  }
  return v
}

// 逐层比较当前值与基线值：标量直接用 !== 判断，数组/普通对象比较键集合与子值（递归），不做序列化
const hasShallowChange = (cur, base) => {
  if (Object.is(cur, base)) return false
  if (Array.isArray(cur) || Array.isArray(base)) {
    if (!Array.isArray(cur) || !Array.isArray(base) || cur.length !== base.length) return true
    for (let i = 0; i < cur.length; i++) {
      if (hasShallowChange(cur[i], base[i])) return true
    }
    return false
  }
  if (cur && base && typeof cur === 'object' && typeof base === 'object') {
    const curKeys = Object.keys(cur).filter(k => !k.startsWith('_'))
    const baseKeys = Object.keys(base).filter(k => !k.startsWith('_'))
    if (curKeys.length !== baseKeys.length) return true
    for (const k of curKeys) {
      if (!Object.prototype.hasOwnProperty.call(base, k)) return true
      if (hasShallowChange(cur[k], base[k])) return true
    }
    return false
  }
  return true
}

// 指定顶层节是否相对基线发生变化；基线尚未建立时视为无脏数据
const sectionDirty = (key) => {
  const base = baseline.value
  if (!base) return false
  if (!Object.prototype.hasOwnProperty.call(base, key)) return true
  return hasShallowChange(settings[key], base[key])
}
// 脏分组 = 当前/基线两侧出现过的顶层节中发生变化者（覆盖新增与删除的节）
const dirtyKeys = computed(() => {
  const base = baseline.value
  if (!base) return []
  const keys = new Set([...Object.keys(settings), ...Object.keys(base)])
  return [...keys].filter(k => !k.startsWith('_') && sectionDirty(k))
})
const isDirty = computed(() => dirtyKeys.value.length > 0)

// 计算变更明细（惰性触发：打开变更抽屉 / 保存前）
const computeChanges = () => {
  if (baseline.value) {
    try {
      changeList.value = diffSettings(JSON.parse(serialize(settings)), JSON.parse(serialize(baseline.value)))
    } catch (e) {
      console.error('生成设置变更明细失败', e)
      changeList.value = []
    }
  } else {
    changeList.value = []
  }
}

// 打开变更抽屉：先计算一次差异明细
const openChanges = () => {
  computeChanges()
  showChanges.value = true
}

// 各顶层配置节的基线序列化值，供保存时增量 diff：仅提交发生变化的配置节
const baselineSections = shallowRef(null)

// 保存原始服务器/数据库配置用于变更检测与危险操作确认
const originalServerConfig = ref(null)
const originalDatabaseDriver = ref('')

const settings = reactive({
  appName: '',
  // 自定义站点 logo / favicon 地址：上传即生效（接口自己写盘），只用于预览。
  // 以 `_` 前缀声明为 UI 临时字段，不参与脏标记与保存提交。
  _logoUrl: '',
  _faviconUrl: '',
  account: {
    anonymous: { username: 'public' },
    reservedUsernames: [],
    allowRegistration: false,
    requireLogin: false,
    captcha: { mode: 'disabled', triggerAfter: 3 },
    usernamePolicy: { minLength: 3, maxLength: 32, charset: 'alnum_cjk' },
    passwordPolicy: {
      minLength: 8,
      maxLength: 128,
      requireUppercase: false,
      requireLowercase: false,
      requireDigit: false,
      requireSpecial: false,
      forbidUsername: false
    }
  },
  server: {
    host: '0.0.0.0',
    http: { enabled: true, port: 8080 },
    https: { enabled: false, port: 8443 },
    ftp: { enabled: false, port: 21, passivePortStart: 2122, passivePortEnd: 2221 },
    ftps: { enabled: false, port: 990 },
    webdav: { enabled: false },
    tls: { certFile: '', keyFile: '' }
  },
  database: {
    driver: 'sqlite',
    dsn: '',
    mysqlHost: 'localhost',
    mysqlPort: 3306,
    mysqlUser: 'root',
    mysqlPassword: '',
    mysqlDatabase: 'fuzhan',
    postgresHost: 'localhost',
    postgresPort: 5432,
    postgresUser: 'postgres',
    postgresPassword: '',
    postgresDatabase: 'fuzhan',
  },
  rootDirs: [],
  allowedExtensions: [],
  storageBackend: {
    backend: 'local',
    s3: { endpoint: '', accessKey: '', secretKey: '', bucket: '', region: '', useSSL: false },
    oss: { endpoint: '', accessKey: '', secretKey: '', bucket: '' },
    webdav: { url: '', username: '', password: '' },
    alert: {
      enabled: false,
      thresholdPercent: 85,
      checkIntervalMinutes: 10,
      cooldownMinutes: 120,
      webEnabled: true,
      webhookEnabled: false,
      emailEnabled: false,
      emailRecipients: [],
      smtp: { host: '', port: 587, username: '', password: '', from: '', tlsMode: 'starttls' }
    }
  },
  privateFiles: {
    enabled: false,
    path: ''
  },
  privateQuotaGlobal: 0,
  privateQuotaUser: 0,
  upload: {
    chunkSize: 10485760,
    maxFileSize: 17179869184,
    urlUpload: { enabled: false, allowedIPRanges: [], insecureSkipVerify: false, maxConcurrent: 2, maxRetries: 3 },
    rateLimit: { windowMinutes: 1, maxRequests: 0 }
  },
  download: {
    rateLimit: { windowMinutes: 1, maxRequests: 0, lockAfter: 0, lockMinutes: 10 }
  },
  tempFiles: {
    enabled: true,
    path: '',
    defaultExpireDays: 7,
    deleteOnDownload: true
  },
  tempFilesQuotaGlobal: 0,
  tempFilesQuotaPerIP: 0,
  preview: {
    enabled: true,
    groups: normalizePreviewGroups(null)
  },
  openApi: {
    enabled: false,
    ipAccessMode: 'none',
    ipWhitelist: '',
    ipBlacklist: '',
    domainWhitelist: '',
    rateLimitEnabled: true,
    requestsPerMinute: 60
  },
  security: {
    trustProxy: false,
    allowedOrigins: []
  },
  ddos: {
    enabled: true,
    windowSeconds: 10,
    maxRequests: 200,
    authMaxRequests: 0,
    cooldownMinutes: 10
  },
  index: {
    segmenter: 'zh_s'
  },
  auth: {
    identityConflictMode: 'self_service',
    ldap: {
      enabled: false,
      host: '',
      port: 389,
      useSSL: false,
      baseDN: '',
      bindDN: '',
      bindPassword: '',
      userFilter: '',
      usernameAttribute: '',
      insecureSkipVerify: false
    },
    oauth2: {
      enabled: false,
      providerName: '',
      clientId: '',
      clientSecret: '',
      authUrl: '',
      tokenUrl: '',
      userInfoUrl: '',
      issuer: '',
      scopes: [],
      redirectUrl: '',
      usernameClaim: '',
      displayNameClaim: '',
      emailClaim: '',
      insecureSkipVerify: false
    }
  }
})

// 解析 MySQL DSN
const parseMysqlDsn = (dsn) => {
  const match = dsn.match(/([^:@]+):([^@]*)@tcp\(([^:]+):(\d+)\)\/([^?]+)/)
  if (match) {
    settings.database.mysqlUser = match[1]
    settings.database.mysqlPassword = match[2]
    settings.database.mysqlHost = match[3]
    settings.database.mysqlPort = parseInt(match[4])
    settings.database.mysqlDatabase = match[5]
  }
}

// 解析 PostgreSQL DSN
const parsePostgresDsn = (dsn) => {
  const getParam = (str, key) => {
    const match = str.match(new RegExp(`${key}=(\\S+)`))
    return match ? match[1] : ''
  }
  settings.database.postgresHost = getParam(dsn, 'host') || 'localhost'
  settings.database.postgresPort = parseInt(getParam(dsn, 'port')) || 5432
  settings.database.postgresUser = getParam(dsn, 'user') || 'postgres'
  settings.database.postgresPassword = getParam(dsn, 'password')
  settings.database.postgresDatabase = getParam(dsn, 'dbname') || 'fuzhan'
}

// 构建 MySQL DSN
const buildMysqlDsn = () => {
  const { mysqlHost, mysqlPort, mysqlUser, mysqlPassword, mysqlDatabase } = settings.database
  const passwordPart = mysqlPassword ? `${mysqlPassword}@` : '@'
  return `${mysqlUser}:${passwordPart}tcp(${mysqlHost}:${mysqlPort})/${mysqlDatabase}`
}

// 构建 PostgreSQL DSN
const buildPostgresDsn = () => {
  const { postgresHost, postgresPort, postgresUser, postgresPassword, postgresDatabase } = settings.database
  const parts = [
    `host=${postgresHost}`,
    `port=${postgresPort}`,
    `user=${postgresUser}`,
    `dbname=${postgresDatabase}`
  ]
  if (postgresPassword) {
    parts.push(`password=${postgresPassword}`)
  }
  return parts.join(' ')
}

const loadSettings = async () => {
  settingsLoadError.value = false
  try {
    const data = await ConfigApi.get()
    if (data.success && data.data) {
      const cfg = data.data
      settings.appName = cfg.app?.name || ''
      settings._logoUrl = cfg.app?.logo_url || ''
      settings._faviconUrl = cfg.app?.favicon_url || ''
      settings.server.host = cfg.server?.host || '0.0.0.0'
      settings.server.http = {
        enabled: cfg.server?.http?.enabled ?? true,
        port: cfg.server?.http?.port || 8080
      }
      settings.server.https = {
        enabled: cfg.server?.https?.enabled ?? false,
        port: cfg.server?.https?.port || 8443
      }
      settings.server.ftp = {
        enabled: cfg.server?.ftp?.enabled ?? false,
        port: cfg.server?.ftp?.port || 21,
        passivePortStart: cfg.server?.ftp?.passive_port_start || 2122,
        passivePortEnd: cfg.server?.ftp?.passive_port_end || 2221
      }
      settings.server.ftps = {
        enabled: cfg.server?.ftps?.enabled ?? false,
        port: cfg.server?.ftps?.port || 990
      }
      settings.account = {
        anonymous: { username: cfg.account?.anonymous?.username || 'public' },
        reservedUsernames: cfg.account?.reserved_usernames || [],
        allowRegistration: cfg.account?.allow_registration ?? false,
        requireLogin: cfg.account?.require_login ?? false,
        captcha: {
          mode: cfg.account?.captcha?.mode || 'disabled',
          triggerAfter: cfg.account?.captcha?.trigger_after ?? 3
        },
        usernamePolicy: {
          minLength: cfg.account?.username_policy?.min_length ?? 3,
          maxLength: cfg.account?.username_policy?.max_length ?? 32,
          charset: cfg.account?.username_policy?.charset || 'alnum_cjk'
        },
        passwordPolicy: {
          minLength: cfg.account?.password_policy?.min_length ?? 8,
          maxLength: cfg.account?.password_policy?.max_length ?? 128,
          requireUppercase: cfg.account?.password_policy?.require_uppercase === true,
          requireLowercase: cfg.account?.password_policy?.require_lowercase === true,
          requireDigit: cfg.account?.password_policy?.require_digit === true,
          requireSpecial: cfg.account?.password_policy?.require_special === true,
          forbidUsername: cfg.account?.password_policy?.forbid_username === true
        }
      }
      settings.server.webdav = {
        enabled: cfg.server?.webdav?.enabled ?? false
      }
      settings.database.driver = cfg.database?.driver || 'sqlite'
      settings.database.dsn = cfg.database?.dsn || ''

      if (settings.database.driver === 'mysql' && cfg.database?.dsn) {
        parseMysqlDsn(cfg.database.dsn)
      }
      if (settings.database.driver === 'postgres' && cfg.database?.dsn) {
        parsePostgresDsn(cfg.database.dsn)
      }
      settings.rootDirs = cfg.root_dirs?.map(d => ({
        path: d.full_path,
        name: d.name,
        uploadEnabled: d.upload_enabled !== false,
        overwriteEnabled: d.overwrite_enabled === true,
        renameEnabled: d.rename_enabled === true,
        moveEnabled: d.move_enabled === true,
        deleteEnabled: d.delete_enabled === true
      })) || []
      settings.allowedExtensions = cfg.allowed_extensions || []
      settings.storageBackend = {
        backend: cfg.storage_backend?.backend || 'local',
        s3: {
          endpoint: cfg.storage_backend?.s3?.endpoint || '',
          accessKey: cfg.storage_backend?.s3?.access_key || '',
          secretKey: cfg.storage_backend?.s3?.secret_key || '',
          bucket: cfg.storage_backend?.s3?.bucket || '',
          region: cfg.storage_backend?.s3?.region || '',
          useSSL: cfg.storage_backend?.s3?.use_ssl ?? false
        },
        oss: {
          endpoint: cfg.storage_backend?.oss?.endpoint || '',
          accessKey: cfg.storage_backend?.oss?.access_key || '',
          secretKey: cfg.storage_backend?.oss?.secret_key || '',
          bucket: cfg.storage_backend?.oss?.bucket || ''
        },
        webdav: {
          url: cfg.storage_backend?.webdav?.url || '',
          username: cfg.storage_backend?.webdav?.username || '',
          password: cfg.storage_backend?.webdav?.password || ''
        },
        alert: {
          enabled: cfg.storage_backend?.alert?.enabled ?? false,
          thresholdPercent: cfg.storage_backend?.alert?.threshold_percent ?? 85,
          checkIntervalMinutes: cfg.storage_backend?.alert?.check_interval_minutes ?? 10,
          cooldownMinutes: cfg.storage_backend?.alert?.cooldown_minutes ?? 120,
          webEnabled: cfg.storage_backend?.alert?.web_enabled ?? true,
          webhookEnabled: cfg.storage_backend?.alert?.webhook_enabled ?? false,
          emailEnabled: cfg.storage_backend?.alert?.email_enabled ?? false,
          emailRecipients: cfg.storage_backend?.alert?.email_recipients || [],
          smtp: {
            host: cfg.storage_backend?.alert?.smtp?.host || '',
            port: cfg.storage_backend?.alert?.smtp?.port ?? 587,
            username: cfg.storage_backend?.alert?.smtp?.username || '',
            password: cfg.storage_backend?.alert?.smtp?.password || '',
            from: cfg.storage_backend?.alert?.smtp?.from || '',
            tlsMode: cfg.storage_backend?.alert?.smtp?.tls_mode || 'starttls'
          }
        }
      }

      settings.privateFiles.enabled = cfg.private_files?.enabled ?? false
      settings.privateFiles.path = cfg.private_files?.path || ''
      settings.privateQuotaGlobal = cfg.private_files?.quota_global || 0
      settings.privateQuotaUser = cfg.private_files?.quota_per_user || 0

      settings.tempFiles.enabled = cfg.temp_files?.enabled ?? true
      settings.tempFiles.path = cfg.temp_files?.path || ''
      settings.tempFiles.defaultExpireDays = cfg.temp_files?.default_expire_days || 7
      settings.tempFiles.deleteOnDownload = cfg.temp_files?.delete_on_download ?? true
      settings.tempFilesQuotaGlobal = cfg.temp_files?.quota_global || 0
      settings.tempFilesQuotaPerIP = cfg.temp_files?.quota_per_ip || 0

      settings.upload = {
        chunkSize: cfg.upload?.chunk_size || 10485760,
        maxFileSize: cfg.upload?.max_file_size || 17179869184,
        urlUpload: {
          enabled: cfg.upload?.url_upload?.enabled ?? false,
          allowedIPRanges: cfg.upload?.url_upload?.allowed_ip_ranges || [],
          insecureSkipVerify: cfg.upload?.url_upload?.insecure_skip_verify ?? false,
          maxConcurrent: cfg.upload?.url_upload?.max_concurrent || 2,
          maxRetries: cfg.upload?.url_upload?.max_retries || 3
        },
        rateLimit: {
          windowMinutes: cfg.upload?.rate_limit?.window_minutes || 1,
          maxRequests: cfg.upload?.rate_limit?.max_requests || 0
        }
      }

      settings.download = {
        rateLimit: {
          windowMinutes: cfg.download?.rate_limit?.window_minutes || 1,
          maxRequests: cfg.download?.rate_limit?.max_requests || 0,
          lockAfter: cfg.download?.rate_limit?.lock_after || 0,
          lockMinutes: cfg.download?.rate_limit?.lock_minutes || 10
        }
      }

      settings.preview = {
        enabled: cfg.preview?.enabled ?? true,
        groups: normalizePreviewGroups(cfg.preview?.groups)
      }

      settings.openApi = {
        enabled: cfg.open_api?.enabled ?? false,
        ipAccessMode: cfg.open_api?.ip_access_mode || 'none',
        ipWhitelist: (cfg.open_api?.ip_whitelist || []).join('\n'),
        ipBlacklist: (cfg.open_api?.ip_blacklist || []).join('\n'),
        domainWhitelist: (cfg.open_api?.domain_whitelist || []).join('\n'),
        rateLimitEnabled: cfg.open_api?.rate_limit_enabled ?? true,
        requestsPerMinute: cfg.open_api?.requests_per_minute || 60
      }

      settings.security = {
        trustProxy: cfg.security?.trust_proxy ?? false,
        allowedOrigins: cfg.security?.allowed_origins || []
      }

      settings.ddos = {
        enabled: cfg.ddos?.enabled ?? true,
        windowSeconds: cfg.ddos?.window_seconds || 10,
        maxRequests: cfg.ddos?.max_requests || 200,
        authMaxRequests: cfg.ddos?.auth_max_requests || 0,
        cooldownMinutes: cfg.ddos?.cooldown_minutes || 10
      }

      settings.auth = {
        identityConflictMode: cfg.auth?.identity_conflict_mode || 'self_service',
        ldap: {
          enabled: cfg.auth?.ldap?.enabled ?? false,
          host: cfg.auth?.ldap?.host || '',
          port: cfg.auth?.ldap?.port || 389,
          useSSL: cfg.auth?.ldap?.use_ssl ?? false,
          baseDN: cfg.auth?.ldap?.base_dn || '',
          bindDN: cfg.auth?.ldap?.bind_dn || '',
          bindPassword: cfg.auth?.ldap?.bind_password || '',
          userFilter: cfg.auth?.ldap?.user_filter || '',
          usernameAttribute: cfg.auth?.ldap?.username_attribute || '',
          insecureSkipVerify: cfg.auth?.ldap?.insecure_skip_verify ?? false
        },
        oauth2: {
          enabled: cfg.auth?.oauth2?.enabled ?? false,
          providerName: cfg.auth?.oauth2?.provider_name || '',
          providerId: cfg.auth?.oauth2?.provider_id || '',
          clientId: cfg.auth?.oauth2?.client_id || '',
          clientSecret: cfg.auth?.oauth2?.client_secret || '',
          authUrl: cfg.auth?.oauth2?.auth_url || '',
          tokenUrl: cfg.auth?.oauth2?.token_url || '',
          userInfoUrl: cfg.auth?.oauth2?.user_info_url || '',
          issuer: cfg.auth?.oauth2?.issuer || '',
          scopes: cfg.auth?.oauth2?.scopes || [],
          redirectUrl: cfg.auth?.oauth2?.redirect_url || '',
          usernameClaim: cfg.auth?.oauth2?.username_claim || '',
          displayNameClaim: cfg.auth?.oauth2?.display_name_claim || '',
          emailClaim: cfg.auth?.oauth2?.email_claim || '',
          insecureSkipVerify: cfg.auth?.oauth2?.insecure_skip_verify ?? false
        }
      }

      // 分词方式：后端未设置时按默认 zh_s 展示
      settings.index = {
        segmenter: cfg.index?.segmenter || 'zh_s'
      }

      originalServerConfig.value = {
        host: settings.server.host,
        httpPort: settings.server.http.port
      }
      originalDatabaseDriver.value = settings.database.driver

      // 重置脏标记基线
      markClean()
      settingsLoaded.value = true
    } else {
      throw new Error('配置数据为空')
    }
  } catch (e) {
    console.error('加载设置失败', e)
    message.error('加载设置失败')
    settingsLoaded.value = false
    settingsLoadError.value = true
  }
}

// 标记为已保存，建立新基线（此处一次性深拷贝，之后脏判断只做逐字段比较）
const markClean = () => {
  baseline.value = cloneSettings(settings)
  const sections = {}
  for (const k of Object.keys(settings)) sections[k] = serialize(settings[k])
  baselineSections.value = sections
  changeList.value = []
}

// configData 顶层节（后端 snake_case）-> 其来源的 settings 顶层节（前端内部 camelCase），
// 用于判定该节是否因变更而随请求提交
const SECTION_SOURCES = {
  app: ['appName'],
  account: ['account'],
  server: ['server'],
  database: ['database'],
  root_dirs: ['rootDirs'],
  allowed_extensions: ['allowedExtensions'],
  storage_backend: ['storageBackend'],
  private_files: ['privateFiles', 'privateQuotaGlobal', 'privateQuotaUser'],
  temp_files: ['tempFiles', 'tempFilesQuotaGlobal', 'tempFilesQuotaPerIP'],
  upload: ['upload'],
  download: ['download'],
  ddos: ['ddos'],
  preview: ['preview'],
  open_api: ['openApi'],
  index: ['index'],
  security: ['security'],
  auth: ['auth']
}

// 判定任一来源设置节是否相对基线变化；基线尚未建立时视为全量提交
const sectionChanged = (keys) => !baselineSections.value || keys.some(k => baselineSections.value[k] !== serialize(settings[k]))

// 等待服务就绪后导航
const pollServerHealth = (url, maxRetries, interval, onReady) => {
  let retries = 0
  const check = () => {
    retries++
    const controller = new AbortController()
    const timeoutId = setTimeout(() => controller.abort(), 3000)
    fetch(url + '/api/v1/web/health', { mode: 'no-cors', signal: controller.signal })
      .then(() => { clearTimeout(timeoutId); onReady() })
      .catch(() => {
        clearTimeout(timeoutId)
        if (retries < maxRetries) {
          setTimeout(check, interval)
        } else {
          onReady()
        }
      })
  }
  check()
}

// 危险操作二次确认：数据库驱动、存储后端等需重启生效的高风险变更
const confirmCriticalChange = async () => {
  const dbChanged = settings.database.driver !== originalDatabaseDriver.value
  const storageChanged = !!baselineSections.value && baselineSections.value.storageBackend !== serialize(settings.storageBackend)
  if (dbChanged || storageChanged) {
    const messages = []
    if (dbChanged) {
      messages.push('当前已切换数据库类型，切换后需重启服务生效，且已有数据需通过外部工具手动迁移。')
    }
    if (storageChanged) {
      messages.push('存储后端或其连接参数已修改，需重启服务后才会生效。')
    }
    try {
      await ElMessageBox.confirm(
        messages.join('\n') + '\n确定继续保存吗？',
        '检测到高危配置变更',
        {
          confirmButtonText: '仍要保存',
          cancelButtonText: '取消',
          type: 'warning',
          dangerouslyUseHTMLString: false
        }
      )
      return true
    } catch (e) {
      return false
    }
  }
  return true
}

// 执行保存配置
const doSaveSettings = async () => {
  // 危险操作二次确认
  const proceed = await confirmCriticalChange()
  if (!proceed) return

  saving.value = true
  try {
    let finalDsn = settings.database.dsn
    if (settings.database.driver === 'mysql') {
      finalDsn = buildMysqlDsn()
    } else if (settings.database.driver === 'postgres') {
      finalDsn = buildPostgresDsn()
    }

    const configData = {
      app: { name: settings.appName },
      account: {
        anonymous: { username: settings.account.anonymous.username },
        reserved_usernames: settings.account.reservedUsernames,
        allow_registration: settings.account.allowRegistration,
        require_login: settings.account.requireLogin,
        captcha: {
          mode: settings.account.captcha.mode,
          trigger_after: settings.account.captcha.triggerAfter
        },
        username_policy: {
          min_length: settings.account.usernamePolicy.minLength,
          max_length: settings.account.usernamePolicy.maxLength,
          charset: settings.account.usernamePolicy.charset
        },
        password_policy: {
          min_length: settings.account.passwordPolicy.minLength,
          max_length: settings.account.passwordPolicy.maxLength,
          require_uppercase: settings.account.passwordPolicy.requireUppercase,
          require_lowercase: settings.account.passwordPolicy.requireLowercase,
          require_digit: settings.account.passwordPolicy.requireDigit,
          require_special: settings.account.passwordPolicy.requireSpecial,
          forbid_username: settings.account.passwordPolicy.forbidUsername
        }
      },
      server: {
        host: settings.server.host,
        http: { enabled: settings.server.http.enabled, port: settings.server.http.port },
        https: { enabled: settings.server.https.enabled, port: settings.server.https.port },
        ftp: {
          enabled: settings.server.ftp.enabled,
          port: settings.server.ftp.port,
          passive_port_start: settings.server.ftp.passivePortStart,
          passive_port_end: settings.server.ftp.passivePortEnd
        },
        ftps: { enabled: settings.server.ftps.enabled, port: settings.server.ftps.port },
        webdav: { enabled: settings.server.webdav.enabled }
      },
      database: {
        driver: settings.database.driver,
        dsn: finalDsn
      },
      root_dirs: settings.rootDirs.map(d => ({
        name: d.name,
        path: d.path,
        full_path: d.path,
        upload_enabled: d.uploadEnabled !== false,
        overwrite_enabled: d.overwriteEnabled === true,
        rename_enabled: d.renameEnabled === true,
        move_enabled: d.moveEnabled === true,
        delete_enabled: d.deleteEnabled === true
      })),
      allowed_extensions: settings.allowedExtensions,
      storage_backend: {
        backend: settings.storageBackend.backend,
        s3: {
          endpoint: settings.storageBackend.s3.endpoint,
          access_key: settings.storageBackend.s3.accessKey,
          secret_key: settings.storageBackend.s3.secretKey,
          bucket: settings.storageBackend.s3.bucket,
          region: settings.storageBackend.s3.region,
          use_ssl: settings.storageBackend.s3.useSSL
        },
        oss: {
          endpoint: settings.storageBackend.oss.endpoint,
          access_key: settings.storageBackend.oss.accessKey,
          secret_key: settings.storageBackend.oss.secretKey,
          bucket: settings.storageBackend.oss.bucket
        },
        webdav: {
          url: settings.storageBackend.webdav.url,
          username: settings.storageBackend.webdav.username,
          password: settings.storageBackend.webdav.password
        },
        alert: {
          enabled: settings.storageBackend.alert.enabled,
          threshold_percent: settings.storageBackend.alert.thresholdPercent,
          check_interval_minutes: settings.storageBackend.alert.checkIntervalMinutes,
          cooldown_minutes: settings.storageBackend.alert.cooldownMinutes,
          web_enabled: settings.storageBackend.alert.webEnabled,
          webhook_enabled: settings.storageBackend.alert.webhookEnabled,
          email_enabled: settings.storageBackend.alert.emailEnabled,
          email_recipients: [...(settings.storageBackend.alert.emailRecipients || [])],
          smtp: {
            host: settings.storageBackend.alert.smtp.host,
            port: settings.storageBackend.alert.smtp.port,
            username: settings.storageBackend.alert.smtp.username,
            password: settings.storageBackend.alert.smtp.password,
            from: settings.storageBackend.alert.smtp.from,
            tls_mode: settings.storageBackend.alert.smtp.tlsMode
          }
        }
      },
      private_files: {
        enabled: settings.privateFiles.enabled,
        path: settings.privateFiles.path,
        quota_global: settings.privateQuotaGlobal,
        quota_per_user: settings.privateQuotaUser
      },
      temp_files: {
        enabled: settings.tempFiles.enabled,
        path: settings.tempFiles.path,
        default_expire_days: settings.tempFiles.defaultExpireDays,
        delete_on_download: settings.tempFiles.deleteOnDownload,
        quota_global: settings.tempFilesQuotaGlobal,
        quota_per_ip: settings.tempFilesQuotaPerIP
      },
      upload: {
        chunk_size: settings.upload.chunkSize,
        max_file_size: settings.upload.maxFileSize,
        url_upload: {
          enabled: settings.upload.urlUpload.enabled,
          allowed_ip_ranges: [...(settings.upload.urlUpload.allowedIPRanges || [])],
          insecure_skip_verify: settings.upload.urlUpload.insecureSkipVerify,
          max_concurrent: settings.upload.urlUpload.maxConcurrent,
          max_retries: settings.upload.urlUpload.maxRetries
        },
        rate_limit: {
          window_minutes: settings.upload.rateLimit.windowMinutes,
          max_requests: settings.upload.rateLimit.maxRequests
        }
      },
      download: {
        rate_limit: {
          window_minutes: settings.download.rateLimit.windowMinutes,
          max_requests: settings.download.rateLimit.maxRequests,
          lock_after: settings.download.rateLimit.lockAfter,
          lock_minutes: settings.download.rateLimit.lockMinutes
        }
      },
      ddos: {
        enabled: settings.ddos.enabled,
        window_seconds: settings.ddos.windowSeconds,
        max_requests: settings.ddos.maxRequests,
        auth_max_requests: settings.ddos.authMaxRequests,
        cooldown_minutes: settings.ddos.cooldownMinutes
      },
      preview: buildPreviewPayload(),
      open_api: {
        enabled: settings.openApi.enabled,
        ip_access_mode: settings.openApi.ipAccessMode,
        ip_whitelist: settings.openApi.ipWhitelist.split('\n').filter(ip => ip.trim()),
        ip_blacklist: settings.openApi.ipBlacklist.split('\n').filter(ip => ip.trim()),
        domain_whitelist: settings.openApi.domainWhitelist.split('\n').filter(d => d.trim()),
        rate_limit_enabled: settings.openApi.rateLimitEnabled,
        requests_per_minute: settings.openApi.requestsPerMinute
      },
      index: {
        segmenter: settings.index.segmenter
      },
      security: {
        trust_proxy: settings.security.trustProxy,
        allowed_origins: settings.security.allowedOrigins
      },
      auth: {
        identity_conflict_mode: settings.auth.identityConflictMode,
        ldap: {
          enabled: settings.auth.ldap.enabled,
          host: settings.auth.ldap.host,
          port: settings.auth.ldap.port,
          use_ssl: settings.auth.ldap.useSSL,
          base_dn: settings.auth.ldap.baseDN,
          bind_dn: settings.auth.ldap.bindDN,
          bind_password: settings.auth.ldap.bindPassword,
          user_filter: settings.auth.ldap.userFilter,
          username_attribute: settings.auth.ldap.usernameAttribute,
          insecure_skip_verify: settings.auth.ldap.insecureSkipVerify
        },
        oauth2: {
          enabled: settings.auth.oauth2.enabled,
          provider_name: settings.auth.oauth2.providerName,
          provider_id: settings.auth.oauth2.providerId,
          client_id: settings.auth.oauth2.clientId,
          client_secret: settings.auth.oauth2.clientSecret,
          auth_url: settings.auth.oauth2.authUrl,
          token_url: settings.auth.oauth2.tokenUrl,
          user_info_url: settings.auth.oauth2.userInfoUrl,
          issuer: settings.auth.oauth2.issuer,
          scopes: settings.auth.oauth2.scopes,
          redirect_url: settings.auth.oauth2.redirectUrl,
          username_claim: settings.auth.oauth2.usernameClaim,
          display_name_claim: settings.auth.oauth2.displayNameClaim,
          email_claim: settings.auth.oauth2.emailClaim,
          insecure_skip_verify: settings.auth.oauth2.insecureSkipVerify
        }
      }
    }

    // 增量保存：按 SECTION_SOURCES 只打包发生变化的配置节，未变更节点不随请求发送。
    // 后端对未提交节点按 present() 做节点级合并、保留原值，避免全量提交覆盖无关配置
    const payload = {}
    for (const [dstKey, srcKeys] of Object.entries(SECTION_SOURCES)) {
      if (sectionChanged(srcKeys)) payload[dstKey] = configData[dstKey]
    }

    const data = await ConfigApi.save(payload)
    if (data.success) {
      message.success(data.message || '配置已保存并生效')
      try {
        // 保存后刷新 store：使用受保护的完整配置接口（/options 只含登录页最小字段）
        const optionsRes = await SystemApi.getConfig()
        if (optionsRes.data) {
          store.setConfig({
            appName: optionsRes.data.app?.name || '',
            privateStorageEnabled: optionsRes.data.private_storage?.enabled ?? false,
            tempFilesEnabled: optionsRes.data.temp_files?.enabled ?? true,
            ftpEnabled: optionsRes.data.ftp?.enabled ?? false,
            ftpPort: optionsRes.data.ftp?.port ?? null,
            webdavEnabled: optionsRes.data.webdav?.enabled ?? false,
            openApiEnabled: optionsRes.data.open_api?.enabled ?? false,
            mcpEnabled: optionsRes.data.mcp?.enabled ?? false,
            searchSuggestEnabled: optionsRes.data.search?.suggest_enabled ?? true,
            urlUploadEnabled: optionsRes.data.upload?.url_upload?.enabled ?? false,
            allowRegistration: optionsRes.data.account?.allow_registration ?? false,
            requireLogin: optionsRes.data.account?.require_login ?? false,
            captchaMode: optionsRes.data.account?.captcha?.mode ?? 'disabled',
            captchaTriggerAfter: optionsRes.data.account?.captcha?.trigger_after ?? 3,
            // 策略保存后立即刷新到 store，后续进入设密入口即使用新提示与校验规则
            usernamePolicy: optionsRes.data.account?.username_policy ?? null,
            passwordPolicy: optionsRes.data.account?.password_policy ?? null,
            anonymousUsername: optionsRes.data.webdav?.public_username || optionsRes.data.account?.anonymous?.username || ''
          })
        }
      } catch (e) {
        console.error('刷新配置失败', e)
      }
      // 刷新基线
      originalDatabaseDriver.value = settings.database.driver
      markClean()
      const hostChanged = originalServerConfig.value !== null &&
        settings.server.host !== originalServerConfig.value.host
      const portChanged = originalServerConfig.value !== null &&
        settings.server.http.port !== originalServerConfig.value.httpPort
      if (hostChanged || portChanged) {
        const displayHost = settings.server.host === '0.0.0.0' ? window.location.hostname : settings.server.host
        const newUrl = 'http://' + displayHost + ':' + settings.server.http.port
        ElMessageBox.confirm('服务已切换到新地址：' + newUrl, '服务器地址已变更', {
          confirmButtonText: '前往新地址',
          cancelButtonText: '留在当前页面',
          type: 'warning'
        }).then(() => {
          pollServerHealth(newUrl, 20, 500, () => {
            window.location.href = newUrl
          })
        }).catch(() => {})
      }
    } else {
      message.error(data.message || '保存失败')
    }
  } catch (e) {
    console.error('保存设置失败', e)
    message.error('保存设置失败')
  } finally {
    saving.value = false
  }
}

// 保存配置入口：保存前刷新一次变更明细（供抽屉内容保持最新）
const saveSettings = () => {
  computeChanges()
  doSaveSettings()
}

// 重置：二次确认后重新加载
const handleReset = () => {
  ElMessageBox.confirm('重置将丢弃当前未保存的更改，重新加载服务器配置。确定继续吗？', '确认重置', {
    confirmButtonText: '重置',
    cancelButtonText: '取消',
    type: 'warning'
  }).then(() => {
    loadSettings()
    message.success('已重置，恢复服务器配置')
  }).catch(() => {})
}

const handleSelect = (key) => {
  activePanel.value = key
}

// 从变更明细跳转到对应设置分区，并收起抽屉
const handleNavigateToPanel = (panel) => {
  if (!panel) return
  activePanel.value = panel
  showChanges.value = false
}

// 导航切换（侧栏折叠/展开由点击菜单标题项切换，这里仅处理面板切换）

// 离开拦截：有未保存更改时提示
onBeforeRouteLeave(() => {
  if (isDirty.value) {
    return ElMessageBox.confirm('当前存在未保存的更改，离开后将会丢失。确定离开吗？', '未保存的更改', {
      confirmButtonText: '仍要离开',
      cancelButtonText: '留在当前页',
      type: 'warning'
    }).then(() => true).catch(() => false)
  }
  return true
})

onMounted(() => {
  loadSettings()
})
</script>

<style lang="less" scoped>
@import '@/styles/variables.less';

.settings-view {
  .settings-body {
    display: flex;
    gap: 20px;
    align-items: flex-start;
  }

  .settings-sider {
    flex: 0 0 200px;
    position: sticky;
    top: 16px;
    border-radius: @border-radius-lg;
    overflow: hidden;

    .sider-toggle {
      display: flex;
      align-items: center;
      justify-content: center;
      width: 100%;
      height: 36px;
      border: none;
      background: @bg-color;
      color: @text-color-secondary;
      cursor: pointer;
      transition: color @transition-fast, background-color @transition-fast;

      &:hover {
        color: @text-color;
        background: var(--el-fill-color-light);
      }
    }

    &.collapsed {
      flex-basis: 64px;
    }

    .settings-menu {
      border-right: none;
      background: @bg-color;
      padding: 6px 0;
      border-radius: @border-radius-lg;

      :deep(.menu-group-title) {
        padding: 14px 20px 6px;
        font-size: @font-size-xs;
        font-weight: 500;
        color: @text-color-placeholder;
        letter-spacing: 1px;
      }

      :deep(.el-menu-item) {
        height: 32px;
        line-height: 32px;
        border-radius: @menu-item-radius;
        margin: 2px @menu-item-margin-x;

        &:hover {
          background-color: var(--el-fill-color-light);
        }
      }

      :deep(.el-menu-item.is-active) {
        background-color: var(--el-color-primary-light-9);
        color: var(--el-color-primary);
        font-weight: 500;
      }
    }
  }

  .menu-item-label {
    overflow: hidden;
    text-overflow: ellipsis;
  }

  .settings-content {
    flex: 1 1 auto;
    min-width: 0;
  }

  .panel-fade-enter-active,
  .panel-fade-leave-active {
    transition: opacity @transition-fast;
  }

  .panel-fade-enter-from,
  .panel-fade-leave-to {
    opacity: 0;
  }

  .actions-inner {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 12px;
  }

  .actions-status {
    display: inline-flex;
    align-items: center;
    gap: 6px;
    color: @text-color-secondary;
    font-size: @font-size-sm;

    .dot {
      width: 8px;
      height: 8px;
      border-radius: 50%;

      &.ok {
        background: var(--el-color-success);
      }

      &.warning {
        background: var(--el-color-warning);
      }
    }
  }

  .actions-btns {
    display: flex;
    gap: 12px;
  }

  .actions-bar {
    margin-top: @spacing-lg;
    padding: 10px;
    background: @bg-color-secondary;
    border-radius: @border-radius-lg;
    position: sticky;
    bottom: 0;
    z-index: 100;
    box-shadow: @shadow-md;
  }
}

@media @tablet {
  .settings-view {
    .settings-sider {
      flex-basis: 64px;

      &:not(.collapsed) {
        flex-basis: 180px;
      }

      .menu-group-title {
        padding-left: 14px;
      }
    }
  }
}

@media @mobile {
  .settings-view {
    .settings-body {
      flex-direction: column;
      align-items: stretch;
    }

    .settings-sider {
      flex-basis: auto !important;
      position: static;
      overflow: visible;
      background: @bg-color;
      border: 1px solid @border-color-light;
      border-radius: @border-radius-lg;

      &.collapsed .el-menu {
        display: flex;
        flex-wrap: wrap;
      }

      .sider-toggle {
        display: none;
      }
    }

    .actions-bar {
      padding: 12px !important;
      position: static !important;

      .actions-inner {
        flex-direction: column;
        align-items: stretch;
      }

      .actions-status {
        justify-content: center;
      }

      .actions-btns {
        .el-button {
          flex: 1;
        }
      }
    }
  }
}
</style>
