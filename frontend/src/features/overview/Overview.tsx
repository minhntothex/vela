import { useEffect, useRef, useState } from 'react'
import * as executions from '../../bindings/github.com/minhntothex/vela/internal/app/executions'
import { Status, type RunSummary } from '../../bindings/github.com/minhntothex/vela/internal/storage/models'
import { Icon } from '../../components/Icon'
import { RecentProjects } from '../Management'
import { RunList } from '../executions/RunRow'
import { blankFilter, EXECUTIONS_UPDATED_EVENT } from '../executions/runFormat'

interface OverviewState {
  pending: RunSummary[]
  active: RunSummary[]
  failures: RunSummary[]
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
  const [failed, setFailed] = useState(false)
  const mountedRef = useRef(true)
  const inFlightRef = useRef(false)
  const queuedRef = useRef(false)

  useEffect(() => {
    mountedRef.current = true
    function load() {
      if (inFlightRef.current) {
        queuedRef.current = true
        return
      }
      inFlightRef.current = true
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
      ]).then(([pendingPage, activePage, failurePage]) => {
        if (!mountedRef.current) return
        setData({
          pending: pendingPage.items ?? [],
          active: activePage.items ?? [],
          failures: failurePage.items ?? [],
        })
        setFailed(false)
      }, () => {
        if (mountedRef.current) setFailed(true)
      }).finally(() => {
        inFlightRef.current = false
        if (mountedRef.current && queuedRef.current) {
          queuedRef.current = false
          load()
        }
      })
    }

    load()
    window.addEventListener(EXECUTIONS_UPDATED_EVENT, load)
    window.addEventListener('vela-projects-changed', load)
    return () => {
      mountedRef.current = false
      window.removeEventListener(EXECUTIONS_UPDATED_EVENT, load)
      window.removeEventListener('vela-projects-changed', load)
    }
  }, [])

  return <>
    {failed && <p role="alert">Execution overview unavailable.</p>}

    <div className="label-line">
      <h3>Pending decisions</h3>
      <button type="button" className="link" onClick={() => openExecutions({ pendingOnly: true })}>
        View pending <Icon name="right" size={14} />
      </button>
    </div>
    <RunList
      label="Pending decisions"
      items={data?.pending ?? []}
      empty={data ? 'No pending decisions.' : 'Loading pending decisions…'}
      onOpenRun={openRun}
    />

    <div className="label-line">
      <h3>Active runs</h3>
      <button type="button" className="link" onClick={() => openExecutions()}>
        All executions <Icon name="right" size={14} />
      </button>
    </div>
    <RunList
      label="Active runs"
      items={data?.active ?? []}
      empty={data ? 'No active runs.' : 'Loading active runs…'}
      onOpenRun={openRun}
    />

    <h3>Recent failures</h3>
    <RunList
      label="Recent failures"
      items={data?.failures ?? []}
      empty={data ? 'No recent failures.' : 'Loading recent failures…'}
      onOpenRun={openRun}
    />

    <h3>Recent projects</h3>
    <RecentProjects open={openProjects} />
  </>
}
