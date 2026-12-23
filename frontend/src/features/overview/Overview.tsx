import { useEffect, useRef, useState, type ReactNode } from 'react'
import * as executions from '../../bindings/github.com/minhntothex/vela/internal/app/executions'
import { Status, type RunSummary } from '../../bindings/github.com/minhntothex/vela/internal/storage/models'
import { Icon } from '../../components/Icon'
import { Button } from '../../components/ui/button'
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

  return <div className="max-w-[760px] text-[13px]">
    {failed && <p role="alert" className="m-0 py-3 text-destructive">Execution overview unavailable.</p>}

    <Section title="Pending decisions">
      <Button type="button" variant="link" onClick={() => openExecutions({ pendingOnly: true })}>
        View pending <Icon name="right" size={14} />
      </Button>
    </Section>
    <RunList
      label="Pending decisions"
      items={data?.pending ?? []}
      empty={data ? 'No pending decisions.' : 'Loading pending decisions…'}
      onOpenRun={openRun}
    />

    <Section title="Active runs">
      <Button type="button" variant="link" onClick={() => openExecutions()}>
        All executions <Icon name="right" size={14} />
      </Button>
    </Section>
    <RunList
      label="Active runs"
      items={data?.active ?? []}
      empty={data ? 'No active runs.' : 'Loading active runs…'}
      onOpenRun={openRun}
    />

    <Section title="Recent failures" />
    <RunList
      label="Recent failures"
      items={data?.failures ?? []}
      empty={data ? 'No recent failures.' : 'Loading recent failures…'}
      onOpenRun={openRun}
    />

    <Section title="Recent projects" />
    {/* RecentProjects draws its own rows; this only keeps a long name or folder inside the window. */}
    <div className="[&>.row>small]:min-w-0 [&>.row>small]:wrap-anywhere [&>.row>strong]:min-w-[180px] [&>.row>strong]:wrap-anywhere">
      <RecentProjects open={openProjects} />
    </div>
  </div>
}

function Section({ title, children }: { title: string; children?: ReactNode }) {
  return <div className="mt-[22px] flex min-h-[34px] flex-wrap items-center justify-between gap-3 border-b border-border pb-1.5">
    <h3 className="text-[13px]">{title}</h3>
    {children}
  </div>
}
