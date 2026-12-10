<template>
  <section class="space-y-4">
    <template v-if="!embedded">
    <label class="block space-y-1.5">
      <span class="input-label">{{ t('admin.accounts.selectTestModel') }}</span>
      <Select v-model="model" :options="modelOptions" :disabled="running || loading" />
    </label>
    <p v-if="!models.length && !loading" class="text-sm text-gray-500">{{ t('admin.accounts.numericProbe.noModels') }}</p>
    <fieldset>
      <legend class="input-label">{{ t(prefix + 'challenge') }}</legend>
      <div class="flex flex-wrap gap-4 text-sm">
        <label v-for="option in challenges" :key="option" class="flex items-center gap-2">
          <input v-model="challenge" type="radio" :value="option" :disabled="running" />
          {{ t(prefix + option) }}
        </label>
      </div>
    </fieldset>
    <p v-if="model" class="text-sm text-gray-600 dark:text-gray-300">{{ t(prefix + 'call', { account: account.name, model }) }}</p>
    <button v-if="running" type="button" class="btn btn-secondary" @click="cancel">{{ t('common.cancel') }}</button>
    <button v-else type="button" class="btn btn-primary" :disabled="loading || !model" @click="run">{{ t(prefix + 'start') }}</button>
    </template>
    <p v-if="running" class="text-sm text-gray-500" role="status">{{ t('common.loading') }}</p>
    <p v-if="failure" class="text-sm text-red-600 dark:text-red-400" role="alert">{{ failure }}</p>
    <p v-else-if="cancelled" class="text-sm text-gray-500" role="status">{{ t('admin.accounts.numericProbe.cancelled') }}</p>
    <div v-if="complete" class="space-y-2 border-t pt-3" aria-live="polite">
      <p v-if="challenge === 'candy'" class="font-medium">{{ t(prefix + (verdict || 'invalid')) }}</p>
      <template v-else>
        <img v-if="preview" :src="preview" :alt="t(prefix + 'preview')" class="max-h-96 w-full object-contain" />
        <p class="text-sm text-gray-500">{{ t(prefix + (preview ? 'previewHint' : 'noPreview')) }}</p>
      </template>
    </div>
    <details v-if="reply && !running" class="text-sm" :open="challenge === 'candy'">
      <summary class="cursor-pointer font-medium">{{ t(prefix + 'raw') }}</summary>
      <pre class="mt-2 max-h-64 overflow-auto whitespace-pre-wrap break-words rounded bg-gray-50 p-3 dark:bg-dark-800">{{ reply }}</pre>
    </details>
  </section>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import Select from '@/components/common/Select.vue'
import { runIntelligentTest, intelligenceVerdict } from '@/api/admin/intelligentTests'
import type { Account, ClaudeModel } from '@/types'
import { intelligencePreview } from '@/utils/intelligencePreview'

const props = defineProps<{ account: Account; models: ClaudeModel[]; loading: boolean; embedded?: boolean }>()
const emit = defineEmits<{ running: [value: boolean] }>()
const { t } = useI18n()
const prefix = 'admin.accounts.testModal.intelligence.'
const challenges = ['candy', 'pelican'] as const
const challenge = ref<(typeof challenges)[number]>('candy')
const modelOptions = computed(() => props.models.map(({ id, display_name }) => ({ value: id, label: display_name })))
const model = ref('')
const reply = ref('')
const verdict = ref<'correct' | 'incorrect' | null>(null)
const failure = ref('')
const complete = ref(false)
const cancelled = ref(false)
const running = ref(false)
let active: AbortController | null = null
const preview = computed(() => complete.value && challenge.value === 'pelican' ? intelligencePreview(reply.value) : null)

function cancel() {
  if (!active) return
  active.abort()
  active = null
  running.value = false
  cancelled.value = true
  emit('running', false)
}
function runQuestion(kind: 'candy' | 'pelican', modelID: string) {
  if (!props.models.some(option => option.id === modelID)) return
  challenge.value = kind
  model.value = modelID
  return run()
}
defineExpose({ cancel, runQuestion })
onBeforeUnmount(cancel)
watch(() => props.models, (options) => {
  if (!options.some(({ id }) => id === model.value)) model.value = options[0]?.id || ''
}, { immediate: true })
watch([() => props.account.id, model, challenge], () => {
  cancel()
  reply.value = ''
  verdict.value = null
  failure.value = ''
  complete.value = false
  cancelled.value = false
}, { flush: 'sync' })

async function run() {
  if (active || props.loading || !model.value) return
  const controller = new AbortController()
  active = controller
  running.value = true
  reply.value = ''
  verdict.value = null
  failure.value = ''
  cancelled.value = false
  complete.value = false
  emit('running', true)
  try {
    const record = await runIntelligentTest(props.account.id, challenge.value, model.value, controller.signal)
    if (active !== controller) return
    reply.value = record.result || ''
    verdict.value = intelligenceVerdict(record)
    if (record.status === 'cancelled') {
      cancelled.value = true
      return
    }
    if (record.error_message) throw new Error(record.error_message)
    if (!reply.value.trim() || !['success', 'completed', 'suspected_degradation', 'failed'].includes(record.status)) {
      throw new Error(t('admin.accounts.numericProbe.incomplete'))
    }
    if (challenge.value === 'candy' && !verdict.value) throw new Error(t(prefix + 'invalid'))
    complete.value = true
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
