import { createApp } from 'vue'
import { createPinia } from 'pinia'
import i18n, { initI18n } from '@/i18n'
import { useAppStore, useAuthStore } from '@/stores'
import DeskShell from './DeskShell.vue'
import router from './router'
import '@/style.css'

async function bootstrap() {
  const theme = localStorage.getItem('theme')
  document.documentElement.classList.toggle('dark', theme === 'dark' || (!theme && matchMedia('(prefers-color-scheme: dark)').matches))
  const app = createApp(DeskShell)
  app.use(createPinia())
  useAppStore().initFromInjectedConfig()
  useAuthStore().checkAuth()
  await initI18n()
  app.use(i18n).use(router)
  await router.isReady()
  app.mount('#app')
}
void bootstrap()
