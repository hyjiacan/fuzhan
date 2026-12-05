<template>
  <el-card>
    <el-alert type="warning" :show-icon="false" :closable="false" class="db-migration-alert">
      <template #title>切换数据库配置需手动迁移数据</template>
      <div>修改数据库类型或地址后，若要保留已有数据，请使用 <code>dbswitch</code> 等外部迁移工具手动迁移数据，本站不提供内置迁移。配置保存后需重启服务方可生效。</div>
    </el-alert>

    <el-divider />

    <el-form autocomplete="off" :model="settings" label-width="120px">
      <el-form-item label="数据库类型">
        <div class="db-driver-list">
          <label
            v-for="opt in dbDrivers"
            :key="opt.value"
            class="db-driver-option"
            :class="{ active: settings.database.driver === opt.value }"
          >
            <el-radio v-model="settings.database.driver" :label="opt.value" class="db-driver-radio">
              {{ opt.name }}
            </el-radio>
            <span class="db-driver-desc">{{ opt.desc }}</span>
          </label>
        </div>
      </el-form-item>

      <el-form-item v-if="settings.database.driver === 'sqlite'" label="数据库文件" prop="database.dsn">
        <el-input autocomplete="off" v-model="settings.database.dsn" :maxlength="1024" placeholder="fuzhan.db" />
        <div class="field-hint">SQLite 数据库文件路径</div>
      </el-form-item>

      <template v-if="settings.database.driver === 'mysql'">
        <el-form-item label="主机地址" prop="database.mysqlHost">
          <el-input autocomplete="off" v-model="settings.database.mysqlHost" :maxlength="255" placeholder="localhost" />
          <div class="field-hint">MySQL 服务器地址，本机用 localhost，远程写 IP 或域名</div>
        </el-form-item>
        <el-form-item label="端口" prop="database.mysqlPort">
          <el-input-number v-model="settings.database.mysqlPort" :min="1" :max="65535" />
          <div class="field-hint">MySQL 服务监听端口，默认 3306</div>
        </el-form-item>
        <el-form-item label="用户名" prop="database.mysqlUser">
          <el-input v-model="settings.database.mysqlUser" :maxlength="64" placeholder="root" autocomplete="off" />
          <div class="field-hint">连接数据库的账号，建议使用仅有该库读写权限的专用账号</div>
        </el-form-item>
        <el-form-item label="密码">
          <el-input v-model="settings.database.mysqlPassword" :maxlength="128" type="password" placeholder="输入密码" show-password autocomplete="new-password" />
          <div class="field-hint">该账号对应的密码，仅用于连接数据库</div>
        </el-form-item>
        <el-form-item label="数据库名" prop="database.mysqlDatabase">
          <el-input autocomplete="off" v-model="settings.database.mysqlDatabase" :maxlength="64" placeholder="fuzhan" />
          <div class="field-hint">要使用的目标数据库，需在 MySQL 中提前创建好</div>
        </el-form-item>
      </template>

      <template v-if="settings.database.driver === 'postgres'">
        <el-form-item label="主机地址" prop="database.postgresHost">
          <el-input autocomplete="off" v-model="settings.database.postgresHost" :maxlength="255" placeholder="localhost" />
          <div class="field-hint">PostgreSQL 服务器地址，本机用 localhost，远程写 IP 或域名</div>
        </el-form-item>
        <el-form-item label="端口" prop="database.postgresPort">
          <el-input-number v-model="settings.database.postgresPort" :min="1" :max="65535" />
          <div class="field-hint">PostgreSQL 服务监听端口，默认 5432</div>
        </el-form-item>
        <el-form-item label="用户名" prop="database.postgresUser">
          <el-input v-model="settings.database.postgresUser" :maxlength="64" placeholder="postgres" autocomplete="off" />
          <div class="field-hint">连接数据库的账号，建议使用仅有该库读写权限的专用账号</div>
        </el-form-item>
        <el-form-item label="密码">
          <el-input v-model="settings.database.postgresPassword" :maxlength="128" type="password" placeholder="输入密码" show-password autocomplete="new-password" />
          <div class="field-hint">该账号对应的密码，仅用于连接数据库</div>
        </el-form-item>
        <el-form-item label="数据库名" prop="database.postgresDatabase">
          <el-input autocomplete="off" v-model="settings.database.postgresDatabase" :maxlength="64" placeholder="fuzhan" />
          <div class="field-hint">要使用的目标数据库，需在 PostgreSQL 中提前创建好</div>
        </el-form-item>
      </template>
    </el-form>

    <el-divider />

    <div class="resource-advice">
      <div class="resource-advice-title">配置建议</div>
      <div class="resource-advice-desc">
        下表按<strong>索引文件总数</strong>给出服务器资源与数据库选型建议（目录数与文件数大致同量级）。数据为建议基线，
        实际占用可在「管理后台 › 资源监控」或 <code>/api/v1/web/monitor/metrics</code> 观测后回调。
      </div>
      <el-table :data="resourceAdvice" size="small" border class="resource-table">
        <el-table-column prop="scale" label="规模" width="80" />
        <el-table-column prop="files" label="文件数" width="100" />
        <el-table-column prop="cpu" label="CPU" width="80" />
        <el-table-column prop="memory" label="内存" width="90" />
        <el-table-column prop="disk" label="数据盘" width="110" />
        <el-table-column prop="database" label="建议数据库" min-width="150" />
      </el-table>
      <ul class="resource-notes">
        <li>≥ 10 万文件强烈建议换 MySQL / PostgreSQL：SQLite 在大记录量叠加全量扫描重写时会出现写锁竞争与写盘放大，是首要瓶颈。</li>
        <li>「数据盘」为文件本体之外的数据占用（数据库 + 检索索引）；文件本体按实际存储量另计，服务器总磁盘需两者相加。</li>
        <li>每 10 万文件额外预留约 0.5–1 GB 内存，覆盖扫描暂存、哈希缓冲与检索引擎分段缓存。</li>
        <li>开启哈希（重复文件检测）会读取一遍全部活动文件内容，开启中文分词约额外占用 130–198 MB 内存；中等以上规模建议 ≥ 2 核。</li>
      </ul>
      <div class="field-hint">数据库在容器/虚拟机中运行时，上述 CPU/内存为其独占下限；与其它服务共用时按相加估算。</div>
    </div>
  </el-card>
</template>

<script setup>
defineProps({
  settings: { type: Object, required: true }
})

const dbDrivers = [
  { value: 'sqlite', name: 'SQLite', desc: '零外部依赖，适合 ≤ 10 万文件的小型部署（默认）' },
  { value: 'mysql', name: 'MySQL', desc: '适合中大型应用（10 万文件以上），需要 MySQL 5.7+' },
  { value: 'postgres', name: 'PostgreSQL', desc: '适合大型/企业级应用，需要 PostgreSQL 10+' }
]

// 按索引文件规模给出的资源与数据库选型建议（与《系统配置与资源规划》§3 保持一致）
const resourceAdvice = [
  { scale: '小型', files: '≤ 1 万', cpu: '1 核', memory: '512MB', disk: '1–5 GB', database: 'SQLite（默认）' },
  { scale: '中型', files: '1–10 万', cpu: '2 核', memory: '1–2 GB', disk: '5–20 GB', database: 'SQLite 可承受 / 建议 MySQL' },
  { scale: '大型', files: '10–50 万', cpu: '4 核', memory: '2–4 GB', disk: '20–100 GB', database: 'MySQL / PostgreSQL' },
  { scale: '超大型', files: '50–100 万', cpu: '8 核', memory: '4–8 GB', disk: '100–200 GB', database: 'MySQL / PostgreSQL' },
  { scale: '海量', files: '> 100 万', cpu: '8+ 核', memory: '8 GB+', disk: '200 GB+', database: 'MySQL / PostgreSQL' }
]
</script>

<style lang="less" scoped>
@import '@/styles/variables.less';

.db-driver-list {
  display: flex;
  flex-direction: column;
  gap: 10px;
  width: 100%;
  margin-bottom: 6px;
}

.db-driver-option {
  display: flex;
  align-items: center;
  gap: 16px;
  padding: 10px 14px;
  border: 1px solid @border-color-light;
  border-radius: @border-radius-lg;
  cursor: pointer;
  transition: border-color @transition-fast, background-color @transition-fast, box-shadow @transition-fast;

  &:hover {
    border-color: var(--el-color-primary);
    background-color: var(--el-fill-color-light);
  }

  &.active {
    border-color: var(--el-color-primary);
    background-color: var(--el-color-primary-light-9);
    box-shadow: @shadow-sm;
  }

  .db-driver-radio {
    margin-right: 0;
    flex: 0 0 auto;
    white-space: nowrap;
    font-weight: 500;
  }

  .db-driver-desc {
    color: @text-color-secondary;
    font-size: @font-size-sm;
  }
}

.resource-advice {
  .resource-advice-title {
    font-weight: 600;
    margin-bottom: 6px;
  }

  .resource-advice-desc {
    color: @text-color-secondary;
    font-size: @font-size-sm;
    line-height: 1.7;
    margin-bottom: 12px;
  }

  .resource-table {
    margin-bottom: 12px;
  }

  .resource-notes {
    margin: 0 0 8px;
    padding-left: 20px;

    li {
      color: @text-color-secondary;
      font-size: @font-size-sm;
      line-height: 1.8;
    }
  }
}
</style>