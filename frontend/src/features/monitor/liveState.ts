import type { LogEntry } from '../../bindings/github.com/minhntothex/vela/internal/artifacts/models'
import type { RunEvent } from '../../bindings/github.com/minhntothex/vela/internal/events/models'
import { ConditionOutcome, Status, type ArtifactSummary, type AttemptDetail, type RunDetail, type StepDetail } from '../../bindings/github.com/minhntothex/vela/internal/storage/models'

export interface LogChunk {
  runId: string
  stepId: string
  attemptId: string
  seq: number
  timestamp: string
  stream: string
  text: string
  offset: number
  endOffset: number
  truncated?: boolean
}

export interface ExecutionBatch {
  runId: string
  events?: RunEvent[] | null
  logs?: LogChunk[] | null
  gap?: boolean
  logsDropped?: number
  lastSequence?: number
}

export type InspectorTab = 'logs' | 'inputs' | 'artifacts'

export interface SavedSelection {
  stepId?: string
  attemptId?: string
  stream?: string
  query?: string
  tab?: InspectorTab
  artifactKey?: string
}

const selectionPrefix = 'vela:monitor:selection:'

export function loadSavedSelection(runId: string): SavedSelection {
  try {
    const raw = window.sessionStorage.getItem(selectionPrefix + runId)
    if (!raw) return {}
    const parsed = JSON.parse(raw) as SavedSelection
    return parsed && typeof parsed === 'object' ? parsed : {}
  } catch {
    // Silent: the selection is only a convenience, and the run opens on its default step.
    return {}
  }
}

export function saveSelection(runId: string, selection: SavedSelection) {
  try {
    window.sessionStorage.setItem(selectionPrefix + runId, JSON.stringify(selection))
  } catch {
    // Silent: without storage (quota, restricted mode) only the remembered selection is lost.
  }
}

export function unwrapBatch(payload: unknown): ExecutionBatch | null {
  const candidate = Array.isArray(payload) ? payload[0] : payload
  if (!candidate || typeof candidate !== 'object') return null
  const maybe = candidate as Partial<ExecutionBatch>
  if (typeof maybe.runId !== 'string' || !maybe.runId) return null
  return maybe as ExecutionBatch
}

export function statusLabel(status: string): string {
  switch (status) {
    case Status.Pending: return 'Pending'
    case Status.Running: return 'Running'
    case Status.AwaitingApproval: return 'Awaiting approval'
    case Status.Paused: return 'Paused'
    case Status.Completed: return 'Completed'
    case Status.Skipped: return 'Skipped'
    case Status.Failed: return 'Failed'
    case Status.Cancelled: return 'Cancelled'
    case Status.Interrupted: return 'Interrupted'
    case Status.PauseRequested: return 'Pause requested'
    case Status.CancelRequested: return 'Cancel requested'
    default: return status || 'Pending'
  }
}

export function statusClass(status: string): string {
  switch (status) {
    case Status.Completed:
      return 'Completed'
    case Status.Skipped:
      return 'Skipped'
    case Status.Running:
      return 'Running'
    case Status.Failed:
    case Status.CancelRequested:
      return 'Failed'
    case Status.Cancelled:
      return 'Cancelled'
    case Status.Interrupted:
      return 'Interrupted'
    case Status.AwaitingApproval:
    case Status.PauseRequested:
      return 'Awaiting'
    case Status.Paused:
      return 'Paused'
    default:
      return 'Pending'
  }
}

// Why a step was skipped, from the verified condition record. Only references
// and tests are named; compared values are never shown.
export function skipReason(step: StepDetail): { label: string; explanation: string } | null {
  const decision = step.conditionDecision
  if (step.status === Status.Skipped && step.skipReason === 'loop_passed') {
    return { label: 'Round not needed', explanation: 'A round passed, so this step was not needed.' }
  }
  if (step.status !== Status.Skipped || !decision) return null
  switch (decision.outcome) {
    case ConditionOutcome.ConditionOwnFalse: {
      const failed = decision.results?.find(result => !result.match)
      const check = failed ? ` Failed check: ${failed.ref} (test: ${failed.test}).` : ''
      const exposed = step.kind === 'approval' ? ` Its target step ${step.target} could run without this approval.` : ''
      return { label: 'Condition not met', explanation: `Its condition was not met.${check}${exposed}` }
    }
    case ConditionOutcome.ConditionTargetFalse:
      return { label: 'Target will not run', explanation: `Its target step ${step.target} will not run.` }
    case ConditionOutcome.ConditionRun:
      // A step of a later round can have a record without a condition of the user's own.
      return { label: 'Skipped manually', explanation: decision.results?.length
        ? 'Its condition was met, and the step was then skipped manually.'
        : 'The step was skipped manually.' }
    default:
      return null
  }
}

export function duration(seconds: number) {
  return seconds < 60 ? seconds + 's' : Math.floor(seconds / 60) + 'm ' + String(seconds % 60).padStart(2, '0') + 's'
}

export function formatElapsed(startedAt?: string, finishedAt?: string, nowMs = Date.now()): string {
  if (!startedAt) return '—'
  const start = Date.parse(startedAt)
  if (Number.isNaN(start)) return '—'
  const end = finishedAt ? Date.parse(finishedAt) : nowMs
  if (Number.isNaN(end)) return '—'
  return duration(Math.max(0, Math.floor((end - start) / 1000)))
}

export function formatTimestamp(timestamp: string): string {
  if (!timestamp) return ''
  const parsed = new Date(timestamp)
  if (!Number.isNaN(parsed.getTime())) {
    const pad2 = (n: number) => String(n).padStart(2, '0')
    const pad3 = (n: number) => String(n).padStart(3, '0')
    return `${pad2(parsed.getHours())}:${pad2(parsed.getMinutes())}:${pad2(parsed.getSeconds())}.${pad3(parsed.getMilliseconds())}`
  }
  return timestamp.slice(0, 12)
}

export function formatBytes(bytes: number): string {
  if (bytes < 1024) return `${bytes} B`
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KiB`
  return `${(bytes / (1024 * 1024)).toFixed(1)} MiB`
}

export function defaultStepId(steps: StepDetail[]): string | undefined {
  const running = steps.find(s => s.status === Status.Running)
  if (running) return running.stepId
  const failed = steps.find(s => s.status === Status.Failed || s.status === Status.Interrupted || s.status === Status.Cancelled)
  if (failed) return failed.stepId
  const waiting = steps.find(s => s.status === Status.AwaitingApproval)
  if (waiting) return waiting.stepId
  const withAttempts = [...steps].reverse().find(s => (s.attempts?.length ?? 0) > 0)
  return withAttempts?.stepId ?? steps[0]?.stepId
}

export function resolveSelection(
  steps: StepDetail[],
  savedStepId?: string,
  savedAttemptId?: string,
): { step?: StepDetail; attempt?: AttemptDetail } {
  if (!steps.length) return {}
  const step = (savedStepId ? steps.find(s => s.stepId === savedStepId) : undefined)
    ?? steps.find(s => s.stepId === defaultStepId(steps))
    ?? steps[0]
  const attempts = step.attempts ?? []
  if (!attempts.length) return { step }
  const attempt = (savedAttemptId ? attempts.find(a => a.id === savedAttemptId) : undefined)
    ?? attempts[attempts.length - 1]
  return { step, attempt }
}

export function liveRunProgress(detail: RunDetail) {
  const steps = detail.steps ?? []
  // A limit record is the result of a loop, not a step of the workflow.
  const counted = steps.filter(s => !s.limit)
  const count = (status: Status) => counted.filter(s => s.status === status).length
  const completed = count(Status.Completed)
  const total = counted.length
  const others = [
    { word: 'skipped', steps: count(Status.Skipped) },
    { word: 'failed', steps: count(Status.Failed) },
    { word: 'interrupted', steps: count(Status.Interrupted) },
    { word: 'cancelled', steps: count(Status.Cancelled) },
  ].filter(other => other.steps)
  // A settled step has ended, whatever the outcome.
  const settled = others.reduce((sum, other) => sum + other.steps, completed)
  const text = [`${completed} of ${total} steps completed`, ...others.map(other => `${other.steps} ${other.word}`)].join(' · ')
  // Cancelling a run at its loop limit marks the record, which is not a failed step.
  const failedIndex = steps.findIndex(s => !s.limit &&
    (s.status === Status.Failed || s.status === Status.Interrupted || s.status === Status.Cancelled))
  const running = steps.find(s => s.status === Status.Running)
  const waiting = steps.find(s => s.status === Status.AwaitingApproval)
  const failed = failedIndex >= 0 ? steps[failedIndex] : undefined
  const next = steps[detail.nextStep]
  const stopped = next?.loop ? next : undefined
  const current = running ?? failed ?? waiting ?? stopped ?? counted[counted.length - 1]
  return { counted, completed, settled, total, text, failedIndex, current, status: detail.status }
}

export function stepArtifacts(detail: RunDetail, step?: StepDetail, attempt?: AttemptDetail): ArtifactSummary[] {
  if (!step) return []
  const seen = new Set<string>()
  const out: ArtifactSummary[] = []
  const add = (items?: ArtifactSummary[] | null) => {
    for (const art of items ?? []) {
      const key = artifactKey(art)
      if (seen.has(key)) continue
      seen.add(key)
      out.push(art)
    }
  }
  add(attempt?.artifacts)
  add(step.artifacts)
  if (step.kind === 'approval') {
    for (const app of detail.approvals ?? []) {
      if (app.stepId === step.stepId) add(app.evidence)
    }
  }
  return out
}

export function artifactKey(art: Pick<ArtifactSummary, 'runId' | 'stepId' | 'attemptId' | 'name'>): string {
  return `${art.runId}:${art.stepId}:${art.attemptId}:${art.name}`
}

export function applyRunEvents(detail: RunDetail, incoming: RunEvent[]): {
  detail: RunDetail
  applied: RunEvent[]
  needsGapReplay: boolean
  shouldRefreshSnapshot: boolean
} {
  const relevant = incoming
    .filter(ev => ev.runId === detail.runId && ev.sequence > detail.lastSequence)
    .sort((a, b) => a.sequence - b.sequence)

  if (!relevant.length) {
    return { detail, applied: [], needsGapReplay: false, shouldRefreshSnapshot: false }
  }

  let nextDetail: RunDetail = {
    ...detail,
    steps: (detail.steps ?? []).map(step => ({
      ...step,
      attempts: (step.attempts ?? []).map(att => ({ ...att })),
    })),
  }
  const applied: RunEvent[] = []
  let needsGapReplay = false
  let shouldRefreshSnapshot = false

  for (const ev of relevant) {
    if (ev.sequence <= nextDetail.lastSequence) continue
    if (ev.sequence > nextDetail.lastSequence + 1) {
      needsGapReplay = true
      break
    }
    nextDetail.lastSequence = ev.sequence
    if (ev.recordedAt) nextDetail.updatedAt = ev.recordedAt
    applied.push(ev)

    if (!ev.stepId) {
      if (ev.status !== Status.PauseRequested && ev.status !== Status.CancelRequested) {
        nextDetail.status = ev.status as Status
      }
      if (ev.terminal || ev.status === Status.AwaitingApproval || ev.status === Status.Paused) {
        shouldRefreshSnapshot = true
      }
      continue
    }

    const step = nextDetail.steps?.find(s => s.stepId === ev.stepId)
    if (!step) {
      shouldRefreshSnapshot = true
      continue
    }

    if (!ev.attemptId) {
      step.status = ev.status as Status
      if (ev.status !== Status.Running && ev.status !== Status.Pending) {
        shouldRefreshSnapshot = true
      }
      continue
    }

    const attempts = step.attempts ?? []
    const existing = attempts.find(a => a.id === ev.attemptId)
    if (existing) {
      existing.status = ev.status as Status
      if (ev.reason) existing.reason = ev.reason
      if (ev.status !== Status.Running && ev.recordedAt) existing.finishedAt = ev.recordedAt
    } else {
      attempts.push({
        id: ev.attemptId,
        number: attempts.length + 1,
        status: ev.status as Status,
        reason: ev.reason,
        startedAt: ev.recordedAt,
        finishedAt: ev.status !== Status.Running ? ev.recordedAt : undefined,
        artifacts: [],
      })
      step.attempts = attempts
      shouldRefreshSnapshot = true
    }

    if (ev.status === Status.Running) {
      step.status = Status.Running
    } else {
      step.status = ev.status as Status
      shouldRefreshSnapshot = true
    }
  }

  return { detail: nextDetail, applied, needsGapReplay, shouldRefreshSnapshot }
}

export function mergeLogEntries(existing: LogEntry[], incoming: LogEntry[]): {
  entries: LogEntry[]
  added: number
  prepended: number
} {
  if (!incoming.length) return { entries: existing, added: 0, prepended: 0 }
  if (!existing.length) {
    const byOffset = new Map<number, LogEntry>()
    for (const item of incoming) byOffset.set(item.offset, item)
    const sorted = Array.from(byOffset.values()).sort((a, b) => a.offset - b.offset)
    return { entries: sorted, added: sorted.length, prepended: 0 }
  }

  const firstExistingOffset = existing[0].offset
  const lastExistingOffset = existing[existing.length - 1].offset

  // Fast path: incoming entries are strictly after existing tail and already ascending.
  let strictlyAppended = true
  let prev = lastExistingOffset
  for (const item of incoming) {
    if (item.offset <= prev) {
      strictlyAppended = false
      break
    }
    prev = item.offset
  }
  if (strictlyAppended) {
    return { entries: existing.concat(incoming), added: incoming.length, prepended: 0 }
  }

  const byOffset = new Map<number, LogEntry>()
  for (const item of existing) byOffset.set(item.offset, item)
  let added = 0
  let prepended = 0
  for (const item of incoming) {
    if (!byOffset.has(item.offset)) {
      byOffset.set(item.offset, item)
      added++
      if (item.offset < firstExistingOffset) prepended++
    }
  }
  if (added === 0) return { entries: existing, added: 0, prepended: 0 }
  const sorted = Array.from(byOffset.values()).sort((a, b) => a.offset - b.offset)
  return { entries: sorted, added, prepended }
}

export function logChunkToEntry(chunk: LogChunk): LogEntry {
  return {
    seq: chunk.seq,
    timestamp: chunk.timestamp,
    stream: chunk.stream,
    text: chunk.text,
    offset: chunk.offset,
    endOffset: chunk.endOffset,
    truncated: chunk.truncated,
  }
}

export function matchesLogFilter(entry: Pick<LogEntry, 'stream' | 'text'>, stream: string, query: string): boolean {
  if (stream && entry.stream !== stream) return false
  const trimmed = query.trim().toLowerCase()
  if (trimmed && !entry.text.toLowerCase().includes(trimmed)) return false
  return true
}
