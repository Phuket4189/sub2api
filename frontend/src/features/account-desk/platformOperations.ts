import client from '@/api/client'

const path = '/admin/account-desk/intake'
const transport = { adapter: 'fetch', fetchOptions: { redirect: 'error', cache: 'no-store' } } as const
const statuses = ['disabled', 'idle', 'logging_in', 'awaiting_verification', 'challenge_required', 'ready', 'creating_admin_key', 'completed', 'failed', 'cancelled', 'outcome_unknown'] as const
export type PlatformStatus = typeof statuses[number]
export interface PlatformSnapshot {
  intake_id: number
  job_id?: string
  status: PlatformStatus
  organization_id?: string
  organization_role?: string
  verification_kind?: 'email' | 'totp' | 'one_time_code'
  can_create_admin_key: boolean
  has_admin_key: boolean
  admin_key_count: number
  message_code?: string
}
export type PlatformAction = 'login' | 'create_admin_key' | 'verify' | 'cancel'
export interface PlatformInput { organization_id?: string; key_name?: string; verification_code?: string }
const safeText = (value: unknown, max: number) => value == null || (typeof value === 'string' && value.length <= max && !Array.from(value).some(char => char.charCodeAt(0) < 32 || char.charCodeAt(0) === 127))

// Project the fixed public shape: never forward passwords, factors, cookies or
// one-time Admin Key plaintext into component state, even from a bad response.
export function platformSnapshot(raw: unknown, id: number): PlatformSnapshot {
  if (!raw || typeof raw !== 'object') throw Error('Invalid platform status')
  const d = raw as Record<string, unknown>
  if (d.intake_id !== id || !Number.isSafeInteger(id) || id < 1 || !statuses.includes(d.status as PlatformStatus) ||
    typeof d.can_create_admin_key !== 'boolean' || typeof d.has_admin_key !== 'boolean' ||
    !Number.isSafeInteger(d.admin_key_count) || Number(d.admin_key_count) < 0 ||
    !safeText(d.job_id, 128) || !safeText(d.organization_id, 128) || !safeText(d.organization_role, 64) || !safeText(d.message_code, 64) ||
    (d.verification_kind != null && d.verification_kind !== 'email' && d.verification_kind !== 'totp' && d.verification_kind !== 'one_time_code')) throw Error('Invalid platform status')
  return {
    intake_id: id, status: d.status as PlatformStatus, job_id: d.job_id as string | undefined,
    organization_id: d.organization_id as string | undefined, organization_role: d.organization_role as string | undefined,
    verification_kind: d.verification_kind as PlatformSnapshot['verification_kind'], can_create_admin_key: d.can_create_admin_key,
    has_admin_key: d.has_admin_key, admin_key_count: Number(d.admin_key_count), message_code: d.message_code as string | undefined
  }
}
export const platformOperations = {
  async read(id: number, signal?: AbortSignal) {
    const { data } = await client.get<unknown>(path, { ...transport, signal, params: { platform_record_id: id } })
    return platformSnapshot(data, id)
  },
  async act(id: number, action: PlatformAction, input: PlatformInput = {}) {
    const { data } = await client.post<unknown>(path, { platform_action: action, intake_id: id, ...input }, transport)
    return platformSnapshot(data, id)
  }
}
