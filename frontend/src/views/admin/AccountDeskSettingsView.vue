<template>
  <AppLayout>
    <div class="mx-auto max-w-4xl space-y-5">
      <RouterLink to="/admin/account-desk" class="text-sm text-primary-600 dark:text-primary-300">← {{ t('deskOps.desk') }}</RouterLink>
      <h1 class="text-xl font-semibold">{{ t('deskOps.title') }}</h1>
      <section class="border-t border-gray-200 py-4 dark:border-dark-700" aria-labelledby="notification-title">
        <h2 id="notification-title" class="mb-3 font-semibold">{{ t('deskOps.alerts') }}</h2>
        <form v-if="alerts" class="space-y-3" @submit.prevent="saveAlerts">
          <label class="flex items-center gap-2"><input v-model="alerts.enabled" type="checkbox">{{ t('deskOps.emailAlerts') }}</label>
          <div class="grid gap-3 sm:grid-cols-2">
            <label>{{ t('deskOps.recipient') }}<input v-model.trim="alerts.recipient" type="email" :required="alerts.enabled" maxlength="254" class="input w-full"></label>
            <label>{{ t('deskOps.minutes') }}<input v-model.number="alerts.cooldown_minutes" type="number" min="5" max="1440" required class="input w-full"></label>
          </div>
          <div class="flex flex-wrap gap-4">
            <label class="flex items-center gap-2"><input v-model="alerts.balance_low" type="checkbox">{{ t('deskOps.balance') }}</label>
            <label class="flex items-center gap-2"><input v-model="alerts.weekly_quota" type="checkbox">{{ t('deskOps.weekly') }}</label>
          </div>
          <div class="flex flex-wrap items-center gap-3">
            <button class="btn btn-primary btn-sm" :disabled="busyAlerts || !alertsDirty || (alerts.enabled && !alerts.balance_low && !alerts.weekly_quota)"><Icon name="check" size="sm"/>{{ t('deskOps.saveAlerts') }}</button>
            <span class="text-sm text-gray-500">{{ smtp ? t('deskOps.smtpReady') : t('deskOps.smtpMissing') }}</span>
          </div>
        </form>
        <p v-else-if="!alertError" role="status">{{ t('deskOps.loading') }}</p>
        <p v-if="alertError" role="alert" class="mt-2 text-sm text-red-600">{{ alertError }} <button v-if="!alerts" class="underline" @click="loadAlerts">{{ t('deskOps.retry') }}</button></p>
        <p v-if="alertSaved" role="status" class="mt-2 text-sm text-emerald-700">{{ t('deskOps.saved') }}</p>
      </section>
      <section class="border-t border-gray-200 py-4 dark:border-dark-700" aria-labelledby="quota-title">
        <h2 id="quota-title" class="mb-3 font-semibold">{{ t('deskOps.pool') }}</h2>
        <form v-if="pool" class="space-y-3" @submit.prevent="savePool">
          <label class="flex items-center gap-2"><input v-model="pool.enabled" type="checkbox">{{ t('deskOps.poolEnabled') }}</label>
          <div class="grid gap-3 sm:grid-cols-2">
            <label>{{ t('deskOps.recipient') }}<input v-model.trim="pool.email" type="email" :required="pool.enabled" class="input w-full"></label>
            <label>{{ t('deskOps.percent') }}<input v-model.number="pool.remaining_percent" type="number" min="0" max="99.99" step="0.01" required class="input w-full"></label>
            <label>{{ t('deskOps.count') }}<input v-model.number="pool.count" type="number" min="1" max="100000" required class="input w-full"></label>
            <label>{{ t('deskOps.interval') }}<input v-model.number="pool.interval_seconds" type="number" min="60" max="3600" required class="input w-full"></label>
            <label>{{ t('deskOps.scope') }}<select v-model="pool.scope" class="input w-full"><option value="group">{{ t('deskOps.group') }}</option><option value="all">{{ t('deskOps.all') }}</option></select></label>
            <label>{{ t('deskOps.window') }}<select v-model="pool.window" class="input w-full"><option value="any">{{ t('deskOps.any') }}</option><option value="5h">5 h</option><option value="7d">7 d</option></select></label>
          </div>
          <button class="btn btn-primary btn-sm" :disabled="busyPool || !poolDirty"><Icon name="check" size="sm"/>{{ t('deskOps.savePool') }}</button>
        </form>
        <p v-else-if="!poolError" role="status">{{ t('deskOps.loading') }}</p>
        <p v-if="poolError" role="alert" class="mt-2 text-sm text-red-600">{{ poolError }} <button v-if="!pool" class="underline" @click="loadPool">{{ t('deskOps.retry') }}</button></p>
        <p v-if="poolSaved" role="status" class="mt-2 text-sm text-emerald-700">{{ t('deskOps.saved') }}</p>
      </section>
    </div>
  </AppLayout>
</template>

<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { apiClient } from '@/api/client'
import AppLayout from '@/components/layout/AppLayout.vue'
import Icon from '@/components/icons/Icon.vue'

const { t } = useI18n()

interface Alerts { enabled: boolean; recipient: string; balance_low: boolean; weekly_quota: boolean; cooldown_minutes: number }
interface Pool { enabled: boolean; email: string; remaining_percent: number; count: number; interval_seconds: number; scope: 'all' | 'group'; window: 'any' | '5h' | '7d' }
const alertsPath = '/admin/account-ops/config', poolPath = '/admin/pool-quota-alert'
const alerts = ref<Alerts | null>(null), pool = ref<Pool | null>(null)
const originalAlerts = ref(''), originalPool = ref(''), smtp = ref(false)
const busyAlerts = ref(false), busyPool = ref(false)
const alertError = ref(''), poolError = ref(''), alertSaved = ref(false), poolSaved = ref(false)
const alertsDirty = computed(() => !!alerts.value && JSON.stringify(alerts.value) !== originalAlerts.value)
const poolDirty = computed(() => !!pool.value && JSON.stringify(pool.value) !== originalPool.value)
async function loadAlerts() {
  alertError.value = ''
  try {
    const { data } = await apiClient.get<{ config: Alerts; smtp_configured: boolean }>(alertsPath)
    alerts.value = { ...data.config }; originalAlerts.value = JSON.stringify(data.config); smtp.value = data.smtp_configured
  } catch { alertError.value = t('deskOps.readError') }
}
async function loadPool() {
  poolError.value = ''
  try {
    const { data } = await apiClient.get<{ config: Pool }>(poolPath)
    pool.value = { ...data.config }; originalPool.value = JSON.stringify(data.config)
  } catch { poolError.value = t('deskOps.readError') }
}
async function saveAlerts() {
  if (!alerts.value || busyAlerts.value || !alertsDirty.value) return
  busyAlerts.value = true; alertSaved.value = false; alertError.value = ''
  try {
    const payload = { ...alerts.value }; const { data } = await apiClient.put<Alerts>(alertsPath, payload)
    originalAlerts.value = JSON.stringify(data); alertSaved.value = true
  } catch { alertError.value = t('deskOps.writeError') } finally { busyAlerts.value = false }
}
async function savePool() {
  if (!pool.value || busyPool.value || !poolDirty.value) return
  busyPool.value = true; poolSaved.value = false; poolError.value = ''
  try {
    const payload = { ...pool.value }; const { data } = await apiClient.put<{ config: Pool }>(poolPath, payload)
    originalPool.value = JSON.stringify(data.config); poolSaved.value = true
  } catch { poolError.value = t('deskOps.writeError') } finally { busyPool.value = false }
}
onMounted(() => { void loadAlerts(); void loadPool() })
</script>
