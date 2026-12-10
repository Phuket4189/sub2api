<template>
  <component :is="inline ? InlineFrame : BaseDialog" :show="true" :title="row ? m.reauthorize : m.authorize" :show-close-button="!busy"
    :close-on-escape="!busy" @close="close">
    <form id="desk-authorization" autocomplete="off" class="space-y-4" @submit.prevent="submit">
      <div>
        <label for="desk-name" class="input-label">{{ m.name }}</label>
        <input id="desk-name" v-model.trim="name" type="text" class="input" maxlength="128" required
          :readonly="!!row || !!session || busy" />
        <p v-if="name.length > 128" role="alert" class="text-sm text-red-600">{{ m.nameTooLong }}</p>
      </div>
      <template v-if="session">
        <div v-if="supportsReceiver" role="group" :aria-label="m.callback" class="flex flex-wrap gap-2">
          <button v-for="mode in (['automatic', 'manual'] as const)" :key="mode" type="button" class="btn btn-sm"
            :class="manual === (mode === 'manual') ? 'btn-primary' : 'btn-secondary'" :aria-pressed="manual === (mode === 'manual')"
            @click="setMode(mode)">{{ labels[mode] }}</button>
        </div>
        <div v-if="!manual" class="space-y-2 text-sm">
          <p>{{ labels.steps }}</p><code class="select-all break-all">python3 account-desk-receiver.py</code>
          <p>{{ labels.next }}</p>
          <div class="flex flex-wrap gap-2">
            <button type="button" class="btn btn-secondary" :disabled="!!pair" @click="download"><Icon name="download" size="sm" />{{ labels.download }}</button>
            <button type="button" class="btn btn-secondary" :disabled="!pair || !!disconnect" @click="attach">{{ labels.connect }}</button>
          </div>
          <p class="text-xs text-gray-500 dark:text-gray-400">{{ labels.localStop }}</p>
        </div>
        <p v-if="feedback" role="status" class="text-sm">{{ labels[feedback] }}</p>
        <a v-if="manual || feedback === 'ready'" :href="session.href" target="_blank" rel="noopener noreferrer" referrerpolicy="no-referrer"
          class="btn btn-secondary"><Icon name="externalLink" size="sm" />{{ m.link }}</a>
        <div v-if="manual">
          <label for="desk-callback" class="input-label">{{ m.callback }}</label>
          <p id="desk-callback-hint" class="mb-2 text-sm text-gray-500 dark:text-gray-400">{{ m.callbackHint }}</p>
          <input id="desk-callback" v-model="callback" type="password" class="input" autocomplete="off"
            :spellcheck="false" autocapitalize="none" aria-describedby="desk-callback-hint" required :disabled="busy" />
        </div>
      </template>
      <p v-if="!session && feedback" role="status" class="text-sm">{{ labels[feedback] }}</p>
      <p v-if="error" role="alert" class="text-sm text-red-600 dark:text-red-400">{{ m[error] }}</p>
    </form>
    <template #footer>
      <button type="button" class="btn btn-secondary" :disabled="busy" @click="close">{{ m.cancel }}</button>
      <button v-if="!session || manual" type="submit" form="desk-authorization" class="btn btn-primary" :disabled="busy || !name || name.length > 128 || (!!session && !callback.trim())">
        {{ busy ? m.pending : session ? m.save : m.start }}
      </button>
    </template>
  </component>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, ref, shallowRef } from 'vue'
import { useI18n } from 'vue-i18n'
import BaseDialog from '@/components/common/BaseDialog.vue'
import Icon from '@/components/icons/Icon.vue'
import { accountDesk, type DeskRow } from '@/api/admin/accountDesk'
import { messages, type DeskMessage } from './messages'
import InlineFrame from './consent/InlineFrame.vue'
import { consentLabels } from './consent/labels'
import { DESK, connect, createPairing, currentCallback, helperSource, officialLink, type Pairing } from './consent/session'
import { StepUpCancelledError } from '@/composables/useStepUp'
import { sensitiveError, type useDeskStepUp } from './sensitive'

const props = defineProps<{ inline?: boolean; row: DeskRow | null; initialName?: string; expectedEmail?: string; run: ReturnType<typeof useDeskStepUp>['run'] }>()
const emit = defineEmits<{ close: []; saved: [row: DeskRow] }>()
const { locale } = useI18n()
const m = computed(() => messages[locale.value === 'zh' ? 'zh' : 'en'])
const labels = computed(() => consentLabels[locale.value === 'zh' ? 'zh' : 'en'])
const supportsReceiver = window.location.origin === DESK && typeof BroadcastChannel === 'function'
const manual = ref(!supportsReceiver)
const name = ref(props.row?.name ?? props.initialName ?? '')
const callback = ref('')
type Session = { id: string; state: string; href: string; expires: number }
const session = shallowRef<Session | null>(null)
const pair = shallowRef<Pairing | null>(null)
const disconnect = shallowRef<(() => void) | null>(null)
const feedback = ref<'ready' | 'connecting' | 'connection' | 'expired' | 'denied' | null>(null)
const error = ref<DeskMessage | null>(null)
const busy = ref(false)
let active = true
let timer: ReturnType<typeof setTimeout> | undefined
let objectURL = ''

function stopBridge() {
  disconnect.value?.()
  disconnect.value = null
  pair.value = null
  if (objectURL) { URL.revokeObjectURL(objectURL); objectURL = '' }
}
function setMode(mode: 'automatic' | 'manual') {
  if (manual.value === (mode === 'manual')) return
  stopBridge(); callback.value = ''; feedback.value = null; error.value = null
  manual.value = mode === 'manual'
}
function download() {
  const s = session.value
  if (!s || pair.value || !supportsReceiver) return
  try {
    const p = createPairing(s.href, s.expires)
    objectURL = URL.createObjectURL(new Blob([helperSource(p)], { type: 'text/x-python' }))
    const a = document.createElement('a'); a.href = objectURL; a.download = 'account-desk-receiver.py'; a.click()
    pair.value = p
  } catch { stopBridge(); feedback.value = 'connection' }
}
function attach() {
  const s = session.value
  if (!s || !pair.value || disconnect.value) return
  feedback.value = 'connecting'
  try {
    disconnect.value = connect(pair.value, {
      paired: () => { feedback.value = 'ready' },
      ended: reason => {
        disconnect.value = null
        if (reason !== 'connection') clear()
        feedback.value = reason
      },
      finish: (code, state) => { if (session.value === s) void finish(s, code, state) }
    })
  } catch { feedback.value = 'connection' }
}

function clear() {
  clearTimeout(timer); stopBridge(); feedback.value = null; manual.value = !supportsReceiver
  callback.value = ''
  session.value = null
}
function close() {
  if (busy.value) return
  clear()
  emit('close')
}
onBeforeUnmount(() => { active = false; clear() })

async function submit() {
  if (busy.value || !name.value || name.value.length > 128) return
  error.value = null
  const current = session.value
  if (current) {
    if (!manual.value) return
    const returned = currentCallback(callback.value.trim(), current.state)
    callback.value = ''
    if (!returned) { error.value = 'invalidCallback'; return }
    return finish(current, returned.code, returned.state)
  }
  busy.value = true
  feedback.value = null
  try {
    const result = await props.run(() => {
      if (!active) throw new StepUpCancelledError()
      return accountDesk.start(name.value, props.row?.id, props.expectedEmail)
    })
    if (!active) return
    const link = officialLink(result.auth_url)
    if (!link || !result.session_id) { error.value = 'invalidLink'; return }
    session.value = { ...link, id: result.session_id, expires: Date.now() + 600_000 }
    timer = setTimeout(() => { clear(); feedback.value = 'expired' }, 600_000)
  } catch (err) {
    if (active) error.value = sensitiveError(err, 'actionError')
  } finally {
    busy.value = false
  }
}
async function finish(s: Session, code: string, state: string) {
  if (!active || busy.value || s !== session.value || state !== s.state) return
  clear()
  if (Date.now() >= s.expires) { feedback.value = 'expired'; return }
  busy.value = true
  error.value = null
  try {
    const row = await props.run(() => {
      if (!active || Date.now() >= s.expires) throw new StepUpCancelledError()
      return accountDesk.finish(s.id, code, state)
    })
    if (active) emit('saved', row)
  } catch (err) { if (active) error.value = sensitiveError(err, 'finishError') }
  finally { busy.value = false }
}
</script>
