import apiClient from '@/api/client'

// Platform administration for the Account Desk.
//
// The admin key is write-only: the caller submits it once and only redacted
// metadata comes back. A created project key's plaintext is returned exactly
// once, so the UI must display it transiently and never store it.

export interface PlatformCredential {
  id: number
  label: string
  redacted_value: string
  projects: string[]
  created_at: string
  verified_at: string | null
}

export interface ProjectKey {
  id: number
  credential_id: number
  project_id: string
  name: string
  redacted_value: string
  created_at: string
}

export interface DeskQuota {
  plan_type?: string | null
  primary_used_percent: number | null
  primary_reset_seconds: number | null
  weekly_used_percent: number | null
  weekly_reset_seconds: number | null
  available_reset_count: number | null
  fetched_at: string
  // Optional availability metadata for providers that distinguish unknown from zero.
  reset_cards_available?: boolean | null
  primary_window_available?: boolean | null
  weekly_window_available?: boolean | null
}

const base = '/admin/account-desk'
const noStore = { adapter: 'fetch', fetchOptions: { redirect: 'error', cache: 'no-store' } } as const

export const accountDeskPlatform = {
  async list() {
    const { data } = await apiClient.get<{ credentials: PlatformCredential[]; keys: ProjectKey[] }>(`${base}/platform`, noStore)
    return { credentials: data.credentials ?? [], keys: data.keys ?? [] }
  },
  async saveCredential(label: string, adminKey: string) {
    return (await apiClient.put<{ credential: PlatformCredential }>(`${base}/platform/credentials`, { label, admin_key: adminKey }, noStore)).data.credential
  },
  async deleteCredential(id: number) {
    await apiClient.delete(`${base}/platform/credentials/${id}`, noStore)
  },
  async syncProjects(id: number) {
    return (await apiClient.post<{ credential: PlatformCredential }>(`${base}/platform/credentials/${id}/projects/sync`, {}, noStore)).data.credential
  },
  async createKey(credentialId: number, projectId: string, name: string) {
    return (await apiClient.post<{ key: ProjectKey; plaintext_once: string }>(`${base}/platform/keys`, {
      credential_id: credentialId, project_id: projectId, name, confirm: true
    }, noStore)).data
  },
  async quota(deskId: number) {
    // The shared client adds a timezone query argument; the desk rejects all
    // other query parameters on non-GET routes but this is a GET.
    return (await apiClient.get<DeskQuota>(`${base}/${deskId}/quota`, noStore)).data
  }
}
