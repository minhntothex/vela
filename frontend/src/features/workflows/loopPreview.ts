import type { RunPreview, StepCondition, StepPreview } from '../../bindings/github.com/minhntothex/vela/internal/app/models'
import { stepName } from '../monitor/loopSteps'

export interface PreviewRow {
  title: string
  step: StepPreview
  condition?: StepCondition
}

// [1, 2, 4] reads "Rounds 1–2, 4".
function roundsLabel(rounds: number[]): string {
  const spans: number[][] = []
  for (const round of rounds) {
    const span = spans[spans.length - 1]
    if (span && span[1] === round - 1) span[1] = round
    else spans.push([round, round])
  }
  const text = spans.map(([from, to]) => from === to ? String(from) : `${from}–${to}`).join(', ')
  return (rounds.length === 1 ? 'Round ' : 'Rounds ') + text
}

// One row for each step, except that a loop step has one row for each way its
// rounds differ. Everything the dialog shows is compared, so nothing that
// differs is hidden. Limit records are not steps and get no row.
export function previewRows(preview: RunPreview): PreviewRow[] {
  const steps = preview.steps ?? []
  const conditions = new Map((preview.conditions ?? []).map(item => [item.stepId, item]))
  // A pending output of a loop step names its round. Rows are compared and
  // shown with the step the user wrote.
  const renames = steps.filter(step => step.sourceId).map(step => [
    stepName({ stepId: step.id, sourceId: step.sourceId, loop: step.loop, round: step.round }) + '.',
    step.sourceId + '.',
  ])
  const plain = (text: string) => renames.reduce((out, [from, to]) =>
    out.split('[Pending output ' + from).join('[Pending output ' + to), text)
  const plainName = (name: string) => {
    const [from, to] = renames.find(([prefix]) => name.startsWith(prefix)) ?? ['', '']
    return to + name.slice(from.length)
  }

  // Source step, then variant, both in the order they first appear.
  const groups = new Map<string, Map<string, { row: PreviewRow; rounds: number[] }>>()
  for (const step of steps) {
    if (step.loop && !step.sourceId) continue
    const condition = conditions.get(step.id)
    const shown: StepPreview = step.loop ? {
      ...step,
      prompt: plain(step.prompt ?? ''),
      args: step.args?.map(plain) ?? step.args,
      pending: step.pending && [...new Set(step.pending.map(plainName))],
    } : step
    const source = step.loop ? step.sourceId! : step.id
    const variant = JSON.stringify([shown.executable, shown.args, shown.policy, shown.profile,
      shown.prompt, shown.pending, shown.advisory, condition?.outcome, condition?.tests])
    const variants = groups.get(source) ?? new Map<string, { row: PreviewRow; rounds: number[] }>()
    groups.set(source, variants)
    const found = variants.get(variant) ?? { row: { title: source, step: shown, condition }, rounds: [] }
    variants.set(variant, found)
    if (step.round) found.rounds.push(step.round)
  }
  return [...groups.values()].flatMap(variants => [...variants.values()].map(({ row, rounds }) =>
    rounds.length ? { ...row, title: `${row.title} · ${roundsLabel(rounds)}` } : row))
}

export function longestTime(seconds: number): string {
  const parts = [[Math.floor(seconds / 3600), 'h'], [Math.floor(seconds % 3600 / 60), 'min'], [seconds % 60, 's']]
  return parts.filter(([value]) => value).map(part => part.join(' ')).join(' ') || '0 s'
}
