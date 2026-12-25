import { useEffect, useState } from 'react'
import { Status, type RunSummary } from '../../bindings/github.com/minhntothex/vela/internal/storage/models'
import { Icon } from '../../components/Icon'
import { ProjectIcon } from '../../components/ProjectIcon'
import { Skeleton } from '../../components/Skeleton'
import { stateMarks } from '../../components/ui/state-mark'
import { cn } from '../../lib/utils'
import { decisionLabel, formatDuration, formatWhen, statusClass, statusLabel } from './runFormat'

// One template for the head and every row, so the columns line up. The last three have a
// floor: a running clock does not move them, and one list lines up with the next.
const columns = 'grid gap-x-4 grid-cols-[minmax(0,2fr)_minmax(0,1.2fr)_minmax(0,1.6fr)_minmax(76px,max-content)_minmax(64px,max-content)_minmax(150px,max-content)] narrow:grid-cols-[minmax(0,1fr)_minmax(64px,max-content)_minmax(150px,max-content)]'
const across = 'col-span-full grid grid-cols-subgrid gap-x-4'

// A skeleton's rows, lined up with the rows of the panel they stand in.
export const skeletonInPanel = '[&_[data-slot=skeleton]]:py-0 [&_[data-slot=skeleton]>[aria-hidden]]:px-4 [&_[data-slot=skeleton]>:last-child]:border-b-0'

export function RunList({
  items,
  empty,
  label = 'Runs',
  head = false,
  onOpenRun,
}: {
  // Undefined while the first answer is awaited.
  items?: RunSummary[]
  empty: string
  label?: string
  head?: boolean
  onOpenRun: (runId: string) => void
}) {
  const hasRunning = Boolean(items?.some(run => run.status === Status.Running))
  const [nowMs, setNowMs] = useState(() => Date.now())

  useEffect(() => {
    if (!hasRunning) return
    setNowMs(Date.now())
    const id = window.setInterval(() => setNowMs(Date.now()), 1000)
    return () => window.clearInterval(id)
  }, [hasRunning])

  return <div className={cn(columns, 'text-[13px]')}>
    {/* Each row's name says what its cells are, so the column heads are for the eye. */}
    {head && <div aria-hidden="true" className={cn(across, 'sticky top-0 z-10 border-b border-border bg-card px-4 pt-3 pb-2 text-xs font-medium whitespace-nowrap text-muted-foreground')}>
      <span>Workflow</span>
      <span className="narrow:hidden">Project</span>
      <span className="narrow:hidden">Step</span>
      <span className="narrow:hidden">Started</span>
      <span className="text-right">Time</span>
      <span>Status</span>
    </div>}
    {!items ? <div className={cn('col-span-full', skeletonInPanel)}><Skeleton count={head ? 3 : 2} /></div>
      : <ul className={across} aria-label={label}>
        {items.map(run => {
          const decision = decisionLabel(run)
          const duration = formatDuration(run.startedAt, run.updatedAt, run.status, nowMs)
          const name = run.workflowName || run.workflowId
          const project = run.projectName || 'Workspace'
          const step = run.currentStepId && run.status !== 'completed' ? run.currentStepName || `Step ${run.currentStepId}` : ''
          const state = statusClass(run.status)

          return <li key={run.runId} className={cn(across, 'relative border-b border-border last:border-b-0', decision && 'bg-warning/9')}>
            <button type="button" data-row={'executions/' + run.runId} onClick={() => onOpenRun(run.runId)}
              className={cn(across, 'm-0 min-h-[52px] content-center items-center gap-y-0.5 rounded-none px-4 py-2 text-left font-normal text-foreground hover:enabled:bg-foreground/4')}>
              <span className="col-start-1 row-start-1 min-w-0">
                <strong className="block truncate text-[14px] font-medium" title={name}>{name}</strong>
                {run.testStep && <span className="block truncate text-muted-foreground" title={`Test of step ${run.testStep}`}>Test of step {run.testStep}</span>}
                {run.failureReason && <span className="block truncate text-muted-foreground narrow:sr-only" title={run.failureReason}>{run.failureReason}</span>}
              </span>
              {/* Columns of their own, or one line under the name in a narrow window. */}
              <span className="contents narrow:col-start-1 narrow:row-start-2 narrow:flex narrow:min-w-0 narrow:gap-3 narrow:text-muted-foreground">
                <span className="col-start-2 row-start-1 flex min-w-0 items-center gap-1.5">
                  {run.projectId && <ProjectIcon projectID={run.projectId} size={14} />}
                  <span className="truncate" title={project}>{project}</span>
                </span>
                <span className="col-start-4 row-start-1 whitespace-nowrap text-muted-foreground">{formatWhen(run.startedAt)}</span>
              </span>
              <span className="col-start-3 row-start-1 flex min-w-0 gap-1.5 narrow:sr-only">
                {run.totalSteps > 0 && <>
                  <span className="font-mono whitespace-nowrap">{run.completedSteps}/{run.totalSteps}<span className="sr-only"> steps</span></span>{' '}
                </>}
                {step && <span className="truncate text-muted-foreground" title={step}>{step}</span>}
              </span>
              <span className="col-start-5 row-start-1 text-right font-mono whitespace-nowrap narrow:col-start-2 narrow:row-end-3">{duration}</span>
              <span className="col-start-6 row-start-1 flex flex-col items-start whitespace-nowrap narrow:col-start-3 narrow:row-end-3">
                <span className={`state ${state} flex items-center gap-1.5 font-medium ${stateMarks[state].tone}`}>
                  <Icon name={stateMarks[state].icon} size={14} />{statusLabel(run.status)}
                </span>
                {decision && <span className="text-xs font-medium text-warning">{decision}</span>}
                {/* Not a decision that waits: quiet, and no tint on the row. */}
                {run.usageLimit && <span className="text-xs text-muted-foreground">Usage limit</span>}
              </span>
            </button>
          </li>
        })}
        {!items.length && <li className="col-span-full px-4 py-3.5 text-muted-foreground">{empty}</li>}
      </ul>}
  </div>
}
