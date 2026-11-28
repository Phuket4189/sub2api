import { beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import TicketHealthStrip from '../TicketHealthStrip.vue'
import TicketHealthSettingsDialog from '../TicketHealthSettingsDialog.vue'

const api = vi.hoisted(() => ({ get: vi.fn(), put: vi.fn() }))
vi.mock('@/api/client', () => ({ apiClient: api }))
vi.mock('vue-i18n', () => ({ useI18n: () => ({ t: (key: string) => key }) }))
const buckets = Array.from({ length: 6 }, (_, i) => ({ start: new Date(Date.UTC(2026, 7, 4, 18+i)).toISOString(),
  issued: i === 1 || i === 5 ? 2 : 0, stable: i === 2 || i === 5 ? 4 : 0,
  anomaly: i === 4 || i === 5 ? 1 : 0, unknown: i === 2 || i === 3 || i === 5 ? 1 : 0 }))

describe('ticket health controls', () => {
  beforeEach(() => { api.get.mockReset(); api.put.mockReset() })
  it('shows one hour per segment, mixed counts on keyboard focus and explicit unavailable state', async () => {
    const w = mount(TicketHealthStrip, { props: { health: { streak: 3, auto_paused: true, buckets } }, global: { stubs: { Teleport: true } } })
    expect(w.findAll('[data-kind]').map(n => n.attributes('data-kind'))).toEqual(['empty', 'issued', 'stable', 'unknown', 'anomaly', 'anomaly'])
    expect(w.text()).toContain('×3')
    expect(w.text()).toContain('ticketHealth.paused')
    const bars = w.findAll('button')
    expect(bars).toHaveLength(6)
    expect(bars.every(bar => bar.text() === '' && !!bar.attributes('aria-label'))).toBe(true)
    await bars[5].trigger('focus')
    expect(bars[5].attributes('aria-describedby')).toBe(w.get('[role=tooltip]').attributes('id'))
    expect(w.get('[role=tooltip]').text()).toContain('2026-08-04 23:00–2026-08-05 00:00 UTC')
    expect(w.findAll('dd').map(n => n.text())).toEqual(['2','4','1','1'])
    await bars[5].trigger('keydown.esc')
    expect(w.find('[role=tooltip]').exists()).toBe(false)
    await bars[0].trigger('mouseenter')
    expect(w.get('[role=tooltip]').text()).toContain('ticketHealth.empty')
    expect(w.findAll('dd').map(n => n.text())).toEqual(['0','0','0','0'])
    await bars[3].trigger('click')
    expect(w.get('[role=tooltip]').text()).toContain('2026-08-04 21:00–22:00 UTC')
    expect(w.findAll('dd').map(n => n.text())).toEqual(['0','0','0','1'])
    await w.setProps({ unavailable: true })
    expect(w.find('[data-ticket-unavailable]').exists()).toBe(true)
    expect(w.find('[data-kind]').exists()).toBe(false)
    w.unmount()
  })

  it('reads the persisted threshold and validates before saving', async () => {
    api.get.mockResolvedValue({ data: { threshold: 3 } })
    api.put.mockRejectedValueOnce(new Error('write failed')).mockResolvedValue({ data: { threshold: 0 } })
    const w = mount(TicketHealthSettingsDialog, { global: { stubs: { BaseDialog: { template: '<div><slot/><slot name="footer"/></div>' } } } })
    await flushPromises()
    expect(api.get).toHaveBeenCalledWith('/admin/settings/ticket-health')
    expect(w.get('input').element.value).toBe('3')
    for (const value of ['', '-1', '21', '1.5']) {
      await w.get('input').setValue(value)
      expect(w.get('[type=submit]').attributes('disabled')).toBeDefined()
      await w.get('form').trigger('submit')
    }
    expect(api.put).not.toHaveBeenCalled()
    await w.get('input').setValue('20')
    await w.get('form').trigger('submit')
    await flushPromises()
    expect(w.get('[role=alert]').text()).toContain('saveFailed')
    expect(w.emitted('close')).toBeUndefined()
    await w.get('input').setValue('0')
    await w.get('form').trigger('submit')
    await flushPromises()
    expect(api.put).toHaveBeenLastCalledWith('/admin/settings/ticket-health', { threshold: 0 })
    expect(w.emitted('close')).toHaveLength(1)
    w.unmount()
  })

  it('never substitutes a default for a failed settings read', async () => {
    api.get.mockRejectedValueOnce(new Error('read failed')).mockResolvedValue({ data: { threshold: 0 } })
    const w = mount(TicketHealthSettingsDialog, { global: { stubs: { BaseDialog: { template: '<div><slot/><slot name="footer"/></div>' } } } })
    await flushPromises()
    expect(w.get('input').element.value).toBe('')
    expect(w.get('[role=alert]').text()).toContain('loadFailed')
    expect(w.get('[type=submit]').attributes('disabled')).toBeDefined()
    await w.get('form button').trigger('click')
    await flushPromises()
    expect(w.get('input').element.value).toBe('0')
    w.unmount()
  })
})
