import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { nextTick } from 'vue'
import AccountDeskView from '@/views/admin/AccountDeskView.vue'
import type { DeskRow } from '@/api/admin/accountDesk'

const api = vi.hoisted(() => ({ get: vi.fn(), post: vi.fn() }))
vi.mock('@/api/client', () => ({ default: api }))
vi.mock('@/components/layout/AppLayout.vue', () => ({ default: { template: '<main><slot /></main>' } }))
vi.mock('@/components/auth/TotpStepUpDialog.vue', () => ({ default: {
  props: ['controller'],
  template: '<button v-if="controller.visible.value" @click="controller.onCancel()">Cancel verification</button>'
} }))

const base = '/admin/account-desk'
const row: DeskRow = { id: 7, name: 'Workspace', status: 'staged', checked_at: null, published_account_id: null }
const checked = () => ({ ...row, status: 'checked', checked_at: new Date().toISOString() })
const callbackOrigin = 'http://localhost:1455/auth/callback'
const state = 'a'.repeat(64)
const authURL = `https://auth.openai.com/oauth/authorize?response_type=code&state=${state}&redirect_uri=${encodeURIComponent(callbackOrigin)}&scope=openid+profile+email+offline_access&code_challenge_method=S256&code_challenge=${'b'.repeat(43)}&client_id=app_EMoamEEZ73f0CkXaXp7hrann`
const session = { data: { session_id: 'fixture-session', auth_url: authURL } }
const callback = `${callbackOrigin}?code=fixture-code&state=${state}`
let wrapper: VueWrapper

async function render(items: DeskRow[] = [], locale = 'en') {
  api.get.mockResolvedValueOnce({ data: { items } })
  wrapper = mount(AccountDeskView, {
    attachTo: document.body,
    global: {
      plugins: [createI18n({ legacy: false, locale })],
      stubs: {
        teleport: true, transition: true,
        RouterLink: { props: ['to'], template: '<a :href="to"><slot /></a>' }
      }
    }
  })
  await flushPromises()
}
function button(label: string) {
  const found = wrapper.findAll('button').find(el => el.text() === label)
  if (!found) throw new Error(`Missing button: ${label}`)
  return found
}
async function submit() {
  await wrapper.get('form').trigger('submit')
  await flushPromises()
}
async function start(link = authURL) {
  await button('Authorize account').trigger('click')
  await wrapper.get('#desk-name').setValue('Workspace')
  api.post.mockResolvedValueOnce({ data: { ...session.data, auth_url: link } })
  await submit()
}
function paths() { return api.post.mock.calls.map(call => call[0]) }

async function pickRoster(accounts: object[]) {
  const file = new File([JSON.stringify({ type: 'account-manager-data', includesSecrets: false, schemaVersion: 4, accounts })], 'fixture.json')
  const input = wrapper.get('#desk-roster-file')
  Object.defineProperty(input.element, 'files', { value: [file], configurable: true })
  await input.trigger('change')
  await vi.waitFor(() => expect(wrapper.find('#desk-roster-search').exists() || wrapper.find('[role="alert"]').exists()).toBe(true))
}

beforeEach(() => { vi.resetAllMocks() })
afterEach(() => { wrapper?.unmount(); document.body.innerHTML = '' })

describe('manual account desk', () => {
  it('reads a roster locally, searches one page at a time and only prefills on explicit selection', async () => {
    await render()
    const storage = vi.spyOn(Storage.prototype, 'setItem')
    await button('Authorize from source list').trigger('click')
    const link = wrapper.get('a[href="https://admin.pukitcore.com"]')
    expect(link.attributes('rel')).toBe('noopener noreferrer')
    await pickRoster(Array.from({ length: 27 }, (_, i) => ({ email: `member${i}@example.test`, code: 'private-metadata' })))
    expect(wrapper.findAll('li')).toHaveLength(20)
    expect(wrapper.text()).not.toContain('private-metadata')
    await wrapper.get('[aria-label="Next page"]').trigger('click')
    expect(wrapper.findAll('li')).toHaveLength(7)
    await wrapper.get('#desk-roster-search').setValue('member2@')
    expect(wrapper.findAll('li')).toHaveLength(1)
    await button('Authorize this account').trigger('click')
    expect(wrapper.find('#desk-roster-file').exists()).toBe(false)
    expect((wrapper.get('#desk-name').element as HTMLInputElement).value).toBe('member2@example.test')
    await button('Cancel').trigger('click')
    await button('Authorize from source list').trigger('click')
    expect(wrapper.find('#desk-roster-search').exists()).toBe(false)
    expect(wrapper.text()).not.toContain('member2@example.test')
    expect(api.get).toHaveBeenCalledTimes(1) // Page mount only.
    expect(api.post).not.toHaveBeenCalled()
    expect(storage).not.toHaveBeenCalled()
    storage.mockRestore()
  })

  it('binds the original selected email, not the edited display name, only on explicit OAuth start', async () => {
    await render()
    await button('Authorize from source list').trigger('click')
    await pickRoster([{ email: 'member@example.test', manager: 'ignored' }])
    await button('Authorize this account').trigger('click')
    await wrapper.get('#desk-name').setValue('Workspace')
    expect(api.post).not.toHaveBeenCalled()
    api.post.mockResolvedValueOnce(session)
    await submit()
    expect(api.post).toHaveBeenCalledWith(`${base}/oauth/start`, { name: 'Workspace', expected_email: 'member@example.test' })
    await button('Cancel').trigger('click')
    expect(paths()).toEqual([`${base}/oauth/start`])
  })

  it('rejects mixed credentials or oversized files without exposing partial names or sending requests', async () => {
    await render()
    await button('Authorize from source list').trigger('click')
    await pickRoster([{ email: 'member@example.test' }, { authorization: { token: 'synthetic-secret' } }])
    expect(wrapper.get('[role="alert"]').text()).toContain('Credential exports are not accepted')
    expect(wrapper.text()).not.toContain('synthetic-secret')
    expect(wrapper.findAll('li')).toHaveLength(0)
    const input = wrapper.get('#desk-roster-file')
    Object.defineProperty(input.element, 'files', { value: [{ size: 16 * 1024 * 1024 + 1 }] })
    await input.trigger('change')
    expect(wrapper.get('[role="alert"]').text()).toContain('16 MiB')
    expect(api.post).not.toHaveBeenCalled()
    expect(api.get).toHaveBeenCalledTimes(1)
  })

  it('finishes authorization on the desk without checking, refreshing, publishing, or storing the callback', async () => {
    const previousURL = location.href
    const store = vi.spyOn(Storage.prototype, 'setItem')
    await render()
    expect(api.get).toHaveBeenCalledWith(base)
    expect(api.post).not.toHaveBeenCalled()
    await start()
    expect(api.post.mock.calls[0][1]).toEqual({ name: 'Workspace' })
    expect(wrapper.get('a[target="_blank"]').attributes('href')).toBe(authURL)
    expect(wrapper.get('a[target="_blank"]').attributes('rel')).toContain('noreferrer')
    await wrapper.get('#desk-callback').setValue(callback)
    api.post.mockResolvedValueOnce({ data: row })
    await submit()
    expect(paths()).toEqual([`${base}/oauth/start`, `${base}/oauth/finish`])
    expect(api.post.mock.calls[1][1]).toEqual({ session_id: 'fixture-session', code: 'fixture-code', state })
    expect(api.post.mock.calls[1][2]).toMatchObject({ adapter: 'fetch', fetchOptions: { redirect: 'error' } })
    expect(wrapper.find('[role="dialog"]').exists()).toBe(false)
    expect(wrapper.text()).toContain('Desk only')
    expect(wrapper.html()).not.toContain('fixture-code')
    expect(location.href).toBe(previousURL)
    expect(store).not.toHaveBeenCalled()
    store.mockRestore()
  })

  it('drops pasted callbacks on Escape and never resumes or publishes the cancelled session', async () => {
    await render()
    await start()
    await wrapper.get('#desk-callback').setValue(callback)
    document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }))
    await nextTick()
    await nextTick()
    expect(document.activeElement).toBe(button('Authorize account').element)
    expect(wrapper.find('[role="dialog"]').exists()).toBe(false)
    await button('Authorize account').trigger('click')
    expect(wrapper.find('#desk-callback').exists()).toBe(false)
    expect(paths()).toEqual([`${base}/oauth/start`])
  })

  it('publishes once, only after explicit confirmation, and never again from a published row', async () => {
    await render([checked()])
    await button('Publish').trigger('click')
    expect(api.post).not.toHaveBeenCalled()
    await button('Cancel').trigger('click')
    expect(api.post).not.toHaveBeenCalled()
    await button('Publish').trigger('click')
    expect(wrapper.get('[role="dialog"]').text()).toContain(row.name)
    let finish!: (result: unknown) => void
    api.post.mockImplementationOnce(() => new Promise(resolve => { finish = resolve }))
    const confirm = button('Confirm publication')
    await Promise.all([confirm.trigger('click'), confirm.trigger('click')])
    expect(paths()).toEqual([`${base}/7/publish`])
    expect(api.post.mock.calls[0][1]).toEqual({ confirm: true })
    finish({ data: { ...row, status: 'published', published_account_id: 19 } })
    await flushPromises()
    expect(wrapper.text()).toContain('Published #19')
    expect(wrapper.get('a[href="/admin/accounts"]').text()).toContain('Manage accounts')
    expect(wrapper.findAll('button').some(el => el.text() === 'Publish')).toBe(false)
  })

  it('does not publish a staged or stale account, nor initiate an automatic check', async () => {
    await render([row, { ...checked(), id: 8, checked_at: new Date(Date.now() - 301_000).toISOString() }])
    const buttons = wrapper.findAll('button').filter(el => el.text() === 'Publish')
    expect(buttons).toHaveLength(2)
    for (const el of buttons) expect(el.attributes('disabled')).toBeDefined()
    expect(api.post).not.toHaveBeenCalled()
    expect(wrapper.get('a[href="/admin/account-desk/settings"]').text()).toContain('Account operations settings')
  })

  it('does not retry a blocked publish when the administrator cancels verification', async () => {
    await render([checked()])
    await button('Publish').trigger('click')
    api.post.mockRejectedValueOnce({ status: 403, reason: 'STEP_UP_REQUIRED' })
    await button('Confirm publication').trigger('click')
    await flushPromises()
    await button('Cancel verification').trigger('click')
    await flushPromises()
    expect(paths()).toEqual([`${base}/7/publish`]) // The first request was denied by middleware.
    expect(wrapper.find('[role="dialog"]').exists()).toBe(false)
    expect(wrapper.text()).toContain('Desk only')
    expect(wrapper.find('[role="alert"]').exists()).toBe(false)
  })

  it.each([
    authURL.replace('https:', 'http:'), authURL.replace('.com/', '.com.example/'),
    authURL.replace('auth.openai.com', 'auth.openai.com@not-official.example'),
    authURL.replace('auth.openai.com', 'auth.openai.com:444'),
    authURL.replace('oauth/authorize', 'redirect'), authURL + '&redirect_uri=https://not-official.example',
    authURL + '&access_token=fixture-sensitive'
  ])('does not render an unsafe or ambiguous authorization link', async link => {
    await render()
    await start(link)
    expect(wrapper.find('a[target="_blank"]').exists()).toBe(false)
    expect(wrapper.get('[role="alert"]').text()).toContain('could not be verified')
    expect(paths()).toEqual([`${base}/oauth/start`])
  })

  it.each([
    callback.replace(state, 'other'), callback.replace('localhost', 'example.org'),
    callback.replace('/auth/callback', '/other'), callback + '&state=fixture-state',
    callback + '&code=another', callback + '#access_token=fixture', 'fixture-code'
  ])('rejects mismatched callback and clears sensitive input without finishing', async address => {
    await render()
    await start()
    await wrapper.get('#desk-callback').setValue(address)
    await submit()
    expect((wrapper.get('#desk-callback').element as HTMLInputElement).value).toBe('')
    expect(wrapper.get('[role="alert"]').text()).toContain('does not match')
    expect(paths()).toEqual([`${base}/oauth/start`])
  })

  it('checks only when requested and binds reauthorization to the row that received a 401', async () => {
    await render([row])
    api.post.mockResolvedValueOnce({ data: { ...row, status: 'reauth_required', error_code: 'provider_401' } })
    await button('Check status').trigger('click')
    await flushPromises()
    expect(wrapper.text()).toContain('Reauthorization required')
    expect(wrapper.findAll('button').some(el => el.text() === 'Refresh credentials')).toBe(false)
    await button('Reauthorize').trigger('click')
    api.post.mockResolvedValueOnce(session)
    await submit()
    expect(api.post.mock.calls[1][1]).toEqual({ name: row.name, desk_id: 7 })
    api.post.mockResolvedValueOnce({ data: row })
    await wrapper.get('#desk-callback').setValue(callback)
    await submit()
    expect(wrapper.findAll('tbody tr')).toHaveLength(1)
    expect(paths()).toEqual([`${base}/7/check`, `${base}/oauth/start`, `${base}/oauth/finish`])
  })

  it('distinguishes rate limits and temporary failures without retrying either', async () => {
    await render([{ ...row, status: 'expired' }])
    api.post.mockResolvedValueOnce({ data: { ...row, status: 'error', error_code: 'provider_429' } })
    await button('Refresh credentials').trigger('click')
    await flushPromises()
    expect(wrapper.get('[role="alert"]').text()).toContain('rate limiting')
    api.post.mockResolvedValueOnce({ data: { ...row, status: 'error', error_code: 'provider_unavailable' } })
    await button('Check status').trigger('click')
    await flushPromises()
    expect(wrapper.get('[role="alert"]').text()).toContain('unavailable')
    expect(paths()).toEqual([`${base}/7/refresh`, `${base}/7/check`])
  })

  it.each([
    ['provider_403', 'Provider access denied'],
    ['refresh_requires_consent', 'New consent required']
  ])('leaves no automatic or manual token retry after %s', async (errorCode, label) => {
    await render([{ ...row, status: 'error', error_code: errorCode }])
    expect(wrapper.text()).toContain(label)
    expect(wrapper.findAll('tbody button').map(el => el.text())).toEqual(['Reauthorize'])
    await button('Reauthorize').trigger('click')
    await button('Cancel').trigger('click')
    expect(api.post).not.toHaveBeenCalled()
  })

  it('offers a manual list retry; neither error details nor callback values are echoed', async () => {
    api.get.mockRejectedValueOnce(new Error(callback))
    await render([], 'zh')
    expect(wrapper.get('[role="alert"]').text()).toContain('无法加载账号')
    expect(wrapper.text()).not.toContain('fixture-code')
    await wrapper.get('[aria-label="重新加载列表"]').trigger('click')
    await flushPromises()
    expect(wrapper.text()).toContain('账号台暂无账号')
    expect(api.post).not.toHaveBeenCalled()
  })
})
