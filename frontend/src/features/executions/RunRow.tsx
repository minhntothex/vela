import { useEffect, useState } from 'react'
import { Status, type RunSummary } from '../../bindings/github.com/minhntothex/vela/internal/storage/models'
import { Icon } from '../../components/Icon'
import { decisionLabel, formatDuration, formatWhen, shortRunId, statusClass, statusLabel } from './runFormat'
import './executions.css'

// Keyed by statusClass. The sign goes with the word, so a state never depends on its color.
const states: Record<string, { sign: string; tone: string }> = {
  Running: { sign: '▸', tone: 'text-primary' },
  Awaiting: { sign: '◷', tone: 'text-warning' },
  Paused: { sign: '‖', tone: 'text-warning' },
  Completed: { sign: '✓', tone: 'text-success' },
  Failed: { sign: '✕', tone: 'text-destructive' },
  Interrupted: { sign: '!', tone: 'text-destructive' },
  Cancelled: { sign: '⊘', tone: 'text-muted-foreground' },
  Pending: { sign: '○', tone: 'text-muted-foreground' },
}

export function RunList({
  items,
  empty,
  label = 'Runs',
  onOpenRun,
}: {
  items: RunSummary[]
  empty: string
  label?: string
  onOpenRun: (runId: string) => void
}) {
  const hasRunning = items.some(run => run.status === Status.Running)
  const [nowMs, setNowMs] = useState(() => Date.now())

  useEffect(() => {
    if (!hasRunning) return
    setNowMs(Date.now())
    const id = window.setInterval(() => setNowMs(Date.now()), 1000)
    return () => window.clearInterval(id)
  }, [hasRunning])

  return <ul className="text-[13px]" aria-label={label}>
    {items.map(run => {
      const decision = decisionLabel(run)
      const duration = formatDuration(run.startedAt, run.updatedAt, run.status, nowMs)
      const when = formatWhen(run.startedAt)
      const name = run.workflowName || run.workflowId
      const state = statusClass(run.status)
      const subtitle = [
        run.projectName || 'Workspace',
        when,
        run.totalSteps > 0 ? `${run.completedSteps}/${run.totalSteps} steps` : '',
        run.currentStepId && run.status !== 'completed' ? run.currentStepName || `Step ${run.currentStepId}` : '',
        run.failureReason ? run.failureReason : '',
      ].filter(Boolean).join(' · ')

      return <li key={run.runId} className="border-b border-border">
        <button type="button" onClick={() => onOpenRun(run.runId)}
          className="m-0 flex min-h-[52px] w-full flex-wrap items-center justify-start gap-x-3 gap-y-1 rounded-none px-1 py-[7px] text-left font-normal text-foreground hover:enabled:bg-muted">
          <span className="run-id w-[82px] shrink-0 font-mono text-xs text-muted-foreground" title={run.runId}>#{shortRunId(run.runId)}</span>
          <span className="min-w-[180px] flex-1">
            <strong className="block truncate font-[550]" title={name}>{name}</strong>
            <small className="block truncate text-xs text-muted-foreground" title={subtitle}>{subtitle}</small>
          </span>
          <span className="ml-auto flex flex-wrap items-center justify-end gap-3">
            {decision && <span className="text-xs font-[550] whitespace-nowrap text-warning">{decision}</span>}
            {duration && <small className="min-w-[52px] text-right text-xs whitespace-nowrap text-muted-foreground">{duration}</small>}
            <span className={`state ${state} flex w-[132px] min-w-0 items-center gap-1.5 text-xs font-[550] before:hidden ${states[state].tone}`}>
              <span aria-hidden="true">{states[state].sign}</span>{statusLabel(run.status)}
            </span>
            <Icon name="right" size={14} />
          </span>
        </button>
      </li>
    })}
    {!items.length && <li className="border-b border-border px-1 py-3.5 text-muted-foreground">{empty}</li>}
  </ul>
}
