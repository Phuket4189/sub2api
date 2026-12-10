import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import AuditFeed from '../AuditFeed.vue'

const client = vi.hoisted(() => ({ get: vi.fn() }))
vi.mock('@/api/client', () => ({ default: client }))

const row = (id: number, action = 'platform', status = 'completed') => ({
  id, intake_id: 7, job_id: action === 'platform' ? 'job-one' : '',
  timestamp: new Date(Date.UTC(2026, 11, 1, 0, 0, id)).toISOString(), action, status,
  message_code: 'secret raw error', changed_fields: ['admin_note', 'secret raw field'], password: 'secret raw credential'
})
const counts = { success: 13, failed: 2, processing: 1 }
const page = (events: ReturnType<typeof row>[], next_before_id?: number, totals = counts) => ({ data: { events, counts: totals, next_before_id } })
const requests = () => client.get.mock.calls.map(([, cfg]) => cfg.params)
const lines = () => wrapper.findAll('li').map(el => el.text())
function pendingPage() {
  let resolve!: (response: ReturnType<typeof page>) => void
  const promise = new Promise<ReturnType<typeof page>>(done => { resolve = done })
  return { promise, resolve }
}
let wrapper: VueWrapper
async function render(props: Partial<InstanceType<typeof AuditFeed>['$props']> = {}) {
  wrapper = mount(AuditFeed, { props, global: { plugins: [createI18n({ legacy: false, locale: 'zh' })] } })
  await flushPromises()
}
async function submit() {
  await wrapper.get('form').trigger('submit')
  await flushPromises()
}
beforeEach(() => { vi.resetAllMocks(); vi.useFakeTimers() })
afterEach(() => { if (wrapper?.exists()) wrapper.unmount(); vi.useRealTimers() })

describe('read-only operation log', () => {
  it('automatically joins three pages and sorts unique rows by timestamp, then ID, without navigation', async () => {
    const added = { ...row(6, 'account_added'), timestamp: row(1).timestamp }
    const updated = row(4, 'account_updated')
    const deleted = { ...row(2, 'account_deleted'), timestamp: updated.timestamp, intake_id: 8 }
    client.get.mockResolvedValueOnce(page([updated, added], 4))
      .mockResolvedValueOnce(page([updated, deleted], 2))
      .mockResolvedValueOnce(page([row(1)], undefined, { success: 0, failed: 0, processing: 0 }))
    await render({ accountLabel: id => id === 7 ? 'Account Seven' : undefined })

    expect(requests()).toEqual([{ audit: 1 }, { audit: 1, before_id: 4 }, { audit: 1, before_id: 2 }])
    expect(lines()).toEqual([
      expect.stringContaining('[completed] 管理备注 · Account Seven'),
      expect.stringContaining('[account_added] 新增账号 · 已完成 · 管理备注 · Account Seven'),
      expect.stringContaining('[account_deleted] 删除账号 · 已完成 · 管理备注 · #8'),
      expect.stringContaining('[account_updated] 修改账号 · 已完成 · 管理备注 · Account Seven')
    ])
    expect(wrapper.get('dl').text()).toBe('成功13失败2处理中1')
    expect(wrapper.find('nav, li button, a, [aria-expanded]').exists()).toBe(false)
    expect(wrapper.html()).not.toContain('secret raw')
  })

  it.each([
    ['DESK_AUTH_CHECKED', '已核验操作权限'], ['DESK_DISPATCHING', '提交执行请求'], ['DESK_REQUEST_SENT', '账号台已发出请求'],
    ['DESK_REPLY_RECEIVED', '账号台已收到回复'], ['DESK_WAIT_TIMEOUT', '账号台等待回复超时'], ['DESK_RESPONSE_UNAVAILABLE', '账号台未取得有效回复']
  ])('renders the timestamp, recorded stage, notes and account inline for %s', async (code, text) => {
    client.get.mockResolvedValueOnce(page([{ ...row(1), message_code: code }]))
    await render({ mode: 'summary', intakeId: 7, jobId: 'job-one' })
    const time = wrapper.get('li time')
    expect(time.attributes('datetime')).toBe(row(1).timestamp)
    expect(time.text()).toMatch(/^\[\d{4}\/\d{2}\/\d{2} \d{2}:\d{2}:\d{2}\]$/)
    const line = wrapper.get('li').text()
    expect(line).toContain(`${time.text()} [${code.toLowerCase()}]`)
    expect(line).toContain(text)
    expect(line).toMatch(/管理备注 · #7$/)
    expect(wrapper.find('a, li button, [aria-expanded]').exists()).toBe(false)
    expect(requests()).toEqual([{ audit: 1, intake_id: 7, job_id: 'job-one' }])
  })

  it('polls at five seconds and reads intervening pages until it reaches a cached event', async () => {
    client.get.mockResolvedValueOnce(page([row(2), row(1)]))
      .mockResolvedValueOnce(page([row(6), row(5)], 5))
      .mockResolvedValueOnce(page([row(4), row(3)], 3))
      .mockResolvedValueOnce(page([row(2)], 2))
    await render({ mode: 'summary', intakeId: 7, jobId: 'job-one' })
    const filter = { audit: 1, intake_id: 7, job_id: 'job-one' }
    await vi.advanceTimersByTimeAsync(4999)
    expect(requests()).toEqual([filter])
    await vi.advanceTimersByTimeAsync(1)
    expect(requests()).toEqual([filter, filter, { ...filter, before_id: 5 }, { ...filter, before_id: 3 }])
    expect(wrapper.findAll('time').map(el => el.attributes('datetime'))).toEqual([1, 2, 3, 4, 5, 6].map(id => row(id).timestamp))

    const inFlight = pendingPage()
    client.get.mockReturnValueOnce(inFlight.promise)
    await vi.advanceTimersByTimeAsync(10000)
    expect(requests()).toHaveLength(5)
    const signal = client.get.mock.calls[4][1].signal
    wrapper.unmount()
    expect(signal.aborted).toBe(true)
    inFlight.resolve(page([row(8)], 8))
    await vi.advanceTimersByTimeAsync(15000)
    expect(requests()).toHaveLength(5)
  })

  it('retains server filters across cursors and drops events that leave a result set on refresh', async () => {
    client.get.mockResolvedValueOnce(page([]))
    await render()
    const filters = { action: 'platform', intake_id: 7, result: 'processing', from_date: '2026-12-01', to_date: '2026-12-07' }
    for (const [key, value] of Object.entries(filters)) await wrapper.get(`[name="${key}"]`).setValue(String(value))
    const processing = (id: number) => row(id, 'platform', 'logging_in')
    client.get.mockResolvedValueOnce(page([processing(4)], 4)).mockResolvedValueOnce(page([processing(2)]))
    await submit()
    expect(lines()).toHaveLength(2)
    client.get.mockResolvedValueOnce(page([processing(4)], 4)).mockResolvedValueOnce(page([processing(1)]))
    await vi.advanceTimersByTimeAsync(5000)
    const filter = { audit: 1, ...filters }
    expect(requests()).toEqual([{ audit: 1 }, filter, { ...filter, before_id: 4 }, filter, { ...filter, before_id: 4 }])
    expect(wrapper.findAll('time').map(el => el.attributes('datetime'))).toEqual([row(1).timestamp, row(4).timestamp])
    client.get.mockResolvedValueOnce(page([]))
    await wrapper.get('form button[type="button"]').trigger('click'); await flushPromises()
    expect(requests().at(-1)).toEqual({ audit: 1 })
    expect(wrapper.text()).toContain('暂无操作日志')
  })

  it('aborts an older cursor when the result changes and ignores its late response', async () => {
    const stale = pendingPage()
    client.get.mockResolvedValueOnce(page([]))
    await render()
    client.get.mockResolvedValueOnce(page([row(4)], 4)).mockReturnValueOnce(stale.promise)
    await wrapper.get('[name="result"]').setValue('success'); await submit()
    const signal = client.get.mock.calls[2][1].signal
    client.get.mockResolvedValueOnce(page([{ ...row(5, 'platform', 'failed'), message_code: 'WORKER_UNAVAILABLE' }]))
    await wrapper.get('[name="result"]').setValue('failed'); await submit()
    expect(signal.aborted).toBe(true)
    stale.resolve(page([row(3)], 3)); await flushPromises()
    expect(requests()).toEqual([{ audit: 1 }, { audit: 1, result: 'success' }, { audit: 1, result: 'success', before_id: 4 }, { audit: 1, result: 'failed' }])
    expect(lines()).toEqual([expect.stringContaining('[worker_unavailable]')])
    expect(wrapper.get('li').text()).toContain('账号台未收到执行器的有效结果')
    expect(wrapper.get('li span').classes()).toContain('text-red-700')
  })

  it.each([{ status: 401 }, { response: { status: 403 } }])('clears rows and counts and stops polling when log access is revoked (%j)', async error => {
    client.get.mockResolvedValueOnce(page([row(1)]))
    await render()
    expect(lines()).toHaveLength(1)
    client.get.mockResolvedValueOnce(page([row(3)], 3)).mockRejectedValueOnce({ ...error, message: 'secret raw error' })
    await vi.advanceTimersByTimeAsync(5000)
    expect(wrapper.get('[role="alert"]').text()).toContain('权限')
    expect(wrapper.find('li, dl').exists()).toBe(false)
    expect(wrapper.html()).not.toContain('secret raw')
    await vi.advanceTimersByTimeAsync(15000)
    expect(requests()).toHaveLength(3)
  })

  it('ignores late account reads and permits retry after a malformed response', async () => {
    const stale = pendingPage()
    client.get.mockReturnValueOnce(stale.promise).mockResolvedValueOnce({ data: { events: 'secret raw error' } })
    await render({ mode: 'summary', intakeId: 7 })
    await wrapper.setProps({ intakeId: 8 }); await flushPromises()
    stale.resolve(page([row(1)])); await flushPromises()
    expect(wrapper.get('[role="alert"]').text()).toContain('日志加载失败')
    expect(wrapper.find('li').exists()).toBe(false)
    expect(wrapper.html()).not.toContain('secret raw')
    client.get.mockResolvedValueOnce(page([]))
    await wrapper.get('header button').trigger('click'); await flushPromises()
    expect(requests().at(-1)).toEqual({ audit: 1, intake_id: 8 })
    expect(wrapper.text()).toContain('暂无操作日志')
    expect(wrapper.find('[role="alert"]').exists()).toBe(false)
  })
})
