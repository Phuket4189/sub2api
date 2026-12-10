import type { CyberAuditConfig, CyberAuditConfigPatch } from '@/api/admin/cyberAudit'

export type EditableCyberConfig = Omit<CyberAuditConfig, 'has_auth_token' | 'has_guardrail_api_key' | 'effective_storage_dir' | 'source_audit_status'>

export function cloneCyberConfig(config: CyberAuditConfig): EditableCyberConfig {
  return {
    audit_enabled: config.audit_enabled, guardrail_model_enabled: config.guardrail_model_enabled,
    block_enabled: config.block_enabled, retention_enabled: config.retention_enabled,
    retain_normal_enabled: config.retain_normal_enabled, normal_retention_days: config.normal_retention_days,
    normal_retention_infinite: config.normal_retention_infinite, guardrail_base_url: config.guardrail_base_url,
    guardrail_model: config.guardrail_model, guardrail_timeout_ms: config.guardrail_timeout_ms,
    guardrail_fail_closed: config.guardrail_fail_closed, forward_enabled: config.forward_enabled,
    target_url: config.target_url, target_mode: config.target_mode, target_model: config.target_model,
    auth_header_name: config.auth_header_name, extra_headers: { ...config.extra_headers },
    forward_scope: config.forward_scope, sample_rate: config.sample_rate, protocols: [...(config.protocols ?? [])],
    timeout_ms: config.timeout_ms, max_concurrency: config.max_concurrency, max_body_bytes: config.max_body_bytes,
    local_storage_dir: config.local_storage_dir,
  }
}

export type DraftCyberConfig = EditableCyberConfig & { auth_token: string; guardrail_api_key: string; clear_auth_token: boolean; clear_guardrail_api_key: boolean }

export function cyberConfigPatch(server: EditableCyberConfig, draft: DraftCyberConfig): CyberAuditConfigPatch {
  const patch: CyberAuditConfigPatch = {}
  const keys: (keyof EditableCyberConfig)[] = [
    'audit_enabled', 'guardrail_model_enabled', 'block_enabled', 'retention_enabled', 'retain_normal_enabled',
    'normal_retention_days', 'normal_retention_infinite', 'guardrail_base_url', 'guardrail_model', 'guardrail_timeout_ms',
    'guardrail_fail_closed', 'forward_enabled', 'target_url', 'target_mode', 'target_model', 'auth_header_name',
    'extra_headers', 'forward_scope', 'sample_rate', 'protocols', 'timeout_ms', 'max_concurrency', 'max_body_bytes', 'local_storage_dir',
  ]
  for (const key of keys) if (JSON.stringify(server[key]) !== JSON.stringify(draft[key])) (patch as Record<string, unknown>)[key] = draft[key]
  if (draft.clear_auth_token) patch.clear_auth_token = true
  else if (draft.auth_token) patch.auth_token = draft.auth_token
  if (draft.clear_guardrail_api_key) patch.clear_guardrail_api_key = true
  else if (draft.guardrail_api_key) patch.guardrail_api_key = draft.guardrail_api_key
  return patch
}

export function parseExtraHeaders(value: string): Record<string, string> {
  const parsed = JSON.parse(value) as unknown
  if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) throw new Error('extra_headers must be a JSON object')
  const result: Record<string, string> = Object.create(null)
  for (const [key, item] of Object.entries(parsed)) {
    if (typeof item !== 'string') throw new Error('extra_headers values must be strings')
    result[key] = item
  }
  return result
}

export function validateNumbers(d: DraftCyberConfig) {
  const inRange = (n: number | null, min: number, max: number, integer = true) =>
    typeof n === 'number' && Number.isFinite(n) && (!integer || Number.isInteger(n)) && n >= min && n <= max
  if (!inRange(d.guardrail_timeout_ms, 200, 30000)) return 'guardrailTimeout'
  if (!d.normal_retention_infinite && !inRange(d.normal_retention_days, 1, 3650)) return 'retentionDays'
  if (!inRange(d.sample_rate, 0, 1, false)) return 'sampleRate'
  if (!inRange(d.timeout_ms, 200, 30000)) return 'mirrorTimeout'
  if (!inRange(d.max_concurrency, 1, 64)) return 'maxConcurrency'
  if (!inRange(d.max_body_bytes, 1024, 2097152)) return 'maxBody'
  return null
}
