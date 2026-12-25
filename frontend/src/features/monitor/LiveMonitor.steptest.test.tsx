import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import { LimitKind } from '../../bindings/github.com/minhntothex/vela/internal/executor/models'
import { Status, type RunDetail } from '../../bindings/github.com/minhntothex/vela/internal/storage/models'
import { LiveMonitor } from './LiveMonitor'

const execApi = vi.hoisted(() => ({
  GetRunSnapshot: vi.fn(),
  ReplayRunEvents: vi.fn(),
  ReadAttemptLogs: vi.fn(),
  SaveAttemptLogs: vi.fn(),
  GetResolvedStepInputs: vi.fn(),
  PreviewArtifact: vi.fn(),
}))

const runsApi = vi.hoisted(() => ({
  PreviewControl: vi.fn(),
  CancelActiveRun: vi.fn(),
  PauseRun: vi.fn(),
  ResumeRun: vi.fn(),
  RetryStep: vi.fn(),
  SkipStep: vi.fn(),
  RerunFromStep: vi.fn(),
  RunAgain: vi.fn(),
  ContinuePastLimit: vi.fn(),
  DecideApproval: vi.fn(),
  ReopenApproval: vi.fn(),
  PermissionInteractions: vi.fn(),
  RespondPermission: vi.fn(),
  AutoResumeStatus: vi.fn(),
  CancelAutoResume: vi.fn(),
}))

vi.mock('@wailsio/runtime', () => ({ Events: { On: () => () => {} } }))
vi.mock('../../bindings/github.com/minhntothex/vela/internal/app/executions', () => execApi)
vi.mock('../../bindings/github.com/minhntothex/vela/internal/app/runs', () => runsApi)
vi.mock('../../bindings/github.com/minhntothex/vela/internal/app/management', () => ({ ProjectLogo: async () => '' }))

function testRun(overrides: Partial<RunDetail> = {}): RunDetail {
  const now = new Date().toISOString()
  return {
    runId: 'test-run-1',
    projectId: 'proj-1',
    projectName: 'Atlas',
    workflowId: 'wf-1',
    workflowVersionId: 'v1',
    workflowName: 'Feature review',
    status: Status.Completed,
    nextStep: 1,
    lastSequence: 4,
    startedAt: now,
    updatedAt: now,
    testStep: 'review',
    inputs: {},
    steps: [{
      stepId: 'review',
      sourceId: 'review',
      position: 0,
      kind: 'agent',
      disabled: false,
      status: Status.Completed,
      agent: 'claude',
      attempts: [{ id: 'a1', number: 1, status: Status.Completed, startedAt: now, finishedAt: now, artifacts: [] }],
      artifacts: [],
    }],
    approvals: [],
    pendingPermissions: [],
    ...overrides,
  }
}

beforeEach(() => {
  vi.resetAllMocks()
  window.history.replaceState(null, '', '#/runs/test-run-1')
  execApi.ReplayRunEvents.mockResolvedValue({ runId: 'test-run-1', events: [], lastSequence: 4, hasMore: false })
  execApi.ReadAttemptLogs.mockResolvedValue({ entries: [], startOffset: 0, endOffset: 0, nextCursor: 0, totalBytes: 0, hasOlder: false, hasMore: false })
  runsApi.PermissionInteractions.mockResolvedValue([])
})

afterEach(cleanup)

const forbidden = [/^Pause$/, /^Resume$/, /^Retry/, /^Skip/, /^Rerun from/, /^Run again$/, /^Compare$/, /^Continue with last result$/, /^Cancel automatic resume$/]

function expectNoContinuations() {
  for (const name of forbidden) {
    expect(screen.queryByRole('button', { name })).toBeNull()
  }
  expect(runsApi.AutoResumeStatus).not.toHaveBeenCalled()
  expect(runsApi.PreviewControl).not.toHaveBeenCalled()
}

test('running test run shows Test of step label and Cancel only', async () => {
  const running = testRun({
    status: Status.Running,
    nextStep: 0,
    steps: [{
      stepId: 'review', sourceId: 'review', position: 0, kind: 'agent', disabled: false, status: Status.Running, agent: 'claude',
      attempts: [{ id: 'a1', number: 1, status: Status.Running, startedAt: new Date().toISOString(), artifacts: [] }],
      artifacts: [],
    }],
  })
  execApi.GetRunSnapshot.mockResolvedValue(running)
  render(<LiveMonitor runId="test-run-1" onBack={vi.fn()} />)

  await screen.findByText('Test of step review')
  screen.getByRole('button', { name: 'Cancel' })
  expect(screen.queryByRole('button', { name: 'Open workflow' })).toBeNull()
  expectNoContinuations()
})

test.each([Status.Completed, Status.Failed, Status.Cancelled])('ended test run (%s) shows Open workflow and no continuations', async status => {
  execApi.GetRunSnapshot.mockResolvedValue(testRun({
    status,
    nextStep: status === Status.Completed ? 1 : 0,
    steps: [{
      stepId: 'review', sourceId: 'review', position: 0, kind: 'agent', disabled: false, status, agent: 'claude',
      attempts: [{ id: 'a1', number: 1, status, reason: status === Status.Failed ? 'exit status 1' : undefined, startedAt: new Date().toISOString(), finishedAt: new Date().toISOString(), artifacts: [] }],
      artifacts: [],
    }],
  }))
  render(<LiveMonitor runId="test-run-1" onBack={vi.fn()} />)

  await screen.findByText('Test of step review')
  const openBtn = screen.getByRole('button', { name: 'Open workflow' })
  expect(screen.queryByRole('button', { name: 'Cancel' })).toBeNull()
  expectNoContinuations()

  fireEvent.click(openBtn)
  await waitFor(() => expect(window.location.hash).toBe('#/workflows/wf-1'))
})

test('usage-limited test run explains what happened without offering resume or automatic resume', async () => {
  execApi.GetRunSnapshot.mockResolvedValue(testRun({
    status: Status.Failed,
    nextStep: 0,
    usageLimit: {
      stepId: 'review',
      agent: 'claude',
      kind: LimitKind.LimitUsage,
      resetsMs: Date.now() + 3600_000,
      changedWorkspace: true,
    },
    steps: [{
      stepId: 'review', sourceId: 'review', position: 0, kind: 'agent', disabled: false, status: Status.Failed, agent: 'claude',
      attempts: [{ id: 'a1', number: 1, status: Status.Failed, reason: 'Weekly limit reached', startedAt: new Date().toISOString(), finishedAt: new Date().toISOString(), artifacts: [] }],
      artifacts: [],
    }],
  }))
  render(<LiveMonitor runId="test-run-1" onBack={vi.fn()} />)

  await screen.findByText('Usage limit reached')
  screen.getByText('Claude Code stopped at step review.')
  screen.getByText('The attempt changed files, and those changes stay.')
  expect(screen.queryByText(/Resume tries/)).toBeNull()
  expect(screen.queryByText(/Resume continues/)).toBeNull()
  expect(screen.queryByText(/Rerun from/)).toBeNull()
  expect(screen.getByRole('button', { name: 'Open workflow' })).toBeTruthy()
  expectNoContinuations()
})
