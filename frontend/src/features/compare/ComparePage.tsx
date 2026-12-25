// Two runs of one workflow side by side. The page is a snapshot: it does not reload by itself,
// which would move what is being read.
import { useCallback } from 'react'
import { CompareRuns } from '../../bindings/github.com/minhntothex/vela/internal/app/executions'
import type { ComparisonRun, RunComparison } from '../../bindings/github.com/minhntothex/vela/internal/app/models'
import { Status } from '../../bindings/github.com/minhntothex/vela/internal/storage/models'
import { LoadState, useLoad } from '../../components/LoadState'
import { useFocusNext } from '../../components/navigation'
import { PageHeader } from '../../components/PageHeader'
import { Skeleton } from '../../components/Skeleton'
import { Button } from '../../components/ui/button'
import { go } from '../../route'
import { State } from '../monitor/LiveMonitor'
import { statusClass, statusLabel } from '../monitor/liveState'
import { note, panel, Section } from '../shared'
import { Compared, Result, RunLink, SidesTable } from './Compared'
import { formatMs, StepRow } from './StepRow'

const finished: string[] = [Status.Completed, Status.Failed, Status.Cancelled, Status.Interrupted]

export function ComparePage({ earlier, later }: { earlier: string; later: string }) {
  const read = useCallback(() => CompareRuns(earlier, later), [earlier, later])
  const query = useLoad(read)
  const focusNext = useFocusNext()
  const { data } = query
  const moving = data && [data.earlier, data.later].some(run => !finished.includes(run.status))

  return <>
    <div className="flex-none">
      <PageHeader>
        <Button variant="link" data-back onClick={() => go('Executions')}>← Executions</Button>
      </PageHeader>
      <PageHeader className="pt-1 narrow:pt-1">
        <h2>Compare runs</h2>
        {data && <span className="min-w-0 wrap-anywhere">{data.later.workflowName}</span>}
        {moving && <Button type="button" variant="ghost" className="text-muted-foreground" aria-busy={query.loading || undefined} onClick={event => {
          focusNext('[data-back]', event.currentTarget)
          query.refresh()
        }}>Refresh</Button>}
      </PageHeader>
    </div>
    <section className="page scroll" aria-label="Compare runs">
      <LoadState query={query} name="the comparison" skeleton={<div className={panel + ' px-4 py-3'}><Skeleton shape="lines" count={5} /></div>}>
        {comparison => <Comparison comparison={comparison} />}
      </LoadState>
    </section>
  </>
}

function Comparison({ comparison }: { comparison: RunComparison }) {
  const row = (label: React.ReactNode, value: (run: ComparisonRun) => React.ReactNode): [React.ReactNode, React.ReactNode, React.ReactNode] =>
    [label, value(comparison.earlier), value(comparison.later)]
  const { inputs, steps } = comparison

  return <>
    <div className={panel}>
      <SidesTable label="Runs" rows={[
        row('Run', run => <RunLink id={run.runId} full />),
        row('Status', run => <State value={statusClass(run.status)}>{statusLabel(run.status)}</State>),
        row('Started', run => <span className="font-mono">{new Date(run.startedAt).toLocaleString()}</span>),
        row('Elapsed time, including waiting', run => <span className="font-mono">{formatMs(run.elapsedMs)}</span>),
        row(<>Workflow version<span className="block"><Result word={comparison.sameVersion ? 'Same version' : 'Different versions'} /></span></>,
          run => <span className="font-mono">{run.workflowVersionId.slice(0, 8)}</span>),
      ]} />
    </div>
    {!!inputs?.length && <>
      <Section title="Inputs" />
      <div className={panel + ' [&>:first-child]:border-t-0'}>
        {inputs.map(item => <Compared key={item.name} name={item.name ?? ''} item={item} heading="h4" />)}
      </div>
    </>}
    <Section title="Steps" />
    {comparison.reordered && <p className={note + ' mb-2'}>The steps run in a different order in these two runs.</p>}
    <div className={panel}>
      {steps?.map(step => <StepRow key={(step.earlier?.stepId ?? '') + '|' + (step.later?.stepId ?? '')} step={step} comparison={comparison} />)}
    </div>
  </>
}
