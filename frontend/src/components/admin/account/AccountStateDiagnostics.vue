<template>
  <section class="space-y-4">
    <p class="text-sm">{{ t(k + 'probeIntro') }}</p>
    <div class="max-w-sm space-y-1">
      <div class="flex items-center justify-between">
        <label for="state-probe-model" class="input-label">{{ t(k + 'model') }}</label>
        <button class="text-xs text-primary-600" :disabled="busy" @click="manual = !manual">{{ t(k + (manual ? 'fromList' : 'manual')) }}</button>
      </div>
      <input v-if="manual" id="state-probe-model" v-model.trim="manualModel" class="input w-full" maxlength="200" :disabled="busy" />
      <select v-else id="state-probe-model" v-model="selection" :disabled="busy" class="input w-full">
        <option v-for="option in models" :key="option.id" :value="option.id">{{ option.display_name || option.id }}</option>
      </select>
    </div>
    <p v-if="!supported" class="text-sm text-amber-600">{{ t(k + 'unsupported') }}</p>
    <p v-if="error" role="alert" class="text-sm text-red-600">{{ error }}</p>
    <div v-if="result" class="space-y-2 rounded-lg border p-3 text-sm dark:border-dark-500" aria-live="polite">
      <strong>{{ t(k + result.signal) }}</strong>
      <dl class="grid grid-cols-[auto_1fr] gap-x-4 gap-y-1">
        <dt>{{ t(k + 'first') }}</dt><dd>{{ stepText(result.first) }}</dd>
        <dt>{{ t(k + 'follow') }}</dt><dd>{{ stepText(result.continuation) }}</dd>
        <dt>{{ t(k + 'reported') }}</dt><dd>{{ result.reported_model || '—' }}</dd>
        <dt>{{ t(k + 'finished') }}</dt><dd>{{ new Date(result.finished_at).toLocaleString(locale) }}</dd>
      </dl>
      <p v-if="result.detail">{{ t(k + result.detail) }}</p>
    </div>
    <p v-else class="rounded-lg border border-dashed p-8 text-center text-sm text-gray-500 dark:border-dark-500">{{ t(k + (busy ? 'probing' : 'emptyProbe')) }}</p>
    <p class="rounded-lg border p-3 text-xs text-gray-500 dark:border-dark-500">{{ t(k + 'limitation') }}</p>
  </section>
</template>

<script setup lang="ts">
import { computed, ref, onBeforeUnmount, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { apiClient } from '@/api/client'
import type { Account, ClaudeModel } from '@/types'
interface Step { status: number; duration_ms: number }
interface Result { first: Step; continuation?: Step; signal: 'reissued' | 'stable' | 'inconclusive'; detail?: string; reported_model?: string; finished_at: string }
const props = defineProps<{ account: Account; models: ClaudeModel[] }>()
const emit = defineEmits<{ running: [boolean]; ready: [boolean] }>()
const { t, locale } = useI18n()
const k = 'admin.accounts.testModal.suite.'
const selection = ref('')
const manual = ref(false)
const manualModel = ref('')
const model = computed(() => manual.value ? manualModel.value : selection.value)
const supported = computed(() => props.account.type === 'oauth' && props.account.platform === 'openai')
const ready = computed(() => supported.value && /^[A-Za-z0-9][A-Za-z0-9._:/@-]{0,199}$/.test(model.value))
const result = ref<Result | null>(null)
const error = ref('')
const busy = ref(false)
let active: AbortController | null = null

watch(() => props.models, options => {
  if (!options.some(option => option.id === selection.value)) selection.value = options.find(option => option.id === 'gpt-6-astra')?.id || options[0]?.id || ''
}, { immediate: true })
watch(ready, value => emit('ready', value), { immediate: true })
watch(model, () => { result.value = null; error.value = '' })
function stepText(step?: Step) { return step ? (step.status ? 'HTTP ' + step.status : t(k + 'noStatus')) + ' · ' + step.duration_ms + ' ms' : '—' }
async function start() {
  if (!ready.value || active) return
  const controller = new AbortController()
  active = controller
  busy.value = true
  emit('running', true)
  result.value = null
  error.value = ''
  try {
    const { data } = await apiClient.post<Result>(`/admin/accounts/${props.account.id}/state-probe`, { model_id: model.value }, { signal: controller.signal, timeout: 100000 })
    if (active === controller) result.value = data
  } catch (reason) {
    if (active === controller && !controller.signal.aborted) error.value = reason instanceof Error ? reason.message : t('common.unknownError')
  } finally {
    if (active === controller) { active = null; busy.value = false; emit('running', false) }
  }
}
onBeforeUnmount(() => { active?.abort(); active = null; emit('running', false) })
defineExpose({ start })
</script>
