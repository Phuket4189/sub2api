import { beforeEach, describe, expect, it, vi } from 'vitest'

const client = vi.hoisted(() => ({ get: vi.fn(), put: vi.fn(), post: vi.fn() }))
vi.mock('@/api/client', () => ({ apiClient: client }))
import cyberAuditAPI from '@/api/admin/cyberAudit'

describe('Cyber audit admin API', () => {
  beforeEach(() => Object.values(client).forEach(mock => mock.mockReset()))

  it('uses only the authenticated test-forward routes', async () => {
    client.get.mockResolvedValue({ data: {} })
    await cyberAuditAPI.getConfig()
    expect(client.get).toHaveBeenCalledWith('/admin/test-forward/config')
    await cyberAuditAPI.getStatus()
    expect(client.get).toHaveBeenCalledWith('/admin/test-forward/status')
  })

  it('does not send an empty write-only key during a probe', async () => {
    client.post.mockResolvedValue({ data: { success: false } })
    await cyberAuditAPI.probeGuardrail({ guardrail_base_url: 'http://127.0.0.1:18080', guardrail_api_key: '' })
    expect(client.post).toHaveBeenCalledWith('/admin/test-forward/guardrail/probe', { guardrail_base_url: 'http://127.0.0.1:18080' })
  })
})
