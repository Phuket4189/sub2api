<template>
  <AppLayout>
    <div class="mx-auto max-w-7xl pb-24">
      <header class="mb-6 flex flex-wrap items-end justify-between gap-4">
        <div>
          <p class="text-xs font-semibold uppercase tracking-[0.16em] text-primary-600 dark:text-primary-400">{{ text('eyebrow') }}</p>
          <h1 class="mt-1 text-2xl font-semibold tracking-tight text-gray-950 dark:text-white">{{ text('title') }}</h1>
          <p class="mt-2 max-w-3xl text-sm text-gray-500 dark:text-dark-300">{{ text('description') }}</p>
        </div>
        <button type="button" class="btn btn-secondary" :disabled="busy" data-test="refresh" @click="requestRefresh">{{ loading ? text('loading') : text('refresh') }}</button>
      </header>

      <div v-if="loadError" role="alert" class="mb-5 rounded-lg border border-red-200 bg-red-50 px-4 py-3 text-sm text-red-800 dark:border-red-900 dark:bg-red-950/30 dark:text-red-200">
        {{ loadError }} <button type="button" class="ml-3 underline" @click="requestRefresh">{{ text('retry') }}</button>
      </div>
      <div v-if="saveMessage" role="status" class="mb-5 rounded-lg border border-emerald-200 bg-emerald-50 px-4 py-3 text-sm text-emerald-800 dark:border-emerald-900 dark:bg-emerald-950/30 dark:text-emerald-200">{{ saveMessage }}</div>
      <div v-if="statusError" role="alert" class="mb-3 text-sm text-amber-700">{{ statusError }}</div>
      <div v-if="saveError" role="alert" class="mb-5 rounded-lg border border-red-200 bg-red-50 px-4 py-3 text-sm text-red-800 dark:border-red-900 dark:bg-red-950/30 dark:text-red-200">{{ saveError }}</div>

      <fieldset v-if="draft" :disabled="busy || !!action" class="min-w-0">
        <section class="card mb-5 p-5" aria-labelledby="cyber-switches-title">
          <div class="mb-4 flex items-start justify-between gap-3"><div><h2 id="cyber-switches-title" class="text-base font-semibold text-gray-950 dark:text-white">{{ text('switchesTitle') }}</h2><p class="mt-1 text-sm text-gray-500 dark:text-dark-300">{{ text('switchesHint') }}</p></div><span class="rounded-full px-2.5 py-1 text-xs font-medium" :class="draft.audit_enabled ? 'bg-emerald-100 text-emerald-800 dark:bg-emerald-950/40 dark:text-emerald-200' : 'bg-gray-100 text-gray-600 dark:bg-dark-800 dark:text-dark-300'">{{ draft.audit_enabled ? text('enabled') : text('disabled') }}</span></div>
          <div class="grid gap-3 sm:grid-cols-2 lg:grid-cols-3">
            <label v-for="item in switchFields" :key="item.key" class="flex items-start gap-3 rounded-lg border border-gray-200 p-3 dark:border-dark-700"><input v-model="draft[item.key]" type="checkbox" class="mt-1" :data-test="item.key" /><span><span class="block text-sm font-medium text-gray-800 dark:text-dark-100">{{ text(item.label) }}</span><span class="mt-1 block text-xs text-gray-500 dark:text-dark-400">{{ text(item.hint) }}</span></span></label>
          </div>
        </section>

        <div class="grid gap-5 xl:grid-cols-2">
          <section class="card p-5" aria-labelledby="guardrail-title">
            <h2 id="guardrail-title" class="text-base font-semibold text-gray-950 dark:text-white">{{ text('guardrailTitle') }}</h2><p class="mt-1 text-sm text-gray-500 dark:text-dark-300">{{ text('guardrailHint') }}</p>
            <div class="mt-4 grid gap-4 sm:grid-cols-2">
              <Field :label="text('guardrailBase')"><input v-model.trim="draft.guardrail_base_url" class="input w-full" autocomplete="off" data-test="guardrail-base-url" /></Field>
              <Field :label="text('guardrailModel')"><input v-model.trim="draft.guardrail_model" class="input w-full" autocomplete="off" data-test="guardrail-model" /></Field>
              <Field :label="text('guardrailTimeout')"><input v-model.number="draft.guardrail_timeout_ms" type="number" min="200" max="30000" class="input w-full" /></Field>
              <Field :label="text('guardrailKey')"><input v-model="draft.guardrail_api_key" :disabled="draft.clear_guardrail_api_key" type="password" class="input w-full" autocomplete="new-password" :placeholder="config?.has_guardrail_api_key ? text('secretConfigured') : text('secretEmpty')" data-test="guardrail-key" /><label class="mt-2 flex items-center gap-2 text-xs text-gray-500"><input v-model="draft.clear_guardrail_api_key" data-test="clear-guardrail_api_key" :disabled="!!draft.guardrail_api_key" type="checkbox" />{{ text('clearSecret') }}</label></Field>
              <button type="button" class="btn btn-secondary sm:col-span-2" :disabled="probing || saving" data-test="probe-guardrail" @click="action = 'probe'">{{ probing ? text('probing') : text('probe') }}</button>
            </div>
            <div v-if="probeResult" class="mt-4 rounded-lg border px-3 py-3 text-sm" :class="probeResult.success ? 'border-emerald-200 bg-emerald-50 text-emerald-800 dark:border-emerald-900 dark:bg-emerald-950/30 dark:text-emerald-200' : 'border-red-200 bg-red-50 text-red-800 dark:border-red-900 dark:bg-red-950/30 dark:text-red-200'" data-test="probe-result"><strong>{{ probeResult.success ? text('probeReady') : text('probeFailed') }}</strong><span class="ml-2">{{ probeResult.base_url }} · {{ probeResult.model }} · {{ probeResult.latency_ms }} ms</span><span class="mt-1 block">/readyz: {{ probeResult.ready_status_code }} · /v1/models: {{ probeResult.models_status_code }}</span></div>
          </section>

          <section class="card p-5" aria-labelledby="retention-title">
            <h2 id="retention-title" class="text-base font-semibold text-gray-950 dark:text-white">{{ text('retentionTitle') }}</h2><p class="mt-1 text-sm text-gray-500 dark:text-dark-300">{{ text('retentionHint') }}</p>
            <div class="mt-4 grid gap-4 sm:grid-cols-2">
              <Field :label="text('retentionMode')"><select v-model="retentionMode" class="input w-full"><option value="infinite">{{ text('infinite') }}</option><option value="finite">{{ text('finite') }}</option></select></Field>
              <Field :label="text('retentionDays')"><input v-model.number="draft.normal_retention_days" type="number" min="1" max="3650" class="input w-full" :disabled="retentionMode === 'infinite'" /><span class="mt-1 block text-xs text-gray-500">{{ text('retentionDaysHint') }}</span></Field>
            </div>
            <p class="mt-4 rounded-lg bg-amber-50 px-3 py-2 text-xs text-amber-800 dark:bg-amber-950/30 dark:text-amber-200">{{ text('retentionWarning') }}</p>
          </section>
        </div>

        <section class="card mt-5 p-5" aria-labelledby="forward-title">
          <h2 id="forward-title" class="text-base font-semibold text-gray-950 dark:text-white">{{ text('forwardTitle') }}</h2><p class="mt-1 text-sm text-gray-500 dark:text-dark-300">{{ text('forwardHint') }}</p>
          <div class="mt-4 grid gap-4 sm:grid-cols-2 lg:grid-cols-3">
            <Field :label="text('targetUrl')"><input v-model.trim="draft.target_url" class="input w-full" autocomplete="off" /></Field>
            <Field :label="text('targetMode')"><select v-model="draft.target_mode" class="input w-full"><option value="raw_envelope">{{ text('rawEnvelope') }}</option><option value="guardrail_openai">{{ text('guardrailOpenai') }}</option></select></Field>
            <Field :label="text('targetModel')"><input v-model.trim="draft.target_model" class="input w-full" /></Field>
            <Field :label="text('authHeader')"><input v-model.trim="draft.auth_header_name" class="input w-full" autocomplete="off" /></Field>
            <Field :label="text('authToken')"><input v-model="draft.auth_token" :disabled="draft.clear_auth_token" type="password" class="input w-full" autocomplete="new-password" :placeholder="config?.has_auth_token ? text('secretConfigured') : text('secretEmpty')" /><label class="mt-2 flex items-center gap-2 text-xs text-gray-500"><input v-model="draft.clear_auth_token" data-test="clear-auth_token" :disabled="!!draft.auth_token" type="checkbox" />{{ text('clearSecret') }}</label></Field>
            <Field :label="text('scope')"><select v-model="draft.forward_scope" class="input w-full"><option value="all">{{ text('scopeAll') }}</option><option value="normal_only">{{ text('scopeNormal') }}</option><option value="non_compliant_only">{{ text('scopeNonCompliant') }}</option></select></Field>
            <Field :label="text('sampleRate')"><input v-model.number="draft.sample_rate" type="number" min="0" max="1" step="any" class="input w-full" /></Field>
            <Field :label="text('protocols')"><input v-model="protocolsText" data-test="protocols" class="input w-full" /></Field>
            <Field :label="text('mirrorTimeout')"><input v-model.number="draft.timeout_ms" type="number" min="200" max="30000" class="input w-full" /></Field>
            <Field :label="text('maxConcurrency')"><input v-model.number="draft.max_concurrency" type="number" min="1" max="64" class="input w-full" /></Field>
            <Field :label="text('maxBody')"><input v-model.number="draft.max_body_bytes" type="number" min="1024" max="2097152" class="input w-full" /></Field>
            <Field :label="text('storageDir')"><input v-model.trim="draft.local_storage_dir" class="input w-full" autocomplete="off" /></Field>
            <Field :label="text('extraHeaders')" class="sm:col-span-2 lg:col-span-3"><textarea v-model="extraHeadersText" data-test="headers" class="input min-h-24 w-full font-mono text-xs" spellcheck="false" /></Field>
          </div>
          <p v-if="extraHeadersError" role="alert" class="mt-2 text-sm text-red-600 dark:text-red-300">{{ extraHeadersError }}</p>
        </section>

        <section v-if="status" class="card mt-5 p-5" aria-labelledby="status-title">
          <div class="flex flex-wrap items-center justify-between gap-3"><div><h2 id="status-title" class="text-base font-semibold text-gray-950 dark:text-white">{{ text('statusTitle') }}</h2><p class="mt-1 text-sm text-gray-500 dark:text-dark-300">{{ text('statusHint') }}</p></div><span class="text-xs text-gray-500 dark:text-dark-400">{{ status.effective_storage_dir }}</span></div>
          <div class="mt-4 grid grid-cols-2 gap-3 sm:grid-cols-4"><Stat :label="text('observed')" :value="status.total_observed" /><Stat :label="text('nonCompliantSaved')" :value="status.non_compliant_saved" /><Stat :label="text('normalSaved')" :value="status.normal_saved" /><Stat :label="text('forwarded')" :value="status.forward_sent" /><Stat :label="text('forwardSucceeded')" :value="status.forward_succeeded" /><Stat :label="text('forwardFailed')" :value="status.forward_failed" /><Stat :label="text('queueDrops')" :value="status.dropped_queue_full" /><Stat :label="text('disk')" :value="formatBytes(status.total_disk_bytes)" /></div>
          <p v-if="status.disk_summary_incomplete" class="mt-3 text-xs text-amber-700 dark:text-amber-300">{{ text('diskIncomplete') }}</p>
        </section>
      </fieldset>

      <div v-if="draft" class="fixed inset-x-0 bottom-0 z-30 border-t border-gray-200 bg-white/95 px-4 py-3 shadow-[0_-12px_35px_rgba(15,23,42,0.08)] backdrop-blur dark:border-dark-700/80 dark:bg-dark-900/95 lg:left-64">
        <div class="mx-auto flex max-w-7xl flex-wrap items-center justify-between gap-3"><span class="text-sm" :class="dirty ? 'text-amber-700 dark:text-amber-300' : 'text-gray-500 dark:text-dark-400'">{{ dirty ? text('dirty') : text('synced') }}</span><div class="flex gap-3"><button type="button" class="btn btn-secondary" :disabled="!dirty || busy || !!action" @click="resetDraft">{{ text('reset') }}</button><button type="button" class="btn btn-primary" :disabled="!dirty || busy || !!action" data-test="save-config" @click="requestSave">{{ saving ? text('saving') : text('save') }}</button></div></div>
      </div>

      <ConfirmDialog :show="!!action" :title="text(action === 'refresh' ? 'discardTitle' : action === 'probe' ? 'probeTitle' : 'confirmTitle')"
        :message="text(action === 'refresh' ? 'discardHint' : action === 'probe' ? 'probeHint' : 'confirmMessage')"
        :confirm-text="text(action === 'refresh' ? 'refresh' : action === 'probe' ? 'probe' : 'confirmSave')" :cancel-text="text('cancel')"
        @confirm="confirmAction" @cancel="action = null" />
    </div>
  </AppLayout>
</template>

<script setup lang="ts">
import { computed, defineComponent, h, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import AppLayout from '@/components/layout/AppLayout.vue'
import ConfirmDialog from '@/components/common/ConfirmDialog.vue'
import type { messages } from '@/features/cyber-audit/messages'
import cyberAuditAPI, { type CyberAuditConfig, type CyberAuditStatus, type CyberProbeResult } from '@/api/admin/cyberAudit'
import { cloneCyberConfig, cyberConfigPatch, parseExtraHeaders, type DraftCyberConfig, type EditableCyberConfig, validateNumbers } from '@/features/cyber-audit/model'

const { t: translate } = useI18n({ useScope: 'global' })
const text = (key: keyof typeof messages.en) => translate(`cyberControls.${key}`)
const config = ref<CyberAuditConfig | null>(null)
const server = ref<EditableCyberConfig | null>(null)
const draft = ref<DraftCyberConfig | null>(null)
const status = ref<CyberAuditStatus | null>(null)
const probeResult = ref<CyberProbeResult | null>(null)
const loadError = ref(''); const saveError = ref(''); const saveMessage = ref('')
const saving = ref(false), probing = ref(false), loading = ref(false)
const busy = computed(() => saving.value || probing.value || loading.value)
const action = ref<'save' | 'refresh' | 'probe' | null>(null)
const protocolsText = ref(''), statusError = ref('')
const extraHeadersText = ref('{}'); const extraHeadersError = ref('')
const switchFields = [{ key: 'audit_enabled', label: 'audit', hint: 'auditHint' }, { key: 'guardrail_model_enabled', label: 'model', hint: 'modelHint' }, { key: 'block_enabled', label: 'block', hint: 'blockHint' }, { key: 'guardrail_fail_closed', label: 'failClosed', hint: 'failClosedHint' }, { key: 'retention_enabled', label: 'retention', hint: 'retentionSwitchHint' }, { key: 'retain_normal_enabled', label: 'normalRetention', hint: 'normalRetentionHint' }, { key: 'forward_enabled', label: 'forwarding', hint: 'forwardingHint' }] as const
const parsedDraft = computed(() => {
  if (!draft.value) return null
  try {
    return { ...draft.value, extra_headers: parseExtraHeaders(extraHeadersText.value),
      protocols: protocolsText.value.split(',').map(s => s.trim()).filter(Boolean) }
  } catch { return null }
})
const dirty = computed(() => !!server.value && !!draft.value &&
  (!parsedDraft.value || Object.keys(cyberConfigPatch(server.value, parsedDraft.value)).length > 0))
const retentionMode = computed({ get: () => draft.value?.normal_retention_infinite ? 'infinite' : 'finite', set: (value: string) => { if (!draft.value) return; draft.value.normal_retention_infinite = value === 'infinite'; if (value === 'infinite') draft.value.normal_retention_days = null; else if (!draft.value.normal_retention_days) draft.value.normal_retention_days = 1 } })
const Field = defineComponent({ props: { label: { type: String, required: true } }, setup(props, { slots, attrs }) { return () => h('label', { ...attrs, class: ['block', attrs.class] }, [h('span', { class: 'block text-sm font-medium text-gray-700 dark:text-dark-200' }, props.label), h('div', { class: 'mt-1.5' }, slots.default?.())]) } })
const Stat = defineComponent({ props: { label: { type: String, required: true }, value: { type: [String, Number], required: true } }, setup(props) { return () => h('div', { class: 'rounded-lg bg-gray-50 px-3 py-2 dark:bg-dark-800' }, [h('div', { class: 'text-lg font-semibold text-gray-950 dark:text-white' }, String(props.value)), h('div', { class: 'text-xs text-gray-500 dark:text-dark-400' }, props.label)]) } })

function resetDraft() {
  if (!config.value) return
  const editable = cloneCyberConfig(config.value)
  draft.value = { ...editable, auth_token: '', guardrail_api_key: '', clear_auth_token: false, clear_guardrail_api_key: false }
  extraHeadersText.value = JSON.stringify(editable.extra_headers, null, 2)
  protocolsText.value = editable.protocols.join(', ')
  extraHeadersError.value = saveError.value = saveMessage.value = ''
}
function applyConfig(value: CyberAuditConfig) {
  config.value = value
  server.value = cloneCyberConfig(value)
  resetDraft()
  probeResult.value = null
}
async function refreshStatus() {
  statusError.value = ''
  try { status.value = await cyberAuditAPI.getStatus() }
  catch { statusError.value = text('statusFailed') }
}
async function reload() {
  if (busy.value) return
  loading.value = true
  loadError.value = ''
  try { applyConfig(await cyberAuditAPI.getConfig()); await refreshStatus() }
  catch { loadError.value = text('loadFailed') }
  finally { loading.value = false }
}
function requestRefresh() {
  if (dirty.value) action.value = 'refresh'
  else void reload()
}
function validURL(value: string, sidecar = false) {
  try {
    const url = new URL(value)
    return ['http:', 'https:'].includes(url.protocol) && !url.username && !url.password && !value.includes('#') && (!sidecar || !value.includes('?'))
  } catch { return false }
}
function requestSave() {
  const d = parsedDraft.value
  saveError.value = saveMessage.value = extraHeadersError.value = ''
  if (!d) { extraHeadersError.value = text('invalidHeaders'); return }
  const invalid = validateNumbers(d)
  if (invalid) { saveError.value = text('invalidNumber') + text(invalid); return }
  if (!validURL(d.guardrail_base_url, true) || ((d.forward_enabled || d.target_url) && !validURL(d.target_url))) {
    saveError.value = text('invalidTarget'); return
  }
  if (!d.guardrail_model.trim() || (d.target_mode === 'guardrail_openai' && !d.target_model.trim())) {
    saveError.value = text('missingModel'); return
  }
  if (dirty.value && !busy.value) action.value = 'save'
}
async function confirmAction() {
  const command = action.value
  action.value = null
  if (busy.value) return
  if (command === 'refresh') return reload()
  if (command === 'probe') {
    probing.value = true
    probeResult.value = null
    saveError.value = ''
    try { probeResult.value = await cyberAuditAPI.probeGuardrail() }
    catch { saveError.value = text('probeFailed') }
    finally { probing.value = false }
    return
  }
  if (command !== 'save' || !server.value || !parsedDraft.value) return
  saving.value = true
  try {
    applyConfig(await cyberAuditAPI.updateConfig(cyberConfigPatch(server.value, parsedDraft.value)))
    saveMessage.value = text('saveSuccess')
    await refreshStatus()
  } catch { saveError.value = text('saveFailed') }
  finally { saving.value = false }
}
function formatBytes(value: number) { if (value < 1024) return `${value} B`; if (value < 1048576) return `${(value / 1024).toFixed(1)} KiB`; return `${(value / 1048576).toFixed(1)} MiB` }
onMounted(reload)
</script>
