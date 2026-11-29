import { flushPromises, mount } from '@vue/test-utils'
import { afterEach, describe, expect, it, vi } from 'vitest'
import type { Account, ClaudeModel } from '@/types'
import AccountIntelligenceTest from '../AccountIntelligenceTest.vue'
import { intelligencePreview } from '@/utils/intelligencePreview'

vi.mock('vue-i18n', async () => ({
  ...await vi.importActual<typeof import('vue-i18n')>('vue-i18n'),
  useI18n: () => ({ t: (key: string) => key })
}))

function panel() {
  return mount(AccountIntelligenceTest, {
    props: {
      account: { id: 18, name: 'test' } as Account,
      models: [{ id: 'gpt-5', display_name: 'GPT' } as ClaudeModel],
      loading: false
    },
    global: { stubs: { Select: true } }
  })
}

function response(text: string, suffix = 'data: {"type":"test_complete","success":true}') {
  return new Response('data: ' + JSON.stringify({ type: 'content', text }) + '\r\n\r\n' + suffix)
}

afterEach(() => vi.unstubAllGlobals())

describe('account intelligence tests', () => {
  it.each([['  21\n', 'correct'], ['21 or 22', 'incorrect'], ['121', 'incorrect']])(
    'grades only an exact final integer (%s)', async (answer, verdict) => {
      const fetch = vi.fn(async () => response(answer))
      vi.stubGlobal('fetch', fetch)
      const view = panel()
      await view.get('button').trigger('click')
      await flushPromises()
      expect(fetch).toHaveBeenCalledTimes(1)
      expect(fetch).toHaveBeenCalledWith(expect.stringContaining('/admin/accounts/18/test'),
        expect.objectContaining({ body: JSON.stringify({ mode: 'intelligence_test', challenge: 'candy', model_id: 'gpt-5' }) }))
      expect(view.text()).toContain('intelligence.' + verdict)
      expect(view.get('pre').element.textContent).toBe(answer)
    }
  )

  it.each(['', 'data: {"type":"test_complete","success":false}', 'data: {"type":"error","error":"upstream error"}'])(
    'preserves a partial answer without grading on a stream failure', async (suffix) => {
      vi.stubGlobal('fetch', vi.fn(async () => response('21', suffix)))
      const view = panel()
      await view.get('button').trigger('click')
      await flushPromises()
      expect(view.find('[role="alert"]').exists()).toBe(true)
      expect(view.text()).not.toContain('intelligence.correct')
      expect(view.get('pre').text()).toBe('21')
    }
  )

  it('aborts a previous account run and ignores its late response', async () => {
    let finish!: (r: Response) => void
    let signal!: AbortSignal
    vi.stubGlobal('fetch', vi.fn((_url: string, request: RequestInit) => {
      signal = request.signal!
      return new Promise<Response>((resolve) => { finish = resolve })
    }))
    const view = panel()
    await view.get('button').trigger('click')
    await view.setProps({ account: { id: 42, name: 'second' } as Account })
    expect(signal.aborted).toBe(true)
    finish(response('21'))
    await flushPromises()
    expect(view.find('pre').exists()).toBe(false)
    expect(view.emitted('running')).toEqual([[true], [false]])
  })

  it('renders only an isolated drawing for the animation challenge, keeping the raw HTML as text', async () => {
    const html = '<style>@keyframes spin{to{transform:rotate(360deg)}} .wheel{animation:spin 2s linear infinite}</style>' +
      '<svg viewBox="0 0 10 10"><circle class="wheel" cx="5" cy="5" r="3" onfocus="unsafe()">' +
      '<animateTransform attributeName="transform" type="rotate" from="0 5 5" to="360 5 5" dur="2s"/></circle>' +
      '<image href="https://example.invalid/outside.png"/><foreignObject><p>outside</p></foreignObject>' +
      '<script>unsafe()</script></svg><img src="https://example.invalid/photo"/>'
    vi.stubGlobal('fetch', vi.fn(async () => response(html)))
    const view = panel()
    await view.get('input[value="pelican"]').setValue(true)
    await view.get('button').trigger('click')
    await flushPromises()
    const source = decodeURIComponent(view.get('img').attributes('src').split(',')[1])
    expect(source).toContain('<circle')
    expect(source).toContain('<animateTransform')
    expect(source).toContain('@keyframes spin')
    expect(source).not.toMatch(/unsafe|foreignObject|outside|example\.invalid/)
    expect(view.find('iframe').exists()).toBe(false)
    expect(view.get('pre').element.textContent).toBe(html)
    expect(intelligencePreview('<svg><image href="remote"/></svg>')).toBe(null)
  })
})
