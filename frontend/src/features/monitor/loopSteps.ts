// How a run of a loop workflow reads on screen. The stored run holds one step
// for each round and one limit record for each loop.
import { Status, type RunDetail, type StepDetail } from '../../bindings/github.com/minhntothex/vela/internal/storage/models'

export function stepName(step: Pick<StepDetail, 'stepId' | 'sourceId' | 'loop' | 'round' | 'limit'>): string {
  if (step.limit) return `${step.loop} result`
  return step.loop ? `${step.sourceId} · round ${step.round}` : step.stepId
}

export function stepNameById(steps: StepDetail[] | null | undefined, stepId: string): string {
  const step = (steps ?? []).find(item => item.stepId === stepId)
  return step ? stepName(step) : stepId
}

// The run waits for a decision because every round of a loop asked for another.
export function atLoopLimit(detail: RunDetail): boolean {
  return detail.status === Status.Paused && Boolean(detail.limitReached) && Boolean(detail.steps?.[detail.nextStep]?.limit)
}

function rounds(steps: StepDetail[], loop: string): StepDetail[] {
  return steps.filter(step => step.loop === loop && !step.limit)
}

// A round was not needed when an earlier one passed: nothing in it ran or could.
function notNeeded(steps: StepDetail[], loop: string, round: number): boolean {
  const inRound = rounds(steps, loop).filter(step => step.round === round)
  return inRound.some(step => step.skipReason === 'loop_passed') &&
    inRound.every(step => step.skipReason === 'loop_passed' || step.disabled)
}

// The result of a loop, read from its limit record.
export function loopResult(detail: RunDetail, record: StepDetail): { text: string; state: string } {
  if (record.status === Status.Skipped) {
    const steps = detail.steps ?? []
    const ran = rounds(steps, record.loop!).map(step => step.round!).filter(round => !notNeeded(steps, record.loop!, round))
    return { text: `Passed in round ${Math.max(1, ...ran)}`, state: 'Completed' }
  }
  if (record.status === Status.Completed) return { text: 'Rounds used up · Continued with the last result', state: 'Completed' }
  if (atLoopLimit(detail) && detail.steps?.[detail.nextStep]?.stepId === record.stepId) {
    return { text: 'Rounds used up · Waiting for your decision', state: 'Awaiting' }
  }
  const stopped = detail.status === Status.Cancelled || detail.status === Status.Failed || detail.status === Status.Interrupted
  return { text: stopped ? `No result · Run ${detail.status}` : 'No result yet', state: 'Pending' }
}

export type StepRow =
  | { kind: 'step'; step: StepDetail }
  | { kind: 'heading'; key: string; text: string }
  | { kind: 'unneeded'; key: string; text: string }
  | { kind: 'result'; step: StepDetail }

// The step list in order: a heading for each round, one line for the rounds
// that were not needed, and the result of each loop.
export function stepRows(steps: StepDetail[]): StepRow[] {
  const rows: StepRow[] = []
  const seen = new Set<string>()
  for (const step of steps) {
    const { loop, round } = step
    if (step.limit) {
      rows.push({ kind: 'result', step })
    } else if (!loop || !round) {
      rows.push({ kind: 'step', step })
    } else {
      const last = Math.max(...rounds(steps, loop).map(item => item.round!))
      if (notNeeded(steps, loop, round)) {
        if (seen.has(loop)) continue
        seen.add(loop)
        const which = round === last ? `Round ${round} was` : `Rounds ${round} to ${last} were`
        rows.push({ kind: 'unneeded', key: `${loop}:unneeded`, text: `${which} not needed: a round passed.` })
      } else {
        const key = `${loop}:${round}`
        if (!seen.has(key)) {
          seen.add(key)
          rows.push({ kind: 'heading', key, text: `Loop ${loop} · Round ${round} of ${last}` })
        }
        rows.push({ kind: 'step', step })
      }
    }
  }
  return rows
}

// An enabled approval protects the step: it cannot be run again in place.
export function isProtected(steps: StepDetail[], stepId: string): boolean {
  return steps.some(step => step.kind === 'approval' && !step.disabled && step.target === stepId)
}

// A rerun starts at the gates in front of the requested step.
export function rerunStart(steps: StepDetail[], stepId: string): string {
  let index = steps.findIndex(step => step.stepId === stepId)
  if (index < 0) return stepId
  while (index > 0 && steps[index - 1]?.kind === 'approval') index -= 1
  return steps[index]?.stepId || stepId
}
