import { mount, flushPromises } from '@vue/test-utils'
import { afterEach, describe, expect, it, vi } from 'vitest'
import type { Account } from '@/types'
import AccountIntelligenceDialog from '../AccountIntelligenceDialog.vue'

const { post, run } = vi.hoisted(() => ({ post: vi.fn(), run: vi.fn() }))
vi.mock('@/api/admin/intelligentTests', () => ({
  runIntelligentTest: run,
  intelligenceVerdict: (record: { evaluation?: { answer_verdict?: string } }) => {
    const value = record.evaluation?.answer_verdict
    return value === 'correct' || value === 'incorrect' ? value : null
  },
  listIntelligentHistory: vi.fn().mockResolvedValue([])
}))
vi.mock('@/api/admin/accounts', () => ({ default: {}, getAvailableModels: async () => [
  { id: 'text-a', display_name: 'A' }, { id: 'text-b', display_name: 'B' }, { id: 'image-model', display_name: 'Image' }
] }))
vi.mock('@/api/client', () => ({ apiClient: { post }, buildApiUrl: (path: string) => path }))
vi.mock('vue-i18n', async () => ({ ...await vi.importActual<typeof import('vue-i18n')>('vue-i18n'),
  useI18n: () => ({ t: (key: string) => key, locale: 'en' }) }))
const panel = () => mount(AccountIntelligenceDialog, {
  props: { account: { id: 39, platform: 'openai', type: 'oauth', name: 'Account' } as Account },
  global: { stubs: { BaseDialog: { template: '<div><slot/><slot name="footer"/></div>' }, Icon: true } }
})

afterEach(() => { vi.unstubAllGlobals(); post.mockReset(); run.mockReset() })
describe('standalone account intelligence dialog', () => {
  it('runs selected text models as independent sequential samples', async () => {
    run.mockImplementation(async (_id: number, _kind: string, model: string) => ({
      status: 'completed', result: model === 'text-a' ? '21' : '20', error_message: '',
      evaluation: { answer_verdict: model === 'text-a' ? 'correct' : 'incorrect' }
    }))
    const view = panel()
    await flushPromises()
    expect(view.findAll('input[type=checkbox]')).toHaveLength(2)
    await view.get('input[value="text-b"]').setValue(true)
    await view.get('input[type=number]').setValue('2')
    await view.findAll('button').find(b => b.text().endsWith('.run'))!.trigger('click')
    await flushPromises()
    expect(run).toHaveBeenCalledTimes(4)
    expect(run.mock.calls.map(c => c.slice(0, 3))).toEqual(['text-a', 'text-a', 'text-b', 'text-b'].map(model => [39, 'candy', model]))
    expect(view.findAll('article').map(article => article.get('pre').text())).toEqual(['21','21','20','20'])
  })
  it('sends only the selected model for a manual state check and presents both steps', async () => {
    post.mockResolvedValueOnce({ data: { first: { status: 200, duration_ms: 12 }, continuation: { status: 200, duration_ms: 34 },
      signal: 'reissued', reported_model:'reported', finished_at:'2026-11-27T00:00:00Z' } })
    const view = panel()
    await flushPromises()
    await view.findAll('button').find(b => b.text().endsWith('.probe'))!.trigger('click')
    await view.findAll('button').find(b => b.text().endsWith('.startProbe'))!.trigger('click')
    await flushPromises()
    expect(post).toHaveBeenCalledWith('/admin/accounts/39/state-probe', { model_id:'text-a' }, expect.any(Object))
    expect(view.text()).toContain('.reissued')
    expect(view.text()).toContain('HTTP 200 · 12 ms')
    expect(view.text()).toContain('HTTP 200 · 34 ms')
  })
})
