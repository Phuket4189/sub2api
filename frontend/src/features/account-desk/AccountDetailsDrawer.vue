<template>
  <Teleport to="body">
    <div ref="overlay" class="fixed inset-0 z-50 bg-black/40 backdrop-blur-sm" data-desk-drawer-backdrop @click.self="close">
      <section ref="panel" role="dialog" aria-modal="true" :aria-labelledby="headingId" :aria-busy="busy || undefined"
        tabindex="-1" class="absolute inset-y-0 right-0 flex h-full w-full max-w-[680px] flex-col border-l border-gray-200 bg-white text-gray-900 shadow-2xl dark:border-dark-700 dark:bg-dark-900 dark:text-dark-100" data-desk-drawer>
        <header class="flex shrink-0 items-center justify-between gap-4 border-b border-gray-200 px-6 py-5 dark:border-dark-700">
          <h3 :id="headingId" class="min-w-0 break-words text-lg font-semibold">{{ title }}</h3>
          <button ref="closeButton" type="button" class="btn btn-ghost btn-sm shrink-0" :aria-label="closeLabel" :disabled="busy" @click="close"><Icon name="x" size="md" /></button>
        </header>
        <div class="min-h-0 flex-1 overflow-y-auto overscroll-contain p-6" data-desk-drawer-body><slot /></div>
        <footer class="flex shrink-0 flex-wrap justify-end gap-2 border-t border-gray-200 bg-white px-6 py-4 dark:border-dark-700 dark:bg-dark-900" data-desk-drawer-footer><slot name="footer" :close="close" /></footer>
      </section>
    </div>
  </Teleport>
</template>

<script setup lang="ts">
import { nextTick, onBeforeUnmount, onMounted, ref, useId } from 'vue'
import Icon from '@/components/icons/Icon.vue'

const props = defineProps<{ title: string; closeLabel: string; busy: boolean }>()
const emit = defineEmits<{ close: [] }>()
const headingId = `desk-details-${useId()}`
const overlay = ref<HTMLElement | null>(null), panel = ref<HTMLElement | null>(null), closeButton = ref<HTMLButtonElement | null>(null)
const previousFocus = document.activeElement instanceof HTMLElement ? document.activeElement : null
let oldOverflow = '', oldPadding = '', disposed = false
const inerted: Array<{ element: HTMLElement; value: string | null }> = []
function close() { if (!props.busy) emit('close') }
function focusable() {
  return Array.from(panel.value?.querySelectorAll<HTMLElement>('button, a[href], input, select, textarea, summary, [tabindex]') ?? [])
    .filter(el => el.tabIndex >= 0 && !el.matches(':disabled, [hidden], [aria-hidden="true"]') && !el.closest('[inert], [hidden]') &&
      (!el.closest('details:not([open])') || el.tagName === 'SUMMARY'))
}
function containFocus(event: FocusEvent) {
  if (panel.value && !panel.value.contains(event.target as Node)) (focusable()[0] ?? panel.value).focus()
}
function keydown(event: KeyboardEvent) {
  if (event.key === 'Escape') { event.preventDefault(); event.stopImmediatePropagation(); close(); return }
  if (event.key !== 'Tab') return
  const elements = focusable(), first = elements[0], last = elements[elements.length - 1]
  if (!first) { event.preventDefault(); panel.value?.focus(); return }
  if (event.shiftKey && (document.activeElement === first || document.activeElement === panel.value)) {
    event.preventDefault(); last.focus()
  } else if (!event.shiftKey && (document.activeElement === last || document.activeElement === panel.value)) {
    event.preventDefault(); first.focus()
  }
}
onMounted(async () => {
  oldOverflow = document.body.style.overflow
  oldPadding = document.body.style.paddingRight
  const gap = window.innerWidth - document.documentElement.clientWidth
  document.body.style.overflow = 'hidden'
  if (document.documentElement.clientWidth > 0 && gap > 0) document.body.style.paddingRight = `${parseFloat(getComputedStyle(document.body).paddingRight || '0') + gap}px`
  // Hide the background from keyboard and assistive technology while preserving
  // any pre-existing inert attribute owned by another component.
  for (const element of Array.from(document.body.children)) {
    if (element instanceof HTMLElement && !element.contains(overlay.value) && !['SCRIPT', 'STYLE'].includes(element.tagName)) {
      inerted.push({ element, value: element.getAttribute('inert') }); element.setAttribute('inert', '')
    }
  }
  document.addEventListener('keydown', keydown, true)
  document.addEventListener('focusin', containFocus, true)
  await nextTick()
  if (!disposed) (closeButton.value ?? panel.value)?.focus()
})
onBeforeUnmount(() => {
  disposed = true
  document.removeEventListener('keydown', keydown, true)
  document.removeEventListener('focusin', containFocus, true)
  for (const { element, value } of inerted) { if (value === null) element.removeAttribute('inert'); else element.setAttribute('inert', value) }
  document.body.style.overflow = oldOverflow
  document.body.style.paddingRight = oldPadding
  if (previousFocus?.isConnected) previousFocus.focus()
})
</script>
