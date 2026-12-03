import { readFileSync } from 'node:fs'
import { defineConfig } from 'vite'
import react from '@vitejs/plugin-react'

// 版本号的唯一来源是仓库根目录的 VERSION 文件。
// 应用界面、GitHub Release、README 都对着它 —— 要改版本只改那一处。
const version = readFileSync(new URL('../VERSION', import.meta.url), 'utf8').trim()

export default defineConfig({
  plugins: [react()],
  define: {
    __APP_VERSION__: JSON.stringify(version),
  },
  build: {
    outDir: 'dist',
    emptyOutDir: true,
    target: 'es2020',
    // 小图标内联进 CSS/JS，减少一次资源往返，首屏更快
    assetsInlineLimit: 8192,
    chunkSizeWarningLimit: 900,
  },
  server: {
    port: 34115,
    strictPort: true,
  },
})
