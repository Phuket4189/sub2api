export interface ModelProbeChallenge {
  id: string
  expected_count: number
  prompt: string
  variant: [number, number, number, number, number]
}

export function generateChallenges(count: number): ModelProbeChallenge[]
