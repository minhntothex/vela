import { useEffect, useRef, useState, type ReactNode } from 'react'
import * as executions from '../../bindings/github.com/minhntothex/vela/internal/app/executions'
import * as management from '../../bindings/github.com/minhntothex/vela/internal/app/management'
import { Status, type Project, type RunSummary } from '../../bindings/github.com/minhntothex/vela/internal/storage/models'
import { Icon } from '../../components/Icon'
import { LoadFailed } from '../../components/LoadState'
import { Skeleton } from '../../components/Skeleton'
import { Button } from '../../components/ui/button'
import { RecentProjects } from '../Projects'
import { PROJECTS_CHANGED } from '../shared'
import { RunList, skeletonInPanel } from '../executions/RunRow'
import { blankFilter, EXECUTIONS_UPDATED_EVENT } from '../executions/runFormat'

const panel = 'overflow-hidden rounded-xl border border-border bg-card'

// A section is its title above one panel.
function Title({ title, children }: { title: string; children?: ReactNode }) {
  // The first one stands 8px below the page header: the page adds the other 4px.
  return <div className="mt-[22px] mb-2 flex min-h-[34px] flex-wrap items-center justify-between gap-3 first:mt-1">
    <h3 className="text-[14px]">{title}</h3>
    {children}
  </div>
}

interface OverviewState {
  pending: RunSummary[]
  active: RunSummary[]
  failures: RunSummary[]
  projects: Project[]
}

export function Overview({
  openRun,
  openExecutions,
  openProjects,
}: {
  openRun: (runId: string) => void
  openExecutions: (preset?: { pendingOnly?: boolean }) => void
  openProjects: () => void
}) {
  const [data, setData] = useState<OverviewState>()
  const [error, setError] = useState<unknown>()
  const [loading, setLoading] = useState(true)
  const mountedRef = useRef(true)
  const inFlightRef = useRef(false)
  const queuedRef = useRef(false)
  const refreshRef = useRef(() => {})

  useEffect(() => {
    mountedRef.current = true
    function load() {
      if (inFlightRef.current) {
        queuedRef.current = true
        return
      }
      inFlightRef.current = true
      setLoading(true)
      Promise.all([
        executions.ListRuns(blankFilter({ pendingDecisionOnly: true, limit: 10 })),
        executions.ListRuns(blankFilter({
          statuses: [Status.Running, Status.AwaitingApproval, Status.Paused],
          limit: 10,
        })),
        executions.ListRuns(blankFilter({
          statuses: [Status.Failed, Status.Interrupted],
          limit: 5,
        })),
        management.ListProjects(),
      ]).then(([pendingPage, activePage, failurePage, projects]) => {
        if (!mountedRef.current) return
        setData({
          pending: pendingPage.items ?? [],
          active: activePage.items ?? [],
          failures: failurePage.items ?? [],
          projects: projects ?? [],
        })
        setError(undefined)
      }, (failure: unknown) => {
        if (mountedRef.current) setError(failure ?? true)
      }).finally(() => {
        inFlightRef.current = false
        if (!mountedRef.current) return
        if (queuedRef.current) {
          queuedRef.current = false
          load()
        } else setLoading(false)
      })
    }

    refreshRef.current = load
    load()
    window.addEventListener(EXECUTIONS_UPDATED_EVENT, load)
    window.addEventListener(PROJECTS_CHANGED, load)
    return () => {
      mountedRef.current = false
      window.removeEventListener(EXECUTIONS_UPDATED_EVENT, load)
      window.removeEventListener(PROJECTS_CHANGED, load)
    }
  }, [])

  const runs = (label: string, items: RunSummary[] | undefined, empty: string) =>
    <div className={panel}><RunList label={label} items={items} empty={empty} onOpenRun={openRun} /></div>

  // Also the shape of the first load, with a skeleton in the place of each section.
  const sections = (shown?: OverviewState) => <>
    <Title title="Pending decisions">
      <Button type="button" variant="link" onClick={() => openExecutions({ pendingOnly: true })}>
        View pending <Icon name="right" size={14} />
      </Button>
    </Title>
    {runs('Pending decisions', shown?.pending, 'No pending decisions.')}

    <Title title="Active runs">
      <Button type="button" variant="link" onClick={() => openExecutions()}>
        All executions <Icon name="right" size={14} />
      </Button>
    </Title>
    {runs('Active runs', shown?.active, 'No active runs.')}

    <Title title="Recent failures" />
    {runs('Recent failures', shown?.failures, 'No recent failures.')}

    <Title title="Recent projects" />
    <div className={panel}>
      {shown ? <RecentProjects projects={shown.projects} open={openProjects} />
        : <div className={skeletonInPanel}><Skeleton count={2} /></div>}
    </div>
  </>

  // LoadState's rule, written out so that the sections stay the same elements when the data
  // arrives: a button that was focused or about to be pressed must not be replaced.
  return <div className="text-[13px]">
    {error !== undefined && <LoadFailed name="the overview" error={error} loading={loading} refresh={() => refreshRef.current()} />}
    {(data !== undefined || error === undefined) && sections(data)}
  </div>
}
