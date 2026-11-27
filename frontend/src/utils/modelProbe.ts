import { generateChallenges } from '../assets/model-probe/challenge-browser.js'

export type { ModelProbeChallenge } from '../assets/model-probe/challenge-browser.js'

export interface ModelProbeCandidate {
  model: string
  display_name: string
  family_name: string
  probability: number
}

export interface ModelProbeScore {
  decision: 'accept' | 'reject'
  accepted_model: string | null
  accepted_model_name: string
  probability: number
  unknown_probability: number
  reject_reason: string | null
  reject_reason_zh: string | null
  family_prediction_name: string
  family_probability: number
  used_outputs: number
  results: ModelProbeCandidate[]
  diagnostics: { index: number; parsed_numbers: number; minimum_numbers: number; accepted: boolean }[]
}

export function generateModelProbeChallenges() {
  return generateChallenges(3)
}

export async function scoreModelProbe(samples: number[][], expectedCounts?: number[]): Promise<ModelProbeScore> {
  if (samples.length < 1 || samples.length > 3) {
    throw new RangeError('ModelTrace accepts one to three rounds.')
  }
  if (expectedCounts && (expectedCounts.length !== samples.length ||
    expectedCounts.some(n => !Number.isInteger(n) || n <= 0))) {
    throw new RangeError('Each supplied expected count must be a positive integer for its round.')
  }
  const outputs = samples.map((numbers, index) => {
    if (numbers.some(n => !Number.isInteger(n) || n < 1 || n > 355)) {
      throw new RangeError('ModelTrace samples must contain integers from 1 to 355.')
    }
    return { text: numbers.join(','), expected_count: expectedCounts?.[index] ?? 0 }
  })
  // The reference bank is loaded only after a user has collected the samples.
  const { analyzeModelProbeOutputs } = await import('./modelProbeEngine')
  return analyzeModelProbeOutputs(outputs)
}
