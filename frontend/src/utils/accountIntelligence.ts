import type { Account, ClaudeModel } from '@/types'

export function supportsAccountIntelligence(account: Account | null): boolean {
  if (!account || account.parent_account_id != null || account.extra?.synthetic_ui_test === true) return false
  if (account.platform === 'anthropic') return account.type === 'apikey'
  return account.platform === 'openai' && (account.type === 'apikey' ||
    (account.type === 'oauth' && String(account.credentials?.auth_mode ?? '').trim().toLowerCase() !== 'agentidentity'))
}

export function isIntelligenceTextModel({ id }: ClaudeModel): boolean {
  return !/(?:image|imagine|dall-e|sora|veo|video|audio|tts|whisper|transcrib|speech|realtime|embedding|moderation|rerank)/i.test(id)
}
