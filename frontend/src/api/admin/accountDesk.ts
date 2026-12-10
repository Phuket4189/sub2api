import apiClient from '@/api/client'

export interface DeskRow {
  id: number
  name: string
  status: string
  error_code?: string | null
  published_account_id?: number | null
  checked_at?: string | null
}

export interface DeskSession {
  session_id: string
  auth_url: string
}

const base = '/admin/account-desk'

export const accountDesk = {
  async list() {
    return (await apiClient.get<{ items: DeskRow[] }>(base)).data.items
  },
  async start(name: string, deskId?: number, expectedEmail?: string) {
    return (await apiClient.post<DeskSession>(`${base}/oauth/start`, {
      name, ...(deskId !== undefined ? { desk_id: deskId } : {}),
      ...(expectedEmail ? { expected_email: expectedEmail } : {})
    })).data
  },
  async finish(session_id: string, code: string, state: string) {
    // A 307/308 must never forward the one-time code to a different endpoint.
    return (await apiClient.post<DeskRow>(`${base}/oauth/finish`, { session_id, code, state }, {
      adapter: 'fetch', fetchOptions: { redirect: 'error', cache: 'no-store' }
    })).data
  },
  async check(id: number) {
    return (await apiClient.post<DeskRow>(`${base}/${id}/check`)).data
  },
  async refresh(id: number) {
    return (await apiClient.post<DeskRow>(`${base}/${id}/refresh`)).data
  },
  async publish(id: number) {
    return (await apiClient.post<DeskRow>(`${base}/${id}/publish`, { confirm: true })).data
  }
}
