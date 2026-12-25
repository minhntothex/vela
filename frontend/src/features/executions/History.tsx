import { useEffect, useRef, useState } from 'react'
import * as executions from '../../bindings/github.com/minhntothex/vela/internal/app/executions'
import * as management from '../../bindings/github.com/minhntothex/vela/internal/app/management'
import type { RunSummary, Status } from '../../bindings/github.com/minhntothex/vela/internal/storage/models'
import { Icon } from '../../components/Icon'
import { LoadFailed, useLoad } from '../../components/LoadState'
import { useFocusNext } from '../../components/navigation'
import { ProjectIcon } from '../../components/ProjectIcon'
import { SearchMenu, type Choice } from '../../components/SearchMenu'
import { Button } from '../../components/ui/button'
import { Input } from '../../components/ui/input'
import { Select } from '../../components/ui/select'
import { cn } from '../../lib/utils'
import { PROJECTS_CHANGED } from '../shared'
import { RunList } from './RunRow'
import { blankFilter, EXECUTIONS_UPDATED_EVENT, runStatusOptions } from './runFormat'

type TimeWindow = '' | '24h' | '7d' | '30d'
type RunKind = '' | 'exclude' | 'only'

const PAGE_LIMIT = 25

const ALL_PROJECTS: Choice = { id: '', name: 'All projects' }

async function projectChoices(): Promise<Choice[]> {
  const list = (await management.ListProjects()) ?? []
  return [ALL_PROJECTS, ...list.map(p => ({ id: p.id, name: p.name, detail: p.root, icon: <ProjectIcon projectID={p.id} /> }))]
}

async function workflowChoices() { return (await management.ListWorkflows()) ?? [] }

function computeAfter(windowRange: TimeWindow): string {
  const hours = windowRange === '24h' ? 24 : windowRange === '7d' ? 24 * 7 : windowRange === '30d' ? 24 * 30 : 0
  if (!hours) return ''
  return new Date(Date.now() - hours * 3600 * 1000).toISOString()
}

// The filters and the paging stay in place and the runs between them scroll. The page around this
// screen has to be a column for that; when there is too little height, it scrolls as a whole.
const fill = 'flex flex-1 flex-col [.page:has(>&)]:flex [.page:has(>&)]:flex-1 [.page:has(>&)]:flex-col [.page:has(>&)]:pb-3'

export function History({
  openRun,
  initialPendingOnly = false,
}: {
  openRun: (runId: string) => void
  initialPendingOnly?: boolean
}) {
  const [query, setQuery] = useState('')
  // The whole choice, so that the filter still names a project that has been removed.
  const [project, setProject] = useState(ALL_PROJECTS)
  const projectId = project.id
  const [workflowId, setWorkflowId] = useState('')
  const [status, setStatus] = useState<Status | ''>('')
  const [timeWindow, setTimeWindow] = useState<TimeWindow>('')
  const [kind, setKind] = useState<RunKind>('')
  const [pendingOnly, setPendingOnly] = useState(initialPendingOnly)

  const workflows = useLoad(workflowChoices, PROJECTS_CHANGED)

  const [cursors, setCursors] = useState<string[]>([''])
  const [pageIndex, setPageIndex] = useState(0)
  // `key` is the filter and cursor that the rows answer.
  const [page, setPage] = useState<{ key: string; items: RunSummary[]; nextCursor: string; hasMore: boolean }>()
  const [loading, setLoading] = useState(true)
  const [failure, setFailure] = useState<unknown>()
  const [turned, setTurned] = useState<'previous' | 'next'>()
  const scroller = useRef<HTMLDivElement>(null)
  const focusNext = useFocusNext()
  const requestSeq = useRef(0)
  const inFlightRef = useRef(false)
  const queuedRefreshRef = useRef(false)
  const mountedRef = useRef(true)
  const filterRef = useRef({
    query: '',
    projectId: '',
    workflowId: '',
    status: '' as Status | '',
    timeWindow: '' as TimeWindow,
    kind: '' as RunKind,
    pendingOnly: initialPendingOnly,
    cursor: '',
  })

  const currentCursor = cursors[pageIndex] ?? ''
  filterRef.current = { query, projectId, workflowId, status, timeWindow, kind, pendingOnly, cursor: currentCursor }

  useEffect(() => {
    mountedRef.current = true
    return () => { mountedRef.current = false }
  }, [])

  useEffect(() => {
    setPendingOnly(initialPendingOnly)
    setCursors([''])
    setPageIndex(0)
  }, [initialPendingOnly])

  function fetchRuns(foreground: boolean) {
    if (!foreground && inFlightRef.current) {
      queuedRefreshRef.current = true
      return
    }
    const seq = ++requestSeq.current
    inFlightRef.current = true
    if (foreground) {
      queuedRefreshRef.current = false
      setLoading(true)
    }
    const current = filterRef.current
    const key = JSON.stringify(current)
    const filter = blankFilter({
      query: current.query.trim(),
      projectId: current.projectId,
      workflowId: current.workflowId,
      statuses: current.status ? [current.status] : null,
      after: computeAfter(current.timeWindow),
      pendingDecisionOnly: current.pendingOnly,
      ...(current.kind && { tests: current.kind }),
      limit: PAGE_LIMIT,
      cursor: current.cursor,
    })
    executions.ListRuns(filter).then(found => {
      if (!mountedRef.current || requestSeq.current !== seq) return
      setPage({ key, items: found.items ?? [], nextCursor: found.nextCursor ?? '',
        hasMore: Boolean(found.hasMore && found.nextCursor) })
      setFailure(undefined)
      if (foreground) setLoading(false)
    }, (error: unknown) => {
      if (!mountedRef.current || requestSeq.current !== seq) return
      setFailure(error ?? true)
      // A refresh keeps its rows. Rows of another page or filter would pass for these.
      setPage(shown => shown?.key === key ? shown : undefined)
      if (foreground) setLoading(false)
    }).finally(() => {
      if (requestSeq.current !== seq) return
      inFlightRef.current = false
      if (mountedRef.current && queuedRefreshRef.current) {
        queuedRefreshRef.current = false
        fetchRuns(false)
      }
    })
  }

  useEffect(() => {
    setFailure(undefined)
    if (scroller.current) scroller.current.scrollTop = 0
    fetchRuns(true)
  }, [query, projectId, workflowId, status, timeWindow, kind, pendingOnly, currentCursor])

  useEffect(() => {
    const onBackgroundRefresh = () => fetchRuns(false)
    window.addEventListener(EXECUTIONS_UPDATED_EVENT, onBackgroundRefresh)
    window.addEventListener(PROJECTS_CHANGED, onBackgroundRefresh)
    return () => {
      window.removeEventListener(EXECUTIONS_UPDATED_EVENT, onBackgroundRefresh)
      window.removeEventListener(PROJECTS_CHANGED, onBackgroundRefresh)
    }
  }, [])

  function resetPage() {
    setCursors([''])
    setPageIndex(0)
  }

  function clearFilters() {
    setQuery('')
    setProject(ALL_PROJECTS)
    setWorkflowId('')
    setStatus('')
    setTimeWindow('')
    setKind('')
    setPendingOnly(false)
    resetPage()
  }

  function goNext() {
    if (!page?.hasMore || loading) return
    setTurned('next')
    setCursors(prev => [...prev.slice(0, pageIndex + 1), page.nextCursor])
    setPageIndex(i => i + 1)
  }

  function goPrev() {
    if (pageIndex === 0 || loading) return
    setTurned('previous')
    setPageIndex(i => i - 1)
  }

  const hasFilters = Boolean(query.trim() || projectId || workflowId || status || timeWindow || kind || pendingOnly)
  // No empty message while another answer is awaited or beside a failure.
  const rows = page && (page.items.length > 0 || (!loading && failure === undefined)) ? page.items : undefined
  // Rows, or the skeleton that stands for them.
  const listed = rows !== undefined || failure === undefined

  return <div className={fill}>
    <div className="flex flex-none flex-col gap-2 pt-3.5 pb-3 text-[13px]">
      <div className="flex items-center gap-3">
        <Input
          className="min-w-0 flex-1 appearance-none"
          aria-label="Search executions"
          type="search"
          placeholder="Search run, project, workflow, or error"
          value={query}
          onChange={e => { setQuery(e.target.value); resetPage() }}
        />
        <label className="flex flex-none items-center gap-1.5">
          <input
            className="m-0"
            type="checkbox"
            checked={pendingOnly}
            onChange={e => { setPendingOnly(e.target.checked); resetPage() }}
          />
          Pending decisions only
        </label>
        {hasFilters && <Button type="button" variant="link" className="flex-none" onClick={() => { focusNext('[aria-label="Search executions"]'); clearFilters() }}>Clear filters</Button>}
      </div>
      {/* One row from 700 px up; wraps below 700 px so all five filters stay readable. */}
      <div className="flex items-center gap-2 max-[701px]:flex-wrap">
        <SearchMenu label="Projects" load={projectChoices} empty="No projects."
          onPick={choice => { setProject(choice); resetPage() }}
          trigger={<Button type="button" variant="outline" className="max-w-56 min-w-0 flex-1 justify-start gap-1.5 px-2 font-normal text-foreground max-[701px]:min-w-[140px]">
            <span className="sr-only">Filter by project: </span>
            {projectId && <ProjectIcon projectID={projectId} size={14} />}
            <span className="min-w-0 flex-1 truncate text-left" title={project.name}>{project.name}</span>
            <Icon name="down" size={14} />
          </Button>} />
        <Select
          className="max-w-56 min-w-0 flex-1 max-[701px]:min-w-[140px]"
          aria-label="Filter by workflow"
          value={workflowId}
          onChange={e => { setWorkflowId(e.target.value); resetPage() }}
        >
          <option value="">All workflows</option>
          {workflows.data?.map(w => <option key={w.id} value={w.id}>{w.name}</option>)}
          {workflowId && !workflows.data?.some(w => w.id === workflowId) && <option value={workflowId}>Removed workflow</option>}
        </Select>
        <Select
          className="max-w-44 min-w-0 flex-1 max-[701px]:min-w-[130px]"
          aria-label="Filter by status"
          value={status}
          onChange={e => { setStatus(e.target.value as Status | ''); resetPage() }}
        >
          <option value="">All statuses</option>
          {runStatusOptions.map(opt => <option key={opt.value} value={opt.value}>{opt.label}</option>)}
        </Select>
        <Select
          className="max-w-44 min-w-0 flex-1 max-[701px]:min-w-[130px]"
          aria-label="Filter by time"
          value={timeWindow}
          onChange={e => { setTimeWindow(e.target.value as TimeWindow); resetPage() }}
        >
          <option value="">Any time</option>
          <option value="24h">Last 24 hours</option>
          <option value="7d">Last 7 days</option>
          <option value="30d">Last 30 days</option>
        </Select>
        <Select
          className="max-w-44 min-w-0 flex-1 max-[701px]:min-w-[130px]"
          aria-label="Filter by kind"
          value={kind}
          onChange={e => { setKind(e.target.value as RunKind); resetPage() }}
        >
          <option value="">All runs</option>
          <option value="exclude">Without tests</option>
          <option value="only">Tests only</option>
        </Select>
      </div>
      {workflows.error !== undefined && <LoadFailed name="workflows" {...workflows} />}
    </div>

    {failure !== undefined && <div className="flex-none">
      <LoadFailed name="execution history" error={failure} loading={loading} refresh={() => fetchRuns(true)} />
    </div>}

    {/* The outer box takes the room left; the panel ends after its last row and scrolls when there are more. */}
    <div className="flex min-h-[156px] flex-1 basis-0 flex-col">
      {/* The scroll padding keeps a row focused by keyboard out from under the column heads, which
          would also hide an inset focus ring, so this one is drawn outside. */}
      <div ref={scroller} role="region" aria-label="Run history" tabIndex={0}
        className={cn('scroll min-h-0 flex-initial focus-visible:outline-offset-0', listed && 'scroll-pt-10 rounded-xl border border-border bg-card')}>
        {listed && <RunList head label="Runs" items={rows} empty="No matching executions." onOpenRun={openRun} />}
      </div>
    </div>

    <nav className="flex flex-none flex-wrap items-center justify-between gap-3 pt-2.5" aria-label="History pagination">
      <small className="text-xs text-muted-foreground">Page {pageIndex + 1}{rows && ` · ${rows.length} ${rows.length === 1 ? 'run' : 'runs'}`}</small>
      <div className="flex items-center gap-2">
        <Button type="button" variant="outline" disabled={pageIndex === 0 || loading}
          aria-busy={(loading && turned === 'previous') || undefined} onClick={goPrev}>Previous</Button>
        <Button type="button" variant="outline" disabled={!page?.hasMore || loading}
          aria-busy={(loading && turned === 'next') || undefined} onClick={goNext}>Next</Button>
      </div>
    </nav>
  </div>
}
