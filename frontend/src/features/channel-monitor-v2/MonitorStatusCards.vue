<template>
  <div class="space-y-7" data-testid="monitor-status-cards">
    <div v-if="!platforms.length" class="card py-12 text-center text-sm text-gray-500">
      {{ loading ? t('common.loading') : t('channelMonitorV2.empty.title') }}
    </div>
    <section v-for="platform in platforms" :key="platform.id" class="space-y-3">
      <h2 class="flex items-center gap-2 text-sm font-semibold text-gray-700 dark:text-gray-200">
        <span class="grid h-7 w-7 place-items-center rounded-full bg-gray-100 dark:bg-dark-700"><ProviderIcon :provider="platform.id" :size="17" /></span>
        {{ providerLabel(platform.id) }}
        <span class="rounded-full bg-gray-100 px-2 py-0.5 text-xs text-gray-500 dark:bg-dark-700 dark:text-gray-400">{{ platform.rows.length }}</span>
      </h2>
      <div class="grid grid-cols-1 items-start gap-4 md:grid-cols-2 xl:grid-cols-3 2xl:grid-cols-4">
        <article v-for="card in platform.rows" :key="card.row.group_id" data-testid="monitor-group-card"
          class="min-w-0 rounded-3xl border border-gray-200/80 bg-white/80 p-5 shadow-sm dark:border-dark-700/70 dark:bg-dark-800/80">
          <header class="flex items-start gap-3">
            <span class="grid h-10 w-10 shrink-0 place-items-center rounded-xl bg-primary-50 text-primary-600 dark:bg-primary-900/20 dark:text-primary-300"><ProviderIcon :provider="platform.id" :size="23" /></span>
            <div class="min-w-0 flex-1">
              <h3 class="truncate text-base font-semibold dark:text-gray-100" :title="card.row.group_name">{{ card.row.group_name || '#' + card.row.group_id }}</h3>
              <div class="mt-1 flex flex-wrap gap-1 text-[10px]">
                <span class="rounded px-1.5 py-0.5" :class="providerBadgeClass(platform.id)">{{ providerLabel(platform.id) }}</span>
                <span v-if="card.row.group_rate_multiplier != null" class="rounded bg-gray-100 px-1.5 py-0.5 font-mono text-gray-500 dark:bg-dark-700 dark:text-gray-400">
                  {{ t('channelMonitorV2.cards.multiplier', { value: card.row.group_rate_multiplier.toFixed(2) }) }}
                </span>
              </div>
            </div>
            <span class="shrink-0 rounded-full px-2 py-1 text-[10px] font-semibold" :class="badge[card.row.health.overall]">
              {{ t('channelMonitorV2.cards.state.' + card.row.health.overall) }}
            </span>
          </header>
          <dl class="mt-5 grid grid-cols-3 gap-2">
            <div v-for="metric in card.metrics" :key="metric.label" class="min-w-0 rounded-2xl border border-gray-100 bg-gray-50/70 px-2.5 py-3 dark:border-dark-700/60 dark:bg-dark-900/40">
              <dt class="text-[10px] text-gray-500 dark:text-gray-400">{{ t(metric.label) }}</dt>
              <dd class="mt-1 font-mono text-sm font-semibold" :class="metric.good ? 'text-emerald-600 dark:text-emerald-300' : 'dark:text-gray-100'">{{ metric.value }}</dd>
            </div>
          </dl>
          <div class="mt-4 border-t border-gray-100 pt-3 dark:border-dark-700/70">
            <div class="mb-2 flex justify-between text-[10px] text-gray-500 dark:text-gray-400">
              <span>{{ t('channelMonitorV2.cards.windows') }}</span><span>{{ t('channelMonitorV2.cards.refresh', { seconds: countdown }) }}</span>
            </div>
            <div class="flex h-5 items-end gap-1" :aria-label="t('channelMonitorV2.matrix.title')">
              <button v-for="window in card.windows" :key="window.start" type="button" data-testid="traffic-history-bar"
                class="min-w-0 flex-1 cursor-help rounded-sm" :class="bar[window.state]"
                :title="windowTip(window)" :aria-label="windowTip(window)" @click="toggleTip(card.row, window.start, windowTip(window))" />
            </div>
            <div class="mt-1 flex justify-between font-mono text-[9px] tracking-widest text-gray-400"><span>PAST</span><span>NOW</span></div>
            <p v-if="tip?.row === card.row" role="status" class="mt-2 whitespace-pre-line text-xs text-gray-500">{{ tip.text }}</p>
          </div>
          <section class="mt-4 border-t border-gray-100 pt-3 dark:border-dark-700/70">
            <div class="flex items-center justify-between gap-2">
              <h4 class="text-xs font-medium text-gray-700 dark:text-gray-200">{{ t('channelMonitorV2.cards.candyTitle') }}</h4>
              <span v-if="!card.row.candy_checks?.length" class="text-[10px] text-gray-500 dark:text-gray-400"><i class="mr-1 inline-block h-2 w-2 rounded-full bg-gray-400" />{{ t('channelMonitorV2.cards.disabled') }}</span>
            </div>
            <p v-if="!card.row.candy_checks?.length" class="mt-2 text-[10px] leading-relaxed text-gray-500 dark:text-gray-400">{{ t('channelMonitorV2.cards.noChecks') }}</p>
            <div v-for="check in card.row.candy_checks" :key="check.model + '/' + check.reasoning_effort" class="mt-2 space-y-2">
              <div class="flex items-center justify-between gap-2 text-[10px] text-gray-500 dark:text-gray-400">
                <span>{{ check.model }} · {{ check.reasoning_effort }} · {{ t('channelMonitorV2.cards.cadence', { minutes: check.interval_minutes, limit: check.history_limit }) }}</span>
                <span class="shrink-0">{{ t('channelMonitorV2.cards.verdict.' + latestState(check)) }}</span>
              </div>
              <div class="flex h-5 gap-px">
                <span v-for="i in Math.max(0, check.history_limit - check.results.length)" :key="'empty' + i" class="min-w-0 flex-1 rounded-sm bg-gray-200 dark:bg-dark-600" />
                <span v-for="result in check.results.slice(-check.history_limit)" :key="result.checked_at" tabindex="0" class="min-w-0 flex-1 rounded-sm" :class="checkColor[result.verdict]" :title="checkTip(result)" :aria-label="checkTip(result)" />
              </div>
              <div class="flex justify-between gap-2 text-[9px] text-gray-500"><span>{{ t('channelMonitorV2.cards.legend') }}</span><span>{{ check.results.length ? time(check.results[check.results.length-1].checked_at) : '—' }}</span></div>
            </div>
          </section>
        </article>
      </div>
    </section>
  </div>
</template>

<script setup lang="ts">
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import ProviderIcon from '@/components/user/monitor/ProviderIcon.vue'
import { useChannelMonitorFormat } from '@/composables/useChannelMonitorFormat'
import type { MonitorCandyCheck, MonitorCoverage, MonitorMatrixRow } from '@/api/channelMonitorV2'
import { formatMonitorMs, formatMonitorPercent } from './monitorFormat'
import { groupTrafficWindows, hasMonitorTraffic } from './monitorCards'

const props = defineProps<{ rows: MonitorMatrixRow[]; coverage?: MonitorCoverage; countdown: number; now: number; loading: boolean }>()
const { t, locale } = useI18n()
const { providerLabel, providerBadgeClass } = useChannelMonitorFormat()
const tip = ref<{ row: MonitorMatrixRow; start: number; text: string } | null>(null)
const badge = {
  healthy: 'bg-emerald-100 text-emerald-700 dark:bg-emerald-900/40 dark:text-emerald-300',
  warning: 'bg-amber-100 text-amber-700 dark:bg-amber-900/40 dark:text-amber-300',
  critical: 'bg-red-100 text-red-700 dark:bg-red-900/40 dark:text-red-300',
  unknown: 'bg-gray-100 text-gray-500 dark:bg-dark-700 dark:text-gray-400',
}
const bar = { healthy: 'h-5 bg-emerald-400', warning: 'h-3 bg-amber-400', critical: 'h-2 bg-red-400', unknown: 'h-1 bg-gray-300 dark:bg-dark-600' }
const checkColor = { correct: 'bg-emerald-400', incorrect: 'bg-amber-400', error: 'bg-red-400' }
const order = ['openai', 'anthropic', 'grok', 'gemini', 'antigravity', 'kiro']
function cardData(row: MonitorMatrixRow) {
  const sampled = hasMonitorTraffic(row.metrics)
  return { row, windows: groupTrafficWindows(row, props.coverage), metrics: [
    { label: 'channelMonitorV2.metrics.cacheRate', value: sampled ? formatMonitorPercent(row.metrics.cache_rate) : '—', good: false },
    { label: 'channelMonitorV2.cards.availability', value: sampled ? formatMonitorPercent(1-row.metrics.error_rate) : '—', good: sampled && row.health.error_rate === 'healthy' },
    { label: 'channelMonitorV2.metrics.ttft', value: row.metrics.ttft.p50_ms == null ? '—' : formatMonitorMs(row.metrics.ttft.p50_ms), good: false },
  ] }
}
const platforms = computed(() => {
  const groups = new Map<string, ReturnType<typeof cardData>[]>()
  for (const row of props.rows) {
    if (!row.group_id) continue
    const group = groups.get(row.platform) || []
    group.push(cardData(row))
    groups.set(row.platform, group)
  }
  const rank = (id: string) => order.includes(id) ? order.indexOf(id) : order.length
  return [...groups].map(([id, rows]) => ({ id, rows })).sort((a,b) => rank(a.id) - rank(b.id) || a.id.localeCompare(b.id))
})
function time(at: string | number) {
  return new Intl.DateTimeFormat(locale.value, { month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit', hour12: false }).format(new Date(at))
}
function windowTip(window: ReturnType<typeof groupTrafficWindows>[number]) {
  const heading = time(window.start) + ' – ' + time(window.end) + ' · ' + t('channelMonitorV2.cards.state.' + window.state)
  const details = window.buckets.map(({ bucket_start, metrics }) => time(bucket_start) + ' · ' + t('channelMonitorV2.cards.availability') + ' ' + formatMonitorPercent(1 - metrics.error_rate) + ' · ' + t('channelMonitorV2.metrics.cacheRate') + ' ' + formatMonitorPercent(metrics.cache_rate) + ' · ' + t('channelMonitorV2.metrics.ttft') + ' ' + formatMonitorMs(metrics.ttft.p50_ms))
  return [heading, ...details].join('\n')
}
function toggleTip(row: MonitorMatrixRow, start: number, text: string) {
  tip.value = tip.value?.row === row && tip.value.start === start ? null : { row, start, text }
}
function latestState(check: MonitorCandyCheck) {
  const latest = check.results.at(-1)
  if (!latest) return 'unknown'
  return props.now - Date.parse(latest.checked_at) > Math.max(180, check.interval_minutes * 60 + 120) * 1000 ? 'stale' : latest.verdict
}
function checkTip(result: MonitorCandyCheck['results'][number]) {
  return [time(result.checked_at), t('channelMonitorV2.cards.verdict.' + result.verdict), result.answer_preview].filter(Boolean).join(' · ')
}
</script>
