import { apiClient } from '@/api/client'

export type CyberTargetMode = 'raw_envelope' | 'guardrail_openai'
export type CyberForwardScope = 'all' | 'normal_only' | 'non_compliant_only'

export interface CyberAuditConfig {
  audit_enabled: boolean
  guardrail_model_enabled: boolean
  block_enabled: boolean
  retention_enabled: boolean
  retain_normal_enabled: boolean
  normal_retention_days: number | null
  normal_retention_infinite: boolean
  guardrail_base_url: string
  guardrail_model: string
  guardrail_timeout_ms: number
  guardrail_fail_closed: boolean
  forward_enabled: boolean
  target_url: string
  target_mode: CyberTargetMode
  target_model: string
  auth_header_name: string
  extra_headers: Record<string, string>
  forward_scope: CyberForwardScope
  sample_rate: number
  protocols: string[]
  timeout_ms: number
  max_concurrency: number
  max_body_bytes: number
  local_storage_dir: string
  has_auth_token: boolean
  has_guardrail_api_key: boolean
  effective_storage_dir: string
  source_audit_status: { enabled: boolean; mode: string }
}

export type CyberAuditConfigPatch = Partial<Omit<CyberAuditConfig,
  'has_auth_token' | 'has_guardrail_api_key' | 'effective_storage_dir' | 'source_audit_status'
>> & {
  auth_token?: string
  guardrail_api_key?: string
  clear_auth_token?: boolean
  clear_guardrail_api_key?: boolean
}

export interface CyberArchiveFile { date: string; size_bytes: number }
export interface CyberAuditStatus {
  audit_enabled: boolean
  guardrail_model_enabled: boolean
  block_enabled: boolean
  retention_enabled: boolean
  retain_normal_enabled: boolean
  normal_retention_days: number | null
  normal_retention_infinite: boolean
  source_audit_status: { enabled: boolean; mode: string }
  forward_enabled: boolean
  effective_storage_dir: string
  total_observed: number
  non_compliant_saved: number
  normal_saved: number
  forward_sent: number
  forward_succeeded: number
  forward_failed: number
  dropped_queue_full: number
  local_save_errors: number
  last_cleanup_at: string | null
  last_cleanup_deleted: number
  non_compliant_files: CyberArchiveFile[]
  normal_files: CyberArchiveFile[]
  total_disk_bytes: number
  disk_summary_incomplete?: boolean
}

export interface CyberProbeResult {
  success: boolean
  ready: boolean
  base_url: string
  model: string
  model_available: boolean
  engine: string
  models: string[]
  ready_status_code: number
  models_status_code: number
  latency_ms: number
  error: string
  format_version?: number
  backbone?: string
  selected_variant?: string
  operating_point?: string
  bundle_sha256?: string
  ort_sessions?: number
  ort_providers?: string[]
  golden_check_passed?: boolean
}

const basePath = '/admin/test-forward'

export async function getCyberAuditConfig(): Promise<CyberAuditConfig> {
  return (await apiClient.get<CyberAuditConfig>(`${basePath}/config`)).data
}

export async function updateCyberAuditConfig(patch: CyberAuditConfigPatch): Promise<CyberAuditConfig> {
  return (await apiClient.put<CyberAuditConfig>(`${basePath}/config`, patch)).data
}

export async function getCyberAuditStatus(): Promise<CyberAuditStatus> {
  return (await apiClient.get<CyberAuditStatus>(`${basePath}/status`)).data
}

export async function probeCyberGuardrail(input: CyberAuditConfigPatch = {}): Promise<CyberProbeResult> {
  const payload: Record<string, unknown> = {}
  if (input.guardrail_base_url !== undefined) payload.guardrail_base_url = input.guardrail_base_url
  if (input.guardrail_model !== undefined) payload.guardrail_model = input.guardrail_model
  if (input.guardrail_timeout_ms !== undefined) payload.guardrail_timeout_ms = input.guardrail_timeout_ms
  if (input.guardrail_api_key) payload.guardrail_api_key = input.guardrail_api_key
  return (await apiClient.post<CyberProbeResult>(`${basePath}/guardrail/probe`, payload)).data
}

export async function cleanupCyberAudit(): Promise<Record<string, unknown>> {
  return (await apiClient.post(`${basePath}/cleanup`)).data
}

const cyberAuditAPI = { getConfig: getCyberAuditConfig, updateConfig: updateCyberAuditConfig, getStatus: getCyberAuditStatus, probeGuardrail: probeCyberGuardrail, cleanup: cleanupCyberAudit }
export default cyberAuditAPI
