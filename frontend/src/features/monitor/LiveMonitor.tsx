import { Events } from '@wailsio/runtime'
import { useCallback, useEffect, useRef, useState, type CSSProperties, type ReactNode } from 'react'
import {
  GetRunSnapshot,
  ReadAttemptLogs,
  ReplayRunEvents,
  SaveAttemptLogs,
} from '../../bindings/github.com/minhntothex/vela/internal/app/executions'
import type { FileSaveResult } from '../../bindings/github.com/minhntothex/vela/internal/app/models'
import type { LogEntry } from '../../bindings/github.com/minhntothex/vela/internal/artifacts/models'
import { Status, type RunDetail, type StepDetail } from '../../bindings/github.com/minhntothex/vela/internal/storage/models'
import { Divider } from '../../components/Divider'
import { Icon } from '../../components/Icon'
import { LoadFailed } from '../../components/LoadState'
import { moveSelection, useFocusNext } from '../../components/navigation'
import { Notice } from '../../components/Notice'
import { PageHeader } from '../../components/PageHeader'
import { ProjectIcon } from '../../components/ProjectIcon'
import { Skeleton } from '../../components/Skeleton'
import { Button } from '../../components/ui/button'
import { segment, segments } from '../../components/ui/segments'
import { Select } from '../../components/ui/select'
import { stateMarks } from '../../components/ui/state-mark'
import { CompareButton } from '../compare/CompareButton'
import { ArtifactPreviewPanel } from './ArtifactPreviewPanel'
import { DecisionPanel } from './DecisionPanel'
import { ExecutionControls } from './ExecutionControls'
import { LiveLog } from './LiveLog'
import {
  applyRunEvents,
  artifactKey,
  formatElapsed,
  liveRunProgress,
  loadSavedSelection,
  logChunkToEntry,
  matchesLogFilter,
  mergeLogEntries,
  resolveSelection,
  saveSelection,
  statusClass,
  statusLabel,
  skipReason,
  stepArtifacts,
  unwrapBatch,
  type ExecutionBatch,
  type InspectorTab,
  type LogChunk,
  type SavedSelection,
} from './liveState'
import { LimitPanel } from './LimitPanel'
import { atLoopLimit, loopResult, stepName, stepRows } from './loopSteps'
import { ResolvedInputsPanel } from './ResolvedInputsPanel'
import { StepProgress } from './StepProgress'
import { UsageLimitPanel } from './UsageLimitPanel'
import { WorktreeFact, WorktreePanel } from './WorktreePanel'
import './monitor.css'

const batchEventName = 'vela:execution:batch'

// `relative` keeps hidden text inside the scrolling pane.
const detailClass = 'em-detail @container relative flex min-h-0 min-w-0 flex-1 flex-col gap-3 overflow-x-hidden overflow-y-auto overscroll-contain px-4 py-3 [scrollbar-width:thin] max-[701px]:gap-1 max-[701px]:px-3 max-[701px]:py-1.5'
const roundClass = 'em-round flex flex-wrap items-center gap-x-2.5 gap-y-1 border-b border-border px-3 pt-2.5 pb-1.5 text-xs text-muted-foreground'

// Shortened in a narrow window, where the facts keep one line; its title has it whole.
const runIdClass = 'run-id flex-none [font:12px_var(--font-mono)] narrow:max-w-[11ch] narrow:truncate'

export function State({ value, children }: { value: string; children: ReactNode }) {
  const mark = stateMarks[value]
  return <span className={'state ' + value + ' inline-flex items-center gap-1.5 text-xs font-medium ' + mark.tone}>
    <Icon name={mark.icon} size={14} />{children}
  </span>
}

function stepMetaText(step: StepDetail, nowMs: number): ReactNode {
  const attempts = step.attempts ?? []
  if (!attempts.length) {
    if (step.reusedFrom) return `Reused from ${step.reusedFrom.runId}`
    if (step.status === Status.AwaitingApproval) return 'Waiting for decision'
    return skipReason(step)?.label ?? 'Not started'
  }
  const latest = attempts[attempts.length - 1]
  const elapsed = formatElapsed(latest.startedAt, latest.finishedAt, nowMs)
  // One attempt is the usual case: not drawn, so the row stays on two lines, but still read out.
  if (attempts.length === 1) return <><span className="sr-only">1 attempt · </span>{elapsed}</>
  return `${attempts.length} attempts · ${elapsed}`
}

export function LiveMonitor({
  runId,
  initialWorktreeOpen = false,
  onBack,
  onOpenRun,
}: {
  runId: string
  initialWorktreeOpen?: boolean
  onBack: () => void
  onOpenRun?: (runId: string) => void
}) {
  const [detail, setDetail] = useState<RunDetail | null>(null)
  const [loading, setLoading] = useState(true)
  const [loadError, setLoadError] = useState<{ runId: string; error: unknown }>()
  const [reload, setReload] = useState(0)
  // A snapshot read that failed after the first; `busy` marks a retry under way.
  const [stale, setStale] = useState<{ error: unknown; busy?: boolean }>()
  const [width, setWidth] = useState(19)
  const [nowMs, setNowMs] = useState(() => Date.now())
  const [rerunTrigger, setRerunTrigger] = useState<{ stepId: string; feedback: string; version: number } | null>(null)
  const [worktreeOpen, setWorktreeOpen] = useState(initialWorktreeOpen)
  const worktreeTriggerRef = useRef<HTMLButtonElement>(null)
  const [selectionState, setSelectionState] = useState(() => ({
    runId,
    value: loadSavedSelection(runId),
  }))
  const selection = selectionState.runId === runId ? selectionState.value : loadSavedSelection(runId)

  const [logEntries, setLogEntries] = useState<LogEntry[]>([])
  const [logLoading, setLogLoading] = useState(false)
  const [loadingOlder, setLoadingOlder] = useState(false)
  const [hasOlder, setHasOlder] = useState(false)
  const [logTruncated, setLogTruncated] = useState(false)
  // `cursor` is where a catch-up stopped: the lines from there on are still missing.
  const [logFailure, setLogFailure] = useState<{ kind: 'tail' | 'older' | 'latest'; cursor?: number; error: unknown; busy?: boolean }>()
  const [logReload, setLogReload] = useState(0)
  const logTargetRef = useRef('')
  const [prependState, setPrependState] = useState({ count: 0, version: 0 })

  const listRef = useRef<HTMLOListElement>(null)
  const focusNext = useFocusNext()
  const detailRef = useRef<RunDetail | null>(null)
  const bootstrappingRef = useRef(true)
  const pendingBatchesRef = useRef<ExecutionBatch[]>([])
  const replayInFlightRef = useRef<Promise<boolean> | null>(null)
  const refreshInFlightRef = useRef<Promise<void> | null>(null)
  const refreshTriggerRef = useRef<() => Promise<void>>(() => Promise.resolve())

  const logRequestIdRef = useRef(0)
  const logLoadingRef = useRef(false)
  const pendingLogChunksRef = useRef<LogChunk[]>([])
  const oldestCursorRef = useRef(0)
  const lastEndOffsetRef = useRef<number | null>(null)
  const catchupInFlightRef = useRef(false)
  const catchupDirtyRef = useRef(false)

  const updateSelection = useCallback((patch: Partial<SavedSelection>) => {
    setSelectionState(prev => {
      const base = prev.runId === runId ? prev.value : loadSavedSelection(runId)
      const next = { ...base, ...patch }
      saveSelection(runId, next)
      return { runId, value: next }
    })
  }, [runId])

  const allSteps = detail?.steps ?? []
  const rows = stepRows(allSteps)
  // Loop results and rounds that were not needed cannot be selected.
  const steps = rows.flatMap(row => row.kind === 'step' ? [row.step] : [])
  // Numbers follow the whole run, so a collapsed round leaves a gap.
  const numbered = allSteps.filter(s => !s.limit)
  const resolved = resolveSelection(steps, selection.stepId, selection.attemptId)
  const activeStep = resolved.step
  const activeAttempt = resolved.attempt
  const activeStepIndex = activeStep ? allSteps.findIndex(s => s.stepId === activeStep.stepId) : -1
  const activeNumber = activeStep ? numbered.indexOf(activeStep) + 1 : 0
  // The verdict step of the last round comes just before the limit record.
  const waitingRecord = detail && atLoopLimit(detail) ? allSteps[detail.nextStep] : undefined
  const verdictStep = waitingRecord ? allSteps[detail!.nextStep - 1] : undefined
  const verdictArtifacts = verdictStep
    ? stepArtifacts(detail!, verdictStep, verdictStep.attempts?.[verdictStep.attempts.length - 1])
    : []
  const verdict = verdictArtifacts.find(item => item.source === 'final_line')
  // A live event can move the status on before the snapshot that drops the limit arrives.
  const usageLimit = (detail?.status === Status.Paused || detail?.status === Status.Failed) &&
    detail.usageLimit?.stepId === allSteps[detail.nextStep]?.stepId ? detail.usageLimit : undefined
  const activeAttemptIndex = activeStep && activeAttempt
    ? (activeStep.attempts ?? []).findIndex(a => a.id === activeAttempt.id)
    : -1
  const activeTab: InspectorTab = selection.tab ?? 'logs'
  const query = selection.query ?? ''
  const stream = selection.stream ?? ''

  const activeTargetRef = useRef({
    runId,
    stepId: activeStep?.stepId ?? '',
    attemptId: activeAttempt?.id ?? '',
    stream,
    query,
  })
  activeTargetRef.current = {
    runId,
    stepId: activeStep?.stepId ?? '',
    attemptId: activeAttempt?.id ?? '',
    stream,
    query,
  }

  function showLastReport() {
    if (!verdictStep) return
    // Every final_line output holds the same verdict; the report is what else the step wrote.
    const report = verdictArtifacts.find(item => item.source !== 'final_line') ?? verdictArtifacts[0]
    updateSelection({
      stepId: verdictStep.stepId,
      attemptId: verdictStep.attempts?.[verdictStep.attempts.length - 1]?.id,
      tab: 'artifacts',
      artifactKey: report && artifactKey(report),
    })
  }

  // Open the last report when the run reaches its loop limit.
  useEffect(() => {
    showLastReport()
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [waitingRecord?.stepId])

  // A long list of rounds must keep the selected step in view.
  useEffect(() => {
    listRef.current?.querySelector('[aria-current="step"]')?.scrollIntoView?.({ block: 'nearest' })
  }, [activeStep?.stepId])

  // Tick elapsed timer while the run is actively running, and slower while a reset time is counted down.
  const resetsMs = detail?.usageLimit?.resetsMs
  useEffect(() => {
    const running = detail?.status === Status.Running
    if (!running && !resetsMs) return
    setNowMs(Date.now())
    const id = window.setInterval(() => setNowMs(Date.now()), running ? 1000 : 30_000)
    return () => window.clearInterval(id)
  }, [detail?.status, resetsMs])

  const catchUpLogs = useCallback(async (startCursor?: number) => {
    const target = activeTargetRef.current
    if (!target.stepId || !target.attemptId || logLoadingRef.current) return
    if (catchupInFlightRef.current) {
      catchupDirtyRef.current = true
      return
    }
    const reqId = logRequestIdRef.current
    catchupInFlightRef.current = true
    const from = startCursor ?? lastEndOffsetRef.current ?? 0
    let nextCursor = from
    try {
      do {
        catchupDirtyRef.current = false
        for (let pageCount = 0; pageCount < 8; pageCount++) {
          const page = await ReadAttemptLogs({
            runId: target.runId,
            stepId: target.stepId,
            attemptId: target.attemptId,
            cursor: nextCursor,
            limit: 500,
            maxBytes: 512 * 1024,
            backward: false,
            stream: target.stream,
            query: target.query,
          })
          if (logRequestIdRef.current !== reqId) return
          const entries = page.entries ?? []
          if (entries.length) {
            setLogEntries(prev => mergeLogEntries(prev, entries).entries)
          }
          if (page.endOffset > (lastEndOffsetRef.current ?? 0)) {
            lastEndOffsetRef.current = page.endOffset
          }
          if (!page.hasMore || page.nextCursor <= nextCursor) break
          nextCursor = page.nextCursor
        }
        nextCursor = lastEndOffsetRef.current ?? nextCursor
      } while (catchupDirtyRef.current && logRequestIdRef.current === reqId)
      // A catch-up that started later says nothing about the lines before its start.
      setLogFailure(current => current?.kind === 'latest' && from <= current.cursor! ? undefined : current)
    } catch (error) {
      // The loaded lines stay, with the failure above them.
      if (logRequestIdRef.current === reqId) {
        setLogFailure(current => ({ kind: 'latest', error,
          cursor: current?.kind === 'latest' ? Math.min(current.cursor!, nextCursor) : nextCursor }))
      }
    } finally {
      catchupInFlightRef.current = false
    }
  }, [])

  // Subscribe to Wails execution batches BEFORE loading snapshot & replaying missed events.
  useEffect(() => {
    let cancelled = false
    bootstrappingRef.current = true
    pendingBatchesRef.current = []
    detailRef.current = null
    setDetail(null)
    setLoading(true)
    setStale(undefined)

    let refreshDirty = false
    const refreshSnapshot = async () => {
      if (refreshInFlightRef.current) {
        refreshDirty = true
        return refreshInFlightRef.current
      }
      const promise = (async () => {
        try {
          do {
            refreshDirty = false
            try {
              const fresh = await GetRunSnapshot(runId)
              if (cancelled) return
              setStale(undefined)
              if (!detailRef.current || fresh.lastSequence >= detailRef.current.lastSequence) {
                detailRef.current = fresh
                setDetail(fresh)
              }
            } catch (error) {
              // What is shown stays, with the failure above it.
              if (!cancelled) setStale({ error })
            }
          } while (!cancelled && refreshDirty)
        } finally {
          refreshInFlightRef.current = null
        }
      })()
      refreshInFlightRef.current = promise
      return promise
    }
    refreshTriggerRef.current = refreshSnapshot

    let replayDirty = false
    const replayFromCursor = async (): Promise<boolean> => {
      if (replayInFlightRef.current) {
        replayDirty = true
        return replayInFlightRef.current
      }
      const promise = (async () => {
        let needSnapshot = false
        try {
          do {
            replayDirty = false
            while (!cancelled && detailRef.current) {
              const after = detailRef.current.lastSequence
              let page
              try {
                page = await ReplayRunEvents(runId, after, 200)
              } catch {
                // Silent: a new snapshot makes up for the replay, and reports its own failure.
                needSnapshot = true
                break
              }
              if (cancelled || !detailRef.current) return needSnapshot
              const events = page.events ?? []
              if (!events.length) break
              const res = applyRunEvents(detailRef.current, events)
              if (res.applied.length) {
                detailRef.current = res.detail
                setDetail(res.detail)
                if (res.shouldRefreshSnapshot) needSnapshot = true
              }
              if (!page.hasMore || detailRef.current.lastSequence === after) break
            }
          } while (!cancelled && replayDirty)
        } finally {
          replayInFlightRef.current = null
        }
        return needSnapshot
      })()
      replayInFlightRef.current = promise
      return promise
    }

    const processBatch = async (batch: ExecutionBatch) => {
      if (cancelled || batch.runId !== runId || !detailRef.current) return

      const incomingEvents = batch.events ?? []
      let shouldRefresh = false
      let needsReplay = Boolean(batch.gap)

      if (incomingEvents.length) {
        const res = applyRunEvents(detailRef.current, incomingEvents)
        if (res.applied.length) {
          detailRef.current = res.detail
          setDetail(res.detail)
        }
        if (res.needsGapReplay) needsReplay = true
        if (res.shouldRefreshSnapshot) shouldRefresh = true
      }

      // The backend publishes this after storing the gate; replay may already have applied its sequence.
      if (incomingEvents.some(ev => ev.status === Status.AwaitingApproval)) shouldRefresh = true
      // Opening, answering, expiring or closing a question publishes a run-level event at the current sequence.
      if (incomingEvents.some(ev => !ev.stepId && ev.status === Status.Running && ev.sequence <= detailRef.current!.lastSequence)) {
        shouldRefresh = true
      }

      if (!needsReplay && (batch.lastSequence ?? 0) > detailRef.current.lastSequence) {
        needsReplay = true
      }

      if (needsReplay) {
        const replayRequestedRefresh = await replayFromCursor()
        if (cancelled || !detailRef.current) return
        if (replayRequestedRefresh) shouldRefresh = true
        if (incomingEvents.length) {
          const afterReplay = applyRunEvents(detailRef.current, incomingEvents)
          if (afterReplay.applied.length) {
            detailRef.current = afterReplay.detail
            setDetail(afterReplay.detail)
          }
          if (afterReplay.shouldRefreshSnapshot) shouldRefresh = true
        }
      }

      if (shouldRefresh) {
        await refreshSnapshot()
      }

      // Process live log chunks for the currently selected attempt without duplicates.
      const target = activeTargetRef.current
      const matchingChunks = (batch.logs ?? []).filter(
        chunk => chunk.runId === runId && chunk.stepId === target.stepId && chunk.attemptId === target.attemptId,
      )

      if (matchingChunks.length) {
        if (logLoadingRef.current) {
          pendingLogChunksRef.current.push(...matchingChunks)
        } else {
          const prevEnd = lastEndOffsetRef.current
          let minChunkOffset = Number.POSITIVE_INFINITY
          let maxChunkEnd = prevEnd ?? 0
          for (const chunk of matchingChunks) {
            if (chunk.offset < minChunkOffset) minChunkOffset = chunk.offset
            if (chunk.endOffset > maxChunkEnd) maxChunkEnd = chunk.endOffset
          }
          const hasLogGap = prevEnd !== null && minChunkOffset > prevEnd && !target.stream && !target.query
          const dropped = (batch.logsDropped ?? 0) > 0
          const filtered = matchingChunks
            .filter(chunk => matchesLogFilter(chunk, target.stream, target.query))
            .map(logChunkToEntry)
          if (filtered.length) {
            setLogEntries(prev => mergeLogEntries(prev, filtered).entries)
          }
          if (hasLogGap || dropped) {
            void catchUpLogs(prevEnd ?? 0)
          } else {
            lastEndOffsetRef.current = maxChunkEnd
          }
        }
      } else if ((batch.logsDropped ?? 0) > 0 && target.stepId && target.attemptId && !logLoadingRef.current) {
        void catchUpLogs(lastEndOffsetRef.current ?? 0)
      }
    }

    const unsubscribe = Events.On(batchEventName, ev => {
      const batch = unwrapBatch(ev?.data)
      if (!batch || batch.runId !== runId) return
      if (bootstrappingRef.current) {
        pendingBatchesRef.current.push(batch)
        return
      }
      void processBatch(batch)
    })

    void (async () => {
      try {
        const snap = await GetRunSnapshot(runId)
        if (cancelled) return
        detailRef.current = snap
        setDetail(snap)
        setLoading(false)
        setLoadError(undefined)

        const needRefresh = await replayFromCursor()
        if (cancelled) return
        if (needRefresh) await refreshSnapshot()

        bootstrappingRef.current = false
        const queued = pendingBatchesRef.current.splice(0)
        for (const batch of queued) {
          if (cancelled) return
          await processBatch(batch)
        }
      } catch (error) {
        if (cancelled) return
        // The service reports every storage failure alike, including an unverifiable condition record.
        setLoadError({ runId, error })
        setLoading(false)
      }
    })()

    return () => {
      cancelled = true
      refreshTriggerRef.current = () => Promise.resolve()
      unsubscribe()
    }
  }, [runId, catchUpLogs, reload])

  // Load bounded tail logs whenever the selected attempt or search/stream filter changes.
  useEffect(() => {
    const stepId = activeStep?.stepId
    const attemptId = activeAttempt?.id
    const reqId = ++logRequestIdRef.current
    pendingLogChunksRef.current = []
    oldestCursorRef.current = 0
    lastEndOffsetRef.current = null
    const target = [runId, stepId, attemptId, stream, query].join('\n')
    // A retry of the same read keeps the lines that arrived since, and its failure, with the
    // focus on it, until it succeeds.
    const retried = logTargetRef.current === target
    logTargetRef.current = target
    setLogFailure(current => retried && current?.kind === 'tail' ? { ...current, busy: true } : undefined)
    setLogTruncated(false)
    setHasOlder(false)
    setLoadingOlder(false)

    if (!stepId || !attemptId) {
      logLoadingRef.current = false
      setLogLoading(false)
      setLogEntries([])
      return
    }

    logLoadingRef.current = true
    setLogLoading(true)
    if (!retried) setLogEntries([])

    void (async () => {
      try {
        const page = await ReadAttemptLogs({
          runId,
          stepId,
          attemptId,
          cursor: -1,
          limit: 200,
          maxBytes: 256 * 1024,
          backward: true,
          stream,
          query,
        })
        if (logRequestIdRef.current !== reqId) return

        const buffered = pendingLogChunksRef.current.splice(0)
        let maxEnd = page.endOffset
        let hasGap = false
        const bufferedEntries: LogEntry[] = []
        for (const chunk of buffered) {
          if (chunk.offset > maxEnd && !stream && !query) hasGap = true
          if (chunk.endOffset > maxEnd) maxEnd = chunk.endOffset
          if (matchesLogFilter(chunk, stream, query)) {
            bufferedEntries.push(logChunkToEntry(chunk))
          }
        }

        const merged = mergeLogEntries(page.entries ?? [], bufferedEntries)
        oldestCursorRef.current = page.nextCursor
        lastEndOffsetRef.current = hasGap ? page.endOffset : maxEnd
        logLoadingRef.current = false

        setLogFailure(undefined)
        setLogEntries(merged.entries)
        setHasOlder(page.hasOlder)
        setLogTruncated(Boolean(page.truncated))
        setLogLoading(false)

        if (hasGap) void catchUpLogs(page.endOffset)
      } catch (error) {
        if (logRequestIdRef.current !== reqId) return
        logLoadingRef.current = false
        setLogLoading(false)
        setLogFailure({ kind: 'tail', error })
      }
    })()
  }, [runId, activeStep?.stepId, activeAttempt?.id, stream, query, catchUpLogs, logReload])

  async function handleLoadOlder() {
    if (!activeStep || !activeAttempt || loadingOlder || !hasOlder) return
    const reqId = logRequestIdRef.current
    setLoadingOlder(true)
    try {
      const page = await ReadAttemptLogs({
        runId,
        stepId: activeStep.stepId,
        attemptId: activeAttempt.id,
        cursor: oldestCursorRef.current,
        limit: 200,
        maxBytes: 256 * 1024,
        backward: true,
        stream,
        query,
      })
      if (logRequestIdRef.current !== reqId) return
      setLogFailure(current => current?.kind === 'older' ? undefined : current)
      oldestCursorRef.current = page.nextCursor
      setHasOlder(page.hasOlder)
      setLogTruncated(Boolean(page.truncated))
      const incoming = page.entries ?? []
      if (incoming.length) {
        setLogEntries(prev => {
          const merged = mergeLogEntries(prev, incoming)
          if (merged.prepended > 0) {
            setPrependState(s => ({ count: merged.prepended, version: s.version + 1 }))
          }
          return merged.entries
        })
      }
    } catch (error) {
      if (logRequestIdRef.current !== reqId) return
      setLogFailure({ kind: 'older', error })
    } finally {
      if (logRequestIdRef.current === reqId) setLoadingOlder(false)
    }
  }

  async function handleExportLogs(format: 'text' | 'jsonl'): Promise<FileSaveResult | null> {
    if (!activeStep || !activeAttempt) return null
    return SaveAttemptLogs({
      runId,
      stepId: activeStep.stepId,
      attemptId: activeAttempt.id,
      stream,
      query,
      format,
      maxBytes: 4 * 1024 * 1024,
    })
  }

  function selectStep(step: StepDetail) {
    const latestAttempt = step.attempts?.[step.attempts.length - 1]
    updateSelection({
      stepId: step.stepId,
      attemptId: latestAttempt?.id,
      artifactKey: undefined,
    })
  }

  function selectAttempt(attemptId: string) {
    if (!activeStep) return
    updateSelection({
      stepId: activeStep.stepId,
      attemptId,
      artifactKey: undefined,
    })
  }

  const handleOpenRun = useCallback((nextId: string) => {
    if (onOpenRun) {
      onOpenRun(nextId)
      return
    }
    if (typeof window !== 'undefined') {
      window.location.hash = '#/runs/' + encodeURIComponent(nextId)
      window.dispatchEvent(new HashChangeEvent('hashchange'))
    }
  }, [onOpenRun])

  const handleRunChanged = useCallback(() => {
    void refreshTriggerRef.current()
  }, [])

  const handleInspectEvidence = useCallback((stepId: string, key: string) => {
    updateSelection({ stepId, tab: 'artifacts', artifactKey: key })
  }, [updateSelection])

  const handleRequestRerunWithFeedback = useCallback((stepId: string, feedback: string) => {
    updateSelection({ stepId })
    setRerunTrigger(prev => ({ stepId, feedback, version: (prev?.version ?? 0) + 1 }))
  }, [updateSelection])

  // The page header keeps the way back; the bar under it names the run.
  const header = (title: string, details: ReactNode, actions?: ReactNode, children?: ReactNode) => (
    <div className="em-header flex-none">
      <PageHeader>
        <Button variant="link" data-back onClick={onBack}>← Executions</Button>
        {detail && !detail.testStep && <CompareButton className="-mr-[11px] ml-auto" runId={detail.runId} workflowId={detail.workflowId} parentRunId={detail.parentRunId} />}
      </PageHeader>
      <div className="em-bar px-6 pt-1 pb-3 narrow:px-4 narrow:pb-2">
        <h2 title={title} className="min-w-0 text-[22px] leading-7 tracking-[-.35px] max-[701px]:truncate">{title}</h2>
        <div className="em-facts flex min-w-0 flex-wrap items-center gap-x-3 gap-y-0.5 text-[13px] text-muted-foreground narrow:-m-[5px] narrow:flex-nowrap narrow:gap-x-2 narrow:overflow-hidden narrow:p-[5px] narrow:text-xs narrow:whitespace-nowrap">{details}</div>
        {actions}
      </div>
      {children}
    </div>
  )
  const runFact = (id: string) => <span className={runIdClass} title={id}>{id}</span>
  const bodyClass = 'min-h-0 flex-1 overflow-auto px-6 py-3 narrow:px-4'

  // The failure comes first: it stays, with its button busy, while the read is tried again.
  if (!detail && loadError?.runId === runId) {
    return <section className="em" aria-label={`Run ${runId}`}>
      {header('Execution unavailable', runFact(runId))}
      <div className={bodyClass}>
        <LoadFailed name="a verified record of this execution" error={loadError.error} loading={loading} refresh={() => setReload(n => n + 1)} />
      </div>
    </section>
  }

  if (loading && !detail) {
    return <section className="em" aria-label={`Run ${runId}`}>
      {header('Execution', runFact(runId))}
      <div className={bodyClass}><Skeleton shape="lines" count={6} /></div>
    </section>
  }

  if (!detail) return null

  const progress = liveRunProgress(detail)
  const activeState = activeAttempt?.status ?? activeStep?.status ?? detail.status
  const currentArtifacts = stepArtifacts(detail, activeStep, activeAttempt)
  const skip = activeStep ? skipReason(activeStep) : null
  const finishedAt = detail.status === Status.Running ? undefined : detail.updatedAt
  const tabs: [InspectorTab, string][] = [
    ['logs', 'Logs'],
    ['inputs', 'Resolved inputs'],
    ['artifacts', `Artifacts (${currentArtifacts.length})`],
  ]
  const currentStep = detail.status !== Status.Completed
    ? `Current step: ${progress.current ? stepName(progress.current) : '—'}`
    : progress.completed === progress.total ? 'All steps completed' : 'Run completed'

  return <section className="em" aria-label={`Run ${detail.runId}`}>
    {header(
      detail.workflowName,
      <>
        {detail.testStep && <span className="flex-none font-medium text-foreground">Test of step {detail.testStep}</span>}
        {runFact(detail.runId)}
        {detail.projectName && <small className="inline-flex min-w-0 items-center gap-1">
          {detail.projectId && <ProjectIcon projectID={detail.projectId} size={14} />}
          <span className="narrow:truncate" title={detail.projectName}>{detail.projectName}</span>
        </small>}
        {detail.parentRunId && (
          <Button variant="link" className="flex-none" onClick={() => handleOpenRun(detail.parentRunId!)}>
            Parent run #{detail.parentRunId.slice(0, 8)}
          </Button>
        )}
        <WorktreeFact
          detail={detail}
          open={worktreeOpen}
          triggerRef={worktreeTriggerRef}
          onToggle={() => setWorktreeOpen(open => !open)}
        />
        <small className="em-elapsed inline-flex flex-none items-center gap-1 font-mono">
          <Icon name="clock" size={13} />
          {formatElapsed(detail.startedAt, finishedAt, nowMs)}
        </small>
        <span className="flex-none">{progress.text}</span>
        {/* The first fact to be cut short. */}
        <small className="min-w-0 shrink-[100] narrow:truncate" title={currentStep}>{currentStep}</small>
      </>,
      <>
        <State value={statusClass(detail.status)}>{statusLabel(detail.status)}</State>
        <ExecutionControls
          detail={detail}
          selectedStep={activeStep}
          rerunTrigger={rerunTrigger}
          onRunChanged={handleRunChanged}
          onOpenRun={handleOpenRun}
        />
      </>,
      <div className="px-6 pb-3 narrow:px-4 narrow:pb-2">
        <StepProgress steps={progress.counted} current={detail.status !== Status.Completed ? progress.current : undefined}
          settled={progress.settled} text={progress.text} />
      </div>,
    )}

    {progress.failedIndex >= 0 && progress.failedIndex !== activeStepIndex && (
      <div className="em-banner mx-6 mb-3 flex flex-none flex-wrap items-center justify-between gap-2.5 rounded-md bg-destructive/10 px-3 py-2 text-[13px] text-destructive before:hidden narrow:mx-4 narrow:mb-2" role="status">
        <span>Run failed at step {numbered.indexOf(allSteps[progress.failedIndex]) + 1}: {stepName(allSteps[progress.failedIndex])}</span>
        {/* The banner goes away with the click: the tabs of the step it opens are next. */}
        <Button variant="link" onClick={() => {
          focusNext('.em-tabs [aria-selected="true"]')
          selectStep(allSteps[progress.failedIndex])
        }}>
          Inspect failure
        </Button>
      </div>
    )}

    {stale && <div className="flex-none px-6 pb-2 narrow:px-4">
      <LoadFailed name="the latest run state" error={stale.error} loading={stale.busy} refresh={() => {
        setStale(current => current && { ...current, busy: true })
        void refreshTriggerRef.current()
      }} />
    </div>}

    <div className="em-body" style={{ '--em-steps': width + '%' } as CSSProperties}>
      <div className="em-side mx-6 mb-3 flex min-h-0 flex-col overflow-auto rounded-xl border border-border bg-card empty:hidden narrow:mx-4 narrow:mb-2">
        <WorktreePanel
          key={runId}
          detail={detail}
          open={worktreeOpen}
          onClose={returnFocus => {
            setWorktreeOpen(false)
            if (returnFocus) worktreeTriggerRef.current?.focus()
          }}
          onRunChanged={handleRunChanged}
        />
        <DecisionPanel
          detail={detail}
          onRunChanged={handleRunChanged}
          onInspectEvidence={handleInspectEvidence}
          onRequestRerunWithFeedback={handleRequestRerunWithFeedback}
        />
        {!detail.testStep && waitingRecord && verdictStep && (
          <LimitPanel
            key={verdict ? artifactKey(verdict) : 'none'}
            loop={waitingRecord.loop!}
            rounds={verdictStep.round!}
            verdict={verdict}
            onShowReport={showLastReport}
          />
        )}
        {usageLimit && <UsageLimitPanel detail={detail} limit={usageLimit} selectedStepId={activeStep?.stepId} nowMs={nowMs} />}
      </div>

      <div className="em-work mx-6 mb-3 overflow-hidden rounded-xl border border-border bg-card narrow:mx-4 narrow:mb-2">
      {/* Up to 700 px, where the grid stacks, the list is a select. */}
      <div className="em-steps flex min-h-0 min-w-0 flex-col overflow-hidden max-[701px]:border-b max-[701px]:border-border max-[701px]:px-3 max-[701px]:py-1" id="em-live-steps">
        <div className="flex min-h-[42px] flex-none items-center gap-2 border-b border-border px-3 max-[701px]:hidden">
          <h3 className="text-[13px]">Steps</h3>
          <small className="rounded-sm bg-foreground/8 px-1.5 font-medium">{progress.completed}/{progress.total}</small>
        </div>
        <ol ref={listRef} className="scroll flex-1 max-[701px]:hidden" aria-label="Execution steps">
          {rows.map(row => {
            if (row.kind === 'heading') return <li key={row.key} className={roundClass}>{row.text}</li>
            if (row.kind === 'unneeded') return <li key={row.key} className={roundClass}>{row.text}</li>
            if (row.kind === 'result') {
              const result = loopResult(detail, row.step)
              return <li key={row.step.stepId} className={roundClass}>
                <strong className="text-[13px]">Loop {row.step.loop} result</strong>
                <State value={result.state}>{result.text}</State>
              </li>
            }
            const item = row.step
            const i = steps.indexOf(item)
            const state = statusClass(item.status)
            const mark = stateMarks[state]
            // `relative` keeps the hidden text of a row inside the scrolling list.
            return <li key={item.stepId} className="relative border-b border-border">
              <button type="button" className="group min-h-[49px] w-full items-center justify-start gap-[9px] rounded-none px-3 py-1.5 text-left text-foreground focus-visible:-outline-offset-2 aria-[current]:bg-muted aria-[current]:hover:enabled:bg-muted"
                aria-current={item.stepId === activeStep?.stepId ? 'step' : undefined}
                tabIndex={item.stepId === activeStep?.stepId ? 0 : -1}
                onClick={() => selectStep(item)}
                onKeyDown={event => {
                  const next = moveSelection(event, i, steps.length)
                  if (next === undefined) return
                  selectStep(steps[next])
                  listRef.current?.querySelectorAll('button')[next]?.focus()
                }}>
                <span className="w-[17px] flex-none text-center text-muted-foreground [font:12px_var(--font-mono)] group-aria-[current]:text-primary">{numbered.indexOf(item) + 1}</span>
                <span className={'flex w-[17px] flex-none justify-center ' + mark.tone}><Icon name={mark.icon} size={14} /></span>
                <span className="em-step-copy min-w-0 flex-1">
                  <strong className="block text-[13px] font-medium group-aria-[current]:text-accent-foreground">{stepName(item)}</strong>
                  {/* Not drawn: the inspector shows it. It stays part of the row's name. */}
                  <small className="sr-only">{item.agent || item.kind}</small>
                  <span className="em-step-meta flex flex-wrap items-center gap-x-1.5 text-xs text-muted-foreground group-aria-[current]:text-accent-foreground">
                    <span className={'state ' + state + ' font-normal ' + mark.tone}>{statusLabel(item.status)}</span>
                    <small className="text-inherit">{stepMetaText(item, nowMs)}{item.disabled ? ' · Disabled' : ''}</small>
                  </span>
                </span>
              </button>
            </li>
          })}
        </ol>
        <Select className="hidden w-full max-[701px]:block" aria-label="Selected step" value={activeStep?.stepId ?? ''} onChange={e => {
          const found = steps.find(item => item.stepId === e.target.value)
          if (found) selectStep(found)
        }}>
          {/* The narrow layout shows only this list, so it carries the loop lines too. */}
          {rows.map(row => {
            if (row.kind === 'heading') return null
            if (row.kind === 'unneeded') return <option key={row.key} disabled>{row.text}</option>
            if (row.kind === 'result') {
              return <option key={row.step.stepId} disabled>Loop {row.step.loop} result: {loopResult(detail, row.step).text}</option>
            }
            return <option key={row.step.stepId} value={row.step.stepId}>
              {numbered.indexOf(row.step) + 1}. {stepName(row.step)} ({statusLabel(row.step.status)})
            </option>
          })}
        </Select>
      </div>

      <Divider panel="em-live-steps" label="Resize execution steps" vertical value={width} min={16} max={46} onChange={setWidth} />

      {activeStep && <div className={detailClass}>
        <div className="step-heading flex flex-none flex-wrap items-center gap-x-3">
          <h3 className="mr-auto min-w-0 text-[19px] leading-7 tracking-[-.3px] max-[701px]:leading-6">{stepName(activeStep)}</h3>
          <State value={statusClass(activeState)}>{statusLabel(activeState)}</State>
          <div className="flex basis-full flex-wrap items-baseline gap-x-3 gap-y-0.5 text-xs">
            {/* Narrow, the select above has the number and name, and the log needs the line. */}
            <small className="max-[701px]:sr-only">Step {activeNumber} of {numbered.length} · {activeStep.agent || activeStep.kind}</small>
            <dl className="em-meta flex flex-wrap gap-x-3 gap-y-0.5 [&>div]:flex [&>div]:gap-1.5" aria-label="Step details">
              <div>
                <dt>Attempt</dt>
                <dd>{activeAttempt ? `${activeAttemptIndex + 1} of ${(activeStep.attempts ?? []).length}` : 'None'}</dd>
              </div>
              <div>
                <dt>Elapsed</dt>
                <dd>{activeAttempt ? formatElapsed(activeAttempt.startedAt, activeAttempt.finishedAt, nowMs) : '—'}</dd>
              </div>
              {activeStep.profile && <div><dt>Profile</dt><dd>{activeStep.profile}</dd></div>}
              {activeStep.agent && <div><dt>Agent</dt><dd>{activeStep.agent}</dd></div>}
              <div><dt>Kind</dt><dd>{activeStep.kind}</dd></div>
              {activeStep.reusedFrom && <div><dt>Reused from</dt><dd>{activeStep.reusedFrom.runId}</dd></div>}
              {activeAttempt?.continuedFrom && (() => {
                const cf = activeAttempt.continuedFrom
                const sameRun = cf.runId === detail.runId
                const srcStep = sameRun ? allSteps.find(s => s.stepId === cf.stepId) : undefined
                const srcIndex = srcStep?.attempts?.findIndex(a => a.id === cf.attemptId) ?? -1
                const srcNumber = srcIndex >= 0 ? (srcStep!.attempts![srcIndex].number || srcIndex + 1) : 0
                return <div>
                  <dt>Continues</dt>
                  <dd className="inline-flex items-baseline gap-1">
                    <span>{srcStep ? stepName(srcStep) : cf.stepId}</span>
                    {sameRun
                      ? (srcNumber > 0 ? <span>(attempt {srcNumber})</span> : null)
                      : <Button variant="link" className="h-auto p-0 font-mono text-xs" onClick={() => handleOpenRun(cf.runId)}>
                        #{cf.runId.slice(0, 8)}
                      </Button>}
                  </dd>
                </div>
              })()}
              {activeAttempt?.sessionId && <div>
                <dt>Session</dt>
                <dd className="font-mono" title={activeAttempt.sessionId}>
                  {activeAttempt.sessionId.length > 12 ? activeAttempt.sessionId.slice(0, 12) + '…' : activeAttempt.sessionId}
                </dd>
              </div>}
            </dl>
          </div>
        </div>

        {activeAttempt?.reason && <Notice className="flex-none max-[701px]:py-0 max-[701px]:text-xs">
          <strong className="block">Attempt {activeAttempt.number || activeAttemptIndex + 1} {statusLabel(activeAttempt.status).toLowerCase()}</strong>
          <span className="block">{activeAttempt.reason}</span>
          {activeAttempt.reason.includes('The session to continue is no longer available') && (() => {
            const cf = activeAttempt.continuedFrom
            const srcStep = cf?.runId === detail.runId ? allSteps.find(s => s.stepId === cf.stepId) : undefined
            const target = srcStep ? stepName(srcStep) : (cf?.stepId || stepName(activeStep))
            return <span className="mt-1 block text-muted-foreground">Rerun from {target} makes a new session.</span>
          })()}
          {activeAttempt.reason.includes('questions are off for this step') && (
            <span className="mt-1 block text-muted-foreground">Turn on "May ask you questions" on this step in the workflow editor to let the agent ask.</span>
          )}
        </Notice>}

        {(activeAttempt?.questions?.filter(q => q.state !== 'pending').length ?? 0) > 0 && (
          <section className="flex flex-none flex-col gap-2 rounded-md border border-border bg-muted/40 px-3 py-2 text-xs" aria-label="Attempt questions">
            <strong className="text-[13px]">Agent questions</strong>
            {activeAttempt!.questions!.filter(q => q.state !== 'pending').map(q => {
              const askedAt = q.createdMs ? new Date(q.createdMs).toLocaleTimeString(undefined, { hour: 'numeric', minute: '2-digit' }) : ''
              const decidedAt = q.decidedMs ? new Date(q.decidedMs).toLocaleTimeString(undefined, { hour: 'numeric', minute: '2-digit' }) : ''
              const outcome = q.state === 'answered' ? 'Answered' : q.state === 'expired' ? 'No one answered' : 'Cancelled'
              return <div key={q.id} className="flex flex-col gap-1 border-t border-border pt-2 first:border-t-0 first:pt-0">
                <div className="flex flex-wrap items-baseline justify-between gap-2 text-muted-foreground">
                  <span className="font-medium text-foreground">{outcome}</span>
                  <span className="font-mono">{askedAt}{decidedAt ? ` → ${decidedAt}` : ''}</span>
                </div>
                {(q.questions ?? []).map((item, idx) => <div key={idx} className="flex flex-col gap-0.5">
                  <p className="m-0 whitespace-pre-wrap [overflow-wrap:anywhere]">{item.question}</p>
                  {q.state === 'answered' && <p className="m-0 whitespace-pre-wrap text-muted-foreground [overflow-wrap:anywhere]">Answer: {q.answers?.[idx]}</p>}
                </div>)}
              </div>
            })}
          </section>
        )}

        {activeAttempt?.uncertain && activeAttempt.status !== Status.Running && <div className="em-inline-note" role="status">
          Outcome uncertainty was flagged for this attempt. Review persisted state before repeating external actions.
        </div>}

        {skip && <div className="em-inline-note" role="status">
          <strong>Step skipped</strong>
          <span>{skip.explanation}</span>
        </div>}

        {/* One row while both fit, so that the content under it keeps its height. */}
        <div className="flex flex-none flex-wrap items-center gap-x-3 gap-y-1.5 max-[701px]:gap-x-2">
          {(activeStep.attempts?.length ?? 0) > 0 && <div className={'em-attempts max-w-full flex-wrap ' + segments} role="group" aria-label="Attempts">
            {(activeStep.attempts ?? []).map((item, i) => <button key={item.id} type="button" className={segment + ' gap-2 max-[701px]:px-2'}
              aria-pressed={item.id === activeAttempt?.id} onClick={() => selectAttempt(item.id)}>
              <strong className="max-[701px]:sr-only">Attempt {item.number || i + 1}</strong>
              {/* Narrow, the number stands for the name; "Attempt 2 of 2" is above. */}
              <span aria-hidden="true" className="hidden max-[701px]:inline">{item.number || i + 1}</span>
              <State value={statusClass(item.status)}>{statusLabel(item.status)}</State>
              <small className="max-[701px]:sr-only">{formatElapsed(item.startedAt, item.finishedAt, nowMs)}</small>
            </button>)}
          </div>}
          <div className={'em-tabs ' + segments} role="tablist" aria-label="Inspector views">
            {tabs.map(([tab, label]) => <button key={tab} type="button" role="tab" aria-selected={activeTab === tab}
              className={segment + ' max-[701px]:px-2'} onClick={() => updateSelection({ tab })}>
              {label}
            </button>)}
          </div>
        </div>

        {activeTab === 'logs' && (activeAttempt
          ? <LiveLog
            key={`${runId}-${activeStep.stepId}-${activeAttempt.id}`}
            entries={logEntries}
            loading={logLoading}
            loadingOlder={loadingOlder}
            hasOlder={hasOlder}
            truncated={logTruncated}
            failure={logFailure && {
              name: { tail: 'the log', older: 'older log lines', latest: 'the latest log lines' }[logFailure.kind],
              error: logFailure.error,
              loading: logFailure.kind === 'older' ? loadingOlder : logFailure.busy,
              refresh: () => {
                if (logFailure.kind === 'older') return void handleLoadOlder()
                if (logFailure.kind === 'tail') return setLogReload(n => n + 1)
                // One under way does not start where this one stopped: press again after it.
                if (catchupInFlightRef.current) return
                setLogFailure(current => current && { ...current, busy: true })
                void catchUpLogs(logFailure.cursor)
              },
            }}
            query={query}
            stream={stream}
            onQueryChange={value => updateSelection({ query: value })}
            onStreamChange={value => updateSelection({ stream: value })}
            onLoadOlder={() => void handleLoadOlder()}
            onExport={handleExportLogs}
            prependedCount={prependState.count}
            prependedVersion={prependState.version}
          />
          : <div className="em-empty" role="status">
            <strong>{activeStep.status === Status.AwaitingApproval ? 'Awaiting manual approval' : skip ? 'Step did not run' : 'Step has not started'}</strong>
            <p>
              {activeStep.status === Status.AwaitingApproval
                ? 'Inspect the completed outputs and evidence before approving this step.'
                : skip
                ? 'There are no logs or attempts for this step.'
                : progress.failedIndex >= 0 && progress.failedIndex < activeStepIndex
                  ? `Blocked because step ${numbered.indexOf(allSteps[progress.failedIndex]) + 1} (${stepName(allSteps[progress.failedIndex])}) failed.`
                  : 'Logs and attempt details will appear once execution reaches this step.'}
            </p>
          </div>)}

        {activeTab === 'inputs' && (
          <ResolvedInputsPanel
            key={`${runId}:${activeStep.stepId}`}
            detail={detail}
            step={activeStep}
            refreshKey={detail.lastSequence}
          />
        )}

        {activeTab === 'artifacts' && (
          <ArtifactPreviewPanel
            artifacts={currentArtifacts}
            selectedKey={selection.artifactKey}
            onSelect={key => updateSelection({ artifactKey: key })}
          />
        )}
      </div>}
      </div>
    </div>
  </section>
}
