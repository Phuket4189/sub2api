import { mount, flushPromises } from '@vue/test-utils'
import { afterEach, describe, expect, it, vi } from 'vitest'
import type { Account } from '@/types'
import AccountIntelligenceDialog from '../AccountIntelligenceDialog.vue'

const { post } = vi.hoisted(() => ({ post: vi.fn() }))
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

afterEach(() => { vi.unstubAllGlobals(); post.mockReset() })
describe('standalone account intelligence dialog', () => {
  it('runs selected text models in parallel and keeps their answers separate', async () => {
    post.mockImplementation(async (_url:string, { model_id }: {model_id:string}) => ({data:{
      status:model_id === 'text-a' ? 'success':'failed', response_text:model_id === 'text-a' ? '21' : '20',error_message:model_id === 'text-a' ? '' : 'answer_mismatch'
    }}))
    const view = panel()
    await flushPromises()
    expect(view.findAll('input[type=checkbox]')).toHaveLength(2)
    await view.get('input[value="text-b"]').setValue(true)
    await view.get('input[type=number]').setValue('2')
    await view.findAll('button').find(b => b.text().endsWith('.run'))!.trigger('click')
    await flushPromises()
    expect(post).toHaveBeenCalledTimes(4)
    expect(post.mock.calls.map(c=>c[0])).toEqual(Array(4).fill('/admin/accounts/39/candy-runs'))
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
