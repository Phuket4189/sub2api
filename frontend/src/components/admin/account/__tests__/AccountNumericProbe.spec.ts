import { flushPromises, mount } from '@vue/test-utils'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { ref } from 'vue'
import AccountNumericProbe from '../AccountNumericProbe.vue'
import type { Account, ClaudeModel } from '@/types'

const { score, challenges } = vi.hoisted(() => ({
  score: vi.fn(),
  challenges: [308, 310, 342].map((expected_count, i) => ({
    expected_count, variant: [i, i, i, i, i]
  }))
}))
vi.mock('@/utils/modelProbe', () => ({ generateModelProbeChallenges: () => challenges, scoreModelProbe: score }))
vi.mock('vue-i18n', async () => ({
  ...await vi.importActual<typeof import('vue-i18n')>('vue-i18n'),
  useI18n: () => ({ t: (key: string) => key, locale: ref('en') })
}))

function panel() {
  return mount(AccountNumericProbe, {
    props: {
      account: { id: 117, name: 'Example' } as Account,
      models: ['gpt-image-1', 'gpt-5'].map(id => ({ id, display_name: id }) as ClaudeModel),
      loading: false
    },
    global: { stubs: { Select: true } }
  })
}

function streamResponse(reply: string, success = true) {
  const events = [{ type: 'content', text: reply }]
  let data = events.map(event => 'data: ' + JSON.stringify(event) + '\r\n\r\n').join('')
  if (success) data += 'data: {"type":"test_complete","success":true}'
  const stream = new ReadableStream<Uint8Array>({
    start(controller) {
      const bytes = new TextEncoder().encode(data)
      controller.enqueue(bytes.subarray(0, 11))
      controller.enqueue(bytes.subarray(11))
      controller.close()
    }
  })
  return new Response(stream)
}

afterEach(() => {
  vi.unstubAllGlobals()
  vi.clearAllMocks()
})

describe('numeric fingerprint probe', () => {
  it('requires consent, sends three sequential pinned requests and scores complete samples once', async () => {
    const fetch = vi.fn(async (_url: string, request: RequestInit) => {
      const { numeric_probe_count } = JSON.parse(request.body as string)
      return streamResponse(Array(numeric_probe_count).fill(355).join(' '))
    })
    vi.stubGlobal('fetch', fetch)
    score.mockResolvedValue({ decision: 'reject', probability: 0.25, unknown_probability: 0.75 })
    const view = panel()
    expect(view.get('button').attributes('disabled')).toBeDefined()
    expect(view.getComponent({ name: 'Select' }).props('options').map((item: ClaudeModel) => item.id)).toEqual(['gpt-5'])
    expect(fetch).not.toHaveBeenCalled()
    await view.get('input').setValue(true)
    await view.get('button').trigger('click')
    await vi.waitFor(() => expect(score).toHaveBeenCalledTimes(1))
    expect(fetch).toHaveBeenCalledTimes(3)
    for (const [i, [url, request]] of fetch.mock.calls.entries()) {
      expect(url).toContain('/admin/accounts/117/test')
      expect(JSON.parse(request.body as string)).toEqual({
        mode: 'numeric_probe', model_id: 'gpt-5',
        numeric_probe_count: challenges[i].expected_count, numeric_probe_variant: challenges[i].variant
      })
    }
    expect(score.mock.calls[0][0].map((sample: number[]) => sample.length)).toEqual([308, 310, 342])
    expect(view.text()).toContain('numericProbe.unknown')
    expect(view.get('button').attributes('disabled')).toBeDefined()
  })

  it.each([
    ['too short', '1, 2', true],
    ['out of range', Array(308).fill('356').join(' '), true],
    ['decimal', Array(308).fill('1.5').join(' '), true],
    ['missing completion', Array(308).fill('1').join(' '), false]
  ])('stops immediately after %s', async (_label, response, complete) => {
    const fetch = vi.fn(async () => streamResponse(String(response), Boolean(complete)))
    vi.stubGlobal('fetch', fetch)
    const view = panel()
    await view.get('input').setValue(true)
    await view.get('button').trigger('click')
    await vi.waitFor(() => expect(view.find('[role=alert]').exists()).toBe(true))
    expect(fetch).toHaveBeenCalledTimes(1)
    expect(score).not.toHaveBeenCalled()
  })

  it.each(['cancel', 'close'])('aborts the active request on %s without dispatching a second', async action => {
    let signal: AbortSignal | undefined
    const fetch = vi.fn((_url: string, request: RequestInit) => {
      signal = request.signal!
      return new Promise<Response>((_resolve, reject) => signal!.addEventListener('abort', () => reject(new Error('abort'))))
    })
    vi.stubGlobal('fetch', fetch)
    const view = panel()
    await view.get('input').setValue(true)
    await view.get('button').trigger('click')
    await vi.waitFor(() => expect(fetch).toHaveBeenCalledTimes(1))
    if (action === 'close') view.unmount()
    else await view.get('button').trigger('click')
    await flushPromises()
    expect(signal?.aborted).toBe(true)
    expect(fetch).toHaveBeenCalledTimes(1)
    expect(score).not.toHaveBeenCalled()
  })
})
