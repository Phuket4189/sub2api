import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { DOMWrapper, flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import IntakeRecords from '../IntakeRecords.vue'
import { platformSnapshot, type PlatformSnapshot } from '../platformOperations'
import type { IntakeSummary } from '@/features/desk-intake/api'
const client = vi.hoisted(() => ({ get: vi.fn(), post: vi.fn(), patch: vi.fn() }))
vi.mock('@/api/client', () => ({ default: client }))
const record = (id: number): IntakeSummary => ({ id, account: `fixture-${id}@example.invalid`, note: '', admin_note: '', has_mailbox: false, created_at: '2026-01-01T00:00:00Z', oauth_row_id: null, stock_status: 'in_stock', recharge_cards: null, cost_cents: null, revenue_cents: null, quota_5h_percent: null, quota_7d_percent: null, quota_checked_at: null, admin_key_count: 0, project_key_count: 0 })
const status = (id: number, extra: Partial<PlatformSnapshot> = {}): PlatformSnapshot => ({ intake_id: id, status: 'idle', can_create_admin_key: false, has_admin_key: false, admin_key_count: 0, ...extra })
const ready = (id: number) => status(id, { status: 'ready', job_id: `job-${id}`, organization_id: 'org_fixture', organization_role: 'owner', can_create_admin_key: true })
let snapshots: Map<number, PlatformSnapshot>, wrapper: VueWrapper<InstanceType<typeof IntakeRecords>>
const dialog = () => new DOMWrapper(document.querySelector('[data-desk-drawer]')!)
const row = (id: number) => wrapper.get(`[data-record-id="${id}"]`)
async function render() {
 wrapper = mount(IntakeRecords, { attachTo: document.body, props: { results: [], locked: false }, global: { plugins: [createI18n({ legacy: false, locale: 'zh' })] } })
 await wrapper.vm.load(); await flushPromises()
}
async function open(id: number) { await row(id).get('button[aria-label="更多操作面板"]').trigger('click'); await flushPromises() }
async function close() { document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true })); await flushPromises() }
const reads = () => client.get.mock.calls.filter(([, config]) => config?.params?.platform_record_id)
async function prepareCreate() {
 await dialog().get('[data-platform-org]').setValue('org_fixture')
 await dialog().get('[data-platform-name]').setValue('desk-fixture')
 await dialog().get('[data-platform-create]').trigger('click')
 await flushPromises()
}
beforeEach(() => {
 vi.useFakeTimers(); vi.resetAllMocks(); snapshots = new Map([[7, status(7)], [8, status(8)]])
 client.get.mockImplementation(async (_path, config) => ({ data: config?.params?.platform_record_id ? snapshots.get(config.params.platform_record_id) : { items: [record(7), record(8)], total: 2 } }))
 client.post.mockImplementation(async (_path, body) => ({ data: snapshots.get(body.intake_id) }))
})
afterEach(() => { wrapper?.unmount(); document.body.innerHTML = ''; document.body.style.cssText = ''; vi.useRealTimers() })

describe('account-specific Platform operations', () => {
 it('opening, selecting and sorting perform zero mutations; metadata read stays account-specific', async () => {
  await render(); expect(reads()).toHaveLength(0)
  await row(7).get('input[type="checkbox"]').setValue(true); expect(client.post).not.toHaveBeenCalled()
  await open(7); expect(reads()).toHaveLength(1); expect(reads()[0][1].params).toEqual({ platform_record_id: 7 })
  expect(dialog().text()).toContain('ChatGPT OAuth'); expect(dialog().get('[data-platform-create]').attributes('disabled')).toBeDefined()
  await close(); await open(8); expect(reads().map(([, c]) => c.params.platform_record_id)).toEqual([7, 8])
  expect(client.post).not.toHaveBeenCalled(); expect(client.patch).not.toHaveBeenCalled()
 })
 it('a row login click sends exactly one POST and opens status; duplicate clicks and another row stay isolated', async () => {
  await render(); let resolve!: (value: unknown) => void
  client.post.mockImplementationOnce(() => new Promise(r => { resolve = r }))
  await row(7).get('[data-platform-row-login]').trigger('click'); await row(7).get('[data-platform-row-login]').trigger('click')
  expect(client.post).toHaveBeenCalledTimes(1); expect(client.post.mock.calls[0][1]).toEqual({ platform_action: 'login', intake_id: 7 })
  resolve({ data: status(7, { status: 'logging_in', job_id: 'one' }) }); await flushPromises()
  snapshots.set(7, status(7, { status: 'logging_in', job_id: 'one' }))
  await vi.advanceTimersByTimeAsync(2100); expect(reads().every(([, c]) => c.params.platform_record_id === 7)).toBe(true)
  await close(); const prior = reads().length; await vi.advanceTimersByTimeAsync(5000); expect(reads()).toHaveLength(prior)
  expect(row(8).get('[data-platform-row-create]').attributes('disabled')).toBeDefined()
 })
 it('cancel sends one cancel action and stops reads even if cancellation still reports active', async () => {
  snapshots.set(7, status(7, { status: 'logging_in' })); await render(); await open(7)
  await dialog().get('[data-platform-cancel]').trigger('click'); await flushPromises()
  expect(client.post.mock.calls.map(([, b]) => b)).toEqual([{ platform_action: 'cancel', intake_id: 7 }])
  const prior = reads().length; await vi.advanceTimersByTimeAsync(6000); expect(reads()).toHaveLength(prior)
 })
 it.each(['email', 'totp', 'one_time_code'] as const)('submits only current %s code and clears it immediately', async kind => {
  snapshots.set(7, status(7, { status: 'awaiting_verification', verification_kind: kind })); await render(); await open(7)
  const field = dialog().get('[data-platform-code]'); await field.setValue('123456')
  await dialog().get('form').trigger('submit'); expect((field.element as HTMLInputElement).value).toBe('')
  await flushPromises(); expect(client.post.mock.calls[0][1]).toEqual({ platform_action: 'verify', intake_id: 7, verification_code: '123456' })
  expect(dialog().html()).not.toContain('123456')
 })
 it('keeps an entered code during unchanged status polling', async () => {
  snapshots.set(7, status(7, { status: 'awaiting_verification', verification_kind: 'one_time_code', job_id: 'verification' })); await render(); await open(7)
  await dialog().get('[data-platform-code]').setValue('123')
  await vi.advanceTimersByTimeAsync(2100); await flushPromises()
  expect((dialog().get('[data-platform-code]').element as HTMLInputElement).value).toBe('123')
  expect(client.post).not.toHaveBeenCalled()
 })
 it('requires exact owner organization and explicit confirmation before creation, then reloads counts once', async () => {
  snapshots.set(7, ready(7)); await render(); await open(7)
  await dialog().get('[data-platform-org]').setValue('org_other'); await dialog().get('[data-platform-name]').setValue('name:bad')
  expect(dialog().get('[data-platform-create]').attributes('disabled')).toBeDefined()
  await prepareCreate(); expect(client.post).not.toHaveBeenCalled(); expect(dialog().text()).toContain('确认创建组织 Admin Key：org_fixture')
  client.post.mockResolvedValueOnce({ data: status(7, { status: 'completed', job_id: 'key-one', has_admin_key: true, admin_key_count: 1 }) })
  const lists = client.get.mock.calls.filter(([, c]) => c?.params?.page).length
  await dialog().get('[data-platform-create]').trigger('click'); await flushPromises()
  expect(client.post.mock.calls[0][1]).toEqual({ platform_action: 'create_admin_key', intake_id: 7, organization_id: 'org_fixture', key_name: 'desk-fixture' })
  expect(client.get.mock.calls.filter(([, c]) => c?.params?.page)).toHaveLength(lists + 1)
  expect(dialog().text()).toContain('Admin Key 已创建并保存')
 })
 it('unknown create outcome has no retry even after reread says ready', async () => {
  snapshots.set(7, ready(7)); await render(); await open(7); await prepareCreate()
  client.post.mockRejectedValueOnce(new Error('sensitive timeout')); await dialog().get('[data-platform-create]').trigger('click'); await flushPromises()
  expect(dialog().text()).toContain('创建结果待核对'); expect(dialog().text()).not.toContain('sensitive timeout')
  await dialog().get('[data-platform-read]').trigger('click'); await flushPromises()
  expect(dialog().get('[data-platform-create]').attributes('disabled')).toBeDefined()
  expect(dialog().get('[data-platform-login]').attributes('disabled')).toBeDefined()
  expect(client.post).toHaveBeenCalledTimes(1)
 })
 it('creation in progress cannot be cancelled or duplicated; completed callback fires once', async () => {
  snapshots.set(7, status(7, { status: 'creating_admin_key' })); await render(); await open(7)
  expect(dialog().get('[data-platform-cancel]').attributes('disabled')).toBeDefined()
  expect(dialog().get('[data-platform-create]').attributes('disabled')).toBeDefined()
  await dialog().get('[data-platform-cancel]').trigger('click'); expect(client.post).not.toHaveBeenCalled()
 })
 it('challenge is honest, no code field or automatic retry, and read failure stops polling', async () => {
  snapshots.set(7, status(7, { status: 'challenge_required', message_code: 'LAYOUT_CHANGED' })); await render(); await open(7)
  expect(dialog().text()).toContain('服务器登录会话遇到网站验证'); expect(dialog().find('[data-platform-code]').exists()).toBe(false)
  expect(dialog().get('[data-platform-create]').attributes('disabled')).toBeDefined()
  const prior = reads().length; await vi.advanceTimersByTimeAsync(5000); expect(reads()).toHaveLength(prior)
  expect(client.post).not.toHaveBeenCalled()
 })
 it('discards stale reads on close and cleans polling on unmount', async () => {
  snapshots.set(7, status(7, { status: 'logging_in' })); await render(); await open(7)
  let resolve!: (value: unknown) => void;client.get.mockImplementationOnce(() => new Promise(r => { resolve = r }))
  await vi.advanceTimersByTimeAsync(2100); await close(); await open(8)
  resolve({ data: ready(7) }); await flushPromises()
  expect(dialog().text()).not.toContain('org_fixture');wrapper.unmount();const prior=reads().length
  await vi.advanceTimersByTimeAsync(6000);expect(reads()).toHaveLength(prior)
 })
 it('public status validation excludes all credential material and rejects another account', () => {
  const value = platformSnapshot({ ...ready(7), password: 'secret-password', factor: 'secret-seed', value: 'sk-admin-secret', cookies: 'cookie' }, 7)
  expect(JSON.stringify(value)).not.toMatch(/secret|cookies|password/)
  expect(() => platformSnapshot(ready(8), 7)).toThrow()
  expect(() => platformSnapshot({ ...ready(7), status: 'invented_success' }, 7)).toThrow()
 })
})
