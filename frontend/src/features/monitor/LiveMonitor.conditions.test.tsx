import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import {
  ConditionOutcome,
  Status,
  type RunDetail,
  type StepConditionResult,
  type StepDetail,
} from '../../bindings/github.com/minhntothex/vela/internal/storage/models'
import { LiveMonitor } from './LiveMonitor'

const listeners = new Set<(ev: { data: unknown }) => void>()

vi.mock('@wailsio/runtime', () => ({
  Events: {
    On: (_name: string, cb: (ev: { data: unknown }) => void) => {
      listeners.add(cb)
      return () => listeners.delete(cb)
    },
  },
}))

vi.mock('../../bindings/github.com/minhntothex/vela/internal/app/runs', () => ({
  PermissionInteractions: async () => [],
}))

const api = vi.hoisted(() => ({
  GetRunSnapshot: vi.fn(),
  ReplayRunEvents: vi.fn(),
  ReadAttemptLogs: vi.fn(),
  SaveAttemptLogs: vi.fn(),
  SaveArtifact: vi.fn(),
  PreviewArtifact: vi.fn(),
  GetResolvedStepInputs: vi.fn(),
}))

vi.mock('../../bindings/github.com/minhntothex/vela/internal/app/executions', () => api)

const literal = 'zq-compared-literal'

// The client type has no compared value. Inject one to prove the monitor ignores unknown fields.
function result(ref: string, testName: string, match = false): StepConditionResult {
  return { ref, test: testName, match, value: literal } as StepConditionResult
}

function step(stepId: string, overrides: Partial<StepDetail> = {}): StepDetail {
  return { stepId, position: 0, kind: 'command', disabled: false, status: Status.Skipped, attempts: [], ...overrides }
}

function attempt(status: Status) {
  return { id: 'att-1', number: 1, status, startedAt: '2026-01-01T10:00:00Z', finishedAt: '2026-01-01T10:00:05Z', artifacts: [] }
}

const ownFalse = {
  outcome: ConditionOutcome.ConditionOwnFalse,
  results: [result('inputs.ticket', 'present', true), result('inputs.mode', 'equals')],
}

function run(steps: StepDetail[], overrides: Partial<RunDetail> = {}): RunDetail {
  return {
    runId: 'run-when',
    workflowId: 'wf',
    workflowVersionId: 'ver',
    workflowName: 'Conditions',
    status: Status.Completed,
    nextStep: steps.length,
    lastSequence: 9,
    startedAt: '2026-01-01T10:00:00Z',
    updatedAt: '2026-01-01T10:01:00Z',
    inputs: {},
    steps,
    approvals: [],
    pendingPermissions: [],
    ...overrides,
  }
}

const finished = () => run([
  step('intake', { conditionDecision: ownFalse }),
  step('confirm', {
    kind: 'approval',
    target: 'publish',
    conditionDecision: { outcome: ConditionOutcome.ConditionOwnFalse, results: [result('steps.scan.outputs.changes.content', 'not_equals')] },
  }),
  step('gate', {
    kind: 'approval',
    target: 'intake',
    conditionDecision: { outcome: ConditionOutcome.ConditionTargetFalse, results: [result('inputs.ticket', 'present')] },
  }),
  step('flaky', {
    attempts: [attempt(Status.Failed)],
    conditionDecision: { outcome: ConditionOutcome.ConditionRun, results: [result('inputs.ticket', 'present', true)] },
  }),
  step('plain'),
  step('publish', { status: Status.Completed, attempts: [attempt(Status.Completed)] }),
])

beforeEach(() => {
  listeners.clear()
  window.sessionStorage.clear()
  vi.clearAllMocks()
  api.ReplayRunEvents.mockResolvedValue({ runId: 'run-when', events: [], lastSequence: 9, hasMore: false })
  api.ReadAttemptLogs.mockResolvedValue({ entries: [], startOffset: 0, endOffset: 0, nextCursor: 0, totalBytes: 0, hasOlder: false, hasMore: false })
})

afterEach(cleanup)

async function open() {
  const view = render(<LiveMonitor runId="run-when" onBack={() => {}} />)
  await screen.findByRole('list', { name: 'Execution steps' })
  return view
}

function item(stepId: string) {
  return within(screen.getByRole('list', { name: 'Execution steps' })).getByRole('button', { name: new RegExp('^\\d+' + stepId) })
}

function reason() {
  return screen.queryByText('Step skipped')?.parentElement?.textContent ?? ''
}

test.each([
  ['intake', 'Condition not met', 'Step skippedIts condition was not met. Failed check: inputs.mode (test: equals).'],
  ['confirm', 'Condition not met', 'Step skippedIts condition was not met. Failed check: steps.scan.outputs.changes.content (test: not_equals). Its target step publish could run without this approval.'],
  ['gate', 'Target will not run', 'Step skippedIts target step intake will not run.'],
  ['flaky', '1 attempt', 'Step skippedIts condition was met, and the step was then skipped manually.'],
])('explains why %s was skipped without compared values', async (stepId, meta, text) => {
  api.GetRunSnapshot.mockResolvedValue(finished())
  await open()

  fireEvent.click(item(stepId))
  expect(item(stepId).textContent).toContain('Skipped')
  expect(item(stepId).textContent).toContain(meta)
  expect(reason()).toBe(text)
  expect(screen.queryByText('Step has not started')).toBeNull()
  expect(document.body.innerHTML).not.toContain(literal)
})

test('keeps the usual text without a decision, and the run reads as completed', async () => {
  api.GetRunSnapshot.mockResolvedValue(finished())
  await open()

  fireEvent.click(item('plain'))
  expect(reason()).toBe('')
  expect(item('plain').textContent).toContain('Not started')
  expect(screen.getByText('Step has not started')).toBeTruthy()

  expect(screen.getByText('All steps completed')).toBeTruthy()
  expect(screen.getByText('6 of 6 steps completed')).toBeTruthy()
})

test('keeps the selected step and its reason across a history reload', async () => {
  api.GetRunSnapshot.mockResolvedValue(finished())
  const first = await open()
  fireEvent.click(item('gate'))
  first.unmount()

  await open()
  expect(item('gate').getAttribute('aria-current')).toBe('step')
  expect(reason()).toContain('Its target step intake will not run.')
})

test('shows the reason after a live skip without moving the selection', async () => {
  const pending = run(
    [step('scan', { status: Status.Running, attempts: [attempt(Status.Running)] }), step('intake', { status: Status.Pending })],
    { status: Status.Running, nextStep: 0 },
  )
  api.GetRunSnapshot.mockResolvedValue(pending)
  await open()
  fireEvent.click(item('intake'))
  expect(reason()).toBe('')

  api.GetRunSnapshot.mockResolvedValue(run(
    [step('scan', { status: Status.Completed, attempts: [attempt(Status.Completed)] }), step('intake', { conditionDecision: ownFalse })],
    { lastSequence: 10 },
  ))
  await act(async () => {
    for (const cb of listeners) {
      cb({ data: { runId: 'run-when', events: [{ runId: 'run-when', stepId: 'intake', status: Status.Skipped, sequence: 10, recordedAt: '2026-01-01T10:01:00Z' }] } })
    }
  })

  await waitFor(() => expect(reason()).toContain('Failed check: inputs.mode (test: equals).'))
  expect(item('intake').getAttribute('aria-current')).toBe('step')
})

test('reports an unverifiable record instead of loading forever', async () => {
  api.GetRunSnapshot.mockRejectedValue(new Error('record unavailable, changed or in use'))
  render(<LiveMonitor runId="run-when" onBack={() => {}} />)
  const alert = await screen.findByRole('alert')
  expect(alert.textContent).toBe('Unable to load execution snapshot. The run record may be unavailable or could not be verified.')
  expect(screen.queryByText('Loading execution snapshot…')).toBeNull()
})
