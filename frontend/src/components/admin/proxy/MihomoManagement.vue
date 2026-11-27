<template>
  <section class="min-w-0 space-y-4">
    <div class="flex flex-wrap items-center justify-between gap-3">
      <h2 class="text-lg font-semibold">{{ label(section) }}</h2>
      <div class="flex flex-wrap items-center gap-2">
        <input v-if="section !== 'kernel'" v-model="search" type="search" class="input w-52" :placeholder="t('common.search')" />
        <button type="button" class="btn btn-secondary btn-sm" :disabled="loading || pending" :title="t('common.refresh')" @click="load">
          <Icon name="refresh" size="sm" :class="{ 'animate-spin': loading }" />
        </button>
        <button v-if="section === 'subscriptions' || section === 'dynamic'" type="button" class="btn btn-primary btn-sm" :disabled="locked" @click="openSource()">
          <Icon name="plus" size="sm" class="mr-1" />{{ label(section === 'subscriptions' ? 'addSubscription' : 'addDynamic') }}
        </button>
      </div>
    </div>
    <p v-if="error" role="alert" class="text-sm text-red-600 dark:text-red-400">{{ error }}</p>
    <p v-if="status?.busy" role="status" class="text-sm text-gray-500">{{ label('applying') }}</p>
    <p v-if="!status && loading" role="status" class="text-sm text-gray-500">{{ t('common.loading') }}</p>

    <template v-if="status">
      <div v-if="section === 'subscriptions'" class="overflow-x-auto">
        <table class="w-full text-left text-sm">
          <thead><tr><th>{{ label('name') }}</th><th>{{ label('source') }}</th><th>{{ label('state') }}</th><th>{{ label('nodeCount') }}</th><th>{{ label('actions') }}</th></tr></thead>
          <tbody>
            <tr v-for="item in subscriptions" :key="item.id">
              <td>{{ item.name || item.label || item.id }}</td><td>{{ item.display_url }}</td>
              <td>{{ label(item.disabled ? 'disabled' : 'enabled') }}</td><td>{{ item.node_count }}</td>
              <td><div class="flex flex-wrap gap-2">
                <button :disabled="locked || item.disabled" @click="execute({ action: 'subscription_refresh/' + item.id })">{{ label('update') }}</button>
                <button :disabled="locked" @click="openSource(item)">{{ t('common.edit') }}</button>
                <button :disabled="locked" @click="execute({ action: (item.disabled ? 'subscription_enable/' : 'subscription_disable/') + item.id })">{{ label(item.disabled ? 'enable' : 'disable') }}</button>
                <button :disabled="locked" class="text-red-600" @click="confirmChange('subscription_delete/' + item.id, item.name || item.label)">{{ t('common.delete') }}</button>
              </div></td>
            </tr>
            <tr v-if="!subscriptions.length"><td colspan="5">{{ label(search ? 'noMatch' : 'noSubscriptions') }}</td></tr>
          </tbody>
        </table>
      </div>
      <div v-else-if="section === 'dynamic'" class="overflow-x-auto">
        <table class="w-full text-left text-sm">
          <thead><tr><th>{{ label('name') }}</th><th>{{ label('actions') }}</th></tr></thead>
          <tbody>
            <tr v-for="item in dynamicItems" :key="item.id">
              <td>{{ item.name || item.id }}</td>
              <td><button class="text-red-600" :disabled="locked" @click="confirmChange('dynamic_delete/' + item.id, item.name)">{{ t('common.delete') }}</button></td>
            </tr>
            <tr v-if="!dynamicItems.length"><td colspan="2">{{ label(search ? 'noMatch' : 'noDynamic') }}</td></tr>
          </tbody>
        </table>
      </div>
      <div v-else-if="section === 'nodes'" class="overflow-x-auto">
        <table class="w-full text-left text-sm">
          <thead><tr><th>{{ label('name') }}</th><th>{{ label('source') }}</th><th>{{ label('state') }}</th><th>{{ label('latency') }}</th><th>{{ label('actions') }}</th></tr></thead>
          <tbody>
            <tr v-for="node in nodes" :key="node.name">
              <td>{{ node.display_name || node.name }}</td><td>{{ nodeSource(node) }}</td>
              <td>{{ node.name === status.selected ? label('selected') : label(nodeDisabled(node) ? 'disabled' : 'enabled') }}</td>
              <td>{{ nodeResults[node.name] || '—' }}</td>
              <td><div class="flex flex-wrap gap-2">
                <button :disabled="locked || !status.running || nodeDisabled(node)" @click="testNode(node.name)">{{ label('test') }}</button>
                <button :disabled="locked || !status.running || nodeDisabled(node) || status.selected === node.name" @click="execute({ action: 'select/' + node.name })">{{ label('use') }}</button>
                <button :disabled="locked" @click="execute({ action: (nodeDisabled(node) ? 'recover/' : 'disable/') + node.name })">{{ label(nodeDisabled(node) ? 'enable' : 'disable') }}</button>
              </div></td>
            </tr>
            <tr v-if="!nodes.length"><td colspan="5">{{ label(search ? 'noMatch' : 'noNodes') }}</td></tr>
          </tbody>
        </table>
      </div>
      <div v-else class="max-w-3xl space-y-6">
        <div class="flex flex-wrap items-center gap-3">
          <span class="text-sm">{{ label('kernelState') }}</span>
          <strong class="text-sm">{{ label(!status.installed ? 'notInstalled' : status.running ? 'running' : 'stopped') }}</strong>
          <code v-if="status.running && status.endpoint" class="text-xs">{{ status.endpoint }}</code>
          <button class="btn btn-secondary btn-sm" :disabled="locked || !status.installed" @click="status.running ? confirmChange('stop', '') : execute({ action: 'start' })">{{ label(status.running ? 'stop' : 'start') }}</button>
        </div>
        <form class="space-y-3" @submit.prevent="saveRules">
          <label for="mihomo-rules" class="input-label">{{ label('routingRules') }}</label>
          <textarea id="mihomo-rules" v-model="rulesText" class="input min-h-36 w-full font-mono text-sm" rows="6" :placeholder="label('rulesExample')" :disabled="locked" @input="rulesDirty = true" />
          <p class="input-hint">{{ label('ruleSyntax') }}</p>
          <button type="submit" class="btn btn-primary btn-sm" :disabled="locked || !rulesDirty">{{ label('saveRules') }}</button>
        </form>
      </div>
    </template>

    <BaseDialog :show="sourceOpen" :title="label(section === 'dynamic' ? 'addDynamic' : editing ? 'editSubscription' : 'addSubscription')" width="normal" @close="closeSource">
      <form id="mihomo-source-form" class="space-y-3" @submit.prevent="saveSource">
        <label v-if="section === 'subscriptions'" class="block">
          <span class="input-label">{{ label('subscriptionName') }}</span>
          <input v-model.trim="sourceName" class="input w-full" :disabled="pending" />
        </label>
        <label class="block">
          <span class="input-label">{{ label(section === 'dynamic' ? 'dynamicUrls' : editing ? 'replacementUrl' : 'subscriptionUrls') }}</span>
          <textarea v-model="sourceText" class="input w-full font-mono text-sm" rows="5" autocomplete="off" spellcheck="false" :disabled="pending" />
        </label>
        <p v-if="error" class="text-sm text-red-600" role="alert">{{ error }}</p>
      </form>
      <template #footer>
        <button class="btn btn-secondary" :disabled="pending" @click="closeSource">{{ t('common.cancel') }}</button>
        <button class="btn btn-primary" type="submit" form="mihomo-source-form" :disabled="locked || !validSource">{{ t('common.save') }}</button>
      </template>
    </BaseDialog>
    <ConfirmDialog :show="!!confirmation" :title="label(confirmation?.action === 'stop' ? 'stop' : 'removeSource')" :message="confirmation?.message || ''"
      :confirm-text="t('common.confirm')" :cancel-text="t('common.cancel')" @cancel="confirmation = null" @confirm="applyConfirmed" />
  </section>
</template>

<script setup lang="ts">
import { computed, onMounted, onBeforeUnmount, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import Icon from '@/components/icons/Icon.vue'
import BaseDialog from '@/components/common/BaseDialog.vue'
import ConfirmDialog from '@/components/common/ConfirmDialog.vue'
import { getMihomoStatus, manageMihomo, testMihomoNode, type MihomoCommand, type MihomoNode, type MihomoStatus, type MihomoTab, type ProxySubscription } from '@/api/admin/mihomo'

const props = defineProps<{ section: MihomoTab }>()
const { t } = useI18n()
const label = (key: string) => t('admin.proxies.management.' + key)
const status = ref<MihomoStatus | null>(null)
const error = ref('')
const search = ref('')
const loading = ref(false)
const pending = ref(false)
const locked = computed(() => !status.value || loading.value || pending.value || status.value.busy)
const sourceOpen = ref(false)
const sourceName = ref('')
const sourceText = ref('')
const editing = ref<ProxySubscription | null>(null)
const confirmation = ref<{ action: string; message: string } | null>(null)
const nodeResults = ref<Record<string, string>>({})
const rulesText = ref('')
const rulesDirty = ref(false)
let refreshTimer: ReturnType<typeof setTimeout> | undefined
let controller: AbortController | null = null
let unmounted = false

const matches = (text: string) => text.toLowerCase().includes(search.value.trim().toLowerCase())
const subscriptions = computed(() => (status.value?.subscription_items ?? []).filter(item => matches(item.name || item.label || item.id)))
const dynamicItems = computed(() => (status.value?.dynamic_items ?? []).filter(item => matches(item.name || item.id)))
const nodes = computed(() => (status.value?.node_states ?? []).filter(node => matches([node.display_name, node.name, nodeSource(node)].join(' '))))
const lines = (value: string) => value.split('\n').map(line => line.trim()).filter(Boolean)
const validSource = computed(() => editing.value
  ? lines(sourceText.value).length <= 1 && (!!sourceText.value.trim() || !!sourceName.value)
  : !!sourceText.value.trim())

function nodeSource(node: MihomoNode) {
  if (node.dynamic) return label('dynamic')
  return (node.subscription_ids ?? []).map(id => {
    const source = status.value?.subscription_items?.find(item => item.id === id)
    return source?.name || source?.label || id
  }).join(', ') || '—'
}
const nodeDisabled = (node: MihomoNode) => ['disabled', 'excluded', 'stopped'].includes(node.state)

function apiError(cause: unknown) {
  if (cause && typeof cause === 'object' && 'message' in cause && typeof cause.message === 'string') return cause.message
  return label('requestFailed')
}
function setStatus(result: MihomoStatus) {
  if (unmounted) return
  status.value = result
  if (!rulesDirty.value) rulesText.value = (result.rules ?? []).join('\n')
  if (result.error) error.value = result.error
  clearTimeout(refreshTimer)
  if (result.busy) refreshTimer = setTimeout(load, 1500)
}
async function load() {
  if (pending.value || loading.value) return
  const request = new AbortController()
  controller = request
  loading.value = true
  error.value = ''
  try {
    setStatus(await getMihomoStatus(request.signal))
  } catch (cause) {
    if (!request.signal.aborted) error.value = apiError(cause)
  } finally {
    loading.value = false
  }
}
async function execute(command: MihomoCommand) {
  if (locked.value) return false
  pending.value = true
  error.value = ''
  try {
    const result = await manageMihomo(command)
    setStatus(result)
    return !result.error
  } catch (cause) {
    error.value = apiError(cause)
    return false
  } finally {
    pending.value = false
  }
}
async function testNode(name: string) {
  if (locked.value) return
  pending.value = true
  error.value = ''
  try {
    const result = await testMihomoNode(name)
    nodeResults.value[name] = result.success && result.latency_ms != null ? result.latency_ms + ' ms' : result.message || label('testFailed')
  } catch (cause) {
    nodeResults.value[name] = label('testFailed')
    error.value = apiError(cause)
  } finally {
    pending.value = false
  }
}
function openSource(item?: ProxySubscription) {
  error.value = ''
  editing.value = item || null
  sourceName.value = item?.name || ''
  sourceText.value = ''
  sourceOpen.value = true
}
function closeSource() {
  if (pending.value) return
  sourceOpen.value = false
  editing.value = null
  sourceName.value = ''
  sourceText.value = ''
}
async function saveSource() {
  if (!validSource.value) return
  const entries = lines(sourceText.value)
  const item = editing.value
  let command: MihomoCommand = { action: 'subscription_add', name: sourceName.value, subscriptions: entries }
  if (props.section === 'dynamic') command = { action: 'dynamic_add', dynamic_proxies: entries }
  else if (item) command.action = (entries.length ? 'subscription_update/' : 'subscription_rename/') + item.id
  if (await execute(command)) closeSource()
}
async function saveRules() {
  if (await execute({ action: 'rules', rules: lines(rulesText.value) })) {
    rulesDirty.value = false
    rulesText.value = (status.value?.rules ?? []).join('\n')
  }
}
function confirmChange(action: string, name: string) {
  confirmation.value = { action, message: action === 'stop' ? label('confirmStop') : t('admin.proxies.management.confirmRemove', { name }) }
}
async function applyConfirmed() {
  if (!confirmation.value) return
  const action = confirmation.value.action
  confirmation.value = null
  await execute({ action })
}
watch(() => props.section, () => {
  search.value = ''
  confirmation.value = null
  if (!pending.value) closeSource()
})
onMounted(load)
onBeforeUnmount(() => {
  unmounted = true
  controller?.abort()
  clearTimeout(refreshTimer)
})
</script>

<style scoped>
th, td { @apply border-b border-gray-200 px-3 py-3 dark:border-dark-600; }
th { @apply whitespace-nowrap font-medium text-gray-500 dark:text-gray-400; }
td button { @apply whitespace-nowrap text-primary-600 hover:underline disabled:cursor-not-allowed disabled:opacity-50 dark:text-primary-400; }
</style>
