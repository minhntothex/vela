import { useEffect, useRef, useState } from 'react'
import {
  CancelActiveRun,
  ContinuePastLimit,
  PauseRun,
  PreviewControl,
  RerunFromStep,
  ResumeRun,
  RetryStep,
  RunAgain,
  SkipStep,
} from '../../bindings/github.com/minhntothex/vela/internal/app/runs'
import type { ControlPreview } from '../../bindings/github.com/minhntothex/vela/internal/app/models'
import { Status, type RunDetail, type StepDetail } from '../../bindings/github.com/minhntothex/vela/internal/storage/models'
import { useFocusNext } from '../../components/navigation'
import { Notice } from '../../components/Notice'
import { Button } from '../../components/ui/button'
import { go } from '../../route'
import { AUTO_RESUME_NOTICE } from '../shared'
import { BypassWarning } from '../workflows/ConditionNotes'
import { safeBackendReason } from '../workflows/safeBackendReason'
import { formatReset } from '../executions/runFormat'
import { atLoopLimit, isProtected, rerunStart, stepNameById } from './loopSteps'

export type ControlAction = 'pause' | 'resume' | 'cancel' | 'retry' | 'rerun' | 'skip' | 'run_again' | 'continue_limit'

export { safeBackendReason }

export interface ExecutionControlsProps {
  detail: RunDetail
  selectedStep?: StepDetail
  rerunTrigger?: { stepId: string; feedback: string; version: number } | null
  onRunChanged: () => void
  onOpenRun: (runId: string) => void
}

function currentStepId(detail: RunDetail): string {
  const steps = detail.steps ?? []
  if (detail.nextStep >= 0 && detail.nextStep < steps.length) {
    return steps[detail.nextStep].stepId
  }
  return steps[0]?.stepId ?? ''
}

function actionHeading(action: string, stepId: string): string {
  switch (action) {
    case 'resume': return 'Resume execution'
    case 'cancel': return 'Cancel execution'
    case 'retry': return `Retry step ${stepId}`
    case 'skip': return `Skip step ${stepId}`
    case 'rerun': return `Rerun from ${stepId}`
    case 'run_again': return 'Run again from step 1'
    case 'continue_limit': return 'Continue with last result'
    default: return 'Confirm action'
  }
}

// Resuming early is allowed, so the confirmation says what that means.
function resetNote(ms?: number): string {
  if (!ms) return 'The reset time is unknown.'
  const { at, left } = formatReset(ms)
  return left ? `The limit may still be active until ${at}. Resuming early is allowed.` : `The limit was due to reset on ${at}.`
}

export function ExecutionControls({
  detail,
  selectedStep,
  rerunTrigger,
  onRunChanged,
  onOpenRun,
}: ExecutionControlsProps) {
  const [busy, setBusy] = useState<ControlAction | 'confirm' | ''>('')
  // Every control waits for the one at work, which says so itself.
  const at = (action: ControlAction) => ({ disabled: busy !== '', 'aria-busy': busy === action || undefined })
  const [notice, setNotice] = useState('')
  const [error, setError] = useState('')
  const [pendingAction, setPendingAction] = useState<{ action: ControlAction; stepId: string; preview: ControlPreview } | null>(null)
  const [feedback, setFeedback] = useState('')
  const toolbar = useRef<HTMLDivElement>(null)
  // The control that opened the confirmation.
  const opener = useRef<HTMLElement | null>(null)
  const focusNext = useFocusNext()

  // A closed confirmation gives focus back. The opener may be gone with the old status.
  function dismiss() {
    // A mouse click in WebKit focuses nothing: the opener is then the page itself.
    const from = opener.current
    const target = from?.isConnected && from !== document.body ? from : toolbar.current
    if (document.activeElement !== document.body) target?.focus()
    setPendingAction(null)
  }

  const status = detail.status
  const steps = detail.steps ?? []
  const activeStepId = currentStepId(detail)
  const requestedRerunStepId = selectedStep?.stepId || activeStepId
  const rerunStartStepId = rerunStart(steps, requestedRerunStepId)
  const name = (stepId: string) => stepNameById(steps, stepId)
  // A limit record is the result of a loop: it is never skipped, retried or rerun.
  const isLimit = (stepId: string) => steps.some(step => step.stepId === stepId && step.limit)
  const atLimit = atLoopLimit(detail)
  // Step lists name steps as the run shows them and leave limit records out.
  const names = (ids?: string[] | null) => (ids ?? []).filter(id => !isLimit(id)).map(name)
  // After round 1 a step can be left out by the loop, not by a condition of the user's.
  const leftByLoop = (id: string) => steps.some(step =>
    step.stepId === id && (step.round ?? 0) > 1 && step.skipReason !== 'condition')

  // One amber button: while a confirmation is open, it is the one that confirms.
  const next = pendingAction ? 'outline' : 'default'

  // Reset confirmation panel when switching runs.
  useEffect(() => {
    setPendingAction(null)
    setNotice('')
    setError('')
    setFeedback('')
  }, [detail.runId])

  async function requestPreview(action: ControlAction, stepId: string, initialFeedback = '') {
    opener.current = document.activeElement as HTMLElement | null
    setBusy(action)
    setError('')
    setNotice('')
    try {
      const preview = await PreviewControl({ runId: detail.runId, action, stepId })
      setPendingAction({ action, stepId, preview })
      setFeedback(preview.needsFeedback ? initialFeedback : '')
    } catch (err) {
      setError(safeBackendReason(err) ?? 'Unable to check step impact for this action.')
    } finally {
      setBusy('')
    }
  }

  // Allow DecisionPanel ("Rerun with feedback") to open a prefilled rerun preview.
  useEffect(() => {
    if (!rerunTrigger) return
    void requestPreview('rerun', rerunTrigger.stepId, rerunTrigger.feedback)
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [rerunTrigger?.version])

  async function handlePause() {
    // Pause goes away once the run has paused.
    focusNext('.em-controls')
    setBusy('pause')
    setError('')
    setNotice('')
    try {
      await PauseRun(detail.runId)
      setNotice('Pause requested — execution will pause at the next step boundary.')
      onRunChanged()
    } catch {
      setError('Unable to pause execution. It may have already changed state.')
    } finally {
      setBusy('')
    }
  }

  async function handleConfirm() {
    if (!pendingAction || !pendingAction.preview.allowed) return
    const { action, stepId, preview } = pendingAction
    // Every action that succeeds closes the confirmation. The toolbar outlives the status change.
    focusNext('.em-controls')
    const used = document.activeElement
    // Held on the toolbar, so that the shell sees focus to move when it swaps the run.
    const openRun = (id: string) => {
      if (used !== document.body) toolbar.current?.focus()
      onOpenRun(id)
    }
    setBusy('confirm')
    setError('')
    setNotice('')
    try {
      switch (action) {
        case 'cancel':
          await CancelActiveRun(detail.runId)
          setPendingAction(null)
          setNotice('Cancellation requested.')
          onRunChanged()
          break
        case 'resume': {
          await ResumeRun(detail.runId)
          setPendingAction(null)
          onRunChanged()
          break
        }
        case 'continue_limit': {
          await ContinuePastLimit({ runId: detail.runId, stepId, sequence: preview.sequence })
          setPendingAction(null)
          onRunChanged()
          break
        }
        case 'retry': {
          await RetryStep({ runId: detail.runId, stepId, sequence: preview.sequence })
          setPendingAction(null)
          onRunChanged()
          break
        }
        case 'skip': {
          await SkipStep({ runId: detail.runId, stepId, sequence: preview.sequence })
          setPendingAction(null)
          setNotice(`Skipped step ${name(stepId)}. Resume when ready to continue.`)
          onRunChanged()
          break
        }
        case 'rerun': {
          const result = await RerunFromStep({
            parentRunId: detail.runId,
            stepId,
            sequence: preview.sequence,
            feedback: preview.needsFeedback ? feedback : '',
          })
          setPendingAction(null)
          setFeedback('')
          if (result.id && result.id !== detail.runId) {
            openRun(result.id)
          } else {
            onRunChanged()
          }
          break
        }
        case 'run_again': {
          const result = await RunAgain(detail.runId)
          setPendingAction(null)
          if (result.id && result.id !== detail.runId) {
            openRun(result.id)
          } else {
            onRunChanged()
          }
          break
        }
      }
    } catch (err) {
      const reason = safeBackendReason(err)
      setError(reason
        ? `Action could not be applied: ${reason}`
        : 'Action could not be applied. Refresh the run state and try again.')
      // The decision is stored before the run resumes, so the state may have changed.
      if (action === 'continue_limit') onRunChanged()
    } finally {
      setBusy('')
    }
  }

  const latestRejectedFeedback = [...(detail.approvals ?? [])]
    .reverse()
    .find(item => item.decision === 'rejected' && item.feedback)?.feedback ?? ''

  const approvedBoundaryWaiting = status === Status.Running &&
    detail.nextStep > 0 &&
    detail.nextStep < steps.length &&
    steps[detail.nextStep - 1]?.kind === 'approval' &&
    steps[detail.nextStep - 1]?.status === Status.Completed &&
    steps[detail.nextStep]?.status === Status.Pending &&
    (steps[detail.nextStep]?.attempts?.length ?? 0) === 0

  const isTest = Boolean(detail.testStep)
  const testEnded = isTest && (status === Status.Completed || status === Status.Failed || status === Status.Cancelled || status === Status.Interrupted)
  const testActive = isTest && !testEnded

  const activeStepProtected = Boolean(activeStepId) && isProtected(steps, activeStepId)
  const canRetry = !isTest && status === Status.Failed && Boolean(activeStepId) && !activeStepProtected && !detail.uncertain
  const canRerun = !isTest && (status === Status.Completed || status === Status.Failed || status === Status.Cancelled)
  const canRunAgain = !isTest && (canRerun || status === Status.Interrupted)

  // Not stepsToRun[0]: a start step that its condition skips is not in that list.
  const pendingDisplayStepId = pendingAction
    ? (pendingAction.action === 'rerun'
      ? rerunStart(steps, pendingAction.stepId)
      : pendingAction.stepId)
    : ''

  // A step that may be skipped is still in stepsToRun; list it only once.
  const mayBeSkipped = pendingAction?.preview.mayBeSkipped ?? []
  const stepsToRun = (pendingAction?.preview.stepsToRun ?? []).filter(id => !mayBeSkipped.includes(id))
  const skippedByCondition = pendingAction?.preview.skippedByCondition ?? []

  // `contents`: the buttons sit in the bar, and what they open takes a row of its own under it.
  return <div className="contents">
    {/* Focusable from code only: focus lands here when what held it is gone. */}
    {/* Narrow, one row: a long step name is cut short, and its title has it whole. */}
    <div ref={toolbar} tabIndex={-1} className="em-controls ml-auto flex flex-wrap items-center justify-end gap-2 max-[701px]:ml-0 max-[701px]:min-w-0 max-[701px]:flex-nowrap max-[701px]:[&>button]:block max-[701px]:[&>button]:min-w-0 max-[701px]:[&>button]:truncate max-[701px]:[&>button:not([title])]:shrink-0" role="toolbar" aria-label="Execution controls">
      {isTest ? <>
        {testActive && (
          <Button type="button" variant="destructive" {...at('cancel')} onClick={() => void requestPreview('cancel', activeStepId)}>
            Cancel
          </Button>
        )}
        {testEnded && (
          <Button type="button" variant="outline" onClick={() => go('Workflows', detail.workflowId)}>
            Open workflow
          </Button>
        )}
      </> : <>
      {status === Status.Running && <>
        {approvedBoundaryWaiting && (
          <Button type="button" variant={next} {...at('resume')} onClick={() => void requestPreview('resume', activeStepId)}>
            Continue
          </Button>
        )}
        <Button type="button" variant="outline" {...at('pause')} onClick={handlePause}>Pause</Button>
        <Button type="button" variant="destructive" {...at('cancel')} onClick={() => void requestPreview('cancel', activeStepId)}>
          Cancel
        </Button>
      </>}
      {atLimit && <>
        <Button type="button" variant={next} {...at('continue_limit')} onClick={() => void requestPreview('continue_limit', activeStepId)}>
          Continue with last result
        </Button>
        <Button type="button" variant="destructive" {...at('cancel')} onClick={() => void requestPreview('cancel', activeStepId)}>
          Cancel run
        </Button>
      </>}
      {status === Status.Paused && !atLimit && <>
        <Button type="button" variant={next} {...at('resume')} onClick={() => void requestPreview('resume', activeStepId)}>
          Resume
        </Button>
        {activeStepId && !isLimit(activeStepId) && <Button type="button" variant="outline" title={'Skip ' + name(activeStepId)} {...at('skip')} onClick={() => void requestPreview('skip', activeStepId)}>
          Skip {name(activeStepId)}
        </Button>}
        <Button type="button" variant="destructive" {...at('cancel')} onClick={() => void requestPreview('cancel', activeStepId)}>
          Cancel
        </Button>
      </>}
      {status === Status.AwaitingApproval && (
        <Button type="button" variant="destructive" {...at('cancel')} onClick={() => void requestPreview('cancel', activeStepId)}>
          Cancel run
        </Button>
      )}
      {status === Status.Failed && activeStepId && !isLimit(activeStepId) && <>
        {canRetry && (
          <Button type="button" variant={next} title={'Retry ' + name(activeStepId)} {...at('retry')} onClick={() => void requestPreview('retry', activeStepId)}>
            Retry {name(activeStepId)}
          </Button>
        )}
        <Button type="button" variant="outline" title={'Skip ' + name(activeStepId)} {...at('skip')} onClick={() => void requestPreview('skip', activeStepId)}>
          Skip {name(activeStepId)}
        </Button>
      </>}
      {canRerun && requestedRerunStepId && !isLimit(requestedRerunStepId) && (
        <Button type="button" variant="outline" title={'Rerun from ' + name(rerunStartStepId)} {...at('rerun')} onClick={() => void requestPreview('rerun', requestedRerunStepId, latestRejectedFeedback)}>
          Rerun from {name(rerunStartStepId)}
        </Button>
      )}
      {canRunAgain && (
        <Button type="button" variant="outline" {...at('run_again')} onClick={() => void requestPreview('run_again', '')}>
          Run again
        </Button>
      )}
      </>}
    </div>

    {notice && <div className="em-inline-note basis-full rounded-md" role="status">{notice}</div>}
    {error && <Notice className="basis-full">{error}</Notice>}

    {pendingAction && <div className="em-confirm flex max-h-[45vh] basis-full flex-col gap-2.5 overflow-auto rounded-xl border border-border bg-card p-3 text-[13px]" role="region" aria-label="Confirm execution action">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <strong>{actionHeading(pendingAction.action, name(pendingDisplayStepId))}</strong>
        <Button type="button" variant="ghost" onClick={dismiss}>Dismiss</Button>
      </div>
      <p className="m-0 text-muted-foreground">{pendingAction.preview.allowed ? pendingAction.preview.summary : pendingAction.preview.reason}</p>
      {pendingAction.preview.allowed && pendingAction.action === 'resume' && pendingAction.preview.usageLimit &&
        <p className="m-0 text-muted-foreground">{resetNote(pendingAction.preview.usageLimit.resetsMs)}</p>}
      {pendingAction.preview.allowed && pendingAction.preview.autoResume &&
        <p className="m-0 text-muted-foreground">{AUTO_RESUME_NOTICE}</p>}

      {pendingAction.preview.allowed && <dl className="em-confirm-plan">
        {names(pendingAction.preview.reusedSteps).length > 0 && (
          <div><dt>Reused steps</dt><dd>{names(pendingAction.preview.reusedSteps).join(', ')}</dd></div>
        )}
        {names(stepsToRun).length > 0 && (
          <div><dt>Steps that will run</dt><dd>{names(stepsToRun).join(', ')}</dd></div>
        )}
        {names(mayBeSkipped).length > 0 && (
          <div><dt>Steps that may be skipped</dt><dd>{names(mayBeSkipped).join(', ')}</dd></div>
        )}
        {names(skippedByCondition.filter(id => !leftByLoop(id))).length > 0 && (
          <div><dt>Steps skipped by a condition</dt><dd>{names(skippedByCondition.filter(id => !leftByLoop(id))).join(', ')}</dd></div>
        )}
        {skippedByCondition.some(leftByLoop) && (
          <div><dt>Later-round steps that will not run</dt><dd>{names(skippedByCondition.filter(leftByLoop)).join(', ')}</dd></div>
        )}
        {names(pendingAction.preview.invalidatedSteps).length > 0 && (
          <div><dt>Invalidated results</dt><dd>{names(pendingAction.preview.invalidatedSteps).join(', ')}</dd></div>
        )}
        {/* Keyed by source ID: the choice covers every round of a loop step. */}
        {Object.keys(pendingAction.preview.modelChoices ?? {}).length > 0 && (
          <div><dt>Model and effort kept from this run</dt><dd>{Object.entries(pendingAction.preview.modelChoices!).map(([id, choice]) =>
            <div key={id}>{id} · Model: {choice!.model || 'CLI default'} · Effort: {choice!.effort || 'CLI default'}</div>)}</dd></div>
        )}
      </dl>}

      {pendingAction.preview.allowed && <BypassWarning bypasses={pendingAction.preview.bypasses} />}

      {pendingAction.preview.allowed && pendingAction.action === 'rerun' && pendingAction.preview.needsFeedback && (
        <label className="em-feedback-field">
          <span>Feedback for {name(pendingAction.stepId)} (literal, non-secret)</span>
          <textarea
            aria-label="Rerun feedback"
            rows={3}
            placeholder="Describe what to change on this rerun"
            value={feedback}
            onChange={e => setFeedback(e.target.value)}
          />
        </label>
      )}

      <div className="flex flex-wrap items-center gap-2">
        <Button
          type="button"
          variant={pendingAction.action === 'cancel' ? 'destructive' : 'default'}
          disabled={busy !== '' || !pendingAction.preview.allowed}
          aria-busy={busy === 'confirm' || undefined}
          onClick={handleConfirm}
        >
          Confirm
        </Button>
        <Button type="button" variant="outline" disabled={busy !== ''} onClick={dismiss}>Cancel</Button>
      </div>
    </div>}
  </div>
}
