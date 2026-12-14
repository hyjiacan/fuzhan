<!-- 站点品牌图上传（自定义 logo / favicon）。
     设置页（管理端）与初始化页共用：仅允许上传图片，前端先做格式/体积/尺寸预校验，
     服务端会再校验一次；上传成功后通过 update:modelValue 回传新地址用于预览。 -->
<template>
  <div class="branding-uploader">
    <div class="branding-preview">
      <img v-if="modelValue" :src="modelValue" :alt="label" class="branding-image" />
      <div v-else class="branding-placeholder">未设置</div>
    </div>
    <div class="branding-actions">
      <el-upload
        :show-file-list="false"
        :auto-upload="false"
        :accept="accept"
        :on-change="onFileChange"
      >
        <el-button size="small" :loading="uploading">选择图片</el-button>
      </el-upload>
      <el-button v-if="modelValue" size="small" text type="danger" :loading="uploading" @click="remove">
        恢复默认
      </el-button>
    </div>
    <div class="field-hint">{{ hint }}</div>
  </div>
</template>

<script setup>
import { computed, ref } from 'vue'
import { ElMessage } from 'element-plus'
import { ConfigApi, SetupApi } from '@/api'
import store from '@/store'

const props = defineProps({
  // logo | favicon
  kind: { type: String, required: true },
  // 当前图片地址（空串表示使用内置默认图）
  modelValue: { type: String, default: '' },
  // 上传接口归属：config（管理端设置页）/ setup（初始化页）
  scope: { type: String, default: 'config' }
})

const emit = defineEmits(['update:modelValue', 'changed'])

const uploading = ref(false)

// 与后端保持一致的格式与尺寸限制
const SPECS = {
  logo: { formats: ['png', 'jpg', 'jpeg', 'webp', 'svg'], maxDim: 2048, label: 'Logo', text: 'PNG / JPEG / WEBP / SVG' },
  favicon: { formats: ['png', 'svg', 'ico'], maxDim: 512, label: 'Favicon', text: 'PNG / SVG / ICO' }
}

const MAX_SIZE = 200 * 1024

const spec = computed(() => SPECS[props.kind] || SPECS.logo)
const label = computed(() => spec.value.label)
const accept = computed(() => spec.value.formats.map((f) => '.' + f).join(','))
const hint = computed(
  () => `支持 ${spec.value.text}，不超过 200KB；位图边长不超过 ${spec.value.maxDim}×${spec.value.maxDim}（SVG 不限）。选择后立即生效，无需保存。`
)

const api = computed(() => (props.scope === 'setup' ? SetupApi : ConfigApi))

// 读取位图宽高；SVG 返回 null（矢量图不校验像素尺寸）
const readImageSize = (file) =>
  new Promise((resolve, reject) => {
    const url = URL.createObjectURL(file)
    const img = new Image()
    img.onload = () => {
      URL.revokeObjectURL(url)
      resolve({ width: img.naturalWidth, height: img.naturalHeight })
    }
    img.onerror = () => {
      URL.revokeObjectURL(url)
      reject(new Error('图片解析失败'))
    }
    img.src = url
  })

const isSvg = (file) => /\.svg$/i.test(file.name) || file.type === 'image/svg+xml'

// syncStore 让 Header/Footer/登录页与浏览器图标立即反映新图（无需刷新页面）
const syncStore = (url) => {
  if (props.kind === 'logo') {
    store.setConfig({ logoUrl: url })
  } else {
    store.setConfig({ faviconUrl: url })
    // 图标：未设置时回落到服务端别名地址（会重定向到内置图标）
    const link = document.querySelector('link[rel~="icon"]')
    if (link) {
      link.setAttribute('href', url || '/branding/favicon')
    }
  }
}

const onFileChange = async (uploadFile) => {
  const file = uploadFile?.raw
  if (!file) return

  const ext = (file.name.split('.').pop() || '').toLowerCase()
  if (!spec.value.formats.includes(ext)) {
    ElMessage.error(`${label.value} 仅支持 ${spec.value.text} 格式`)
    return
  }
  if (file.size > MAX_SIZE) {
    ElMessage.error(`${label.value} 文件大小不能超过 200KB`)
    return
  }
  if (!isSvg(file)) {
    try {
      const { width, height } = await readImageSize(file)
      if (width > spec.value.maxDim || height > spec.value.maxDim) {
        ElMessage.error(`${label.value} 尺寸不能超过 ${spec.value.maxDim}×${spec.value.maxDim}，当前为 ${width}×${height}`)
        return
      }
    } catch (e) {
      ElMessage.error('图片解析失败，请更换图片')
      return
    }
  }

  uploading.value = true
  try {
    const resp = await api.value.uploadBranding(props.kind, file)
    const url = resp?.data?.url || ''
    emit('update:modelValue', url)
    emit('changed', url)
    syncStore(url)
    ElMessage.success(`${label.value} 已更新`)
  } catch (e) {
    // 错误提示已由请求拦截器统一处理
  } finally {
    uploading.value = false
  }
}

const remove = async () => {
  uploading.value = true
  try {
    await api.value.deleteBranding(props.kind)
    emit('update:modelValue', '')
    emit('changed', '')
    syncStore('')
    ElMessage.success(`${label.value} 已恢复默认`)
  } catch (e) {
    // 错误提示已由请求拦截器统一处理
  } finally {
    uploading.value = false
  }
}
</script>

<style lang="less" scoped>
@import '@/styles/variables.less';

.branding-uploader {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: @spacing-md;
  width: 100%;
}

.branding-preview {
  display: flex;
  align-items: center;
  justify-content: center;
  width: 96px;
  height: 96px;
  border: 1px dashed var(--el-border-color);
  border-radius: @border-radius-lg;
  background: var(--el-fill-color-lighter);
  overflow: hidden;
}

.branding-image {
  max-width: 100%;
  max-height: 100%;
  object-fit: contain;
}

.branding-placeholder {
  color: @text-color-secondary;
  font-size: @font-size-xs;
}

.branding-actions {
  display: flex;
  align-items: center;
  gap: @spacing-sm;
}
</style>
