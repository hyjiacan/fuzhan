<template>
  <div class="admin-behavior-analytics">
    <div class="header-section">
      <div class="header-left">
        <h2>行为分析</h2>
        <p class="description">按预览 / 上传 / 下载三种行为分行聚合，支持按用户与按 IP 两种维度分析</p>
      </div>
      <div class="header-right">
        <el-button type="primary" size="small" :loading="loading" @click="loadAll">
          <el-icon><Refresh /></el-icon>
          刷新
        </el-button>
      </div>
    </div>

    <!-- ============ 时间范围筛选 ============ -->
    <el-card shadow="never" class="filter-card">
      <div class="filter-row">
        <span class="filter-label">时间范围</span>
        <el-radio-group v-model="preset" size="default" @change="loadAll">
          <el-radio-button label="7d">近 7 天</el-radio-button>
          <el-radio-button label="30d">近 30 天</el-radio-button>
          <el-radio-button label="custom">自定义</el-radio-button>
        </el-radio-group>
        <el-date-picker
          v-if="preset === 'custom'"
          v-model="customRange"
          type="datetimerange"
          range-separator="至"
          start-placeholder="开始时间"
          end-placeholder="结束时间"
          :clearable="false"
          style="width: 360px"
          @change="loadAll"
        />
        <span class="filter-label">下载趋势粒度</span>
        <el-select v-model="granularity" size="default" style="width: 100px" @change="loadTrend">
          <el-option label="按日" value="day" />
          <el-option label="按周" value="week" />
          <el-option label="按月" value="month" />
        </el-select>
      </div>
    </el-card>

    <!-- ============ 分析范围切换：统一分析 / 渠道分析 ============ -->
    <el-card shadow="never" class="scope-switch-card">
      <el-radio-group v-model="analysisScope" size="default">
        <el-radio-button label="unified">统一分析</el-radio-button>
        <el-radio-button label="channel">渠道分析</el-radio-button>
      </el-radio-group>
      <span class="scope-tip">
        {{ analysisScope === 'unified'
          ? '全渠道汇总：下载行为、来源、趋势与失败情况'
          : '按接入渠道拆分：web 看转化、ftp 看传输、webdav 看同步、openapi 看 Key 调用质量' }}
      </span>
    </el-card>

    <!-- ============ 渠道分析 ============ -->
    <div v-if="analysisScope === 'channel'" class="channel-analysis" v-loading="channelLoading">
      <section class="metric-grid">
        <div class="metric-card">
          <div class="metric-value">{{ channelOverview.total_ops || 0 }}</div>
          <div class="metric-title">操作总数</div>
        </div>
        <div class="metric-card">
          <div class="metric-value">{{ channelOverview.total_downloads || 0 }}</div>
          <div class="metric-title">下载次数</div>
        </div>
        <div class="metric-card">
          <div class="metric-value">{{ channelOverview.total_uploads || 0 }}</div>
          <div class="metric-title">上传次数</div>
        </div>
        <div class="metric-card">
          <div class="metric-value">{{ fmtBytes(channelOverview.total_bytes || 0) }}</div>
          <div class="metric-title">传输体积</div>
        </div>
        <div class="metric-card">
          <div class="metric-value">{{ channelOverview.unique_ips || 0 }}</div>
          <div class="metric-title">来源 IP（各渠道合计）</div>
        </div>
        <div class="metric-card danger">
          <div class="metric-value">{{ channelOverview.failed || 0 }}</div>
          <div class="metric-title">失败操作</div>
        </div>
      </section>

      <el-empty v-if="!channelCards.length" description="当前时间范围内没有渠道操作记录" />

      <el-card v-for="ch in channelCards" :key="ch.channel" shadow="never" class="chart-card channel-card">
        <template #header>
          <div class="card-title">
            <span>
              {{ channelLabel(ch.channel) }}
              <span class="sub">{{ channelDesc(ch.channel) }}</span>
            </span>
          </div>
        </template>

        <section class="metric-grid compact">
          <div v-for="m in channelMetrics(ch)" :key="m.label" class="metric-card" :class="m.danger ? 'danger' : ''">
            <div class="metric-value">{{ m.value }}</div>
            <div class="metric-title">{{ m.label }}</div>
          </div>
        </section>

        <div v-if="ch.channel === 'openapi'" class="channel-detail-note">
          API Key 调用质量取自调用审计；Top Key 中括号内为被拒绝次数。
        </div>

        <div v-if="ch.top_items && ch.top_items.length" class="channel-detail">
          <h4>{{ ch.top_item_label || '明细' }}</h4>
          <el-table :data="ch.top_items" border size="small" class="top-table">
            <el-table-column type="index" label="#" width="44" align="center" />
            <el-table-column label="名称" min-width="180" show-overflow-tooltip>
              <template #default="{ row }">{{ row.key || '未知' }}</template>
            </el-table-column>
            <el-table-column label="次数" width="110" align="right">
              <template #default="{ row }">
                {{ row.count }}<span v-if="ch.channel === 'openapi' && row.file_count">（拒绝 {{ row.file_count }}）</span>
              </template>
            </el-table-column>
          </el-table>
        </div>

        <div v-if="ch.top_keywords && ch.top_keywords.length" class="channel-detail">
          <h4>热门搜索关键词</h4>
          <div class="keyword-tags">
            <el-tag v-for="kw in ch.top_keywords" :key="kw.key" type="info" size="small">
              {{ kw.key }} · {{ kw.count }}
            </el-tag>
          </div>
        </div>

        <div v-if="ch.failures && ch.failures.length" class="channel-detail">
          <h4>失败原因</h4>
          <el-table :data="ch.failures" border size="small" class="top-table">
            <el-table-column prop="reason" label="原因" min-width="180" show-overflow-tooltip />
            <el-table-column prop="count" label="次数" width="100" align="right" />
            <el-table-column prop="ips" label="涉事 IP" width="100" align="right" />
          </el-table>
        </div>
      </el-card>
    </div>

    <!-- ============ 统一分析（原有内容） ============ -->
    <div v-show="analysisScope === 'unified'">

    <!-- ============ 预览 / 上传行为（基于最近操作记录，按用户/按IP） ============ -->
    <el-card
      v-for="def in behaviorDefs"
      :key="def.key"
      shadow="never"
      class="chart-card behavior-card"
      v-loading="behavior[def.key].loading"
    >
      <template #header>
        <div class="card-title">
          <span>{{ def.label }} <span class="sub">{{ def.desc }}</span></span>
          <el-radio-group
            :model-value="behavior[def.key].dim"
            size="small"
            @change="(v) => { behavior[def.key].dim = v; renderBehaviorChart(behavior[def.key]) }"
          >
            <el-radio-button label="user">按用户</el-radio-button>
            <el-radio-button label="ip">按 IP</el-radio-button>
          </el-radio-group>
        </div>
      </template>
      <div class="behavior-metrics">
        <div class="metric-card"><div class="metric-value">{{ behavior[def.key].summary.total }}</div><div class="metric-title">总次数</div></div>
        <div class="metric-card"><div class="metric-value">{{ behavior[def.key].summary.uniqueUsers }}</div><div class="metric-title">独立用户</div></div>
        <div class="metric-card"><div class="metric-value">{{ behavior[def.key].summary.uniqueIPs }}</div><div class="metric-title">独立 IP</div></div>
      </div>
      <div :ref="(el) => { if (el) behavior[def.key].el = el }" class="chart-box small"></div>
      <el-table :data="behaviorRows(behavior[def.key])" border size="small" class="top-table">
        <el-table-column type="index" label="#" width="44" align="center" />
        <el-table-column prop="key" :label="behavior[def.key].dim === 'ip' ? 'IP 地址' : '用户'" min-width="180" show-overflow-tooltip>
          <template #default="{ row }">
            <span :class="{ 'dim-empty': !row.key }">{{ row.key || (behavior[def.key].dim === 'ip' ? '未知' : '匿名') }}</span>
          </template>
        </el-table-column>
        <el-table-column prop="count" label="次数" width="100" align="right" />
        <el-table-column label="占比" width="100" align="right">
          <template #default="{ row }">{{ row.percent }}</template>
        </el-table-column>
      </el-table>
    </el-card>

    <!-- ============ 下载行为 ============ -->
    <div class="section-title"><span class="section-title-text">下载行为</span><span class="section-title-sub">基于公开文件下载记录的聚合分析：趋势、热度、时段、来源与失败/异常情况</span></div>

    <!-- ============ 概览指标卡片 ============ -->
    <section class="metric-grid">
      <div class="metric-card">
        <div class="metric-value">{{ summary.total_downloads }}</div>
        <div class="metric-title">成功下载（次）</div>
      </div>
      <div class="metric-card">
        <div class="metric-value">{{ summary.unique_files }}</div>
        <div class="metric-title">去重文件（个）</div>
      </div>
      <div class="metric-card">
        <div class="metric-value">{{ summary.unique_ips }}</div>
        <div class="metric-title">独立 IP（个）</div>
      </div>
      <div class="metric-card">
        <div class="metric-value">{{ summary.unique_users }}</div>
        <div class="metric-title">活跃用户（位）</div>
      </div>
      <div class="metric-card">
        <div class="metric-value">{{ fmtBytes(summary.total_bytes) }}</div>
        <div class="metric-title">下载体积</div>
      </div>
      <div class="metric-card danger">
        <div class="metric-value">{{ summary.failed }}</div>
        <div class="metric-title">失败 / 拦截（次）</div>
      </div>
    </section>

    <!-- ============ 下载趋势 ============ -->
    <el-card shadow="never" class="chart-card">
      <template #header>
        <div class="card-title">
          <span>下载趋势</span>
        </div>
      </template>
      <div ref="trendEl" class="chart-box"></div>
    </el-card>

    <!-- ============ 时段热度分布 ============ -->
    <el-card shadow="never" class="chart-card">
      <template #header><span class="card-title">时段热度分布 <span class="sub">周几 × 24 小时的成功下载热力</span></span></template>
      <div ref="heatmapEl" class="chart-box"></div>
    </el-card>

    <!-- ============ 生命周期 / 衰减曲线 ============ -->
    <el-card shadow="never" class="chart-card">
      <template #header><span class="card-title">生命周期 / 衰减曲线 <span class="sub">自上传以来各天聚集的下载量</span></span></template>
      <div ref="lifecycleEl" class="chart-box"></div>
    </el-card>

    <!-- ============ 热门下载文件 ============ -->
    <el-card shadow="never" class="chart-card">
      <template #header>
        <div class="card-title">
          <span>热门下载文件</span>
          <el-radio-group v-model="topSort" size="small" @change="loadTopFiles">
            <el-radio-button label="count">按下载数</el-radio-button>
            <el-radio-button label="spread">按独立 IP（扩散）</el-radio-button>
          </el-radio-group>
        </div>
      </template>
      <div ref="topFilesEl" class="chart-box small"></div>
      <el-table :data="topFiles" border size="small" :show-header="true" class="top-table" @row-click="openFileDetail">
        <el-table-column type="index" label="#" width="44" align="center" />
        <el-table-column prop="file_name" label="文件名" min-width="170" show-overflow-tooltip />
        <el-table-column prop="full_path" label="路径" min-width="170" show-overflow-tooltip />
        <el-table-column prop="count" label="下载数" width="86" align="right" />
        <el-table-column prop="spread" label="独立 IP" width="86" align="right" />
        <el-table-column label="扩散比" width="86" align="right">
          <template #default="{ row }">{{ row.count > 0 ? (row.spread / row.count).toFixed(2) : '-' }}</template>
        </el-table-column>
        <el-table-column v-if="buttonsEnabled" label="操作" width="90" align="center">
          <template #default="{ row }">
            <el-button link type="primary" size="small" :disabled="!row.source_id" @click.stop="openFileDetail(row)">详情</el-button>
          </template>
        </el-table-column>
      </el-table>
    </el-card>

    <!-- ============ 来源分布（按 IP / 按用户 / 按渠道） ============ -->
    <el-card shadow="never" class="chart-card">
      <template #header>
        <div class="card-title">
          <span>下载来源分布</span>
          <el-radio-group v-model="sourceBy" size="small" @change="loadSources">
            <el-radio-button label="ip">按 IP</el-radio-button>
            <el-radio-button label="user">按用户</el-radio-button>
            <el-radio-button label="channel">按渠道</el-radio-button>
            <el-radio-button label="browser">按浏览器</el-radio-button>
          </el-radio-group>
        </div>
      </template>
      <div ref="sourcesEl" class="chart-box small"></div>
      <el-table :data="sourcesRows" border size="small" class="top-table">
        <el-table-column type="index" label="#" width="44" align="center" />
        <el-table-column :label="sourceLabel" min-width="180" show-overflow-tooltip>
          <template #default="{ row }">{{ formatSourceKey(row.key) }}</template>
        </el-table-column>
        <el-table-column prop="count" label="下载数" width="100" align="right" />
        <el-table-column prop="file_count" label="涉文件数" width="100" align="right" />
      </el-table>
    </el-card>

    <!-- ============ 目录 / 类型聚合 ============ -->
    <el-card shadow="never" class="chart-card">
      <template #header>
        <div class="card-title">
          <span>目录 / 类型聚合</span>
          <el-radio-group v-model="aggDim" size="small" @change="loadAggregate">
            <el-radio-button label="dir">按目录</el-radio-button>
            <el-radio-button label="type">按扩展名</el-radio-button>
          </el-radio-group>
        </div>
      </template>
      <div class="agg-wrap">
        <div ref="aggregateEl" class="chart-box stack-chart"></div>
        <el-table :data="aggregate" border size="small" class="agg-table">
          <el-table-column type="index" label="#" width="44" align="center" />
          <el-table-column prop="key" :label="aggDim === 'dir' ? '目录' : '扩展名'" min-width="180" show-overflow-tooltip />
          <el-table-column prop="count" label="下载数" width="100" align="right" />
          <el-table-column prop="files" label="涉文件数" width="100" align="right" />
        </el-table>
      </div>
    </el-card>

    <!-- ============ 失败 / 异常情况 ============ -->
    <el-card shadow="never" class="chart-card">
      <template #header><span class="card-title">失败 / 异常情况</span></template>
      <div class="fail-wrap">
        <div ref="failEl" class="chart-box stack-chart"></div>
        <el-table :data="failures" border size="small" class="fail-table">
          <el-table-column prop="reason" label="失败原因" min-width="160" />
          <el-table-column prop="count" label="次数" width="110" align="right" />
          <el-table-column prop="ips" label="涉事 IP" width="120" align="right" />
        </el-table>
      </div>
    </el-card>

    <!-- ============ 客户端降级与卡顿（埋点） ============ -->
    <div class="section-title">
      <span class="section-title-text">客户端降级与卡顿</span>
      <span class="section-title-sub">兼容兜底 / 卡顿提示的触发与用户决策，用于评估判定误报</span>
    </div>
    <el-card shadow="never" class="chart-card" v-loading="liteLoading">
      <section class="metric-grid">
        <div class="metric-card">
          <div class="metric-value">{{ liteStats.shown || 0 }}</div>
          <div class="metric-title">提示次数</div>
        </div>
        <div class="metric-card">
          <div class="metric-value">{{ liteStats.switch_confirmed || 0 }}</div>
          <div class="metric-title">用户接受切换</div>
        </div>
        <div class="metric-card danger">
          <div class="metric-value">{{ liteStats.dismissed || 0 }}</div>
          <div class="metric-title">用户暂不</div>
        </div>
        <div class="metric-card">
          <div class="metric-value">{{ litePercent(liteStats.reject_rate) }}</div>
          <div class="metric-title">用户否决率（误报近似）</div>
        </div>
        <div class="metric-card">
          <div class="metric-value">{{ liteStats.auto_jump || 0 }}</div>
          <div class="metric-title">自动跳转（已授权）</div>
        </div>
      </section>
      <el-table :data="liteStats.by_reason || []" border size="small" class="top-table">
        <el-table-column prop="reason" label="原因代码" width="120" />
        <el-table-column prop="kind" label="分类" width="110" />
        <el-table-column prop="shown" label="提示" width="80" align="right" />
        <el-table-column prop="switch_confirmed" label="接受切换" width="100" align="right" />
        <el-table-column prop="dismissed" label="暂不" width="80" align="right" />
        <el-table-column prop="auto_jump" label="自动跳转" width="100" align="right" />
        <el-table-column label="否决率" width="100" align="right">
          <template #default="{ row }">{{ litePercent(row.reject_rate) }}</template>
        </el-table-column>
      </el-table>
      <p class="description">
        否决率 = 用户暂不 /（接受切换 + 用户暂不），是误报率的近似指标；卡顿提示被否决不一定代表误报（用户可能只是暂时不想降级）。
        卡顿判定置信度分布：
        <span v-for="c in liteStats.by_confidence || []" :key="c.confidence">
          {{ c.confidence === 'high' ? '高' : '中' }}置信 {{ c.shown }} 次（暂不 {{ c.dismissed }}）&nbsp;
        </span>
        <span v-if="!(liteStats.by_confidence || []).length">暂无</span>
      </p>
    </el-card>

    <!-- ============ 外部引流来源（引用页分析） ============ -->
    <div class="section-title">
      <span class="section-title-text">外部引流来源</span>
      <span class="section-title-sub">其他站点/地址跳转进入本系统的访问，站内跳转与直接访问不计入</span>
    </div>
    <el-card shadow="never" class="chart-card" v-loading="referrerLoading">
      <section class="metric-grid">
        <div class="metric-card">
          <div class="metric-value">{{ referrerStats.total_visits || 0 }}</div>
          <div class="metric-title">外部引流访问</div>
        </div>
        <div class="metric-card">
          <div class="metric-value">{{ referrerStats.total_hosts || 0 }}</div>
          <div class="metric-title">来源站点数</div>
        </div>
        <div class="metric-card">
          <div class="metric-value">{{ referrerStats.total_ips || 0 }}</div>
          <div class="metric-title">引流独立 IP</div>
        </div>
      </section>
      <div ref="referrersEl" class="chart-box small"></div>
      <el-table :data="referrerStats.sources || []" border size="small" class="top-table">
        <el-table-column type="index" label="#" width="44" align="center" />
        <el-table-column prop="host" label="来源站点" min-width="200" show-overflow-tooltip />
        <el-table-column prop="visits" label="访问次数" width="110" align="right" />
        <el-table-column prop="unique_ips" label="独立 IP" width="110" align="right" />
        <el-table-column label="热门落地页" min-width="240" show-overflow-tooltip>
          <template #default="{ row }">{{ (row.top_paths || []).join('、') || '-' }}</template>
        </el-table-column>
      </el-table>
    </el-card>

    </div>
    <!-- ============ 单文件详情弹框 ============ -->
    <el-dialog
      v-model="detailVisible"
      :title="detailTitle"
      width="960px"
      destroy-on-close
      @opened="renderFileDetailChart"
      @closed="disposeFileDetailChart"
    >
      <div v-loading="fileDetailLoading" class="file-detail-body">
        <template v-if="fileDetail">
          <div class="detail-path" :title="fileDetail.full_path">{{ fileDetail.full_path }}</div>
          <div class="detail-metrics">
            <div class="metric-card">
              <div class="metric-value">{{ fileDetail.total }}</div>
              <div class="metric-title">成功次数</div>
            </div>
            <div class="metric-card danger">
              <div class="metric-value">{{ fileDetail.failed }}</div>
              <div class="metric-title">失败次数</div>
            </div>
          </div>
          <div ref="fileDetailEl" class="chart-box small"></div>
          <div class="two-col">
            <div class="source-list">
              <h4>按 IP</h4>
              <ul>
                <li v-for="item in fileDetail.by_ip" :key="item.key">{{ item.key }}：{{ item.count }} 次</li>
                <li v-if="!fileDetail.by_ip.length" class="empty">暂无</li>
              </ul>
            </div>
            <div class="source-list">
              <h4>按用户</h4>
              <ul>
                <li v-for="item in fileDetail.by_user" :key="item.key">{{ item.key }}：{{ item.count }} 次</li>
                <li v-if="!fileDetail.by_user.length" class="empty">暂无</li>
              </ul>
            </div>
            <div class="source-list">
              <h4>按渠道</h4>
              <ul>
                <li v-for="item in fileDetail.by_channel || []" :key="item.key">
                  {{ ChannelUtils.label(item.key) || item.key }}：{{ item.count }} 次
                </li>
                <li v-if="!(fileDetail.by_channel || []).length" class="empty">暂无</li>
              </ul>
            </div>
          </div>
        </template>
      </div>
    </el-dialog>
  </div>
</template>

<script setup>
import { ref, reactive, computed, watch, onMounted, onUnmounted, nextTick } from 'vue'
import { Refresh } from '@element-plus/icons-vue'
import * as echarts from 'echarts/lib/echarts'
import 'echarts/lib/chart/line'
import 'echarts/lib/chart/bar'
import 'echarts/lib/chart/heatmap'
import 'echarts/lib/component/grid'
import 'echarts/lib/component/tooltip'
import 'echarts/lib/component/legend'
import 'echarts/lib/component/visualMap'
import 'echarts/lib/component/graphic'
import { BehaviorAnalyticsApi, FileApi } from '../api'
import { ChannelUtils } from '@/utils'

const loading = ref(false)
const preset = ref('30d')
const customRange = ref([])
const granularity = ref('day')
const sourceBy = ref('ip')
const topSort = ref('count')
const aggDim = ref('dir')

const summary = reactive({ total_downloads: 0, unique_files: 0, unique_ips: 0, unique_users: 0, total_bytes: 0, failed: 0 })
const topFiles = ref([])
const failures = ref([])
const heatmap = ref([])
const lifecycle = ref([])
const aggregate = ref([])
const fileDetail = ref(null)
const detailVisible = ref(false)
const fileDetailLoading = ref(false)
const detailTitle = computed(() => (fileDetail.value ? `文件详情：${fileDetail.value.file_name}` : '文件详情'))
const sourcesRows = ref([])

// 客户端降级/卡顿埋点统计
const liteStats = ref({})
const liteLoading = ref(false)

// 外部引流来源（引用页分析）
const referrerStats = ref({})
const referrerLoading = ref(false)
const referrersEl = ref(null)

// ================= 渠道分析 =================
// unified：全渠道汇总（原有内容）；channel：按接入渠道拆分，各渠道关注不同指标。
const analysisScope = ref('unified')
const channelLoading = ref(false)
const channelOverview = ref({})
const channelCards = ref([])

const channelLabel = (ch) => ChannelUtils.label(ch) || (ch === 'unknown' ? '未知渠道' : ch)

function channelDesc(ch) {
  switch (ch) {
    case 'web': return '搜索 / 预览 → 下载转化、热门文件与关键词'
    case 'ftp': return '传输量、活跃账号与失败原因'
    case 'webdav': return '同步行为：上传 / 下载 / 删除 / 目录操作'
    case 'openapi': return 'API Key 调用量、拒绝率与平均耗时'
    default: return '历史记录未标记渠道，仅供参考'
  }
}

// 各渠道关注的指标卡片（不同渠道展示不同指标）
function channelMetrics(ch) {
  const pct = (v) => (Number(v) * 100).toFixed(1) + '%'
  if (ch.channel === 'web') {
    return [
      { label: '搜索次数', value: ch.searches },
      { label: '预览次数', value: ch.previews },
      { label: '下载次数', value: ch.downloads },
      { label: '搜索→下载转化', value: pct(ch.search_to_download) },
      { label: '预览→下载转化', value: pct(ch.preview_to_download) },
      { label: '独立 IP', value: ch.unique_ips },
      { label: '活跃用户', value: ch.users }
    ]
  }
  if (ch.channel === 'ftp') {
    return [
      { label: '上传次数', value: ch.uploads },
      { label: '下载次数', value: ch.downloads },
      { label: '传输体积', value: fmtBytes(ch.bytes) },
      { label: '活跃账号', value: ch.users },
      { label: '独立 IP', value: ch.unique_ips },
      { label: '失败操作', value: ch.failed, danger: true }
    ]
  }
  if (ch.channel === 'webdav') {
    return [
      { label: '上传次数', value: ch.uploads },
      { label: '下载次数', value: ch.downloads },
      { label: '删除次数', value: ch.deletes },
      { label: '目录操作', value: ch.mkdirs },
      { label: '活跃用户', value: ch.users },
      { label: '失败操作', value: ch.failed, danger: true }
    ]
  }
  if (ch.channel === 'openapi') {
    return [
      { label: 'API Key 调用', value: ch.api_calls },
      { label: '被拒绝', value: ch.api_denied, danger: true },
      { label: '拒绝率', value: pct(ch.api_denied_rate) },
      { label: '平均耗时', value: Math.round(ch.api_avg_duration_ms || 0) + ' ms' },
      { label: '操作次数', value: ch.ops },
      { label: '独立 IP', value: ch.unique_ips }
    ]
  }
  return [
    { label: '操作次数', value: ch.ops },
    { label: '下载次数', value: ch.downloads },
    { label: '上传次数', value: ch.uploads },
    { label: '独立 IP', value: ch.unique_ips },
    { label: '失败操作', value: ch.failed, danger: true }
  ]
}

async function loadChannels() {
  channelLoading.value = true
  try {
    const { from, to } = resolveRange()
    const res = await BehaviorAnalyticsApi.getChannels({ from, to })
    const data = (res && res.data) || {}
    channelOverview.value = data.overview || {}
    channelCards.value = data.channels || []
  } catch (e) {
    channelOverview.value = {}
    channelCards.value = []
  } finally {
    channelLoading.value = false
  }
}

// 比率转百分比展示（后端返回 0~1）
function litePercent(v) {
  if (!v) return '0%'
  return (Number(v) * 100).toFixed(1) + '%'
}

// 来源分布表的维度列标题
const sourceLabel = computed(() => {
  if (sourceBy.value === 'user') return '用户'
  if (sourceBy.value === 'channel') return '渠道'
  if (sourceBy.value === 'browser') return '浏览器'
  return 'IP 地址'
})

// 渠道维度下把原始标识转成展示名，浏览器维度把工具类标识做可读化，其余维度原样返回
function formatSourceKey(key) {
  if (sourceBy.value === 'channel') return ChannelUtils.label(key) || key
  if (sourceBy.value === 'browser') {
    const labels = { curl: '命令行 curl', wget: '命令行 wget', Python: 'Python 脚本', Go: 'Go 程序' }
    return labels[key] || key
  }
  return key
}

const trendEl = ref()
const topFilesEl = ref()
const sourcesEl = ref()
const failEl = ref()
const heatmapEl = ref()
const lifecycleEl = ref()
const aggregateEl = ref()
const fileDetailEl = ref()

// ================= 预览 / 上传行为 =================
// 复用 /files/recent 现有记录做轻量聚合（不新增后端接口）。"预览"以预览记录近似。
const behaviorDefs = [
  { key: 'access', label: '预览行为', action: 'preview', color: '#16a085', desc: '基于最近预览记录' },
  { key: 'upload', label: '上传行为', action: 'upload', color: '#fa8c16', desc: '基于最近上传记录' }
]

const behavior = {}
for (const def of behaviorDefs) {
  behavior[def.key] = reactive({
    key: def.key,
    action: def.action,
    color: def.color,
    dim: 'user',
    loading: false,
    el: null,
    summary: { total: 0, uniqueUsers: 0, uniqueIPs: 0 },
    byUser: [],
    byIP: []
  })
}

// 把 {key: count} 聚合成排序后的行（含占比），按次数降序
const toRows = (map) => {
  const total = Object.values(map).reduce((s, v) => s + v, 0)
  return Object.entries(map)
    .map(([key, count]) => ({ key, count, percent: total > 0 ? ((count / total) * 100).toFixed(1) + '%' : '-' }))
    .sort((a, b) => b.count - a.count)
}

async function loadBehavior(st) {
  st.loading = true
  try {
    const res = await FileApi.recent(1, 100, st.action)
    const records = (res.data && res.data.records) || []
    const byUser = {}
    const byIP = {}
    for (const r of records) {
      const u = r.user_id ? r.user_id : '匿名'
      const ip = r.client_ip ? r.client_ip : '未知'
      byIP[ip] = (byIP[ip] || 0) + 1
      byUser[u] = (byUser[u] || 0) + 1
    }
    st.byUser = toRows(byUser)
    st.byIP = toRows(byIP)
    st.summary.total = (res.data && res.data.total) || records.length
    st.summary.uniqueUsers = Object.keys(byUser).length
    st.summary.uniqueIPs = Object.keys(byIP).length
  } catch (e) {
    st.byUser = []
    st.byIP = []
  } finally {
    st.loading = false
    renderBehaviorChart(st)
  }
}

const behaviorRows = (st) => (st.dim === 'ip' ? st.byIP : st.byUser)

function renderBehaviorChart(st) {
  const rows = (st.dim === 'ip' ? st.byIP : st.byUser).slice(0, 10)
  const name = 'behavior-' + st.key
  if (!st.el) return
  if (rows.length === 0) {
    renderChart(name, st.el, emptyHorizBarOption())
    return
  }
  const c = axisColors()
  renderChart(name, st.el, {
    color: [st.color],
    tooltip: { trigger: 'axis' },
    grid: baseGridOpt(),
    xAxis: { type: 'value', minInterval: 1, axisLabel: { color: c.tick }, splitLine: { lineStyle: { color: c.line } } },
    yAxis: { type: 'category', inverse: true, data: rows.map((r) => r.key), axisLabel: { color: c.text, formatter: (v) => truncateLabel(v, 140) }, axisLine: { show: false } },
    series: [{ type: 'bar', barMaxWidth: 18, data: rows.map((r) => r.count) }]
  })
}

// ================= 下载 =================
const buttonsEnabled = computed(() => topFiles.value.some((f) => f.source_id > 0))

// 由档位/自定义解析出 RFC3339 的 from/to
function resolveRange() {
  const now = new Date()
  let from, to
  if (preset.value === '7d') {
    from = new Date(now.getTime() - 7 * 24 * 3600 * 1000)
    to = now
  } else if (preset.value === 'custom' && customRange.value && customRange.value.length === 2) {
    from = customRange.value[0]
    to = customRange.value[1]
  } else {
    from = new Date(now.getTime() - 30 * 24 * 3600 * 1000)
    to = now
  }
  return { from: from.toISOString(), to: to.toISOString() }
}

function fmtBytes(val) {
  if (!val) return '0 B'
  const units = ['B', 'KB', 'MB', 'GB', 'TB']
  let i = 0
  let v = val
  while (v >= 1024 && i < units.length - 1) {
    v /= 1024
    i++
  }
  return `${v.toFixed(v >= 100 ? 0 : 1)} ${units[i]}`
}

function axisColors() {
  const dark = window.matchMedia?.('(prefers-color-scheme: dark)').matches
  return { tick: dark ? '#8a8f98' : '#909399', line: dark ? '#3a3f45' : '#e4e7ed', text: dark ? '#c8ccd2' : '#606266' }
}

function baseGridOpt() {
  return { left: 16, right: 24, top: 32, bottom: 8, containLabel: true }
}

// echarts 4.x 不支持 axisLabel 的 width/overflow 截断，用 formatter 实现
function truncateLabel(v, max) {
  v = v == null ? '' : String(v)
  return v.length > max ? v.slice(0, max - 1) + '…' : v
}

// 横向柱状图空态：无数据时仍渲染坐标轴并居中提示"暂无数据"，避免整个图表区域空白。
function emptyHorizBarOption() {
  const c = axisColors()
  return {
    grid: baseGridOpt(),
    xAxis: { type: 'value', axisLabel: { color: c.tick }, splitLine: { lineStyle: { color: c.line } } },
    yAxis: { type: 'category', inverse: true, data: [], axisLabel: { color: c.text }, axisLine: { show: false } },
    series: [{ type: 'bar', data: [] }],
    graphic: { type: 'text', left: 'center', top: 'middle', style: { text: '暂无数据', textAlign: 'center', fill: c.tick, fontSize: 13 } }
  }
}

// ================= 统一图表渲染（修复容器塌陷）=================
// 若容器尚无尺寸则推迟到下一帧再初始化，避免 echarts.init 在高度为 0 的容器上画出塌陷画布。
const chartInst = {}
// 记录图表当前是否为空态：空态用 graphic 居中提示，与数据态互切时必须整体重建，
// 否则旧提示文字会残留在图上；同类更新走 merge，避免每次切档全量重建
const chartEmpty = {}
function renderChart(name, el, option) {
  if (!el) return
  // 元素已从 DOM 移除（如弹框已关闭）时不再重试，避免无效的动画帧循环
  if (!el.isConnected) return
  if (!chartInst[name]) {
    if (!el.clientWidth || !el.clientHeight) {
      requestAnimationFrame(() => renderChart(name, el, option))
      return
    }
    chartInst[name] = echarts.init(el)
  }
  const isEmpty = !!option.graphic
  chartInst[name].setOption(option, isEmpty || chartEmpty[name] === true)
  chartEmpty[name] = isEmpty
}

async function loadSummary() {
  const { from, to } = resolveRange()
  const res = await BehaviorAnalyticsApi.getSummary({ from, to })
  if (res.success && res.data) Object.assign(summary, res.data)
}

// 客户端降级/卡顿埋点统计（独立接口，失败不影响其它卡片）
async function loadLiteFallbackStats() {
  const { from, to } = resolveRange()
  liteLoading.value = true
  try {
    const res = await BehaviorAnalyticsApi.getLiteFallbackStats({ from, to })
    if (res.success && res.data) liteStats.value = res.data
  } catch (e) {
    // 埋点统计为辅助信息，失败时保持上一次结果
  } finally {
    liteLoading.value = false
  }
}

// 外部引流来源统计（独立接口，失败不影响其它卡片）
async function loadReferrers() {
  const { from, to } = resolveRange()
  referrerLoading.value = true
  try {
    const res = await BehaviorAnalyticsApi.getReferrerStats({ from, to, limit: 20 })
    if (res.success && res.data) referrerStats.value = res.data
    renderReferrerChart()
  } catch (e) {
    // 引流统计为辅助信息，失败时保持上一次结果
  } finally {
    referrerLoading.value = false
  }
}

// 外部引流来源横向柱状图（按访问次数 Top 10）
function renderReferrerChart() {
  const rows = (referrerStats.value.sources || []).slice(0, 10)
  if (rows.length === 0) {
    renderChart('referrers', referrersEl.value, emptyHorizBarOption())
    return
  }
  const c = axisColors()
  renderChart('referrers', referrersEl.value, {
    color: ['#2080f0'],
    tooltip: { trigger: 'axis' },
    grid: baseGridOpt(),
    xAxis: { type: 'value', minInterval: 1, axisLabel: { color: c.tick }, splitLine: { lineStyle: { color: c.line } } },
    yAxis: { type: 'category', inverse: true, data: rows.map((r) => r.host), axisLabel: { color: c.text, formatter: (v) => truncateLabel(v, 140) }, axisLine: { show: false } },
    series: [{ type: 'bar', barMaxWidth: 18, data: rows.map((r) => r.visits) }]
  })
}

async function loadTrend() {
  const { from, to } = resolveRange()
  const params = { from, to, granularity: granularity.value }
  const res = await BehaviorAnalyticsApi.getTrend(params)
  const data = (res.data || []).filter((p) => p.time)
  const c = axisColors()
  renderChart('trend', trendEl.value, {
    color: ['#2080f0', '#f56c6c'],
    tooltip: { trigger: 'axis' },
    legend: { top: 0, data: ['成功', '失败'], textStyle: { color: c.text } },
    grid: baseGridOpt(),
    xAxis: { type: 'category', data: data.map((p) => p.time), axisLabel: { color: c.tick }, axisLine: { lineStyle: { color: c.line } } },
    yAxis: { type: 'value', minInterval: 1, axisLabel: { color: c.tick }, splitLine: { lineStyle: { color: c.line } } },
    series: [
      { name: '成功', type: 'line', smooth: true, areaStyle: { opacity: 0.15 }, showSymbol: false, data: data.map((p) => p.count) },
      { name: '失败', type: 'line', smooth: true, showSymbol: false, data: data.map((p) => p.failed) }
    ]
  })
}

async function loadTopFiles() {
  const { from, to } = resolveRange()
  const res = await BehaviorAnalyticsApi.getTopFiles({ from, to, limit: 10, sort: topSort.value })
  topFiles.value = res.data || []
  const rows = topFiles.value.slice(0, 10)
  if (rows.length === 0) {
    renderChart('topFiles', topFilesEl.value, emptyHorizBarOption())
    return
  }
  const c = axisColors()
  renderChart('topFiles', topFilesEl.value, {
    color: ['#2080f0'],
    tooltip: { trigger: 'axis' },
    grid: baseGridOpt(),
    xAxis: { type: 'value', minInterval: 1, axisLabel: { color: c.tick }, splitLine: { lineStyle: { color: c.line } } },
    yAxis: {
      type: 'category',
      inverse: true,
      data: rows.map((r) => r.file_name),
      axisLabel: { color: c.text, formatter: (v) => truncateLabel(v, 130) },
      axisLine: { show: false }
    },
    series: [{
      type: 'bar', barMaxWidth: 18,
      data: rows.map((r) => (topSort.value === 'spread' ? r.spread : r.count))
    }]
  })
}

async function loadSources() {
  const { from, to } = resolveRange()
  const res = await BehaviorAnalyticsApi.getSources({ from, to, by: sourceBy.value, limit: 10 })
  sourcesRows.value = res.data || []
  const rows = sourcesRows.value.slice(0, 10)
  if (rows.length === 0) {
    renderChart('sources', sourcesEl.value, emptyHorizBarOption())
    return
  }
  const c = axisColors()
  renderChart('sources', sourcesEl.value, {
    color: ['#16a085'],
    tooltip: { trigger: 'axis' },
    grid: baseGridOpt(),
    xAxis: { type: 'value', minInterval: 1, axisLabel: { color: c.tick }, splitLine: { lineStyle: { color: c.line } } },
    yAxis: { type: 'category', inverse: true, data: rows.map((r) => formatSourceKey(r.key)), axisLabel: { color: c.text, formatter: (v) => truncateLabel(v, 120) }, axisLine: { show: false } },
    series: [{ type: 'bar', barMaxWidth: 18, data: rows.map((r) => r.count) }]
  })
}

async function loadFailures() {
  const { from, to } = resolveRange()
  const res = await BehaviorAnalyticsApi.getFailures({ from, to, limit: 10 })
  failures.value = res.data || []
  const rows = failures.value.slice(0, 8)
  if (rows.length === 0) {
    renderChart('fail', failEl.value, emptyHorizBarOption())
    return
  }
  const c = axisColors()
  renderChart('fail', failEl.value, {
    color: ['#f56c6c'],
    tooltip: { trigger: 'axis' },
    grid: baseGridOpt(),
    xAxis: { type: 'value', minInterval: 1, axisLabel: { color: c.tick }, splitLine: { lineStyle: { color: c.line } } },
    yAxis: { type: 'category', inverse: true, data: rows.map((r) => r.reason), axisLabel: { color: c.text, formatter: (v) => truncateLabel(v, 130) }, axisLine: { show: false } },
    series: [{ type: 'bar', barMaxWidth: 18, data: rows.map((r) => r.count) }]
  })
}

async function loadHeatmap() {
  const { from, to } = resolveRange()
  const res = await BehaviorAnalyticsApi.getHeatmap({ from, to })
  heatmap.value = res.data || []
  if (!heatmapEl.value) return
  const c = axisColors()
  const weekdays = ['周一', '周二', '周三', '周四', '周五', '周六', '周日']
  const cells = (res.data || []).map((cell) => [cell.weekday - 1, cell.hour, cell.count])
  const max = Math.max(1, ...cells.map((d) => d[2]))
  renderChart('heatmap', heatmapEl.value, {
    tooltip: {
      position: 'top',
      formatter: (p) => `${weekdays[p.value[0]]} ${String(p.value[1]).padStart(2, '0')}:00<br/>下载 ${p.value[2]} 次`
    },
    grid: { left: 56, right: 24, top: 16, bottom: 40 },
    xAxis: { type: 'category', data: weekdays, splitArea: { show: true }, axisLabel: { color: c.tick }, axisLine: { lineStyle: { color: c.line } } },
    yAxis: {
      type: 'category',
      data: Array.from({ length: 24 }, (_, i) => `${String(i).padStart(2, '0')}:00`),
      inverse: true,
      splitArea: { show: true },
      axisLabel: { color: c.tick, fontSize: 10 },
      axisLine: { lineStyle: { color: c.line } }
    },
    visualMap: {
      min: 0,
      max,
      calculable: true,
      orient: 'horizontal',
      left: 'center',
      bottom: 0,
      textStyle: { color: c.text },
      inRange: { color: ['#ebf4ff', '#2080f0', '#f5222d'] }
    },
    series: [{ type: 'heatmap', data: cells, label: { show: false }, itemStyle: { borderColor: '#fff', borderWidth: 1 } }]
  })
}

async function loadLifecycle() {
  const { from, to } = resolveRange()
  const res = await BehaviorAnalyticsApi.getLifecycle({ from, to, capDays: 30 })
  lifecycle.value = res.data || []
  if (!lifecycleEl.value) return
  const c = axisColors()
  const points = res.data || []
  renderChart('lifecycle', lifecycleEl.value, {
    color: ['#2080f0', '#fa8c16'],
    tooltip: { trigger: 'axis' },
    legend: { top: 0, data: ['下载量', '涉文件数'], textStyle: { color: c.text } },
    grid: baseGridOpt(),
    xAxis: { type: 'category', data: points.map((p) => `第 ${p.day} 天`), axisLabel: { color: c.tick, interval: 2 }, axisLine: { lineStyle: { color: c.line } } },
    yAxis: [
      { type: 'value', name: '下载量', minInterval: 1, axisLabel: { color: c.tick }, splitLine: { lineStyle: { color: c.line } } },
      { type: 'value', name: '文件数', minInterval: 1, axisLabel: { color: c.tick }, splitLine: { show: false } }
    ],
    series: [
      { name: '下载量', type: 'line', smooth: true, areaStyle: { opacity: 0.15 }, showSymbol: false, data: points.map((p) => p.downloads) },
      { name: '涉文件数', type: 'line', smooth: true, yAxisIndex: 1, showSymbol: false, data: points.map((p) => p.files) }
    ]
  })
}

async function loadAggregate() {
  const { from, to } = resolveRange()
  const res = await BehaviorAnalyticsApi.getAggregate({ from, to, dimension: aggDim.value, limit: 12 })
  aggregate.value = res.data || []
  const rows = aggregate.value.slice(0, 12)
  if (rows.length === 0) {
    renderChart('aggregate', aggregateEl.value, emptyHorizBarOption())
    return
  }
  const c = axisColors()
  const label = aggDim.value === 'dir' ? '目录' : '扩展名'
  renderChart('aggregate', aggregateEl.value, {
    color: ['#722ed1'],
    tooltip: { trigger: 'axis' },
    grid: baseGridOpt(),
    xAxis: { type: 'value', minInterval: 1, axisLabel: { color: c.tick }, splitLine: { lineStyle: { color: c.line } } },
    yAxis: { type: 'category', inverse: true, data: rows.map((r) => r.key), axisLabel: { color: c.text, formatter: (v) => truncateLabel(aggDim.value === 'type' ? '.' + v : v, 180) }, axisLine: { show: false } },
    series: [{ name: label, type: 'bar', barMaxWidth: 18, data: rows.map((r) => r.count) }]
  })
}

// 打开单文件详情弹框；详情数据独立请求，不触发主页面图表刷新
async function openFileDetail(row) {
  if (!row || !row.source_id) return
  fileDetail.value = null
  detailVisible.value = true
  fileDetailLoading.value = true
  try {
    const { from, to } = resolveRange()
    const res = await BehaviorAnalyticsApi.getFileDetail({ id: row.source_id, from, to })
    if (res.success && res.data) {
      fileDetail.value = res.data
      await nextTick()
      renderFileDetailChart()
    }
  } finally {
    fileDetailLoading.value = false
  }
}

// 弹框可见后再初始化图表，避免容器高度为 0
function renderFileDetailChart() {
  if (!fileDetail.value || !fileDetailEl.value) return
  const c = axisColors()
  const points = fileDetail.value.trend || []
  renderChart('fileDetail', fileDetailEl.value, {
    color: ['#2080f0', '#f56c6c'],
    tooltip: { trigger: 'axis' },
    legend: { top: 0, data: ['成功', '失败'], textStyle: { color: c.text } },
    grid: baseGridOpt(),
    xAxis: { type: 'category', data: points.map((p) => p.time), axisLabel: { color: c.tick }, axisLine: { lineStyle: { color: c.line } } },
    yAxis: { type: 'value', minInterval: 1, axisLabel: { color: c.tick }, splitLine: { lineStyle: { color: c.line } } },
    series: [
      { name: '成功', type: 'line', smooth: true, areaStyle: { opacity: 0.15 }, showSymbol: false, data: points.map((p) => p.count) },
      { name: '失败', type: 'line', smooth: true, showSymbol: false, data: points.map((p) => p.failed) }
    ]
  })
}

// 关闭弹框时销毁实例，避免下次打开沿用旧尺寸
function disposeFileDetailChart() {
  const inst = chartInst.fileDetail
  if (inst) {
    inst.dispose()
    delete chartInst.fileDetail
  }
}

// ================= 分块加载（首屏只拉概览，其余图表滚动可见后再拉） =================
// 进页一次性并发 10 个接口会让首屏等待最长的一个请求；改为按图表所在卡片进入视口再加载，
// 既减少首屏请求数，也避免为尚未看到的图表做 ECharts 渲染。
const chartLoaders = {
  trend: () => loadTrend(),
  heatmap: () => loadHeatmap(),
  lifecycle: () => loadLifecycle(),
  topFiles: () => loadTopFiles(),
  sources: () => loadSources(),
  aggregate: () => loadAggregate(),
  failures: () => loadFailures(),
  referrers: () => loadReferrers()
}
const lazyJob = {}
// 已成功加载过的分块：滚动回到该卡片时不再重复请求
const lazyLoaded = new Set()
let lazyObserver = null

// 加载单个分块；已加载过的不重复请求
function loadLazy(key) {
  if (lazyLoaded.has(key)) return Promise.resolve()
  if (lazyJob[key]) return lazyJob[key]
  lazyJob[key] = chartLoaders[key]().then(() => {
    lazyLoaded.add(key)
  }).catch((e) => {
    console.error('加载行为分析分块失败', key, e)
  }).finally(() => {
    delete lazyJob[key]
  })
  return lazyJob[key]
}

function setupLazyObserver() {
  if (typeof IntersectionObserver === 'undefined') {
    // 老浏览器无 IntersectionObserver：直接全量加载，保证功能可用
    Object.keys(chartLoaders).forEach(loadLazy)
    return
  }
  lazyObserver = new IntersectionObserver((entries) => {
    for (const entry of entries) {
      if (!entry.isIntersecting) continue
      const key = entry.target.__lazyKey
      if (!key) continue
      lazyObserver.unobserve(entry.target)
      loadLazy(key)
    }
  }, { rootMargin: '200px 0px' })

  const map = [
    [trendEl.value, 'trend'],
    [heatmapEl.value, 'heatmap'],
    [lifecycleEl.value, 'lifecycle'],
    [topFilesEl.value, 'topFiles'],
    [sourcesEl.value, 'sources'],
    [aggregateEl.value, 'aggregate'],
    [failEl.value, 'failures'],
    [referrersEl.value, 'referrers']
  ]
  for (const [el, key] of map) {
    if (!el) continue
    el.__lazyKey = key
    lazyObserver.observe(el)
  }
}

// 概览 + 行为卡：首屏必需的数据
async function loadInitial() {
  loading.value = true
  try {
    await Promise.all([
      loadSummary(),
      loadLiteFallbackStats(),
      ...behaviorDefs.map((def) => loadBehavior(behavior[def.key]))
    ])
  } finally {
    loading.value = false
    nextTick(resizeCharts)
  }
}

// 全量加载：时间范围/粒度切换与手动刷新时使用
async function loadAll() {
  loading.value = true
  try {
    const jobs = [
      loadSummary(), loadTrend(), loadTopFiles(), loadSources(), loadFailures(), loadHeatmap(), loadLifecycle(), loadAggregate(), loadLiteFallbackStats(), loadReferrers()
    ]
    if (analysisScope.value === 'channel') {
      jobs.push(loadChannels())
    }
    await Promise.all(jobs)
    // 预览 / 上传行为（复用最近记录，前端聚合）
    behaviorDefs.forEach((def) => loadBehavior(behavior[def.key]))
    Object.keys(chartLoaders).forEach((k) => lazyLoaded.add(k))
  } finally {
    loading.value = false
    nextTick(resizeCharts)
  }
}

// 切换到渠道分析时按需加载（首次进入或时间范围变化后刷新）
watch(analysisScope, (v) => {
  if (v === 'channel') loadChannels()
})

function resizeCharts() {
  Object.values(chartInst).forEach((ch) => ch && ch.resize())
}

onMounted(async () => {
  await loadInitial()
  nextTick(setupLazyObserver)
  window.addEventListener('resize', resizeCharts)
})

onUnmounted(() => {
  window.removeEventListener('resize', resizeCharts)
  if (lazyObserver) {
    lazyObserver.disconnect()
    lazyObserver = null
  }
  Object.values(chartInst).forEach((ch) => {
    if (ch) ch.dispose()
  })
})
</script>

<style scoped>
.admin-behavior-analytics {
  padding: 8px 2px;
  min-width: 0;
}

.el-card {
  /* 修复塌陷问题 */
  overflow: unset;
}

.section-title {
  display: flex;
  align-items: baseline;
  gap: 10px;
  margin: 4px 0 12px;
}
.section-title-text {
  font-size: 16px;
  font-weight: 600;
  color: var(--el-text-color-primary);
}
.section-title-sub {
  font-size: 13px;
  color: var(--el-text-color-placeholder);
}
.behavior-card {
  margin-bottom: 14px;
}
.behavior-metrics {
  display: grid;
  grid-template-columns: repeat(3, 1fr);
  gap: 12px;
  margin-bottom: 14px;
}
.metric-grid {
  display: grid;
  grid-template-columns: repeat(6, 1fr);
  gap: 12px;
  margin-bottom: 14px;
}
.metric-card {
  background: var(--el-bg-color);
  border: 1px solid var(--el-border-color);
  border-radius: 8px;
  padding: 16px;
  text-align: center;
}
.metric-card .metric-value {
  font-size: 24px;
  font-weight: 600;
  color: var(--el-color-primary);
  word-break: break-all;
}
.metric-card.danger .metric-value {
  color: var(--el-color-danger);
}
.metric-card .metric-title {
  margin-top: 6px;
  font-size: 13px;
  color: var(--el-text-color-placeholder);
}
.chart-card {
  margin-bottom: 14px;
}
.card-title {
  display: flex;
  align-items: center;
  justify-content: space-between;
  font-weight: 600;
  font-size: 15px;
}
.card-title .sub {
  font-size: 13px;
  color: var(--el-text-color-placeholder);
  font-weight: 400;
  margin-left: 8px;
}
.chart-box {
  width: 100%;
  height: 320px;
  min-width: 0;
  min-height: 0;
}
.file-detail-body {
  min-height: 200px;
}
.detail-path {
  margin-bottom: 12px;
  font-size: 13px;
  color: var(--el-text-color-secondary);
  word-break: break-all;
}
.detail-metrics {
  display: grid;
  grid-template-columns: repeat(2, 1fr);
  gap: 12px;
  margin-bottom: 14px;
}
.chart-box.small {
  height: 260px;
}
.chart-box.stack-chart {
  width: 100%;
  height: 300px;
  flex: none;
}
.two-col {
  display: grid;
  grid-template-columns: repeat(3, minmax(0, 1fr));
  gap: 14px;
}
.dim-empty {
  color: var(--el-text-color-placeholder);
}
.top-table {
  margin-top: 10px;
}
/* ===== 分析范围切换与渠道分析 ===== */
.scope-switch-card {
  margin-bottom: 14px;
}
.scope-switch-card :deep(.el-card__body) {
  display: flex;
  align-items: center;
  gap: 14px;
  flex-wrap: wrap;
}
.scope-tip {
  font-size: 13px;
  color: var(--el-text-color-placeholder);
}
.channel-analysis {
  min-height: 160px;
}
.metric-grid.compact {
  grid-template-columns: repeat(4, 1fr);
  margin-bottom: 12px;
}
.channel-card .metric-grid.compact {
  margin-bottom: 10px;
}
.channel-detail {
  margin-top: 14px;
}
.channel-detail h4 {
  margin: 0 0 8px;
  font-size: 14px;
  color: var(--el-text-color-secondary);
}
.channel-detail-note {
  margin: 4px 0 2px;
  font-size: 12px;
  color: var(--el-text-color-placeholder);
}
.keyword-tags {
  display: flex;
  flex-wrap: wrap;
  gap: 8px;
}
.agg-wrap {
  display: flex;
  flex-direction: column;
  gap: 12px;
}
.agg-table {
  width: 100%;
}
.fail-wrap {
  display: flex;
  flex-direction: column;
  gap: 12px;
}
.fail-table {
  width: 100%;
}
.source-list {
  padding: 4px 8px;
}
.source-list h4 {
  margin: 6px 0;
  color: var(--el-text-color-secondary);
  font-size: 14px;
}
.source-list ul {
  list-style: none;
  margin: 0;
  padding: 0;
  max-height: 160px;
  overflow: auto;
}
.source-list li {
  padding: 4px 0;
  font-size: 13px;
  color: var(--el-text-color-secondary);
  border-bottom: 1px dashed var(--el-border-color);
}
.source-list li.empty {
  color: var(--el-text-color-placeholder);
}

@media (max-width: 1100px) {
  .metric-grid {
    grid-template-columns: repeat(3, 1fr);
  }
  .behavior-metrics {
    grid-template-columns: repeat(3, 1fr);
  }
  .two-col {
    grid-template-columns: 1fr;
  }
}
</style>
