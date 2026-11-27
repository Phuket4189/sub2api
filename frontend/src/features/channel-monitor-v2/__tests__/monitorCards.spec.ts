import { describe, expect, it } from 'vitest'
import type { HealthState, MonitorCoverage, MonitorMatrixRow } from '@/api/channelMonitorV2'
import { groupTrafficWindows } from '../monitorCards'

describe('group traffic windows', () => {
  const start = Date.parse('2026-01-01T00:00:00Z')
  const stamp = (minutes: number) => new Date(start + minutes * 60000).toISOString()
  const coverage = { requested_start: stamp(0), requested_end: stamp(90) } as MonitorCoverage
  const bucket = (minute: number, state: HealthState, observed = true) => ({
    bucket_start: stamp(minute), health: { overall: state }, metrics: { has_samples: observed, request_count: 0 },
  })
  it('places observed buckets in the chosen 18-window range and retains the worst state', () => {
    const row = { buckets: [
      bucket(0, 'healthy'), bucket(2, 'critical'), bucket(3, 'warning'), bucket(5, 'warning'),
      bucket(10, 'critical', false), bucket(85, 'healthy'), bucket(90, 'critical'),
    ] } as MonitorMatrixRow
    const result = groupTrafficWindows(row, coverage)
    expect(result).toHaveLength(18)
    expect(result[0].state).toBe('critical')
    expect(result[1].state).toBe('warning')
    expect(result[2].state).toBe('unknown')
    expect(result.at(-1)?.state).toBe('healthy')
  })
  it('uses unknown for groups with no traffic and omits invalid intervals', () => {
    const empty = { buckets: [] } as unknown as MonitorMatrixRow
    expect(groupTrafficWindows(empty, coverage).every(window => window.state === 'unknown')).toBe(true)
    expect(groupTrafficWindows(empty, { ...coverage, requested_end: coverage.requested_start })).toEqual([])
  })
})
