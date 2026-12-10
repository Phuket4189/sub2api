import client from '@/api/client'
import type { IntakeItem } from './parse'

const path = '/admin/account-desk/intake'
const transport = { adapter: 'fetch', fetchOptions: { redirect: 'error', cache: 'no-store' } } as const
export interface IntakeSummary {
  id: number; account: string; note?: string; has_mailbox: boolean; created_at: string; oauth_row_id?: number | null
  // Operator ledger columns. null means "not recorded" and must render as a dash.
  admin_note: string
  recharge_cards: number | null
  stock_status: 'in_stock' | 'out_stock' | 'reserved' | 'retired'
  cost_cents: number | null
  revenue_cents: number | null
  quota_5h_percent: number | null
  quota_7d_percent: number | null
  quota_checked_at: string | null
  admin_key_count: number
  project_key_count: number
}
export type IntakeSortField = 'id' | 'account' | 'created_at' | 'stock_status'
export type IntakeSortOrder = 'asc' | 'desc'
export interface IntakeSort { sort_by: IntakeSortField; sort_order: IntakeSortOrder }
export const pageSize = 25
const count = (value: unknown): value is number => Number.isSafeInteger(value) && Number(value) >= 0
function invalid(): never { throw new Error('Invalid intake response') }
export const intakeApi = {
  async remove(id: number) {
    if (!Number.isSafeInteger(id) || id < 1) invalid()
    // Suppress replay by the shared 401 interceptor for this destructive operation.
    const config = { ...transport, _retry: true }
    const { data } = await client.post<{ deleted_id: number }>(path, { intake_action: 'delete', intake_id: id }, config)
    if (data?.deleted_id !== id) invalid()
  },
  async list(page: number, sort?: IntakeSort) {
    const { data } = await client.get<{ items: IntakeSummary[]; total: number }>(path, {
      ...transport, params: { page, page_size: pageSize, ...sort }
    })
    if (!count(data?.total) || !Array.isArray(data.items)) invalid()
    return { total: data.total, items: data.items.map(row => {
      if (!count(row?.id) || typeof row.account !== 'string' || (row.note != null && typeof row.note !== 'string') ||
        typeof row.has_mailbox !== 'boolean' || typeof row.created_at !== 'string' ||
        (row.oauth_row_id != null && (!count(row.oauth_row_id) || row.oauth_row_id < 1))) invalid()
      return row
    }) }
  },
  async updateLedger(edit: { id: number } & Partial<Pick<IntakeSummary, 'admin_note' | 'stock_status' | 'cost_cents' | 'revenue_cents'>>) {
    const { data } = await client.patch<{ record: IntakeSummary }>(`${path}/ledger`, edit, transport)
    if (!data?.record || !count(data.record.id)) invalid()
    return data.record
  },
  async link(intakeId: number, oauthId: number) {
    const { data } = await client.patch<{ linked: boolean }>(path, { intake_id: intakeId, oauth_row_id: oauthId }, transport)
    if (data?.linked !== true) invalid()
  },
  async save(items: IntakeItem[]) {
    const { data } = await client.post<{ inserted: number; skipped: number }>(path, { items }, transport)
    if (!count(data?.inserted) || !count(data.skipped)) invalid()
    return { inserted: data.inserted, skipped: data.skipped }
  }
}
