import { flushPromises, mount, enableAutoUnmount } from '@vue/test-utils'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { Account, ClaudeModel } from '@/types'
import type { IntelligentTestRecord } from '@/api/admin/intelligentTests'
import AccountIntelligenceTest from '../AccountIntelligenceTest.vue'
import { intelligencePreview } from '@/utils/intelligencePreview'

const { run } = vi.hoisted(() => ({ run: vi.fn() }))
vi.mock('@/api/client', () => ({ apiClient: {} }))
vi.mock('@/api/admin/intelligentTests', () => ({
  runIntelligentTest: run,
  intelligenceVerdict: (record: { evaluation?: { answer_verdict?: string } }) => {
    const value = record.evaluation?.answer_verdict
    return value === 'correct' || value === 'incorrect' ? value : null
  },
  listIntelligentHistory: vi.fn().mockResolvedValue([])
}))
vi.mock('vue-i18n', async () => ({
  ...await vi.importActual<typeof import('vue-i18n')>('vue-i18n'),
  useI18n: () => ({ t: (key: string) => key })
}))
enableAutoUnmount(afterEach)
beforeEach(() => { run.mockReset() })

function panel() {
  return mount(AccountIntelligenceTest, {
    props: {
      account: { id: 18, name: 'test' } as Account,
      models: [{ id: 'gpt-5', display_name: 'GPT' } as ClaudeModel], loading: false
    }, global: { stubs: { Select: true } }
  })
}
const result = (raw: string, verdict = 'correct', extra = {}) => ({
  status: 'completed', raw_response: 'transport frames', result: raw, error_message: '',
  evaluation: { answer_verdict: verdict }, ...extra
})

describe('account intelligence tests', () => {
  it.each([['ANSWER: 21', 'correct'], ['21 or 22', 'incorrect']])(
    'uses server evaluation and retains raw response (%s)', async (answer, verdict) => {
      run.mockResolvedValue(result(answer, verdict))
      const view = panel()
      await view.get('button').trigger('click')
      await flushPromises()
      expect(run).toHaveBeenCalledWith(18, 'candy', 'gpt-5', expect.any(AbortSignal))
      expect(view.text()).toContain('intelligence.' + verdict)
      expect(view.get('pre').element.textContent).toBe(answer)
    }
  )
  it.each(['upstream error', 'undetermined'])('does not present %s as a successful answer', async error => {
    run.mockResolvedValue(result('21', 'undetermined', { error_message: error === 'upstream error' ? error : '' }))
    const view = panel()
    await view.get('button').trigger('click')
    await flushPromises()
    expect(view.find('[role="alert"]').exists()).toBe(true)
    expect(view.text()).not.toContain('intelligence.correct')
    expect(view.get('pre').text()).toBe('21')
  })
  it('cancels an old account run and ignores its late result', async () => {
    let finish!: (record: IntelligentTestRecord) => void
    run.mockImplementation(() => new Promise<IntelligentTestRecord>(resolve => { finish = resolve }))
    const view = panel()
    await view.get('button').trigger('click')
    const signal = run.mock.calls[0][3] as AbortSignal
    await view.setProps({ account: { id: 42, name: 'second' } as Account })
    expect(signal.aborted).toBe(true)
    finish(result('21') as IntelligentTestRecord)
    await flushPromises()
    expect(view.find('pre').exists()).toBe(false)
    expect(view.emitted('running')).toEqual([[true], [false]])
  })
  it('renders an isolated drawing and keeps raw HTML as text', async () => {
    const html = '<svg viewBox="0 0 10 10"><circle cx="5" cy="5" r="3" onfocus="unsafe()"/>' +
      '<image href="https://example.invalid/outside.png"/><script>unsafe()</script></svg>'
    run.mockResolvedValue(result(html))
    const view = panel()
    await view.get('input[value="pelican"]').setValue(true)
    await view.get('button').trigger('click')
    await flushPromises()
    const source = decodeURIComponent(view.get('img').attributes('src').split(',')[1])
    expect(source).toContain('<circle')
    expect(source).not.toMatch(/unsafe|example\.invalid/)
    expect(view.find('iframe').exists()).toBe(false)
    expect(view.get('pre').element.textContent).toBe(html)
    expect(intelligencePreview('<svg><image href="remote"/></svg>')).toBe(null)
  })
})
