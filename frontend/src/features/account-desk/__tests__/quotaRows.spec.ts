import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount, DOMWrapper, type VueWrapper } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import IntakeRecords from '../IntakeRecords.vue'
import { quotaSnapshot, resetRemaining } from '../quotaSnapshot'
import type { DeskQuota } from '@/api/admin/accountDeskPlatform'
import type { IntakeSummary } from '@/features/desk-intake/api'
import type { DeskRow } from '@/api/admin/accountDesk'

const client = vi.hoisted(() => ({ get: vi.fn(), post: vi.fn(), patch: vi.fn() }))
vi.mock('@/api/client', () => ({ default: client }))
const base = '/admin/account-desk'
const fetched = '2026-12-07T08:00:00Z'
const quota = (overrides: Partial<DeskQuota> = {}): DeskQuota => ({
  plan_type: 'plus', primary_used_percent: 25, primary_reset_seconds: 7200,
  weekly_used_percent: 80, weekly_reset_seconds: 172800, available_reset_count: 3,
  fetched_at: fetched, ...overrides
})
const record = (id = 7, oauth_row_id: number | null = 42): IntakeSummary => ({
  id, oauth_row_id, account: `row${id}@example.test`, has_mailbox: true, created_at: fetched,
  admin_note: '', recharge_cards: 999, stock_status: 'in_stock', cost_cents: null, revenue_cents: null,
  quota_5h_percent: 99, quota_7d_percent: 99, quota_checked_at: fetched,
  admin_key_count: 0, project_key_count: 0
})
const result = (id = 42, overrides: Partial<DeskRow> = {}): DeskRow => ({ id, name: `OAuth ${id}`, status: 'staged', ...overrides })
let wrapper: VueWrapper<InstanceType<typeof IntakeRecords>>
let records: IntakeSummary[]
async function render(results: DeskRow[] = [result()], locale = 'zh') {
  client.get.mockImplementation(async path => {
    if (path === `${base}/intake`) return { data: { items: records.slice(), total: records.length } }
    return { data: quota() }
  })
  wrapper = mount(IntakeRecords, { props: { results, locked: false }, global: { plugins: [createI18n({ legacy: false, locale })] } })
  await wrapper.vm.load()
  await flushPromises()
}
const row = (id = 7) => wrapper.get(`[data-record-id="${id}"]`)
const refresh = (id = 7) => row(id).get('[data-quota-refresh]')
async function query(id = 7) { await refresh(id).trigger('click'); await flushPromises() }

beforeEach(() => { vi.resetAllMocks(); vi.useFakeTimers({ toFake: ['Date', 'setInterval', 'clearInterval'] }); vi.setSystemTime(fetched); records = [record()] })
afterEach(() => { wrapper?.unmount(); vi.useRealTimers() })

describe('row-local quota display', () => {
  it('uses the requested headers, stacked keys, unknown initial values and exactly two usage windows', async () => {
    await render()
    expect(wrapper.findAll('thead th').map(el => el.text())).toEqual(['', '编号', '账号', '授权状态', 'Key', '用量窗口', '套餐类型', '邮箱配置', '录入时间', '重置卡', '出库状态', '盈亏情况', '推送状态', '操作'])
    expect(row().get('[data-key-counts]').classes()).toContain('flex-col')
    expect(row().get('[data-key-counts]').findAll('span').map(el => el.text())).toEqual(['a：0', 'p：0'])
    expect(row().get('[data-plan]').text()).toBe('—')
    expect(row().get('[data-reset-cards]').text()).toBe('—')
    expect(row().findAll('[data-window]').map(el => el.attributes('data-window'))).toEqual(['5h', '7d'])
    expect(row().findAll('[role="progressbar"]').every(el => el.attributes('aria-valuenow') === undefined)).toBe(true)
    expect(row().text()).not.toMatch(/999|99%|tokens|req/)
    expect(client.get).toHaveBeenCalledTimes(1)
  })

  it('GETs the linked OAuth ID only and updates plan, windows and cards on the selected row', async () => {
    records = [record(), record(8, 43)]
    await render([result(), result(43)])
    await query(8)
    expect(client.get.mock.calls.map(([path]) => path)).toEqual([`${base}/intake`, `${base}/43/quota`])
    expect(client.get.mock.calls[1][1]).toMatchObject({ adapter: 'fetch', fetchOptions: { cache: 'no-store', redirect: 'error' } })
    expect(row(8).get('[data-plan]').text()).toBe('Plus')
    expect(row(8).get('[data-reset-cards]').text()).toBe('3')
    expect(row(8).get('[data-window="5h"]').text()).toContain('25%')
    expect(row(8).get('[data-window="7d"]').text()).toContain('80%')
    expect(row().get('[data-plan]').text()).toBe('—')
    expect(row().get('[data-reset-cards]').text()).toBe('—')
    expect(client.post).not.toHaveBeenCalled()
    expect(client.patch).not.toHaveBeenCalled()
  })

  it('counts down from fetched_at rather than response arrival and cleans up its single timer', async () => {
    await render()
    vi.setSystemTime('2026-12-07T08:30:00Z')
    await query()
    expect(row().get('[data-window="5h"]').text()).toContain('1h 30m')
    expect(row().get('[data-window="7d"]').text()).toContain('1d 23h')
    expect(vi.getTimerCount()).toBe(1)
    await vi.advanceTimersByTimeAsync(60_000)
    expect(row().get('[data-window="5h"]').text()).toContain('1h 29m')
    wrapper.unmount()
    expect(vi.getTimerCount()).toBe(0)
  })

  it('renders legacy ambiguous zeros as unknown with a reason and accepts confirmed zero cards', async () => {
    await render()
    client.get.mockResolvedValueOnce({ data: quota({ primary_used_percent: 0, primary_reset_seconds: 0, weekly_used_percent: 0, weekly_reset_seconds: 3600, available_reset_count: 0, plan_type: '' }) })
    await query()
    expect(row().get('[data-reset-cards]').text()).toBe('—')
    expect(row().get('[data-reset-cards]').attributes('title')).toBe('当前接口未区分零张与查询失败')
    expect(row().get('[data-plan]').text()).toBe('—')
    expect(row().get('[data-window="5h"]').text()).not.toContain('0%')
    expect(row().get('[data-window="7d"]').text()).toContain('0%')
    client.get.mockResolvedValueOnce({ data: quota({ available_reset_count: 0, reset_cards_available: true }) })
    await query()
    expect(row().get('[data-reset-cards]').text()).toBe('0')
  })

  it('keeps null plan, percentages, cards and resets unknown', async () => {
    await render()
    client.get.mockResolvedValueOnce({ data: quota({ plan_type: null, primary_used_percent: null, primary_reset_seconds: null, weekly_used_percent: null, weekly_reset_seconds: null, available_reset_count: null }) })
    await query()
    expect(row().get('[data-plan]').text()).toBe('—')
    expect(row().get('[data-reset-cards]').text()).toBe('—')
    expect(row().get('[data-window="5h"]').text()).toBe('5h——')
    expect(row().get('[data-window="7d"]').text()).toBe('7d——')
    expect(vi.getTimerCount()).toBe(0)
  })

  it.each([
    [null, undefined, '待授权'], [42, undefined, '关联结果暂未取得'],
    [42, result(42, { status: 'published' }), '授权凭据已转移'],
    [42, result(42, { published_account_id: 99 }), '授权凭据已转移'],
    [42, result(42, { status: 'reauth_required' }), '有效授权'],
    [42, result(42, { status: 'expired' }), '有效授权'],
    [42, result(42, { status: 'error' }), '有效授权'],
    [42, result(42, { status: 'unknown' }), '有效授权'],
    [42, result(42, { error_code: 'refresh_requires_consent' }), '有效授权']
  ] as const)('disables unavailable linked state %s/%j with a reason', async (id, linked, reason) => {
    records = [record(7, id)]
    await render(linked ? [linked] : [])
    expect(refresh().attributes('disabled')).toBeDefined()
    expect(refresh().attributes('title')).toContain(reason)
    await query()
    expect(client.get).toHaveBeenCalledTimes(1)
    expect(client.post).not.toHaveBeenCalled()
  })

  it('deduplicates each busy row while allowing another row to refresh', async () => {
    records = [record(), record(8, 43)]
    await render([result(), result(43)])
    let finish!: (value: unknown) => void
    client.get.mockImplementationOnce(() => new Promise(resolve => { finish = resolve }))
    await Promise.all([refresh().trigger('click'), refresh().trigger('click')])
    expect(refresh().attributes('disabled')).toBeDefined()
    expect(refresh(8).attributes('disabled')).toBeUndefined()
    await query(8)
    finish({ data: quota({ plan_type: 'pro', available_reset_count: 5 }) }); await flushPromises()
    expect(row().get('[data-plan]').text()).toBe('Pro')
    expect(row(8).get('[data-plan]').text()).toBe('Plus')
    expect(client.get.mock.calls.map(([path]) => path)).toEqual([`${base}/intake`, `${base}/42/quota`, `${base}/43/quota`])
  })

  it.each(['network', 'invalid'])('preserves the previous successful row snapshot after %s errors', async error => {
    await render(); await query()
    if (error === 'network') client.get.mockRejectedValueOnce(new Error('private-provider-secret'))
    else client.get.mockResolvedValueOnce({ data: quota({ available_reset_count: -1 }) })
    await query()
    expect(row().get('[data-plan]').text()).toBe('Plus')
    expect(row().get('[data-reset-cards]').text()).toBe('3')
    expect(row().get('[data-window="5h"]').text()).toContain('25%')
    expect(row().get('[role="alert"]').text()).toContain('保留上次成功结果')
    expect(row().text()).not.toContain('private-provider-secret')
    expect(refresh().attributes('disabled')).toBeUndefined()
    expect(client.post).not.toHaveBeenCalled()
  })

  it('ignores a stale response after relinking even when that key is later reused', async () => {
    await render([result(), result(43)])
    let finish!: (value: unknown) => void
    client.get.mockImplementationOnce(() => new Promise(resolve => { finish = resolve }))
    await refresh().trigger('click')
    records = [record(7, 43)]; await wrapper.vm.load(); await flushPromises()
    await query()
    expect(row().get('[data-plan]').text()).toBe('Plus')
    records = [record()]; await wrapper.vm.load(); await flushPromises()
    finish({ data: quota({ plan_type: 'stale-pro' }) }); await flushPromises()
    expect(row().get('[data-plan]').text()).toBe('—')
    expect(refresh().attributes('disabled')).toBeUndefined()
  })

  it('ignores in-flight results when authorization is published and after unmount', async () => {
    await render()
    let finish!: (value: unknown) => void
    client.get.mockImplementationOnce(() => new Promise(resolve => { finish = resolve }))
    await refresh().trigger('click')
    await wrapper.setProps({ results: [result(42, { status: 'published', published_account_id: 99 })] })
    finish({ data: quota() }); await flushPromises()
    expect(row().get('[data-plan]').text()).toBe('—')
    expect(refresh().attributes('disabled')).toBeDefined()
    await wrapper.setProps({ results: [result()] })
    client.get.mockImplementationOnce(() => new Promise(resolve => { finish = resolve }))
    await refresh().trigger('click'); wrapper.unmount()
    finish({ data: quota() }); await flushPromises()
    expect(vi.getTimerCount()).toBe(0)
  })

  it('offers notes and amounts only, and omits manual recharge_cards from ledger writes', async () => {
    await render()
    await row().get('[aria-label="更多操作面板"]').trigger('click')
    const panel = new DOMWrapper(document.querySelector<HTMLElement>('[data-desk-drawer]')!)
    expect(panel.findAll('input')).toHaveLength(2)
    expect(panel.findAll('label').map(label => label.text())).toEqual(['管理备注', '成本', '收入'])
    const details = panel.get('details'); (details.element as HTMLDetailsElement).open = true; await details.trigger('toggle')
    expect(panel.find('[data-quota-refresh]').exists()).toBe(false)
    client.patch.mockResolvedValueOnce({ data: { record: record() } })
    await panel.findAll('button').find(button => button.text() === '保存修改')!.trigger('click')
    await flushPromises()
    expect(client.patch.mock.calls[0][1]).toEqual({ id: 7, admin_note: '', cost_cents: null, revenue_cents: null })
    expect(client.post).not.toHaveBeenCalled()
  })
})

describe('quota response validation', () => {
  it.each([
    null, {}, quota({ fetched_at: 'invalid' }), quota({ primary_used_percent: NaN }),
    quota({ weekly_used_percent: Infinity }), quota({ primary_reset_seconds: -1 }),
    quota({ weekly_reset_seconds: Number.MAX_SAFE_INTEGER }), quota({ available_reset_count: 0.5 }),
    { ...quota(), plan_type: 42 }, { ...quota(), available_reset_count: '3' },
    { ...quota(), reset_cards_available: 'true' }, { ...quota(), primary_window_available: 1 }
  ])('rejects malformed response %j', value => {
    expect(() => quotaSnapshot(value as DeskQuota)).toThrow('Invalid desk quota response')
  })

  it('honors explicit unavailable metadata and preserves confirmed zero utilization', () => {
    expect(quotaSnapshot(quota({ primary_window_available: false, reset_cards_available: false }))).toMatchObject({ primaryPercent: null, primaryResetAt: null, resetCards: null })
    expect(quotaSnapshot(quota({ primary_used_percent: 0, primary_reset_seconds: 0, primary_window_available: true }))).toMatchObject({ primaryPercent: 0, primaryResetAt: Date.parse(fetched) })
    expect(resetRemaining(Date.parse(fetched), Date.parse(fetched), '待刷新')).toBe('待刷新')
    expect(resetRemaining(null, Date.parse(fetched), '待刷新')).toBe('—')
  })
})
