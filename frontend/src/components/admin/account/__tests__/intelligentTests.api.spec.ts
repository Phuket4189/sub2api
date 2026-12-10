import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import { runIntelligentTest, listIntelligentHistory } from '@/api/admin/intelligentTests'
import { create, listByAccount, CANDY_PLAN_PROMPT } from '@/api/admin/scheduledTests'

const { get, post } = vi.hoisted(() => ({ get: vi.fn(), post: vi.fn() }))
vi.mock('@/api/client', () => ({ apiClient: { get, post } }))
const queued = { id: 8, account_id: 2, test_type: 'candy', status: 'queued', model: 'model-a' }
beforeEach(() => { vi.resetAllMocks(); vi.useFakeTimers() })
afterEach(() => vi.useRealTimers())

describe('intelligent queue adapter', () => {
  it('enqueues the selected model and waits for terminal detail with raw output', async () => {
    post.mockResolvedValue({ data: { created_count: 1, records: [queued] } })
    get.mockResolvedValueOnce({ data: queued }).mockResolvedValueOnce({ data: { ...queued, status: 'completed', raw_response: 'ANSWER: 21' } })
    const result = runIntelligentTest(2, 'candy', 'model-a', new AbortController().signal)
    await flushPromises()
    expect(post).toHaveBeenCalledWith('/admin/intelligent-tests/run', expect.objectContaining({
      account_ids: [2], test_types: ['candy'], models: { candy: 'model-a' }, idempotency_key: expect.any(String)
    }), expect.any(Object))
    await vi.advanceTimersByTimeAsync(1000)
    expect((await result).raw_response).toBe('ANSWER: 21')
    expect(get).toHaveBeenCalledTimes(2)
  })
  it('cancels an accepted job when the view closes during enqueue', async () => {
    let finish!: (v: unknown) => void
    post.mockImplementationOnce(() => new Promise(resolve => { finish = resolve })).mockResolvedValue({})
    const controller = new AbortController()
    const work = runIntelligentTest(2, 'candy', 'model-a', controller.signal)
    const rejection = expect(work).rejects.toBeDefined()
    controller.abort()
    finish({ data: { created_count: 1, records: [queued] } })
    await rejection
    expect(post).toHaveBeenLastCalledWith('/admin/intelligent-tests/records/8/cancel', {}, expect.any(Object))
    expect(get).not.toHaveBeenCalled()
  })
  it('does not cancel another view’s reused job', async () => {
    post.mockResolvedValue({ data: { created_count: 0, records: [queued] } })
    get.mockResolvedValue({ data: queued })
    const controller = new AbortController()
    const work = runIntelligentTest(2, 'candy', 'model-a', controller.signal)
    const rejection = expect(work).rejects.toBeDefined()
    await flushPromises()
    controller.abort()
    await rejection
    expect(post).toHaveBeenCalledTimes(1)
  })
  it('loads full history details instead of presenting redacted list summaries as raw output', async () => {
    get.mockResolvedValueOnce({ data: { items: [{ ...queued, status: 'completed' }] } })
      .mockResolvedValueOnce({ data: { ...queued, status: 'completed', raw_response: 'full answer' } })
    expect((await listIntelligentHistory(2, 'candy'))[0].raw_response).toBe('full answer')
    expect(get).toHaveBeenLastCalledWith('/admin/intelligent-tests/records/8', expect.any(Object))
  })
})

describe('candy scheduled-plan adapter', () => {
  it('sends a real candy config, never the ignored legacy test_kind field', async () => {
    post.mockImplementation(async (_url, body) => ({ data: { id: 3, ...body } }))
    const plan = await create({ test_kind: 'candy', account_id: 2, model_id: 'model-a', cron_expression: '0 * * * *', enabled: false, auto_recover: true })
    const body = post.mock.calls[0][1]
    expect(body).not.toHaveProperty('test_kind')
    expect(body.pelican_config).toEqual({ question_kind: 'candy', prompt: CANDY_PLAN_PROMPT, reasoning_effort: 'high', parallel_count: 1 })
    expect(body.auto_recover).toBe(false)
    expect(plan.test_kind).toBe('candy')
  })
  it('recognizes saved candy plans while retaining other configs for panel filtering', async () => {
    get.mockResolvedValue({ data: [
      { id: 1, pelican_config: { question_kind: 'candy', prompt: CANDY_PLAN_PROMPT } },
      { id: 2, pelican_config: { question_kind: 'pelican', prompt: 'draw' } },
      { id: 3 }
    ] })
    const plans = await listByAccount(2)
    expect(plans.map(plan => plan.test_kind)).toEqual(['candy', 'connection', 'connection'])
    expect(plans[1].pelican_config?.question_kind).toBe('pelican')
  })
})
