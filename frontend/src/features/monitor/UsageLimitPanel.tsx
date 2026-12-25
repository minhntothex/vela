import { Status, type RunDetail, type UsageLimit } from '../../bindings/github.com/minhntothex/vela/internal/storage/models'
import { AGENTS } from '../capabilities'
import { formatReset } from '../executions/runFormat'
import { isProtected, rerunStart, stepNameById } from './loopSteps'

// The reason an attempt keeps when the CLI gave no message of its own.
const NO_MESSAGE = 'Usage limit reached'

// What a run stopped at a usage limit says. The buttons are with the other run controls.
export function UsageLimitPanel({ detail, limit, selectedStepId, nowMs }:
  { detail: RunDetail; limit: UsageLimit; selectedStepId?: string; nowMs: number }) {
  const steps = detail.steps ?? []
  const name = (stepId: string) => stepNameById(steps, stepId)
  const paused = detail.status === Status.Paused
  const credits = limit.kind === 'credits'
  const message = steps.find(step => step.stepId === limit.stepId)?.attempts?.at(-1)?.reason
  const reset = limit.resetsMs ? formatReset(limit.resetsMs, nowMs) : undefined
  // The bar's button reruns from the selected step, which may not be the limited one.
  const start = rerunStart(steps, limit.stepId)
  const select = rerunStart(steps, selectedStepId || limit.stepId) !== start

  return <div className="flex flex-none flex-col items-start gap-2 px-4 py-3 text-[13px] before:hidden max-[701px]:py-2" role="status">
    <strong className="text-[15px] text-warning">Usage limit reached</strong>
    <p className="m-0">{AGENTS[limit.agent] ?? limit.agent} stopped at step {name(limit.stepId)}.</p>
    {message && message !== NO_MESSAGE && <p className="m-0 max-w-full whitespace-pre-wrap text-muted-foreground [overflow-wrap:anywhere]">{message}</p>}
    {/* Counts down: announcing each change would interrupt for nothing. */}
    <p className="m-0" aria-live="off">{!reset ? 'The reset time is unknown.'
      : reset.left ? `Resets ${reset.at}, ${reset.left}.`
      : `The limit was due to reset on ${reset.at}${paused && !credits ? ', so you can resume now' : ''}.`}</p>
    {limit.changedWorkspace && <p className="m-0">The attempt changed files, and those changes stay.{paused && ' Resume continues with them.'}</p>}
    {credits ? <p className="m-0">Waiting may not help. Add credits or raise the limit{paused ? ', then resume' : ''}.</p>
      : paused && <p className="m-0">Resume tries the step again, now or later.</p>}
    {detail.status === Status.Failed && isProtected(steps, limit.stepId) && <p className="m-0">
      The step needs its approval again. {select ? `Select step ${name(limit.stepId)}, then use` : 'Use'} Rerun from {name(start)}.
    </p>}
  </div>
}
