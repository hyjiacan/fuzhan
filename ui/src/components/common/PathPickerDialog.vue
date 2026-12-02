<template>
  <el-dialog
    v-model="visible"
    title="选择允许路径"
    width="min(760px, 94vw)"
    :close-on-click-modal="false"
    append-to-body
    class="path-picker-dialog"
  >
    <div class="path-picker">
      <el-input
        ref="searchInputRef"
        v-model="keyword"
        clearable
        size="large"
        class="path-picker-search"
        placeholder="搜索目录名，例如 docs、public"
        :prefix-icon="Search"
        @keydown="onSearchKeydown"
      />

      <div class="path-picker-head">
        <template v-if="activeKeyword">
          <span class="path-picker-head-label">搜索结果</span>
          <span class="path-picker-head-count">{{ searching ? '检索中…' : `共 ${searchResults.length} 个目录` }}</span>
        </template>
        <template v-else>
          <el-button
            size="small"
            :icon="Back"
            :disabled="!currentPath"
            @click="goUp"
          >上级</el-button>
          <el-breadcrumb class="path-picker-crumbs" separator="/">
            <el-breadcrumb-item>
              <button type="button" class="crumb" @click="loadDir('')">根目录</button>
            </el-breadcrumb-item>
            <el-breadcrumb-item v-for="(seg, i) in segments" :key="i">
              <button type="button" class="crumb" @click="loadDir(prefixPath(i))">{{ seg }}</button>
            </el-breadcrumb-item>
          </el-breadcrumb>
          <el-button
            size="small"
            :icon="FolderAdd"
            :disabled="loading"
            @click="createDir"
          >新建目录</el-button>
        </template>
      </div>

      <div class="path-picker-list" role="listbox" :aria-busy="loading || searching">
        <div v-if="loading || searching" class="path-picker-loading">
          <el-skeleton :rows="4" animated />
        </div>

        <template v-else>
          <button
            v-for="(d, i) in rows"
            :key="d.path"
            type="button"
            class="path-picker-row"
            :class="{ 'is-active': i === activeIndex }"
            role="option"
            :aria-selected="i === activeIndex"
            @mouseenter="activeIndex = i"
            @click="onRowClick(d)"
          >
            <span class="path-picker-icon">
              <el-icon><Folder /></el-icon>
            </span>
            <span class="path-picker-name">
              <template v-if="activeKeyword">
                <span class="path-picker-prefix">{{ dirPrefix(d.path) }}</span>
                <span class="path-picker-name-text">
                  <span
                    v-for="(part, pi) in highlight(d.name, activeKeyword)"
                    :key="pi"
                    :class="{ 'is-hit': part.hit }"
                  >{{ part.text }}</span>
                </span>
              </template>
              <span v-else class="path-picker-name-text">{{ d.name }}</span>
            </span>
            <span
              v-if="isPicked(d.path)"
              class="path-picker-picked"
            >
              <el-icon><Select /></el-icon>
              已选
            </span>
            <span
              v-else
              class="path-picker-add"
              @click.stop="addPath(d.path)"
            >添加</span>
          </button>

          <div v-if="!rows.length" class="path-picker-empty">
            <el-icon class="path-picker-empty-icon"><FolderOpened /></el-icon>
            <p class="path-picker-empty-title">
              {{ activeKeyword ? '没有匹配的目录' : currentPath ? '该目录下没有子目录' : '暂无可用根目录' }}
            </p>
            <p class="path-picker-empty-tip">
              {{ activeKeyword ? '换个关键字试试，或清空搜索后逐级浏览' : currentPath ? '可直接点击「新建目录」创建一个空白目录' : '请先在「文件管理」中创建公开目录' }}
            </p>
          </div>
        </template>
      </div>

      <div class="path-picker-selected">
        <div class="path-picker-selected-head">
          <span class="path-picker-selected-label">已选路径</span>
          <span class="path-picker-selected-count">{{ picked.length }}</span>
          <el-button
            v-if="currentPath && !activeKeyword"
            link
            size="small"
            type="primary"
            @click="addPath(currentPath)"
          >加入当前目录</el-button>
          <el-button
            v-if="picked.length"
            link
            size="small"
            class="path-picker-clear"
            @click="picked = []"
          >清空</el-button>
        </div>
        <div class="path-picker-tags">
          <el-tag
            v-for="p in picked"
            :key="p"
            size="small"
            closable
            :disable-transitions="false"
            @close="removePath(p)"
          >{{ p }}</el-tag>
          <span v-if="!picked.length" class="path-picker-tip">
            尚未选择目录，留空表示不限制路径
          </span>
        </div>
      </div>
    </div>

    <template #footer>
      <div class="path-picker-footer">
        <el-button link class="path-picker-unrestricted" @click="clearAll">
          不限制路径
        </el-button>
        <div class="path-picker-actions">
          <el-button @click="visible = false">取消</el-button>
          <el-button type="primary" @click="confirm">确定</el-button>
        </div>
      </div>
    </template>
  </el-dialog>
</template>

<script setup>
import { ref, computed, watch, onUnmounted, nextTick } from 'vue'
import { ElMessage, ElMessageBox } from 'element-plus'
import { Folder, FolderAdd, FolderOpened, Search, Select, Back } from '@element-plus/icons-vue'
import { AdminApi, IndexApi } from '@/api'
import { formatErrorMessage } from '@/utils/error'

const props = defineProps({
  modelValue: { type: Boolean, default: false },
  // 打开时已选中的路径（不带前导 / 的形式会在展示时统一为 /xxx）
  paths: { type: Array, default: () => [] }
})
const emit = defineEmits(['update:modelValue', 'confirm'])

const visible = computed({
  get: () => props.modelValue,
  set: (v) => emit('update:modelValue', v)
})

const searchInputRef = ref(null)
const loading = ref(false)
// 当前浏览目录（不带前导 /，空串表示根目录）
const currentPath = ref('')
const dirs = ref([])
// 根目录列表（用于搜索时一并匹配根目录名）
const rootDirs = ref([])
const picked = ref([])

// 关键字搜索（跨所有根目录按目录名检索）
const keyword = ref('')
const searching = ref(false)
const searchResults = ref([])
const activeIndex = ref(-1)
let searchTimer = null
let searchSeq = 0

const activeKeyword = computed(() => String(keyword.value || '').trim())
const segments = computed(() => currentPath.value.split('/').filter(Boolean))
const prefixPath = (index) => segments.value.slice(0, index + 1).join('/')
const rows = computed(() => (activeKeyword.value ? searchResults.value : dirs.value))

// 统一为 /rootName[/sub] 形式
const normalize = (path) => '/' + String(path || '').replace(/^\/+/, '').replace(/\/+$/, '')
const isPicked = (path) => picked.value.includes(normalize(path))

// 搜索结果里把父级路径弱化显示，只保留最后一级
const dirPrefix = (path) => {
  const value = String(path || '')
  const index = value.lastIndexOf('/')
  return index > 0 ? value.slice(0, index + 1) : ''
}

// 命中关键字分段着色
const highlight = (text, kw) => {
  const source = String(text || '')
  const key = String(kw || '').trim()
  if (!key) return [{ text: source, hit: false }]
  const lower = source.toLowerCase()
  const needle = key.toLowerCase()
  const parts = []
  let cursor = 0
  let index = lower.indexOf(needle)
  while (index >= 0) {
    if (index > cursor) parts.push({ text: source.slice(cursor, index), hit: false })
    parts.push({ text: source.slice(index, index + needle.length), hit: true })
    cursor = index + needle.length
    index = lower.indexOf(needle, cursor)
  }
  if (cursor < source.length) parts.push({ text: source.slice(cursor), hit: false })
  return parts.length ? parts : [{ text: source, hit: false }]
}

const loadDir = async (path) => {
  loading.value = true
  activeIndex.value = -1
  try {
    const res = await AdminApi.listFiles(path || '')
    if (!res.success) {
      ElMessage.error(res.message || '加载目录失败')
      return
    }
    currentPath.value = path || ''
    const items = (res.data || []).filter((item) => item.is_dir)
    if (!path) {
      rootDirs.value = items.map((item) => ({ name: item.name, path: item.name }))
    }
    dirs.value = items.map((item) => ({
      name: item.name,
      path: String(item.path || '').replace(/^\/+/, '')
    }))
  } catch (err) {
    ElMessage.error(formatErrorMessage(err, '加载目录失败'))
  } finally {
    loading.value = false
  }
}

// 在当前目录下新建空目录，支持多级路径（如 a/b/c），创建后加入已选路径
const createDir = async () => {
  const parent = currentPath.value
  let input = ''
  try {
    const { value } = await ElMessageBox.prompt(
      parent ? `将在 /${parent} 下创建，支持多级路径（如 a/b/c）` : '将在根目录下创建，支持多级路径（如 a/b/c）',
      '新建目录',
      {
        confirmButtonText: '创建',
        cancelButtonText: '取消',
        inputPlaceholder: '目录名，支持多级（如 a/b/c）',
        inputValidator: (raw) => {
          const name = String(raw || '').trim()
          if (!name) return '请输入目录名'
          if (name.startsWith('/')) return '请输入相对路径，不要以 / 开头'
          if (name.split('/').some((seg) => !seg || seg === '.' || seg === '..')) {
            return '目录名不能为空，且不能是 . 或 ..'
          }
          return true
        }
      }
    )
    input = String(value || '').trim().replace(/\/+$/, '')
  } catch {
    return
  }
  if (!input) return

  const fullPath = parent ? `${parent}/${input}` : input
  try {
    const res = await AdminApi.createDirectories([fullPath])
    if (!res.success) {
      ElMessage.error(res.message || '创建目录失败')
      return
    }
    const failed = res.data?.failed || []
    if (failed.length) {
      ElMessage.error(failed[0].message || '创建目录失败')
      return
    }
    const created = res.data?.created || []
    const existed = res.data?.existed || []
    addPath(created[0] || existed[0] || fullPath)
    await loadDir(parent)
    ElMessage.success(created.length ? '目录已创建并加入已选路径' : '目录已存在，已加入已选路径')
  } catch (err) {
    ElMessage.error(formatErrorMessage(err, '创建目录失败'))
  }
}

const goUp = () => {
  const parts = segments.value
  parts.pop()
  loadDir(parts.join('/'))
}

// 关键字搜索：按目录名在索引记录中检索（仅保留目录）
const runSearch = async (kw) => {
  const seq = ++searchSeq
  searching.value = true
  activeIndex.value = -1
  try {
    const res = await IndexApi.listRecords({
      query: kw,
      status: 'active',
      pageSize: 200,
      sort: 'name'
    })
    if (seq !== searchSeq) return
    if (!res.success) {
      ElMessage.error(res.message || '搜索目录失败')
      searchResults.value = []
      return
    }
    const matched = []
    // 根目录本身没有索引记录，需与子目录一起参与匹配
    for (const d of rootDirs.value) {
      if (d.name.toLowerCase().includes(kw.toLowerCase())) {
        matched.push({ name: d.name, path: d.name })
      }
    }
    for (const rec of res.data?.records || []) {
      if (!rec.is_dir) continue
      matched.push({ name: rec.file_name, path: String(rec.full_path || '').replace(/^\/+/, '') })
    }
    // 去重并按路径排序，最多展示 200 条
    const seen = new Set()
    searchResults.value = matched
      .filter((d) => {
        if (!d.path || seen.has(d.path)) return false
        seen.add(d.path)
        return true
      })
      .sort((a, b) => a.path.localeCompare(b.path))
      .slice(0, 200)
  } catch (err) {
    if (seq === searchSeq) {
      ElMessage.error(formatErrorMessage(err, '搜索目录失败'))
      searchResults.value = []
    }
  } finally {
    if (seq === searchSeq) searching.value = false
  }
}

watch(keyword, (kw) => {
  clearTimeout(searchTimer)
  const value = String(kw || '').trim()
  if (!value) {
    searchSeq++
    searching.value = false
    searchResults.value = []
    activeIndex.value = -1
    return
  }
  searchTimer = setTimeout(() => runSearch(value), 300)
})

onUnmounted(() => clearTimeout(searchTimer))

const addPath = (path) => {
  if (!path) return
  const value = normalize(path)
  if (!picked.value.includes(value)) picked.value.push(value)
}

const removePath = (path) => {
  picked.value = picked.value.filter((p) => p !== path)
}

// 浏览态点击行进入子目录；搜索结果点击行直接加入已选
const onRowClick = (row) => {
  if (activeKeyword.value) {
    addPath(row.path)
    return
  }
  loadDir(row.path)
}

// 搜索框内键盘操作：上下移动高亮、回车加入
const onSearchKeydown = (event) => {
  if (!activeKeyword.value || !rows.value.length) return
  if (event.key === 'ArrowDown' || event.key === 'ArrowUp') {
    event.preventDefault()
    const offset = event.key === 'ArrowDown' ? 1 : -1
    const total = rows.value.length
    activeIndex.value = (activeIndex.value + offset + total) % total
    return
  }
  if (event.key === 'Enter' && activeIndex.value >= 0) {
    event.preventDefault()
    addPath(rows.value[activeIndex.value].path)
  }
}

const clearAll = () => {
  picked.value = []
  visible.value = false
  emit('confirm', [])
}

const confirm = () => {
  visible.value = false
  emit('confirm', [...picked.value])
}

watch(
  () => props.modelValue,
  async (open) => {
    if (!open) return
    keyword.value = ''
    searchResults.value = []
    activeIndex.value = -1
    picked.value = (props.paths || []).map(normalize).filter((p) => p !== '/')
    loadDir('')
    await nextTick()
    searchInputRef.value?.focus?.()
  }
)
</script>

<style lang="less" scoped>
@import '@/styles/variables.less';

.path-picker {
  display: flex;
  flex-direction: column;
  gap: @spacing-md;
}

.path-picker-search {
  :deep(.el-input__wrapper) {
    border-radius: @border-radius-lg;
  }
}

.path-picker-head {
  display: flex;
  align-items: center;
  gap: @spacing-sm;
  min-height: 24px;
}

.path-picker-head-label {
  font-size: @font-size-sm;
  font-weight: 600;
  color: var(--el-text-color-primary);
}

.path-picker-head-count {
  font-size: @font-size-xs;
  color: var(--el-text-color-secondary);
  font-variant-numeric: tabular-nums;
}

.path-picker-crumbs {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  white-space: nowrap;
  font-size: @font-size-sm;

  :deep(.el-breadcrumb__separator) {
    color: var(--el-text-color-placeholder);
    margin: 0 2px;
  }

  :deep(.el-breadcrumb__inner) {
    font-weight: 400;
  }
}

.crumb {
  padding: 0 2px;
  border: none;
  background: none;
  font: inherit;
  color: var(--el-text-color-regular);
  cursor: pointer;
  border-radius: @border-radius-sm;
  transition: color @transition-fast;

  &:hover {
    color: var(--el-color-primary);
  }

  &:focus-visible {
    outline: none;
    box-shadow: @focus-ring;
  }
}

.path-picker-list {
  height: clamp(220px, 40vh, 340px);
  overflow-y: auto;
  border: 1px solid var(--el-border-color-lighter);
  border-radius: @border-radius-lg;
  background: var(--el-fill-color-blank);
  padding: @spacing-xs;

  &::-webkit-scrollbar {
    width: 8px;
  }

  &::-webkit-scrollbar-thumb {
    background: var(--el-border-color);
    border-radius: 4px;
  }

  &::-webkit-scrollbar-thumb:hover {
    background: var(--el-text-color-placeholder);
  }

  &::-webkit-scrollbar-track {
    background: transparent;
  }
}

.path-picker-loading {
  padding: @spacing-md;
}

.path-picker-row {
  display: flex;
  align-items: center;
  gap: @spacing-sm;
  width: 100%;
  padding: 0 @spacing-sm;
  height: 40px;
  border: none;
  border-radius: @border-radius-sm;
  background: transparent;
  font: inherit;
  text-align: left;
  color: var(--el-text-color-regular);
  cursor: pointer;
  transition: background-color @transition-fast;

  &:hover,
  &.is-active {
    background: var(--el-fill-color-light);
    color: var(--el-text-color-primary);
  }

  &:focus-visible {
    outline: none;
    box-shadow: @focus-ring;
  }
}

.path-picker-icon {
  display: flex;
  align-items: center;
  color: var(--primary-accent);
  font-size: @font-size-lg;
  flex: 0 0 auto;
}

.path-picker-name {
  flex: 1;
  min-width: 0;
  display: flex;
  align-items: baseline;
  gap: 0;
  font-size: @font-size-sm;
  overflow: hidden;
}

.path-picker-prefix {
  color: var(--el-text-color-placeholder);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
  flex: 0 1 auto;
}

.path-picker-name-text {
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
  color: var(--el-text-color-primary);
}

.is-hit {
  color: var(--el-color-primary);
  font-weight: 600;
}

.path-picker-add {
  flex: 0 0 auto;
  font-size: @font-size-xs;
  color: var(--el-color-primary);
  padding: 2px 8px;
  border-radius: @border-radius-sm;
  opacity: 0;
  transition: opacity @transition-fast, background-color @transition-fast;

  &:hover {
    background: var(--el-color-primary-light-9);
  }
}

.path-picker-row:hover .path-picker-add,
.path-picker-row.is-active .path-picker-add,
.path-picker-row:focus-visible .path-picker-add {
  opacity: 1;
}

// 触屏设备没有 hover，常驻显示添加入口
@media (hover: none) {
  .path-picker-add {
    opacity: 1;
  }
}

.path-picker-picked {
  flex: 0 0 auto;
  display: inline-flex;
  align-items: center;
  gap: 2px;
  font-size: @font-size-xs;
  color: var(--success-color);
}

.path-picker-empty {
  height: 100%;
  min-height: 180px;
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: @spacing-xs;
  text-align: center;
  padding: @spacing-lg;
}

.path-picker-empty-icon {
  font-size: 32px;
  color: var(--el-text-color-placeholder);
}

.path-picker-empty-title {
  margin: 0;
  font-size: @font-size-sm;
  font-weight: 600;
  color: var(--el-text-color-regular);
}

.path-picker-empty-tip {
  margin: 0;
  font-size: @font-size-xs;
  color: var(--el-text-color-secondary);
}

.path-picker-selected {
  border-top: 1px solid var(--el-border-color-lighter);
  padding-top: @spacing-sm;
}

.path-picker-selected-head {
  display: flex;
  align-items: center;
  gap: @spacing-sm;
  margin-bottom: @spacing-sm;
}

.path-picker-selected-label {
  font-size: @font-size-xs;
  font-weight: 600;
  color: var(--el-text-color-regular);
  letter-spacing: 0.02em;
}

.path-picker-selected-count {
  min-width: 18px;
  height: 18px;
  padding: 0 5px;
  border-radius: 9px;
  background: var(--el-color-primary-light-9);
  color: var(--el-color-primary);
  font-size: 11px;
  line-height: 18px;
  text-align: center;
  font-variant-numeric: tabular-nums;
}

.path-picker-clear {
  margin-left: auto;
}

.path-picker-tags {
  display: flex;
  flex-wrap: wrap;
  gap: @spacing-xs @spacing-sm;
  min-height: 24px;
}

.path-picker-tip {
  font-size: @font-size-xs;
  color: var(--el-text-color-secondary);
}

.path-picker-footer {
  display: flex;
  align-items: center;
  justify-content: space-between;
}

.path-picker-unrestricted {
  font-size: @font-size-sm;
  color: var(--el-text-color-secondary);

  &:hover {
    color: var(--el-text-color-primary);
  }
}

.path-picker-actions {
  display: flex;
  gap: @spacing-sm;
}
</style>
