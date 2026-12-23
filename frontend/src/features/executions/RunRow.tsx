import { useEffect, useState } from 'react'
import { Status, type RunSummary } from '../../bindings/github.com/minhntothex/vela/internal/storage/models'
import { Icon } from '../../components/Icon'
import { decisionLabel, formatDuration, formatWhen, shortRunId, statusClass, statusLabel } from './runFormat'
import './executions.css'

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

  return <ul className="rows run-list" aria-label={label}>
    {items.map(run => {
      const decision = decisionLabel(run)
      const duration = formatDuration(run.startedAt, run.updatedAt, run.status, nowMs)
      const when = formatWhen(run.startedAt)
      const subtitle = [
        run.projectName || 'Workspace',
        when,
        run.totalSteps > 0 ? `${run.completedSteps}/${run.totalSteps} steps` : '',
        run.currentStepId && run.status !== 'completed' ? run.currentStepName || `Step ${run.currentStepId}` : '',
        run.failureReason ? run.failureReason : '',
      ].filter(Boolean).join(' · ')

      return <li key={run.runId} className="run-item">
        <button type="button" className="run-row" onClick={() => onOpenRun(run.runId)}>
          <span className="run-id" title={run.runId}>#{shortRunId(run.runId)}</span>
          <div className="run-main">
            <strong>{run.workflowName || run.workflowId}</strong>
            <small>{subtitle}</small>
          </div>
          {decision && <span className="decision-badge">{decision}</span>}
          {duration && <small className="run-duration">{duration}</small>}
          <span className={'state ' + statusClass(run.status)}>{statusLabel(run.status)}</span>
          <Icon name="right" size={14} />
        </button>
      </li>
    })}
    {!items.length && <li className="run-empty">{empty}</li>}
  </ul>
}
