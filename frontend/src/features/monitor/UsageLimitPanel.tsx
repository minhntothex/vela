import { Events } from '@wailsio/runtime'
import { useEffect, useRef, useState } from 'react'
import { AutoResumeStatus as getAutoResumeStatus, CancelAutoResume } from '../../bindings/github.com/minhntothex/vela/internal/app/runs'
import type { AutoResumeStatus } from '../../bindings/github.com/minhntothex/vela/internal/app/models'
import { Status, type RunDetail, type UsageLimit } from '../../bindings/github.com/minhntothex/vela/internal/storage/models'
import { Button } from '../../components/ui/button'
import { AGENTS } from '../capabilities'
import { formatReset } from '../executions/runFormat'
import { safeBackendReason } from '../workflows/safeBackendReason'
import { isProtected, rerunStart, stepNameById } from './loopSteps'

// The reason an attempt keeps when the CLI gave no message of its own.
const NO_MESSAGE = 'Usage limit reached'
const AUTO_RESUME_EVENT = 'vela:auto-resume'

interface AutoState {
  runId: string
  sequence: number
  status?: AutoResumeStatus
  error?: string
}

// What a run stopped at a usage limit says. The buttons are with the other run controls.
export function UsageLimitPanel({ detail, limit, selectedStepId, nowMs }:
  { detail: RunDetail; limit: UsageLimit; selectedStepId?: string; nowMs: number }) {
  const steps = detail.steps ?? []
  const name = (stepId: string) => stepNameById(steps, stepId)
  const isTest = Boolean(detail.testStep)
  const paused = !isTest && detail.status === Status.Paused
  const credits = limit.kind === 'credits'
  const message = steps.find(step => step.stepId === limit.stepId)?.attempts?.at(-1)?.reason
  const reset = limit.resetsMs ? formatReset(limit.resetsMs, nowMs) : undefined
  // The bar's button reruns from the selected step, which may not be the limited one.
  const start = rerunStart(steps, limit.stepId)
  const select = rerunStart(steps, selectedStepId || limit.stepId) !== start

  const panelRef = useRef<HTMLDivElement>(null)
  const [autoState, setAutoState] = useState<AutoState>()
  const [cancelling, setCancelling] = useState(false)
  const [cancelError, setCancelError] = useState('')

  useEffect(() => {
    setCancelError('')
    setCancelling(false)
    if (!paused) {
      setAutoState(undefined)
      return
    }
    let stale = false
    let reqId = 0
    const runId = detail.runId
    const sequence = detail.lastSequence

    const load = () => {
      const id = ++reqId
      void getAutoResumeStatus(runId).then(
        status => {
          if (stale || id !== reqId) return
          setAutoState({ runId, sequence, status })
        },
        () => {
          if (stale || id !== reqId) return
          setAutoState({ runId, sequence, error: 'Could not read the automatic resume.' })
        },
      )
    }

    load()
    const off = Events.On(AUTO_RESUME_EVENT, ev => {
      const target = Array.isArray(ev?.data) ? ev.data[0] : ev?.data
      if (target === runId) load()
    })
    return () => {
      stale = true
      off?.()
    }
  }, [paused, detail.runId, detail.lastSequence])

  const current = paused && autoState?.runId === detail.runId && autoState.sequence === detail.lastSequence ? autoState : undefined
  const auto = current?.status?.enabled ? current.status : undefined
  const hasPlan = Boolean(auto && auto.plannedMs > 0)
  const reason = auto?.reason ?? ''
  const planned = hasPlan && auto && !auto.waiting ? formatReset(auto.plannedMs, nowMs) : undefined
  const showUsed = Boolean(auto && auto.used > 0 && !(auto.used >= auto.max && reason))
  // Avoid repeating what the automatic-resume reason already says.
  const reasonCoversResume = Boolean(!hasPlan && reason && (/resume .*manually/i.test(reason) || /workspace|survivor|running process/i.test(reason)))
  const canResumeNow = paused && !credits && !(reason && /workspace|running process/i.test(reason))
  const creditsNote = credits
    ? `${!hasPlan && /waiting/i.test(reason) ? '' : 'Waiting may not help. '}Add credits or raise the limit${paused ? ', then resume' : ''}.`
    : ''

  async function handleCancelAutoResume() {
    if (cancelling) return
    const runId = detail.runId
    const sequence = detail.lastSequence
    setCancelling(true)
    setCancelError('')
    try {
      await CancelAutoResume(runId)
      try {
        const next = await getAutoResumeStatus(runId)
        setAutoState(prev => (prev && (prev.runId !== runId || prev.sequence !== sequence)) ? prev : { runId, sequence, status: next })
      } catch {
        // The event listener or next sequence update will refresh status.
      }
      const resumeButton = [...document.querySelectorAll<HTMLButtonElement>('.em-controls button')]
        .find(button => button.textContent?.trim() === 'Resume')
      if (resumeButton) resumeButton.focus()
      else panelRef.current?.focus()
    } catch (err) {
      setCancelError(safeBackendReason(err) ?? 'Could not cancel automatic resume.')
    } finally {
      setCancelling(false)
    }
  }

  return <div ref={panelRef} tabIndex={-1} className="flex flex-none flex-col items-start gap-2 px-4 py-3 text-[13px] before:hidden max-[701px]:py-2" role="status">
    <strong className="text-[15px] text-warning">Usage limit reached</strong>
    <p className="m-0">{AGENTS[limit.agent] ?? limit.agent} stopped at step {name(limit.stepId)}.</p>
    {message && message !== NO_MESSAGE && <p className="m-0 max-w-full whitespace-pre-wrap text-muted-foreground [overflow-wrap:anywhere]">{message}</p>}
    {/* Counts down: announcing each change would interrupt for nothing. */}
    <p className="m-0" aria-live="off">{!reset ? 'The reset time is unknown.'
      : reset.left ? `Resets ${reset.at}, ${reset.left}.`
      : `The limit was due to reset on ${reset.at}${canResumeNow ? ', so you can resume now' : ''}.`}</p>
    {limit.changedWorkspace && <p className="m-0">The attempt changed files, and those changes stay.{paused && ' Resume continues with them.'}</p>}
    {credits ? <p className="m-0">{creditsNote}</p>
      : paused && !reasonCoversResume && <p className="m-0">Resume tries the step again, now or later.</p>}
    {hasPlan && auto && !auto.waiting && planned && (
      <p className="m-0" aria-live="off">{planned.left
        ? `Vela resumes this run by itself on ${planned.at}.`
        : 'Vela resumes this run by itself within a minute.'}</p>
    )}
    {hasPlan && auto?.waiting && (
      <p className="m-0">Vela resumes this run by itself when it can.{reason ? ` ${reason}` : ''}</p>
    )}
    {!hasPlan && reason && <p className="m-0">{reason}</p>}
    {showUsed && auto && <p className="m-0 text-muted-foreground">Resumed by itself {auto.used} of {auto.max} times.</p>}
    {hasPlan && <Button type="button" variant="outline" className="h-7 px-2.5 text-xs"
      disabled={cancelling} aria-busy={cancelling || undefined} onClick={() => void handleCancelAutoResume()}>
      Cancel automatic resume
    </Button>}
    {cancelError && <p className="m-0 text-destructive">{cancelError}</p>}
    {current?.error && <p className="m-0 text-muted-foreground">{current.error}</p>}
    {detail.status === Status.Failed && !isTest && isProtected(steps, limit.stepId) && <p className="m-0">
      The step needs its approval again. {select ? `Select step ${name(limit.stepId)}, then use` : 'Use'} Rerun from {name(start)}.
    </p>}
  </div>
}
