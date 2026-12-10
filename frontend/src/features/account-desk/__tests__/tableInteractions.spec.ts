import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import IntakeRecords from '../IntakeRecords.vue'
import { intakeApi, type IntakeSummary } from '@/features/desk-intake/api'
const client = vi.hoisted(() => ({ get: vi.fn(), post: vi.fn(), patch: vi.fn() }))
vi.mock('@/api/client', () => ({ default: client }))
const path = '/admin/account-desk/intake'
const record = (id: number): IntakeSummary => ({ id, account: `account-${id}@example.invalid`, note: '', admin_note: '', has_mailbox: false, created_at: '2026-12-01T03:04:05Z', oauth_row_id: null, recharge_cards: null, stock_status: 'in_stock', cost_cents: null, revenue_cents: null, quota_5h_percent: null, quota_7d_percent: null, quota_checked_at: null, admin_key_count: 0, project_key_count: 0 })
let wrapper: VueWrapper<InstanceType<typeof IntakeRecords>>
const row = (id: number) => wrapper.get(`[data-record-id="${id}"]`)
const header = (field: string) => wrapper.get(`th[data-sort-field="${field}"]`)
async function render() {
  wrapper = mount(IntakeRecords, { attachTo: document.body, props: { results: [], locked: false }, global: { plugins: [createI18n({ legacy: false, locale: 'zh' })] } })
  await wrapper.vm.load(); await flushPromises()
}
beforeEach(() => { vi.resetAllMocks(); client.get.mockResolvedValue({ data: { items: [record(8), record(2)], total: 40 } }) })
afterEach(() => { wrapper?.unmount(); document.body.innerHTML = '' })

describe('persistent account numbers, server sorting, and page selection', () => {
  const dialogButton = (action: string) => document.querySelector<HTMLButtonElement>(`[role="dialog"] [data-delete-${action}]`)!
  it('identifies the private record before posting and cancels without a request', async () => {
    await render()
    await row(8).get('[data-delete-intake]').trigger('click')
    const text = document.querySelector('[role="dialog"]')?.textContent
    expect(text).toContain('#8 · account-8@example.invalid'); expect(text).toContain('私有录入资料')
    dialogButton('cancel').click(); await flushPromises()
    await vi.waitFor(() => expect(dialogButton('confirm')).toBeNull()); expect(client.post).not.toHaveBeenCalled()
  })
  it('sends one exact deletion, locks the pending target, and preserves surviving selections', async () => {
    await render(); await wrapper.get<HTMLInputElement>('[data-select-page]').setValue(true)
    let finish!: (value: unknown) => void
    client.post.mockImplementationOnce(() => new Promise(resolve => { finish = resolve }))
    await row(8).get('[data-delete-intake]').trigger('click')
    const confirm = dialogButton('confirm'); confirm.click(); confirm.click(); await flushPromises()
    expect(confirm.disabled).toBe(true); expect(dialogButton('cancel').disabled).toBe(true)
    document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' })); await flushPromises()
    expect(dialogButton('confirm')).toBe(confirm)
    expect(client.post.mock.calls).toEqual([[path, { intake_action: 'delete', intake_id: 8 }, expect.objectContaining({ _retry: true })]])
    client.get.mockResolvedValueOnce({ data: { items: [record(2), record(1)], total: 39 } })
    finish({ data: { deleted_id: 8 } }); await flushPromises()
    await vi.waitFor(() => expect(dialogButton('confirm')).toBeNull()); expect(wrapper.find('[data-record-id="8"]').exists()).toBe(false)
    expect(row(2).get<HTMLInputElement>('input').element.checked).toBe(true)
    expect(row(1).get<HTMLInputElement>('input').element.checked).toBe(false)
    expect(client.patch).not.toHaveBeenCalled()
  })
  it.each(['conflict', 'network', 'mismatched id'])('keeps the row and shows %s without replaying the request', async failure => {
    await render(); await row(8).get('[data-delete-intake]').trigger('click')
    if (failure === 'mismatched id') client.post.mockResolvedValueOnce({ data: { deleted_id: 2 } })
    else client.post.mockRejectedValueOnce(failure === 'conflict' ? { status: 409, code: 'INTAKE_IN_USE' } : new Error('private-fixture'))
    dialogButton('confirm').click(); await flushPromises()
    expect(document.querySelector('[role="dialog"] [role="alert"]')?.textContent).toContain(failure === 'conflict' ? '正被任务使用' : '删除结果未确认')
    expect(document.body.textContent).not.toContain('private-fixture'); expect(row(8).exists()).toBe(true)
    expect(client.post).toHaveBeenCalledTimes(1); expect(client.get).toHaveBeenCalledTimes(1)
  })
  it('moves back one page when the deleted row was alone on the final page', async () => {
    await render(); client.get.mockResolvedValueOnce({ data: { items: [record(1)], total: 26 } })
    await wrapper.vm.load(2); await row(1).get('[data-delete-intake]').trigger('click')
    client.post.mockResolvedValueOnce({ data: { deleted_id: 1 } })
    client.get.mockResolvedValueOnce({ data: { items: [record(2)], total: 25 } })
    dialogButton('confirm').click(); await flushPromises()
    expect(client.get.mock.calls.map(([, c]) => c.params.page)).toEqual([1, 2, 1]); expect(row(2).exists()).toBe(true)
  })
  it('keeps the API list optional sorting signature backward compatible', async () => {
    await intakeApi.list(2)
    expect(client.get.mock.calls[0][1].params).toEqual({ page: 2, page_size: 25 })
  })
  it('requests default id desc and sorts number, account, date, stock across server pages', async () => {
    await render()
    expect(client.get.mock.calls[0]).toEqual([path, expect.objectContaining({ params: { page: 1, page_size: 25, sort_by: 'id', sort_order: 'desc' } })])
    await wrapper.vm.load(2)
    await header('account').get('button').trigger('click'); await flushPromises()
    expect(client.get.mock.lastCall?.[1].params).toEqual({ page: 1, page_size: 25, sort_by: 'account', sort_order: 'asc' })
    expect(header('account').attributes('aria-sort')).toBe('ascending')
    await header('account').get('button').trigger('click'); await flushPromises()
    expect(client.get.mock.lastCall?.[1].params.sort_order).toBe('desc')
    expect(header('account').attributes('aria-sort')).toBe('descending')
    for (const field of ['created_at', 'stock_status', 'id']) {
      await header(field).get('button').trigger('click'); await flushPromises()
      expect(client.get.mock.lastCall?.[1].params).toEqual({ page: 1, page_size: 25, sort_by: field, sort_order: 'asc' })
    }
    expect(client.patch).not.toHaveBeenCalled(); expect(client.post).not.toHaveBeenCalled()
  })
  it('selects only current-page IDs with indeterminate header, clear and reload reset', async () => {
    await render()
    const all = wrapper.get<HTMLInputElement>('[data-select-page]')
    await row(8).get<HTMLInputElement>('input').setValue(true)
    expect(all.element.checked).toBe(false); expect(all.element.indeterminate).toBe(true)
    expect(wrapper.get('[data-page-selection]').text()).toContain('1 / 2')
    await all.setValue(true)
    expect(all.element.checked).toBe(true); expect(all.element.indeterminate).toBe(false)
    expect(row(2).get<HTMLInputElement>('input').element.checked).toBe(true)
    await wrapper.get('[data-page-selection] button').trigger('click')
    expect(all.element.checked).toBe(false)
    await all.setValue(true)
    await header('stock_status').get('button').trigger('click'); await flushPromises()
    expect(all.element.checked).toBe(false); expect(all.element.indeterminate).toBe(false)
    await all.setValue(true); await wrapper.vm.load(2); await flushPromises()
    expect(all.element.checked).toBe(false); expect(client.post).not.toHaveBeenCalled(); expect(client.patch).not.toHaveBeenCalled()
  })
  it('displays server IDs unchanged after deletion, uses the same ID in the drawer, splits date/time', async () => {
    await render()
    expect(row(8).get('[data-record-number]').text()).toBe('#8')
    const time = row(8).get('time[data-created-at]')
    expect(time.attributes('datetime')).toBe('2026-12-01T03:04:05Z')
    expect(time.findAll('span')).toHaveLength(2)
    client.get.mockResolvedValueOnce({ data: { items: [record(9), record(8)], total: 2 } })
    await wrapper.vm.load(1); await flushPromises()
    expect(wrapper.find('[data-record-id="2"]').exists()).toBe(false)
    expect(row(8).get('[data-record-number]').text()).toBe('#8')
    expect(row(9).get('[data-record-number]').text()).toBe('#9')
    await row(9).get('button[aria-label="更多操作面板"]').trigger('click'); await flushPromises()
    expect(document.querySelector('[data-drawer-account]')?.textContent).toContain('#9')
  })
  it('disables interactions while loading and discards responses older than a subsequent reload', async () => {
    await render()
    let old!: (data: unknown) => void
    client.get.mockImplementationOnce(() => new Promise(resolve => { old = resolve }))
    const oldLoad = wrapper.vm.load(2); await flushPromises()
    const calls = client.get.mock.calls.length
    expect(header('account').get('button').attributes('disabled')).toBeDefined()
    expect(wrapper.get('[data-select-page]').attributes('disabled')).toBeDefined()
    await header('account').get('button').trigger('click'); expect(client.get).toHaveBeenCalledTimes(calls)
    client.get.mockResolvedValueOnce({ data: { items: [record(10)], total: 1 } })
    await wrapper.vm.load(1); await flushPromises()
    old({ data: { items: [record(2)], total: 40 } }); await oldLoad; await flushPromises()
    expect(row(10).exists()).toBe(true); expect(wrapper.find('[data-record-id="2"]').exists()).toBe(false)
    expect(wrapper.get('[data-select-page]').attributes('disabled')).toBeUndefined()
  })
  it('marks matching header/body edges sticky for horizontal scroll', async () => {
    await render()
    expect(wrapper.get('[data-ledger-scroll]').classes()).toContain('overflow-auto')
    expect(header('id').classes()).toContain('desk-number')
    expect(header('account').classes()).toContain('desk-account')
    expect(row(8).get('th').classes()).toContain('desk-account')
    expect(wrapper.get('thead [data-sticky-right]').classes()).toContain('desk-actions')
    expect(row(8).get('[data-sticky-right]').classes()).toContain('desk-actions')
  })
})
