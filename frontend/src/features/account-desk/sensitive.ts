import { onBeforeUnmount } from 'vue'
import { useStepUp, isStepUpBlocked, isStepUpCancelled, StepUpCancelledError } from '@/composables/useStepUp'
import type { DeskMessage } from './messages'

export function useDeskStepUp() {
  const controller = useStepUp()
  let active = true
  onBeforeUnmount(() => { active = false; controller.onCancel() })
  const run = <T>(action: () => Promise<T>) => controller.run(async () => {
    if (!active) throw new StepUpCancelledError()
    try { return await action() } catch (err) {
      // Do not open or resume a challenge after navigating away from the desk.
      if (!active) throw new StepUpCancelledError()
      throw err
    }
  })
  return { controller, run }
}

export function sensitiveError(err: unknown, fallback: DeskMessage): DeskMessage | null {
  if (isStepUpCancelled(err)) return null
  return isStepUpBlocked(err) ? 'blocked' : fallback
}
