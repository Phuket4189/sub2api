<template>
  <BaseDialog show width="narrow" :title="text('settings')" :show-close-button="!saving" :close-on-escape="!saving" @close="emit('close')">
    <form id="ticket-health-settings" class="space-y-3" @submit.prevent="save">
      <label for="ticket-health-threshold" class="block text-sm font-medium">{{ text('threshold') }}</label>
      <input id="ticket-health-threshold" v-model="value" class="input w-24" type="number" min="0" max="20" step="1" required :disabled="loading || saving" aria-describedby="ticket-health-setting-hint" />
      <p id="ticket-health-setting-hint" class="text-sm text-gray-500">{{ text('settingHint') }}</p>
      <p v-if="loading" role="status">{{ t('common.loading') }}</p>
      <p v-if="error" role="alert" class="text-sm text-red-600">{{ error }}</p>
      <button v-if="loadFailed" class="btn btn-secondary btn-sm" type="button" @click="load">{{ text('retry') }}</button>
    </form>
    <template #footer>
      <button class="btn btn-secondary" :disabled="saving" @click="emit('close')">{{ t('common.cancel') }}</button>
      <button class="btn btn-primary" form="ticket-health-settings" type="submit" :disabled="!valid || loading || saving">{{ t('common.save') }}</button>
    </template>
  </BaseDialog>
</template>

<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { apiClient } from '@/api/client'
import BaseDialog from '@/components/common/BaseDialog.vue'

const emit = defineEmits<{ close: [] }>()
const { t } = useI18n()
const text = (key: string) => t('admin.accounts.ticketHealth.' + key)
const value = ref<number | string>('')
const loading = ref(false), saving = ref(false), loadFailed = ref(false), error = ref('')
const valid = computed(() => typeof value.value === 'number' && Number.isInteger(value.value) && value.value >= 0 && value.value <= 20)
const path = '/admin/settings/ticket-health'
async function load() {
  loading.value = true
  loadFailed.value = false
  error.value = ''
  try {
    const { data } = await apiClient.get<{ threshold: number }>(path)
    value.value = data.threshold
    if (!valid.value) throw new Error('invalid threshold')
  } catch {
    value.value = ''
    loadFailed.value = true
    error.value = text('loadFailed')
  } finally { loading.value = false }
}
async function save() {
  if (!valid.value || saving.value || loading.value) return
  saving.value = true
  error.value = ''
  try {
    await apiClient.put(path, { threshold: value.value })
    emit('close')
  } catch { error.value = text('saveFailed') }
  finally { saving.value = false }
}
onMounted(load)
</script>
