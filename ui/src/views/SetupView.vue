<template>
  <div class="setup-view">
    <div class="setup-layout">
      <div class="setup-content">
        <el-card class="setup-card" :body-style="'padding: 32px;'">
          <template #header>
            <div class="setup-header">
              <img class="setup-logo" :src="branding.logoUrl || '/branding/logo'" alt="logo" />
              <div class="setup-title-group">
                <h2 class="setup-title">{{ form.appName || '浮栈' }}</h2>
                <p class="setup-subtitle">部署向导</p>
              </div>
            </div>
          </template>

          <!-- Basic Config Section -->
          <div class="setup-section">
            <h3 class="section-title">基本配置</h3>
            <el-form ref="formRef" :model="form" label-position="top">
              <el-row :gutter="24">
                <el-col :span="24">
                  <el-form-item label="应用名称" prop="appName">
                    <el-input v-model="form.appName" placeholder="请输入应用名称" size="large" />
                  </el-form-item>
                </el-col>
                <el-col :span="12" :xs="24">
                  <el-form-item label="站点 Logo">
                    <BrandingUploader v-model="branding.logoUrl" kind="logo" scope="setup" />
                  </el-form-item>
                </el-col>
                <el-col :span="12" :xs="24">
                  <el-form-item label="站点图标">
                    <BrandingUploader v-model="branding.faviconUrl" kind="favicon" scope="setup" />
                  </el-form-item>
                </el-col>
                <el-col :span="24">
                  <el-form-item label="监听地址" prop="host">
                    <el-select v-model="form.host" size="large">
                      <el-option v-for="opt in ipOptions" :key="opt.value" :label="opt.label" :value="opt.value" />
                    </el-select>
                    <div class="field-hint">0.0.0.0 表示监听所有网络接口</div>
                  </el-form-item>
                </el-col>
                <el-col :span="24">
                  <el-form-item label="服务端口" prop="port">
                    <el-input-number v-model="form.port" :min="1" :max="65535" size="large" class="full-width" />
                    <div class="field-hint">访问地址: http://{{ form.host === '0.0.0.0' ? 'localhost' : form.host }}:{{ form.port }}</div>
                  </el-form-item>
                </el-col>
              </el-row>
            </el-form>
          </div>

          <!-- HTTPS Config Section -->
          <div class="setup-section">
            <h3 class="section-title">HTTPS 服务配置</h3>
            <el-form label-position="top">
              <el-form-item label="启用 HTTPS">
                <el-switch v-model="form.https.enabled" />
                <div class="field-hint">启用 HTTPS 加密传输，需要上传证书和密钥文件</div>
              </el-form-item>

              <el-form-item v-if="form.https.enabled" label="HTTPS 端口">
                <el-input-number v-model="form.https.port" :min="1" :max="65535" size="large" class="full-width" />
                <div class="field-hint">HTTPS 端口，默认 8443。访问地址: https://{{ form.host === '0.0.0.0' ? 'localhost' : form.host }}:{{ form.https.port }}</div>
              </el-form-item>

              <template v-if="form.https.enabled">
                <el-row :gutter="16">
                  <el-col :span="12" :xs="24">
                    <el-form-item label="证书文件 (.pem)">
                      <el-upload
                        :show-file-list="false"
                        accept=".pem,.crt"
                        :http-request="handleCertUpload"
                      >
                        <el-button>上传证书</el-button>
                      </el-upload>
                      <div class="field-hint" v-if="form.tls.certFile">当前: {{ form.tls.certFile }}</div>
                      <div class="field-hint" v-else>支持 .pem 或 .crt 格式</div>
                    </el-form-item>
                  </el-col>
                  <el-col :span="12" :xs="24">
                    <el-form-item label="密钥文件 (.key)">
                      <el-upload
                        :show-file-list="false"
                        accept=".key"
                        :http-request="handleKeyUpload"
                      >
                        <el-button>上传密钥</el-button>
                      </el-upload>
                      <div class="field-hint" v-if="form.tls.keyFile">当前: {{ form.tls.keyFile }}</div>
                      <div class="field-hint" v-else>支持 .key 格式</div>
                    </el-form-item>
                  </el-col>
                </el-row>
              </template>
            </el-form>
          </div>

          <!-- Database Config Section -->
          <div class="setup-section">
            <h3 class="section-title">数据库配置</h3>
            <el-alert type="info" :closable="false" show-icon class="db-advice">
              <template #title>数据库选型建议</template>
              <template #default>
                <div>
                  默认 SQLite 无需额外安装，适合 <strong>≤ 10 万文件</strong>的小型单机部署；
                  <strong>≥ 10 万文件</strong>建议改用 MySQL / PostgreSQL，避免大记录量下 SQLite 写锁竞争与全量扫描写盘放大。
                </div>
                <div class="db-advice-list">
                  <span>≤ 1 万：1 核 / 512MB / SQLite</span>
                  <span>1–10 万：2 核 / 1–2GB / SQLite 或 MySQL</span>
                  <span>10–50 万：4 核 / 2–4GB / MySQL 或 PostgreSQL</span>
                  <span>&gt; 50 万：8 核+ / 4GB+ / MySQL 或 PostgreSQL</span>
                </div>
                <div>数据盘（数据库 + 检索索引）随文件规模增长，文件本体按实际存储量另备；完整规划见《系统配置与资源规划》。</div>
              </template>
            </el-alert>
            <el-form ref="dbFormRef" :model="form" label-position="top">
              <el-form-item label="数据库类型" prop="dbDriver">
                <el-radio-group v-model="form.dbDriver" size="large">
                  <div class="db-options">
                    <el-radio label="sqlite">
                      <div class="db-option">
                        <div class="db-option-title">SQLite</div>
                        <div class="db-option-desc">轻量级，无需安装（推荐）</div>
                      </div>
                    </el-radio>
                    <el-radio label="mysql">
                      <div class="db-option">
                        <div class="db-option-title">MySQL</div>
                        <div class="db-option-desc">需要 MySQL 5.7+</div>
                      </div>
                    </el-radio>
                    <el-radio label="postgres">
                      <div class="db-option">
                        <div class="db-option-title">PostgreSQL</div>
                        <div class="db-option-desc">需要 PostgreSQL 10+</div>
                      </div>
                    </el-radio>
                  </div>
                </el-radio-group>
              </el-form-item>

              <!-- SQLite 配置 -->
              <el-form-item v-if="form.dbDriver === 'sqlite'" label="数据库文件" prop="dsn">
                <el-input v-model="form.dsn" placeholder="fuzhan.db" size="large" />
                <div class="field-hint">SQLite 数据库文件路径，如 <code>./fuzhan.db</code></div>
              </el-form-item>

              <!-- MySQL 配置 -->
              <template v-if="form.dbDriver === 'mysql'">
                <el-row :gutter="16">
                  <el-col :span="12" :xs="24">
                    <el-form-item label="主机地址" prop="mysqlHost">
                      <el-input v-model="form.mysqlHost" placeholder="localhost" size="large" />
                      <div class="field-hint">MySQL 服务器地址，通常为 <code>localhost</code></div>
                    </el-form-item>
                  </el-col>
                  <el-col :span="12" :xs="24">
                    <el-form-item label="端口" prop="mysqlPort">
                      <el-input-number v-model="form.mysqlPort" :min="1" :max="65535" size="large" class="full-width" />
                      <div class="field-hint">默认 <code>3306</code></div>
                    </el-form-item>
                  </el-col>
                </el-row>
                <el-row :gutter="16">
                  <el-col :span="12" :xs="24">
                    <el-form-item label="用户名" prop="mysqlUser">
                      <el-input v-model="form.mysqlUser" placeholder="root" size="large" />
                      <div class="field-hint">MySQL 数据库用户名</div>
                    </el-form-item>
                  </el-col>
                  <el-col :span="12" :xs="24">
                    <el-form-item label="密码">
                      <el-input v-model="form.mysqlPassword" type="password" placeholder="输入密码（可选）" show-password size="large" />
                      <div class="field-hint">数据库密码，留空表示无密码</div>
                    </el-form-item>
                  </el-col>
                </el-row>
                <el-form-item label="数据库名" prop="mysqlDatabase">
                  <el-input v-model="form.mysqlDatabase" placeholder="fuzhan" size="large" />
                  <div class="field-hint">
                    需提前创建数据库：<br>
                    <code>CREATE DATABASE fuzhan CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci;</code>
                  </div>
                </el-form-item>
              </template>

              <!-- PostgreSQL 配置 -->
              <template v-if="form.dbDriver === 'postgres'">
                <el-row :gutter="16">
                  <el-col :span="12" :xs="24">
                    <el-form-item label="主机地址" prop="postgresHost">
                      <el-input v-model="form.postgresHost" placeholder="localhost" size="large" />
                      <div class="field-hint">PostgreSQL 服务器地址，通常为 <code>localhost</code></div>
                    </el-form-item>
                  </el-col>
                  <el-col :span="12" :xs="24">
                    <el-form-item label="端口" prop="postgresPort">
                      <el-input-number v-model="form.postgresPort" :min="1" :max="65535" size="large" class="full-width" />
                      <div class="field-hint">默认 <code>5432</code></div>
                    </el-form-item>
                  </el-col>
                </el-row>
                <el-row :gutter="16">
                  <el-col :span="12" :xs="24">
                    <el-form-item label="用户名" prop="postgresUser">
                      <el-input v-model="form.postgresUser" placeholder="postgres" size="large" />
                      <div class="field-hint">PostgreSQL 数据库用户名</div>
                    </el-form-item>
                  </el-col>
                  <el-col :span="12" :xs="24">
                    <el-form-item label="密码">
                      <el-input v-model="form.postgresPassword" type="password" placeholder="输入密码" show-password size="large" />
                      <div class="field-hint">数据库密码</div>
                    </el-form-item>
                  </el-col>
                </el-row>
                <el-form-item label="数据库名" prop="postgresDatabase">
                  <el-input v-model="form.postgresDatabase" placeholder="fuzhan" size="large" />
                  <div class="field-hint">
                    需提前创建数据库：<br>
                    <code>CREATE DATABASE fuzhan;</code>
                  </div>
                </el-form-item>
              </template>
            </el-form>
          </div>

          <!-- Root Dirs Section -->
          <div class="setup-section">
            <h3 class="section-title">共享目录</h3>
            <el-form ref="dirsFormRef" :model="form" label-position="top">
              <div class="dir-list">
                <div v-for="(dir, index) in form.rootDirs" :key="index" class="dir-item">
                  <div class="dir-header">
                    <span class="dir-index">{{ form.rootDirs.length > 1 ? '目录 ' + (index + 1) : '目录' }}</span>
                    <el-button type="danger" link circle size="small" @click="removeDir(index)"
                      :disabled="form.rootDirs.length <= 1" class="dir-delete-btn" title="删除">
                      <el-icon><component :is="CloseIcon" /></el-icon>
                    </el-button>
                  </div>
                  <el-form-item label="路径" :show-message="false">
                    <el-input v-model="dir.path" placeholder="D:\SharedFiles"
                      @blur="() => validateDir(index)" @keyup.enter="() => validateDir(index)" size="large">
                      <template #prefix><el-icon><component :is="FolderIcon" /></el-icon></template>
                      <template #suffix>
                        <el-icon v-if="dir.validating" class="rotate">
                          <component :is="LoadingIcon" />
                        </el-icon>
                        <el-icon v-else-if="dir.validated === true" color="var(--el-color-success)" :size="14">
                          <component :is="CheckIcon" />
                        </el-icon>
                        <el-icon v-else-if="dir.validated === false" color="var(--el-color-danger)" :size="14">
                          <component :is="CloseIcon" />
                        </el-icon>
                      </template>
                    </el-input>
                    <div class="dir-feedback" :class="{ 'feedback-error': dir.validated === false }">
                      <template v-if="dir.validating">正在验证目录...</template>
                      <template v-else-if="dir.validated === true">目录有效</template>
                      <template v-else-if="dir.validated === false">{{ dir.error }}</template>
                      <template v-else>按回车或失焦验证目录</template>
                    </div>
                  </el-form-item>
                  <div class="dir-hint">例: D:\SharedFiles 或 /home/user/shared</div>

                  <el-form-item label="显示名称" :show-message="false">
                    <el-input v-model="dir.name" placeholder="共享文件" size="large" />
                  </el-form-item>
                  <div class="dir-hint">设置你自己喜欢的名称，比如：张三的共享</div>

                  <el-form-item label="存储配额" :show-message="false">
                    <el-input v-model="dir.quota" placeholder="0" size="large" />
                  </el-form-item>
                  <div class="dir-hint">配额留空或0表示无限制，支持 K / M / G / T 单位</div>

                  <el-form-item label="允许上传" :show-message="false">
                    <el-switch v-model="dir.uploadEnabled" />
                  </el-form-item>
                  <div class="dir-hint">关闭后上传界面无法选择该目录，web / FTP / WebDAV / URL 上传以及移动、复制文件进入该目录都会被拒绝</div>
                </div>
                <el-button type="primary" plain block @click="addDir" size="large" class="add-dir-btn">
                  <el-icon style="margin-right: 4px;"><component :is="PlusIcon" /></el-icon>
                  添加共享目录
                </el-button>
              </div>
            </el-form>
          </div>

          <!-- Admin Config Section -->
          <div class="setup-section">
            <h3 class="section-title">管理员配置</h3>
            <el-form ref="adminFormRef" :model="form" label-position="top">
              <el-row :gutter="16">
                <el-col :span="12" :xs="24">
                  <el-form-item label="管理员用户名" prop="adminUsername">
                    <el-input v-model="form.adminUsername" placeholder="admin" size="large" />
                    <div class="field-hint">{{ usernameHint }}</div>
                  </el-form-item>
                </el-col>
                <el-col :span="12" :xs="24">
                  <el-form-item label="管理员密码" prop="adminPassword">
                    <el-input v-model="form.adminPassword" type="password" placeholder="设置管理员密码" show-password size="large" />
                    <div class="field-hint">{{ passwordHint }}</div>
                  </el-form-item>
                </el-col>
              </el-row>
            </el-form>
          </div>

          <!-- Account Config Section -->
          <div class="setup-section">
            <h3 class="section-title">账户与安全</h3>
            <el-form label-position="top">
              <el-form-item label="强制登录">
                <el-switch v-model="form.requireLogin" />
                <div class="field-hint">开启后整个 Web 界面（含管理后台）仅登录用户可交互，上传/下载/预览均需登录；默认关闭</div>
              </el-form-item>
              <el-form-item label="允许自行注册">
                <el-switch v-model="form.allowRegistration" />
                <div class="field-hint">开启后用户可自行注册新账户</div>
              </el-form-item>
            </el-form>
          </div>

          <!-- Error Alert -->
          <el-alert v-if="errorMessage" type="error" :title="errorMessage" :closable="false" class="error-alert" />

          <template #footer>
            <div class="setup-footer">
              <el-button type="primary" size="large" @click="submitConfig" :loading="submitting">
                完成配置
              </el-button>
            </div>
          </template>
        </el-card>
      </div>
    </div>
  </div>
</template>

<script setup>
import { ref, reactive, h, computed, onMounted } from 'vue'
import { ElMessage, ElMessageBox } from 'element-plus'
import { useRouter } from 'vue-router'
import { setSetupRedirect } from '@/router'
import { SetupApi, SystemApi } from '@/api'
import BrandingUploader from '@/components/common/BrandingUploader.vue'
import { NumberUtils } from '@/utils'
import { ErrorCode } from '@/utils/error'
import {
  validateUsername,
  validatePassword,
  usernamePolicyHint,
  passwordPolicyHint
} from '@/utils/passwordPolicy'

const router = useRouter()
const message = ElMessage
const dialog = {
  warning: (opts) => ElMessageBox.confirm(opts.content, opts.title, {
    confirmButtonText: opts.positiveText || '确定',
    cancelButtonText: opts.negativeText || '取消',
    type: 'warning',
    closeOnClickModal: !!opts.onMaskClick
  }).then(() => { opts.onPositiveClick?.() }).catch(() => { opts.onNegativeClick?.() })
}

// Icons
const PlusIcon = () => h('svg', { xmlns: 'http://www.w3.org/2000/svg', viewBox: '0 0 24 24', fill: 'currentColor' }, [
  h('path', { d: 'M19 13h-6v6h-2v-6H5v-2h6V5h2v6h6v2z' })
])
const CheckIcon = () => h('svg', { xmlns: 'http://www.w3.org/2000/svg', viewBox: '0 0 24 24', fill: 'currentColor' }, [
  h('path', { d: 'M9 16.17L4.83 12l-1.42 1.41L9 19 21 7l-1.41-1.41z' })
])
const CloseIcon = () => h('svg', { xmlns: 'http://www.w3.org/2000/svg', viewBox: '0 0 24 24', fill: 'currentColor' }, [
  h('path', { d: 'M19 6.41L17.59 5 12 10.59 6.41 5 5 6.41 10.59 12 5 17.59 6.41 19 12 13.41 17.59 19 19 17.59 13.41 12z' })
])
const LoadingIcon = () => h('svg', { xmlns: 'http://www.w3.org/2000/svg', viewBox: '0 0 24 24', fill: 'currentColor', class: 'rotate' }, [
  h('path', { d: 'M12 4V1L8 5l4 4V6c3.31 0 6 2.69 6 6 0 1.01-.25 1.97-.7 2.8l1.46 1.46C19.54 15.03 20 13.57 20 12c0-4.42-3.58-8-8-8zm0 14c-3.31 0-6-2.69-6-6 0-1.01.25-1.97.7-2.8L5.24 7.74C4.46 8.97 4 10.43 4 12c0 4.42 3.58 8 8 8v3l4-4-4-4v3z' })
])
const FolderIcon = () => h('svg', { xmlns: 'http://www.w3.org/2000/svg', viewBox: '0 0 24 24', fill: 'currentColor' }, [
  h('path', { d: 'M10 4H4c-1.1 0-1.99.9-1.99 2L2 18c0 1.1.9 2 2 2h16c1.1 0 2-.9 2-2V8c0-1.1-.9-2-2-2h-8l-2-2z' })
])

// State
const submitting = ref(false)
const errorMessage = ref('')
const ipOptions = ref([])
const certFileList = ref([])
const keyFileList = ref([])
const initialHost = ref('0.0.0.0')
const initialPort = ref(8888)

// 证书上传处理（el-upload http-request）
const handleCertUpload = async ({ file, onSuccess, onError }) => {
  try {
    const res = await SystemApi.uploadCert(file)
    if (res.success && res.data?.path) {
      form.tls.certFile = res.data.path
      message.success('证书上传成功')
    } else {
      message.error(res.message || '证书上传失败')
    }
    onSuccess?.(res)
  } catch (e) {
    message.error('证书上传失败')
    onError?.(e)
  }
}

// 密钥上传处理（el-upload http-request）
const handleKeyUpload = async ({ file, onSuccess, onError }) => {
  try {
    const res = await SystemApi.uploadKey(file)
    if (res.success && res.data?.path) {
      form.tls.keyFile = res.data.path
      message.success('密钥上传成功')
    } else {
      message.error(res.message || '密钥上传失败')
    }
    onSuccess?.(res)
  } catch (e) {
    message.error('密钥上传失败')
    onError?.(e)
  }
}

const handleCertFileListChange = (list) => {
  certFileList.value = list
}

const handleKeyFileListChange = (list) => {
  keyFileList.value = list
}

// 获取网络接口列表
const loadNetworkInterfaces = async () => {
  try {
    const res = await SetupApi.getNetworkInterfaces()
    if (res.success && res.data) {
      ipOptions.value = res.data.map(item => ({
        label: `${item.name} (${item.ip})`,
        value: item.ip
      }))
    }
  } catch (e) {
    console.error('获取网络接口失败:', e)
  }
}

const form = reactive({
  appName: '',
  host: '',
  port: 0,
  adminUsername: 'admin',
  adminPassword: '',
  dbDriver: 'sqlite',
  dsn: 'fuzhan.db',
  // MySQL 配置
  mysqlHost: 'localhost',
  mysqlPort: 3306,
  mysqlUser: 'root',
  mysqlPassword: '',
  mysqlDatabase: 'fuzhan',
  // PostgreSQL 配置
  postgresHost: 'localhost',
  postgresPort: 5432,
  postgresUser: 'postgres',
  postgresPassword: '',
  postgresDatabase: 'fuzhan',
  // Root dirs
  rootDirs: [{ name: '共享文件', path: '', quota: '0', uploadEnabled: true, validating: false, validated: null, error: '' }],
  // HTTPS 配置
  https: {
    enabled: false,
    port: 8443
  },
  // TLS 证书（共享）
  tls: {
    certFile: '',
    keyFile: ''
  },
  // 账户与安全
  requireLogin: false,
  allowRegistration: false
})

// 自定义站点品牌图（上传即生效并写入配置，无需随表单一起提交）
const branding = reactive({ logoUrl: '', faviconUrl: '' })

// Validation rules
const requiredRule = { required: true, message: '此项为必填' }

// 管理员账号提示：按账户策略生成（初始化前使用默认策略）
const usernameHint = computed(() => usernamePolicyHint())
const passwordHint = computed(() => passwordPolicyHint())

// Directory operations
const addDir = () => form.rootDirs.push({ name: '', path: '', quota: '0', uploadEnabled: true, validating: false, validated: null, error: '' })
const removeDir = (index) => {
  const dir = form.rootDirs[index]
  dialog.warning({
    title: '确认删除',
    content: `确定要删除目录「${dir.name || dir.path || '目录 ' + (index + 1)}」吗？`,
    positiveText: '删除',
    negativeText: '取消',
    onPositiveClick: () => {
      form.rootDirs.splice(index, 1)
    }
  })
}

// Normalize Windows path to forward slashes
const normalizePath = (path) => {
  if (!path) return ''
  return path.replace(/\\/g, '/')
}

// Validate directory via API
const validateDir = async (index) => {
  const dir = form.rootDirs[index]
  if (!dir.path) {
    dir.validated = null
    dir.error = ''
    return
  }

  dir.validating = true
  dir.validated = null
  dir.error = ''

  try {
    const normalizedPath = normalizePath(dir.path)
    const data = await SetupApi.validateDir(normalizedPath)
    if (data.success) {
      dir.validated = true
      if (data.data?.created) {
        message.success('目录已自动创建')
      }
    } else {
      dir.validated = false
      dir.error = data.message || '目录无效'
    }
  } catch (e) {
    dir.validated = false
    dir.error = '验证失败，请检查路径'
  } finally {
    dir.validating = false
  }
}

const submitConfig = async () => {
  errorMessage.value = ''

  // Validate basic config
  if (!form.appName) {
    message.warning('请填写应用名称')
    return
  }

  // Validate admin username/password by the configured account policy
  // （初始化阶段尚无自定义策略时使用与后端一致的默认策略）
  const usernameMsg = validateUsername(form.adminUsername.trim())
  if (usernameMsg) {
    message.warning(usernameMsg)
    return
  }
  if (!form.adminPassword) {
    message.warning('请设置管理员密码')
    return
  }
  const passwordMsg = validatePassword(form.adminPassword, form.adminUsername.trim())
  if (passwordMsg) {
    message.warning(passwordMsg)
    return
  }

  // Validate directories
  const invalidDirs = form.rootDirs.filter(d => !d.path || d.validated === false)
  if (invalidDirs.length > 0) {
    message.warning('请确保所有目录路径有效')
    return
  }

  submitting.value = true

  try {
    // 构建数据库 DSN
    let dsn = form.dsn
    if (form.dbDriver === 'mysql') {
      const passwordPart = form.mysqlPassword ? `${form.mysqlPassword}@` : '@'
      dsn = `${form.mysqlUser}:${passwordPart}tcp(${form.mysqlHost}:${form.mysqlPort})/${form.mysqlDatabase}?charset=utf8mb4&parseTime=True&loc=Local`
    } else if (form.dbDriver === 'postgres') {
      const parts = [
        `host=${form.postgresHost}`,
        `port=${form.postgresPort}`,
        `user=${form.postgresUser}`,
        `dbname=${form.postgresDatabase}`
      ]
      if (form.postgresPassword) {
        parts.push(`password=${form.postgresPassword}`)
      }
      dsn = parts.join(' ') + ' sslmode=disable'
    }

    const config = {
      app_name: form.appName,
      host: form.host,
      port: form.port,
      https_enabled: form.https.enabled,
      https_port: form.https.port,
      tls_cert_file: form.tls.certFile,
      tls_key_file: form.tls.keyFile,
      admin_username: form.adminUsername,
      admin_password: form.adminPassword,
      require_login: form.requireLogin,
      allow_registration: form.allowRegistration,
      root_dirs: form.rootDirs.filter(d => d.path).map(d => ({
        path: d.path,
        quota: NumberUtils.parseFileSize(d.quota),
        upload_enabled: d.uploadEnabled !== false
      })),
      database: {
        driver: form.dbDriver,
        dsn: dsn
      },
    }

    const data = await SetupApi.save(config)

    if (data.success) {
      // 初始化已完成：同步关闭初始化重定向标记，否则后续 router.push('/') 会被守卫拉回本页
      setSetupRedirect(false)
      showRestartDialog()
    } else {
      errorMessage.value = data.message || '配置保存失败'
    }
  } catch (e) {
    errorMessage.value = '配置保存失败，请检查网络连接'
  } finally {
    submitting.value = false
  }
}

// 等待服务就绪后导航
const pollServerHealth = (url, maxRetries, interval, onReady) => {
  let retries = 0
  const check = () => {
    retries++
    // 同源下试图访问 API
    const controller = new AbortController()
    const timeoutId = setTimeout(() => controller.abort(), 3000)
    fetch(url + '/api/v1/web/health', { mode: 'no-cors', signal: controller.signal })
      .then(() => { clearTimeout(timeoutId); onReady() })
      .catch(() => {
        clearTimeout(timeoutId)
        if (retries < maxRetries) {
          setTimeout(check, interval)
        } else {
          // 超时后仍然尝试导航
          onReady()
        }
      })
  }
  check()
}

// 提交成功后的强提醒对话框
const showRestartDialog = () => {
  const hostChanged = form.host !== initialHost.value
  const portChanged = form.port !== initialPort.value
  if (hostChanged || portChanged) {
    const displayHost = form.host === '0.0.0.0' ? window.location.hostname : form.host
    const newUrl = 'http://' + displayHost + ':' + form.port
    dialog.warning({
      title: '服务器地址已变更',
      content: '服务已切换到新地址：' + newUrl,
      positiveText: '前往新地址',
      negativeText: '留在当前页面',
      onPositiveClick: () => {
        // 等待新服务端口就绪后再导航
        pollServerHealth(newUrl, 20, 500, () => {
          window.location.href = newUrl
        })
      },
      onNegativeClick: () => {
        router.push('/')
      }
    })
  } else {
    // 端口未变化，直接跳转首页
    router.push('/')
  }

}
// Load existing config on mount
onMounted(async () => {
  // 加载默认配置
  try {
    const defaultConfig = await SetupApi.getDefaultConfig()
    if (defaultConfig.success && defaultConfig.data) {
      const cfg = defaultConfig.data
      if (cfg.app_name) form.appName = cfg.app_name
      branding.logoUrl = cfg.logo_url || ''
      branding.faviconUrl = cfg.favicon_url || ''
      if (cfg.host) form.host = cfg.host
      if (cfg.port) form.port = cfg.port
      initialHost.value = form.host || '0.0.0.0'
      initialPort.value = form.port || 8888
      if (cfg.db_driver) form.dbDriver = cfg.db_driver
      if (cfg.dsn) form.dsn = cfg.dsn
    }
  } catch (e) {
    // 已初始化后再次进入该页：后端禁止读取默认配置（403 PERMISSION_DENIED）或路由层拦截（404），
    // 此时不应停留在部署向导，直接跳转主页。
    if (e?.code === ErrorCode.NOT_FOUND || e?.code === ErrorCode.PERMISSION_DENIED) {
      setSetupRedirect(false)
      router.push('/')
      return
    }
    console.error('Failed to load default config:', e)
  }

  // 加载网络接口列表
  loadNetworkInterfaces()
})
</script>

<style lang="less" scoped>
@import '@/styles/variables.less';

.setup-view {
  .rotate {
    animation: rotate 1s linear infinite;
  }

  @keyframes rotate {
    from { transform: rotate(0deg); }
    to { transform: rotate(360deg); }
  }
}

.setup-layout {
  height: 100vh;
  background: var(--el-color-primary);
  overflow-y: auto;
}

.setup-content {
  padding: 40px;
}

.setup-card {
  width: 100%;
  max-width: 920px;
  margin: 0 auto;
  border-radius: 16px;
  border: none;
}

.setup-header {
  display: flex;
  align-items: center;
  gap: 16px;

  .setup-logo {
    width: 48px;
    height: 48px;
    object-fit: contain;
  }

  .setup-title-group {
    .setup-title {
      margin: 0;
      color: @text-color;
      font-size: 24px;
      font-weight: 600;
    }

    .setup-subtitle {
      margin: 4px 0 0;
      color: @text-color-secondary;
      font-size: 14px;
    }
  }
}

.setup-section {
  margin-bottom: 32px;
  padding-bottom: 32px;
  border-bottom: 1px solid @border-color-light;

  &:last-of-type {
    border-bottom: none;
    margin-bottom: 0;
  }

  .section-title {
    margin: 0 0 16px;
    font-size: 18px;
    font-weight: 600;
    color: @text-color;
    padding-left: 12px;
    border-left: 3px solid @primary-accent;
  }
}

.db-options {
  display: flex;
  gap: 24px;
  flex-wrap: wrap;
}

.db-advice {
  margin-bottom: 16px;

  .db-advice-list {
    display: flex;
    flex-wrap: wrap;
    gap: 4px 16px;
    margin: 6px 0;
    color: @text-color-secondary;
  }
}

.db-option {
  .db-option-title {
    font-weight: 500;
  }

  .db-option-desc {
    font-size: 12px;
    color: @text-color-placeholder;
  }
}

.field-hint {
  color: @text-color-placeholder;
  font-size: 12px;

  code {
    background: @bg-color-tertiary;
    padding: 2px 4px;
    border-radius: 2px;
  }
}

.full-width {
  width: 100%;
}

.dir-list {
  flex: 1;
}

.dir-item {
  margin-bottom: 16px;
  padding: 16px;
  background: @bg-color-secondary;
  border-radius: 12px;

  .dir-header {
    display: flex;
    justify-content: space-between;
    align-items: center;
    margin-bottom: 12px;

    .dir-index {
      font-weight: 500;
      color: @text-color;
    }
  }

  :deep(.el-form-item) {
    margin-bottom: 12px;
  }

  .dir-feedback {
    color: @text-color-placeholder;
    font-size: 12px;

    &.feedback-error {
      color: var(--el-color-danger);
    }
  }

  .dir-hint {
    color: @text-color-placeholder;
    font-size: 12px;
    margin-top: -4px;
    margin-bottom: 12px;
  }
}

.dir-delete-btn {
  flex-shrink: 0;
}

.add-dir-btn {
  margin-top: 8px;
}

.error-alert {
  margin-top: 20px;
}

.setup-footer {
  display: flex;
  justify-content: center;
}

@media @tablet {
  .setup-content {
    padding: 24px 16px;
  }
}

@media @mobile {
  .setup-content {
    padding: 16px 8px;
  }

  .setup-card {
    border-radius: 8px;
  }

  .setup-header {
    flex-direction: column;
    text-align: center;
  }

  .dir-item {
    padding: 12px;
  }
}
</style>
