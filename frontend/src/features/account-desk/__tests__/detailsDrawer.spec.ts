import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount, DOMWrapper, type VueWrapper } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import IntakeRecords from '../IntakeRecords.vue'
import AccountDeskView from '@/views/admin/AccountDeskView.vue'
import type { IntakeSummary } from '@/features/desk-intake/api'

const client = vi.hoisted(() => ({ get: vi.fn(), post: vi.fn(), patch: vi.fn() }))
vi.mock('@/api/client', () => ({ default: client }))
vi.mock('@/api', () => ({ totpAPI: { stepUp: vi.fn() } }))
vi.mock('@/stores', () => ({ useAppStore: () => ({ showError: vi.fn() }) }))
vi.mock('@/components/layout/AppLayout.vue', () => ({ default: { template: '<main><slot /></main>' } }))
const base = '/admin/account-desk'
const record: IntakeSummary = {
  id: 7, account: 'fixture@example.invalid', note: 'Public team', admin_note: 'Operator note', has_mailbox: true,
  created_at: '2026-12-07T08:00:00Z', oauth_row_id: null, recharge_cards: 99, stock_status: 'in_stock',
  cost_cents: 1250, revenue_cents: 2000, quota_5h_percent: null, quota_7d_percent: null, quota_checked_at: null,
  admin_key_count: 2, project_key_count: 5
}
let wrapper: VueWrapper
let host: HTMLDivElement
let background: HTMLButtonElement
const i18n = () => createI18n({ legacy: false, locale: 'zh' })
const dialog = () => new DOMWrapper(document.querySelector<HTMLElement>('[data-desk-drawer]')!)
const trigger = () => wrapper.get('button[aria-label="更多操作面板"]')
async function render() {
  wrapper = mount(IntakeRecords, { attachTo: host, props: { results: [], locked: false }, global: { plugins: [i18n()] } })
  await (wrapper.vm as unknown as { load(): Promise<void> }).load(); await flushPromises()
}
async function open() { (trigger().element as HTMLButtonElement).focus(); await trigger().trigger('click'); await flushPromises() }
async function esc() { document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true, cancelable: true })); await flushPromises() }
beforeEach(() => {
  vi.resetAllMocks()
  host = document.createElement('div'); document.body.appendChild(host)
  background = document.createElement('button'); background.textContent = 'Background'; document.body.appendChild(background)
  client.get.mockImplementation(async (path, config) => ({ data: config?.params?.audit ? { events: [], counts: { success: 0, failed: 0, processing: 0 } } : config?.params?.platform_record_id ? { intake_id: 7, status: 'idle', can_create_admin_key: false, has_admin_key: false, admin_key_count: 0 } : path === base ? { items: [] } : { items: [record], total: 1 } }))
})
afterEach(() => { wrapper?.unmount(); document.body.innerHTML = ''; document.body.style.cssText = ''; vi.restoreAllMocks() })

describe('account details drawer', () => {
  it('loads only the two account sources, removes the platform panel, and stacks Key labels', async () => {
    wrapper = mount(AccountDeskView, { attachTo: host, props: { standaloneIntakeAvailable: true }, global: { plugins: [i18n()], stubs: { RouterLink: true } } })
    await flushPromises()
    expect(client.get.mock.calls.filter(([, c]) => !c?.params?.audit).map(([p]) => p)).toEqual([base, `${base}/intake`])
    expect(wrapper.find('[data-audit-feed]').exists()).toBe(false)
    expect(client.get).toHaveBeenCalledTimes(2)
    const log = wrapper.get('button[aria-haspopup="dialog"]')
    expect(log.text()).toBe('操作日志'); expect(log.element.nextElementSibling?.getAttribute('to')).toBe('/admin/account-desk/settings')
    await log.trigger('click'); await flushPromises()
    expect(document.querySelector('[role="dialog"] [data-audit-feed]')?.textContent).toContain('操作日志总览')
    await esc(); expect(document.activeElement).toBe(log.element)
    expect(wrapper.text()).not.toContain('OpenAI 平台凭据与 API Key')
    const keys = wrapper.get('[data-key-counts]')
    expect(keys.classes()).toContain('flex-col')
    expect(keys.findAll('span').map(el => el.text())).toEqual(['a：2', 'p：5'])
    await open(); await esc()
    expect(client.get).toHaveBeenCalledTimes(4)
    expect(client.get.mock.calls.map(([, c]) => c?.params)).toEqual(expect.arrayContaining([{ platform_record_id: 7 }, { audit: 1 }]))
    expect(client.post).not.toHaveBeenCalled(); expect(client.patch).not.toHaveBeenCalled()
  })
  it('opens as a modal right-side drawer with public details, fixed sections, and no secret controls', async () => {
    await render(); await open()
    const d = dialog()
    expect(d.attributes('role')).toBe('dialog'); expect(d.attributes('aria-modal')).toBe('true')
    expect(d.classes()).toEqual(expect.arrayContaining(['right-0', 'inset-y-0', 'max-w-[680px]', 'flex-col']))
    expect(d.get('[data-desk-drawer-body]').classes()).toContain('overflow-y-auto')
    expect(d.get('[data-desk-drawer-footer]').classes()).toContain('shrink-0')
    expect(document.getElementById(d.attributes('aria-labelledby'))?.textContent).toBe('更多操作面板')
    for (const text of [record.account, '待授权', '已配置', 'Public team', 'Operator note', '12.50', '20.00', '套餐类型', '用量窗口', 'a：2', 'p：5']) expect(d.text()).toContain(text)
    expect(d.find('details').attributes('open')).toBeUndefined()
    expect(d.find('input[type="password"]').exists()).toBe(false)
    expect(d.text()).not.toMatch(/显示验证码|删除|查看密码/)
    expect(client.get).toHaveBeenCalledTimes(2); expect(client.patch).not.toHaveBeenCalled(); expect(client.post).not.toHaveBeenCalled()
    await new DOMWrapper(document.querySelector('[data-desk-drawer-backdrop]')!).trigger('click')
    expect(document.querySelector('[role="dialog"]')).toBeNull()
  })
  it('traps forward/backward tab, prevents background focus, and returns focus on ESC', async () => {
    await render(); await open()
    const d = dialog(), first = d.findAll('button')[0].element as HTMLButtonElement
    const last = d.get('[data-desk-drawer-footer] button').element as HTMLButtonElement
    expect(document.activeElement).toBe(first)
    expect(document.body.style.overflow).toBe('hidden'); expect(host.hasAttribute('inert')).toBe(true)
    first.dispatchEvent(new KeyboardEvent('keydown', { key: 'Tab', shiftKey: true, bubbles: true, cancelable: true }))
    expect(document.activeElement).toBe(last)
    last.dispatchEvent(new KeyboardEvent('keydown', { key: 'Tab', bubbles: true, cancelable: true }))
    expect(document.activeElement).toBe(first)
    background.focus(); expect(document.activeElement).toBe(first)
    await esc()
    expect(document.activeElement).toBe(trigger().element)
    expect(host.hasAttribute('inert')).toBe(false); expect(document.body.style.overflow).toBe('')
  })
  it('restores earlier scroll/inert state and detaches focus handlers on unmount', async () => {
    document.body.style.overflow = 'auto'; document.body.style.paddingRight = '7px'; background.setAttribute('inert', 'prior')
    await render(); await open(); wrapper.unmount()
    expect(document.body.style.overflow).toBe('auto'); expect(document.body.style.paddingRight).toBe('7px')
    expect(background.getAttribute('inert')).toBe('prior'); background.removeAttribute('inert'); background.focus()
    expect(document.activeElement).toBe(background); expect(document.querySelector('[role="dialog"]')).toBeNull()
  })
  it('guards ESC, backdrop, close and duplicate saves while preserving errors and draft', async () => {
    await render(); await open()
    const d = dialog()
    const details = d.get('details'); (details.element as HTMLDetailsElement).open = true; await details.trigger('toggle')
    await d.get('textarea').setValue('Changed note')
    let fail!: (error: unknown) => void
    client.patch.mockImplementationOnce(() => new Promise((_resolve, reject) => { fail = reject }))
    const save = d.get('[data-desk-drawer-footer] .btn-primary')
    await save.trigger('click'); await save.trigger('click')
    expect(client.patch).toHaveBeenCalledTimes(1)
    expect(client.patch.mock.calls[0][0]).toBe(`${base}/intake/ledger`)
    expect(client.patch.mock.calls[0][1]).toEqual({ id: 7, admin_note: 'Changed note', cost_cents: 1250, revenue_cents: 2000 })
    await esc(); await new DOMWrapper(document.querySelector('[data-desk-drawer-backdrop]')!).trigger('click')
    expect(document.querySelector('[role="dialog"]')).not.toBeNull()
    expect(d.findAll('button').filter(button => button.attributes('disabled') === undefined)).toHaveLength(0)
    fail(new Error('private raw error')); await flushPromises()
    expect(d.get('[role="alert"]').text()).toBe('保存失败，请重试。')
    expect(d.text()).not.toContain('private raw error')
    expect((d.get('textarea').element as HTMLTextAreaElement).value).toBe('Changed note')
    await esc(); expect(document.querySelector('[role="dialog"]')).toBeNull()
  })
})
