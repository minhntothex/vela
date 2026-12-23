import { useEffect, useId, useRef, useState } from 'react'
import {
  DecideApproval,
  PermissionInteractions,
  ReopenApproval,
  RespondPermission,
} from '../../bindings/github.com/minhntothex/vela/internal/app/runs'
import type { PermissionInteraction } from '../../bindings/github.com/minhntothex/vela/internal/app/models'
import { Status, type ApprovalSummary, type ArtifactSummary, type RunDetail } from '../../bindings/github.com/minhntothex/vela/internal/storage/models'
import { artifactKey } from './liveState'
import { safeBackendReason } from './ExecutionControls'
import { stepNameById } from './loopSteps'

export interface DecisionPanelProps {
  detail: RunDetail
  onRunChanged: () => void
  onInspectEvidence: (stepId: string, key: string) => void
  onRequestRerunWithFeedback: (stepId: string, feedback: string) => void
}

function defaultRerunTargetForGate(detail: RunDetail, gateStepId: string): string {
  const steps = detail.steps ?? []
  const gateIdx = steps.findIndex(s => s.stepId === gateStepId)
  const search = gateIdx > 0 ? steps.slice(0, gateIdx) : steps
  const lastAgent = [...search].reverse().find(s => s.kind === 'agent' && !s.disabled && s.skipReason !== 'loop_passed')
  return lastAgent?.stepId ?? search[0]?.stepId ?? ''
}

// Keyed by run and approval, so a draft, error or pending call cannot outlive its gate.
function PendingApproval({
  runId,
  approval,
  onRunChanged,
  onInspectEvidence,
}: {
  runId: string
  approval: ApprovalSummary
  onRunChanged: () => void
  onInspectEvidence: (stepId: string, key: string) => void
}) {
  const [feedback, setFeedback] = useState('')
  const [submitting, setSubmitting] = useState(false)
  const [decisionError, setDecisionError] = useState('')

  async function submitApproval(decision: 'approved' | 'rejected') {
    setSubmitting(true)
    setDecisionError('')
    try {
      await DecideApproval({
        runId,
        stepId: approval.stepId,
        approvalId: approval.id,
        evidenceVersion: approval.evidenceVersion,
        decision,
        feedback,
      })
      onRunChanged()
    } catch (err) {
      const reason = safeBackendReason(err)
      setDecisionError(reason ?? 'Decision was rejected because the approval gate is stale, expired, or evidence changed.')
    } finally {
      setSubmitting(false)
    }
  }

  return <section className="em-decision-card" aria-label="Workflow approval">
    <div className="em-decision-head">
      <span className="em-kind-badge">Workflow decision</span>
      <strong>{approval.action || `Approve ${approval.target}`}</strong>
      <small>Step {approval.stepId} · Target {approval.target} · Evidence {approval.evidenceVersion.slice(0, 12)}</small>
    </div>

    {(approval.evidence?.length ?? 0) > 0 && <div className="em-evidence-row">
      <small>Evidence:</small>
      {(approval.evidence as ArtifactSummary[]).map(art => (
        <button
          key={artifactKey(art)}
          type="button"
          className="link"
          onClick={() => onInspectEvidence(approval.stepId, artifactKey(art))}
        >
          Inspect {art.filename}
        </button>
      ))}
    </div>}

    <label className="em-feedback-field">
      <span>Feedback (optional, non-secret)</span>
      <textarea
        aria-label="Approval feedback"
        rows={2}
        placeholder="Add review notes or requested changes"
        value={feedback}
        onChange={e => setFeedback(e.target.value)}
      />
    </label>

    {decisionError && <div className="em-inline-error" role="alert">{decisionError}</div>}

    <div className="em-confirm-actions">
      <button type="button" className="action" disabled={submitting} onClick={() => void submitApproval('approved')}>
        {submitting ? 'Submitting…' : 'Approve and continue'}
      </button>
      <button type="button" className="em-danger-btn" disabled={submitting} onClick={() => void submitApproval('rejected')}>
        Reject
      </button>
    </div>
  </section>
}

// The command or MCP call to allow, as received: nothing trimmed or joined. The
// line count and overflow note come first, so blank lines cannot hide the rest.
function Question({ text, label }: { text: string; label: string }) {
  const box = useRef<HTMLPreElement>(null)
  const note = useId()
  const [cut, setCut] = useState(false)
  useEffect(() => {
    const el = box.current!
    const measure = () => setCut(el.scrollHeight > el.clientHeight + 1)
    measure()
    if (typeof ResizeObserver === 'undefined') return
    const observer = new ResizeObserver(measure)
    observer.observe(el)
    return () => observer.disconnect()
  }, [text])
  const lines = text.split('\n').length
  return <>
    {(lines > 1 || cut) && <small id={note}>
      {lines > 1 && `${lines} lines. `}{cut && 'Not all of it is visible: scroll to read the rest before you answer.'}
    </small>}
    <pre ref={box} className="em-question" role="region" tabIndex={0} aria-label={label}
      aria-describedby={lines > 1 || cut ? note : undefined}>{text}</pre>
  </>
}

export function DecisionPanel({
  detail,
  onRunChanged,
  onInspectEvidence,
  onRequestRerunWithFeedback,
}: DecisionPanelProps) {
  const [reopening, setReopening] = useState(false)
  const [decisionError, setDecisionError] = useState('')

  const [permissions, setPermissions] = useState<PermissionInteraction[]>([])
  const [permBusyId, setPermBusyId] = useState('')
  const [permError, setPermError] = useState('')

  const pendingApproval = detail.pendingApproval ?? null
  const awaitingStep = !pendingApproval && detail.status === Status.AwaitingApproval
    ? (detail.steps ?? []).find(s => s.status === Status.AwaitingApproval)
    : undefined
  const pendingPermCount = detail.pendingPermissions?.length ?? 0
  const runningClaude = detail.steps?.some(step => step.agent === 'claude' && step.status === Status.Running)

  useEffect(() => {
    setDecisionError('')
  }, [detail.runId, pendingApproval?.id])

  useEffect(() => {
    if (!pendingPermCount && !runningClaude) {
      setPermissions([])
      setPermError('')
      return
    }
    let cancelled = false
    // Opening a runtime permission does not advance the run event sequence.
    const refresh = () => PermissionInteractions(detail.runId).then(
      items => {
        if (!cancelled) setPermissions(items ?? [])
      },
      () => {
        if (!cancelled) {
          // Fall back to read-only non-interactive display if capability lookup fails.
          setPermissions((detail.pendingPermissions ?? []).map(p => ({
            id: p.id,
            stepId: p.stepId,
            attemptId: p.attemptId,
            provider: p.provider,
            requestId: p.requestId,
            expiresMs: p.expiresMs,
            interactive: false,
            reason: 'Interactive tool permission responses are not supported by this adapter session.',
          })))
        }
      },
    )
    void refresh()
    const timer = runningClaude ? window.setInterval(refresh, 1500) : undefined
    return () => { cancelled = true; window.clearInterval(timer) }
  }, [detail.runId, runningClaude, detail.lastSequence, pendingPermCount, detail.pendingPermissions])

  async function handleReopenApproval() {
    if (!awaitingStep) return
    setReopening(true)
    setDecisionError('')
    try {
      await ReopenApproval(detail.runId, awaitingStep.stepId)
      onRunChanged()
    } catch {
      setDecisionError('Unable to reopen approval review because evidence or workspace state changed.')
    } finally {
      setReopening(false)
    }
  }

  async function handlePermissionReply(perm: PermissionInteraction, allow: boolean) {
    setPermBusyId(perm.id)
    setPermError('')
    try {
      await RespondPermission({
        runId: detail.runId,
        permissionId: perm.id,
        allow,
      })
      onRunChanged()
    } catch {
      setPermError('Tool permission response was rejected because the request is unsupported or no longer active.')
    } finally {
      setPermBusyId('')
    }
  }

  const latestRejected = !pendingApproval && detail.status === Status.Cancelled
    ? [...(detail.approvals ?? [])].reverse().find(item => item.decision === 'rejected')
    : undefined

  if (!pendingApproval && !awaitingStep && !latestRejected && permissions.length === 0) {
    return null
  }

  return <div className="em-decisions">
    {awaitingStep && <section className="em-decision-card" aria-label="Workflow approval">
      <div className="em-decision-head">
        <span className="em-kind-badge">Workflow decision</span>
        <strong>Approval review expired at {awaitingStep.stepId}</strong>
        <small>Re-verify evidence to open a fresh approval request</small>
      </div>
      {decisionError && <div className="em-inline-error" role="alert">{decisionError}</div>}
      <div className="em-confirm-actions">
        <button type="button" className="action" disabled={reopening} onClick={() => void handleReopenApproval()}>
          {reopening ? 'Reopening…' : 'Reopen approval review'}
        </button>
      </div>
    </section>}

    {pendingApproval && <PendingApproval
      key={`${detail.runId}:${pendingApproval.id}`}
      runId={detail.runId}
      approval={pendingApproval}
      onRunChanged={onRunChanged}
      onInspectEvidence={onInspectEvidence}
    />}

    {latestRejected && <section className="em-decision-card em-decision-rejected" aria-label="Rejected approval">
      <div className="em-decision-head">
        <span className="em-kind-badge">Workflow decision</span>
        <strong>Approval rejected at {latestRejected.stepId}</strong>
        <small>Target {latestRejected.target} remained blocked</small>
      </div>
      {latestRejected.feedback && <p className="em-rejected-feedback">Feedback: {latestRejected.feedback}</p>}
      <div className="em-confirm-actions">
        <button
          type="button"
          className="action"
          onClick={() => {
            const targetStep = defaultRerunTargetForGate(detail, latestRejected.stepId)
            if (targetStep) onRequestRerunWithFeedback(targetStep, latestRejected.feedback ?? '')
          }}
        >
          Rerun with feedback
        </button>
      </div>
    </section>}

    {permissions.length > 0 && <section className="em-tool-card" aria-label="Agent tool requests">
      <div className="em-decision-head">
        <span className="em-kind-badge em-tool-badge">Agent tool request</span>
        <strong>Runtime permission request ({permissions.length})</strong>
        <small>Separate from workflow approval gates</small>
      </div>

      {permError && <div className="em-inline-error" role="alert">{permError}</div>}

      <ul className="em-tool-list">
        {permissions.map(item => <li key={item.id} className={item.interactive ? 'em-question-item' : undefined}>
          <div className="em-tool-meta">
            <strong>{item.provider}</strong>
            <small>Step {stepNameById(detail.steps, item.stepId)} · Attempt {item.attemptId} · Request {item.requestId}</small>
          </div>
          {item.interactive && <Question text={item.reason ?? ''}
            label={`${item.provider} request for step ${stepNameById(detail.steps, item.stepId)}`} />}
          {item.interactive ? <div className="em-confirm-actions">
            <button
              type="button"
              className="action"
              disabled={permBusyId === item.id}
              onClick={() => void handlePermissionReply(item, true)}
            >
              Allow tool
            </button>
            <button
              type="button"
              className="em-danger-btn"
              disabled={permBusyId === item.id}
              onClick={() => void handlePermissionReply(item, false)}
            >
              Deny tool
            </button>
          </div> : <small className="em-tool-unsupported">
            {item.reason || 'Interactive tool permission responses are not supported by this adapter session.'}
          </small>}
        </li>)}
      </ul>
    </section>}
  </div>
}
