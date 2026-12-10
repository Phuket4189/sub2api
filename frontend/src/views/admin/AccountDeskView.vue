<template>
  <AppLayout :inert="ledger?.deleteOpen || auditOpen || intakeOpen || rosterOpen || (authorizing && !standaloneIntakeAvailable) || !!publishing || stepUp.controller.visible.value || undefined">
    <DefineActions v-slot="{ row }">
      <div class="flex flex-wrap gap-2" role="group" :aria-label="`${row.name}: ${m.actions}`">
        <template v-if="!row.published_account_id && row.status !== 'published'">
          <button v-if="needsConsent(row) || row.status === 'expired'" type="button" class="btn btn-secondary btn-sm" :disabled="locked" @click="openAuth(row)">
            <Icon name="key" size="xs" />{{ m.reauthorize }}
          </button>
          <template v-if="!needsConsent(row)">
            <button type="button" class="btn btn-secondary btn-sm" :disabled="locked || !canCheck(row)" @click="operate(row, 'check')"><Icon name="eye" size="xs" />{{ m.check }}</button>
            <button type="button" class="btn btn-secondary btn-sm" :disabled="locked || row.status !== 'expired'" @click="operate(row, 'refresh')"><Icon name="refresh" size="xs" />{{ m.refresh }}</button>
            <button type="button" class="btn btn-secondary btn-sm" :disabled="locked || !canPublish(row)" @click="openPublish(row)"><Icon name="upload" size="xs" />{{ m.publish }}</button>
          </template>
        </template>
        <RouterLink v-else to="/admin/accounts" class="btn btn-secondary btn-sm">{{ m.manage }}<Icon name="arrowRight" size="xs" /></RouterLink>
      </div>
    </DefineActions>
    <div class="space-y-5">
      <header class="flex flex-wrap items-center justify-between gap-4 border-b border-gray-200 pb-5 dark:border-dark-700">
        <div>
          <h2 class="text-lg font-semibold text-gray-900 dark:text-white">{{ m.title }}</h2>
          <p class="mt-1 text-sm text-gray-500 dark:text-gray-400">{{ standaloneIntakeAvailable ? m.ledgerIntro : m.intro }}</p>
        </div>
        <div class="flex flex-wrap items-center gap-2">
          <button v-if="standaloneIntakeAvailable" ref="auditButton" type="button" class="btn btn-secondary" aria-haspopup="dialog" :disabled="interacting" @click="auditOpen = true">
            <Icon name="clock" size="sm" />{{ auditTitle }}
          </button>
          <RouterLink to="/admin/account-desk/settings" class="btn btn-secondary">
            <Icon name="cog" size="sm" />{{ m.settings }}
          </RouterLink>
          <button v-if="standaloneIntakeAvailable" ref="intakeButton" type="button" class="btn btn-secondary" :disabled="interacting" @click="intakeOpen = true">
            <Icon name="upload" size="sm" />{{ intakeMessages[locale === 'zh' ? 'zh' : 'en'].title }}
          </button>
          <button ref="rosterButton" type="button" class="btn btn-secondary" :disabled="locked" @click="rosterOpen = true">
            <Icon name="users" size="sm" />{{ m.fromRoster }}
          </button>
          <button ref="authorizeButton" type="button" class="btn btn-primary" :disabled="locked" @click="openAuth(null)">
            <Icon name="userPlus" size="sm" />{{ m.authorize }}
          </button>
          <button type="button" class="btn btn-secondary" :title="m.reload" :aria-label="m.reload" :disabled="locked" @click="reload">
            <Icon name="refresh" size="sm" />
          </button>
        </div>
      </header>
      <p v-if="busy && !publishing" role="status" class="text-sm text-gray-500 dark:text-gray-400">{{ m.pending }}</p>
      <p v-if="notice" role="status" class="text-sm text-gray-700 dark:text-gray-300">{{ m[notice] }}</p>
      <p v-if="error" role="alert" class="text-sm text-red-600 dark:text-red-400">{{ m[error] }}</p>
      <AuthorizeDialog v-if="standaloneIntakeAvailable && authorizing" inline :row="authRow"
        :initial-name="initialName" :expected-email="expectedEmail" :run="stepUp.run" @close="closeAuth" @saved="saved" />
      <IntakeRecords v-if="standaloneIntakeAvailable" ref="ledger" :results="loading || listFailed ? [] : rows" :locked="locked" @select="selectIntake">
        <template #status="{ row }"><span class="badge whitespace-nowrap" :class="status(row)[1]">{{ m[status(row)[0]] }}</span></template>
        <template #actions="{ row }"><RowActions :row="row" /></template>
      </IntakeRecords>
      <section v-if="!standaloneIntakeAvailable || loading || listFailed || otherResults.length" :aria-labelledby="standaloneIntakeAvailable ? 'desk-results-title' : undefined">
      <h3 v-if="standaloneIntakeAvailable" id="desk-results-title" class="mb-3 font-semibold text-gray-900 dark:text-white">{{ m.results }}</h3>
      <div v-if="loading" role="status" class="py-10 text-center text-sm text-gray-500">{{ m.loading }}</div>
      <p v-else-if="listFailed" role="alert" class="mb-2 text-sm text-red-600 dark:text-red-400">{{ m.loadError }}</p>
      <div v-else-if="!rows.length && !error" class="flex min-h-48 flex-col items-center justify-center rounded-lg border border-dashed border-gray-300 p-6 text-center dark:border-dark-600">
        <Icon name="inbox" size="xl" class="text-gray-400" />
        <h3 class="mt-3 font-medium text-gray-900 dark:text-white">{{ m.empty }}</h3>
        <p class="mt-1 text-sm text-gray-500 dark:text-gray-400">{{ m.emptyHint }}</p>
      </div>
      <div v-if="otherResults.length" class="overflow-x-auto">
        <p class="mb-2 text-xs text-gray-500 dark:text-gray-400">{{ m.needsCheck }}</p>
        <table class="table">
          <caption class="sr-only">{{ m.title }}</caption>
          <thead><tr>
            <th v-for="heading in [m.name, m.status, m.publication, m.checked, m.actions]" :key="heading" scope="col">{{ heading }}</th>
          </tr></thead>
          <tbody>
            <tr v-for="row in otherResults" :key="row.id">
              <td class="max-w-xs break-words font-medium text-gray-900 dark:text-white">{{ row.name }}
                <span v-if="standaloneIntakeAvailable" class="block text-xs font-normal text-gray-500">{{ m.resultID }} #{{ row.id }}</span></td>
              <td><span class="badge whitespace-nowrap" :class="status(row)[1]">{{ m[status(row)[0]] }}</span></td>
              <td><span class="whitespace-nowrap">{{ row.published_account_id ? `${m.published} #${row.published_account_id}` : m.unpublished }}</span></td>
              <td class="text-sm tabular-nums">{{ dateLabel(row.checked_at) }}</td>
              <td><RowActions :row="row" /></td>
            </tr>
          </tbody>
        </table>
      </div>
      </section>
    </div>
    <BaseDialog v-if="standaloneIntakeAvailable && auditOpen" :show="true" :title="auditTitle" width="extra-wide" @close="closeAudit">
      <AuditFeed :account-label="id => ledger?.accountLabel(id)" />
    </BaseDialog>
    <IntakeDialog v-if="standaloneIntakeAvailable && intakeOpen" @close="closeIntake" @saved="ledger?.load(1)" />
    <SourceRosterDialog v-if="rosterOpen" @close="closeRoster" @select="selectName" />
    <AuthorizeDialog v-if="!standaloneIntakeAvailable && authorizing" :row="authRow" :initial-name="initialName" :expected-email="expectedEmail" :run="stepUp.run" @close="closeAuth" @saved="saved" />
    <BaseDialog :show="!!publishing" :title="m.publishTitle" width="narrow" :show-close-button="!busy"
      :close-on-escape="!busy" @close="cancelPublish">
      <p class="break-words text-sm text-gray-900 dark:text-white">{{ m.publishBody }} <strong>{{ publishing?.name }}</strong></p>
      <p class="mt-2 text-sm text-gray-500 dark:text-gray-400">{{ m.cancelHint }}</p>
      <template #footer>
        <button type="button" class="btn btn-secondary" :disabled="busy" @click="cancelPublish">{{ m.cancel }}</button>
        <button type="button" class="btn btn-primary" :disabled="busy" @click="confirmPublish">{{ busy ? m.pending : m.confirm }}</button>
      </template>
    </BaseDialog>
    <Teleport to="body">
      <TotpStepUpDialog :controller="stepUp.controller" />
    </Teleport>
  </AppLayout>
</template>

<script setup lang="ts">
import { computed, nextTick, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { RouterLink } from 'vue-router'
import { createReusableTemplate } from '@vueuse/core'
import TotpStepUpDialog from '@/components/auth/TotpStepUpDialog.vue'
import AppLayout from '@/components/layout/AppLayout.vue'
import BaseDialog from '@/components/common/BaseDialog.vue'
import Icon from '@/components/icons/Icon.vue'
import AuthorizeDialog from '@/features/account-desk/AuthorizeDialog.vue'
import IntakeDialog from '@/features/desk-intake/IntakeDialog.vue'
import IntakeRecords from '@/features/account-desk/IntakeRecords.vue'
import AuditFeed from '@/features/account-desk/AuditFeed.vue'
import { intakeApi, type IntakeSummary } from '@/features/desk-intake/api'
import { intakeMessages } from '@/features/desk-intake/messages'
import { isEmailAccount } from '@/features/desk-intake/parse'
import SourceRosterDialog from '@/features/account-desk/SourceRosterDialog.vue'
import { messages, type DeskMessage } from '@/features/account-desk/messages'
import { accountDesk, type DeskRow } from '@/api/admin/accountDesk'
import { useDeskStepUp, sensitiveError } from '@/features/account-desk/sensitive'

const props = defineProps<{ standaloneIntakeAvailable?: boolean }>()
const [DefineActions, RowActions] = createReusableTemplate<{ row: DeskRow }>({ inheritAttrs: false })
const stepUp = useDeskStepUp()
const { locale } = useI18n()
const m = computed(() => messages[locale.value === 'zh' ? 'zh' : 'en'])
const rows = ref<DeskRow[]>([])
const loading = ref(false)
const listFailed = ref(false)
const ledger = ref<InstanceType<typeof IntakeRecords> | null>(null)
const otherResults = computed(() => {
  const shown = ledger.value?.shownResultIds
  return shown?.size ? rows.value.filter(row => !shown.has(row.id)) : rows.value
})
const selectedIntakeId = ref<number>()
const busy = ref(false)
const authorizing = ref(false)
const rosterOpen = ref(false)
const intakeOpen = ref(false)
const auditOpen = ref(false), auditButton = ref<HTMLButtonElement | null>(null)
const auditTitle = computed(() => locale.value === 'zh' ? '操作日志' : 'Operation log')
const intakeButton = ref<HTMLButtonElement | null>(null)
const expectedEmail = ref<string>()
const rosterButton = ref<HTMLButtonElement | null>(null)
const initialName = ref('')
const authorizeButton = ref<HTMLButtonElement | null>(null)
let authTrigger: HTMLElement | null = null
const authRow = ref<DeskRow | null>(null)
const publishing = ref<DeskRow | null>(null)
const interacting = computed(() => busy.value || authorizing.value || rosterOpen.value || intakeOpen.value || auditOpen.value || !!publishing.value)
const locked = computed(() => loading.value || interacting.value)
const error = ref<DeskMessage | null>(null)
const notice = ref<DeskMessage | null>(null)

const statuses: Record<string, [DeskMessage, string]> = {
  staged: ['authorized', 'badge-primary'], checked: ['healthy', 'badge-success'],
  reauth_required: ['reauthRequired', 'badge-danger'], error: ['unavailable', 'badge-warning'],
  expired: ['expired', 'badge-warning'], published: ['published', 'badge-success']
}
function status(row: DeskRow): [DeskMessage, string] {
  if (row.error_code === 'refresh_requires_consent') return ['consent', 'badge-warning']
  if (row.error_code === 'provider_429') return ['limited', 'badge-warning']
  if (row.error_code === 'provider_403') return ['forbidden', 'badge-danger']
  return Object.prototype.hasOwnProperty.call(statuses, row.status) ? statuses[row.status] : ['unknown', 'badge-gray']
}
function needsConsent(row: DeskRow) {
  return row.status === 'reauth_required' || row.error_code === 'refresh_requires_consent' || row.error_code === 'provider_403'
}
function canCheck(row: DeskRow) {
  return !needsConsent(row) && ['staged', 'checked', 'expired', 'error'].includes(row.status)
}
function canPublish(row: DeskRow) {
  const age = Date.now() - Date.parse(row.checked_at || '')
  return !row.published_account_id && row.status === 'checked' && age >= 0 && age < 5 * 60_000
}
function dateLabel(value: DeskRow['checked_at']) {
  if (!value) return m.value.never
  const date = new Date(value)
  return Number.isNaN(date.getTime()) ? m.value.unknown : date.toLocaleString(locale.value)
}
function clearFeedback() { error.value = null; notice.value = null }
function upsert(row: DeskRow) {
  const index = rows.value.findIndex(item => item.id === row.id)
  if (index === -1) rows.value.unshift(row)
  else rows.value.splice(index, 1, row)
}
async function load() {
  if (locked.value) return
  loading.value = true
  listFailed.value = false
  clearFeedback()
  try { rows.value = await accountDesk.list() }
  catch { listFailed.value = true }
  finally { loading.value = false }
}
function reload() {
  if (locked.value) return
  void load()
  void ledger.value?.load()
}
onMounted(reload)

function closeAudit() {
  auditOpen.value = false
  nextTick(() => auditButton.value?.focus())
}

function closeIntake() {
  intakeOpen.value = false
  nextTick(() => intakeButton.value?.focus())
}
function selectIntake(record: IntakeSummary) {
  if (locked.value || record.oauth_row_id) return
  openAuth(null)
  selectedIntakeId.value = record.id
  initialName.value = record.account
  expectedEmail.value = isEmailAccount(record.account) ? record.account : undefined
}
function closeRoster() {
  rosterOpen.value = false
  nextTick(() => rosterButton.value?.focus())
}
function selectName(email: string) {
  rosterOpen.value = false
  openAuth(null)
  initialName.value = email
  expectedEmail.value = email
  authTrigger = rosterButton.value
}
function openAuth(row: DeskRow | null) {
  if (locked.value) return
  clearFeedback()
  authTrigger = document.activeElement instanceof HTMLButtonElement ? document.activeElement : null
  authRow.value = row
  authorizing.value = true
  if (props.standaloneIntakeAvailable) nextTick(() => document.getElementById('desk-name')?.focus())
}
function closeAuth() {
  authorizing.value = false
  selectedIntakeId.value = undefined
  initialName.value = ''
  expectedEmail.value = undefined
  const trigger = authTrigger
  authTrigger = null
  nextTick(() => {
    (trigger?.isConnected ? trigger : authorizeButton.value)?.focus()
  })
}
async function saved(row: DeskRow) {
  const source = selectedIntakeId.value
  upsert(row)
  closeAuth()
  notice.value = 'saved'
  if (source === undefined) return
  busy.value = true
  try { await intakeApi.link(source, row.id) }
  catch { error.value = 'linkFailed' }
  finally {
    busy.value = false
    void ledger.value?.load()
  }
}
async function operate(row: DeskRow, action: 'check' | 'refresh') {
  if (locked.value || row.published_account_id || !canCheck(row) || (action === 'refresh' && row.status !== 'expired')) return
  clearFeedback()
  busy.value = true
  try {
    const result = await stepUp.run(() => accountDesk[action](row.id))
    upsert(result)
    switch (status(result)[0]) {
      case 'reauthRequired': error.value = 'reauthHint'; break
      case 'consent': error.value = 'consentHint'; break
      case 'forbidden': error.value = 'deniedHint'; break
      case 'limited': error.value = 'limitedHint'; break
      case 'unavailable': error.value = 'failedHint'; break
      default: notice.value = action === 'check' ? 'checkedDone' : 'refreshDone'
    }
  } catch (err) { error.value = sensitiveError(err, 'actionError') }
  finally { busy.value = false }
}
function openPublish(row: DeskRow) {
  if (locked.value) return
  if (!canPublish(row)) { error.value = 'needsCheck'; return }
  clearFeedback()
  publishing.value = row
}
function cancelPublish() { if (!busy.value) publishing.value = null }
async function confirmPublish() {
  const row = publishing.value
  if (busy.value || !row) return
  if (!canPublish(row)) { error.value = 'needsCheck'; publishing.value = null; return }
  busy.value = true
  try {
    upsert(await stepUp.run(() => accountDesk.publish(row.id)))
    notice.value = 'publishDone'
  } catch (err) { error.value = sensitiveError(err, 'actionError') }
  finally { busy.value = false; publishing.value = null }
}
</script>
