import { useEffect, useState } from 'react'
import {
  CancelActiveRun,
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
import { BypassWarning } from '../workflows/ConditionNotes'

export type ControlAction = 'pause' | 'resume' | 'cancel' | 'retry' | 'rerun' | 'skip' | 'run_again'

const SAFE_CONTROL_REASONS = new Set([
  'Workspace files or Git state changed since the checkpoint. Review the changes or start a fresh run.',
  'Workspace is busy with another active run.',
  'Workspace state could not be verified. Check the folder and Git repository.',
  'Previous attempt outcome is uncertain. Inspect workspace state before continuing.',
  'This run belongs to another project. Select the run\'s project before continuing.',
  'Workflow review is required before continuing.',
  'Approval review is required before continuing.',
  'Confirmation was cancelled.',
  'Maximum concurrent runs reached. Wait for an active run to finish.',
  'Execution state changed; refresh before repeating this action.',
  'Another step\'s condition reads this step\'s output, so it cannot be skipped.',
  'Steps protected by an approval cannot be retried, even when a condition skipped that approval. Start a linked rerun.',
])

export function safeBackendReason(err: unknown): string | null {
  let raw = ''
  if (err instanceof Error) raw = err.message
  else if (typeof err === 'string') raw = err
  else if (err && typeof err === 'object' && 'message' in err && typeof (err as { message?: unknown }).message === 'string') {
    raw = (err as { message: string }).message
  }
  const trimmed = raw.trim()
  if (!trimmed) return null
  if (SAFE_CONTROL_REASONS.has(trimmed)) return trimmed
  if (trimmed.startsWith('{') && trimmed.endsWith('}')) {
    try {
      const parsed = JSON.parse(trimmed) as { message?: unknown }
      if (typeof parsed.message === 'string') {
        const inner = parsed.message.trim()
        if (SAFE_CONTROL_REASONS.has(inner)) return inner
      }
    } catch {
      return null
    }
  }
  return null
}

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

function effectiveRerunStartStepId(steps: StepDetail[], requestedStepId: string): string {
  let index = steps.findIndex(step => step.stepId === requestedStepId)
  if (index < 0) return requestedStepId
  while (index > 0 && steps[index - 1]?.kind === 'approval') {
    index -= 1
  }
  return steps[index]?.stepId || requestedStepId
}

function actionHeading(action: string, stepId: string): string {
  switch (action) {
    case 'resume': return 'Resume execution'
    case 'cancel': return 'Cancel execution'
    case 'retry': return `Retry step ${stepId}`
    case 'skip': return `Skip step ${stepId}`
    case 'rerun': return `Rerun from ${stepId}`
    case 'run_again': return 'Run again from step 1'
    default: return 'Confirm action'
  }
}

export function ExecutionControls({
  detail,
  selectedStep,
  rerunTrigger,
  onRunChanged,
  onOpenRun,
}: ExecutionControlsProps) {
  const [busy, setBusy] = useState(false)
  const [notice, setNotice] = useState('')
  const [error, setError] = useState('')
  const [pendingAction, setPendingAction] = useState<{ action: ControlAction; stepId: string; preview: ControlPreview } | null>(null)
  const [feedback, setFeedback] = useState('')

  const status = detail.status
  const steps = detail.steps ?? []
  const activeStepId = currentStepId(detail)
  const requestedRerunStepId = selectedStep?.stepId || activeStepId
  const rerunStartStepId = effectiveRerunStartStepId(steps, requestedRerunStepId)

  // Reset confirmation panel when switching runs.
  useEffect(() => {
    setPendingAction(null)
    setNotice('')
    setError('')
    setFeedback('')
  }, [detail.runId])

  async function requestPreview(action: ControlAction, stepId: string, initialFeedback = '') {
    setBusy(true)
    setError('')
    setNotice('')
    try {
      const preview = await PreviewControl({ runId: detail.runId, action, stepId })
      setPendingAction({ action, stepId, preview })
      setFeedback(preview.needsFeedback ? initialFeedback : '')
    } catch {
      setError('Unable to check step impact for this action.')
    } finally {
      setBusy(false)
    }
  }

  // Allow DecisionPanel ("Rerun with feedback") to open a prefilled rerun preview.
  useEffect(() => {
    if (!rerunTrigger) return
    void requestPreview('rerun', rerunTrigger.stepId, rerunTrigger.feedback)
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [rerunTrigger?.version])

  async function handlePause() {
    setBusy(true)
    setError('')
    setNotice('')
    try {
      await PauseRun(detail.runId)
      setNotice('Pause requested — execution will pause at the next step boundary.')
      onRunChanged()
    } catch {
      setError('Unable to pause execution. It may have already changed state.')
    } finally {
      setBusy(false)
    }
  }

  async function handleConfirm() {
    if (!pendingAction || !pendingAction.preview.allowed) return
    const { action, stepId, preview } = pendingAction
    setBusy(true)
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
        case 'retry': {
          await RetryStep({ runId: detail.runId, stepId, sequence: preview.sequence })
          setPendingAction(null)
          onRunChanged()
          break
        }
        case 'skip': {
          await SkipStep({ runId: detail.runId, stepId, sequence: preview.sequence })
          setPendingAction(null)
          setNotice(`Skipped step ${stepId}. Resume when ready to continue.`)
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
            onOpenRun(result.id)
          } else {
            onRunChanged()
          }
          break
        }
        case 'run_again': {
          const result = await RunAgain(detail.runId)
          setPendingAction(null)
          if (result.id && result.id !== detail.runId) {
            onOpenRun(result.id)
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
    } finally {
      setBusy(false)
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

  const activeStepProtected = Boolean(activeStepId) && steps.some(step =>
    step.kind === 'approval' && !step.disabled && step.target === activeStepId,
  )
  const canRetry = status === Status.Failed && Boolean(activeStepId) && !activeStepProtected && !detail.uncertain
  const canRerun = status === Status.Completed || status === Status.Failed || status === Status.Cancelled
  const canRunAgain = canRerun || status === Status.Interrupted

  // Not stepsToRun[0]: a start step that its condition skips is not in that list.
  const pendingDisplayStepId = pendingAction
    ? (pendingAction.action === 'rerun'
      ? effectiveRerunStartStepId(steps, pendingAction.stepId)
      : pendingAction.stepId)
    : ''

  // A step that may be skipped is still in stepsToRun; list it only once.
  const mayBeSkipped = pendingAction?.preview.mayBeSkipped ?? []
  const stepsToRun = (pendingAction?.preview.stepsToRun ?? []).filter(id => !mayBeSkipped.includes(id))

  return <div className="em-controls-wrap">
    <div className="em-controls" role="toolbar" aria-label="Execution controls">
      {status === Status.Running && <>
        {approvedBoundaryWaiting && (
          <button type="button" className="action" disabled={busy} onClick={() => void requestPreview('resume', activeStepId)}>
            Continue
          </button>
        )}
        <button type="button" disabled={busy} onClick={handlePause}>Pause</button>
        <button type="button" className="em-danger-btn" disabled={busy} onClick={() => void requestPreview('cancel', activeStepId)}>
          Cancel
        </button>
      </>}
      {status === Status.Paused && <>
        <button type="button" className="action" disabled={busy} onClick={() => void requestPreview('resume', activeStepId)}>
          Resume
        </button>
        {activeStepId && <button type="button" disabled={busy} onClick={() => void requestPreview('skip', activeStepId)}>
          Skip {activeStepId}
        </button>}
        <button type="button" className="em-danger-btn" disabled={busy} onClick={() => void requestPreview('cancel', activeStepId)}>
          Cancel
        </button>
      </>}
      {status === Status.AwaitingApproval && (
        <button type="button" className="em-danger-btn" disabled={busy} onClick={() => void requestPreview('cancel', activeStepId)}>
          Cancel run
        </button>
      )}
      {status === Status.Failed && activeStepId && <>
        {canRetry && (
          <button type="button" className="action" disabled={busy} onClick={() => void requestPreview('retry', activeStepId)}>
            Retry {activeStepId}
          </button>
        )}
        <button type="button" disabled={busy} onClick={() => void requestPreview('skip', activeStepId)}>
          Skip {activeStepId}
        </button>
      </>}
      {canRerun && requestedRerunStepId && (
        <button type="button" disabled={busy} onClick={() => void requestPreview('rerun', requestedRerunStepId, latestRejectedFeedback)}>
          Rerun from {rerunStartStepId}
        </button>
      )}
      {canRunAgain && (
        <button type="button" disabled={busy} onClick={() => void requestPreview('run_again', '')}>
          Run again
        </button>
      )}
    </div>

    {notice && <div className="em-inline-note" role="status">{notice}</div>}
    {error && <div className="em-inline-error" role="alert">{error}</div>}

    {pendingAction && <div className="em-confirm" role="region" aria-label="Confirm execution action">
      <div className="em-confirm-head">
        <strong>{actionHeading(pendingAction.action, pendingDisplayStepId)}</strong>
        <button type="button" onClick={() => setPendingAction(null)}>Dismiss</button>
      </div>
      <p>{pendingAction.preview.allowed ? pendingAction.preview.summary : pendingAction.preview.reason}</p>

      {pendingAction.preview.allowed && <dl className="em-confirm-plan">
        {(pendingAction.preview.reusedSteps?.length ?? 0) > 0 && (
          <div><dt>Reused steps</dt><dd>{pendingAction.preview.reusedSteps!.join(', ')}</dd></div>
        )}
        {stepsToRun.length > 0 && (
          <div><dt>Steps that will run</dt><dd>{stepsToRun.join(', ')}</dd></div>
        )}
        {mayBeSkipped.length > 0 && (
          <div><dt>Steps that may be skipped</dt><dd>{mayBeSkipped.join(', ')}</dd></div>
        )}
        {(pendingAction.preview.skippedByCondition?.length ?? 0) > 0 && (
          <div><dt>Steps skipped by a condition</dt><dd>{pendingAction.preview.skippedByCondition!.join(', ')}</dd></div>
        )}
        {(pendingAction.preview.invalidatedSteps?.length ?? 0) > 0 && (
          <div><dt>Invalidated results</dt><dd>{pendingAction.preview.invalidatedSteps!.join(', ')}</dd></div>
        )}
      </dl>}

      {pendingAction.preview.allowed && <BypassWarning bypasses={pendingAction.preview.bypasses} />}

      {pendingAction.preview.allowed && pendingAction.action === 'rerun' && pendingAction.preview.needsFeedback && (
        <label className="em-feedback-field">
          <span>Feedback for {pendingAction.stepId} (literal, non-secret)</span>
          <textarea
            aria-label="Rerun feedback"
            rows={3}
            placeholder="Describe what to change on this rerun"
            value={feedback}
            onChange={e => setFeedback(e.target.value)}
          />
        </label>
      )}

      <div className="em-confirm-actions">
        <button
          type="button"
          className={pendingAction.action === 'cancel' ? 'em-danger-btn' : 'action'}
          disabled={busy || !pendingAction.preview.allowed}
          onClick={handleConfirm}
        >
          {busy ? 'Applying…' : 'Confirm'}
        </button>
        <button type="button" disabled={busy} onClick={() => setPendingAction(null)}>Cancel</button>
      </div>
    </div>}
  </div>
}
