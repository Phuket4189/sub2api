import { analyzeGlobalOutputs } from '../assets/model-probe/fingerprint-core.js'
import bank from '../assets/model-probe/unified_bank.json'

export function analyzeModelProbeOutputs(outputs: { text: string; expected_count: number }[]) {
  return analyzeGlobalOutputs(outputs, bank)
}
