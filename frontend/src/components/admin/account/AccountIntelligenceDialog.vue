<template>
  <BaseDialog :show="true" width="extra-wide" :title="t('admin.accounts.testModal.methodIntelligence')" @close="emit('close')">
    <div class="space-y-4">
      <header class="flex items-center gap-3 rounded-xl border border-amber-400/25 bg-amber-500/5 p-3">
        <span class="rounded-lg bg-amber-500 p-2 text-white"><Icon name="beaker" size="md" /></span>
        <div class="min-w-0">
          <p class="truncate font-semibold">{{ account.name }}</p>
          <p class="text-xs text-gray-500 dark:text-gray-400">{{ account.platform }} · {{ t(k + 'subtitle') }}</p>
        </div>
      </header>
      <div class="inline-flex flex-wrap gap-1 rounded-lg border border-gray-300 p-1 dark:border-dark-500" role="group" :aria-label="t('admin.accounts.numericProbe.method')">
        <button v-for="item in tabs" :key="item" class="rounded px-3 py-1 text-sm" :class="tab === item ? 'bg-primary-100 font-medium text-primary-700 dark:bg-dark-600 dark:text-primary-300' : ''" :disabled="busy" :aria-pressed="tab === item" @click="tab = item">
          {{ t(k + item) }}
        </button>
      </div>
      <p v-if="modelError" role="alert" class="text-sm text-red-600">{{ modelError }}</p>
      <section v-show="tab === 'question'" class="space-y-4">
        <div class="flex flex-wrap gap-2">
          <button class="btn btn-secondary btn-sm" :disabled="busy || loading" @click="scheduleOpen = true"><Icon name="clock" size="sm" />{{ t(k + 'candySchedule') }}</button>
          <button class="btn btn-secondary btn-sm" :disabled="busy" @click="showHistory"><Icon name="chart" size="sm" />{{ t(k + 'candyHistory') }}</button>
        </div>
        <fieldset :disabled="busy || loading" class="space-y-3">
          <legend class="input-label">{{ t(k + 'questionKind') }}</legend>
          <div class="flex flex-wrap gap-4 text-sm">
            <label v-for="kind in ['candy', 'pelican'] as const" :key="kind">
              <input v-model="challenge" type="radio" :value="kind" /> {{ t('admin.accounts.testModal.intelligence.' + kind) }}
            </label>
          </div>
          <label class="input-label">{{ t('admin.accounts.selectTestModel') }}</label>
          <div class="flex flex-wrap gap-x-4 gap-y-2">
            <label v-for="option in models" :key="option.id" class="flex items-center gap-2 text-sm">
              <input v-model="selected" type="checkbox" :value="option.id" />{{ option.display_name || option.id }}
            </label>
            <p v-if="!models.length" class="text-sm text-gray-500">{{ t(loading ? 'common.loading' : 'admin.accounts.numericProbe.noModels') }}</p>
          </div>
          <label class="flex items-center gap-2 text-sm">
            {{ t(k + 'perModel') }}
            <input v-model.number="repeats" type="number" min="1" :max="maxCalls" step="1" class="input w-20" />
          </label>
          <p v-if="selected.length && !validCount" class="text-sm text-amber-600">{{ t(k + 'limit', { n: maxCalls }) }}</p>
        </fieldset>
        <div v-if="runs.length" class="grid items-start gap-3 sm:grid-cols-2">
          <article v-for="(run, index) in runs" :key="run.key" class="min-w-0 rounded-lg border border-gray-200 p-3 dark:border-dark-500">
            <h4 class="mb-2 break-words text-sm font-semibold">{{ run.model }} · {{ t(k + 'sample', { n: run.attempt }) }}</h4>
            <AccountIntelligenceTest :ref="el => setPanel(index, el)" :account="account" :models="models" :loading="false" embedded />
          </article>
        </div>
      </section>
      <AccountStateDiagnostics v-if="tab === 'probe'" ref="probePanel" :account="account" :models="models" @running="stateRunning = $event" @ready="stateReady = $event" />
      <AccountNumericProbe v-if="tab === 'modeltrace'" :account="account" :models="models" :loading="loading" @running="fingerprintRunning = $event" />
    </div>
    <template #footer>
      <button type="button" class="btn btn-secondary" @click="emit('close')">{{ t('common.close') }}</button>
      <button v-if="tab === 'probe'" type="button" class="btn btn-primary" :disabled="!stateReady || busy" @click="probePanel?.start()"><Icon name="play" size="sm" />{{ t(k + 'startProbe') }}</button>
      <button v-if="tab === 'question' && questionRunning" type="button" class="btn btn-secondary" @click="cancel">{{ t('common.cancel') }}</button>
      <button v-if="tab === 'question' && !questionRunning" type="button" class="btn btn-primary" :disabled="loading || !validCount || !selected.length" @click="compare">
        <Icon name="play" size="sm" />{{ t(k + 'run', { n: selected.length * repeats }) }}
      </button>
    </template>
  </BaseDialog>
  <ScheduledTestsPanel v-if="scheduleOpen" :show="true" :account-id="account.id" kind="candy" :model-options="models.map(m => ({ value:m.id, label:m.display_name || m.id }))" @close="scheduleOpen = false" />
  <BaseDialog v-if="historyOpen" :show="true" width="extra-wide" :title="t(k + 'candyHistory')" @close="historyOpen=false">
    <p v-if="historyLoading || historyError || !history.length" role="status">{{ historyError || t(historyLoading ? 'common.loading' : k + 'noHistory') }}</p>
    <div v-else class="max-h-96 overflow-auto">
      <table class="w-full text-left text-sm">
        <thead><tr><th>{{ t(k + 'finished') }}</th><th>{{ t(k + 'model') }}</th><th>{{ t(k + 'source') }}</th><th>{{ t(k + 'verdict') }}</th><th>{{ t('admin.accounts.testModal.intelligence.raw') }}</th></tr></thead>
        <tbody><tr v-for="row in history" :key="row.id" class="border-t dark:border-dark-500">
          <td class="py-2">{{ new Date(row.finished_at).toLocaleString() }}</td><td>{{ row.model_id }}</td><td>{{ t(k + row.source + 'Source') }}</td>
          <td>{{ t(k + (row.status === 'success' ? 'passed' : row.error_message === 'answer_mismatch' ? 'missed' : 'failed')) }}</td>
          <td class="max-w-xs whitespace-pre-wrap break-words">{{ row.response_text || row.error_message || '—' }}</td>
        </tr></tbody>
      </table>
    </div>
  </BaseDialog>
</template>

<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, type ComponentPublicInstance } from 'vue'
import { useI18n } from 'vue-i18n'
import { getAvailableModels } from '@/api/admin/accounts'
import { listIntelligentHistory, intelligenceVerdict } from '@/api/admin/intelligentTests'
import { listByAccount, listResults, isCandyPlan } from '@/api/admin/scheduledTests'
import BaseDialog from '@/components/common/BaseDialog.vue'
import { Icon } from '@/components/icons'
import { isIntelligenceTextModel } from '@/utils/accountIntelligence'
import type { Account, ClaudeModel } from '@/types'
import AccountIntelligenceTest from './AccountIntelligenceTest.vue'
import AccountNumericProbe from './AccountNumericProbe.vue'
import AccountStateDiagnostics from './AccountStateDiagnostics.vue'
import ScheduledTestsPanel from './ScheduledTestsPanel.vue'

const props = defineProps<{ account: Account }>()
const emit = defineEmits<{ close: [] }>()
const { t } = useI18n()
const k = 'admin.accounts.testModal.suite.'
const tabs = ['question', 'probe', 'modeltrace'] as const
const tab = ref<typeof tabs[number]>('question')
const challenge = ref<'candy' | 'pelican'>('candy')
const models = ref<ClaudeModel[]>([])
const selected = ref<string[]>([])
const repeats = ref(1)
const maxCalls = 8
const validCount = computed(() => Number.isInteger(repeats.value) && repeats.value >= 1 && selected.value.length * repeats.value <= maxCalls && repeats.value <= maxCalls)
const runs = ref<Array<{ key: number; model: string; attempt: number }>>([])
const loading = ref(true)
const modelError = ref('')
const scheduleOpen = ref(false)
const historyOpen = ref(false)
const historyLoading = ref(false)
const historyError = ref('')
const history = ref<Array<{ id: string; model_id: string; source: 'manual' | 'scheduled'; status: string; response_text: string; error_message: string; finished_at: string }>>([])
let historyRequest: AbortController | null = null
async function showHistory() {
  historyOpen.value = true
  historyLoading.value = true
  historyError.value = ''
  try {
    historyRequest?.abort()
    const request = new AbortController()
    historyRequest = request
    const [manual, plans] = await Promise.all([
      listIntelligentHistory(props.account.id, 'candy', request.signal),
      listByAccount(props.account.id)
    ])
    const scheduled = await Promise.all(plans.filter(isCandyPlan).map(async plan =>
      (await listResults(plan.id, 20)).map(row => ({ ...row, id: `scheduled-${row.id}`,
        model_id: row.pelican_config?.model_id || plan.model_id, source: 'scheduled' as const,
        error_message: row.error_message.startsWith('answer_mismatch') ? 'answer_mismatch' : row.error_message }))
    ))
    if (live && historyRequest === request && !request.signal.aborted) history.value = [
      ...manual.map(row => ({ id: `manual-${row.id}`, model_id: row.model, source: 'manual' as const,
        status: intelligenceVerdict(row) === 'correct' ? 'success' : 'failed',
        response_text: row.result,
        error_message: intelligenceVerdict(row) === 'incorrect' ? 'answer_mismatch' : row.error_message,
        finished_at: row.finished_at || row.created_at })),
      ...scheduled.flat()
    ].sort((a, b) => Date.parse(b.finished_at) - Date.parse(a.finished_at)).slice(0, 100)
  } catch (e) {
    if(live) historyError.value=e instanceof Error ? e.message : t('common.unknownError')
  } finally {
    if(live) historyLoading.value=false
  }
}
const fingerprintRunning = ref(false)
const probePanel = ref<InstanceType<typeof AccountStateDiagnostics> | null>(null)
const stateRunning = ref(false)
const stateReady = ref(false)
const questionRunning = ref(false)
const busy = computed(() => fingerprintRunning.value || questionRunning.value || stateRunning.value)
const panels = new Map<number, InstanceType<typeof AccountIntelligenceTest>>()
let live = true
let serial = 0
let generation = 0

function setPanel(index: number, el: Element | ComponentPublicInstance | null) {
  if (el) panels.set(index, el as InstanceType<typeof AccountIntelligenceTest>)
  else panels.delete(index)
}

onMounted(async () => {
  try {
    const list = await getAvailableModels(props.account.id)
    if (!live) return
    models.value = list.filter(isIntelligenceTextModel)
    const defaultModel = models.value.find(model => model.id === 'gpt-6-astra') || models.value[0]
    if (defaultModel) selected.value = [defaultModel.id]
  } catch (error) {
    if (live) modelError.value = error instanceof Error ? error.message : t('common.unknownError')
  } finally {
    if (live) loading.value = false
  }
})

function cancel() {
  generation++
  panels.forEach(panel => panel.cancel())
  questionRunning.value = false
}

async function compare() {
  if (busy.value || !validCount.value || !selected.value.length || loading.value) return
  const current = ++generation
  questionRunning.value = true
  runs.value = selected.value.flatMap(model =>
    Array.from({ length: repeats.value }, (_, i) => ({ key: ++serial, model, attempt: i + 1 }))
  )
  await nextTick()
  if (generation !== current) return
  try {
    // The server reuses an active account/type job. Wait before enqueueing the
    // next sample, so repeats and different models are truly separate runs.
    for (const [i, run] of runs.value.entries()) {
      if (generation !== current) break
      await panels.get(i)?.runQuestion(challenge.value, run.model)
    }
  } finally {
    if (generation === current) questionRunning.value = false
  }
}

onBeforeUnmount(() => { live = false; historyRequest?.abort(); cancel() })
</script>
