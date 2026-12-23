import { Events } from '@wailsio/runtime'
import { useCallback, useEffect, useRef, useState } from 'react'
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
import { Icon, type IconName } from '../../components/Icon'
import { moveSelection } from '../../components/navigation'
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
import './monitor.css'

const batchEventName = 'vela:execution:batch'

function stepIcon(step: StepDetail): IconName {
  if (step.kind === 'approval') return 'Approval'
  if (step.kind === 'command') return 'Command'
  return step.agent === 'codex' ? 'Codex' : 'Claude'
}

function stepMetaText(step: StepDetail, nowMs: number): string {
  const attempts = step.attempts ?? []
  if (!attempts.length) {
    if (step.reusedFrom) return `Reused from ${step.reusedFrom.runId}`
    if (step.status === Status.AwaitingApproval) return 'Waiting for decision'
    return skipReason(step)?.label ?? 'Not started'
  }
  const latest = attempts[attempts.length - 1]
  const elapsed = formatElapsed(latest.startedAt, latest.finishedAt, nowMs)
  return `${attempts.length} ${attempts.length === 1 ? 'attempt' : 'attempts'} · ${elapsed}`
}

export function LiveMonitor({
  runId,
  onBack,
  onOpenRun,
}: {
  runId: string
  onBack: () => void
  onOpenRun?: (runId: string) => void
}) {
  const [detail, setDetail] = useState<RunDetail | null>(null)
  const [loading, setLoading] = useState(true)
  const [loadError, setLoadError] = useState('')
  const [width, setWidth] = useState(32)
  const [nowMs, setNowMs] = useState(() => Date.now())
  const [rerunTrigger, setRerunTrigger] = useState<{ stepId: string; feedback: string; version: number } | null>(null)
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
  const [logError, setLogError] = useState('')
  const [prependState, setPrependState] = useState({ count: 0, version: 0 })

  const listRef = useRef<HTMLOListElement>(null)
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

  // Tick elapsed timer while the run is actively running.
  useEffect(() => {
    if (detail?.status !== Status.Running) return
    const id = window.setInterval(() => setNowMs(Date.now()), 1000)
    return () => window.clearInterval(id)
  }, [detail?.status])

  const catchUpLogs = useCallback(async (startCursor?: number) => {
    const target = activeTargetRef.current
    if (!target.stepId || !target.attemptId || logLoadingRef.current) return
    if (catchupInFlightRef.current) {
      catchupDirtyRef.current = true
      return
    }
    const reqId = logRequestIdRef.current
    catchupInFlightRef.current = true
    try {
      let nextCursor = startCursor ?? lastEndOffsetRef.current ?? 0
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
    } catch {
      // Keep already loaded logs visible; next event or manual refresh can retry.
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
    setLoadError('')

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
              if (!detailRef.current || fresh.lastSequence >= detailRef.current.lastSequence) {
                detailRef.current = fresh
                setDetail(fresh)
              }
            } catch {
              // Preserve existing snapshot on transient refresh failure.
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
              const page = await ReplayRunEvents(runId, after, 200)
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

        const needRefresh = await replayFromCursor()
        if (cancelled) return
        if (needRefresh) await refreshSnapshot()

        bootstrappingRef.current = false
        const queued = pendingBatchesRef.current.splice(0)
        for (const batch of queued) {
          if (cancelled) return
          await processBatch(batch)
        }
      } catch {
        if (cancelled) return
        // The service reports every storage failure alike, including an unverifiable condition record.
        setLoadError('Unable to load execution snapshot. The run record may be unavailable or could not be verified.')
        setLoading(false)
      }
    })()

    return () => {
      cancelled = true
      refreshTriggerRef.current = () => Promise.resolve()
      unsubscribe()
    }
  }, [runId, catchUpLogs])

  // Load bounded tail logs whenever the selected attempt or search/stream filter changes.
  useEffect(() => {
    const stepId = activeStep?.stepId
    const attemptId = activeAttempt?.id
    const reqId = ++logRequestIdRef.current
    pendingLogChunksRef.current = []
    oldestCursorRef.current = 0
    lastEndOffsetRef.current = null
    setLogError('')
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
    setLogEntries([])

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

        setLogEntries(merged.entries)
        setHasOlder(page.hasOlder)
        setLogTruncated(Boolean(page.truncated))
        setLogLoading(false)

        if (hasGap) void catchUpLogs(page.endOffset)
      } catch {
        if (logRequestIdRef.current !== reqId) return
        logLoadingRef.current = false
        setLogLoading(false)
        setLogError('Unable to load logs for this attempt.')
      }
    })()
  }, [runId, activeStep?.stepId, activeAttempt?.id, stream, query, catchUpLogs])

  async function handleLoadOlder() {
    if (!activeStep || !activeAttempt || loadingOlder || !hasOlder) return
    const reqId = logRequestIdRef.current
    setLoadingOlder(true)
    setLogError('')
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
    } catch {
      if (logRequestIdRef.current !== reqId) return
      setLogError('Unable to load older log lines.')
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

  if (loading && !detail) {
    return <section className="em" aria-label={`Run ${runId}`}>
      <div className="em-header">
        <div className="em-header-top">
          <div className="em-header-title">
            <button type="button" className="link" onClick={onBack}>← Executions</button>
            <span className="run-id">{runId}</span>
            <h2>Loading execution…</h2>
          </div>
        </div>
      </div>
      <div className="em-detail"><p className="em-log-empty">Loading execution snapshot…</p></div>
    </section>
  }

  if (loadError && !detail) {
    return <section className="em" aria-label={`Run ${runId}`}>
      <div className="em-header">
        <div className="em-header-top">
          <div className="em-header-title">
            <button type="button" className="link" onClick={onBack}>← Executions</button>
            <span className="run-id">{runId}</span>
            <h2>Execution unavailable</h2>
          </div>
        </div>
      </div>
      <div className="em-detail">
        <div className="em-error" role="alert">{loadError}</div>
      </div>
    </section>
  }

  if (!detail) return null

  const progress = liveRunProgress(detail)
  const activeState = activeAttempt?.status ?? activeStep?.status ?? detail.status
  const currentArtifacts = stepArtifacts(detail, activeStep, activeAttempt)
  const skip = activeStep ? skipReason(activeStep) : null
  const finishedAt = detail.status === Status.Running ? undefined : detail.updatedAt

  return <section className="em" aria-label={`Run ${detail.runId}`}>
    <div className="em-header">
      <div className="em-header-top">
        <div className="em-header-title">
          <button type="button" className="link" onClick={onBack}>← Executions</button>
          <span className="run-id">{detail.runId}</span>
          <h2>{detail.workflowName}</h2>
          {detail.projectName && <small>{detail.projectName}</small>}
          {detail.parentRunId && (
            <button type="button" className="link" onClick={() => handleOpenRun(detail.parentRunId!)}>
              Parent run #{detail.parentRunId.slice(0, 8)}
            </button>
          )}
        </div>
        <span className={'state ' + statusClass(detail.status)}>{statusLabel(detail.status)}</span>
      </div>
      <div className="em-progress">
        <span>{progress.completed} of {progress.total} steps completed</span>
        <progress value={progress.completed} max={Math.max(1, progress.total)} aria-label="Step progress" />
        <small>
          {detail.status === Status.Completed
            ? 'All steps completed'
            : `Current step: ${progress.current ? stepName(progress.current) : '—'}`}
        </small>
        <small className="em-elapsed">
          <Icon name="clock" size={13} />
          {formatElapsed(detail.startedAt, finishedAt, nowMs)}
        </small>
      </div>
      <ExecutionControls
        detail={detail}
        selectedStep={activeStep}
        rerunTrigger={rerunTrigger}
        onRunChanged={handleRunChanged}
        onOpenRun={handleOpenRun}
      />
    </div>

    <DecisionPanel
      detail={detail}
      onRunChanged={handleRunChanged}
      onInspectEvidence={handleInspectEvidence}
      onRequestRerunWithFeedback={handleRequestRerunWithFeedback}
    />

    {waitingRecord && verdictStep && (
      <LimitPanel
        loop={waitingRecord.loop!}
        rounds={verdictStep.round!}
        verdict={verdictArtifacts.find(item => item.source === 'final_line')}
        onShowReport={showLastReport}
      />
    )}

    {progress.failedIndex >= 0 && progress.failedIndex !== activeStepIndex && (
      <div className="em-banner" role="status">
        <span>Run failed at step {numbered.indexOf(allSteps[progress.failedIndex]) + 1}: {stepName(allSteps[progress.failedIndex])}</span>
        <button type="button" className="link" onClick={() => selectStep(allSteps[progress.failedIndex])}>
          Inspect failure
        </button>
      </div>
    )}

    <div className="em-body">
      <div className="step-list em-steps" id="em-live-steps" style={{ flexBasis: width + '%' }}>
        <div className="list-heading">
          <h3>Steps</h3>
          <small>{progress.completed}/{progress.total}</small>
        </div>
        <ol ref={listRef} className="scroll" aria-label="Execution steps">
          {rows.map(row => {
            if (row.kind === 'heading') return <li key={row.key} className="em-round">{row.text}</li>
            if (row.kind === 'unneeded') return <li key={row.key} className="em-round">{row.text}</li>
            if (row.kind === 'result') {
              const result = loopResult(detail, row.step)
              return <li key={row.step.stepId} className="em-round">
                <strong>Loop {row.step.loop} result</strong>
                <span className={'state ' + result.state}>{result.text}</span>
              </li>
            }
            const item = row.step
            const i = steps.indexOf(item)
            return <li key={item.stepId}>
              <button type="button"
                aria-current={item.stepId === activeStep?.stepId ? 'step' : undefined}
                tabIndex={item.stepId === activeStep?.stepId ? 0 : -1}
                onClick={() => selectStep(item)}
                onKeyDown={event => {
                  const next = moveSelection(event, i, steps.length)
                  if (next === undefined) return
                  selectStep(steps[next])
                  listRef.current?.querySelectorAll('button')[next]?.focus()
                }}>
                <span className="number">{numbered.indexOf(item) + 1}</span>
                <span className={'step-icon ' + stepIcon(item)}><Icon name={stepIcon(item)} size={18} /></span>
                <span className="em-step-copy">
                  <strong>{stepName(item)}</strong>
                  <small>{item.agent || item.kind}{item.disabled ? ' · Disabled' : ''}</small>
                  <span className="em-step-meta">
                    <span className={'state ' + statusClass(item.status)}>{statusLabel(item.status)}</span>
                    <small>{stepMetaText(item, nowMs)}</small>
                  </span>
                </span>
              </button>
            </li>
          })}
        </ol>
        <select aria-label="Selected step" value={activeStep?.stepId ?? ''} onChange={e => {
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
        </select>
      </div>

      <Divider panel="em-live-steps" label="Resize execution steps" vertical value={width} min={24} max={46} onChange={setWidth} />

      {activeStep && <div className="em-detail">
        <div className="em-detail-head">
          <div className="step-heading">
            <span className={'step-icon ' + stepIcon(activeStep)}><Icon name={stepIcon(activeStep)} size={22} /></span>
            <div>
              <small>Step {activeNumber} of {numbered.length} · {activeStep.agent || activeStep.kind}</small>
              <h3>{stepName(activeStep)}</h3>
            </div>
            <span className={'state ' + statusClass(activeState)}>{statusLabel(activeState)}</span>
          </div>
          <dl className="em-meta" aria-label="Step details">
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
          </dl>
        </div>

        {(activeStep.attempts?.length ?? 0) > 0 && <div className="em-attempts" role="group" aria-label="Attempts">
          {(activeStep.attempts ?? []).map((item, i) => <button key={item.id} type="button"
            aria-pressed={item.id === activeAttempt?.id} onClick={() => selectAttempt(item.id)}>
            <strong>Attempt {item.number || i + 1}</strong>
            <span className={'state ' + statusClass(item.status)}>{statusLabel(item.status)}</span>
            <small>{formatElapsed(item.startedAt, item.finishedAt, nowMs)}</small>
          </button>)}
        </div>}

        {activeAttempt?.reason && <div className="em-error" role="alert">
          <strong>Attempt {activeAttempt.number || activeAttemptIndex + 1} {statusLabel(activeAttempt.status).toLowerCase()}</strong>
          <p>{activeAttempt.reason}</p>
        </div>}

        {activeAttempt?.uncertain && activeAttempt.status !== Status.Running && <div className="em-inline-note" role="status">
          Outcome uncertainty was flagged for this attempt. Review persisted state before repeating external actions.
        </div>}

        {skip && <div className="em-inline-note" role="status">
          <strong>Step skipped</strong>
          <span>{skip.explanation}</span>
        </div>}

        <div className="em-tabs" role="tablist" aria-label="Inspector views">
          <button type="button" role="tab" aria-selected={activeTab === 'logs'}
            onClick={() => updateSelection({ tab: 'logs' })}>
            Logs
          </button>
          <button type="button" role="tab" aria-selected={activeTab === 'inputs'}
            onClick={() => updateSelection({ tab: 'inputs' })}>
            Resolved inputs
          </button>
          <button type="button" role="tab" aria-selected={activeTab === 'artifacts'}
            onClick={() => updateSelection({ tab: 'artifacts' })}>
            Artifacts ({currentArtifacts.length})
          </button>
        </div>

        {activeTab === 'logs' && (activeAttempt
          ? <LiveLog
            key={`${runId}-${activeStep.stepId}-${activeAttempt.id}`}
            entries={logEntries}
            loading={logLoading}
            loadingOlder={loadingOlder}
            hasOlder={hasOlder}
            truncated={logTruncated}
            error={logError}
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
  </section>
}
