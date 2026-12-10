import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { mount, flushPromises, type DOMWrapper, type VueWrapper } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import AccountDeskView from '@/views/admin/AccountDeskView.vue'
import IntakeDialog from '../IntakeDialog.vue'
import { inputLimit } from '../parse'

const api = vi.hoisted(() => ({ get: vi.fn(), post: vi.fn() }))
const coreStepUp = vi.hoisted(() => vi.fn())
const toast = vi.hoisted(() => vi.fn())
vi.mock('@/api', () => ({ totpAPI: { stepUp: coreStepUp } }))
vi.mock('@/stores', () => ({ useAppStore: () => ({ showError: toast }) }))
vi.mock('@/api/client', () => ({ default: api }))
vi.mock('@/components/layout/AppLayout.vue', () => ({ default: { template: '<main><slot /></main>' } }))
const base = '/admin/account-desk', intake = `${base}/intake`
const secrets = ['Example-Password', 'Opaque-Factor', 'https://mail.example.invalid/private-token']
const line = `LocalUser---${secrets[0]}----${secrets[1]}---${secrets[2]}`
const saved = { id: 7, account: 'FromServer', note: 'Account team', has_mailbox: true, created_at: '2026-01-01T00:00:00Z', oauth_row_id: null,
  admin_note: 'Account team', recharge_cards: null, stock_status: 'in_stock',
  cost_cents: null, revenue_cents: null, quota_5h_percent: null, quota_7d_percent: null,
  quota_checked_at: null, admin_key_count: 0, project_key_count: 0 }
let wrapper: VueWrapper

beforeEach(() => {
  vi.resetAllMocks()
  api.get.mockImplementation(async path => ({ data: path === base ? { items: [] } : { items: [], total: 0 } }))
})
afterEach(() => { wrapper?.unmount(); document.body.innerHTML = ''; vi.restoreAllMocks() })

function options(locale = 'en') {
  return { attachTo: document.body, global: {
    plugins: [createI18n({ legacy: false, locale, messages: { en: { common: { cancel: 'Cancel verification', verifying: 'Verifying' },
      stepUp: { title: 'Verify', hint: 'Verify', verifyFailed: 'Verification failed' } } } })], stubs: { teleport: true, transition: true, RouterLink: true }
  } }
}
function button(text: string, scope: VueWrapper | DOMWrapper<Element> = wrapper) {
  const found = scope.findAll('button').filter(el => el.text() === text)
  expect(found, `Expected exactly one button: ${text}`).toHaveLength(1)
  return found[0]
}
const dialog = () => wrapper.get('[role="dialog"]')
const field = () => dialog().get<HTMLTextAreaElement>('textarea')
const action = (text: string) => button(text, dialog())
const authorizationForm = () => wrapper.get('form#desk-authorization')
async function openDesk(standalone = true) {
  wrapper = mount(AccountDeskView, { ...options(), props: { standaloneIntakeAvailable: standalone } }); await flushPromises()
}
async function open() { wrapper = mount(IntakeDialog, options()); await flushPromises() }
async function review(text = line) {
  const editor = field()
  await editor.setValue(text); await action('Preview records').trigger('click')
  expect(editor.element.value).toBe('') // Also clears the detached DOM node after a successful preview.
}
function hidden() {
  for (const token of [line, ...secrets]) {
    expect(wrapper.html()).not.toContain(token)
    expect(location.href).not.toContain(token)
    for (const el of wrapper.findAll<HTMLTextAreaElement>('textarea')) expect(el.element.value).not.toContain(token)
  }
}

describe('private intake dialog', () => {
  it('provides a native full-width multiline editor with fictional placeholder rows and native paste', async () => {
    await open(); const editor = field()
    expect(editor.element.rows).toBe(8)
    expect(editor.classes()).toEqual(expect.arrayContaining(['w-full', 'resize-y']))
    expect(editor.element.placeholder.split('\n')).toHaveLength(3)
    expect(editor.element.value).toBe(''); expect(dialog().find('table').exists()).toBe(false)
    const paste = new Event('paste', { bubbles: true, cancelable: true })
    expect(editor.element.dispatchEvent(paste)).toBe(true)
    // jsdom has no clipboard default action; supply the resulting text, then edit one row in place.
    await editor.setValue(`${line}\nOther---p---s---Draft`)
    editor.element.setRangeText('Team east', editor.element.value.indexOf('Draft'), editor.element.value.length)
    await editor.trigger('input'); await action('Preview records').trigger('click')
    expect(editor.element.value).toBe(''); expect(dialog().get('tbody').findAll('tr')).toHaveLength(2)
    expect(dialog().text()).toContain('Team east'); hidden(); expect(api.post).not.toHaveBeenCalled(); expect(api.get).not.toHaveBeenCalled()
  })
  it('sends exactly one confirmed write, emits one empty saved event, and shows only counts until closed', async () => {
    const store = vi.spyOn(Storage.prototype, 'setItem'), navigate = vi.spyOn(window, 'open')
    await open(); await review()
    expect(dialog().text()).toContain('LocalUser'); expect(dialog().text()).toContain('Filled in'); hidden()
    expect(api.post).not.toHaveBeenCalled(); expect(wrapper.emitted('saved')).toBeUndefined()
    let finish!: () => void
    api.post.mockImplementationOnce(() => new Promise(resolve => { finish = () => resolve({ data: { inserted: 1, skipped: 0 } }) }))
    const confirm = action('Confirm intake')
    await Promise.all([confirm.trigger('click'), confirm.trigger('click')]); await flushPromises()
    expect(action('Working…').attributes('disabled')).toBeDefined(); expect(wrapper.emitted('saved')).toBeUndefined()
    expect(api.post.mock.calls).toEqual([[intake, { items: [{ account: 'LocalUser', password: secrets[0], second_factor: secrets[1], mailbox_url: secrets[2] }] },
      { adapter: 'fetch', fetchOptions: { redirect: 'error', cache: 'no-store' } }]])
    finish(); await flushPromises()
    expect(wrapper.emitted('saved')).toEqual([[]]); expect(wrapper.emitted('close')).toBeUndefined()
    expect(dialog().get('[role="status"]').text()).toBe('Inserted: 1 · Skipped: 0')
    expect(dialog().find('textarea, table, [autocomplete="one-time-code"]').exists()).toBe(false); hidden()
    await action('Back to account desk').trigger('click'); expect(wrapper.emitted('close')).toEqual([[]])
    expect(api.get).not.toHaveBeenCalled(); expect(coreStepUp).not.toHaveBeenCalled()
    expect(store).not.toHaveBeenCalled(); expect(navigate).not.toHaveBeenCalled()
  })
  it.each(['editing', 'review'])('clears input when cancelled during %s without saving', async state => {
    await open(); const editor = field(); await editor.setValue(line)
    if (state === 'review') await action('Preview records').trigger('click')
    await action('Cancel').trigger('click'); expect(editor.element.value).toBe(''); expect(wrapper.emitted('close')).toEqual([[]])
    expect(wrapper.emitted('saved')).toBeUndefined(); expect(api.post).not.toHaveBeenCalled(); hidden()
  })
  it('handles malformed and oversized input without exposing its contents or posting', async () => {
    await open(); await review(`valid---1---2\n${line}---surplus`)
    expect(dialog().get('[role="alert"]').text()).toContain('Line: 2'); hidden()
    await field().setValue('x'.repeat(inputLimit + 1)); expect(field().element.value).toBe('')
    expect(action('Preview records').attributes('disabled')).toBeDefined(); expect(wrapper.emitted('saved')).toBeUndefined(); expect(api.post).not.toHaveBeenCalled()
  })
  it.each([new Error(line), { reason: 'STEP_UP_REQUIRED', message: line }])('clears failed imports without prompts, retries or saved events (%#)', async error => {
    await open(); await review(); api.post.mockRejectedValueOnce(error)
    await action('Confirm intake').trigger('click'); await flushPromises()
    expect(dialog().get('[role="alert"]').text()).toContain('Intake failed'); hidden()
    expect(action('Preview records').attributes('disabled')).toBeDefined(); expect(wrapper.emitted('saved')).toBeUndefined()
    expect(wrapper.find('[autocomplete="one-time-code"]').exists()).toBe(false)
    expect(api.post.mock.calls.map(([p]) => p)).toEqual([intake]); expect(coreStepUp).not.toHaveBeenCalled()
  })
  it('loads a local text file into the same editable textarea before preview', async () => {
    await open(); const input = dialog().get('input[type="file"]'), editor = field()
    const contents = `${line}\r\nOther---p---s---Original note`
    Object.defineProperty(input.element, 'files', { value: [new File([contents], 'fictional.txt')] })
    await input.trigger('change'); await vi.waitFor(() => expect(editor.element.value).toBe(contents.replace('\r\n', '\n')))
    await editor.setValue(editor.element.value.replace('Original note', 'Edited note')); await action('Preview records').trigger('click')
    expect(dialog().text()).toContain('Edited note'); expect(editor.element.value).toBe(''); hidden(); expect(api.post).not.toHaveBeenCalled()
  })
})

describe('account desk intake integration', () => {
  it('refreshes the home ledger after saving and leaves the receipt open until dismissed', async () => {
    await openDesk()
    const before = api.get.mock.calls.filter(([path]) => path === intake).length
    expect(before).toBeGreaterThan(0)
    await button('Batch intake', wrapper.get('header')).trigger('click'); await review()
    expect(api.get.mock.calls.filter(([path]) => path === intake)).toHaveLength(before)
    api.post.mockResolvedValueOnce({ data: { inserted: 1, skipped: 0 } })
    api.get.mockImplementation(async path => ({ data: path === base ? { items: [] } : { items: [saved], total: 1 } }))
    await action('Confirm intake').trigger('click'); await flushPromises()
    expect(dialog().get('[role="status"]').text()).toContain('Inserted: 1'); expect(dialog().find('table').exists()).toBe(false)
    expect(api.get.mock.calls.filter(([path]) => path === intake)).toHaveLength(before + 1)
    expect(api.get.mock.calls.filter(([path]) => path === intake).at(-1)?.[1]?.params.page).toBe(1)
    await dialog().get('[aria-label="Close modal"]').trigger('click'); await flushPromises()
    expect(wrapper.find('[role="dialog"]').exists()).toBe(false)
    expect(wrapper.get('section[aria-labelledby="desk-records-title"] tbody tr').text()).toContain(saved.account); hidden()
  })
  it('hides standalone intake on the main-site desk', async () => {
    await openDesk(false); expect(wrapper.text()).not.toContain('Batch intake')
    expect(api.get.mock.calls).toEqual([[base]]); expect(api.post).not.toHaveBeenCalled()
  })
  it.each(['authorize', 'publish'] as const)('preserves core step-up for explicit %s operations', async operation => {
    const row = { id: 7, name: 'Workspace', status: 'checked', checked_at: new Date().toISOString() }
    api.get.mockImplementation(async path => ({ data: path === base ? { items: [row] } : { items: [], total: 0 } }))
    await openDesk()
    api.post.mockRejectedValueOnce({ reason: 'STEP_UP_REQUIRED' }).mockResolvedValueOnce({ data: operation === 'publish' ?
      { ...row, status: 'published', published_account_id: 42 } : { session_id: 'example', auth_url: 'https://example.test' } })
    if (operation === 'publish') {
      await button('Publish', wrapper.get('section[aria-labelledby="desk-results-title"] tbody tr')).trigger('click')
      await action('Confirm publication').trigger('click')
    } else {
      await button('Authorize account', wrapper.get('header')).trigger('click'); await authorizationForm().get('#desk-name').setValue('Workspace')
      await authorizationForm().trigger('submit')
    }
    await flushPromises(); await wrapper.get('[autocomplete="one-time-code"]').setValue('123456'); await flushPromises()
    expect(coreStepUp.mock.calls).toEqual([['123456']])
    const endpoint = operation === 'publish' ? `${base}/7/publish` : `${base}/oauth/start`
    expect(api.post.mock.calls.map(([path]) => path)).toEqual([endpoint, endpoint])
  })
  it.each(['Member@example.test', 'plain-username'])('keeps saved records private and opens official authorization from the home ledger', async account => {
    api.get.mockImplementation(async path => ({ data: path === base ? { items: [] } : {
      items: [{ ...saved, account, password: secrets[0], second_factor: secrets[1], mailbox_url: secrets[2] }], total: 1
    } }))
    await openDesk(); hidden()
    const row = wrapper.get('section[aria-labelledby="desk-records-title"] tbody tr')
    expect(row.text()).toContain('Account team'); await button('Open official authorization', row).trigger('click')
    expect(authorizationForm().get<HTMLInputElement>('#desk-name').element.value).toBe(account); hidden()
    expect(api.post).not.toHaveBeenCalled(); await authorizationForm().get('#desk-name').setValue('Team account')
    api.post.mockRejectedValueOnce(new Error('offline')); await authorizationForm().trigger('submit'); await flushPromises()
    expect(api.post.mock.calls).toEqual([[`${base}/oauth/start`, { name: 'Team account', ...(account.includes('@') ? { expected_email: account } : {}) }]])
  })
})
