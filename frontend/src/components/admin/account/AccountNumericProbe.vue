<template>
  <section class="space-y-4">
    <label class="block space-y-1.5">
      <span class="text-sm font-medium text-gray-700 dark:text-gray-300">{{ t('admin.accounts.selectTestModel') }}</span>
      <Select
        v-model="model"
        :options="textModels"
        :disabled="loading || running"
        value-key="id"
        label-key="display_name"
        :placeholder="t(loading ? 'common.loading' : 'admin.accounts.selectTestModel')"
      />
    </label>
    <p v-if="!textModels.length && !loading" class="text-sm text-gray-500">{{ t('admin.accounts.numericProbe.noModels') }}</p>
    <label class="flex items-start gap-2 text-sm text-gray-700 dark:text-gray-300">
      <input v-model="consent" class="mt-1" type="checkbox" :disabled="running || !model" />
      <span>{{ t('admin.accounts.numericProbe.consent', { account: account.name, model: model || '…' }) }}</span>
    </label>
    <div class="flex items-center gap-3">
      <button v-if="running" type="button" class="btn btn-secondary" @click="cancel">{{ t('common.cancel') }}</button>
      <button v-else type="button" class="btn btn-primary" :disabled="!consent || !model || loading" @click="start">
        {{ t('admin.accounts.numericProbe.start') }}
      </button>
      <span v-if="running" class="text-sm text-gray-600 dark:text-gray-300" role="status">
        {{ round ? t('admin.accounts.numericProbe.progress', { round }) : t('common.loading') }}
      </span>
    </div>
    <p v-if="failure" class="text-sm text-red-600 dark:text-red-400" role="alert">{{ failure }}</p>
    <p v-else-if="cancelled" class="text-sm text-gray-500" role="status">{{ t('admin.accounts.numericProbe.cancelled') }}</p>
    <div v-if="result" class="space-y-1 border-t border-gray-200 pt-3 text-sm dark:border-dark-600" aria-live="polite">
      <p class="font-semibold text-gray-900 dark:text-gray-100">
        {{ result.decision === 'accept' ? t('admin.accounts.numericProbe.matched', { model: result.accepted_model_name }) : t('admin.accounts.numericProbe.unknown') }}
      </p>
      <p class="text-gray-600 dark:text-gray-300">
        {{ t('admin.accounts.numericProbe.scores', { known: percent(result.probability), unknown: percent(result.unknown_probability) }) }}
      </p>
      <p class="text-xs text-gray-500">{{ t('admin.accounts.numericProbe.interpretation') }}</p>
    </div>
  </section>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, ref, shallowRef, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import Select from '@/components/common/Select.vue'
import { buildApiUrl } from '@/api/client'
import { ADMIN_UI_REQUEST_HEADER } from '@/api/adminUIRequest'
import type { Account, ClaudeModel } from '@/types'
import type { ModelProbeScore } from '@/utils/modelProbe'

const props = defineProps<{ account: Account; models: ClaudeModel[]; loading: boolean }>()
const emit = defineEmits<{ running: [value: boolean] }>()
const { t, locale } = useI18n()
const textModels = computed(() => props.models.filter(({ id }) =>
  !/(?:image|imagine|dall-e|sora|veo|video|audio|tts|whisper|transcrib|speech|realtime|embedding|moderation|rerank)/i.test(id)
).map(({ id, display_name }) => ({ id, display_name })))
const model = ref('')
const consent = ref(false)
const running = ref(false)
const cancelled = ref(false)
const round = ref(0)
const failure = ref('')
const result = shallowRef<ModelProbeScore | null>(null)
let active: AbortController | null = null

const percent = (value: number) => new Intl.NumberFormat(locale.value, {
  style: 'percent', maximumFractionDigits: 1
}).format(value)

function cancel() {
  if (!active) return
  active.abort()
  active = null
  running.value = false
  cancelled.value = true
  emit('running', false)
}
defineExpose({ cancel })
onBeforeUnmount(cancel)

watch(textModels, (options) => {
  if (!options.some(({ id }) => id === model.value)) model.value = options[0]?.id || ''
}, { immediate: true })
watch([model, () => props.account.id], () => {
  cancel()
  consent.value = false
  result.value = null
  cancelled.value = false
  failure.value = ''
}, { flush: 'sync' })

async function sample(accountId: number, modelId: string, count: number, variant: number[], signal: AbortSignal) {
  const response = await fetch(buildApiUrl(`/admin/accounts/${accountId}/test`), {
    method: 'POST',
    headers: { Authorization: `Bearer ${localStorage.getItem('auth_token')}`,
      'Content-Type': 'application/json', [ADMIN_UI_REQUEST_HEADER]: '1' },
    body: JSON.stringify({ mode: 'numeric_probe', model_id: modelId, numeric_probe_count: count, numeric_probe_variant: variant }),
    signal
  })
  if (!response.ok || !response.body) throw new Error(t('admin.accounts.numericProbe.httpError', { status: response.status }))
  const reader = response.body.getReader()
  const decoder = new TextDecoder()
  let buffer = ''
  let reply = ''
  let complete = false
  try {
    while (!complete) {
      const { value, done } = await reader.read()
      signal.throwIfAborted()
      buffer += decoder.decode(value, { stream: !done })
      const lines = buffer.split('\n')
      buffer = done ? '' : lines.pop() || ''
      if (buffer.length > 65536) throw new Error(t('admin.accounts.numericProbe.invalid'))
      for (const line of lines) {
        if (!line.startsWith('data:')) continue
        let event
        try { event = JSON.parse(line.slice(5).trim()) } catch { throw new Error(t('admin.accounts.numericProbe.invalid')) }
        if (event.type === 'error' || (event.type === 'test_complete' && event.success !== true)) {
          throw new Error(event.error || t('admin.accounts.testFailed'))
        }
        if (event.type === 'content') {
          if (typeof event.text !== 'string') throw new Error(t('admin.accounts.numericProbe.invalid'))
          reply += event.text
          if (reply.length > 16384) throw new Error(t('admin.accounts.numericProbe.invalid'))
        }
        if (event.type === 'test_complete') {
          complete = true
          break
        }
      }
      if (done) break
    }
  } finally {
    await reader.cancel().catch(() => undefined)
  }
  if (!complete) throw new Error(t('admin.accounts.numericProbe.incomplete'))
  let text = reply.trim()
  if (text.startsWith('[') && text.endsWith(']')) text = text.slice(1, -1).trim()
  if (!/^\d+(?:(?:\s*[,，;；、]\s*|\s+)\d+)*$/u.test(text)) throw new Error(t('admin.accounts.numericProbe.invalid'))
  const values = text.split(/[\s,，;；、]+/u).map(Number)
  if (values.length !== count || values.some(n => !Number.isInteger(n) || n < 1 || n > 355)) {
    throw new Error(t('admin.accounts.numericProbe.invalid'))
  }
  return values
}

async function start() {
  if (active || !consent.value || !model.value || props.loading) return
  const controller = new AbortController()
  active = controller
  const accountId = props.account.id
  const modelId = model.value
  consent.value = false
  running.value = true
  cancelled.value = false
  round.value = 0
  failure.value = ''
  result.value = null
  emit('running', true)
  try {
    const { generateModelProbeChallenges, scoreModelProbe } = await import('@/utils/modelProbe')
    const challenges = generateModelProbeChallenges()
    if (challenges.length !== 3) throw new Error(t('admin.accounts.numericProbe.invalid'))
    const samples: number[][] = []
    for (const challenge of challenges) {
      controller.signal.throwIfAborted()
      round.value = samples.length + 1
      samples.push(await sample(accountId, modelId, challenge.expected_count, challenge.variant, controller.signal))
    }
    controller.signal.throwIfAborted()
    const score = await scoreModelProbe(samples, challenges.map(({ expected_count }) => expected_count))
    if (active === controller) result.value = score
  } catch (error) {
    if (active === controller) failure.value = error instanceof Error ? error.message : t('common.unknownError')
  } finally {
    if (active === controller) {
      active = null
      running.value = false
      emit('running', false)
    }
  }
}
</script>
