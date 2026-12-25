// The way from a run to its comparison with another run of the same workflow. It takes plain
// values, because the run's detail changes with every live event and would reload the open menu.
import { useCallback } from 'react'
import { ListRuns } from '../../bindings/github.com/minhntothex/vela/internal/app/executions'
import type { RunSummary } from '../../bindings/github.com/minhntothex/vela/internal/storage/models'
import { SearchMenu, type Choice } from '../../components/SearchMenu'
import { Button } from '../../components/ui/button'
import { cn } from '../../lib/utils'
import { goCompare } from '../../route'
import { blankFilter } from '../executions/runFormat'
import { statusLabel } from '../monitor/liveState'

export interface WorkflowRunChoice extends Choice {
  run: RunSummary
}

// Lists up to 200 newest real runs (excluding single-step tests) of one workflow.
export async function loadWorkflowRuns(workflowId: string): Promise<WorkflowRunChoice[]> {
  const page = await ListRuns(blankFilter({ workflowId, tests: 'exclude', limit: 200 }))
  return (page.items ?? []).map(run => ({
    id: run.runId,
    name: new Date(run.startedAt).toLocaleString(undefined, { dateStyle: 'short', timeStyle: 'short' }) + ' · ' + statusLabel(run.status),
    detail: run.runId,
    run,
  }))
}

interface OtherRun extends Choice {
  // Whether it started before the run that is shown.
  before: boolean
}

export function CompareButton({ runId, workflowId, parentRunId, className }: { runId: string; workflowId: string; parentRunId?: string; className?: string }) {
  const load = useCallback(async (): Promise<OtherRun[]> => {
    const items = await loadWorkflowRuns(workflowId)
    // Newest first, so at an equal start time the run that comes later in the list is the earlier one.
    // A run that is not in the list is older than all of them.
    const at = items.findIndex(item => item.id === runId)
    const others = items.map((item, i): OtherRun => ({
      id: item.id,
      name: item.name,
      detail: item.id === parentRunId ? item.id + ' · Parent run' : item.detail,
      before: at >= 0 && (item.run.startedAt < items[at].run.startedAt || (item.run.startedAt === items[at].run.startedAt && i > at)),
    })).filter(run => run.id !== runId)
    return others.sort((a, b) => Number(b.id === parentRunId) - Number(a.id === parentRunId))
  }, [runId, workflowId, parentRunId])

  return <SearchMenu label="Runs" load={load} empty="No other runs of this workflow."
    onPick={(run: OtherRun) => run.before ? goCompare(run.id, runId) : goCompare(runId, run.id)}
    trigger={<Button type="button" variant="ghost" data-row={'compare/' + runId} className={cn('text-muted-foreground', className)}>Compare</Button>} />
}
