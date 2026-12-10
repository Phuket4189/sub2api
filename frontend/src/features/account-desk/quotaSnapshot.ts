import type { DeskQuota } from '@/api/admin/accountDeskPlatform'

export interface QuotaSnapshot {
  plan: string | null
  primaryPercent: number | null
  primaryResetAt: number | null
  weeklyPercent: number | null
  weeklyResetAt: number | null
  resetCards: number | null
  ambiguousCards: boolean
  fetchedAt: string
}

function invalid(): never { throw new Error('Invalid desk quota response') }
function optionalNumber(value: unknown, integer = false): number | null {
  if (value == null) return null
  if (typeof value !== 'number' || !Number.isFinite(value) || value < 0 || (integer && !Number.isSafeInteger(value))) invalid()
  return value
}

export function quotaSnapshot(value: DeskQuota): QuotaSnapshot {
  if (!value || typeof value !== 'object' || typeof value.fetched_at !== 'string') invalid()
  const fetched = Date.parse(value.fetched_at)
  if (!Number.isFinite(fetched)) invalid()
  if (value.plan_type != null && typeof value.plan_type !== 'string') invalid()
  for (const flag of [value.reset_cards_available, value.primary_window_available, value.weekly_window_available]) {
    if (flag != null && typeof flag !== 'boolean') invalid()
  }
  const count = optionalNumber(value.available_reset_count, true)
  function window(percentValue: unknown, secondsValue: unknown, available?: boolean | null) {
    const percent = optionalNumber(percentValue)
    const seconds = optionalNumber(secondsValue, true)
    // Legacy responses flatten absent provider windows into 0/0. Keep those
    // unknown unless an explicit availability flag confirms the observation.
    if (available === false || (available !== true && percent === 0 && seconds === 0)) return { percent: null, resetAt: null }
    const resetAt = seconds == null || (seconds === 0 && available !== true) ? null : fetched + seconds * 1000
    if (resetAt != null && !Number.isFinite(new Date(resetAt).getTime())) invalid()
    return { percent, resetAt }
  }
  const primary = window(value.primary_used_percent, value.primary_reset_seconds, value.primary_window_available)
  const weekly = window(value.weekly_used_percent, value.weekly_reset_seconds, value.weekly_window_available)
  const plan = value.plan_type?.trim() || null
  const planLabels: Record<string, string> = { plus: 'Plus', pro: 'Pro', free: 'Free', team: 'Team', business: 'Business', enterprise: 'Enterprise' }
  return {
    plan: plan && Object.prototype.hasOwnProperty.call(planLabels, plan.toLowerCase()) ? planLabels[plan.toLowerCase()] : plan,
    primaryPercent: primary.percent, primaryResetAt: primary.resetAt,
    weeklyPercent: weekly.percent, weeklyResetAt: weekly.resetAt,
    resetCards: value.reset_cards_available === false ? null : count === 0 && value.reset_cards_available !== true ? null : count,
    ambiguousCards: count === 0 && value.reset_cards_available == null,
    fetchedAt: value.fetched_at
  }
}

export function resetRemaining(resetAt: number | null | undefined, now: number, pending: string): string {
  if (resetAt == null) return '—'
  const remaining = resetAt - now
  if (remaining <= 0) return pending
  const minutes = Math.floor(remaining / 60_000)
  const hours = Math.floor(minutes / 60)
  if (hours >= 24) return `${Math.floor(hours / 24)}d ${hours % 24}h`
  return hours > 0 ? `${hours}h ${minutes % 60}m` : `${minutes}m`
}
