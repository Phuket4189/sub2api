<template>
  <section aria-labelledby="desk-records-title" class="space-y-3 border-b border-gray-200 pb-5 dark:border-dark-700">
    <header class="flex flex-wrap items-center justify-between gap-2">
      <h3 id="desk-records-title" class="font-semibold text-gray-900 dark:text-white">
        {{ m.records }} <span v-if="total !== null" class="ml-1 text-sm font-normal tabular-nums text-gray-500">{{ total }}</span>
      </h3>
      <button type="button" class="btn btn-secondary btn-sm" :title="i.reload" :aria-label="i.reload"
        :disabled="loading" @click="load(requested)"><Icon name="refresh" size="xs" /></button>
    </header>
    <div v-if="entries.length" class="flex flex-wrap items-center gap-3 text-sm text-gray-500 dark:text-gray-400" data-page-selection>
      <span>{{ m.selectPage }} · {{ m.selectedCount }} {{ selectedIds.size }} / {{ records.length }}</span>
      <button v-if="selectedIds.size" type="button" class="btn btn-secondary btn-sm" :disabled="loading" @click="selectedIds.clear()">{{ m.clearSelection }}</button>
    </div>
    <p v-if="loading" role="status" class="text-sm text-gray-500">{{ i.loading }}</p>
    <p v-if="failed" role="alert" class="text-sm text-red-600 dark:text-red-400">{{ i.loadError }}</p>
    <p v-if="!loading && !failed && total === 0" role="status" class="text-sm text-gray-500">{{ i.empty }}</p>

    <div v-if="entries.length" class="relative isolate max-h-[32rem] overflow-auto" data-ledger-scroll>
      <table class="table desk-ledger-table min-w-[108rem] text-sm">
        <colgroup><col class="desk-col-check" style="width:44px" /><col class="desk-col-number" style="width:88px" /><col class="desk-col-account" style="width:256px" /><col v-for="col in columns" :key="col" :class="col === 'actions' ? 'desk-col-actions' : ''" :style="{ width: col === 'actions' ? '280px' : col === 'usageWindows' ? '200px' : col === 'createdAt' ? '128px' : '136px' }" /></colgroup>
        <caption class="sr-only">{{ m.records }}. {{ m.recordsHint }}</caption>
        <thead><tr>
          <th scope="col" class="desk-pin desk-check">
            <input type="checkbox" class="desk-checkbox" :checked="allPageSelected" :indeterminate="somePageSelected"
              :aria-label="m.selectPage" :disabled="loading || failed || locked" data-select-page @change="selectPage(($event.target as HTMLInputElement).checked)" />
          </th>
          <th scope="col" class="desk-pin desk-number whitespace-nowrap" data-sort-field="id" :aria-sort="ariaSort('id')">
            <DeskSortHeading :label="m.recordNumber" :active="sortBy === 'id'" :order="sortOrder" :disabled="loading || locked" @sort="sort('id')" />
          </th>
          <th scope="col" class="desk-pin desk-account" data-sort-field="account" :aria-sort="ariaSort('account')">
            <DeskSortHeading :label="m.account" :active="sortBy === 'account'" :order="sortOrder" :disabled="loading || locked" @sort="sort('account')" />
          </th>
          <th v-for="col in columns" :key="col" scope="col" class="whitespace-nowrap" :class="col === 'actions' ? 'desk-pin desk-actions' : ''" :data-sticky-right="col === 'actions' || undefined" :data-sort-field="sortField(col)" :aria-sort="sortField(col) ? ariaSort(sortField(col)!) : undefined">
            <DeskSortHeading v-if="sortField(col)" :label="m[col]" :active="sortBy === sortField(col)" :order="sortOrder" :disabled="loading || locked" @sort="sort(sortField(col)!)" />
            <template v-else>{{ m[col] }}</template>
          </th>
        </tr></thead>
        <tbody>
          <tr v-for="{ record, result } in entries" :data-record-id="record.id" :key="record.id">
            <td class="desk-pin desk-check"><input type="checkbox" class="desk-checkbox" :checked="selectedIds.has(record.id)"
              :aria-label="`${m.selectRecord} #${record.id}: ${record.account}`" :disabled="loading || failed || locked"
              :data-select-id="record.id" @change="selectRecord(record.id, ($event.target as HTMLInputElement).checked)" /></td>
            <td class="desk-pin desk-number tabular-nums" data-record-number>#{{ record.id }}</td>
            <!-- 账号 -->
            <th scope="row" class="desk-pin desk-account whitespace-nowrap text-left font-medium">
              {{ record.account }}
              <span v-if="record.admin_note" class="block truncate text-xs font-normal text-gray-500">{{ record.admin_note }}</span>
            </th>

            <!-- 授权状态 -->
            <td class="whitespace-nowrap">
              <slot v-if="result" name="status" :row="result" />
              <span v-else class="badge badge-gray">{{ record.oauth_row_id ? m.linkedMissing : m.unlinked }}</span>
            </td>

            <td class="whitespace-nowrap tabular-nums" :title="m.keyCountsHint">
              <div class="flex flex-col gap-1" data-key-counts><span>a：{{ record.admin_key_count }}</span><span>p：{{ record.project_key_count }}</span></div>
            </td>

            <td class="whitespace-nowrap">
              <div class="space-y-1" :title="snapshot(record)?.fetchedAt ? `${m.quotaChecked}: ${dateLabel(snapshot(record)!.fetchedAt)}` : undefined">
                <div v-for="window in windows(record)" :key="window.label" class="flex items-center gap-1 tabular-nums" :data-window="window.label">
                  <span class="min-w-[32px] shrink-0 rounded px-1 text-center text-[10px] font-medium" :class="window.label === '5h' ? 'bg-indigo-100 text-indigo-700 dark:bg-indigo-900/40 dark:text-indigo-300' : 'bg-emerald-100 text-emerald-700 dark:bg-emerald-900/40 dark:text-emerald-300'">{{ window.label }}</span>
                  <div role="progressbar" :aria-label="`${record.account}: ${window.label}`" :aria-valuenow="window.percent ?? undefined" :aria-valuetext="pct(window.percent)" aria-valuemin="0" aria-valuemax="100" class="h-1.5 w-8 shrink-0 overflow-hidden rounded-full bg-gray-200 dark:bg-gray-700">
                    <div class="h-full transition-all duration-300" :class="barClass(window.percent)" :style="{ width: `${Math.min(window.percent ?? 0, 100)}%` }" />
                  </div>
                  <span class="w-[40px] shrink-0 text-right text-[10px] font-medium text-gray-600 dark:text-gray-400">{{ pct(window.percent) }}</span>
                  <span class="shrink-0 text-[10px] text-gray-400" :title="m.resetRemaining">{{ resetRemaining(window.resetAt, now, m.resetPending) }}</span>
                </div>
              </div>
            </td>
            <td class="whitespace-nowrap" data-plan>{{ snapshot(record)?.plan ?? '—' }}</td>

            <!-- 邮箱配置 -->
            <td class="whitespace-nowrap">{{ record.has_mailbox ? m.mailboxYes : m.mailboxNo }}</td>

            <!-- 录入时间 -->
            <td class="whitespace-nowrap tabular-nums"><time :datetime="record.created_at" :title="dateLabel(record.created_at)" data-created-at><span class="block">{{ datePart(record.created_at) }}</span><span class="block text-xs text-gray-500 dark:text-gray-400">{{ timePart(record.created_at) }}</span></time></td>

            <td class="tabular-nums">
              <div class="flex items-center gap-1 whitespace-nowrap">
                <span data-reset-cards :title="snapshot(record)?.ambiguousCards ? m.resetCardsUnknown : undefined">{{ snapshot(record)?.resetCards ?? '—' }}</span>
                <button type="button" class="btn btn-ghost btn-xs" :aria-label="`${record.account}: ${m.refreshQuota}`"
                  :title="quotaDisabledReason(record, result) || m.refreshQuota" :disabled="!!quotaDisabledReason(record, result)"
                  :aria-busy="quotaState(record)?.busy || undefined" data-quota-refresh @click="refreshQuota(record)">
                  <Icon name="refresh" size="xs" :class="{ 'animate-spin': quotaState(record)?.busy }" />
                </button>
              </div>
              <p v-if="quotaState(record)?.error" role="alert" class="max-w-48 text-xs text-red-600 dark:text-red-400">{{ m.quotaFailed }}</p>
            </td>

            <!-- 出库状态 -->
            <td class="whitespace-nowrap">
              <button type="button" class="badge" :class="stockClass(record.stock_status)" :disabled="locked || loading || failed" @click="cycleStock(record)">
                {{ m[stockKey(record.stock_status)] }}
              </button>
            </td>

            <!-- 盈亏情况 -->
            <td class="whitespace-nowrap tabular-nums">
              <button type="button" class="btn btn-ghost btn-xs" :disabled="locked || loading || failed" @click="openMore(record)">
                <span :class="profitClass(record)">{{ profit(record) }}</span>
              </button>
            </td>

            <!-- 推送状态 -->
            <td class="whitespace-nowrap">
              {{ result ? (result.published_account_id ? `${m.published} #${result.published_account_id}` : m.unpublished) : m.noPublication }}
            </td>

            <!-- 操作 -->
            <td class="desk-pin desk-actions whitespace-nowrap" data-sticky-right>
              <div class="flex flex-wrap items-center gap-1 min-w-[13rem]">
                <slot v-if="result" name="actions" :row="result" />
                <button v-else-if="!record.oauth_row_id" class="btn btn-secondary btn-sm" type="button"
                  :disabled="locked || loading || failed" @click="emit('select', record)">
                  <Icon name="key" size="xs" />{{ i.auth }}
                </button>
                <span v-else>—</span>
                <button type="button" class="btn btn-ghost btn-sm text-red-600 dark:text-red-400" :disabled="locked || loading || failed || deleteOpen"
                  :aria-label="`${i.remove} #${record.id}: ${record.account}`" data-delete-intake @click="openDelete(record)">{{ i.remove }}</button>
                <div class="flex w-full flex-wrap gap-1" :aria-label="`${record.account}: ${platformText.title}`">
                  <button type="button" class="btn btn-secondary btn-sm" data-platform-row-login :disabled="locked || loading || failed || !platformMayLogin(platform.get(record.id))" @click="startPlatform(record)">{{ platformText.login }}</button>
                  <button type="button" class="btn btn-secondary btn-sm" data-platform-row-create :title="platformMayCreate(platform.get(record.id)) ? platformText.create : platformText.unavailable" :disabled="locked || loading || failed || !platformMayCreate(platform.get(record.id))" @click="openPlatformCreate(record)">{{ platformText.create }}</button>
                </div>
                <button type="button" class="btn btn-ghost btn-sm" :aria-label="m.moreActions" :title="m.moreActions"
                  :disabled="locked || loading || failed" @click="openMore(record)">
                  <Icon name="chevronRight" size="xs" />
                </button>
              </div>
            </td>
          </tr>
        </tbody>
      </table>
    </div>

    <BaseDialog :show="deleteOpen" :title="i.confirmDelete" width="narrow" :show-close-button="false" :close-on-escape="!deleting" @close="closeDelete">
      <p class="break-all font-medium">#{{ deleteTarget?.id }} · {{ deleteTarget?.account }}</p>
      <p class="mt-2 text-sm">{{ i.deleteScope }}</p>
      <p v-if="deleteError" role="alert" class="mt-2 text-sm text-red-600 dark:text-red-400">{{ i[deleteError] }}</p>
      <template #footer>
        <button type="button" class="btn btn-secondary" :disabled="deleting" data-delete-cancel @click="closeDelete">{{ i.discard }}</button>
        <button type="button" class="btn btn-danger" :disabled="deleting || !!deleteError || locked" data-delete-confirm @click="confirmDelete">{{ deleting ? i.busy : i.remove }}</button>
      </template>
    </BaseDialog>
    <AccountDetailsDrawer v-if="more" :title="m.moreActions" :close-label="m.ledgerClose" :busy="moreBusy" @close="closeMore">
      <div class="space-y-6">
        <section class="space-y-3" :aria-label="m.account">
          <h4 class="break-all text-lg font-semibold" data-drawer-account><span class="mr-2 text-gray-500 tabular-nums">#{{ more.id }}</span>{{ more.account }}</h4>
          <dl class="grid grid-cols-1 gap-4 text-sm sm:grid-cols-2">
            <div><dt class="text-gray-500 dark:text-gray-400">{{ m.authorization }}</dt><dd class="mt-1"><slot v-if="moreResult" name="status" :row="moreResult" /><span v-else class="badge badge-gray">{{ more.oauth_row_id ? m.linkedMissing : m.unlinked }}</span></dd></div>
            <div><dt class="text-gray-500 dark:text-gray-400">{{ m.publication }}</dt><dd class="mt-1">{{ moreResult ? (moreResult.published_account_id ? `${m.published} #${moreResult.published_account_id}` : m.unpublished) : more.oauth_row_id ? m.unknown : m.noPublication }}</dd></div>
            <div><dt class="text-gray-500 dark:text-gray-400">{{ m.planType }}</dt><dd class="mt-1">{{ snapshot(more)?.plan ?? '—' }}</dd></div>
            <div><dt class="text-gray-500 dark:text-gray-400">{{ m.keyCounts }}</dt><dd class="mt-1 flex flex-col tabular-nums" :title="m.keyCountsHint"><span>a：{{ more.admin_key_count }}</span><span>p：{{ more.project_key_count }}</span></dd></div>
            <div><dt class="text-gray-500 dark:text-gray-400">{{ m.mailbox }}</dt><dd class="mt-1">{{ more.has_mailbox ? m.mailboxYes : m.mailboxNo }}</dd></div>
            <div><dt class="text-gray-500 dark:text-gray-400">{{ m.createdAt }}</dt><dd class="mt-1 tabular-nums"><time :datetime="more.created_at">{{ dateLabel(more.created_at) }}</time></dd></div>
            <div><dt class="text-gray-500 dark:text-gray-400">{{ m.stock }}</dt><dd class="mt-1">{{ m[stockKey(more.stock_status)] }}</dd></div>
            <div><dt class="text-gray-500 dark:text-gray-400">{{ m.profitLoss }}</dt><dd class="mt-1 tabular-nums" :class="profitClass(more)">{{ profit(more) }}</dd></div>
            <div><dt class="text-gray-500 dark:text-gray-400">{{ m.resultID }}</dt><dd class="mt-1 tabular-nums">{{ moreResult ? '#' + moreResult.id : '—' }}</dd></div>
            <div><dt class="text-gray-500 dark:text-gray-400">{{ m.checked }}</dt><dd class="mt-1 tabular-nums">{{ moreResult?.checked_at ? dateLabel(moreResult.checked_at) : '—' }}</dd></div>
          </dl>
        </section>
        <PlatformAccountPanel :key="more.id" :record-id="more.id" :controller="platform" :locked="locked || moreBusy" :focus-create="platformCreateFocus" />
        <section class="space-y-3 border-t border-gray-200 pt-5 dark:border-dark-700" :aria-label="m.usageWindows">
          <h4 class="font-semibold">{{ m.usageWindows }}</h4>
          <div v-for="window in windows(more)" :key="window.label" class="flex items-center gap-3 text-sm tabular-nums">
            <span class="w-8 rounded px-1 text-center text-xs" :class="window.label === '5h' ? 'bg-indigo-100 text-indigo-700 dark:bg-indigo-900/40 dark:text-indigo-300' : 'bg-emerald-100 text-emerald-700 dark:bg-emerald-900/40 dark:text-emerald-300'">{{ window.label }}</span>
            <div class="h-1.5 w-20 overflow-hidden rounded-full bg-gray-200 dark:bg-gray-700"><div class="h-full" :class="barClass(window.percent)" :style="{ width: `${Math.min(window.percent ?? 0, 100)}%` }" /></div>
            <span>{{ pct(window.percent) }}</span><span class="text-gray-500 dark:text-gray-400">{{ resetRemaining(window.resetAt, now, m.resetPending) }}</span>
          </div>
          <dl class="grid grid-cols-1 gap-4 text-sm sm:grid-cols-2">
            <div><dt class="text-gray-500 dark:text-gray-400">{{ m.rechargeCards }}</dt><dd class="mt-1" :title="snapshot(more)?.ambiguousCards ? m.resetCardsUnknown : undefined">{{ snapshot(more)?.resetCards ?? '—' }}</dd></div>
            <div><dt class="text-gray-500 dark:text-gray-400">{{ m.quotaChecked }}</dt><dd class="mt-1">{{ snapshot(more)?.fetchedAt ? dateLabel(snapshot(more)!.fetchedAt) : '—' }}</dd></div>
          </dl>
        </section>
        <section class="space-y-3 border-t border-gray-200 pt-5 dark:border-dark-700" :aria-label="m.ledgerDetails">
          <h4 class="font-semibold">{{ m.ledgerDetails }}</h4>
          <dl class="grid grid-cols-1 gap-4 text-sm sm:grid-cols-2">
            <div class="sm:col-span-2"><dt class="text-gray-500 dark:text-gray-400">{{ i.note }}</dt><dd class="mt-1 whitespace-pre-wrap break-words">{{ more.note || '—' }}</dd></div>
            <div class="sm:col-span-2"><dt class="text-gray-500 dark:text-gray-400">{{ m.adminNote }}</dt><dd class="mt-1 whitespace-pre-wrap break-words">{{ more.admin_note || '—' }}</dd></div>
            <div><dt class="text-gray-500 dark:text-gray-400">{{ m.ledgerCost }}</dt><dd class="mt-1 tabular-nums">{{ amount(more.cost_cents) }}</dd></div>
            <div><dt class="text-gray-500 dark:text-gray-400">{{ m.ledgerRevenue }}</dt><dd class="mt-1 tabular-nums">{{ amount(more.revenue_cents) }}</dd></div>
          </dl>
          <details :open="editing" @toggle="editing = ($event.target as HTMLDetailsElement).open">
            <summary class="cursor-pointer py-2 text-sm font-medium text-primary-600 dark:text-primary-400">{{ m.editLedger }}</summary>
            <fieldset :disabled="moreBusy || locked" class="mt-2 grid min-w-0 gap-4 sm:grid-cols-2">
              <label class="block sm:col-span-2"><span class="input-label">{{ m.adminNote }}</span><textarea v-model="draft.note" class="input" rows="3" maxlength="2000" /></label>
              <label class="block"><span class="input-label">{{ m.ledgerCost }}</span><input v-model.number="draft.cost" type="number" min="0" step="0.01" class="input" /></label>
              <label class="block"><span class="input-label">{{ m.ledgerRevenue }}</span><input v-model.number="draft.revenue" type="number" min="0" step="0.01" class="input" /></label>
            </fieldset>
          </details>
        </section>
        <p v-if="moreError" role="alert" class="text-sm text-red-600 dark:text-red-400">{{ moreError }}</p>
        <p v-if="moreNotice" role="status" class="text-sm text-green-700 dark:text-green-400">{{ moreNotice }}</p>
      </div>
      <template #footer>
        <button type="button" class="btn btn-secondary" :disabled="moreBusy" @click="closeMore">{{ m.ledgerClose }}</button>
        <button v-if="editing" type="button" class="btn btn-primary" :disabled="moreBusy || locked" @click="saveDraft">{{ moreBusy ? m.ledgerSaving : m.ledgerSave }}</button>
      </template>
    </AccountDetailsDrawer>

    <nav v-if="total && total > pageSize" :aria-label="m.records" class="flex items-center justify-end gap-2 text-sm">
      <span class="tabular-nums">{{ m.page }} {{ page }} / {{ Math.ceil(total / pageSize) }}</span>
      <button type="button" class="btn btn-secondary btn-sm" :disabled="loading || page <= 1" :aria-label="i.prev" :title="i.prev"
        @click="load(page - 1)"><Icon name="chevronLeft" size="xs" /></button>
      <button type="button" class="btn btn-secondary btn-sm" :disabled="loading || page * pageSize >= total" :aria-label="i.next" :title="i.next"
        @click="load(page + 1)"><Icon name="chevronRight" size="xs" /></button>
    </nav>
  </section>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, reactive, ref, shallowRef, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import type { DeskRow } from '@/api/admin/accountDesk'
import { accountDeskPlatform } from '@/api/admin/accountDeskPlatform'
import { quotaSnapshot, resetRemaining, type QuotaSnapshot } from './quotaSnapshot'
import Icon from '@/components/icons/Icon.vue'
import BaseDialog from '@/components/common/BaseDialog.vue'
import DeskSortHeading from './DeskSortHeading.vue'
import PlatformAccountPanel from './PlatformAccountPanel.vue'
import { usePlatformOperations, platformMayCreate, platformMayLogin } from './usePlatformOperations'
import { platformLabels } from './platformLabels'
import AccountDetailsDrawer from './AccountDetailsDrawer.vue'
import { intakeApi, pageSize, type IntakeSummary, type IntakeSortField, type IntakeSortOrder } from '@/features/desk-intake/api'
import { intakeMessages } from '@/features/desk-intake/messages'
import { messages } from './messages'

const props = defineProps<{ results: DeskRow[]; locked: boolean }>()
const emit = defineEmits<{ select: [record: IntakeSummary] }>()
const { locale } = useI18n()
const lang = computed(() => locale.value === 'zh' ? 'zh' : 'en')
const m = computed(() => messages[lang.value])
const i = computed(() => intakeMessages[lang.value])
const platformText = computed(() => platformLabels[lang.value])

const columns = [
  'authorization', 'keyCounts', 'usageWindows', 'planType', 'mailbox',
  'createdAt', 'rechargeCards', 'stock', 'profitLoss', 'publication', 'actions'
] as const

const records = shallowRef<IntakeSummary[]>([])
const page = ref(1), requested = ref(1), total = ref<number | null>(null)
const loading = ref(true), failed = ref(false)
let revision = 0
const sortBy = ref<IntakeSortField>('id'), sortOrder = ref<IntakeSortOrder>('desc')
const selectedIds = reactive(new Set<number>())
const deleteTarget = shallowRef<Pick<IntakeSummary, 'id' | 'account'> | null>(null)
const deleteOpen = computed(() => !!deleteTarget.value)
const deleting = ref(false), deleteError = ref<'deleteInUse' | 'deleteError' | null>(null)
function openDelete(record: IntakeSummary) {
  if (props.locked || loading.value || failed.value || deleteOpen.value || more.value) return
  deleteError.value = null
  deleteTarget.value = { id: record.id, account: record.account }
}
function closeDelete() { if (!deleting.value) deleteTarget.value = null }
async function confirmDelete() {
  const target = deleteTarget.value
  if (!target || props.locked || deleting.value || deleteError.value) return
  deleting.value = true
  try {
    await intakeApi.remove(target.id)
    if (disposed) return
    deleteTarget.value = null
    selectedIds.delete(target.id)
    records.value = records.value.filter(row => row.id !== target.id)
    if (total.value !== null) total.value = Math.max(0, total.value - 1)
    await load(Math.min(page.value, Math.max(1, Math.ceil((total.value ?? 0) / pageSize))), new Set(selectedIds))
  } catch (err) {
    const failure = err as { status?: number; code?: string; reason?: string; error?: string } | null
    if (!disposed) deleteError.value = failure?.status === 409 && [failure.code, failure.reason, failure.error].includes('INTAKE_IN_USE') ? 'deleteInUse' : 'deleteError'
  } finally { deleting.value = false }
}
const allPageSelected = computed(() => records.value.length > 0 && records.value.every(r => selectedIds.has(r.id)))
const somePageSelected = computed(() => selectedIds.size > 0 && !allPageSelected.value)
function selectRecord(id: number, checked: boolean) {
  if (loading.value || failed.value || props.locked || !records.value.some(r => r.id === id)) return
  if (checked) selectedIds.add(id); else selectedIds.delete(id)
}
function selectPage(checked: boolean) {
  if (loading.value || failed.value || props.locked) return
  selectedIds.clear()
  if (checked) for (const r of records.value) selectedIds.add(r.id)
}
function sortField(column: string): IntakeSortField | undefined {
  return column === 'createdAt' ? 'created_at' : column === 'stock' ? 'stock_status' : undefined
}
function ariaSort(field: IntakeSortField): 'ascending' | 'descending' | 'none' {
  return sortBy.value === field ? sortOrder.value === 'asc' ? 'ascending' : 'descending' : 'none'
}
function sort(field: IntakeSortField) {
  if (loading.value || props.locked) return
  sortOrder.value = sortBy.value === field && sortOrder.value === 'asc' ? 'desc' : 'asc'
  sortBy.value = field
  void load(1)
}

const entries = computed(() => {
  const resultsById = new Map(props.results.map(row => [row.id, row]))
  return records.value.map(record => ({ record, result: record.oauth_row_id ? resultsById.get(record.oauth_row_id) : undefined }))
})

const more = ref<IntakeSummary | null>(null)
const platformCreateFocus = ref(false)
const platform = usePlatformOperations(() => more.value?.id ?? null, () => { void load(page.value) })
function startPlatform(record: IntakeSummary) {
  if (props.locked || loading.value || failed.value || !platformMayLogin(platform.get(record.id))) return
  openMore(record)
  void platform.login(record.id)
}
function openPlatformCreate(record: IntakeSummary) {
  if (props.locked || loading.value || failed.value || !platformMayCreate(platform.get(record.id))) return
  openMore(record)
  platformCreateFocus.value = true
}

const moreBusy = ref(false)
const editing = ref(false)
const moreResult = computed(() => more.value?.oauth_row_id ? props.results.find(row => row.id === more.value?.oauth_row_id) : undefined)
const moreError = ref('')
const moreNotice = ref('')
const draft = reactive({ note: '', cost: null as number | null, revenue: null as number | null })

function centsToInput(v: number | null | undefined) {
  return v == null ? null : v / 100
}
function inputToCents(v: number | null) {
  return typeof v === 'number' && Number.isFinite(v) && v >= 0 ? Math.round(v * 100) : null
}

function openMore(record: IntakeSummary) {
  if (props.locked || moreBusy.value || loading.value || failed.value) return
  editing.value = false
  platformCreateFocus.value = false
  more.value = record
  moreError.value = ''; moreNotice.value = ''
  draft.note = record.admin_note
  draft.cost = centsToInput(record.cost_cents)
  draft.revenue = centsToInput(record.revenue_cents)
}

function closeMore() { if (!moreBusy.value) more.value = null }
function amount(value: number | null | undefined) { return value == null ? '—' : (value / 100).toFixed(2) }

function pct(v: number | null) {
  return v == null ? '—' : `${Math.round(v)}%`
}
function profit(record: IntakeSummary) {
  if (record.cost_cents == null && record.revenue_cents == null) return '—'
  const delta = (record.revenue_cents ?? 0) - (record.cost_cents ?? 0)
  const sign = delta > 0 ? '+' : ''
  return `${sign}${(delta / 100).toFixed(2)}`
}
function profitClass(record: IntakeSummary) {
  if (record.cost_cents == null && record.revenue_cents == null) return ''
  const delta = (record.revenue_cents ?? 0) - (record.cost_cents ?? 0)
  return delta > 0 ? 'text-green-600 dark:text-green-400' : delta < 0 ? 'text-red-600 dark:text-red-400' : ''
}
function stockKey(s: IntakeSummary['stock_status']) {
  return ({ in_stock: 'stockIn', out_stock: 'stockOut', reserved: 'stockReserved', retired: 'stockRetired' } as const)[s]
}
function stockClass(s: IntakeSummary['stock_status']) {
  return s === 'out_stock' ? 'badge-red' : s === 'retired' ? 'badge-gray' : s === 'reserved' ? 'badge-amber' : 'badge-green'
}
function datePart(value: string) {
  const d = new Date(value)
  return Number.isFinite(d.getTime()) ? d.toLocaleDateString(locale.value) : '—'
}
function timePart(value: string) {
  const d = new Date(value)
  return Number.isFinite(d.getTime()) ? d.toLocaleTimeString(locale.value, { hour12: false }) : '—'
}
function dateLabel(value: string) {
  const date = new Date(value)
  return Number.isFinite(date.getTime()) ? date.toLocaleString(locale.value) : '—'
}

function replace(record: IntakeSummary) {
  records.value = records.value.map(r => (r.id === record.id ? record : r))
  if (more.value?.id === record.id) {
    more.value = record
    draft.note = record.admin_note
    draft.cost = centsToInput(record.cost_cents)
    draft.revenue = centsToInput(record.revenue_cents)
  }
}

async function cycleStock(record: IntakeSummary) {
  if (props.locked || loading.value || failed.value) return
  const order: IntakeSummary['stock_status'][] = ['in_stock', 'reserved', 'out_stock', 'retired']
  const next = order[(order.indexOf(record.stock_status) + 1) % order.length]
  try { replace(await intakeApi.updateLedger({ id: record.id, stock_status: next })) }
  catch { moreError.value = m.value.saveFailed }
}

async function saveDraft() {
  const current = more.value
  if (!current || moreBusy.value || props.locked) return
  moreBusy.value = true; moreError.value = ''; moreNotice.value = ''
  try {
    const updated = await intakeApi.updateLedger({
      id: current.id,
      admin_note: draft.note,
      cost_cents: inputToCents(draft.cost),
      revenue_cents: inputToCents(draft.revenue)
    })
    if (disposed || more.value?.id !== current.id) return
    replace(updated)
    moreNotice.value = m.value.ledgerSaved
  } catch { if (!disposed && more.value?.id === current.id) moreError.value = m.value.saveFailed }
  finally { moreBusy.value = false }
}

interface RowQuotaState { busy: boolean; error: boolean; snapshot?: QuotaSnapshot; request?: symbol }
const quotas = reactive(new Map<string, RowQuotaState>())
const now = ref(Date.now())
let clock: ReturnType<typeof setInterval> | undefined
let disposed = false
const quotaKey = (record: IntakeSummary) => `${record.id}:${record.oauth_row_id ?? ''}`
const quotaState = (record: IntakeSummary) => quotas.get(quotaKey(record))
const snapshot = (record: IntakeSummary) => quotaState(record)?.snapshot
function windows(record: IntakeSummary) {
  const value = snapshot(record)
  return [
    { label: '5h', percent: value?.primaryPercent ?? null, resetAt: value?.primaryResetAt },
    { label: '7d', percent: value?.weeklyPercent ?? null, resetAt: value?.weeklyResetAt }
  ]
}
function barClass(percent: number | null) {
  return percent == null ? 'bg-gray-400' : percent >= 90 ? 'bg-red-500' : percent >= 75 ? 'bg-amber-500' : 'bg-green-500'
}
function unavailable(record: IntakeSummary, result?: DeskRow) {
  if (!Number.isSafeInteger(record.oauth_row_id) || !record.oauth_row_id || record.oauth_row_id < 1) return m.value.unlinked
  if (!result || result.id !== record.oauth_row_id) return m.value.linkedMissing
  if (result.published_account_id != null || result.status === 'published') return m.value.quotaPublished
  if (!['staged', 'checked'].includes(result.status) || result.error_code) return m.value.quotaNeedsAuthorization
  return ''
}
function quotaDisabledReason(record: IntakeSummary, result?: DeskRow) {
  return unavailable(record, result) || (props.locked || loading.value || failed.value ? m.value.quotaWait : '') ||
    (quotaState(record)?.busy ? m.value.pending : '')
}
// A relink, removed row, or authorization change invalidates in-flight work.
// Snapshots stay memory-only, keyed by both intake and OAuth identity.
watch(entries, current => {
  for (const [key, state] of quotas) {
    const entry = current.find(({ record }) => quotaKey(record) === key)
    if (!entry || unavailable(entry.record, entry.result)) {
      state.request = undefined
      state.busy = false
    }
  }
}, { flush: 'sync' })
async function refreshQuota(record: IntakeSummary) {
  const entry = entries.value.find(item => item.record.id === record.id && quotaKey(item.record) === quotaKey(record))
  if (!entry || quotaDisabledReason(entry.record, entry.result)) return
  const key = quotaKey(record), request = Symbol(key)
  const state = quotas.get(key) ?? reactive<RowQuotaState>({ busy: false, error: false })
  quotas.set(key, state)
  state.busy = true; state.error = false; state.request = request
  const current = () => !disposed && state.request === request && entries.value.some(item =>
    quotaKey(item.record) === key && !unavailable(item.record, item.result))
  try {
    const value = quotaSnapshot(await accountDeskPlatform.quota(record.oauth_row_id!))
    if (!current()) return
    state.snapshot = value
    now.value = Date.now()
    if (!clock && (value.primaryResetAt != null || value.weeklyResetAt != null)) {
      clock = setInterval(() => { now.value = Date.now() }, 1000)
    }
  } catch { if (current()) state.error = true }
  finally { if (state.request === request) { state.busy = false; state.request = undefined } }
}

async function load(next = page.value, keepSelection?: Set<number>) {
  if (deleteOpen.value) return
  const token = ++revision
  selectedIds.clear()
  requested.value = next
  loading.value = true
  failed.value = false
  try {
    const data = await intakeApi.list(next, { sort_by: sortBy.value, sort_order: sortOrder.value })
    if (token !== revision) return
    const lastPage = Math.max(1, Math.ceil(data.total / pageSize))
    if (next > lastPage) { await load(lastPage, keepSelection); return }
    records.value = data.items
    if (keepSelection) for (const row of data.items) if (keepSelection.has(row.id)) selectedIds.add(row.id)
    if (more.value) {
      const updated = data.items.find(record => record.id === more.value?.id)
      if (updated) more.value = updated
    }
    total.value = data.total
    page.value = next
  } catch { if (token === revision) failed.value = true }
  finally { if (token === revision) loading.value = false }
}
onBeforeUnmount(() => { disposed = true; revision++; if (clock) clearInterval(clock); quotas.clear() })
const shownResultIds = computed(() => new Set(entries.value.flatMap(({ result }) => result ? [result.id] : [])))
function accountLabel(id: number) { return records.value.find(row => row.id === id)?.account }
defineExpose({ load, shownResultIds, accountLabel, deleteOpen })
</script>

<style scoped>
.desk-ledger-table { border-collapse: separate; border-spacing: 0; table-layout: fixed; width: 2084px; }
.desk-ledger-table .desk-pin { position: sticky; z-index: 10; background: #fff; }
.desk-ledger-table thead .desk-pin { z-index: 20; background: #f9fafb; }
.desk-ledger-table .desk-check { left: 0; width: 44px; min-width: 44px; max-width: 44px; padding-left: 12px; padding-right: 12px; text-align: center; }
.desk-ledger-table .desk-number { left: 44px; width: 88px; min-width: 88px; max-width: 88px; padding-left: 12px; padding-right: 12px; }
.desk-ledger-table .desk-account { left: 132px; width: 256px; min-width: 256px; max-width: 256px; padding-left: 16px; padding-right: 16px; overflow: hidden; text-overflow: ellipsis; box-shadow: 5px 0 8px -5px rgb(0 0 0 / 20%); }
.desk-ledger-table .desk-actions { right: 0; width: 280px; min-width: 280px; box-shadow: -5px 0 8px -5px rgb(0 0 0 / 20%); }
.desk-checkbox { height: 1rem; width: 1rem; border-radius: .25rem; accent-color: var(--color-primary-600, #0d9488); }
:global(.dark) .desk-ledger-table .desk-pin { background: #111827; }
:global(.dark) .desk-ledger-table thead .desk-pin { background: #1f2937; }
@media (max-width: 767px) {
  .desk-ledger-table { width: 1856px; }
  .desk-ledger-table .desk-col-check { width: 36px !important; }
  .desk-ledger-table .desk-col-number { width: 64px !important; }
  .desk-ledger-table .desk-col-account { width: 160px !important; }
  .desk-ledger-table .desk-col-actions { width: 180px !important; }
  .desk-ledger-table .desk-check { width: 36px; min-width: 36px; max-width: 36px; padding: 8px; }
  .desk-ledger-table .desk-number { position: static; width: 64px; min-width: 64px; max-width: 64px; }
  .desk-ledger-table .desk-account { left: 36px; width: 160px; min-width: 160px; max-width: 160px; padding: 12px; }
  .desk-ledger-table .desk-actions { position: static; width: 180px; min-width: 180px; box-shadow: none; }
  .desk-ledger-table .desk-actions > div { min-width: 0; flex-wrap: wrap; }
}
</style>
