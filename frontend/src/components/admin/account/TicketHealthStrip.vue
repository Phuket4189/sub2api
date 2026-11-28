<template>
  <small v-if="unavailable" class="text-xs text-gray-500" data-ticket-unavailable>{{ text('unavailable') }}</small>
  <div v-else-if="health" class="inline-flex items-center gap-1 text-xs" role="group" :aria-label="text('series')">
    <span class="text-gray-500">{{ text('label') }}</span>
    <div class="inline-flex">
      <button v-for="b in health.buckets" :key="b.start" type="button" class="ticket-hour"
        :aria-label="`${utcRange(b.start)} · ${text(kind(b))}`" :aria-describedby="selected?.start === b.start ? tooltipId : undefined"
        @mouseenter="show(b, $event)" @mouseleave="leave(b, $event)" @focus="show(b, $event)" @blur="hide"
        @click.stop="show(b, $event)" @keydown.esc.stop="hide">
        <span class="ticket-hour-mark" :data-kind="kind(b)" aria-hidden="true"></span>
      </button>
    </div>
    <span v-if="health.auto_paused" class="text-red-700 dark:text-red-300">{{ text('paused') }}</span>
    <span v-if="health.streak > 0" class="font-mono text-amber-700 dark:text-amber-300" :title="text('streak', { n: health.streak })">×{{ health.streak }}</span>
  </div>
  <Teleport to="body">
    <div v-if="selected" :id="tooltipId" role="tooltip" class="ticket-hour-tip" :data-side="above ? 'above' : 'below'" :style="position">
      <div class="font-semibold">{{ text(kind(selected)) }}</div>
      <div class="mt-1 text-gray-300">{{ utcRange(selected.start) }}</div>
      <dl class="mt-2 grid grid-cols-2 gap-x-4 gap-y-1 tabular-nums">
        <div v-for="key in columns" :key="key" class="flex justify-between gap-2"><dt>{{ text(key) }}</dt><dd>{{ selected[key] }}</dd></div>
      </dl>
    </div>
  </Teleport>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, ref, useId } from 'vue'
import { useI18n } from 'vue-i18n'
import type { AccountTicketHealth, TicketHealthBucket } from '@/types'

const props = defineProps<{ health?: AccountTicketHealth; unavailable?: boolean }>()
const { t } = useI18n()
const text = (key: string, params: Record<string, unknown> = {}) => t('admin.accounts.ticketHealth.' + key, params)
const columns = ['issued', 'stable', 'anomaly', 'unknown'] as const
const tooltipId = useId()
const activeStart = ref('')
const selected = computed(() => props.unavailable ? undefined : props.health?.buckets.find(b => b.start === activeStart.value))
const above = ref(true)
const position = ref<Record<string, string>>({})
let anchor: HTMLElement | null = null

function kind(b: TicketHealthBucket) {
  return b.anomaly > 0 ? 'anomaly' : b.stable > 0 ? 'stable' : b.unknown > 0 ? 'unknown' : b.issued > 0 ? 'issued' : 'empty'
}
function utcRange(start: string) {
  const from = new Date(start)
  const to = new Date(from.getTime() + 3_600_000)
  const stamp = (d: Date) => d.toISOString().slice(0, 16).replace('T', ' ')
  const end = from.getUTCDate() === to.getUTCDate() ? stamp(to).slice(11) : stamp(to)
  return `${stamp(from)}–${end} UTC`
}
function outside(event: PointerEvent) {
  if (!(event.target instanceof Node) || !anchor?.contains(event.target)) hide()
}
function show(bucket: TicketHealthBucket, event: Event) {
  const target = event.currentTarget
  if (!(target instanceof HTMLElement)) return
  anchor = target
  const rect = anchor.getBoundingClientRect()
  const width = Math.min(250, window.innerWidth - 16)
  const center = rect.left + rect.width / 2
  const left = Math.max(8, Math.min(center - width / 2, window.innerWidth - width - 8))
  above.value = rect.top >= 122 || window.innerHeight - rect.bottom < rect.top
  position.value = { width: `${width}px`, left: `${left}px`, top: `${above.value ? rect.top - 7 : rect.bottom + 7}px`, '--tip-arrow': `${Math.max(8, Math.min(width - 8, center - left))}px` }
  activeStart.value = bucket.start
  document.addEventListener('pointerdown', outside, true)
  window.addEventListener('scroll', hide, true)
  window.addEventListener('resize', hide)
}
function leave(bucket: TicketHealthBucket, event: Event) {
  if (bucket.start === activeStart.value && document.activeElement !== event.currentTarget) hide()
}
function hide() {
  activeStart.value = ''
  anchor = null
  document.removeEventListener('pointerdown', outside, true)
  window.removeEventListener('scroll', hide, true)
  window.removeEventListener('resize', hide)
}
onBeforeUnmount(hide)
</script>

<style scoped>
.ticket-hour { display: inline-grid; place-items: center; width: 14px; height: 28px; border-radius: 3px; }
.ticket-hour:focus-visible { outline: 2px solid currentColor; outline-offset: -1px; }
.ticket-hour-mark { width: 8px; height: 22px; border-radius: 2px; background: #a5abb4; }
.ticket-hour-mark[data-kind='anomaly'] { background: #e05252; }
.ticket-hour-mark[data-kind='stable'] { background: #22aa70; }
.ticket-hour-mark[data-kind='issued'], .ticket-hour-mark[data-kind='unknown'] { background: #e8ae38; }
.ticket-hour-tip { position: fixed; z-index: 9999; pointer-events: none; border-radius: 6px; background: #20242b; color: #fff; padding: 9px 12px; font-size: 12px; line-height: 1.4; box-shadow: 0 3px 12px #0003; }
.ticket-hour-tip[data-side='above'] { transform: translateY(-100%); }
.ticket-hour-tip::after { content: ''; position: absolute; left: var(--tip-arrow); width: 8px; height: 8px; background: #20242b; transform: translateX(-50%) rotate(45deg); }
.ticket-hour-tip[data-side='above']::after { bottom: -4px; }
.ticket-hour-tip[data-side='below']::after { top: -4px; }
</style>
