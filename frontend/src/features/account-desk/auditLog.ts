import client from '@/api/client'
import { platformMessageLabels, platformStateLabels } from './platformLabels'

export const actions = { account_added: ['新增账号', 'Account added'], account_updated: ['修改账号', 'Account updated'], account_deleted: ['删除账号', 'Account deleted'], platform: ['Platform', 'Platform'] } as const
const fields = {
  account: ['账号', 'Account'], note: ['备注', 'Note'], admin_note: ['管理备注', 'Admin note'], stock_status: ['库存状态', 'Stock status'],
  cost_cents: ['成本', 'Cost'], revenue_cents: ['收入', 'Revenue'], recharge_cards: ['重置卡', 'Reset cards'], oauth_row_id: ['授权关联', 'Authorization link'],
  has_mailbox: ['邮箱配置', 'Mailbox configuration'], sealed_material: ['凭据资料', 'Credential data'], quota_5h_percent: ['五小时用量', 'Five-hour usage'],
  quota_7d_percent: ['七日用量', 'Seven-day usage'], quota_checked_at: ['用量检查时间', 'Usage check time'], admin_key_count: ['管理密钥数量', 'Admin key count'], project_key_count: ['项目密钥数量', 'Project key count']
} as const
const codes: Record<Lang, Record<string, string>> = {
  zh: { ...platformMessageLabels.zh, SESSION_EXPIRED: '会话已过期。', CANCELLED: '任务已取消。', READY: '会话已就绪。', VERIFICATION_REQUIRED: '等待验证码。', CHALLENGE_REQUIRED: '等待人工验证。', OUTCOME_UNKNOWN: '结果待核对。', KEY_SAVED: '密钥已保存。' },
  en: { ...platformMessageLabels.en, SESSION_EXPIRED: 'Session expired.', CANCELLED: 'Task cancelled.', READY: 'Session ready.', VERIFICATION_REQUIRED: 'Verification code required.', CHALLENGE_REQUIRED: 'Manual verification required.', OUTCOME_UNKNOWN: 'Outcome unknown.', KEY_SAVED: 'Key saved.' }
}
type Lang = 'zh' | 'en'
type Action = keyof typeof actions
type Field = keyof typeof fields
type Status = keyof typeof platformStateLabels.en
export interface AuditEvent { id: number; at: number; intake: number; job: string; action: Action; status?: Status; code?: string; fields: Field[] }
export type Counts = Record<'success' | 'failed' | 'processing', number>
export interface Filter { intake_id?: number; job_id?: string; action?: Action; result?: keyof Counts; from_date?: string; to_date?: string }
const number = (x: unknown): x is number => Number.isSafeInteger(x) && Number(x) >= 0
const has = <T extends object>(obj: T, x: unknown): x is Extract<keyof T, string> => typeof x === 'string' && Object.prototype.hasOwnProperty.call(obj, x)
function invalid(): never { throw Error('Invalid audit response') }
export async function readAudit(filter: Filter, before: number | undefined, signal: AbortSignal) {
  const { data } = await client.get('/admin/account-desk/intake', { adapter: 'fetch', fetchOptions: { redirect: 'error', cache: 'no-store' }, signal, params: { audit: 1, ...filter, ...(before ? { before_id: before } : {}) } })
  if (!Array.isArray(data?.events) || !number(data.counts?.success) || !number(data.counts.failed) || !number(data.counts.processing)) invalid()
  const events: AuditEvent[] = data.events.map((row: Record<string, unknown>) => {
    if (!row || !number(row.id) || !row.id || !number(row.intake_id) || !row.intake_id || !has(actions, row.action) || typeof row.timestamp !== 'string' || !Number.isFinite(Date.parse(row.timestamp)) || !Array.isArray(row.changed_fields)) invalid()
    if ((filter.intake_id && row.intake_id !== filter.intake_id) || (filter.job_id && row.job_id !== filter.job_id)) invalid()
    return { id: row.id, intake: row.intake_id, at: Date.parse(row.timestamp), action: row.action,
      job: typeof row.job_id === 'string' && /^[a-zA-Z0-9_-]{1,96}$/.test(row.job_id) ? row.job_id : '',
      status: has(platformStateLabels.en, row.status) ? row.status : undefined,
      code: has(codes.en, row.message_code) ? row.message_code : undefined,
      fields: row.changed_fields.filter((f): f is Field => has(fields, f)) }
  })
  const { success, failed, processing } = data.counts as Counts
  const next = data.next_before_id
  if (next != null && (!number(next) || !next || (before && next >= before))) invalid()
  return { events, counts: { success, failed, processing }, next: next as number | undefined }
}
export function label(e: AuditEvent, lang: Lang) {
  const l = lang === 'zh' ? 0 : 1
  const status = e.action !== 'platform' && e.status === 'completed' ? ['已完成', 'Completed'][l] : e.status ? platformStateLabels[lang][e.status] : ['状态未知', 'Unknown status'][l]
  return `${actions[e.action][l]} · ${status}`
}
export function notes(e: AuditEvent, lang: Lang) {
  return [e.code && codes[lang][e.code], ...e.fields.map(f => fields[f][lang === 'zh' ? 0 : 1])].filter(Boolean).join(' · ')
}
