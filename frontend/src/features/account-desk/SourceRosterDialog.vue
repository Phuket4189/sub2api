<template>
  <BaseDialog :show="true" :title="m.fromRoster" @close="close">
    <div class="space-y-4">
      <div class="space-y-2 text-sm text-gray-600 dark:text-gray-300">
        <p>{{ m.rosterHint }}</p>
        <a href="https://admin.pukitcore.com" target="_blank" rel="noopener noreferrer" referrerpolicy="no-referrer"
          class="inline-flex items-center gap-1 text-primary-600 underline dark:text-primary-400">
          admin.pukitcore.com <Icon name="externalLink" size="xs" />
        </a>
      </div>
      <div>
        <label for="desk-roster-file" class="input-label">{{ m.rosterFile }}</label>
        <input id="desk-roster-file" type="file" accept=".json,application/json" class="input" @change="loadFile" />
      </div>
      <p v-if="busy" role="status">{{ m.pending }}</p>
      <p v-if="error" role="alert" class="text-sm text-red-600 dark:text-red-400">{{ m[error] }}</p>
      <template v-if="loaded">
        <div>
          <label for="desk-roster-search" class="input-label">{{ m.rosterSearch }}</label>
          <input id="desk-roster-search" v-model="search" type="search" autocomplete="off" class="input" @input="page = 0" />
        </div>
        <p v-if="!filtered.length" role="status" class="text-sm text-gray-500">{{ m.rosterEmpty }}</p>
        <ul v-else class="max-h-64 divide-y divide-gray-100 overflow-auto dark:divide-dark-700">
          <li v-for="email in visible" :key="email" class="flex flex-wrap items-center justify-between gap-2 py-2 text-sm">
            <span class="break-all">{{ email }}</span>
            <button type="button" class="btn btn-secondary btn-sm" :aria-label="`${m.rosterSelect}: ${email}`" @click="select(email)">{{ m.rosterSelect }}</button>
          </li>
        </ul>
        <div v-if="filtered.length" class="flex items-center justify-end gap-2 text-sm">
          <span>{{ page * pageSize + 1 }}–{{ Math.min((page + 1) * pageSize, filtered.length) }} / {{ filtered.length }}</span>
          <button type="button" :aria-label="m.rosterPrevious" :disabled="page === 0" class="btn btn-secondary btn-sm" @click="page--"><Icon name="chevronLeft" size="xs" /></button>
          <button type="button" :aria-label="m.rosterNext" :disabled="(page + 1) * pageSize >= filtered.length" class="btn btn-secondary btn-sm" @click="page++"><Icon name="chevronRight" size="xs" /></button>
        </div>
      </template>
    </div>
    <template #footer><button type="button" class="btn btn-secondary" @click="close">{{ m.cancel }}</button></template>
  </BaseDialog>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, ref, shallowRef } from 'vue'
import { useI18n } from 'vue-i18n'
import BaseDialog from '@/components/common/BaseDialog.vue'
import Icon from '@/components/icons/Icon.vue'
import { messages, type DeskMessage } from './messages'
import { parseRoster, rosterByteLimit } from './sourceRoster'

const emit = defineEmits<{ close: []; select: [email: string] }>()
const { locale } = useI18n()
const m = computed(() => messages[locale.value === 'zh' ? 'zh' : 'en'])
const emails = shallowRef<string[]>([])
const error = ref<DeskMessage | null>(null)
const busy = ref(false)
const loaded = ref(false)
const search = ref('')
const page = ref(0)
const pageSize = 20
const filtered = computed(() => {
  const query = search.value.trim().toLowerCase()
  return query ? emails.value.filter(email => email.toLowerCase().includes(query)) : emails.value
})
const visible = computed(() => filtered.value.slice(page.value * pageSize, (page.value + 1) * pageSize))
let reader: FileReader | null = null

function reset() {
  if (reader) { reader.onload = null; reader.onerror = null; reader.abort(); reader = null }
  emails.value = []; search.value = ''; page.value = 0; loaded.value = false; busy.value = false; error.value = null
}
function close() { reset(); emit('close') }
function select(email: string) { reset(); emit('select', email) }
onBeforeUnmount(reset)

function loadFile(event: Event) {
  reset()
  const input = event.target as HTMLInputElement
  const file = input.files?.[0]
  input.value = ''
  if (!file) return
  if (file.size > rosterByteLimit) { error.value = 'rosterSize'; return }
  busy.value = true
  const current = new FileReader()
  reader = current
  current.onload = () => {
    try { emails.value = parseRoster(String(current.result)); loaded.value = true }
    catch { error.value = 'rosterInvalid' }
    finally { busy.value = false; reader = null }
  }
  current.onerror = () => { error.value = 'rosterInvalid'; busy.value = false; reader = null }
  current.readAsText(file, 'utf-8')
}
</script>
