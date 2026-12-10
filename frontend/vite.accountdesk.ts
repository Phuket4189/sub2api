import { resolve } from 'node:path'
import { defineConfig } from 'vite'
import vue from '@vitejs/plugin-vue'

export default defineConfig(() => {
  const release = process.env.ACCOUNT_DESK_RELEASE || ''
  if (!/^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$/.test(release)) throw new Error('Invalid ACCOUNT_DESK_RELEASE')
  return {
    root: __dirname, base: `/_account-desk/${release}/`, publicDir: false,
    define: { 'import.meta.env.VITE_API_BASE_URL': JSON.stringify('/api/v1'),
      'import.meta.env.VITE_DESK_RELEASE': JSON.stringify(release) },
    plugins: [vue(), {
      name: 'desk-only-routes',
      generateBundle() {
        const ids = new Set(this.getModuleIds())
        for (const core of ['src/router/index.ts', 'src/components/common/VersionBadge.vue']) {
          if (ids.has(resolve(__dirname, core))) this.error(`Core-only module imported in desk bundle: ${core}`)
        }
      }
    }],
    resolve: { alias: [
      // setLocale() resolves the active router to refresh the document title.
      { find: /^@\/router$/, replacement: resolve(__dirname, 'src/desk-shell/router.ts') },
      { find: /^@\/components\/common\/VersionBadge\.vue$/, replacement: resolve(__dirname, 'src/desk-shell/ReleaseBadge.vue') },
      { find: '@', replacement: resolve(__dirname, 'src') },
      { find: 'vue-i18n', replacement: 'vue-i18n/dist/vue-i18n.runtime.esm-bundler.js' }
    ] },
    build: { outDir: resolve(__dirname, 'dist-account-desk', release), emptyOutDir: false,
      rollupOptions: { input: resolve(__dirname, 'desk.html') } }
  }
})
