import { defineConfig } from 'vite'
import react from '@vitejs/plugin-react'

export default defineConfig({
  plugins: [react()],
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
