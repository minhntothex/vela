import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import type { ArtifactPreview, FileSaveResult, ReplayPage, ResolvedStepInputs } from '../../bindings/github.com/minhntothex/vela/internal/app/models'
import type { LogEntry, LogPage } from '../../bindings/github.com/minhntothex/vela/internal/artifacts/models'
import { Status, type HistoryPage, type RunDetail } from '../../bindings/github.com/minhntothex/vela/internal/storage/models'
import { Vela } from '../../Vela'
import { formatTimestamp, statusClass, type ExecutionBatch } from './liveState'
import { LiveMonitor } from './LiveMonitor'

type BatchHandler = (ev: { name: string; data: unknown }) => void

const listeners = new Map<string, Set<BatchHandler>>()

vi.mock('../../bindings/github.com/minhntothex/vela/internal/app/runs', () => ({
  PermissionInteractions: async () => [],
}))

vi.mock('@wailsio/runtime', () => ({
  Events: {
    On: vi.fn((name: string, cb: BatchHandler) => {
      const set = listeners.get(name) ?? new Set<BatchHandler>()
      set.add(cb)
      listeners.set(name, set)
      return () => {
        set.delete(cb)
      }
    }),
  },
}))

const api = vi.hoisted(() => ({
  ListRuns: vi.fn(),
  GetRunSnapshot: vi.fn(),
  ReplayRunEvents: vi.fn(),
  ReadAttemptLogs: vi.fn(),
  SaveAttemptLogs: vi.fn(),
  SaveArtifact: vi.fn(),
  PreviewArtifact: vi.fn(),
  GetResolvedStepInputs: vi.fn(),
}))

vi.mock('../../bindings/github.com/minhntothex/vela/internal/app/executions', () => api)
vi.mock('../../bindings/github.com/minhntothex/vela/internal/app/management', () => ({
  ListWorkflows: async () => [],
  ListProjects: async () => [],
  ListProfiles: async () => [],
  Settings: async () => ({ theme: 'system', defaultWorkspace: '', retentionDays: 0, notifications: false }),
}))
vi.mock('../../bindings/github.com/minhntothex/vela/internal/app/local', () => ({
  SetTheme: async () => {},
  StorageUsage: async () => ({ databaseBytes: 0, artifactBytes: 0, artifactCount: 0 }),
}))

function emitBatch(batch: ExecutionBatch) {
  const handlers = listeners.get('vela:execution:batch')
  if (!handlers) return
  for (const cb of Array.from(handlers)) {
    cb({ name: 'vela:execution:batch', data: batch })
  }
}

function makeRunDetail(overrides: Partial<RunDetail> = {}): RunDetail {
  return {
    runId: 'run-live',
    projectId: 'proj-1',
    projectName: 'atlas-api',
    workflowId: 'wf-1',
    workflowVersionId: 'ver-1',
    workflowName: 'Feature delivery',
    status: Status.Running,
    nextStep: 1,
    lastSequence: 4,
    startedAt: '2026-01-01T10:00:00Z',
    updatedAt: '2026-01-01T10:01:00Z',
    inputs: { task: 'add pagination [REDACTED]' },
    steps: [
      {
        stepId: 'plan',
        position: 0,
        kind: 'agent',
        disabled: false,
        status: Status.Completed,
        agent: 'claude',
        profile: 'Read only',
        attempts: [{
          id: 'att-plan-1',
          number: 1,
          status: Status.Completed,
          startedAt: '2026-01-01T10:00:00Z',
          finishedAt: '2026-01-01T10:00:25Z',
          artifacts: [{
            runId: 'run-live',
            stepId: 'plan',
            attemptId: 'att-plan-1',
            name: 'plan',
            source: 'final_response',
            filename: 'plan.md',
            size: 120,
            sha256: 'abcdef1234567890abcdef1234567890abcdef1234567890abcdef1234567890',
          }],
        }],
      },
      {
        stepId: 'implement',
        position: 1,
        kind: 'agent',
        disabled: false,
        status: Status.Running,
        agent: 'codex',
        profile: 'Local dev',
        attempts: [
          {
            id: 'att-impl-1',
            number: 1,
            status: Status.Failed,
            reason: 'Initial attempt timed out.',
            startedAt: '2026-01-01T10:00:26Z',
            finishedAt: '2026-01-01T10:00:40Z',
            artifacts: [],
          },
          {
            id: 'att-impl-2',
            number: 2,
            status: Status.Running,
            startedAt: '2026-01-01T10:00:41Z',
            artifacts: [],
          },
        ],
      },
      {
        stepId: 'test',
        position: 2,
        kind: 'command',
        disabled: false,
        status: Status.Pending,
        attempts: [],
      },
    ],
    approvals: [],
    pendingPermissions: [],
    ...overrides,
  }
}

function logEntry(seq: number, offset: number, text: string, stream = 'stdout'): LogEntry {
  return {
    seq,
    timestamp: `2026-01-01T10:00:${String(seq).padStart(2, '0')}.000Z`,
    stream,
    text,
    offset,
    endOffset: offset + 100,
  }
}

beforeEach(() => {
  listeners.clear()
  window.sessionStorage.clear()
  window.history.replaceState(null, '', '/')
  vi.clearAllMocks()
  api.ListRuns.mockResolvedValue({ items: [], nextCursor: '', hasMore: false } satisfies HistoryPage)
  api.ReplayRunEvents.mockResolvedValue({
    runId: 'run-live',
    events: [],
    lastSequence: 4,
    hasMore: false,
  } satisfies ReplayPage)
})

afterEach(() => {
  cleanup()
  window.history.replaceState(null, '', '/')
})

test('reloads during execution without duplicate log rows or lost selection', async () => {
  const initialDetail = makeRunDetail()
  api.GetRunSnapshot.mockResolvedValue(initialDetail)
  api.ReadAttemptLogs.mockResolvedValue({
    entries: [
      logEntry(1, 0, 'starting codex'),
      logEntry(2, 100, 'editing handler.go'),
    ],
    startOffset: 0,
    endOffset: 200,
    nextCursor: 0,
    totalBytes: 200,
    hasOlder: false,
    hasMore: false,
  } satisfies LogPage)

  const onBack = vi.fn()
  const firstMount = render(<LiveMonitor runId="run-live" onBack={onBack} />)

  await screen.findByText('editing handler.go')

  // Explicitly select implement -> Attempt 2 so selection is persisted for reload.
  const attemptsGroup = within(screen.getByRole('group', { name: 'Attempts' }))
  fireEvent.click(attemptsGroup.getAllByRole('button')[1])
  expect(attemptsGroup.getAllByRole('button')[1].getAttribute('aria-pressed')).toBe('true')

  // Simulate reload during active execution.
  firstMount.unmount()

  let resolveSnap!: (value: RunDetail) => void
  let resolveLogs!: (value: LogPage) => void
  api.GetRunSnapshot.mockImplementationOnce(() => new Promise<RunDetail>(r => { resolveSnap = r }))
  api.ReadAttemptLogs.mockImplementationOnce(() => new Promise<LogPage>(r => { resolveLogs = r }))
  api.ReplayRunEvents.mockResolvedValueOnce({
    runId: 'run-live',
    events: [{
      runId: 'run-live',
      sequence: 5,
      stepId: 'implement',
      attemptId: 'att-impl-2',
      status: Status.Running,
      recordedAt: '2026-01-01T10:01:05Z',
    }],
    lastSequence: 5,
    hasMore: false,
  } satisfies ReplayPage)

  render(<LiveMonitor runId="run-live" onBack={onBack} />)

  // Live batch arrives BEFORE snapshot and initial log read finish, overlapping with disk & replay.
  act(() => {
    emitBatch({
      runId: 'run-live',
      events: [
        {
          runId: 'run-live',
          sequence: 4,
          stepId: 'implement',
          attemptId: 'att-impl-2',
          status: Status.Running,
          recordedAt: '2026-01-01T10:01:00Z',
        },
        {
          runId: 'run-live',
          sequence: 5,
          stepId: 'implement',
          attemptId: 'att-impl-2',
          status: Status.Running,
          recordedAt: '2026-01-01T10:01:05Z',
        },
      ],
      logs: [
        {
          runId: 'run-live',
          stepId: 'implement',
          attemptId: 'att-impl-2',
          seq: 2,
          timestamp: '2026-01-01T10:00:02.000Z',
          stream: 'stdout',
          text: 'editing handler.go',
          offset: 100,
          endOffset: 200,
        },
        {
          runId: 'run-live',
          stepId: 'implement',
          attemptId: 'att-impl-2',
          seq: 3,
          timestamp: '2026-01-01T10:00:03.000Z',
          stream: 'stdout',
          text: 'tests updated',
          offset: 200,
          endOffset: 300,
        },
      ],
      lastSequence: 5,
    })
  })

  await act(async () => {
    resolveSnap(initialDetail)
  })

  // Also emit one more overlapping live chunk while ReadAttemptLogs is still pending.
  act(() => {
    emitBatch({
      runId: 'run-live',
      logs: [
        {
          runId: 'run-live',
          stepId: 'implement',
          attemptId: 'att-impl-2',
          seq: 3,
          timestamp: '2026-01-01T10:00:03.000Z',
          stream: 'stdout',
          text: 'tests updated',
          offset: 200,
          endOffset: 300,
        },
        {
          runId: 'run-live',
          stepId: 'implement',
          attemptId: 'att-impl-2',
          seq: 4,
          timestamp: '2026-01-01T10:00:04.000Z',
          stream: 'stderr',
          text: 'warning: minor lint',
          offset: 300,
          endOffset: 400,
        },
      ],
    })
  })

  await act(async () => {
    resolveLogs({
      entries: [
        logEntry(1, 0, 'starting codex'),
        logEntry(2, 100, 'editing handler.go'),
      ],
      startOffset: 0,
      endOffset: 200,
      nextCursor: 0,
      totalBytes: 200,
      hasOlder: false,
      hasMore: false,
    })
  })

  await screen.findByText('warning: minor lint')

  // Verify selection survived reload.
  const stepList = within(screen.getByRole('list', { name: 'Execution steps' }))
  expect(stepList.getByRole('button', { current: 'step' }).textContent).toContain('implement')
  const reloadedAttempts = within(screen.getByRole('group', { name: 'Attempts' })).getAllByRole('button')
  expect(reloadedAttempts[1].getAttribute('aria-pressed')).toBe('true')

  // Verify exact chronological order with ZERO duplicates.
  const rows = within(screen.getByRole('list', { name: 'Log lines' })).getAllByRole('listitem')
  expect(rows).toHaveLength(4)
  expect(rows.map(r => r.textContent)).toEqual([
    expect.stringContaining('starting codex'),
    expect.stringContaining('editing handler.go'),
    expect.stringContaining('tests updated'),
    expect.stringContaining('warning: minor lint'),
  ])
})

test('preserves selected failed attempt across live step completion and gap recovery', async () => {
  const initialDetail = makeRunDetail()
  const updatedDetail = makeRunDetail({
    lastSequence: 7,
    steps: [
      initialDetail.steps![0],
      {
        ...initialDetail.steps![1],
        status: Status.Completed,
        attempts: [
          initialDetail.steps![1].attempts![0],
          {
            ...initialDetail.steps![1].attempts![1],
            status: Status.Completed,
            finishedAt: '2026-01-01T10:01:20Z',
          },
        ],
      },
      {
        ...initialDetail.steps![2],
        status: Status.Running,
        attempts: [{
          id: 'att-test-1',
          number: 1,
          status: Status.Running,
          startedAt: '2026-01-01T10:01:21Z',
          artifacts: [],
        }],
      },
    ],
  })

  api.GetRunSnapshot
    .mockResolvedValueOnce(initialDetail)
    .mockResolvedValue(updatedDetail)
  api.ReadAttemptLogs.mockResolvedValue({
    entries: [logEntry(1, 0, 'timeout reached', 'stderr')],
    startOffset: 0,
    endOffset: 100,
    nextCursor: 0,
    totalBytes: 100,
    hasOlder: false,
    hasMore: false,
  } satisfies LogPage)

  render(<LiveMonitor runId="run-live" onBack={vi.fn()} />)
  await screen.findByRole('heading', { level: 3, name: 'implement' })

  // Pin Attempt 1 (failed) before live events arrive.
  const attemptButtons = within(screen.getByRole('group', { name: 'Attempts' })).getAllByRole('button')
  fireEvent.click(attemptButtons[0])
  expect(screen.getByRole('alert').textContent).toContain('Initial attempt timed out.')

  // Simulate a gap batch where sequences 5..7 happened while consumer lagged.
  api.ReplayRunEvents.mockResolvedValueOnce({
    runId: 'run-live',
    events: [
      { runId: 'run-live', sequence: 5, stepId: 'implement', attemptId: 'att-impl-2', status: Status.Completed, recordedAt: '2026-01-01T10:01:20Z' },
      { runId: 'run-live', sequence: 6, stepId: 'test', status: Status.Running, recordedAt: '2026-01-01T10:01:21Z' },
      { runId: 'run-live', sequence: 7, stepId: 'test', attemptId: 'att-test-1', status: Status.Running, recordedAt: '2026-01-01T10:01:21Z' },
    ],
    lastSequence: 7,
    hasMore: false,
  } satisfies ReplayPage)

  await act(async () => {
    emitBatch({
      runId: 'run-live',
      gap: true,
      lastSequence: 7,
      events: [{ runId: 'run-live', sequence: 7, stepId: 'test', attemptId: 'att-test-1', status: Status.Running, recordedAt: '2026-01-01T10:01:21Z' }],
    })
  })

  await screen.findByText('2 of 3 steps completed')
  screen.getByText('Current step: test')

  // Selected step (implement) and attempt (Attempt 1) are preserved.
  const stepList = within(screen.getByRole('list', { name: 'Execution steps' }))
  expect(stepList.getByRole('button', { current: 'step' }).textContent).toContain('implement')
  expect(within(screen.getByRole('group', { name: 'Attempts' })).getAllByRole('button')[0].getAttribute('aria-pressed')).toBe('true')
  expect(screen.getByRole('alert').textContent).toContain('Initial attempt timed out.')
})

test('supports log search, stream filter, loading older pages without duplicates, and log export', async () => {
  api.GetRunSnapshot.mockResolvedValue(makeRunDetail())
  api.ReadAttemptLogs
    .mockResolvedValueOnce({
      entries: [
        logEntry(3, 200, 'line three'),
        logEntry(4, 300, 'line four'),
      ],
      startOffset: 200,
      endOffset: 400,
      nextCursor: 200,
      totalBytes: 400,
      hasOlder: true,
      hasMore: false,
    } satisfies LogPage)
    .mockResolvedValueOnce({
      entries: [
        logEntry(1, 0, 'line one'),
        logEntry(2, 100, 'line two'),
        logEntry(3, 200, 'line three'), // Intentional overlap to prove deduplication.
      ],
      startOffset: 0,
      endOffset: 300,
      nextCursor: 0,
      totalBytes: 400,
      hasOlder: false,
      hasMore: true,
    } satisfies LogPage)
    .mockResolvedValueOnce({
      entries: [logEntry(4, 300, 'error timeout', 'stderr')],
      startOffset: 300,
      endOffset: 400,
      nextCursor: 300,
      totalBytes: 400,
      hasOlder: false,
      hasMore: false,
    } satisfies LogPage)
    .mockResolvedValueOnce({
      entries: [logEntry(4, 300, 'error timeout', 'stderr')],
      startOffset: 300,
      endOffset: 400,
      nextCursor: 300,
      totalBytes: 400,
      hasOlder: false,
      hasMore: false,
    } satisfies LogPage)

  api.SaveAttemptLogs
    .mockResolvedValueOnce({
      saved: true,
      path: '/Users/demo/run-live-implement-att-impl-2.log',
      filename: 'run-live-implement-att-impl-2.log',
      lineCount: 1,
      bytes: 59,
    } satisfies FileSaveResult)
    .mockResolvedValueOnce({
      saved: false,
      cancelled: true,
      filename: 'run-live-implement-att-impl-2.log',
      lineCount: 1,
      bytes: 59,
    } satisfies FileSaveResult)
    .mockRejectedValueOnce(new Error('could not write exported file'))

  render(<LiveMonitor runId="run-live" onBack={vi.fn()} />)
  await screen.findByText('line four')

  // Load older page and confirm overlap line 3 is not duplicated.
  const older = screen.getByRole('button', { name: 'Load older' })
  older.focus()
  fireEvent.click(older)
  await screen.findByText('line one')
  // The last older page takes the button with it.
  expect(document.activeElement).toBe(screen.getByRole('region', { name: 'Attempt logs' }))
  const rows = within(screen.getByRole('list', { name: 'Log lines' })).getAllByRole('listitem')
  expect(rows).toHaveLength(4)

  // Filter by stream and search query.
  fireEvent.change(screen.getByLabelText('Filter stream'), { target: { value: 'stderr' } })
  fireEvent.change(screen.getByLabelText('Search logs'), { target: { value: 'timeout' } })

  await waitFor(() => {
    expect(api.ReadAttemptLogs).toHaveBeenLastCalledWith(expect.objectContaining({
      runId: 'run-live',
      stepId: 'implement',
      attemptId: 'att-impl-2',
      stream: 'stderr',
      query: 'timeout',
      backward: true,
      cursor: -1,
    }))
  })

  // Export logs via native save dialog: saved, cancelled, and write-error states.
  fireEvent.click(screen.getByRole('button', { name: 'Export' }))
  await screen.findByText(/Saved run-live-implement-att-impl-2\.log \(1 lines/)
  expect(api.SaveAttemptLogs).toHaveBeenCalledWith(expect.objectContaining({
    runId: 'run-live',
    stepId: 'implement',
    attemptId: 'att-impl-2',
    stream: 'stderr',
    query: 'timeout',
    format: 'text',
  }))

  fireEvent.click(screen.getByRole('button', { name: 'Export' }))
  await screen.findByText('Log export cancelled.')

  fireEvent.click(screen.getByRole('button', { name: 'Export' }))
  expect((await screen.findByRole('alert')).textContent)
    .toContain('Unable to save exported logs. The file could not be written. Choose another folder or file name.')
})

test('renders resolved inputs and safe artifact previews without executing HTML', async () => {
  const detail = makeRunDetail({
    steps: [
      {
        ...makeRunDetail().steps![0],
        attempts: [{
          ...makeRunDetail().steps![0].attempts![0],
          artifacts: [
            {
              runId: 'run-live',
              stepId: 'plan',
              attemptId: 'att-plan-1',
              name: 'plan',
              source: 'final_response',
              filename: 'plan.md',
              size: 120,
              sha256: '1111111111111111111111111111111111111111111111111111111111111111',
            },
            {
              runId: 'run-live',
              stepId: 'plan',
              attemptId: 'att-plan-1',
              name: 'config',
              source: 'file',
              filename: 'meta.json',
              size: 40,
              sha256: '2222222222222222222222222222222222222222222222222222222222222222',
            },
            {
              runId: 'run-live',
              stepId: 'plan',
              attemptId: 'att-plan-1',
              name: 'blob',
              source: 'file',
              filename: 'image.png',
              size: 512,
              sha256: '3333333333333333333333333333333333333333333333333333333333333333',
            },
          ],
        }],
      },
      ...makeRunDetail().steps!.slice(1),
    ],
  })

  api.GetRunSnapshot.mockResolvedValue(detail)
  api.ReadAttemptLogs.mockResolvedValue({
    entries: [],
    startOffset: 0,
    endOffset: 0,
    nextCursor: 0,
    totalBytes: 0,
    hasOlder: false,
    hasMore: false,
  } satisfies LogPage)
  api.GetResolvedStepInputs.mockResolvedValue({
    runId: 'run-live',
    stepId: 'plan',
    kind: 'agent',
    inputs: { task: 'add pagination [REDACTED]' },
    prompt: 'Write plan for add pagination [REDACTED]',
    pending: ['upstream.out'],
  } satisfies ResolvedStepInputs)
  api.PreviewArtifact.mockImplementation(async (req: { name: string }): Promise<ArtifactPreview> => {
    if (req.name === 'plan') {
      return {
        runId: 'run-live',
        stepId: 'plan',
        attemptId: 'att-plan-1',
        name: 'plan',
        source: 'final_response',
        filename: 'plan.md',
        format: 'markdown',
        size: 120,
        sha256: '1111111111111111111111111111111111111111111111111111111111111111',
        content: '# Delivery Plan\n\n- Use `cursor` pagination\n\n<script>window.__xss=1</script><img src=x onerror=alert(1)>',
        path: '/safe/store/plan.md',
      }
    }
    if (req.name === 'config') {
      return {
        runId: 'run-live',
        stepId: 'plan',
        attemptId: 'att-plan-1',
        name: 'config',
        source: 'file',
        filename: 'meta.json',
        format: 'json',
        size: 40,
        sha256: '2222222222222222222222222222222222222222222222222222222222222222',
        content: '{"ok":true,"token":"[REDACTED]"}',
      }
    }
    return {
      runId: 'run-live',
      stepId: 'plan',
      attemptId: 'att-plan-1',
      name: 'blob',
      source: 'file',
      filename: 'image.png',
      format: 'binary',
      size: 512,
      sha256: '3333333333333333333333333333333333333333333333333333333333333333',
      content: '',
      binary: true,
      path: '/safe/store/image.png',
    }
  })

  render(<LiveMonitor runId="run-live" onBack={vi.fn()} />)
  await screen.findByRole('heading', { level: 2, name: 'Feature delivery' })

  // Select step 1 (plan).
  const stepButtons = within(screen.getByRole('list', { name: 'Execution steps' })).getAllByRole('button')
  fireEvent.click(stepButtons[0])

  // Check Resolved inputs tab.
  fireEvent.click(screen.getByRole('tab', { name: 'Resolved inputs' }))
  await screen.findByText('Write plan for add pagination [REDACTED]')
  screen.getByText('Pending upstream outputs: upstream.out')
  screen.getByText('add pagination [REDACTED]')

  // Check Artifacts tab: Markdown renders safely with zero live HTML script/img nodes.
  fireEvent.click(screen.getByRole('tab', { name: 'Artifacts (3)' }))
  await screen.findByText('Delivery Plan')
  const previewRegion = screen.getByRole('region', { name: 'Artifact preview' })
  expect(previewRegion.querySelector('script')).toBeNull()
  expect(previewRegion.querySelector('img')).toBeNull()
  expect(previewRegion.textContent).toContain('<script>window.__xss=1</script>')
  screen.getByRole('button', { name: 'Copy path' })

  // Export artifact via native save dialog: saved and cancelled paths.
  api.SaveArtifact
    .mockResolvedValueOnce({ saved: true, filename: 'plan.md', bytes: 120, path: '/Users/demo/plan.md' } satisfies FileSaveResult)
    .mockResolvedValueOnce({ saved: false, cancelled: true, filename: 'plan.md', bytes: 120 } satisfies FileSaveResult)
  fireEvent.click(within(previewRegion).getByRole('button', { name: 'Export' }))
  await screen.findByText(/Saved plan\.md/)
  fireEvent.click(within(previewRegion).getByRole('button', { name: 'Export' }))
  await screen.findByText('Artifact export cancelled.')

  // Switch to JSON artifact.
  const artifactButtons = within(screen.getByRole('list', { name: 'Attempt artifacts' })).getAllByRole('button')
  fireEvent.click(artifactButtons[1])
  await screen.findByText(/"token": "\[REDACTED\]"/)

  // Switch to binary artifact and verify refusal.
  fireEvent.click(artifactButtons[2])
  await screen.findByText(/Binary artifact preview is disabled for safety/)
  expect(screen.queryByRole('button', { name: 'Copy content' })).toBeNull()
})

test('catches up missing log lines from the prior endOffset when live chunks drop', async () => {
  api.GetRunSnapshot.mockResolvedValue(makeRunDetail())
  api.ReadAttemptLogs
    .mockResolvedValueOnce({
      entries: [
        logEntry(1, 0, 'first line'),
        logEntry(2, 100, 'second line'),
      ],
      startOffset: 0,
      endOffset: 200,
      nextCursor: 0,
      totalBytes: 200,
      hasOlder: false,
      hasMore: false,
    } satisfies LogPage)
    .mockResolvedValueOnce({
      entries: [
        logEntry(3, 200, 'missed line three'),
        logEntry(4, 300, 'missed line four'),
        logEntry(5, 400, 'jumped line five'),
      ],
      startOffset: 200,
      endOffset: 500,
      nextCursor: 500,
      totalBytes: 500,
      hasOlder: true,
      hasMore: false,
    } satisfies LogPage)

  render(<LiveMonitor runId="run-live" onBack={vi.fn()} />)
  await screen.findByText('second line')

  await act(async () => {
    emitBatch({
      runId: 'run-live',
      logsDropped: 2,
      logs: [{
        runId: 'run-live',
        stepId: 'implement',
        attemptId: 'att-impl-2',
        seq: 5,
        timestamp: '2026-01-01T10:00:05.000Z',
        stream: 'stdout',
        text: 'jumped line five',
        offset: 400,
        endOffset: 500,
      }],
    })
  })

  await screen.findByText('missed line three')
  expect(api.ReadAttemptLogs).toHaveBeenLastCalledWith(expect.objectContaining({
    runId: 'run-live',
    stepId: 'implement',
    attemptId: 'att-impl-2',
    cursor: 200,
    backward: false,
  }))

  const rows = within(screen.getByRole('list', { name: 'Log lines' })).getAllByRole('listitem')
  expect(rows).toHaveLength(5)
  expect(rows.map(r => r.textContent)).toEqual([
    expect.stringContaining('first line'),
    expect.stringContaining('second line'),
    expect.stringContaining('missed line three'),
    expect.stringContaining('missed line four'),
    expect.stringContaining('jumped line five'),
  ])
})

test('remounting Vela preserves the open run hash and selected attempt across reload', async () => {
  const detail = makeRunDetail()
  api.ListRuns.mockResolvedValue({
    items: [{
      runId: 'run-live',
      projectId: 'proj-1',
      projectName: 'atlas-api',
      workflowId: 'wf-1',
      workflowVersionId: 'ver-1',
      workflowName: 'Feature delivery',
      status: Status.Running,
      currentStepId: 'implement',
      completedSteps: 1,
      totalSteps: 3,
      lastSequence: 4,
      startedAt: '2026-01-01T10:00:00Z',
      updatedAt: '2026-01-01T10:01:00Z',
    }],
    nextCursor: '',
    hasMore: false,
  } satisfies HistoryPage)
  api.GetRunSnapshot.mockResolvedValue(detail)
  api.ReadAttemptLogs.mockResolvedValue({
    entries: [logEntry(1, 0, 'working on step')],
    startOffset: 0,
    endOffset: 100,
    nextCursor: 0,
    totalBytes: 100,
    hasOlder: false,
    hasMore: false,
  } satisfies LogPage)

  const info = Promise.resolve({ platform: 'darwin', architecture: 'arm64' })
  const first = render(<Vela info={info} />)
  await screen.findByText('Desktop connected · darwin/arm64')

  fireEvent.click(screen.getByRole('button', { name: 'Executions' }))
  const openBtn = await screen.findByRole('button', { name: /Feature delivery/ })
  fireEvent.click(openBtn)

  await screen.findByRole('region', { name: 'Run run-live' })
  expect(window.location.hash).toBe('#/executions/run-live')

  // Select Attempt 1 (failed) before simulating a WebView reload by remounting Vela.
  const attemptButtons = within(screen.getByRole('group', { name: 'Attempts' })).getAllByRole('button')
  fireEvent.click(attemptButtons[0])
  expect(attemptButtons[0].getAttribute('aria-pressed')).toBe('true')

  first.unmount()

  render(<Vela info={info} />)
  await screen.findByRole('region', { name: 'Run run-live' })
  await screen.findByRole('alert')
  expect(window.location.hash).toBe('#/executions/run-live')
  expect(within(screen.getByRole('group', { name: 'Attempts' })).getAllByRole('button')[0].getAttribute('aria-pressed')).toBe('true')

  // Going back leaves the run, so a later reload does not re-open it.
  fireEvent.click(screen.getByRole('button', { name: '← Executions' }))
  expect(window.location.hash).toBe('#/executions')
})

test('runs dirty refreshSnapshot and replayFromCursor once more when events arrive in flight', async () => {
  const initialDetail = makeRunDetail()
  const midDetail = makeRunDetail({
    lastSequence: 5,
    steps: [
      initialDetail.steps![0],
      {
        ...initialDetail.steps![1],
        status: Status.Completed,
        attempts: [
          initialDetail.steps![1].attempts![0],
          { ...initialDetail.steps![1].attempts![1], status: Status.Completed, finishedAt: '2026-01-01T10:01:10Z' },
        ],
      },
      initialDetail.steps![2],
    ],
  })
  const terminalDetail = makeRunDetail({
    status: Status.Completed,
    lastSequence: 8,
    steps: [
      initialDetail.steps![0],
      {
        ...midDetail.steps![1],
        attempts: [
          midDetail.steps![1].attempts![0],
          {
            ...midDetail.steps![1].attempts![1],
            artifacts: [{
              runId: 'run-live',
              stepId: 'implement',
              attemptId: 'att-impl-2',
              name: 'patch',
              source: 'final_response',
              filename: 'patch.md',
              size: 88,
              sha256: '4444444444444444444444444444444444444444444444444444444444444444',
            }],
          },
        ],
      },
      {
        ...initialDetail.steps![2],
        status: Status.Completed,
        attempts: [{
          id: 'att-test-1',
          number: 1,
          status: Status.Completed,
          startedAt: '2026-01-01T10:01:11Z',
          finishedAt: '2026-01-01T10:01:15Z',
          artifacts: [],
        }],
      },
    ],
  })

  let resolveFirstRefresh!: (v: RunDetail) => void
  let resolveSecondRefresh!: (v: RunDetail) => void
  let resolveFirstReplay!: (v: ReplayPage) => void
  let resolveSecondReplay!: (v: ReplayPage) => void

  api.GetRunSnapshot
    .mockResolvedValueOnce(initialDetail)
    .mockImplementationOnce(() => new Promise<RunDetail>(r => { resolveFirstRefresh = r }))
    .mockImplementationOnce(() => new Promise<RunDetail>(r => { resolveSecondRefresh = r }))

  api.ReplayRunEvents
    .mockResolvedValueOnce({ runId: 'run-live', events: [], lastSequence: 4, hasMore: false } satisfies ReplayPage)
    .mockImplementationOnce(() => new Promise<ReplayPage>(r => { resolveFirstReplay = r }))
    .mockImplementationOnce(() => new Promise<ReplayPage>(r => { resolveSecondReplay = r }))

  api.ReadAttemptLogs.mockResolvedValue({
    entries: [logEntry(1, 0, 'running')],
    startOffset: 0,
    endOffset: 100,
    nextCursor: 0,
    totalBytes: 100,
    hasOlder: false,
    hasMore: false,
  } satisfies LogPage)

  render(<LiveMonitor runId="run-live" onBack={vi.fn()} />)
  await screen.findByText('running')

  // Explicitly select implement -> Attempt 2 so we verify its new artifact appears after dirty refresh.
  const stepBtns = within(screen.getByRole('list', { name: 'Execution steps' })).getAllByRole('button')
  fireEvent.click(stepBtns[1])

  // Trigger a replay (gap 1) that stays in flight.
  act(() => {
    emitBatch({ runId: 'run-live', gap: true, lastSequence: 6 })
  })
  await waitFor(() => expect(api.ReplayRunEvents).toHaveBeenCalledTimes(2))

  // While first replay is still pending, another gap batch (with terminal sequence 8) arrives.
  act(() => {
    emitBatch({ runId: 'run-live', gap: true, lastSequence: 8 })
  })

  // Resolve first replay with seq 5..6; dirty flag must trigger a second replay from seq 6.
  await act(async () => {
    resolveFirstReplay({
      runId: 'run-live',
      events: [
        { runId: 'run-live', sequence: 5, stepId: 'implement', attemptId: 'att-impl-2', status: Status.Completed, recordedAt: '2026-01-01T10:01:10Z' },
        { runId: 'run-live', sequence: 6, stepId: 'test', attemptId: 'att-test-1', status: Status.Running, recordedAt: '2026-01-01T10:01:11Z' },
      ],
      lastSequence: 6,
      hasMore: false,
    })
  })

  await waitFor(() => expect(api.ReplayRunEvents).toHaveBeenCalledTimes(3))
  expect(api.ReplayRunEvents).toHaveBeenLastCalledWith('run-live', 6, 200)

  // Resolve second replay with seq 7..8 (terminal run completed), triggering first refreshSnapshot.
  await act(async () => {
    resolveSecondReplay({
      runId: 'run-live',
      events: [
        { runId: 'run-live', sequence: 7, stepId: 'test', attemptId: 'att-test-1', status: Status.Completed, recordedAt: '2026-01-01T10:01:15Z' },
        { runId: 'run-live', sequence: 8, status: Status.Completed, recordedAt: '2026-01-01T10:01:16Z', terminal: true },
      ],
      lastSequence: 8,
      hasMore: false,
    })
  })

  await waitFor(() => expect(api.GetRunSnapshot).toHaveBeenCalledTimes(2))

  // While refreshSnapshot #1 is still in flight, another batch requesting snapshot refresh arrives.
  act(() => {
    emitBatch({
      runId: 'run-live',
      events: [{ runId: 'run-live', sequence: 9, status: Status.Completed, recordedAt: '2026-01-01T10:01:17Z', terminal: true }],
      lastSequence: 9,
    })
  })

  // First refresh resolves with stale midDetail (no patch artifact); dirty flag must trigger refresh #2.
  await act(async () => {
    resolveFirstRefresh(midDetail)
  })
  await waitFor(() => expect(api.GetRunSnapshot).toHaveBeenCalledTimes(3))

  await act(async () => {
    resolveSecondRefresh({ ...terminalDetail, lastSequence: 9 })
  })

  await screen.findByText('3 of 3 steps completed')
  screen.getByRole('tab', { name: 'Artifacts (1)' })
})

test('formats log timestamps in local time rather than raw UTC', async () => {
  const pad2 = (n: number) => String(n).padStart(2, '0')
  const pad3 = (n: number) => String(n).padStart(3, '0')
  const expectedLocal = (iso: string) => {
    const d = new Date(iso)
    return `${pad2(d.getHours())}:${pad2(d.getMinutes())}:${pad2(d.getSeconds())}.${pad3(d.getMilliseconds())}`
  }

  for (const sample of [
    '2026-01-01T10:00:05.042Z',
    '2026-06-15T10:00:05.042-05:00',
    '2026-06-15T10:00:05.042+05:00',
  ]) {
    expect(formatTimestamp(sample)).toBe(expectedLocal(sample))
  }

  // Rendered log row displays the local time string.
  const iso = '2026-06-15T10:00:05.042-05:00'
  api.GetRunSnapshot.mockResolvedValue(makeRunDetail())
  api.ReadAttemptLogs.mockResolvedValue({
    entries: [{ seq: 1, timestamp: iso, stream: 'stdout', text: 'local time check', offset: 0, endOffset: 100 }],
    startOffset: 0,
    endOffset: 100,
    nextCursor: 0,
    totalBytes: 100,
    hasOlder: false,
    hasMore: false,
  } satisfies LogPage)

  render(<LiveMonitor runId="run-live" onBack={vi.fn()} />)
  await screen.findByText('local time check')
  const row = within(screen.getByRole('list', { name: 'Log lines' })).getByRole('listitem')
  expect(row.querySelector('time')?.textContent).toBe(expectedLocal(iso))
})

test('hides outcome uncertainty notice while an attempt is running and shows it once stopped', async () => {
  const runningUncertain = makeRunDetail({
    steps: [
      makeRunDetail().steps![0],
      {
        ...makeRunDetail().steps![1],
        attempts: [
          {
            ...makeRunDetail().steps![1].attempts![0],
            status: Status.Interrupted,
            uncertain: true,
          },
          {
            ...makeRunDetail().steps![1].attempts![1],
            status: Status.Running,
            uncertain: true,
          },
        ],
      },
      makeRunDetail().steps![2],
    ],
  })

  api.GetRunSnapshot.mockResolvedValue(runningUncertain)
  api.ReadAttemptLogs.mockResolvedValue({
    entries: [logEntry(1, 0, 'working')],
    startOffset: 0,
    endOffset: 100,
    nextCursor: 0,
    totalBytes: 100,
    hasOlder: false,
    hasMore: false,
  } satisfies LogPage)

  render(<LiveMonitor runId="run-live" onBack={vi.fn()} />)
  await screen.findByText('working')

  // Default selected attempt is Attempt 2 (Running, uncertain=true): no uncertainty banner.
  expect(screen.queryByText(/Outcome uncertainty was flagged for this attempt/)).toBeNull()

  // Switching to Attempt 1 (Interrupted, uncertain=true): uncertainty banner appears.
  const attemptButtons = within(screen.getByRole('group', { name: 'Attempts' })).getAllByRole('button')
  fireEvent.click(attemptButtons[0])
  screen.getByText(/Outcome uncertainty was flagged for this attempt/)
})

test('refreshes when the post-gate notification repeats an already applied sequence', async () => {
  const gateless = makeRunDetail({ status: Status.AwaitingApproval, lastSequence: 8 })
  api.GetRunSnapshot.mockResolvedValue(gateless)
  api.ReplayRunEvents.mockResolvedValue({ runId: 'run-live', events: [], lastSequence: 8, hasMore: false } satisfies ReplayPage)
  api.ReadAttemptLogs.mockResolvedValue({
    entries: [], startOffset: 0, endOffset: 0, nextCursor: 0, totalBytes: 0, hasOlder: false, hasMore: false,
  } satisfies LogPage)

  render(<LiveMonitor runId="run-live" onBack={vi.fn()} />)
  await screen.findByRole('heading', { level: 3, name: 'implement' })
  const before = api.GetRunSnapshot.mock.calls.length

  await act(async () => {
    emitBatch({ runId: 'run-live', lastSequence: 8, events: [
      { runId: 'run-live', sequence: 8, status: Status.AwaitingApproval, recordedAt: '2026-01-01T10:01:30Z' },
    ] })
  })

  await waitFor(() => expect(api.GetRunSnapshot.mock.calls.length).toBeGreaterThan(before))
})

const noLogs: LogPage = {
  entries: [], startOffset: 0, endOffset: 0, nextCursor: 0, totalBytes: 0, hasOlder: false, hasMore: false,
}

test('opens on the failed step, says what it blocks and leads back to it', async () => {
  const [plan, implement, check] = makeRunDetail().steps!
  api.GetRunSnapshot.mockResolvedValue(makeRunDetail({
    status: Status.Failed,
    steps: [plan, { ...implement, status: Status.Failed, attempts: [implement.attempts![0]] }, check],
  }))
  api.ReadAttemptLogs.mockResolvedValue(noLogs)

  render(<LiveMonitor runId="run-live" onBack={vi.fn()} />)
  const list = within(await screen.findByRole('list', { name: 'Execution steps' }))
  const [, failed, blocked] = list.getAllByRole('button')
  expect(failed.getAttribute('aria-current')).toBe('step')
  expect(screen.queryByRole('button', { name: 'Inspect failure' })).toBeNull()
  const progress = screen.getByRole('progressbar', { name: 'Step progress' })
  // The failed step counts as settled, not as completed.
  expect([progress.getAttribute('aria-valuenow'), progress.getAttribute('aria-valuemax')]).toEqual(['2', '3'])
  screen.getByText('1 of 3 steps completed · 1 failed')

  fireEvent.keyDown(failed, { key: 'ArrowDown' })
  expect(document.activeElement).toBe(blocked)
  screen.getByText('Blocked because step 2 (implement) failed.')

  const inspect = screen.getByRole('button', { name: 'Inspect failure' })
  inspect.focus()
  fireEvent.click(inspect)
  expect(failed.getAttribute('aria-current')).toBe('step')
  expect(document.activeElement).toBe(screen.getByRole('tab', { selected: true }))
})

test('an approval step with no attempts says that it waits for a decision', async () => {
  const [plan, , check] = makeRunDetail().steps!
  api.GetRunSnapshot.mockResolvedValue(makeRunDetail({
    status: Status.AwaitingApproval,
    steps: [plan, { ...check, stepId: 'approve', kind: 'approval', status: Status.AwaitingApproval }],
  }))
  api.ReadAttemptLogs.mockResolvedValue(noLogs)

  render(<LiveMonitor runId="run-live" onBack={vi.fn()} />)
  await screen.findByText('Awaiting manual approval')
  screen.getByText('Inspect the completed outputs and evidence before approving this step.')
})

test('another run opens on its own default step, not on the one picked before', async () => {
  const other = makeRunDetail({ runId: 'run-other', workflowName: 'Other run' })
  api.GetRunSnapshot.mockImplementation(async (id: string) => id === 'run-other' ? other : makeRunDetail())
  api.ReadAttemptLogs.mockResolvedValue(noLogs)

  const { rerender } = render(<LiveMonitor runId="run-live" onBack={vi.fn()} />)
  await screen.findByRole('heading', { level: 3, name: 'implement' })
  fireEvent.click(within(screen.getByRole('list', { name: 'Execution steps' })).getAllByRole('button')[0])
  screen.getByRole('heading', { level: 3, name: 'plan' })

  rerender(<LiveMonitor runId="run-other" onBack={vi.fn()} />)
  await screen.findByRole('heading', { level: 2, name: 'Other run' })
  screen.getByRole('heading', { level: 3, name: 'implement' })
})

test('a decision that appears keeps focus and the log in place, and comes before the steps', async () => {
  api.GetRunSnapshot.mockResolvedValueOnce(makeRunDetail({ lastSequence: 8 }))
  api.ReplayRunEvents.mockResolvedValue({ runId: 'run-live', events: [], lastSequence: 8, hasMore: false } satisfies ReplayPage)
  api.ReadAttemptLogs.mockResolvedValue({
    entries: [logEntry(1, 0, 'working')], startOffset: 0, endOffset: 100, nextCursor: 0, totalBytes: 100, hasOlder: false, hasMore: false,
  } satisfies LogPage)

  render(<LiveMonitor runId="run-live" onBack={vi.fn()} />)
  await screen.findByText('working')
  const log = screen.getByRole('region', { name: 'Attempt logs' })
  log.focus()

  api.GetRunSnapshot.mockResolvedValue(makeRunDetail({
    status: Status.AwaitingApproval,
    lastSequence: 9,
    pendingApproval: { id: 'gate-1', stepId: 'test', target: 'test', evidenceVersion: 'v1' } as RunDetail['pendingApproval'],
  }))
  await act(async () => {
    emitBatch({ runId: 'run-live', lastSequence: 9, events: [
      { runId: 'run-live', sequence: 9, status: Status.AwaitingApproval, recordedAt: '2026-01-01T10:01:30Z' },
    ] })
  })

  const decision = await screen.findByRole('region', { name: 'Workflow approval' })
  expect(screen.getByRole('region', { name: 'Attempt logs' })).toBe(log)
  expect(document.activeElement).toBe(log)
  const steps = screen.getByRole('list', { name: 'Execution steps' })
  expect(decision.compareDocumentPosition(steps) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
})

test.each([
  { name: 'a skipped step between two completed ones', run: Status.Completed, steps: [Status.Completed, Status.Skipped, Status.Completed],
    text: '2 of 3 steps completed · 1 skipped', settled: '3', summary: 'Run completed' },
  { name: 'a failure in the middle', run: Status.Failed, steps: [Status.Completed, Status.Failed, Status.Pending],
    text: '1 of 3 steps completed · 1 failed', settled: '2', summary: 'Current step: s1' },
  { name: 'every step completed', run: Status.Completed, steps: [Status.Completed, Status.Completed],
    text: '2 of 2 steps completed', settled: '2', summary: 'All steps completed' },
  { name: 'no steps', run: Status.Pending, steps: [],
    text: '0 of 0 steps completed', settled: '0', summary: 'Current step: —' },
])('draws the progress of $name', async ({ run, steps, text, settled, summary }) => {
  api.GetRunSnapshot.mockResolvedValue(makeRunDetail({
    status: run,
    nextStep: 0,
    steps: steps.map((status, i) => ({ stepId: 's' + i, position: i, kind: 'command', disabled: false, status, attempts: [] })),
  }))

  render(<LiveMonitor runId="run-live" onBack={vi.fn()} />)
  const bar = await screen.findByRole('progressbar', { name: 'Step progress' })
  screen.getByText(text)
  screen.getByText(summary)
  expect([bar.getAttribute('aria-valuenow'), bar.getAttribute('aria-valuemax')]).toEqual([settled, String(steps.length)])
  expect(bar.getAttribute('aria-valuetext')).toBe(text.replace(' · ', ', '))
  // One segment for each step in order, none of them read out.
  const segments = [...bar.children]
  expect(segments.map(el => el.getAttribute('data-state'))).toEqual(
    steps.length ? steps.map(status => statusClass(status)) : ['Pending'])
  expect(segments.every(el => el.getAttribute('aria-hidden') === 'true')).toBe(true)
})

test('a first load shows a skeleton, and its failure can be tried again without losing focus', async () => {
  let release!: (detail: RunDetail) => void
  api.GetRunSnapshot
    .mockRejectedValueOnce(new Error('record unavailable, changed or in use'))
    .mockImplementationOnce(() => new Promise(resolve => { release = resolve }))
    .mockResolvedValue(makeRunDetail())
  api.ReadAttemptLogs.mockResolvedValue(noLogs)

  render(<LiveMonitor runId="run-live" onBack={vi.fn()} />)
  screen.getByText('Loading')
  const retry = await screen.findByRole('button', { name: 'Try again' })
  expect(screen.queryByText('Loading')).toBeNull()

  retry.focus()
  fireEvent.click(retry)
  await waitFor(() => expect(retry.getAttribute('aria-busy')).toBe('true'))
  expect(document.activeElement).toBe(retry)
  await act(async () => release(makeRunDetail()))
  await screen.findByRole('heading', { level: 2, name: 'Feature delivery' })
})

test('a refresh that fails keeps the run on screen and can be tried again', async () => {
  api.GetRunSnapshot.mockResolvedValue(makeRunDetail())
  api.ReadAttemptLogs.mockResolvedValue(noLogs)
  render(<LiveMonitor runId="run-live" onBack={vi.fn()} />)
  await screen.findByRole('heading', { level: 3, name: 'implement' })

  api.GetRunSnapshot.mockRejectedValue(new Error('boom'))
  await act(async () => {
    emitBatch({ runId: 'run-live', lastSequence: 8, events: [
      { runId: 'run-live', sequence: 8, status: Status.AwaitingApproval, recordedAt: '2026-01-01T10:01:30Z' },
    ] })
  })
  expect((await screen.findByRole('alert', {})).textContent).toContain('Could not load the latest run state.')
  screen.getByRole('heading', { level: 3, name: 'implement' })

  api.GetRunSnapshot.mockResolvedValue(makeRunDetail({ lastSequence: 9 }))
  fireEvent.click(screen.getByRole('button', { name: 'Try again' }))
  await waitFor(() => expect(screen.queryByRole('button', { name: 'Try again' })).toBeNull())
})

test('a replay that fails is made up for by a snapshot, and later batches are still handled', async () => {
  api.GetRunSnapshot.mockResolvedValue(makeRunDetail())
  api.ReadAttemptLogs.mockResolvedValue(noLogs)
  api.ReplayRunEvents.mockRejectedValue(new Error('boom'))
  render(<LiveMonitor runId="run-live" onBack={vi.fn()} />)
  await waitFor(() => expect(api.GetRunSnapshot).toHaveBeenCalledTimes(2))

  await act(async () => {
    emitBatch({ runId: 'run-live', lastSequence: 8, events: [
      { runId: 'run-live', sequence: 8, status: Status.AwaitingApproval, recordedAt: '2026-01-01T10:01:30Z' },
    ] })
  })
  await waitFor(() => expect(api.GetRunSnapshot.mock.calls.length).toBeGreaterThan(2))
  expect(screen.queryByRole('alert')).toBeNull()
})

test('a log that fails to load says so instead of being empty, and so do older lines', async () => {
  const line = (offset: number, text: string): LogEntry =>
    ({ offset, endOffset: offset + 1, seq: offset, stream: 'stdout', text, timestamp: '2026-01-01T10:00:42Z' })
  api.GetRunSnapshot.mockResolvedValue(makeRunDetail())
  api.ReadAttemptLogs.mockRejectedValueOnce(new Error('boom'))
  render(<LiveMonitor runId="run-live" onBack={vi.fn()} />)
  await screen.findByText(/Could not load the log\./)
  expect(screen.queryByText('No log lines yet.')).toBeNull()

  api.ReadAttemptLogs.mockResolvedValueOnce({ ...noLogs, entries: [line(2, 'newer line')], endOffset: 3, hasOlder: true })
  fireEvent.click(screen.getByRole('button', { name: 'Try again' }))
  await screen.findByText('newer line')
  expect(screen.queryByRole('button', { name: 'Try again' })).toBeNull()

  api.ReadAttemptLogs.mockRejectedValueOnce(new Error('boom'))
  fireEvent.click(screen.getByRole('button', { name: 'Load older' }))
  await screen.findByText(/Could not load older log lines\./)
  screen.getByText('newer line')

  api.ReadAttemptLogs.mockResolvedValueOnce({ ...noLogs, entries: [line(1, 'older line')] })
  fireEvent.click(screen.getByRole('button', { name: 'Try again' }))
  await screen.findByText('older line')
  expect(screen.queryByRole('button', { name: 'Try again' })).toBeNull()
})

const chunk = (seq: number, offset: number, text: string) => ({
  runId: 'run-live', stepId: 'implement', attemptId: 'att-impl-2', seq, stream: 'stdout', text,
  offset, endOffset: offset + 20, timestamp: '2026-01-01T10:00:42Z',
})

test('a retried catch-up reads from where it failed, past what arrived since', async () => {
  api.GetRunSnapshot.mockResolvedValue(makeRunDetail())
  api.ReadAttemptLogs.mockResolvedValue({ ...noLogs, endOffset: 100 })
  render(<LiveMonitor runId="run-live" onBack={vi.fn()} />)
  await screen.findByRole('heading', { level: 3, name: 'implement' })
  // With a filter, a later batch cannot show that lines are missing.
  fireEvent.change(screen.getByLabelText('Filter stream'), { target: { value: 'stdout' } })
  await screen.findByText('No matching log lines.')

  api.ReadAttemptLogs.mockRejectedValueOnce(new Error('boom'))
  await act(async () => { emitBatch({ runId: 'run-live', logsDropped: 2, logs: [] }) })
  await screen.findByText(/Could not load the latest log lines\./)
  await act(async () => { emitBatch({ runId: 'run-live', logs: [chunk(9, 500, 'a later line')] }) })

  fireEvent.click(screen.getByRole('button', { name: 'Try again' }))
  await waitFor(() => expect(screen.queryByRole('button', { name: 'Try again' })).toBeNull())
  expect(api.ReadAttemptLogs).toHaveBeenLastCalledWith(expect.objectContaining({ cursor: 100, backward: false }))
})

test('retrying a log that failed keeps the lines that arrived since', async () => {
  api.GetRunSnapshot.mockResolvedValue(makeRunDetail())
  api.ReadAttemptLogs.mockRejectedValue(new Error('boom'))
  render(<LiveMonitor runId="run-live" onBack={vi.fn()} />)
  await screen.findByText(/Could not load the log\./)
  await act(async () => { emitBatch({ runId: 'run-live', logs: [chunk(3, 0, 'a live line')] }) })
  await screen.findByText('a live line')

  const reads = api.ReadAttemptLogs.mock.calls.length
  await act(async () => { fireEvent.click(screen.getByRole('button', { name: 'Try again' })) })
  expect(api.ReadAttemptLogs.mock.calls.length).toBe(reads + 1)
  screen.getByText(/Could not load the log\./)
  screen.getByText('a live line')
})

test.each([
  { tab: 'Artifacts (1)', read: 'PreviewArtifact', name: 'a verified artifact preview', shown: 'Delivery Plan',
    reply: { content: 'Delivery Plan', format: 'text', binary: false, truncated: false } },
  { tab: 'Resolved inputs', read: 'GetResolvedStepInputs', name: 'the resolved inputs', shown: 'Write the plan',
    reply: { runId: 'run-live', stepId: 'plan', kind: 'agent', inputs: {}, prompt: 'Write the plan', pending: [] } },
] as const)('$tab that fails to load says so and can be tried again', async ({ tab, read, name, shown, reply }) => {
  api.GetRunSnapshot.mockResolvedValue(makeRunDetail())
  api.ReadAttemptLogs.mockResolvedValue(noLogs)
  api[read].mockRejectedValueOnce(new Error('boom')).mockResolvedValue(reply)
  render(<LiveMonitor runId="run-live" onBack={vi.fn()} />)
  const steps = within(await screen.findByRole('list', { name: 'Execution steps' }))
  fireEvent.click(steps.getAllByRole('button')[0])
  fireEvent.click(screen.getByRole('tab', { name: tab }))

  await screen.findByText(new RegExp('Could not load ' + name))
  fireEvent.click(screen.getByRole('button', { name: 'Try again' }))
  await screen.findByText(shown)
  expect(screen.queryByRole('button', { name: 'Try again' })).toBeNull()
})
