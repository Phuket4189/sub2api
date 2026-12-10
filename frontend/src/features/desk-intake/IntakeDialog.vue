<template>
  <BaseDialog :show="true" :title="m.title" width="wide" :show-close-button="!saving" :close-on-escape="!saving" @close="close">
    <div class="min-w-0 space-y-4">
      <p v-if="receipt" role="status" class="text-sm font-medium text-gray-900 dark:text-white">
        {{ m.inserted }}: {{ receipt.inserted }} · {{ m.skipped }}: {{ receipt.skipped }}
      </p>
      <div v-else-if="!preview.length" class="min-w-0">
        <label for="intake-text" class="input-label">{{ m.paste }}</label>
        <textarea id="intake-text" ref="field" rows="8" class="input block max-h-[55vh] w-full min-w-0 resize-y font-mono text-sm"
          :placeholder="exampleRecords" autocomplete="off" autocapitalize="none" autocorrect="off" :spellcheck="false"
          translate="no" aria-describedby="intake-format" @input="typed" />
        <p id="intake-format" class="mt-2 text-sm text-gray-600 dark:text-gray-300">{{ m.format }}</p>
        <details class="mt-1 text-sm text-gray-600 dark:text-gray-300">
          <summary class="w-fit cursor-pointer">{{ m.rules }}</summary>
          <p class="mt-1">{{ m.quoting }}</p>
        </details>
        <input ref="fileInput" type="file" class="hidden" accept=".txt,text/plain" @change="fileChanged" />
        <button type="button" class="btn btn-secondary btn-sm mt-3" @click="fileInput?.click()">
          <Icon name="upload" size="xs" />{{ m.file }}
        </button>
      </div>
      <section v-else aria-labelledby="intake-review">
        <h4 id="intake-review" class="font-semibold text-gray-900 dark:text-white">{{ m.review }} ({{ preview.length }})</h4>
        <p class="my-2 text-sm text-gray-500 dark:text-gray-400">{{ m.saveHint }}</p>
        <div class="max-h-72 overflow-auto">
          <table class="table"><caption class="sr-only">{{ m.review }}</caption>
            <thead><tr><th v-for="col in [m.account, m.password, m.factor, m.mailbox, m.note]" :key="col" scope="col">{{ col }}</th></tr></thead>
            <tbody><tr v-for="(row, i) in preview" :key="i">
              <td class="break-all">{{ row.account }}</td><td>{{ m.filled }}</td><td>{{ m.filled }}</td>
              <td>{{ row.hasMailbox ? m.filled : '—' }}</td><td class="break-words">{{ row.note || '—' }}</td>
            </tr></tbody>
          </table>
        </div>
      </section>
      <p v-if="problem" role="alert" class="text-sm text-red-600 dark:text-red-400">{{ m[problem] }} <span v-if="line">{{ m.line }}{{ line }}</span></p>
    </div>
    <template #footer>
      <button v-if="receipt" type="button" class="btn btn-primary" @click="close">{{ m.back }}</button>
      <template v-else>
        <button type="button" class="btn btn-secondary" :disabled="saving" @click="close">{{ hasInput || preview.length ? m.discard : m.close }}</button>
        <button v-if="preview.length" type="button" class="btn btn-primary" :disabled="saving" @click="save">{{ saving ? m.busy : m.confirm }}</button>
        <button v-else type="button" class="btn btn-primary" :disabled="!hasInput" @click="prepare">{{ m.preview }}</button>
      </template>
    </template>
  </BaseDialog>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, ref, shallowRef } from 'vue'
import { useI18n } from 'vue-i18n'
import BaseDialog from '@/components/common/BaseDialog.vue'
import Icon from '@/components/icons/Icon.vue'
import { isStepUpBlocked } from '@/composables/useStepUp'
import { intakeApi } from './api'
import { inputLimit, IntakeFormatError, parseIntake, previewIntake, type IntakeItem } from './parse'
import { exampleRecords, intakeMessages, type IntakeMessage } from './messages'

const emit = defineEmits<{ close: []; saved: [] }>()
const { locale } = useI18n()
const m = computed(() => intakeMessages[locale.value === 'zh' ? 'zh' : 'en'])
const field = ref<HTMLTextAreaElement | null>(null), fileInput = ref<HTMLInputElement | null>(null)
const hasInput = ref(false), saving = ref(false), line = ref(0)
const preview = shallowRef<ReturnType<typeof previewIntake>>([])
const receipt = ref<{ inserted: number; skipped: number } | null>(null)
const problem = ref<IntakeMessage | null>(null)
let items: IntakeItem[] = [], reader: FileReader | null = null, active = true

function stopRead() {
  if (reader) { reader.onload = reader.onerror = null; reader.abort(); reader = null }
}
function clear() {
  stopRead()
  if (field.value) field.value.value = ''
  items = []; preview.value = []; hasInput.value = false; line.value = 0; problem.value = null
}
function typed() {
  stopRead()
  problem.value = null; line.value = 0
  const length = field.value?.value.length ?? 0
  if (length > inputLimit) { clear(); problem.value = 'invalid'; return }
  hasInput.value = length > 0
}
function fileChanged(event: Event) {
  const input = event.target as HTMLInputElement, file = input.files?.[0]
  input.value = ''
  if (!file) return
  clear()
  if (file.size > inputLimit) { problem.value = 'invalid'; return }
  const r = new FileReader(); reader = r
  r.onload = () => {
    reader = null
    if (field.value) { field.value.value = String(r.result); typed() }
  }
  r.onerror = () => { problem.value = 'invalid'; reader = null }
  r.readAsText(file, 'UTF-8')
}
function prepare() {
  const text = field.value?.value ?? ''
  clear()
  try { items = parseIntake(text); preview.value = previewIntake(items) }
  catch (err) { problem.value = 'invalid'; line.value = err instanceof IntakeFormatError ? err.line : 0 }
}
function close() { if (!saving.value) { clear(); emit('close') } }
async function save() {
  if (saving.value || !items.length) return
  saving.value = true
  try {
    const result = await intakeApi.save(items)
    clear()
    if (active) { receipt.value = result; emit('saved') }
  } catch (err) {
    clear()
    if (active) problem.value = isStepUpBlocked(err) ? 'blocked' : 'failed'
  } finally { saving.value = false }
}
onBeforeUnmount(() => { active = false; clear() })
</script>
