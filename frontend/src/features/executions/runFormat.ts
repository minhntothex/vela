import { Status, type HistoryFilter, type RunSummary } from '../../bindings/github.com/minhntothex/vela/internal/storage/models'

export const EXECUTIONS_UPDATED_EVENT = 'vela-executions-updated'

export interface DesktopNotification {
  id: string
  runId: string
  stepId?: string
  kind: string
  title: string
  body: string
  sequence: number
}

export const runStatusOptions: { value: Status; label: string }[] = [
  { value: Status.Running, label: 'Running' },
  { value: Status.AwaitingApproval, label: 'Awaiting approval' },
  { value: Status.Paused, label: 'Paused' },
  { value: Status.Completed, label: 'Completed' },
  { value: Status.Failed, label: 'Failed' },
  { value: Status.Cancelled, label: 'Cancelled' },
  { value: Status.Interrupted, label: 'Interrupted' },
  { value: Status.Pending, label: 'Pending' },
]

export function statusLabel(status: Status | string): string {
  switch (status) {
    case Status.Running: return 'Running'
    case Status.AwaitingApproval: return 'Awaiting approval'
    case Status.Paused: return 'Paused'
    case Status.Completed: return 'Completed'
    case Status.Failed: return 'Failed'
    case Status.Cancelled: return 'Cancelled'
    case Status.Interrupted: return 'Interrupted'
    case Status.Pending: return 'Pending'
    default: return status || 'Unknown'
  }
}

export function statusClass(status: Status | string): string {
  switch (status) {
    case Status.Running: return 'Running'
    case Status.AwaitingApproval: return 'Awaiting'
    case Status.Completed: return 'Completed'
    case Status.Failed: return 'Failed'
    case Status.Paused: return 'Paused'
    case Status.Cancelled: return 'Cancelled'
    case Status.Interrupted: return 'Interrupted'
    default: return 'Pending'
  }
}

export function formatWhen(iso: string): string {
  if (!iso) return ''
  const parsed = Date.parse(iso)
  if (Number.isNaN(parsed)) return iso
  const diffSec = Math.max(0, Math.floor((Date.now() - parsed) / 1000))
  if (diffSec < 60) return 'Just now'
  if (diffSec < 3600) return `${Math.floor(diffSec / 60)} min ago`
  if (diffSec < 86400) return `${Math.floor(diffSec / 3600)} hr ago`
  return new Date(parsed).toLocaleDateString()
}

// A usage limit's reset time in local form, and how far away it is: '' once it has come.
export function formatReset(ms: number, nowMs = Date.now()): { at: string; left: string } {
  const when = new Date(ms)
  const at = `${when.toLocaleDateString(undefined, { month: 'short', day: 'numeric' })} at ${when.toLocaleTimeString(undefined, { hour: 'numeric', minute: '2-digit' })}`
  const min = Math.ceil((ms - nowMs) / 60_000)
  const hours = Math.round(min / 60)
  const left = min <= 0 ? '' : min < 60 ? `in ${min} min` : hours < 48 ? `in ${hours} hr` : `in ${Math.round(hours / 24)} days`
  return { at, left }
}

export function formatDuration(
  startedAt: string,
  updatedAt: string,
  status?: Status | string,
  nowMs = Date.now(),
): string {
  const start = Date.parse(startedAt)
  if (Number.isNaN(start)) return ''
  const running = status === Status.Running
  const end = running ? nowMs : Date.parse(updatedAt)
  if (Number.isNaN(end) || (!running && end < start)) return ''
  const sec = Math.max(0, Math.floor((end - start) / 1000))
  if (sec < 60) return `${sec}s`
  const min = Math.floor(sec / 60)
  const rem = sec % 60
  return rem ? `${min}m ${rem}s` : `${min}m`
}

export function decisionLabel(run: RunSummary): string {
  if (run.pendingApprovalId) return 'Pending approval'
  if (run.pendingPermissionCount && run.pendingPermissionCount > 0) {
    return run.pendingPermissionCount === 1
      ? '1 pending permission'
      : `${run.pendingPermissionCount} pending permissions`
  }
  if (run.pendingQuestionCount && run.pendingQuestionCount > 0) {
    return run.pendingQuestionCount === 1
      ? '1 question'
      : `${run.pendingQuestionCount} questions`
  }
  return ''
}

export function blankFilter(overrides: Partial<HistoryFilter> = {}): HistoryFilter {
  return {
    projectId: '',
    workflowId: '',
    statuses: null,
    query: '',
    after: '',
    before: '',
    pendingDecisionOnly: false,
    limit: 25,
    cursor: '',
    ...overrides,
  }
}
