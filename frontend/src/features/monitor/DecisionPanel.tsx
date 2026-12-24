import { useEffect, useId, useRef, useState } from 'react'
import {
  DecideApproval,
  PermissionInteractions,
  ReopenApproval,
  RespondPermission,
} from '../../bindings/github.com/minhntothex/vela/internal/app/runs'
import type { PermissionInteraction } from '../../bindings/github.com/minhntothex/vela/internal/app/models'
import { Status, type ApprovalSummary, type ArtifactSummary, type RunDetail } from '../../bindings/github.com/minhntothex/vela/internal/storage/models'
import { useFocusNext } from '../../components/navigation'
import { Notice } from '../../components/Notice'
import { Button } from '../../components/ui/button'
import { artifactKey } from './liveState'
import { safeBackendReason } from './ExecutionControls'
import { stepNameById } from './loopSteps'

export interface DecisionPanelProps {
  detail: RunDetail
  onRunChanged: () => void
  onInspectEvidence: (stepId: string, key: string) => void
  onRequestRerunWithFeedback: (stepId: string, feedback: string) => void
}

// In the decision column the head stacks; above the body it stays on few lines.
const headClass = 'flex flex-none flex-wrap items-baseline gap-x-2 gap-y-1 min-[1001px]:flex-col min-[1001px]:items-start'
const kindClass = 'text-[11px] font-semibold'
const actionsClass = 'mt-auto flex flex-none flex-wrap gap-2 pt-1'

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
  fill,
  onRunChanged,
  onInspectEvidence,
  onAnswer,
}: {
  runId: string
  approval: ApprovalSummary
  fill: string
  onRunChanged: () => void
  onInspectEvidence: (stepId: string, key: string) => void
  onAnswer: () => void
}) {
  const [feedback, setFeedback] = useState('')
  const [submitting, setSubmitting] = useState<'approved' | 'rejected'>()
  const [decisionError, setDecisionError] = useState('')

  async function submitApproval(decision: 'approved' | 'rejected') {
    onAnswer()
    setSubmitting(decision)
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
      setSubmitting(undefined)
    }
  }

  return <section className={'em-decision-card flex flex-col gap-2.5 text-[13px]' + fill} aria-label="Workflow approval">
    <div className={headClass}>
      <span className={kindClass + ' text-warning'}>Workflow decision</span>
      <strong className="text-[15px]">{approval.action || `Approve ${approval.target}`}</strong>
      <small>Step {approval.stepId} · Target {approval.target} · Evidence {approval.evidenceVersion.slice(0, 12)}</small>
    </div>

    {/* What is read scrolls; the answers below stay in view. The padding, taken back by the
        margin, leaves room for the focus rings that this box would clip. */}
    <div className="-m-[5px] flex min-h-16 flex-auto flex-col gap-2.5 overflow-auto p-[5px]">
      {(approval.evidence?.length ?? 0) > 0 && <div className="flex flex-wrap items-center gap-1.5">
        <small>Evidence:</small>
        {(approval.evidence as ArtifactSummary[]).map(art => (
          <Button
            key={artifactKey(art)}
            variant="link"
            onClick={() => onInspectEvidence(approval.stepId, artifactKey(art))}
          >
            Inspect {art.filename}
          </Button>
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
    </div>

    {decisionError && <Notice className="flex-none">{decisionError}</Notice>}

    <div className={actionsClass}>
      <Button type="button" className="flex-1" disabled={!!submitting} aria-busy={submitting === 'approved' || undefined} onClick={() => void submitApproval('approved')}>
        Approve and continue
      </Button>
      <Button type="button" variant="destructive" disabled={!!submitting} aria-busy={submitting === 'rejected' || undefined} onClick={() => void submitApproval('rejected')}>
        Reject
      </Button>
    </div>
  </section>
}

// The command or MCP call to allow, as received: nothing trimmed or joined. The
// line count and overflow note come first, so blank lines cannot hide the rest.
function Question({ text, label, capped }: { text: string; label: string; capped: boolean }) {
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
    <pre ref={box} role="region" tabIndex={0} aria-label={label}
      className={'em-question m-0 min-h-16 overflow-auto rounded-md border border-border bg-muted p-2.5 text-xs' + (capped ? ' max-h-40 flex-none' : '')}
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
  const [permBusy, setPermBusy] = useState<{ id: string; allow: boolean }>()
  const [permError, setPermError] = useState('')
  // The last lookup failed: a request may be waiting that the run does not show.
  const [permUnknown, setPermUnknown] = useState(false)
  const focusNext = useFocusNext()
  // An answered request leaves. The toolbar is never an answer, so a repeated Enter allows nothing.
  const answered = () => focusNext('.em-controls')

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
      setPermUnknown(false)
      return
    }
    let cancelled = false
    // Opening a runtime permission does not advance the run event sequence.
    const refresh = () => PermissionInteractions(detail.runId).then(
      items => {
        if (cancelled) return
        setPermissions(items ?? [])
        setPermUnknown(false)
      },
      () => {
        if (!cancelled) {
          setPermUnknown(true)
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
    answered()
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
    answered()
    setPermBusy({ id: perm.id, allow })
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
      setPermBusy(undefined)
    }
  }

  const latestRejected = !pendingApproval && detail.status === Status.Cancelled
    ? [...(detail.approvals ?? [])].reverse().find(item => item.decision === 'rejected')
    : undefined

  // With stored requests shown read only, they speak for themselves.
  const unchecked = permUnknown && permissions.length === 0
  if (!pendingApproval && !awaitingStep && !latestRejected && permissions.length === 0 && !unchecked) {
    return null
  }

  // A request that waits alone takes the whole height, and only what is read in it
  // shrinks. Several keep their own height and the panel scrolls, so none overlaps.
  const alone = permissions.length + [pendingApproval, awaitingStep, latestRejected].filter(Boolean).length === 1
  const fill = alone ? ' min-h-0 flex-auto' : ' flex-none'

  return <div className="em-decisions flex min-h-0 flex-auto flex-col gap-3 overflow-auto overscroll-contain px-[18px] py-3 [scrollbar-width:thin]">
    {awaitingStep && <section className="em-decision-card flex flex-auto flex-col gap-2.5 text-[13px]" aria-label="Workflow approval">
      <div className={headClass}>
        <span className={kindClass + ' text-warning'}>Workflow decision</span>
        <strong className="text-[15px]">Approval review expired at {awaitingStep.stepId}</strong>
        <small>Re-verify evidence to open a fresh approval request</small>
      </div>
      {decisionError && <Notice className="flex-none">{decisionError}</Notice>}
      <div className={actionsClass}>
        <Button type="button" className="flex-1" disabled={reopening} aria-busy={reopening || undefined} onClick={() => void handleReopenApproval()}>
          Reopen approval review
        </Button>
      </div>
    </section>}

    {pendingApproval && <PendingApproval
      key={`${detail.runId}:${pendingApproval.id}`}
      runId={detail.runId}
      approval={pendingApproval}
      fill={fill}
      onRunChanged={onRunChanged}
      onInspectEvidence={onInspectEvidence}
      onAnswer={answered}
    />}

    {latestRejected && <section className="em-decision-card em-decision-rejected flex flex-none flex-col items-start gap-2 text-[13px]" aria-label="Rejected approval">
      <div className={headClass}>
        <span className={kindClass + ' text-destructive'}>Workflow decision</span>
        <strong className="text-[15px]">Approval rejected at {latestRejected.stepId}</strong>
        <small>Target {latestRejected.target} remained blocked</small>
      </div>
      {latestRejected.feedback && <p className="m-0">Feedback: {latestRejected.feedback}</p>}
      <Button
        type="button"
        onClick={() => {
          const targetStep = defaultRerunTargetForGate(detail, latestRejected.stepId)
          if (targetStep) onRequestRerunWithFeedback(targetStep, latestRejected.feedback ?? '')
        }}
      >
        Rerun with feedback
      </Button>
    </section>}

    {unchecked && <Notice className="flex-none">Could not check for tool requests.</Notice>}

    {permissions.length > 0 && <section className={'em-tool-card flex flex-col gap-2.5 text-[13px]' + fill} aria-label="Agent tool requests">
      <div className={headClass}>
        <span className={kindClass + ' text-primary'}>Agent tool request</span>
        <strong className="text-[15px]">Runtime permission request ({permissions.length})</strong>
        <small>Separate from workflow approval gates</small>
      </div>

      {permError && <Notice className="flex-none">{permError}</Notice>}

      <ul className={'flex flex-col gap-3' + fill}>
        {permissions.map(item => <li key={item.id}
          className={'flex flex-col gap-2' + fill + (permissions.length === 1 ? '' : ' border-t border-border pt-3')}>
          <div className="flex flex-none flex-wrap items-center gap-x-2">
            <strong>{item.provider}</strong>
            <small>Step {stepNameById(detail.steps, item.stepId)} · Attempt {item.attemptId} · Request {item.requestId}</small>
          </div>
          {item.interactive && <Question text={item.reason ?? ''} capped={!alone}
            label={`${item.provider} request for step ${stepNameById(detail.steps, item.stepId)}`} />}
          {item.interactive ? <div className={actionsClass}>
            <Button type="button" className="flex-1" disabled={permBusy?.id === item.id} aria-busy={(permBusy?.id === item.id && permBusy.allow) || undefined}
              onClick={() => void handlePermissionReply(item, true)}>
              Allow tool
            </Button>
            <Button type="button" variant="destructive" disabled={permBusy?.id === item.id} aria-busy={(permBusy?.id === item.id && !permBusy.allow) || undefined}
              onClick={() => void handlePermissionReply(item, false)}>
              Deny tool
            </Button>
          </div> : <small>
            {item.reason || 'Interactive tool permission responses are not supported by this adapter session.'}
          </small>}
        </li>)}
      </ul>
    </section>}
  </div>
}
