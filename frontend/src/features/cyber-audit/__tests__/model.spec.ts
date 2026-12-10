import { describe, expect, it } from 'vitest'
import { cyberConfigPatch, parseExtraHeaders } from '../model'
import type { DraftCyberConfig, EditableCyberConfig } from '../model'

const base = {
  audit_enabled: true, guardrail_model_enabled: false, block_enabled: false, retention_enabled: false,
  retain_normal_enabled: false, normal_retention_days: null, normal_retention_infinite: true,
  guardrail_base_url: 'http://127.0.0.1:18080', guardrail_model: 'scheme1-guardrail', guardrail_timeout_ms: 3000,
  guardrail_fail_closed: false, forward_enabled: false, target_url: '', target_mode: 'raw_envelope' as const,
  target_model: 'scheme1-guardrail', auth_header_name: 'Authorization', extra_headers: {}, forward_scope: 'all' as const,
  sample_rate: 1, protocols: [], timeout_ms: 3000, max_concurrency: 8, max_body_bytes: 262144, local_storage_dir: '',
}

describe('Cyber audit config model', () => {
  it('sends only changed values and write-only secrets', () => {
    const draft = { ...base, block_enabled: true, auth_token: 'secret', guardrail_api_key: '', clear_auth_token: false, clear_guardrail_api_key: false } as DraftCyberConfig
    expect(cyberConfigPatch(base as EditableCyberConfig, draft)).toEqual({ block_enabled: true, auth_token: 'secret' })
  })
  it('does not include an empty secret and supports explicit clearing', () => {
    const draft = { ...base, auth_token: '', guardrail_api_key: '', clear_auth_token: true, clear_guardrail_api_key: true } as DraftCyberConfig
    expect(cyberConfigPatch(base as EditableCyberConfig, draft)).toEqual({ clear_auth_token: true, clear_guardrail_api_key: true })
  })
  it('parses only string-valued extra headers', () => {
    expect(parseExtraHeaders('{"X-Trace":"enabled"}')).toEqual({ 'X-Trace': 'enabled' })
    expect(() => parseExtraHeaders('[]')).toThrow()
    expect(() => parseExtraHeaders('{"X-Count":1}')).toThrow()
  })
})
