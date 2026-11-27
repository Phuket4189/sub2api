import type { ModelProbeScore } from '../../utils/modelProbe'

export function analyzeGlobalOutputs(
  outputs: { text: string; expected_count: number }[],
  bank: unknown
): ModelProbeScore
