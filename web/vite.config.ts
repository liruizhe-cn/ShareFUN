import { defineConfig, type Plugin } from 'vite'
import react from '@vitejs/plugin-react'
import tailwindcss from '@tailwindcss/vite'
import path from 'node:path'

function rewritePublicFontsForBase(base: string): Plugin {
  const normalized = base.endsWith('/') ? base : `${base}/`
  return {
    name: 'rewrite-public-fonts-for-base',
    transform(code, id) {
      if (normalized === '/' || !id.endsWith('.css')) return null
      if (!code.includes("url('/fonts/")) return null
      return {
        code: code.replaceAll("url('/fonts/", `url('${normalized}fonts/`),
        map: null,
      }
    },
  }
}

const basePath = process.env.VITE_BASE_PATH || '/'
const outDir = process.env.VITE_OUT_DIR
  ? path.resolve(__dirname, process.env.VITE_OUT_DIR)
  : path.resolve(__dirname, '../internal/webui/dist')

export default defineConfig({
  base: basePath,
  define: {
    __SF_DEMO_MODE__: JSON.stringify(process.env.VITE_DEMO_MODE === '1'),
  },
  plugins: [react(), tailwindcss(), rewritePublicFontsForBase(basePath)],
  build: {
    outDir,
    emptyOutDir: true,
    sourcemap: false,
    // Keep the framework cacheable when a workspace view changes.
    rollupOptions: {
      output: {
        manualChunks: {
          translations: [
            './src/lib/i18n/locales/en.ts',
            './src/lib/i18n/locales/ja.ts',
            './src/lib/i18n/locales/zh-CN.ts',
            './src/lib/i18n/locales/zh-TW.ts',
          ],
          framework: ['react', 'react-dom', 'react-dom/client'],
          transfer: ['tus-js-client', 'qrcode'],
        },
      },
    },
    target: 'es2022',
  },
  server: {
    port: 5173,
    proxy: {
      '/api': {
        target: 'http://127.0.0.1:18090',
        changeOrigin: true,
      },
    },
  },
})
