<template>
  <section aria-labelledby="desk-platform-title" class="space-y-4 border-b border-gray-200 pb-5 dark:border-dark-700">
    <header class="flex flex-wrap items-center justify-between gap-2">
      <div>
        <h3 id="desk-platform-title" class="font-semibold text-gray-900 dark:text-white">{{ t.title }}</h3>
        <p class="mt-1 text-sm text-gray-500 dark:text-gray-400">{{ t.hint }}</p>
      </div>
      <button type="button" class="btn btn-secondary btn-sm" :disabled="loading" @click="load">
        <Icon name="refresh" size="xs" />{{ t.reload }}
      </button>
    </header>

    <p v-if="loading" role="status" class="text-sm text-gray-500">{{ t.loading }}</p>
    <p v-else-if="loadError" role="alert" class="text-sm text-red-600 dark:text-red-400">{{ t.loadError }}</p>

    <form v-if="!credentials.length" class="grid max-w-2xl gap-3" autocomplete="off" @submit.prevent="save">
      <label class="block">
        <span class="input-label">{{ t.keyLabel }}</span>
        <input v-model.trim="label" class="input" maxlength="128" required />
      </label>
      <label class="block">
        <span class="input-label">{{ t.adminKey }}</span>
        <input v-model="adminKey" type="password" class="input" autocomplete="new-password" spellcheck="false"
          placeholder="sk-admin-..." required />
        <span class="mt-1 block text-xs text-gray-500 dark:text-gray-400">{{ t.adminKeyHint }}</span>
      </label>
      <div>
        <button type="submit" class="btn btn-primary" :disabled="saving || !label || !adminKey">{{ saving ? t.saving : t.verifySave }}</button>
      </div>
    </form>

    <ul v-else class="space-y-3">
      <li v-for="cred in credentials" :key="cred.id" class="rounded-lg border border-gray-200 p-3 dark:border-dark-600">
        <div class="flex flex-wrap items-center justify-between gap-2">
          <div class="min-w-0">
            <p class="font-medium text-gray-900 dark:text-white">{{ cred.label }}</p>
            <p class="text-xs text-gray-500 dark:text-gray-400">{{ cred.redacted_value }} · {{ t.verified }} {{ date(cred.verified_at) }}</p>
          </div>
          <div class="flex flex-wrap gap-2">
            <button type="button" class="btn btn-secondary btn-sm" :disabled="busy" @click="sync(cred)">{{ t.syncProjects }}</button>
            <button type="button" class="btn btn-secondary btn-sm" :disabled="busy" @click="remove(cred)">{{ t.remove }}</button>
          </div>
        </div>
        <p v-if="!cred.projects.length" class="mt-2 text-sm text-gray-500">{{ t.noProjects }}</p>
        <form v-else class="mt-3 flex flex-wrap items-end gap-2" @submit.prevent="createKey(cred)">
          <label class="block">
            <span class="input-label">{{ t.project }}</span>
            <select v-model="projectChoice[cred.id]" class="input">
              <option v-for="p in cred.projects" :key="p" :value="p">{{ p }}</option>
            </select>
          </label>
          <label class="block">
            <span class="input-label">{{ t.keyName }}</span>
            <input v-model.trim="keyName[cred.id]" class="input" maxlength="64" required placeholder="desk-key-1" />
          </label>
          <button type="submit" class="btn btn-primary btn-sm" :disabled="busy || !projectChoice[cred.id] || !keyName[cred.id]">
            {{ t.createKey }}
          </button>
        </form>
      </li>
    </ul>

    <p v-if="message" role="status" class="text-sm text-green-700 dark:text-green-400">{{ message }}</p>
    <p v-if="problem" role="alert" class="text-sm text-red-600 dark:text-red-400">{{ problem }}</p>

    <div v-if="lastPlaintext" class="rounded-lg border border-amber-300 bg-amber-50 p-3 text-sm dark:border-amber-700 dark:bg-amber-900/20">
      <p class="font-medium">{{ t.plaintextOnce }}</p>
      <code class="mt-1 block select-all break-all">{{ lastPlaintext }}</code>
      <button type="button" class="btn btn-secondary btn-sm mt-2" @click="lastPlaintext = ''">{{ t.dismiss }}</button>
    </div>

    <div v-if="keys.length" class="overflow-x-auto">
      <table class="table">
        <caption class="sr-only">{{ t.createdKeys }}</caption>
        <thead><tr>
          <th v-for="h in [t.project, t.keyName, t.keyColumn, t.created]" :key="h" scope="col">{{ h }}</th>
        </tr></thead>
        <tbody><tr v-for="k in keys" :key="k.id">
          <td class="font-mono text-xs">{{ k.project_id }}</td>
          <td>{{ k.name }}</td>
          <td class="font-mono text-xs">{{ k.redacted_value }}</td>
          <td class="tabular-nums">{{ date(k.created_at) }}</td>
        </tr></tbody>
      </table>
    </div>
  </section>
</template>

<script setup lang="ts">
import { computed, onMounted, reactive, ref, shallowRef } from 'vue'
import { useI18n } from 'vue-i18n'
import Icon from '@/components/icons/Icon.vue'
import { accountDeskPlatform, type PlatformCredential, type ProjectKey } from '@/api/admin/accountDeskPlatform'

const { locale } = useI18n()
const zh = {
  title: 'OpenAI 平台凭据与 API Key',
  hint: '用组织 Admin Key 创建项目密钥。Admin Key 只在上方验证一次，之后仅显示脱敏值；新建密钥的完整值只显示一次。',
  reload: '刷新', loading: '正在读取…', loadError: '无法读取平台凭据，请重试。',
  keyLabel: '凭据名称', adminKey: 'Admin Key', adminKeyHint: '以 sk-admin- 开头，需组织 Owner 权限。仅用于验证与创建项目密钥。',
  saving: '验证中…', verifySave: '验证并保存', verified: '已验证',
  syncProjects: '同步项目', remove: '删除', noProjects: '尚未同步到项目，先点“同步项目”。',
  project: '项目', keyName: '密钥名称', createKey: '创建密钥',
  plaintextOnce: '完整密钥仅显示一次，请立即复制保存：', dismiss: '我已保存',
  createdKeys: '已创建的项目密钥', keyColumn: '密钥', created: '创建时间',
  saved: 'Admin Key 已验证并保存。', removed: '已删除本地记录（未在 OpenAI 撤销）。',
  synced: '项目已同步。', created2: '已创建 1 个项目密钥。',
  failed: '操作失败，请检查 Admin Key 权限后重试。'
}
const en = {
  title: 'OpenAI platform credential and API keys',
  hint: 'Use an organization Admin Key to create project keys. The Admin Key is verified once and then only its redacted form is kept; a new key value is shown once.',
  reload: 'Reload', loading: 'Loading…', loadError: 'Could not load platform credentials.',
  keyLabel: 'Credential label', adminKey: 'Admin Key', adminKeyHint: 'Starts with sk-admin- and needs Organization Owner rights. Used only for verification and key creation.',
  saving: 'Verifying…', verifySave: 'Verify and save', verified: 'verified',
  syncProjects: 'Sync projects', remove: 'Remove', noProjects: 'No projects yet — sync them first.',
  project: 'Project', keyName: 'Key name', createKey: 'Create key',
  plaintextOnce: 'The full key is shown once. Copy it now:', dismiss: 'Saved it',
  createdKeys: 'Created project keys', keyColumn: 'Key', created: 'Created',
  saved: 'Admin Key verified and saved.', removed: 'Local record removed (not revoked upstream).',
  synced: 'Projects synced.', created2: 'Created one project key.',
  failed: 'Request failed. Check the Admin Key permissions and retry.'
}
const t = computed(() => (locale.value === 'zh' ? zh : en))

const credentials = shallowRef<PlatformCredential[]>([])
const keys = shallowRef<ProjectKey[]>([])
const loading = ref(true), loadError = ref(false), saving = ref(false), busy = ref(false)
const label = ref(''), adminKey = ref('')
const message = ref(''), problem = ref('')
const lastPlaintext = ref('')
const projectChoice = reactive<Record<number, string>>({})
const keyName = reactive<Record<number, string>>({})

function date(value: string | null) {
  if (!value) return '—'
  const d = new Date(value)
  return Number.isFinite(d.getTime()) ? d.toLocaleString(locale.value) : '—'
}
function clearFeedback() { message.value = ''; problem.value = '' }

async function load() {
  loading.value = true; loadError.value = false
  try {
    const data = await accountDeskPlatform.list()
    credentials.value = data.credentials
    keys.value = data.keys
    for (const c of data.credentials) {
      if (!projectChoice[c.id]) projectChoice[c.id] = c.projects[0] ?? ''
      if (!keyName[c.id]) keyName[c.id] = 'desk-key'
    }
  } catch { loadError.value = true }
  finally { loading.value = false }
}

async function save() {
  if (saving.value) return
  clearFeedback(); saving.value = true
  try {
    // The plaintext key is never stored in component state beyond this call.
    const cred = await accountDeskPlatform.saveCredential(label.value, adminKey.value)
    adminKey.value = ''
    label.value = ''
    credentials.value = [cred, ...credentials.value]
    projectChoice[cred.id] = ''
    keyName[cred.id] = 'desk-key'
    message.value = t.value.saved
  } catch { adminKey.value = ''; problem.value = t.value.failed }
  finally { saving.value = false }
}

async function sync(cred: PlatformCredential) {
  if (busy.value) return
  clearFeedback(); busy.value = true
  try {
    const updated = await accountDeskPlatform.syncProjects(cred.id)
    credentials.value = credentials.value.map(c => (c.id === updated.id ? updated : c))
    if (!projectChoice[updated.id] || !updated.projects.includes(projectChoice[updated.id])) {
      projectChoice[updated.id] = updated.projects[0] ?? ''
    }
    message.value = t.value.synced
  } catch { problem.value = t.value.failed }
  finally { busy.value = false }
}

async function remove(cred: PlatformCredential) {
  if (busy.value) return
  clearFeedback(); busy.value = true
  try {
    await accountDeskPlatform.deleteCredential(cred.id)
    credentials.value = credentials.value.filter(c => c.id !== cred.id)
    keys.value = keys.value.filter(k => k.credential_id !== cred.id)
    message.value = t.value.removed
  } catch { problem.value = t.value.failed }
  finally { busy.value = false }
}

async function createKey(cred: PlatformCredential) {
  const project = projectChoice[cred.id]
  const name = keyName[cred.id]
  if (busy.value || !project || !name) return
  clearFeedback(); busy.value = true
  try {
    const result = await accountDeskPlatform.createKey(cred.id, project, name)
    keys.value = [result.key, ...keys.value]
    lastPlaintext.value = result.plaintext_once
    keyName[cred.id] = 'desk-key'
    message.value = t.value.created2
  } catch { problem.value = t.value.failed }
  finally { busy.value = false }
}

onMounted(load)
defineExpose({ load })
</script>
