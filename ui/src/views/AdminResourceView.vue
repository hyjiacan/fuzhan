<template>
  <div class="admin-resource">
    <div class="header-section">
      <div class="header-left">
        <h2>服务器资源监控</h2>
        <p class="description">服务器整体与本程序的 CPU、内存、磁盘占用、磁盘 IO 与网络流量</p>
      </div>
      <div class="header-right">
        <el-tag v-if="enabled === false" type="warning">资源监控未启用</el-tag>
      <el-tag v-else-if="enabled === null" type="info">状态未知</el-tag>
      <el-tag v-else :type="collectorRunning ? 'success' : 'info'" effect="light">
        {{ collectorRunning ? '采集运行中' : '等待首帧' }}
      </el-tag>
        <!-- <el-tag v-if="enabled && realtimeMode" type="success" effect="plain" size="small">
          {{ realtimeMode === 'sse' ? '实时推送' : '轮询' }}
        </el-tag> -->
        <el-button size="small" @click="openResourceConfigModal">
          <el-icon><Setting /></el-icon>
          配置
        </el-button>
        <el-button type="primary" size="small" :loading="loading" @click="refreshAll">
          <el-icon><Refresh /></el-icon>
          刷新
        </el-button>
      </div>
    </div>

    <!-- ============ 服务器配置 ============ -->
    <section class="hardware-section">
      <el-card shadow="never" class="hardware-card">
        <div class="hardware-head">
          <span class="hw-hostname">{{ hardware.hostname || '服务器配置' }}</span>
          <span class="hw-meta">
            <template v-if="hardware.os">{{ hardware.os }}</template>
            <template v-if="hardware.arch"> · {{ hardware.arch }}</template>
            <template v-if="hardware.kernel"> · 内核 {{ hardware.kernel }}</template>
          </span>
        </div>
        <div class="hardware-grid">
          <div class="hw-item">
            <div class="hw-label">CPU</div>
            <div class="hw-value" :title="hardware.cpu?.model || ''">{{ hardware.cpu?.model || '-' }}</div>
            <div class="hw-sub">
              <template v-if="hardware.cpu?.cores || hardware.cpu?.threads">
                {{ hardware.cpu?.cores || '-' }} 核 / {{ hardware.cpu?.threads || '-' }} 线程
              </template>
              <template v-if="hardware.cpu?.freq_mhz"> · {{ fmtGHz(hardware.cpu.freq_mhz) }}</template>
              <template v-if="hardware.cpu?.cache_size"> · 缓存 {{ fmtCache(hardware.cpu.cache_size) }}</template>
            </div>
          </div>
          <div class="hw-item">
            <div class="hw-label">内存</div>
            <div class="hw-value">{{ fmtCapacity(hardware.memory?.total) }}</div>
            <div class="hw-sub">
              <template v-if="hardware.memory?.available">可用 {{ fmtCapacity(hardware.memory.available) }}</template>
              <template v-if="hardware.memory?.swap_total"> · Swap {{ fmtCapacity(hardware.memory.swap_total) }}</template>
            </div>
          </div>
          <div class="hw-item">
            <div class="hw-label">磁盘</div>
            <div class="hw-value">{{ (hardware.disks?.length || 0) }} 块 · {{ fmtCapacity(hardware.disk_total) }}</div>
            <div class="hw-sub">{{ diskSummary }}</div>
          </div>
          <div class="hw-item">
            <div class="hw-label">网卡</div>
            <div class="hw-value">{{ (hardware.nics?.length || 0) }} 块</div>
            <div class="hw-sub">{{ nicSummary }}</div>
          </div>
        </div>
      </el-card>
    </section>

    <!-- ============ 顶部指标块 ============ -->
    <section class="metric-grid">
      <!-- CPU 仪表盘 -->
      <el-card shadow="never" class="metric-card">
        <div class="metric-title">CPU 占用率</div>
        <div ref="cpuGaugeEl" class="gauge-box"></div>
      </el-card>

      <!-- 内存仪表盘 -->
      <el-card shadow="never" class="metric-card">
        <div class="metric-title">内存占用</div>
        <div ref="memGaugeEl" class="gauge-box"></div>
        <div class="mem-detail">
          <div class="mem-line">
            <span class="mem-scope">服务器</span>
            已用 <b>{{ fmtGB(server.memory) }}</b> / 总 <b>{{ fmtGB(server.memory_total) }}</b>
          </div>
          <div class="mem-line">
            <span class="mem-scope">本程序</span>
            已用 <b>{{ fmtGB(program.memory) }}</b>
          </div>
        </div>
      </el-card>

      <!-- 磁盘：背景色表示用量 -->
      <el-card shadow="never" class="metric-card">
        <div class="metric-title">磁盘占用</div>
        <div class="disk-usage">
          <div class="disk-row">
            <span class="disk-label">服务器</span>
            <div class="disk-bar">
              <div class="disk-fill" :style="fillStyle(diskPercent(server))"></div>
            </div>
            <span class="disk-pct">{{ diskPercent(server) }}%</span>
          </div>
          <div class="disk-row">
            <span class="disk-label">本程序</span>
            <div class="disk-bar">
              <div class="disk-fill" :style="fillStyle(diskPercent(program))"></div>
            </div>
            <span class="disk-pct">{{ diskPercent(program) }}%</span>
          </div>
          <div class="disk-note">
            <div>服务器 {{ fmtBytes(server.disk_used) }} / {{ fmtBytes(server.disk_total) }}</div>
            <div>本程序占整个存储 {{ fmtBytes(program.disk_used) }} / {{ fmtBytes(program.disk_total) }}</div>
          </div>
        </div>
      </el-card>

      <!-- 磁盘 IO：数值 -->
      <el-card shadow="never" class="metric-card">
        <div class="metric-title">磁盘 IO</div>
        <div class="io-numeric">
          <div class="io-row info">
            <span class="io-scope">服务器</span>
            <span class="io-val"><b class="read">读 ↓</b> {{ fmtRate(server.disk_io_read) }}</span>
            <span class="io-val"><b class="write">写 ↑</b> {{ fmtRate(server.disk_io_write) }}</span>
          </div>
          <div class="io-row">
            <span class="io-scope">本程序</span>
            <span class="io-val"><b class="read">读 ↓</b> {{ fmtRate(program.disk_io_read) }}</span>
            <span class="io-val"><b class="write">写 ↑</b> {{ fmtRate(program.disk_io_write) }}</span>
          </div>
        </div>
      </el-card>

      <!-- 网络流量：合计 + 各网卡明细 -->
      <el-card shadow="never" class="metric-card">
        <div class="metric-title">网络流量</div>
        <div class="net-usage">
          <div class="io-row info">
            <span class="io-scope">服务器</span>
            <span class="io-val"><b class="recv">收 ↓</b> {{ fmtRate(server.net_recv) }}</span>
            <span class="io-val"><b class="sent">发 ↑</b> {{ fmtRate(server.net_sent) }}</span>
          </div>
          <div class="net-nics">
            <div v-for="nic in nicRows" :key="nic.name" class="net-nic-row">
              <span class="net-nic-name" :title="nic.name">{{ nic.name }}</span>
              <span class="net-nic-val">↓ {{ fmtRate(nic.recv) }}</span>
              <span class="net-nic-val">↑ {{ fmtRate(nic.sent) }}</span>
            </div>
            <div v-if="!nicRows.length" class="net-empty">暂无网卡速率数据</div>
          </div>
        </div>
      </el-card>
    </section>

    <!-- ============ 资源曲线（整合实时+历史，服务器与本程序同图） ============ -->
    <section class="chart-section">
      <div class="chart-header">
        <h3>资源曲线</h3>
        <div class="chart-actions">
          <el-radio-group v-model="hiRange" size="small" @change="onRangeChange">
            <el-radio-button label="1h">近 1 小时</el-radio-button>
            <el-radio-button label="6h">近 6 小时</el-radio-button>
            <el-radio-button label="24h">近 24 小时</el-radio-button>
            <el-radio-button label="7d">近 7 天</el-radio-button>
          </el-radio-group>
        </div>
      </div>
      <div v-loading="loading" class="chart-grid">
        <el-card shadow="never" class="chart-card"><div ref="cpuChartEl" class="chart-box"></div></el-card>
        <el-card shadow="never" class="chart-card"><div ref="memChartEl" class="chart-box"></div></el-card>
        <el-card shadow="never" class="chart-card"><div ref="diskChartEl" class="chart-box"></div></el-card>
        <el-card shadow="never" class="chart-card"><div ref="ioChartEl" class="chart-box"></div></el-card>
        <el-card shadow="never" class="chart-card wide"><div ref="netChartEl" class="chart-box"></div></el-card>
      </div>
    </section>

    <!-- ============ 资源配置弹窗 ============ -->
    <el-dialog
      v-model="showResourceConfigModal"
      title="资源配置"
      width="640px"
      :close-on-click-modal="false"
      :before-close="closeResourceConfigModal"
    >
      <el-form autocomplete="off" label-width="140px">
        <el-form-item label="启用监控">
          <el-switch v-model="resourceCfg.enabled" />
          <div class="field-hint">开启后本页采集并展示服务器整体与本程序的 CPU、内存、磁盘占用、磁盘 IO 与网络流量</div>
        </el-form-item>
        <el-form-item label="实时采样间隔">
          <div class="inline-number">
            <el-input-number v-model="resourceCfg.samplingInterval" :min="1" :max="60" />
            <span>秒</span>
          </div>
          <div class="field-hint">实时曲线按此频率在内存采样刷新（不落库）</div>
        </el-form-item>
        <el-form-item label="历史采集间隔">
          <div class="inline-number">
            <el-input-number v-model="resourceCfg.collectInterval" :min="10" :max="3600" />
            <span>秒</span>
          </div>
          <div class="field-hint">历史数据按此间隔落库，默认 60 秒（每分钟一条）</div>
        </el-form-item>
        <el-form-item label="历史保留天数">
          <div class="inline-number">
            <el-input-number v-model="resourceCfg.retentionDays" :min="1" :max="365" />
            <span>天</span>
          </div>
          <div class="field-hint">超出保留期的历史数据将被定期清理，默认 7 天</div>
        </el-form-item>
      </el-form>
      <template #footer>
        <el-space>
          <el-button @click="closeResourceConfigModal()">取消</el-button>
          <el-button type="primary" :loading="cfgSaving" :disabled="!cfgDirty" @click="saveResourceConfig">
            保存
          </el-button>
        </el-space>
      </template>
    </el-dialog>
  </div>
</template>

<script setup>
import { ref, shallowRef, reactive, computed, onMounted, onUnmounted, nextTick, watch } from 'vue'
import * as echarts from 'echarts/lib/echarts'
import 'echarts/lib/chart/gauge'
import 'echarts/lib/chart/line'
import 'echarts/lib/component/grid'
import 'echarts/lib/component/tooltip'
import 'echarts/lib/component/title'
import 'echarts/lib/component/legend'
import { Refresh, Setting } from '@element-plus/icons-vue'
import { ConfigApi, ResourceApi } from '@/api'
import { useTheme } from '@/composables/useTheme'
import { ElMessage } from 'element-plus'

// ============ 状态 ============
const loading = ref(false)
// 资源监控启用状态：null 表示未知（配置未加载 / 加载失败），不擅自假定已启用
const enabled = ref(null)
const collectorRunning = ref(false)
const samplingInterval = ref(5)
const hiRange = ref('1h')
// 实时数据来源：sse（服务端推送）/ polling（轮询兜底），未启用资源监控时为空
const realtimeMode = ref('')
const netNICs = ref([])

// ============ 资源配置（原位可编辑，随本页保存） ============
// 从 settings 迁移：本页展示监控数据，配置直接在本页维护。四项配置：
// enabled / samplingInterval / collectInterval / retentionDays
const resourceCfg = reactive({
  enabled: false,
  samplingInterval: 5,
  collectInterval: 60,
  retentionDays: 7
})
const cfgBaseline = ref('')
const cfgDirty = computed(() => cfgBaseline.value !== '' && JSON.stringify(resourceCfg) !== cfgBaseline.value)
const cfgSaving = ref(false)
const markCfgClean = () => { cfgBaseline.value = JSON.stringify(resourceCfg) }

// 弹窗编辑：打开时暂存，取消时回滚未保存的修改
const showResourceConfigModal = ref(false)
const cfgBackup = ref(null)
const openResourceConfigModal = () => {
  cfgBackup.value = { ...resourceCfg }
  showResourceConfigModal.value = true
}
const closeResourceConfigModal = (done) => {
  if (cfgBackup.value) Object.assign(resourceCfg, cfgBackup.value)
  if (typeof done === 'function') done()
  else showResourceConfigModal.value = false
}

// 读取资源配置切片（增量合并的独立顶层 key）
const loadResourceConfig = async () => {
  try {
    const res = await ConfigApi.get()
    if (!res.success || !res.data) throw new Error('配置数据为空')
    const rc = res.data.resource || {}
    resourceCfg.enabled = rc.enabled ?? false
    resourceCfg.samplingInterval = rc.sampling_interval ?? 5
    resourceCfg.collectInterval = rc.collect_interval ?? 60
    resourceCfg.retentionDays = rc.retention_days ?? 7
    markCfgClean()
    return res.data
  } catch (e) {
    console.error('读取资源监控配置失败', e)
    ElMessage.error('加载配置失败')
    return null
  }
}

// 保存资源配置：只提交 resource 顶层切片，后端按节点增量合并，不影响其它配置
const saveResourceConfig = async () => {
  cfgSaving.value = true
  try {
    const res = await ConfigApi.save({
      resource: {
        enabled: resourceCfg.enabled,
        sampling_interval: resourceCfg.samplingInterval,
        collect_interval: resourceCfg.collectInterval,
        retention_days: resourceCfg.retentionDays
      }
    })
    if (res.success) {
      markCfgClean()
      showResourceConfigModal.value = false
      ElMessage.success(res.message || '配置已保存并生效')
      // 启用状态可能变化，重新校准实时采集
      enabled.value = resourceCfg.enabled
      if (resourceCfg.enabled) {
        startRealtime()
      } else {
        stopRealtime()
      }
      // 立即拉一帧快照，同步显示最新采集状态
      await loadSnapshot()
    } else {
      ElMessage.error(res.message || '保存失败')
    }
  } catch (e) {
    console.error('保存资源监控配置失败', e)
    ElMessage.error('保存失败')
  } finally {
    cfgSaving.value = false
  }
}

const emptyPoint = {
  cpu: 0, memory: 0, memory_total: 0,
  disk_used: 0, disk_total: 0, disk_io_read: 0, disk_io_write: 0,
  net_recv: 0, net_sent: 0
}
const server = reactive({ ...emptyPoint })
const program = reactive({ ...emptyPoint })

const hardware = reactive({
  hostname: '', os: '', arch: '', kernel: '',
  cpu: {}, memory: {}, disks: [], disk_total: 0, nics: []
})

// ============ 格式化 ============
const fmtPercent = (v) => (v == null ? '-' : `${Number(v).toFixed(1)}%`)
const memPercent = ({ memory, memory_total }) =>
  memory_total > 0 ? Math.min(100, Math.round((memory / memory_total) * 1000) / 10) : 0
const diskPercent = ({ disk_used, disk_total }) =>
  disk_total > 0 ? Math.min(100, Math.round((disk_used / disk_total) * 1000) / 10) : 0

// 容量展示：统一以 G 为主单位（内存等小容量场景更直观），超过 1024G 折算为 T
function fmtCapacity(bytes) {
  const n = Number(bytes) || 0
  if (n <= 0) return '0 G'
  const g = n / 1024 ** 3
  if (g >= 1024) return `${(g / 1024).toFixed(2)} T`
  return `${g >= 100 ? g.toFixed(0) : g.toFixed(1)} G`
}
// 内存具体值：固定 G 单位，保留两位小数
const fmtGB = (bytes) => `${((Number(bytes) || 0) / 1024 ** 3).toFixed(2)} G`
const fmtGHz = (mhz) => `${(Number(mhz) / 1000).toFixed(2)} GHz`
const fmtCache = (kb) => (kb >= 1024 ? `${(kb / 1024).toFixed(1)} MB` : `${kb} KB`)

// 磁盘占用：用量越高背景色越偏红
const usageColor = (pct) => pct >= 90 ? 'var(--el-color-danger)' : pct >= 70 ? 'var(--el-color-warning)' : 'var(--el-color-success)'
const fillStyle = (pct) => ({ width: `${pct}%`, background: usageColor(pct) })

function fmtBytes(n) {
  n = Number(n) || 0
  if (n <= 0) return '0 B'
  const units = ['B', 'KB', 'MB', 'GB', 'TB', 'PB']
  let i = 0
  while (n >= 1024 && i < units.length - 1) { n /= 1024; i++ }
  return `${n >= 100 ? n.toFixed(0) : n.toFixed(1)} ${units[i]}`
}
function fmtRate(bytesPerSec) {
  bytesPerSec = Number(bytesPerSec) || 0
  if (bytesPerSec <= 0) return '0 B/s'
  const units = ['B', 'KB', 'MB', 'GB', 'TB']
  let n = bytesPerSec
  let i = 0
  while (n >= 1024 && i < units.length - 1) { n /= 1024; i++ }
  return `${n >= 100 ? n.toFixed(0) : n.toFixed(1)} ${units[i]}/s`
}

// 后端按当前速率降序返回网卡列表，若按序截断会随流量变化"轮换"显示不同网卡；
// 这里全部展示并按名称排序，保证每块网卡都能看到且行序稳定。
const nicRows = computed(() => [...netNICs.value].sort((a, b) => String(a.name).localeCompare(String(b.name))))
const diskSummary = computed(() => {
  const d = hardware.disks || []
  if (!d.length) return '未采集到磁盘信息'
  const head = d.slice(0, 3).map((x) => `${x.mountpoint || x.device} ${fmtCapacity(x.total)}`).join(' · ')
  return d.length > 3 ? `${head} 等 ${d.length} 项` : head
})
const nicSummary = computed(() => {
  const n = hardware.nics || []
  if (!n.length) return '未采集到网卡信息'
  const head = n.slice(0, 3).map((x) => `${x.name} ${x.speed_mbps ? x.speed_mbps + ' Mbps' : '速率未知'}`).join(' · ')
  return n.length > 3 ? `${head} 等 ${n.length} 块` : head
})

const ORANGE = '#FFA500'
const BLUE = '#2080f0'
// 占用率 label 的 rich 文本样式：名称用灰色小字，数值用对应 scope 的颜色加粗
const labelRich = {
  n: { fontSize: 11, color: '#909399' },
  sv: { fontSize: 12, fontWeight: 'bold', color: ORANGE, padding: [0, 8, 0, 2] },
  pv: { fontSize: 12, fontWeight: 'bold', color: BLUE, padding: [0, 0, 0, 2] }
}
const { isDark } = useTheme()

// ============ ECharts 实例 ============
const cpuGaugeEl = ref(null)
const memGaugeEl = ref(null)
const cpuChartEl = ref(null)
const memChartEl = ref(null)
const diskChartEl = ref(null)
const ioChartEl = ref(null)
const netChartEl = ref(null)

// 图表实例必须用 shallowRef：ref 会把 ECharts 实例及其内部模型/坐标系对象包成响应式 Proxy，
// 导致 resize 时 seriesModel.coordinateSystem 读不到（ECharts 报 "reading 'type'"）。
const gaugeCpu = shallowRef(null)
const gaugeMem = shallowRef(null)
const chCpu = shallowRef(null)
const chMem = shallowRef(null)
const chDisk = shallowRef(null)
const chIo = shallowRef(null)
const chNet = shallowRef(null)

// 实时缓冲（内存 5 秒采样）与最近一次历史数据，用于整合渲染
const rtRealtime = { server: [], program: [] }
const lastHist = { server: [], program: [] }

// ============ 顶部仪表盘 ============
// 单仪表盘承载服务器/本程序两条指针；当前 ECharts 为 v4，gauge 的 title/detail 仅支持
// 系列级配置，故用一条 rich 文本同时展示两个 scope 的占用率 label。
function gaugeBaseOption() {
  return {
    // 每帧 merge 更新指针位置，动画会让指针持续走过渡，关闭以免周期性掉帧
    animation: false,
    series: [{
      type: 'gauge', min: 0, max: 100, startAngle: 210, endAngle: -30,
      radius: '82%', center: ['50%', '50%'],
      axisLine: { lineStyle: { width: 10 } },
      axisTick: { show: false }, splitLine: { show: false },
      axisLabel: { show: false },
      pointer: { show: true, length: '55%', width: 5 },
      title: { show: false },
      detail: {
        show: true, width: 'auto', offsetCenter: ['0%', '58%'],
        rich: labelRich, padding: [0, 0]
      },
      data: []
    }]
  }
}

// 初始化仪表盘基础配置（仅一次，后续只 merge 数据）
function initGauges() {
  gaugeCpu.value?.setOption(gaugeBaseOption())
  gaugeMem.value?.setOption(gaugeBaseOption())
}

// 上一帧仪表盘数值：值未变化时跳过 setOption（空帧、重复帧不做无谓重绘）
let lastGauge = { cpuS: NaN, cpuP: NaN, memS: NaN, memP: NaN }

function renderGauges() {
  const cpuS = +Number(server.cpu || 0).toFixed(1)
  const cpuP = +Number(program.cpu || 0).toFixed(1)
  const memS = memPercent(server)
  const memP = memPercent(program)

  // 仪表盘每帧刷新，使用 merge 更新（不传 notMerge）只改数据与文本，避免整图重建
  if (cpuS !== lastGauge.cpuS || cpuP !== lastGauge.cpuP) {
    lastGauge.cpuS = cpuS
    lastGauge.cpuP = cpuP
    gaugeCpu.value?.setOption({
      series: [{
        detail: {
          formatter: () => `{n|服务器} {sv|${fmtPercent(server.cpu)}}\n{n|本程序} {pv|${fmtPercent(program.cpu)}}`
        },
        data: [
          { value: cpuS, name: '服务器', itemStyle: { color: ORANGE } },
          { value: cpuP, name: '本程序', itemStyle: { color: BLUE } }
        ]
      }]
    })
  }

  if (memS !== lastGauge.memS || memP !== lastGauge.memP) {
    lastGauge.memS = memS
    lastGauge.memP = memP
    gaugeMem.value?.setOption({
      series: [{
        detail: {
          formatter: () => `{n|服务器} {sv|${fmtPercent(memPercent(server))}}\n{n|本程序} {pv|${fmtPercent(memPercent(program))}}`
        },
        data: [
          { value: memS, name: '服务器', itemStyle: { color: ORANGE } },
          { value: memP, name: '本程序', itemStyle: { color: BLUE } }
        ]
      }]
    })
  }
}

// ============ 曲线（实时+历史整合，服务器与程序同图，动态追加刷新） ============
// 数据点统一存储为 [timestamp, value...]；内存序列额外携带使用量/总量字节用于 tooltip。
const seriesData = {}
const seriesKeys = [
  'cpu-s', 'cpu-p', 'mem-s', 'mem-p',
  'disk-s', 'disk-p', 'ioR-s', 'ioR-p', 'ioW-s', 'ioW-p',
  'netR-s', 'netS-s'
]
for (const k of seriesKeys) seriesData[k] = []

const seriesVal = {
  'cpu-s': (pt) => [+Number(pt.cpu || 0).toFixed(2)],
  'cpu-p': (pt) => [+Number(pt.cpu || 0).toFixed(2)],
  'mem-s': (pt) => [memPercent(pt), pt.memory || 0, pt.memory_total || 0],
  'mem-p': (pt) => [memPercent(pt), pt.memory || 0, pt.memory_total || 0],
  'disk-s': (pt) => [pt.disk_used || 0],
  'disk-p': (pt) => [pt.disk_used || 0],
  'ioR-s': (pt) => [pt.disk_io_read || 0],
  'ioR-p': (pt) => [pt.disk_io_read || 0],
  'ioW-s': (pt) => [pt.disk_io_write || 0],
  'ioW-p': (pt) => [pt.disk_io_write || 0],
  'netR-s': (pt) => [pt.net_recv || 0],
  'netS-s': (pt) => [pt.net_sent || 0]
}
const scopeKeys = (scope) => seriesKeys.filter((k) => k.endsWith('-' + scope))

function rangeMs(r) {
  switch (r) {
    case '1h': return 3600e3
    case '6h': return 6 * 3600e3
    case '24h': return 24 * 3600e3
    case '7d': return 7 * 24 * 3600e3
    default: return 3600e3
  }
}

function mergePoints(histPts, recentPts, from) {
  const map = new Map()
  for (const p of histPts || []) if (p.timestamp >= from) map.set(p.timestamp, p)
  for (const p of recentPts || []) if (p.timestamp >= from) map.set(p.timestamp, p)
  return [...map.values()].sort((a, b) => a.timestamp - b.timestamp)
}

// 依据 lastHist + rtRealtime 重建各序列数据（受当前时间窗口约束）
function rebuildSeries() {
  const from = Date.now() - rangeMs(hiRange.value)
  const s = mergePoints(lastHist.server, rtRealtime.server, from)
  const p = mergePoints(lastHist.program, rtRealtime.program, from)
  const src = { s, p }
  for (const key of seriesKeys) {
    const scope = key.slice(-1)
    const arr = seriesData[key]
    arr.length = 0
    const val = seriesVal[key]
    for (const pt of src[scope]) arr.push([pt.timestamp, ...val(pt)])
  }
}

function lineSeries(name, data, color) {
  return {
    name, type: 'line', showSymbol: false, smooth: true, data,
    // 时间序列按 lttb 下采样：7d 窗口下点数远大于像素宽度，采样后绘制成本大幅下降
    sampling: 'lttb',
    lineStyle: { width: 1.5, color }, itemStyle: { color },
    areaStyle: { opacity: 0.08, color }
  }
}

function axisTheme() {
  return isDark.value
    ? { tick: '#8a8f98', line: '#3a3f45', text: '#c8ccd2' }
    : { tick: '#909399', line: '#e4e7ed', text: '#606266' }
}

function mkOption({ title, yMax, yName, yFormatter, valueFormatter, customTooltip, series, withLabels = false }) {
  const t = axisTheme()
  return {
    // 曲线每帧（默认 5 秒）追加数据，开启动画会让所有序列反复走过渡，
    // 造成周期性掉帧；实时监控场景直接关闭动画。
    animation: false,
    title: {
      text: title,
      subtext: '',
      textStyle: { fontSize: 13, fontWeight: 600, color: t.text },
      subtextStyle: { rich: labelRich },
      left: 4, top: 2
    },
    legend: { top: 2, right: 8, itemWidth: 12, itemHeight: 8, textStyle: { fontSize: 11, color: t.text } },
    grid: { left: 52, right: 16, top: withLabels ? 48 : 36, bottom: 28 },
    xAxis: { type: 'time', min: () => Date.now() - rangeMs(hiRange.value), max: () => Date.now(), axisLine: { lineStyle: { color: t.line } }, axisLabel: { fontSize: 10, color: t.tick } },
    yAxis: { type: 'value', min: 0, max: yMax, name: yName, axisLine: { lineStyle: { color: t.line } }, axisLabel: { fontSize: 10, color: t.tick, formatter: yFormatter }, splitLine: { lineStyle: { color: t.line } } },
    tooltip: {
      trigger: 'axis', confine: true,
      formatter: customTooltip || ((params) => mkTooltip(params, valueFormatter))
    },
    series
  }
}

function mkTooltip(params, valueFormatter) {
  if (!params || !params.length) return ''
  const p = params[0]
  const d = new Date(p.value[0])
  const pad = (x) => String(x).padStart(2, '0')
  let html = `${d.getMonth() + 1}/${d.getDate()} ${pad(d.getHours())}:${pad(d.getMinutes())}:${pad(d.getSeconds())}`
  for (const item of params) {
    const v = valueFormatter ? valueFormatter(item.value[1]) : item.value[1]
    html += `<br/>${item.marker}${item.seriesName}: <b>${v}</b>`
  }
  return html
}

// 内存 tooltip：显示占用率 + 已用/总量（G）；本程序仅展示已用（RSS）
function memTooltip(params) {
  if (!params || !params.length) return ''
  const p = params[0]
  const d = new Date(p.value[0])
  const pad = (x) => String(x).padStart(2, '0')
  let html = `${d.getMonth() + 1}/${d.getDate()} ${pad(d.getHours())}:${pad(d.getMinutes())}:${pad(d.getSeconds())}`
  for (const item of params) {
    const pct = Number(item.value[1] || 0)
    const used = Number(item.value[2] || 0)
    const total = Number(item.value[3] || 0)
    const detail = item.seriesName === '本程序'
      ? `(${fmtGB(used)})`
      : `(${fmtGB(used)} / ${fmtGB(total)})`
    html += `<br/>${item.marker}${item.seriesName}: <b>${pct.toFixed(1)}%</b> <span style="color:#a0a4ab">${detail}</span>`
  }
  return html
}

// ============ 动态刷新（官方 BP：持有一个 option，往数据数组 push，merge setOption） ============
// chartOpt 对象持久持有，其 series.data 引用 seriesData 数组；
// xAxis.min/max 为函数，每次渲染按 now 重新求值，实现窗口自动滚动。
const chartOpt = { cpu: null, mem: null, disk: null, io: null, net: null }
const chartRefs = { cpu: chCpu, mem: chMem, disk: chDisk, io: chIo, net: chNet }
const chartNames = ['cpu', 'mem', 'disk', 'io', 'net']

function buildChartOpt() {
  chartOpt.cpu = mkOption({
    title: 'CPU 占用率', yName: '%', yMax: 100, withLabels: true,
    valueFormatter: (v) => `${Number(v).toFixed(1)}%`,
    series: [
      lineSeries('服务器', seriesData['cpu-s'], ORANGE),
      lineSeries('本程序', seriesData['cpu-p'], BLUE)
    ]
  })

  chartOpt.mem = mkOption({
    title: '内存占用（%）', yName: '%', yMax: 100, withLabels: true,
    customTooltip: memTooltip,
    series: [
      lineSeries('服务器', seriesData['mem-s'], ORANGE),
      lineSeries('本程序', seriesData['mem-p'], BLUE)
    ]
  })

  chartOpt.disk = mkOption({
    title: '磁盘占用',
    valueFormatter: (v) => fmtBytes(v), yFormatter: (v) => fmtBytes(v),
    series: [
      lineSeries('服务器', seriesData['disk-s'], ORANGE),
      lineSeries('本程序', seriesData['disk-p'], BLUE)
    ]
  })

  chartOpt.io = mkOption({
    title: '磁盘 IO',
    valueFormatter: (v) => fmtRate(v), yFormatter: (v) => fmtRate(v),
    series: [
      lineSeries('服务器读', seriesData['ioR-s'], ORANGE),
      lineSeries('服务器写', seriesData['ioW-s'], '#B97700'),
      lineSeries('本程序读', seriesData['ioR-p'], BLUE),
      lineSeries('本程序写', seriesData['ioW-p'], '#5B8FF9')
    ]
  })

  chartOpt.net = mkOption({
    title: '网络流量（服务器合计）',
    valueFormatter: (v) => fmtRate(v), yFormatter: (v) => fmtRate(v),
    series: [
      lineSeries('接收', seriesData['netR-s'], '#2080f0'),
      lineSeries('发送', seriesData['netS-s'], '#e6a23c')
    ]
  })
}

// 当前 ECharts 为 v4，折线无 endLabel；用标题副文本（rich）把最新占用率直接标在图上
function syncChartLabels() {
  if (chartOpt.cpu) {
    chartOpt.cpu.title.subtext = `{n|服务器} {sv|${fmtPercent(server.cpu)}}   {n|本程序} {pv|${fmtPercent(program.cpu)}}`
  }
  if (chartOpt.mem) {
    chartOpt.mem.title.subtext = `{n|服务器} {sv|${fmtPercent(memPercent(server))}}   {n|本程序} {pv|${fmtPercent(memPercent(program))}}`
  }
}

// 全量绘制（初始加载 / 切换时间范围）
function drawAll() {
  buildChartOpt()
  syncChartLabels()
  for (const name of chartNames) chartRefs[name].value?.setOption(chartOpt[name])
}

// 主题切换时重建 option（series.data 仍引用 seriesData 数组，不中断动态推流）
watch(isDark, () => drawAll())

function lastTs(arr) {
  let m = -Infinity
  for (const it of arr) if (it[0] > m) m = it[0]
  return m
}

// 各图表包含的序列 key（顺序需与 buildChartOpt 中 series 顺序一致，供局部 merge 按索引更新）
const chartSeriesKeys = {
  cpu: ['cpu-s', 'cpu-p'],
  mem: ['mem-s', 'mem-p'],
  disk: ['disk-s', 'disk-p'],
  io: ['ioR-s', 'ioW-s', 'ioR-p', 'ioW-p'],
  net: ['netR-s', 'netS-s']
}

// 追加式刷新：把新到达的实时点 push 进 seriesData，再对「有新点」的图表做局部 merge。
// 只传 series/title 的增量，不重建整份 option（含 tooltip/formatter/坐标轴配置）。
function liveRefresh() {
  if (!chartOpt.cpu) return
  const from = Date.now() - rangeMs(hiRange.value)
  const changed = new Set()
  for (const scope of ['s', 'p']) {
    const recent = scope === 's' ? rtRealtime.server : rtRealtime.program
    let anchor = -Infinity
    for (const key of scopeKeys(scope)) anchor = Math.max(anchor, lastTs(seriesData[key]))
    const tail = recent
      .filter((pt) => pt.timestamp > anchor && pt.timestamp >= from)
      .sort((a, b) => a.timestamp - b.timestamp)
    if (!tail.length) continue
    for (const key of scopeKeys(scope)) {
      const val = seriesVal[key]
      const arr = seriesData[key]
      for (const pt of tail) arr.push([pt.timestamp, ...val(pt)])
      changed.add(key)
    }
  }

  // 本帧没有新点（数据未变化）：所有图表都跳过重绘
  if (!changed.size) return

  // 裁剪窗口外旧点，控制数据量（同一数组引用，merge 会重新读取）
  for (const key of seriesKeys) {
    const arr = seriesData[key]
    while (arr.length && arr[0][0] < from) arr.shift()
  }

  syncChartLabels()
  for (const name of chartNames) {
    const keys = chartSeriesKeys[name]
    if (!keys.some((k) => changed.has(k))) continue
    const partial = { series: keys.map((k) => ({ data: seriesData[k] })) }
    // CPU/内存图标题上带最新占用率，随数据一起更新
    if (name === 'cpu' || name === 'mem') {
      partial.title = { subtext: chartOpt[name].title.subtext }
    }
    chartRefs[name].value?.setOption(partial)
  }
}

// ============ 数据获取 ============
function applyPoint(target, p) {
  target.cpu = p?.cpu ?? 0
  target.memory = p?.memory ?? 0
  target.memory_total = p?.memory_total ?? 0
  target.disk_used = p?.disk_used ?? 0
  target.disk_total = p?.disk_total ?? 0
  target.disk_io_read = p?.disk_io_read ?? 0
  target.disk_io_write = p?.disk_io_write ?? 0
  target.net_recv = p?.net_recv ?? 0
  target.net_sent = p?.net_sent ?? 0
}

// 浅层对象比较：硬件信息字段均为标量，无需 JSON 序列化（每帧都做，序列化成本高）
function shallowEqual(a, b) {
  if (a === b) return true
  if (!a || !b) return false
  const ka = Object.keys(a)
  if (ka.length !== Object.keys(b).length) return false
  return ka.every((k) => a[k] === b[k])
}

// 数组内每项都是标量字段对象时逐项浅比较
function sameRows(a, b) {
  if (a === b) return true
  if (!Array.isArray(a) || !Array.isArray(b) || a.length !== b.length) return false
  for (let i = 0; i < a.length; i++) {
    if (!shallowEqual(a[i], b[i])) return false
  }
  return true
}

function applyHardware(hw) {
  if (!hw) return
  // 硬件配置变化极少（服务端 10 分钟才刷新一次），逐字段比较后再赋值，
  // 避免每帧把新对象/数组写进响应式状态，触发顶部硬件卡片整体重渲染
  if (hardware.hostname !== (hw.hostname || '')) hardware.hostname = hw.hostname || ''
  if (hardware.os !== (hw.os || '')) hardware.os = hw.os || ''
  if (hardware.arch !== (hw.arch || '')) hardware.arch = hw.arch || ''
  if (hardware.kernel !== (hw.kernel || '')) hardware.kernel = hw.kernel || ''
  if (hardware.disk_total !== (hw.disk_total || 0)) hardware.disk_total = hw.disk_total || 0
  if (!shallowEqual(hardware.cpu, hw.cpu || {})) hardware.cpu = hw.cpu || {}
  if (!shallowEqual(hardware.memory, hw.memory || {})) hardware.memory = hw.memory || {}
  if (!sameRows(hardware.disks, hw.disks || [])) hardware.disks = hw.disks || []
  if (!sameRows(hardware.nics, hw.nics || [])) hardware.nics = hw.nics || []
}

// 合并实时点：SSE 帧只携带最近若干个点（增量），按时间戳去重后按升序保存在内存里。
// 上限与后端内存缓冲一致（720 点），保证长时间打开页面不会无限增长。
const RT_MAX_POINTS = 720
function mergeRecent(dst, incoming) {
  if (!Array.isArray(incoming) || !incoming.length) return dst
  const tailTs = dst.length ? dst[dst.length - 1].timestamp : -Infinity
  if (incoming.every((p) => p.timestamp > tailTs)) {
    // 常见路径（增量帧）：全部新于末尾，直接追加，避免每帧 Map + sort
    for (const p of incoming) dst.push(p)
  } else {
    // 慢路径（首帧/重连补齐/轮询全量快照）：按时间戳去重后重排
    const map = new Map()
    for (const p of dst) map.set(p.timestamp, p)
    for (const p of incoming) map.set(p.timestamp, p)
    const merged = [...map.values()].sort((a, b) => a.timestamp - b.timestamp)
    dst.length = 0
    dst.push(...merged)
  }
  if (dst.length > RT_MAX_POINTS) dst.splice(0, dst.length - RT_MAX_POINTS)
  return dst
}

// 应用一帧实时数据（SSE 帧与轮询快照结构一致；SSE 的 recent 为增量）
function applyRealtime(d) {
  if (!d) return
  collectorRunning.value = !!d.running
  if (d.sampling_interval) samplingInterval.value = d.sampling_interval
  applyHardware(d.hardware)
  applyPoint(server, d.server)
  applyPoint(program, d.program)
  const nics = Array.isArray(d.net_nics) ? d.net_nics : []
  if (!sameRows(netNICs.value, nics)) netNICs.value = nics
  rtRealtime.server = mergeRecent(rtRealtime.server, d.server_recent)
  rtRealtime.program = mergeRecent(rtRealtime.program, d.program_recent)
  renderGauges()
  liveRefresh()
}

async function loadSnapshot() {
  try {
    const res = await ResourceApi.snapshot()
    applyRealtime(res.data || {})
  } catch { /* 网络异常时保留上次数据 */ }
}

async function loadHistory() {
  try {
    const [rs, rp] = await Promise.all([
      ResourceApi.history('server', hiRange.value),
      ResourceApi.history('program', hiRange.value)
    ])
    lastHist.server = rs.data?.points || []
    lastHist.program = rp.data?.points || []
    rebuildSeries()
    drawAll()
    renderGauges()
  } catch { /* 保留上次数据 */ }
}

async function refreshAll() {
  loading.value = true
  try {
    // 快照与历史互不依赖，并行拉取（原先串行会多等一个 RTT）
    await Promise.all([loadSnapshot(), loadHistory()])
  } finally {
    loading.value = false
  }
}

function onRangeChange() {
  loadHistory()
}

// ============ 实时通道：SSE（fetch 流式）优先，失败/不支持时降级为轮询 ============
// fetch 流式读取同源 URL，登录凭证由后端 HttpOnly Cookie 自动携带（与 vue/lite 统一会话），
// 无需手动附加 Authorization 头；按 "data: {json}\n\n" 帧解析。
// 断流处理：正常 EOF（如服务端重启）自动重连；连续失败达阈值则降级为轮询。
const SSE_URL = '/api/v1/web/admin/resource/stream'
const SSE_RETRY_MAX = 5          // 连续重连失败次数上限，超过则降级轮询
const SSE_HEALTHY_MS = 30000     // 连接存活超过该时长即视为健康，重置重连计数
let sseCtrl = null       // AbortController，停止时中断 fetch 流
let sseReader = null
let sseErrors = 0        // 连续网络失败计数（决定是否降级轮询）
let sseRetry = 0         // 连续重连计数（决定退避与降级）
let sseRetryTimer = null
let pollTimer = null

function clearSSERetry() {
  if (sseRetryTimer) { clearTimeout(sseRetryTimer); sseRetryTimer = null }
}

// 断流后安排重连：指数退避（1s → 30s），超过上限降级轮询
function scheduleSSEReconnect() {
  if (!enabled.value || document.hidden) return
  if (sseRetry >= SSE_RETRY_MAX) {
    stopSSE()
    startPolling()
    return
  }
  const delay = Math.min(30000, 1000 * 2 ** sseRetry)
  sseRetry++
  clearSSERetry()
  sseRetryTimer = setTimeout(() => {
    sseRetryTimer = null
    if (enabled.value && !document.hidden) startSSE()
  }, delay)
}

function startSSE() {
  if (typeof window === 'undefined' || !window.fetch) { startPolling(); return }
  if (!localStorage.getItem('token')) { startPolling(); return }
  stopPolling()
  clearSSERetry()
  const ctrl = new AbortController()
  sseCtrl = ctrl
  let connectAt = Date.now()
  // 连接结束（EOF / 异常）后的统一收尾：判断是重连还是降级轮询
  const onEnd = (err) => {
    if (ctrl.signal.aborted) return
    if (sseCtrl === ctrl) sseCtrl = null
    // 连接曾稳定存活：视为健康断开（如服务端重启），重置计数并尽快重连
    if (Date.now() - connectAt >= SSE_HEALTHY_MS) {
      sseErrors = 0
      sseRetry = 0
      scheduleSSEReconnect()
      return
    }
    if (err) sseErrors++
    if (sseErrors >= 2) { stopSSE(); startPolling(); return }
    scheduleSSEReconnect()
  }
  // 同源 fetch 默认携带 Cookie，作为登录凭证（HttpOnly 脚本不可读，无需手动附加）
  fetch(SSE_URL, {
    signal: ctrl.signal
  }).then(async (resp) => {
    if (ctrl.signal.aborted) return
    if (!resp.ok || !resp.body) {
      onEnd(true)
      return
    }
    realtimeMode.value = 'sse'
    sseErrors = 0
    connectAt = Date.now()
    const reader = resp.body.getReader()
    sseReader = reader
    const decoder = new TextDecoder()
    let buffer = ''
    try {
      for (;;) {
        const { done, value } = await reader.read()
        if (done || ctrl.signal.aborted) break
        buffer += decoder.decode(value, { stream: true })
        // 按 SSE 帧分隔（data: ...\n\n）逐帧解析，丢给 applyRealtime
        let sep
        while ((sep = buffer.indexOf('\n\n')) >= 0) {
          const block = buffer.slice(0, sep)
          buffer = buffer.slice(sep + 2)
          const line = block
            .split('\n')
            .find((l) => l.startsWith('data:'))
          if (!line) continue
          try { applyRealtime(JSON.parse(line.slice(5).trim())) } catch { /* 忽略异常帧 */ }
        }
      }
      // 正常 EOF：服务端关闭连接（重启/代理超时），自动重连而不是永久停更
      onEnd(false)
    } catch (err) {
      // 主动中止忽略；网络中断计入连续失败
      if (!ctrl.signal.aborted) onEnd(true)
    }
  }).catch(() => {
    onEnd(true)
  })
}

function stopSSE() {
  clearSSERetry()
  if (sseCtrl) { sseCtrl.abort(); sseCtrl = null }
  sseReader = null
  sseErrors = 0
  sseRetry = 0
}

function startPolling() {
  stopPolling()
  realtimeMode.value = 'polling'
  const delay = Math.max(1000, (samplingInterval.value || 5) * 1000)
  pollTimer = setTimeout(() => {
    loadSnapshot().finally(() => {
      // 页面隐藏时不再续期，待重新可见时由 onVisibilityChange 恢复
      if (!document.hidden) startPolling()
    })
  }, delay)
}

function stopPolling() {
  if (pollTimer) { clearTimeout(pollTimer); pollTimer = null }
}

function startRealtime() {
  if (!enabled.value) return
  startSSE()
}

function stopRealtime() {
  stopSSE()
  stopPolling()
  realtimeMode.value = ''
}

// ============ 生命周期 ============
// resize 节流：窗口拖动时每像素都会触发，直接 resize 7 个 ECharts 实例会明显掉帧。
// 用 rAF 合并到每帧最多一次。
let resizeRAF = 0
const resizeHandler = () => {
  if (resizeRAF) return
  resizeRAF = requestAnimationFrame(() => {
    resizeRAF = 0
    for (const c of [gaugeCpu, gaugeMem, chCpu, chMem, chDisk, chIo, chNet]) c.value?.resize()
  })
}

onMounted(async () => {
  await nextTick()
  gaugeCpu.value = echarts.init(cpuGaugeEl.value)
  gaugeMem.value = echarts.init(memGaugeEl.value)
  chCpu.value = echarts.init(cpuChartEl.value)
  chMem.value = echarts.init(memChartEl.value)
  chDisk.value = echarts.init(diskChartEl.value)
  chIo.value = echarts.init(ioChartEl.value)
  chNet.value = echarts.init(netChartEl.value)
  initGauges()
  renderGauges()

  // 读取配置（含 resource 切片）；失败时内部已提示并返回 null，启用状态保持 unknown（null），
  // 不擅自回退为「已启用」，也不启动实时采集（后端可能不可用）
  const cfg = await loadResourceConfig()
  enabled.value = cfg?.resource?.enabled !== false

  await Promise.all([loadSnapshot(), loadHistory()])

  window.addEventListener('resize', resizeHandler)
  document.addEventListener('visibilitychange', onVisibilityChange)
  startRealtime()
})

// 页面切换到后台时断开实时通道（不发起请求）；重新可见时立即同步一次并恢复
function onVisibilityChange() {
  if (document.hidden) {
    stopRealtime()
  } else {
    loadSnapshot().finally(() => startRealtime())
  }
}

onUnmounted(() => {
  stopRealtime()
  document.removeEventListener('visibilitychange', onVisibilityChange)
  window.removeEventListener('resize', resizeHandler)
  if (resizeRAF) { cancelAnimationFrame(resizeRAF); resizeRAF = 0 }
  for (const c of [gaugeCpu, gaugeMem, chCpu, chMem, chDisk, chIo, chNet]) c.value?.dispose()
})
</script>

<style lang="less" scoped>
@import '@/styles/variables.less';

.admin-resource {
  padding: @spacing-md @spacing-lg;

  .hardware-section {
    margin-bottom: 16px;

    .hardware-card {
      :deep(.el-card__body) { padding: 14px 18px; }

      .hardware-head {
        display: flex;
        align-items: baseline;
        flex-wrap: wrap;
        gap: 10px;
        margin-bottom: 12px;
        padding-bottom: 10px;
        border-bottom: 1px solid var(--el-border-color-lighter);

        .hw-hostname { font-size: 15px; font-weight: 600; color: @text-color; }
        .hw-meta { font-size: 12px; color: @text-color-secondary; }
      }

      .hardware-grid {
        display: grid;
        grid-template-columns: repeat(auto-fit, minmax(200px, 1fr));
        gap: 14px 24px;
      }

      .hw-item {
        min-width: 0;

        .hw-label {
          font-size: 12px;
          color: @text-color-secondary;
          margin-bottom: 4px;
        }
        .hw-value {
          font-size: 14px;
          font-weight: 600;
          color: @text-color;
          overflow: hidden;
          text-overflow: ellipsis;
          white-space: nowrap;
        }
        .hw-sub {
          margin-top: 2px;
          font-size: 12px;
          color: @text-color-placeholder;
          line-height: 1.5;
          word-break: break-all;
        }
      }
    }
  }

  .metric-grid {
    display: grid;
    grid-template-columns: repeat(auto-fit, minmax(220px, 1fr));
    gap: 16px;
    margin-bottom: 20px;

    .metric-card {
      .metric-title { font-size: 13px; color: @text-color-secondary; margin-bottom: 8px; }

      .gauge-box { width: 100%; height: 200px; }
      .mem-detail {
        margin-top: 6px;
        padding-top: 6px;
        border-top: 1px dashed var(--el-border-color-lighter);
        font-size: 12px;
        color: @text-color-secondary;
        line-height: 1.7;
        .mem-scope { display: inline-block; width: 46px; color: @text-color-placeholder; }
        b { color: @text-color; font-variant-numeric: tabular-nums; }
      }

      .disk-usage { padding: 12px 4px; }
      .disk-row {
        display: flex;
        align-items: center;
        gap: 8px;
        margin-bottom: 14px;
        .disk-label { width: 46px; flex: none; font-size: 12px; color: @text-color-secondary; }
        .disk-bar {
          flex: 1; height: 14px; border-radius: 7px;
          background: var(--el-fill-color-light); overflow: hidden;
        }
        .disk-fill { height: 100%; border-radius: 7px; transition: width .4s ease; }
        .disk-pct { width: 42px; text-align: right; font-size: 13px; font-weight: 600; color: @text-color; }
      }
      .disk-note { font-size: 11px; color: @text-color-placeholder; line-height: 1.7; }

      .io-numeric { padding: 10px 2px; display: flex; flex-direction: column; gap: 14px; }
      .io-row { display: flex; align-items: baseline; gap: 10px; font-size: 13px; }
      .io-scope {
        flex: none; font-size: 12px; color: @text-color-secondary;
      }
      .io-scope.info { color: @text-color; }
      .io-val { font-variant-numeric: tabular-nums; color: @text-color; }
      .io-val b.read { color: var(--el-color-danger); font-weight: 600; }
      .io-val b.write { color: var(--el-color-success); font-weight: 600; }
      .io-val b.recv { color: var(--el-color-primary); font-weight: 600; }
      .io-val b.sent { color: var(--el-color-warning); font-weight: 600; }

      .net-usage { padding: 10px 2px; display: flex; flex-direction: column; gap: 10px; }
      .net-nics {
        display: flex;
        flex-direction: column;
        gap: 6px;
        padding-top: 8px;
        border-top: 1px dashed var(--el-border-color-lighter);
      }
      .net-nic-row {
        display: flex;
        align-items: baseline;
        gap: 8px;
        font-size: 12px;
        color: @text-color-secondary;
      }
      .net-nic-name {
        flex: 1;
        min-width: 0;
        overflow: hidden;
        text-overflow: ellipsis;
        white-space: nowrap;
      }
      .net-nic-val { flex: none; font-variant-numeric: tabular-nums; color: @text-color; }
      .net-empty { font-size: 12px; color: @text-color-placeholder; }
    }
  }

  .chart-section {
    margin-bottom: 20px;

    .chart-header {
      display: flex;
      align-items: center;
      justify-content: space-between;
      flex-wrap: wrap;
      gap: 10px;
      margin-bottom: 12px;

      h3 { margin: 0; font-size: 15px; color: @text-color; }
      .chart-actions { display: flex; align-items: center; gap: 10px; }
    }

    .chart-grid {
      display: grid;
      grid-template-columns: repeat(2, 1fr);
      gap: 16px;

      .chart-card { :deep(.el-card__body) { padding: 12px; } }
      .chart-card.wide { grid-column: 1 / -1; }
      .chart-box { width: 100%; height: 290px; }
    }
  }
}

@media (@tablet) {
  .admin-resource {
    .metric-grid { grid-template-columns: repeat(2, 1fr); }
    .chart-grid { grid-template-columns: 1fr; }
    .chart-section .chart-grid .chart-card.wide { grid-column: auto; }
  }
}
</style>
