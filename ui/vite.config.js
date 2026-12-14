import { defineConfig } from 'vite'
import vue from '@vitejs/plugin-vue'
import AutoImport from 'unplugin-auto-import/vite'
import Components from 'unplugin-vue-components/vite'
import { ElementPlusResolver } from 'unplugin-vue-components/resolvers'
import { resolve } from 'path'

// https://vitejs.dev/config/
export default defineConfig(({ command }) => ({
  plugins: [
    vue(),
    AutoImport({
      imports: ['vue'],
      resolvers: [ElementPlusResolver()],
      dts: 'src/auto-imports.d.ts'
    }),
    Components({
      resolvers: [ElementPlusResolver()],
      dts: 'src/components.d.ts'
    })
  ],
  base: '/',
  // 生产构建时用 esbuild 压缩并移除 console/debugger（dev 保留调试输出）。
  // 该选项供 build.minify='esbuild' 的压缩器读取。
  esbuild: command === 'build' ? { drop: ['console', 'debugger'] } : {},
  resolve: {
    alias: {
      '@': resolve(__dirname, 'src')
    }
  },
  build: {
    outDir: '../server/web',
    emptyOutDir: true,
    // 目标浏览器与 Vue 3 / Element Plus 2.4 的支持面一致。
    // 不再产出 legacy 双份产物：有 type=module 但缺新语法的浏览器
    // 由 index.html 内联守卫捕获（SyntaxError / 能力探测 / 15s 看门狗）后跳转 /lite。
    target: 'es2020',
    cssTarget: 'chrome90',
    // 多页面入口配置（scalar 已拆为独立构建，见 scalar.vite.config.js）
    rollupOptions: {
      input: {
        main: resolve(__dirname, 'index.html'),
      },
      output: {
        // 手动分包策略
        manualChunks: {
          // Vue 核心
          'vue-vendor': ['vue', 'vue-router'],
          // Axios
          'axios-vendor': ['axios']
        },
        // 文件名模板
        chunkFileNames: 'assets/js/[name]-[hash].js',
        entryFileNames: 'assets/js/[name]-[hash].js',
        assetFileNames: (assetInfo) => {
          // icons 放在 assets/icons 下
          if (assetInfo.name.includes('icons') || assetInfo.name.includes('icon')) {
            return 'assets/icons/[name]-[hash][extname]'
          }
          return 'assets/[ext]/[name]-[hash][extname]'
        }
      }
    },
    // 压缩配置：使用 esbuild（Go 实现），比 terser 快一个数量级
    minify: 'esbuild',
    // 启用 source map 便于调试（生产可关闭）
    sourcemap: false
  },
  server: {
    port: 3000,
    historyApiFallback: true,
    proxy: {
      '/api': {
        target: 'http://localhost:8888',
        changeOrigin: true
      },
      '/download': {
        target: 'http://localhost:8888',
        changeOrigin: true
      },
      '/share': {
        target: 'http://localhost:8888',
        changeOrigin: true
      },
      // 站点品牌图（自定义 logo / favicon）由后端提供
      '/branding': {
        target: 'http://localhost:8888',
        changeOrigin: true
      }
    }
  },
  // 依赖预构建优化
  optimizeDeps: {
    include: ['vue', 'vue-router', 'axios', 'element-plus', '@element-plus/icons-vue']
  }
}))
