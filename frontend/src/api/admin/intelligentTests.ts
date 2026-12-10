import { apiClient } from '@/api/client'

export type IntelligenceChallenge = 'candy' | 'pelican'
export interface IntelligentTestRecord {
  id: number
  account_id: number
  test_type: string
  status: string
  model: string
  result: string
  raw_response?: string
  result_image?: string
  error_message: string
  finished_at: string | null
  created_at: string
  evaluation?: { answer_verdict?: string; [key: string]: unknown }
}

const path = '/admin/intelligent-tests'
const pending = (record: IntelligentTestRecord) => ['queued', 'running'].includes(record.status)

export function intelligenceVerdict(record: IntelligentTestRecord): 'correct' | 'incorrect' | null {
  const verdict = record.evaluation?.answer_verdict
  if (verdict === 'correct' || verdict === 'incorrect') return verdict
  return null
}

function waitForPoll(signal: AbortSignal) {
  return new Promise<void>((resolve, reject) => {
    signal.throwIfAborted()
    const abort = () => { clearTimeout(timer); reject(signal.reason) }
    const timer = setTimeout(() => { signal.removeEventListener('abort', abort); resolve() }, 1000)
    signal.addEventListener('abort', abort, { once: true })
  })
}

export async function getIntelligentTest(id: number, signal?: AbortSignal) {
  return (await apiClient.get<IntelligentTestRecord>(`${path}/records/${id}`, { signal })).data
}

// The queue deduplicates active account/type jobs. Callers serialize repeated
// samples, and a reused job is observed without taking ownership of its cancel.
export async function runIntelligentTest(accountID: number, challenge: IntelligenceChallenge, model: string, signal: AbortSignal): Promise<IntelligentTestRecord> {
  signal.throwIfAborted()
  const requestKey = crypto.randomUUID()
  let record: IntelligentTestRecord | undefined
  let owned = false
  try {
    // Let enqueue finish even if the view closes, so an accepted job can be cancelled.
    const { data } = await apiClient.post<{ records: IntelligentTestRecord[]; created_count: number }>(`${path}/run`, {
      account_ids: [accountID], test_types: [challenge], models: { [challenge]: model }, idempotency_key: requestKey
    }, { timeout: 30000 })
    record = data.records.find(item => item.account_id === accountID && item.test_type === challenge)
    owned = data.created_count === 1
    if (!record) throw new Error('The test queue returned no matching record')
    signal.throwIfAborted()
    const deadline = Date.now() + 15 * 60 * 1000
    // Enqueue/list responses omit raw output, including reused completed records.
    record = await getIntelligentTest(record.id, signal)
    while (pending(record)) {
      if (Date.now() >= deadline) throw new Error('Timed out waiting for the test queue')
      await waitForPoll(signal)
      record = await getIntelligentTest(record.id, signal)
    }
    return record
  } catch (error) {
    if (owned && record && pending(record)) {
      await apiClient.post(`${path}/records/${record.id}/cancel`, {}, { timeout: 10000 }).catch(() => undefined)
    }
    throw error
  }
}

export async function listIntelligentHistory(accountID: number, challenge: IntelligenceChallenge, signal?: AbortSignal) {
  const { data } = await apiClient.get<{ items: IntelligentTestRecord[] }>(`${path}/records`, {
    params: { account_id: accountID, test_type: challenge, page_size: 20 }, signal
  })
  // List records deliberately redact raw output; detail reads retain the raw-answer view.
  return Promise.all(data.items.filter(item => !pending(item)).map(item => getIntelligentTest(item.id, signal)))
}
