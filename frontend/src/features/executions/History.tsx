import { useEffect, useRef, useState } from 'react'
import * as executions from '../../bindings/github.com/minhntothex/vela/internal/app/executions'
import * as management from '../../bindings/github.com/minhntothex/vela/internal/app/management'
import type { WorkflowSummary } from '../../bindings/github.com/minhntothex/vela/internal/app/models'
import type { Project, RunSummary, Status } from '../../bindings/github.com/minhntothex/vela/internal/storage/models'
import { Button } from '../../components/ui/button'
import { RunList } from './RunRow'
import { blankFilter, EXECUTIONS_UPDATED_EVENT, runStatusOptions } from './runFormat'

type TimeWindow = '' | '24h' | '7d' | '30d'

const PAGE_LIMIT = 25

const control = 'm-0 min-h-[30px] max-w-full min-w-0 rounded-lg border border-input bg-background px-2 py-1 text-foreground'

function computeAfter(windowRange: TimeWindow): string {
  const hours = windowRange === '24h' ? 24 : windowRange === '7d' ? 24 * 7 : windowRange === '30d' ? 24 * 30 : 0
  if (!hours) return ''
  return new Date(Date.now() - hours * 3600 * 1000).toISOString()
}

export function History({
  openRun,
  initialPendingOnly = false,
}: {
  openRun: (runId: string) => void
  initialPendingOnly?: boolean
}) {
  const [query, setQuery] = useState('')
  const [projectId, setProjectId] = useState('')
  const [workflowId, setWorkflowId] = useState('')
  const [status, setStatus] = useState<Status | ''>('')
  const [timeWindow, setTimeWindow] = useState<TimeWindow>('')
  const [pendingOnly, setPendingOnly] = useState(initialPendingOnly)

  const [projects, setProjects] = useState<Project[]>([])
  const [workflows, setWorkflows] = useState<WorkflowSummary[]>([])

  const [cursors, setCursors] = useState<string[]>([''])
  const [pageIndex, setPageIndex] = useState(0)
  const [items, setItems] = useState<RunSummary[]>([])
  const [nextCursor, setNextCursor] = useState('')
  const [hasMore, setHasMore] = useState(false)
  const [loading, setLoading] = useState(true)
  const [failed, setFailed] = useState(false)
  const [catalogRevision, setCatalogRevision] = useState(0)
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
    pendingOnly: initialPendingOnly,
    cursor: '',
  })

  const currentCursor = cursors[pageIndex] ?? ''
  filterRef.current = { query, projectId, workflowId, status, timeWindow, pendingOnly, cursor: currentCursor }

  useEffect(() => {
    mountedRef.current = true
    return () => { mountedRef.current = false }
  }, [])

  useEffect(() => {
    setPendingOnly(initialPendingOnly)
    setCursors([''])
    setPageIndex(0)
  }, [initialPendingOnly])

  useEffect(() => {
    const refreshCatalog = () => setCatalogRevision(n => n + 1)
    window.addEventListener('vela-projects-changed', refreshCatalog)
    return () => { window.removeEventListener('vela-projects-changed', refreshCatalog) }
  }, [])

  useEffect(() => {
    let mounted = true
    Promise.all([
      management.ListProjects().catch(() => []),
      management.ListWorkflows().catch(() => []),
    ]).then(([projList, wfList]) => {
      if (!mounted) return
      setProjects(projList ?? [])
      setWorkflows(wfList ?? [])
    })
    return () => { mounted = false }
  }, [catalogRevision])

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
    const filter = blankFilter({
      query: current.query.trim(),
      projectId: current.projectId,
      workflowId: current.workflowId,
      statuses: current.status ? [current.status] : null,
      after: computeAfter(current.timeWindow),
      pendingDecisionOnly: current.pendingOnly,
      limit: PAGE_LIMIT,
      cursor: current.cursor,
    })
    executions.ListRuns(filter).then(page => {
      if (!mountedRef.current || requestSeq.current !== seq) return
      setItems(page.items ?? [])
      setNextCursor(page.nextCursor ?? '')
      setHasMore(Boolean(page.hasMore && page.nextCursor))
      setFailed(false)
      if (foreground) setLoading(false)
    }, () => {
      if (!mountedRef.current || requestSeq.current !== seq) return
      setFailed(true)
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
    fetchRuns(true)
  }, [query, projectId, workflowId, status, timeWindow, pendingOnly, currentCursor])

  useEffect(() => {
    const onBackgroundRefresh = () => fetchRuns(false)
    window.addEventListener(EXECUTIONS_UPDATED_EVENT, onBackgroundRefresh)
    window.addEventListener('vela-projects-changed', onBackgroundRefresh)
    return () => {
      window.removeEventListener(EXECUTIONS_UPDATED_EVENT, onBackgroundRefresh)
      window.removeEventListener('vela-projects-changed', onBackgroundRefresh)
    }
  }, [])

  function resetPage() {
    setCursors([''])
    setPageIndex(0)
  }

  function clearFilters() {
    setQuery('')
    setProjectId('')
    setWorkflowId('')
    setStatus('')
    setTimeWindow('')
    setPendingOnly(false)
    resetPage()
  }

  function goNext() {
    if (!hasMore || !nextCursor || loading) return
    setCursors(prev => [...prev.slice(0, pageIndex + 1), nextCursor])
    setPageIndex(i => i + 1)
  }

  function goPrev() {
    if (pageIndex === 0 || loading) return
    setPageIndex(i => i - 1)
  }

  const hasFilters = Boolean(query.trim() || projectId || workflowId || status || timeWindow || pendingOnly)

  return <>
    <div className="flex flex-wrap items-center gap-2 border-b border-border pt-3.5 pb-3 text-[13px]">
      <input
        className={`${control} basis-full appearance-none`}
        aria-label="Search executions"
        type="search"
        placeholder="Search run, project, workflow, or error"
        value={query}
        onChange={e => { setQuery(e.target.value); resetPage() }}
      />
      <select
        className={control}
        aria-label="Filter by project"
        value={projectId}
        onChange={e => { setProjectId(e.target.value); resetPage() }}
      >
        <option value="">All projects</option>
        {projects.map(p => <option key={p.id} value={p.id}>{p.name}</option>)}
      </select>
      <select
        className={control}
        aria-label="Filter by workflow"
        value={workflowId}
        onChange={e => { setWorkflowId(e.target.value); resetPage() }}
      >
        <option value="">All workflows</option>
        {workflows.map(w => <option key={w.id} value={w.id}>{w.name}</option>)}
      </select>
      <select
        className={control}
        aria-label="Filter by status"
        value={status}
        onChange={e => { setStatus(e.target.value as Status | ''); resetPage() }}
      >
        <option value="">All statuses</option>
        {runStatusOptions.map(opt => <option key={opt.value} value={opt.value}>{opt.label}</option>)}
      </select>
      <select
        className={control}
        aria-label="Filter by time"
        value={timeWindow}
        onChange={e => { setTimeWindow(e.target.value as TimeWindow); resetPage() }}
      >
        <option value="">Any time</option>
        <option value="24h">Last 24 hours</option>
        <option value="7d">Last 7 days</option>
        <option value="30d">Last 30 days</option>
      </select>
      <label className="flex items-center gap-1.5">
        <input
          className="m-0 p-0"
          type="checkbox"
          checked={pendingOnly}
          onChange={e => { setPendingOnly(e.target.checked); resetPage() }}
        />
        Pending decisions only
      </label>
      {hasFilters && <Button type="button" variant="link" onClick={clearFilters}>Clear filters</Button>}
    </div>

    {failed && <p role="alert" className="m-0 py-3 text-destructive">Execution history unavailable.</p>}

    <RunList
      label="Runs"
      items={items}
      empty={loading ? 'Loading executions…' : 'No matching executions.'}
      onOpenRun={openRun}
    />

    {/* The old stylesheet styles every nav and nav button as the sidebar; these classes undo that. */}
    <nav className="mt-3.5 flex flex-none flex-row flex-wrap items-center justify-between gap-3" aria-label="History pagination">
      <small className="text-xs text-muted-foreground">Page {pageIndex + 1} · {items.length} {items.length === 1 ? 'run' : 'runs'}</small>
      <div className="flex items-center gap-2">
        <Button type="button" variant="outline" className="w-auto py-0" disabled={pageIndex === 0 || loading} onClick={goPrev}>Previous</Button>
        <Button type="button" variant="outline" className="w-auto py-0" disabled={!hasMore || loading} onClick={goNext}>Next</Button>
      </div>
    </nav>
  </>
}
