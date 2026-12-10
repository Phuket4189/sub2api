import { onBeforeUnmount, reactive, watch } from 'vue'
import { platformOperations, type PlatformAction, type PlatformInput, type PlatformSnapshot } from './platformOperations'

export interface PlatformRowState {
  snapshot?: PlatformSnapshot
  busy: boolean
  reading: boolean
  failed: boolean
  uncertainCreation: boolean
  pollingPaused: boolean
  readToken?: symbol
}
export const platformActive = (s?: PlatformSnapshot) => !!s && ['logging_in', 'awaiting_verification', 'creating_admin_key'].includes(s.status)
export function platformMayCreate(row?: PlatformRowState) {
  const s = row?.snapshot
  return !!s && !row?.busy && !row?.reading && !row?.uncertainCreation && s.status === 'ready' &&
    s.organization_role === 'owner' && !!s.organization_id && s.can_create_admin_key && !s.has_admin_key
}
export function platformMayLogin(row?: PlatformRowState) {
  return !row?.busy && !row?.reading && !row?.uncertainCreation && !platformActive(row?.snapshot) &&
    !['outcome_unknown', 'disabled'].includes(row?.snapshot?.status ?? '')
}

// One controller per account ledger. Rows have isolated locks/snapshots. Only
// the open record is polled; switching/closing invalidates pending GET results.
export function usePlatformOperations(activeId: () => number | null, onCreated: (id: number) => void) {
  const rows = reactive(new Map<number, PlatformRowState>())
  const notified = new Set<string>()
  let disposed = false, generation = 0
  let timer: ReturnType<typeof setTimeout> | undefined
  let reader: AbortController | undefined
  const get = (id: number) => rows.get(id)
  function row(id: number) {
    if (!rows.has(id)) rows.set(id, { busy: false, reading: false, failed: false, uncertainCreation: false, pollingPaused: false })
    return rows.get(id)!
  }
  function stop() { generation++; if (timer) clearTimeout(timer); timer = undefined; reader?.abort(); reader = undefined }
  function accept(id: number, value: PlatformSnapshot) {
    const state = row(id); state.snapshot = value; state.failed = false
    if (value.status === 'outcome_unknown') state.uncertainCreation = true
    if (value.status === 'completed' && value.has_admin_key) {
      state.uncertainCreation = false
      const key = `${id}:${value.job_id ?? ''}:${value.admin_key_count}`
      if (!notified.has(key)) { notified.add(key); onCreated(id) }
    }
  }
  function schedule(id: number) {
    if (disposed || activeId() !== id || !platformActive(get(id)?.snapshot) || get(id)?.pollingPaused) return
    if (timer) clearTimeout(timer)
    timer = setTimeout(() => { timer = undefined; void read(id) }, 2000)
  }
  async function read(id: number, manual = false) {
    const state = row(id)
    if (disposed || activeId() !== id || state.busy || state.reading) return
    if (manual) state.pollingPaused = false
    const turn = generation
    const controller = new AbortController(), token = Symbol(id); reader = controller; state.reading = true; state.readToken = token
    try {
      const value = await platformOperations.read(id, controller.signal)
      if (!disposed && generation === turn && activeId() === id) accept(id, value)
    } catch {
      if (!disposed && generation === turn && activeId() === id) { state.failed = true; state.pollingPaused = true }
    } finally {
      if (state.readToken === token) { state.reading = false; state.readToken = undefined }
      if (reader === controller) reader = undefined
      if (!disposed && generation === turn && activeId() === id) schedule(id)
    }
  }
  async function act(id: number, action: PlatformAction, input: PlatformInput = {}) {
    const state = row(id), s = state.snapshot
    if (disposed || state.busy || (action !== 'cancel' && state.reading)) return
    if (action === 'login' && !platformMayLogin(state)) return
    if (action === 'create_admin_key' && (!platformMayCreate(state) || input.organization_id !== s?.organization_id || !input.key_name?.trim())) return
    if (action === 'verify' && (s?.status !== 'awaiting_verification' || !['email', 'totp', 'one_time_code'].includes(s.verification_kind ?? '') || !input.verification_code)) return
    if (action === 'cancel' && (!platformActive(s) || s?.status === 'creating_admin_key' || state.uncertainCreation)) return
    if (activeId() === id) stop()
    state.busy = true; state.failed = false; state.pollingPaused = action === 'cancel'
    if (action === 'create_admin_key') state.uncertainCreation = true
    try {
      const value = await platformOperations.act(id, action, input)
      if (!disposed) {
        // A validated response is conclusive; uncertain outcomes stay locked.
        if (action === 'create_admin_key') state.uncertainCreation = value.status === 'outcome_unknown'
        accept(id, value)
      }
    } catch {
      // A create timeout is not evidence that no key was created. No retry path.
      if (!disposed) { state.failed = true; state.pollingPaused = true }
    } finally {
      state.busy = false
      if (!disposed && action !== 'cancel') schedule(id)
    }
  }
  watch(activeId, (id, prior) => {
    stop()
    if (prior != null) { const previous = get(prior); if (previous) { previous.reading = false; previous.readToken = undefined } }
    if (id != null) { row(id).pollingPaused = false; if (!row(id).busy) void read(id) }
  })
  onBeforeUnmount(() => { disposed = true; stop(); rows.clear() })
  return { get, read, login: (id: number) => act(id, 'login'), create: (id: number, organization_id: string, key_name: string) => act(id, 'create_admin_key', { organization_id, key_name }), verify: (id: number, verification_code: string) => act(id, 'verify', { verification_code }), cancel: (id: number) => act(id, 'cancel') }
}
export type PlatformController = ReturnType<typeof usePlatformOperations>
