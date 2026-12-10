import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import AccountDeskView from '@/views/admin/AccountDeskView.vue'
import AuthorizeDialog from '../AuthorizeDialog.vue'
import IntakeDialog from '@/features/desk-intake/IntakeDialog.vue'
import type { DeskRow } from '@/api/admin/accountDesk'
import type { IntakeSummary } from '@/features/desk-intake/api'

const client = vi.hoisted(() => ({ get: vi.fn(), patch: vi.fn(), post: vi.fn() }))
vi.mock('@/api/client', () => ({ default: client }))
vi.mock('@/components/layout/AppLayout.vue', () => ({ default: { template: '<main><slot /></main>' } }))
const base = '/admin/account-desk', intake = `${base}/intake`
const record: IntakeSummary = { id: 7, account: 'fixture@example.test', note: 'Fixture team', has_mailbox: true, created_at: '2026-01-15T14:25:00Z',
  admin_note: 'Fixture team', recharge_cards: null, stock_status: 'in_stock',
  cost_cents: null, revenue_cents: null, quota_5h_percent: null, quota_7d_percent: null,
  quota_checked_at: null, admin_key_count: 0, project_key_count: 0 }
const result: DeskRow = { id: 7, name: record.account, status: 'staged' }
const page = (items: IntakeSummary[], total = items.length) => ({ data: { items, total } })
let wrapper: VueWrapper
let records: IntakeSummary[], results: DeskRow[]

function mountDesk() {
  wrapper = mount(AccountDeskView, { attachTo: document.body, props: { standaloneIntakeAvailable: true }, global: {
    plugins: [createI18n({ legacy: false, locale: 'en' })],
    stubs: { teleport: true, RouterLink: true, TotpStepUpDialog: true, AuthorizeDialog: true, IntakeDialog: true }
  } })
  return flushPromises()
}
const profiles = () => wrapper.get('section[aria-labelledby="desk-records-title"]')
const auth = () => wrapper.get('section[aria-labelledby="desk-results-title"]')
function button(text: string) {
  const found = wrapper.findAll('button').find(el => el.text() === text)
  if (!found) throw new Error(`Missing ${text}`)
  return found
}
beforeEach(() => {
  vi.resetAllMocks()
  records = [{ ...record }]; results = [{ ...result }]
  client.get.mockImplementation(async path => path === base ? { data: { items: results.slice() } } : page(records))
})
afterEach(() => { wrapper?.unmount(); document.body.innerHTML = '' })

describe('standalone account ledger', () => {
  it('keeps usage refresh row-local and exposes neither global usage nor claim actions', async () => {
    records = [{ ...record, oauth_row_id: 42 }]
    results = [{ ...result, id: 42 }, { ...result, id: 43 }]
    await mountDesk()
    expect(auth().findAll('[data-quota-refresh]')).toHaveLength(0)
    client.get.mockResolvedValueOnce({ data: {
      plan_type: 'plus', primary_used_percent: 0, primary_reset_seconds: 3600,
      weekly_used_percent: 15, weekly_reset_seconds: 86400, available_reset_count: 2,
      fetched_at: new Date().toISOString()
    } })
    await profiles().get('[data-quota-refresh]').trigger('click'); await flushPromises()
    expect(profiles().get('[data-reset-cards]').text()).toBe('2')
    expect(profiles().get('[data-plan]').text()).toBe('Plus')
    expect(wrapper.findAll('button').some(el => el.text() === 'Usage' || el.text() === 'Claim reset credit')).toBe(false)
    expect(client.get.mock.calls.at(-1)?.[0]).toBe(`${base}/42/quota`)
    expect(client.post).not.toHaveBeenCalled()
  })
  it('shows the two sources at mount; matching names and numeric IDs do not establish a link', async () => {
    await mountDesk()
    // The desk now also loads the platform credential panel; assert the two
    // ledger sources were requested rather than pinning the whole call order.
    const paths = client.get.mock.calls.map(([path]) => path)
    expect(paths).toContain(base)
    expect(paths).toContain(intake)
    expect(profiles().text()).toContain(record.note)
    expect(profiles().text()).toContain('Configured')
    expect(profiles().get('time').attributes('datetime')).toBe(record.created_at)
    expect(profiles().text()).toContain('Pending authorization')
    expect(profiles().text()).not.toContain('Authorized · not checked')
    expect(auth().text()).toContain('Authorized · not checked')
    expect(client.patch).not.toHaveBeenCalled()
  })

  it('merges only a verified explicit link; a missing linked result stays unknown', async () => {
    records = [{ ...record, oauth_row_id: 42 }, { ...record, id: 8, account: 'other@example.test', admin_note: 'second', oauth_row_id: 41 }]
    results = [{ ...result, id: 42, name: 'Different label', status: 'published', published_account_id: 19 }]
    await mountDesk()
    const [linked, missing] = profiles().findAll('tbody tr')
    expect(linked.text()).toContain('Published #19')
    expect(missing.text()).toContain('Linked result unavailable')
    // A record whose linked result was not returned shows the publication
    // column as 'no linked result', never a guessed state.
    expect(missing.text()).toContain('No linked result')
    // The ledger row itself is not actionable, but the operator can still open
    // its "more actions" panel to record stock, cost and notes.
    expect(missing.find('button[aria-label="More actions"]').exists()).toBe(true)
    expect(missing.text()).not.toContain('Open official authorization')
    expect(wrapper.find('#desk-results-title').exists()).toBe(false)
  })

  it('uses the OAuth ID for linked actions and keeps off-page authorizations visible', async () => {
    const linked = { ...result, id: 42 }
    client.get.mockImplementation(async (path, config) => {
      if (path === base) return { data: { items: [linked] } }
      return config.params.page === 1 ? page([{ ...record, oauth_row_id: 42 }], 26) : page([{ ...record, id: 48 }], 26)
    })
    client.post.mockResolvedValue({ data: { ...linked, status: 'checked', checked_at: new Date().toISOString() } })
    await mountDesk()
    expect(wrapper.find('#desk-results-title').exists()).toBe(false)
    await button('Check status').trigger('click'); await flushPromises()
    expect(client.post.mock.calls).toEqual([[`${base}/42/check`]])
    expect(profiles().text()).toContain('Available')
    await profiles().get('[aria-label="Next records page"]').trigger('click'); await flushPromises()
    expect(profiles().text()).toContain('Pending authorization')
    expect(auth().findAll('tbody tr')).toHaveLength(1)
    expect(auth().text()).toContain('Available')
    expect(client.patch).not.toHaveBeenCalled()
  })

  it.each([base, intake])('shows independent loading, error and retry for %s', async broken => {
    let reject!: (err: Error) => void
    const waiting = new Promise((_resolve, fail) => { reject = fail })
    client.get.mockImplementation(async path => path === broken ? waiting : path === base ? { data: { items: results } } : page(records))
    await mountDesk()
    const failing = broken === base ? auth : profiles, healthy = broken === base ? profiles : auth
    expect(failing().text()).toContain('Loading')
    expect(healthy().text()).toContain(record.account)
    reject(new Error('private-fixture-error')); await flushPromises()
    expect(failing().get('[role="alert"]').text()).toContain(broken === base ? 'Could not load accounts' : 'could not be loaded')
    expect(failing().text()).not.toContain(broken === base ? 'No OAuth results yet' : 'No account records yet')
    expect(wrapper.html()).not.toContain('private-fixture-error')
    client.get.mockImplementation(async path => path === base ? { data: { items: [] } } : page([]))
    await wrapper.get('[aria-label="Reload list"]').trigger('click'); await flushPromises()
    expect(wrapper.find('#desk-results-title').exists()).toBe(false)
    expect(profiles().text()).toContain('No account records yet')
  })

  it('refreshes the first page on payload-free saved and ignores an older in-flight page', async () => {
    let finish!: (value: unknown) => void
    client.get.mockImplementation(async (path, config) => {
      if (path === base) return { data: { items: [] } }
      if (config.params.page === 2) return new Promise(resolve => { finish = resolve })
      return page(records, 26)
    })
    await mountDesk()
    await profiles().get('[aria-label="Next records page"]').trigger('click')
    await button('Batch intake').trigger('click')
    records = [{ ...record, account: 'new@example.test' }]
    wrapper.getComponent(IntakeDialog).vm.$emit('saved'); await flushPromises()
    finish(page([{ ...record, account: 'old-page@example.test' }], 26)); await flushPromises()
    expect(wrapper.findComponent(IntakeDialog).exists()).toBe(true)
    expect(profiles().text()).toContain('new@example.test')
    expect(profiles().text()).not.toContain('old-page@example.test')
    expect(client.get.mock.calls.filter(([p, c]) => p === intake && c.params.page).map(([, c]) => c.params.page)).toEqual([1, 2, 1])
  })

  it('links only the saved OAuth row from the selected profile and restores it after remount', async () => {
    results = []; const receipt = { ...result, id: 42, name: 'Confirmed fixture' }
    client.patch.mockImplementation(async () => {
      records = [{ ...record, oauth_row_id: 42 }]; results = [receipt]; return { data: { linked: true } }
    })
    await mountDesk(); await button('Open official authorization').trigger('click')
    const form = wrapper.getComponent(AuthorizeDialog)
    expect(form.props()).toMatchObject({ initialName: record.account, expectedEmail: record.account, row: null })
    expect(wrapper.get('main').attributes('inert')).toBeUndefined()
    expect(client.patch).not.toHaveBeenCalled()
    form.vm.$emit('saved', receipt); await flushPromises()
    expect(client.patch).toHaveBeenCalledTimes(1)
    expect(client.patch).toHaveBeenCalledWith(intake, { intake_id: 7, oauth_row_id: 42 }, expect.anything())
    // The freshly linked row reflects its real authorization state.
    expect(profiles().text()).toContain('Authorized · not checked')
    wrapper.unmount(); await mountDesk()
    expect(profiles().text()).toContain('Authorized · not checked')
    expect(wrapper.find('#desk-results-title').exists()).toBe(false)
    expect(client.post).not.toHaveBeenCalled()
  })

  it('keeps the authorized result after a link failure and clears a cancelled selection', async () => {
    results = []; client.patch.mockRejectedValue(new Error('private-fixture-error'))
    await mountDesk(); await button('Open official authorization').trigger('click')
    wrapper.getComponent(AuthorizeDialog).vm.$emit('saved', { ...result, id: 42 }); await flushPromises()
    expect(profiles().text()).toContain('Pending authorization')
    expect(auth().text()).toContain('Authorized · not checked')
    expect(wrapper.text()).toContain('linking it to the imported record failed')
    expect(wrapper.text()).not.toContain('private-fixture-error')
    await button('Open official authorization').trigger('click')
    wrapper.getComponent(AuthorizeDialog).vm.$emit('close'); await flushPromises()
    await button('Authorize account').trigger('click')
    expect(wrapper.getComponent(AuthorizeDialog).props('expectedEmail')).toBeUndefined()
    wrapper.getComponent(AuthorizeDialog).vm.$emit('saved', { ...result, id: 90 }); await flushPromises()
    expect(client.patch).toHaveBeenCalledTimes(1)
    expect(auth().findAll('tbody tr')).toHaveLength(2)
  })
})
