<template>
  <el-row :gutter="16">
    <el-col :span="12" :sm="12" :xs="24" style="margin-bottom: 16px;">
      <el-card>
        <template #header><span>WEB 服务</span></template>
        <el-form autocomplete="off" label-width="120px">
          <el-form-item label="监听地址">
            <el-select v-model="settings.server.host">
              <el-option v-for="opt in ipOptions" :key="opt.value" :label="opt.label" :value="opt.value" />
            </el-select>
            <div class="field-hint">服务器监听的 IP 地址。<code>0.0.0.0</code> 表示监听所有网卡</div>
          </el-form-item>
          <el-divider />
          <span style="font-weight: 600; color: var(--el-text-color-placeholder);">HTTP</span>
          <div style="width: 100%;">
            <el-form-item label="启用 HTTP">
              <el-switch v-model="settings.server.http.enabled" />
              <div class="field-hint">关闭后 HTTP 端口将不可用</div>
            </el-form-item>
            <el-form-item label="HTTP 端口" v-if="settings.server.http.enabled">
              <el-input-number v-model="settings.server.http.port" :min="1" :max="65535" />
              <div class="field-hint">HTTP 服务监听端口，常用：8080（开发）、80（生产）</div>
            </el-form-item>
          </div>
          <el-divider />
          <span style="font-weight: 600; color: var(--el-text-color-placeholder);">HTTPS</span>
          <div style="width: 100%;">
            <el-form-item label="启用 HTTPS">
              <el-switch v-model="settings.server.https.enabled" />
              <div class="field-hint">启用后可通过 HTTPS 加密访问</div>
            </el-form-item>
            <el-form-item label="HTTPS 端口" v-if="settings.server.https.enabled">
              <el-input-number v-model="settings.server.https.port" :min="1" :max="65535" />
              <div class="field-hint">HTTPS 服务监听端口，默认 8443</div>
            </el-form-item>
          </div>
        </el-form>
      </el-card>
    </el-col>

    <el-col :span="12" :sm="12" :xs="24" style="margin-bottom: 16px;">
      <el-card>
        <template #header><span>FTP 服务</span></template>
        <el-form autocomplete="off" label-width="120px">
          <el-form-item label="启用 FTP">
            <el-switch v-model="settings.server.ftp.enabled" />
            <div class="field-hint">开启后可通过 FTP 协议访问共享文件</div>
          </el-form-item>
          <el-form-item label="FTP 端口" v-if="settings.server.ftp.enabled">
            <el-input-number v-model="settings.server.ftp.port" :min="1" :max="65535" />
            <div class="field-hint">FTP 端口，默认 21</div>
          </el-form-item>
          <el-form-item label="被动端口起始" v-if="settings.server.ftp.enabled">
            <el-input-number v-model="settings.server.ftp.passivePortStart" :min="1" :max="65535" />
            <div class="field-hint">被动模式数据端口起始，默认 2122</div>
          </el-form-item>
          <el-form-item label="被动端口结束" v-if="settings.server.ftp.enabled">
            <el-input-number v-model="settings.server.ftp.passivePortEnd" :min="1" :max="65535" />
            <div class="field-hint">被动模式数据端口结束，默认 2221</div>
          </el-form-item>
        </el-form>
      </el-card>
    </el-col>

    <el-col :span="12" :sm="12" :xs="24" style="margin-bottom: 16px;">
      <el-card>
        <template #header><span>FTPS 服务</span></template>
        <el-form autocomplete="off" label-width="120px">
          <el-form-item label="启用 FTPS">
            <el-switch v-model="settings.server.ftps.enabled" />
            <div class="field-hint">开启后可通过 FTPS（FTP over TLS）安全访问</div>
          </el-form-item>
          <el-form-item label="FTPS 端口" v-if="settings.server.ftps.enabled">
            <el-input-number v-model="settings.server.ftps.port" :min="1" :max="65535" />
            <div class="field-hint">FTPS 端口，默认 990</div>
          </el-form-item>
        </el-form>
      </el-card>
    </el-col>

    <el-col :span="12" :sm="12" :xs="24" style="margin-bottom: 16px;">
      <el-card>
        <template #header><span>WebDAV 服务</span></template>
        <el-alert type="info" :show-icon="false" :closable="false" style="margin-bottom: 16px;">
          <span class="field-hint">WebDAV 通过 HTTP/HTTPS 端口提供访问，无需额外端口配置。</span>
        </el-alert>
        <el-form autocomplete="off" label-width="120px">
          <el-form-item label="启用 WebDAV">
            <el-switch v-model="settings.server.webdav.enabled" />
            <div class="field-hint">开启后可通过 WebDAV 客户端浏览文件</div>
          </el-form-item>
          <el-form-item label="公开用户名" v-if="settings.server.webdav.enabled">
            <el-input autocomplete="off" v-model="settings.account.anonymous.username" placeholder="public" />
            <div class="field-hint">WebDAV/FTP 公开目录的默认用户名</div>
          </el-form-item>
        </el-form>
      </el-card>
    </el-col>

    <el-col :span="12" :sm="12" :xs="24" style="margin-bottom: 16px;">
      <el-card>
        <template #header><span>TLS 证书</span></template>
        <el-alert type="info" :show-icon="false" :closable="false" style="margin-bottom: 16px;">
          <span class="field-hint">TLS 证书由 HTTPS 和 FTPS 共享使用，配置一次即可。</span>
        </el-alert>
        <el-form autocomplete="off" label-width="120px">
          <el-form-item label="证书文件">
            <div style="display: flex; align-items: center; gap: 12px;">
              <el-input autocomplete="off" v-model="settings.server.tls.certFile" placeholder="未配置" readonly style="width: 250px;" />
              <el-upload
                :show-file-list="false"
                accept=".pem,.crt"
                :http-request="handleCertUpload"
              >
                <el-button size="small">上传</el-button>
              </el-upload>
            </div>
            <div class="field-hint">上传 .pem 或 .crt 格式的证书文件</div>
          </el-form-item>
          <el-form-item label="密钥文件">
            <div style="display: flex; align-items: center; gap: 12px;">
              <el-input autocomplete="off" v-model="settings.server.tls.keyFile" placeholder="未配置" readonly style="width: 250px;" />
              <el-upload
                :show-file-list="false"
                accept=".key"
                :http-request="handleKeyUpload"
              >
                <el-button size="small">上传</el-button>
              </el-upload>
            </div>
            <div class="field-hint">上传 .key 格式的密钥文件</div>
          </el-form-item>
        </el-form>
      </el-card>
    </el-col>
    <el-col :span="24" :xs="24" style="margin-bottom: 16px;">
      <el-card>
        <template #header><span>功能开启与资源开销</span></template>
        <el-alert
          type="info"
          :closable="false"
          show-icon
          title="按实际需要开启服务，未使用的高开销功能不必常开。"
        >
          <template #default>
            下表为各功能开启后的主要资源开销（不含文件本体存储）。整体 CPU / 内存 / 磁盘基线按索引文件数评估，
            可在「系统设置 › 数据库」页对照规模建议。
          </template>
        </el-alert>
        <el-table :data="featureCosts" size="small" border class="cost-table">
          <el-table-column prop="feature" label="功能" width="180" />
          <el-table-column prop="cost" label="主要开销" min-width="260" />
        </el-table>
        <ul class="cost-notes">
          <li>FTP / FTPS / WebDAV 为网络 I/O 型，每活跃会话建议预留 0.2–0.5 核；峰值带宽通常比 CPU 更早成为瓶颈。</li>
          <li>开启全量哈希（重复文件检测）会读一遍全部活动文件内容，10G 文件库约产生 10G 读 I/O，建议 ≥ 2 核并安排在低峰。</li>
          <li>中文分词（存储与索引页）常驻约 130MB 内存，简体+繁体约 198MB；关闭后不提供搜索联想与纠错。</li>
          <li>URL 上传、OpenAPI、MCP 受并发/频率限制约束，单次开销低，但并发拉取会同时占用出网带宽与磁盘写 I/O。</li>
        </ul>
      </el-card>
    </el-col>
  </el-row>
</template>

<script setup>
import { ref, onMounted } from 'vue'
import { ElMessage } from 'element-plus'
import { SystemApi } from '@/api'

const props = defineProps({
  settings: { type: Object, required: true }
})

const message = ElMessage
const ipOptions = ref([])

// 各功能开启后的额外资源开销（与《系统配置与资源规划》§2 保持一致）
const featureCosts = [
  { feature: '基础服务（默认）', cost: '1 核 / 256MB 起；空转占用极低' },
  { feature: '文件索引扫描（必开）', cost: 'CPU + 目录 I/O 密集，内存 200MB 起，随文件数线性增长' },
  { feature: '哈希 / 重复文件检测', cost: '读取全部活动文件内容，CPU + 磁盘读 I/O 密集，建议 ≥ 2 核' },
  { feature: '中文分词检索（Bluge）', cost: '常驻约 130–198MB 内存；索引每万文件约几十 MB 磁盘' },
  { feature: '临时 / 私有存储', cost: '磁盘需 ≥ 各自 global 配额；后台周期清理开销低' },
  { feature: 'FTP / FTPS / WebDAV', cost: '每活跃会话 0.2–0.5 核；主要受带宽与并发连接数制约' },
  { feature: 'URL 上传', cost: '每任务一份磁盘写 I/O + 出网带宽，流式落盘、内存开销低' },
  { feature: 'OpenAPI / MCP', cost: '单次调用开销同普通接口，受频率限制约束，内存以定长环形缓冲为主' },
  { feature: '一致性校验（每日）', cost: '开销近似一次全量扫描，自动跳过扫描进行中的时段' }
]

// 加载网络接口列表（初始化后使用管理员接口，避免 setup 路由返回 404）
const loadNetworkInterfaces = async () => {
  try {
    const res = await SystemApi.getNetworkInterfaces()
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

// 证书上传处理（el-upload http-request）
const handleCertUpload = async ({ file, onSuccess, onError }) => {
  try {
    const res = await SystemApi.uploadCert(file)
    if (res.success && res.data?.path) {
      props.settings.server.tls.certFile = res.data.path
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
      props.settings.server.tls.keyFile = res.data.path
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

onMounted(() => {
  loadNetworkInterfaces()
})
</script>

<style lang="less" scoped>
@import '@/styles/variables.less';

.cost-table {
  margin-top: 12px;
}

.cost-notes {
  margin: 12px 0 0;
  padding-left: 20px;

  li {
    color: @text-color-secondary;
    font-size: @font-size-sm;
    line-height: 1.8;
  }
}
</style>