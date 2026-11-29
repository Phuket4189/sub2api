import type { HealthState, MonitorCoverage, MonitorMatrixRow, MonitorMetric } from '@/api/channelMonitorV2'

const priority: Record<HealthState, number> = { unknown: 0, healthy: 1, warning: 2, critical: 3 }

export function hasMonitorTraffic(metrics: MonitorMetric) {
  return metrics.has_samples === true || metrics.request_count > 0
}

export function groupTrafficWindows(row: MonitorMatrixRow, coverage?: MonitorCoverage) {
  if (!coverage) return []
  const start = Date.parse(coverage.requested_start)
  const end = Date.parse(coverage.requested_end || coverage.data_through)
  if (!Number.isFinite(start) || !Number.isFinite(end) || end <= start) return []
  const duration = (end - start) / 18
  const windows = Array.from({ length: 18 }, (_, i) => ({
    start: start + i * duration,
    end: start + (i + 1) * duration,
    state: 'unknown' as HealthState,
    buckets: [] as MonitorMatrixRow['buckets'],
  }))
  for (const bucket of row.buckets) {
    const time = Date.parse(bucket.bucket_start)
    if (!Number.isFinite(time) || time < start || time >= end || !hasMonitorTraffic(bucket.metrics)) continue
    const window = windows[Math.floor((time - start) / duration)]
    window.buckets.push(bucket)
    if (priority[bucket.health.overall] > priority[window.state]) window.state = bucket.health.overall
  }
  return windows
}
