import { mount, flushPromises } from '@vue/test-utils'
import { describe, it, vi, expect } from 'vitest'
import { createI18n } from 'vue-i18n'
import deskOps from '@/i18n/locales/zh/deskOps'
import View from '../AccountDeskSettingsView.vue'

const api = vi.hoisted(() => ({ get: vi.fn(), put: vi.fn() }))
vi.mock('@/api/client', () => ({ apiClient: api }))

describe('account operations controls', () => {
  it('loads read-only and saves only the chosen configuration', async () => {
    const alerts = { enabled: false, recipient: '', balance_low: true, weekly_quota: false, cooldown_minutes: 60 }
    const pool = { enabled: false, remaining_percent: 20, count: 4, scope: 'all', window: 'any', interval_seconds: 300, email: '' }
    api.get.mockImplementation(async (url: string) => ({ data: url.endsWith('/config') ? { config: alerts, smtp_configured: false } : { config: pool } }))
    api.put.mockImplementation(async (_url: string, body: unknown) => ({ data: body }))
    const wrapper = mount(View, { global: { plugins: [createI18n({ legacy: false, locale: 'zh', messages: { zh: { deskOps } } })], stubs: { AppLayout: { template: '<main><slot/></main>' }, RouterLink: true, Icon: true } } })
    await flushPromises()
    const forms = wrapper.findAll('form'); expect(forms).toHaveLength(2)
    expect(api.put).not.toHaveBeenCalled()
    await forms[0].get('input[type="number"]').setValue(90)
    expect(forms[1].get('button').attributes('disabled')).toBeDefined()
    await forms[0].trigger('submit'); await flushPromises()
    expect(api.put).toHaveBeenCalledTimes(1)
    expect(api.put).toHaveBeenCalledWith('/admin/account-ops/config', { ...alerts, cooldown_minutes: 90 })
    expect(forms[0].get('button').attributes('disabled')).toBeDefined()
    wrapper.unmount()
  })
})
