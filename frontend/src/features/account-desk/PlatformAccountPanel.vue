<template>
  <section class="space-y-3 border-t border-gray-200 pt-5 dark:border-dark-700" :aria-label="m.title" data-platform-account>
    <h4 class="font-semibold">{{ m.title }}</h4>
    <p class="text-sm text-gray-500 dark:text-gray-400">{{ m.hint }}</p>
    <p :role="state?.uncertainCreation ? 'alert' : 'status'" class="text-sm font-medium" data-platform-status>{{ state?.uncertainCreation ? m.uncertain : snapshot ? states[snapshot.status] : m.unknown }}</p>
    <p v-if="message" role="status" class="text-sm text-gray-500">{{ message }}</p>
    <p v-if="state?.failed && !state.uncertainCreation" role="alert" class="text-sm text-red-600 dark:text-red-400">{{ m.failure }}</p>
    <AuditFeed v-if="snapshot?.job_id" mode="summary" :intake-id="recordId" :job-id="snapshot.job_id" :shown-status="state?.uncertainCreation ? undefined : snapshot.status" :shown-code="snapshot.message_code" :locked="locked" />
    <p v-if="snapshot?.status === 'challenge_required'" class="text-sm text-amber-700 dark:text-amber-400">{{ m.challenge }}</p>
    <div class="flex flex-wrap gap-2">
      <button type="button" class="btn btn-secondary btn-sm" :disabled="locked || !mayLogin" @click="controller.login(recordId)" data-platform-login>{{ m.login }}</button>
      <button type="button" class="btn btn-secondary btn-sm" :disabled="locked || state?.busy || state?.reading" @click="controller.read(recordId, true)" data-platform-read>{{ state?.reading ? m.loading : m.refresh }}</button>
      <button v-if="active" type="button" class="btn btn-secondary btn-sm" :disabled="locked || state?.busy || state?.uncertainCreation || snapshot?.status === 'creating_admin_key' || state?.pollingPaused" @click="cancel" data-platform-cancel>{{ m.cancel }}</button>
    </div>
    <p v-if="active" class="text-xs text-gray-500">{{ state?.pollingPaused ? m.cancelled : m.closeHint }}</p>
    <dl v-if="snapshot?.organization_id" class="grid gap-3 text-sm sm:grid-cols-2">
      <div><dt class="text-gray-500">{{ m.org }}</dt><dd class="break-all font-mono">{{ snapshot.organization_id }}</dd></div>
      <div><dt class="text-gray-500">{{ m.role }}</dt><dd>{{ snapshot.organization_role || '—' }}</dd></div>
    </dl>
    <form v-if="needsCode" class="space-y-2" autocomplete="off" @submit.prevent="verify">
      <label class="block"><span class="input-label">{{ snapshot?.verification_kind === 'email' ? m.verifyEmail : m.verifyTotp }}</span>
        <input v-model="code" type="password" class="input" autocomplete="off" inputmode="numeric" maxlength="16" spellcheck="false" :disabled="locked || state?.busy" data-platform-code />
      </label>
      <p class="text-xs text-gray-500">{{ m.verifyHint }}</p>
      <p v-if="codeError" role="alert" class="text-sm text-red-600">{{ m.codeError }}</p>
      <button type="submit" class="btn btn-primary btn-sm" :disabled="locked || state?.busy || !code.trim()">{{ m.submitCode }}</button>
    </form>
    <div class="space-y-3 rounded-lg border border-gray-200 p-3 dark:border-dark-700">
      <h5 class="font-medium">{{ m.create }}</h5>
      <p v-if="snapshot?.has_admin_key" class="text-sm">{{ m.owned }} · {{ snapshot.admin_key_count }}</p>
      <p v-else-if="!mayCreate && !state?.uncertainCreation" class="text-sm text-gray-500">{{ snapshot?.status === 'outcome_unknown' ? m.uncertain : m.unavailable }}</p>
      <form v-if="mayCreate" class="space-y-3" autocomplete="off" @submit.prevent="reviewOrCreate">
        <p class="text-sm text-gray-500">{{ m.createHint }}</p>
        <label class="block"><span class="input-label">{{ m.org }}</span><input ref="organizationInput" v-model="organization" type="text" class="input" maxlength="128" :readonly="reviewing" :disabled="locked" spellcheck="false" data-platform-org required /></label>
        <label class="block"><span class="input-label">{{ m.keyName }}</span><input v-model="name" type="text" class="input" maxlength="64" :readonly="reviewing" :disabled="locked" data-platform-name required /></label>
        <p v-if="formError" role="alert" class="text-sm text-red-600">{{ organization && organization !== snapshot?.organization_id ? m.mismatch : m.formError }}</p>
        <p v-if="reviewing" role="status" class="break-all text-sm font-medium">{{ m.confirm }}：{{ organization }} · {{ name }}</p>
        <div class="flex flex-wrap gap-2">
          <button type="submit" class="btn btn-primary btn-sm" :disabled="locked || !validCreate" data-platform-create>{{ reviewing ? m.confirm : m.review }}</button>
          <button v-if="reviewing" type="button" class="btn btn-secondary btn-sm" @click="reviewing = false">{{ m.abort }}</button>
        </div>
      </form>
      <button v-else type="button" class="btn btn-secondary btn-sm" disabled :title="m.unavailable" data-platform-create>{{ m.create }}</button>
    </div>
  </section>
</template>
<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import AuditFeed from './AuditFeed.vue'
import { platformActive, platformMayCreate, platformMayLogin, type PlatformController } from './usePlatformOperations'
import { platformLabels, platformMessageLabels, platformStateLabels } from './platformLabels'
const props = defineProps<{ recordId: number; controller: PlatformController; locked?: boolean; focusCreate?: boolean }>()
const { locale } = useI18n(), language = computed(() => locale.value === 'zh' ? 'zh' : 'en')
const m = computed(() => platformLabels[language.value]), states = computed(() => platformStateLabels[language.value])
const state = computed(() => props.controller.get(props.recordId)), snapshot = computed(() => state.value?.snapshot)
const message = computed(() => platformMessageLabels[language.value][snapshot.value?.message_code ?? ''] ?? '')
const active = computed(() => platformActive(snapshot.value)), mayCreate = computed(() => platformMayCreate(state.value)), mayLogin = computed(() => platformMayLogin(state.value))
const needsCode = computed(() => snapshot.value?.status === 'awaiting_verification' && ['email', 'totp', 'one_time_code'].includes(snapshot.value.verification_kind ?? '') && !state.value?.pollingPaused)
const code = ref(''), organization = ref(''), name = ref(''), reviewing = ref(false), codeError = ref(false), formError = ref(false)
const organizationInput = ref<HTMLInputElement | null>(null)
const validCreate = computed(() => mayCreate.value && organization.value === snapshot.value?.organization_id && /^[A-Za-z0-9][A-Za-z0-9 ._-]{0,63}$/.test(name.value))
watch([() => props.recordId, () => snapshot.value?.job_id, () => snapshot.value?.status, () => snapshot.value?.organization_id], () => {
  code.value = ''; codeError.value = false; reviewing.value = false; formError.value = false
})
watch(() => props.recordId, () => { organization.value = ''; name.value = '' })
watch(() => props.focusCreate && mayCreate.value, async focus => { if (focus) { await nextTick(); organizationInput.value?.focus() } }, { immediate: true })
function verify() {
  const value = code.value.trim(); code.value = ''; codeError.value = false
  if (!needsCode.value || props.locked || state.value?.busy) return
  if (!/^[0-9]{6,8}$/.test(value)) { codeError.value = true; return }
  void props.controller.verify(props.recordId, value)
}
function cancel() { code.value = ''; reviewing.value = false; void props.controller.cancel(props.recordId) }
function reviewOrCreate() {
  if (props.locked || !mayCreate.value || !validCreate.value) { formError.value = true; return }
  formError.value = false
  if (!reviewing.value) { reviewing.value = true; return }
  reviewing.value = false
  void props.controller.create(props.recordId, organization.value, name.value)
}
onBeforeUnmount(() => { code.value = ''; organization.value = ''; name.value = '' })
</script>
