import { cleanup, fireEvent, render, screen, within } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import { Status, type RunDetail } from '../../bindings/github.com/minhntothex/vela/internal/storage/models'
import { LiveMonitor } from './LiveMonitor'

vi.mock('@wailsio/runtime', () => ({
  Events: { On: vi.fn(() => () => {}) },
}))

vi.mock('../../bindings/github.com/minhntothex/vela/internal/app/runs', () => ({
  PermissionInteractions: async () => [],
  QuestionInteractions: async () => [],
}))

const execApi = vi.hoisted(() => ({
  GetRunSnapshot: vi.fn(),
  ReplayRunEvents: vi.fn(),
  ReadAttemptLogs: vi.fn(),
  SaveAttemptLogs: vi.fn(),
  SaveArtifact: vi.fn(),
  PreviewArtifact: vi.fn(),
  GetResolvedStepInputs: vi.fn(),
}))

vi.mock('../../bindings/github.com/minhntothex/vela/internal/app/executions', () => execApi)

function makeRun(steps: NonNullable<RunDetail['steps']>, status = Status.Failed): RunDetail {
  return {
    runId: 'run-session-1',
    projectId: 'p1',
    projectName: 'atlas',
    workflowId: 'wf-1',
    workflowVersionId: 'ver-1',
    workflowName: 'Session flow',
    status,
    nextStep: 0,
    lastSequence: 3,
    startedAt: '2026-01-01T10:00:00Z',
    updatedAt: '2026-01-01T10:01:00Z',
    inputs: {},
    steps,
    approvals: [],
    pendingPermissions: [],
  }
}

beforeEach(() => {
  window.sessionStorage.clear()
  execApi.ReplayRunEvents.mockResolvedValue({ events: [], lastSequence: 3, hasMore: false })
  execApi.ReadAttemptLogs.mockResolvedValue({ entries: [], hasMore: false, nextCursor: 0, truncated: false })
  execApi.GetResolvedStepInputs.mockResolvedValue({ prompt: '', args: [] })
})

afterEach(cleanup)

test('LiveMonitor shows Continues (same-run attempt and cross-run link), Session ID, plain attempt unchanged, and missing session hint', async () => {
  const onOpenRun = vi.fn()
  execApi.GetRunSnapshot.mockResolvedValue(makeRun([
    {
      stepId: 'plan', position: 0, kind: 'agent', agent: 'claude', disabled: false, status: Status.Completed,
      attempts: [{ id: 'a1', number: 1, status: Status.Completed, sessionId: 'sess-1234567890abcdef', artifacts: [] }],
    },
    {
      stepId: 'review', position: 1, kind: 'agent', agent: 'claude', disabled: false, status: Status.Completed,
      attempts: [{
        id: 'a2', number: 1, status: Status.Completed,
        sessionId: 'sess-rev-9876543210',
        continuedFrom: { runId: 'run-session-1', stepId: 'plan', attemptId: 'a1' },
        artifacts: [],
      }],
    },
    {
      stepId: 'polish', position: 2, kind: 'agent', agent: 'claude', disabled: false, status: Status.Failed,
      attempts: [{
        id: 'a3', number: 1, status: Status.Failed,
        reason: 'The session to continue is no longer available',
        continuedFrom: { runId: 'parent1234567890', stepId: 'plan', attemptId: 'pa1' },
        artifacts: [],
      }],
    },
    {
      stepId: 'plain', position: 3, kind: 'agent', agent: 'claude', disabled: false, status: Status.Completed,
      attempts: [{ id: 'a4', number: 1, status: Status.Completed, artifacts: [] }],
    },
  ]))

  render(<LiveMonitor runId="run-session-1" onBack={vi.fn()} onOpenRun={onOpenRun} />)

  // 1. Default selected failed step 'polish': cross-run link + missing session hint (no second Rerun button).
  await screen.findByText('The session to continue is no longer available')
  screen.getByText('Rerun from plan makes a new session.')
  const parentLink = screen.getByRole('button', { name: '#parent12' })
  fireEvent.click(parentLink)
  expect(onOpenRun).toHaveBeenCalledWith('parent1234567890')
  expect(screen.getAllByRole('button', { name: /Rerun from/ })).toHaveLength(1)

  // 2. Same-run continued step 'review': shows Continues plan (attempt 1) and shortened Session with full title.
  const stepList = within(screen.getByRole('list', { name: 'Execution steps' }))
  fireEvent.click(stepList.getByRole('button', { name: /review/ }))
  await screen.findByText('(attempt 1)')
  const revSession = screen.getByTitle('sess-rev-9876543210')
  expect(revSession.textContent).toBe('sess-rev-987…')

  // 3. Kept session step 'plan': shows Session without Continues.
  fireEvent.click(stepList.getByRole('button', { name: /plan/ }))
  const planSession = await screen.findByTitle('sess-1234567890abcdef')
  expect(planSession.textContent).toBe('sess-1234567…')
  expect(screen.queryByText('Continues')).toBeNull()

  // 4. Plain attempt: neither Continues nor Session.
  fireEvent.click(stepList.getByRole('button', { name: /plain/ }))
  expect(screen.queryByText('Continues')).toBeNull()
  expect(screen.queryByText('Session')).toBeNull()
})
