import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { enableAutoUnmount, flushPromises, mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import CyberAuditView from '@/views/admin/CyberAuditView.vue'
import { messages } from '../messages'

const http = vi.hoisted(() => ({ get: vi.fn(), put: vi.fn(), post: vi.fn() }))
vi.mock('@/api/client', () => ({ apiClient: http }))
vi.mock('@/components/layout/AppLayout.vue', () => ({ default: { template: '<div><slot/></div>' } }))
enableAutoUnmount(afterEach)

const config = {
  audit_enabled: true, guardrail_model_enabled: false, block_enabled: false, guardrail_fail_closed: false,
  retention_enabled: false, retain_normal_enabled: false, normal_retention_days: null, normal_retention_infinite: true,
  guardrail_base_url: 'https://sidecar.invalid', guardrail_model: 'test', guardrail_timeout_ms: 3000,
  forward_enabled: false, target_url: '', target_mode: 'raw_envelope', target_model: 'test',
  auth_header_name: 'Authorization', extra_headers: {}, forward_scope: 'all', sample_rate: 1, protocols: [],
  timeout_ms: 3000, max_concurrency: 8, max_body_bytes: 262144, local_storage_dir: '',
  has_auth_token: true, has_guardrail_api_key: true,
}
const status = { total_observed: 2, non_compliant_saved: 0, normal_saved: 0, forward_sent: 0, forward_succeeded: 0,
  forward_failed: 0, dropped_queue_full: 0, total_disk_bytes: 0 }
beforeEach(() => {
  vi.resetAllMocks()
  http.get.mockImplementation(async (url: string) => ({ data: url.endsWith('/config') ? config : status }))
  http.put.mockImplementation(async (_: string, patch: object) => ({ data: { ...config, ...patch } }))
})

async function open(locale = 'en') {
  const i18n = createI18n({ legacy: false, locale, messages: {
    en: { cyberControls: messages.en }, zh: { cyberControls: messages.zh },
  } })
  const view = mount(CyberAuditView, { global: { plugins: [i18n], stubs: { teleport: true } } })
  await flushPromises()
  return view
}

describe('Cyber audit editor', () => {
  it('renders site Chinese, reads only config/status and starts clean', async () => {
    const view = await open('zh')
    expect(view.get('h1').text()).toBe('Cyber 审计与转发')
    expect(view.text()).toContain('打开页面不会改变当前生效的策略')
    expect(http.get.mock.calls.map(c => c[0])).toEqual(['/admin/test-forward/config', '/admin/test-forward/status'])
    expect(view.get('[data-test="save-config"]').attributes('disabled')).toBeDefined()
    expect(http.post).not.toHaveBeenCalled()
    expect(http.put).not.toHaveBeenCalled()
  })

  it('treats headers-only edits as dirty and confirms one changed-only PUT', async () => {
    const view = await open()
    const save = view.get('[data-test="save-config"]')
    await view.get('textarea').setValue('{"X-Trace":"example"}')
    expect(save.attributes('disabled')).toBeUndefined()
    await save.trigger('click')
    expect(http.put).not.toHaveBeenCalled()
    await view.get('.modal-footer button:last-child').trigger('click')
    await flushPromises()
    expect(http.put.mock.calls).toEqual([['/admin/test-forward/config', { extra_headers: { 'X-Trace': 'example' } }]])
    expect(save.attributes('disabled')).toBeDefined()
  })

  it('keeps trailing commas while typing and refreshes only after confirmation', async () => {
    const view = await open()
    const protocols = view.get<HTMLInputElement>('[data-test="protocols"]')
    await protocols.setValue('messages,')
    expect(protocols.element.value).toBe('messages,')
    await protocols.setValue('messages, responses')
    await view.get('[data-test="refresh"]').trigger('click')
    await view.get('.modal-footer button:first-child').trigger('click')
    expect(protocols.element.value).toBe('messages, responses')
    expect(http.get).toHaveBeenCalledTimes(2)
    await view.get('[data-test="refresh"]').trigger('click')
    await view.get('.modal-footer button:last-child').trigger('click')
    await flushPromises()
    expect(protocols.element.value).toBe('')
    expect(http.get).toHaveBeenCalledTimes(4)
    expect(http.put).not.toHaveBeenCalled()
  })

  it('rejects invalid headers, days, and non-integer limits before confirmation', async () => {
    const view = await open()
    const save = view.get('[data-test="save-config"]')
    await view.get('textarea').setValue('not-json')
    await save.trigger('click')
    expect(view.get('[role="alert"]').text()).toContain('JSON')
    await view.get('textarea').setValue('{}')
    await view.get('select').setValue('finite')
    const days = view.get('input[max="3650"]')
    await days.setValue('3651')
    await save.trigger('click')
    expect(view.get('[role="alert"]').text()).toContain('Days')
    await days.setValue('20')
    await view.get('input[max="64"]').setValue('1.5')
    await save.trigger('click')
    expect(view.get('[role="alert"]').text()).toContain('concurrency')
    expect(view.find('[role="dialog"]').exists()).toBe(false)
    expect(http.put).not.toHaveBeenCalled()
  })

  it('does not combine clearing and setting keys, or probe unsaved keys', async () => {
    const view = await open()
    const key = view.get<HTMLInputElement>('[data-test="guardrail-key"]')
    const clear = view.get('[data-test="clear-guardrail_api_key"]')
    expect(key.element.value).toBe('')
    await clear.setValue(true)
    expect(key.attributes('disabled')).toBeDefined()
    await clear.setValue(false)
    await key.setValue('synthetic-test-value')
    expect(clear.attributes('disabled')).toBeDefined()
    await view.get('[data-test="probe-guardrail"]').trigger('click')
    expect(http.post).not.toHaveBeenCalled()
    http.post.mockResolvedValue({ data: { success: false, model: 'test', latency_ms: 1, ready_status_code: 503, models_status_code: 200 } })
    await view.get('.modal-footer button:last-child').trigger('click')
    await flushPromises()
    expect(http.post.mock.calls).toEqual([['/admin/test-forward/guardrail/probe', {}]])
    expect(view.get('[data-test="probe-result"]').text()).toContain('503')
    expect(http.put).not.toHaveBeenCalled()
  })

  it('keeps drafts on failure without echoing raw errors', async () => {
    const view = await open()
    http.put.mockRejectedValue(new Error('synthetic-secret'))
    await view.get('[data-test="audit_enabled"]').setValue(false)
    await view.get('[data-test="save-config"]').trigger('click')
    await view.get('.modal-footer button:last-child').trigger('click')
    await flushPromises()
    expect(view.get('[role="alert"]').text()).toContain('Save failed')
    expect(view.text()).not.toContain('synthetic-secret')
    expect(view.get('[data-test="save-config"]').attributes('disabled')).toBeUndefined()
  })
})
