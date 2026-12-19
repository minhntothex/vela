import { cleanup, fireEvent, render, screen, within } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import { ExecutionControls } from '../monitor/ExecutionControls'
import { Status, type RunDetail } from '../../bindings/github.com/minhntothex/vela/internal/storage/models'

const runsApi = vi.hoisted(() => ({
  CancelActiveRun: vi.fn(),
  PauseRun: vi.fn(),
  PreviewControl: vi.fn(),
  RerunFromStep: vi.fn(),
  ResumeRun: vi.fn(),
  RetryStep: vi.fn(),
  RunAgain: vi.fn(),
  SkipStep: vi.fn(),
}))

vi.mock('../../bindings/github.com/minhntothex/vela/internal/app/runs', () => runsApi)

function makeDetail(overrides: Partial<RunDetail> = {}): RunDetail {
  return {
    runId: 'run-m66',
    workflowVersionId: 'ver-1',
    workflowId: 'wf-1',
    workflowName: 'Release',
    projectId: 'proj-1',
    projectName: 'Demo',
    status: Status.Failed,
    nextStep: 2,
    uncertain: false,
    lastSequence: 12,
    startedAt: '2026-04-01T10:00:00Z',
    updatedAt: '2026-04-01T10:01:00Z',
    inputs: null,
    pendingPermissions: null,
    steps: [
      { position: 0, stepId: 'plan', kind: 'command', disabled: false, status: Status.Completed, attempts: [] },
      { position: 1, stepId: 'approve', kind: 'approval', target: 'summary', disabled: false, status: Status.Completed, attempts: [] },
      { position: 2, stepId: 'summary', kind: 'command', disabled: false, status: Status.Failed, attempts: [] },
    ],
    approvals: [],
    ...overrides,
  }
}

beforeEach(() => {
  vi.resetAllMocks()
})

afterEach(cleanup)

test('does not offer Retry for a failed approval-protected step', () => {
  render(
    <ExecutionControls
      detail={makeDetail()}
      onRunChanged={vi.fn()}
      onOpenRun={vi.fn()}
    />,
  )

  expect(screen.queryByRole('button', { name: 'Retry summary' })).toBeNull()
  expect(screen.getByRole('button', { name: 'Rerun from summary' })).toBeTruthy()
  expect(screen.getByRole('button', { name: 'Run again' })).toBeTruthy()
})

test('shows fixed safe workspace refusal reason and hides arbitrary backend errors', async () => {
  const safeReason = 'Workspace files or Git state changed since the checkpoint. Review the changes or start a fresh run.'
  runsApi.PreviewControl.mockResolvedValueOnce({
    action: 'rerun',
    allowed: false,
    reason: safeReason,
    sequence: 12,
  })

  render(
    <ExecutionControls
      detail={makeDetail({
        nextStep: 0,
        steps: [
          { position: 0, stepId: 'plan', kind: 'command', disabled: false, status: Status.Failed, attempts: [] },
          { position: 1, stepId: 'approve', kind: 'approval', target: 'summary', disabled: false, status: Status.Pending, attempts: [] },
          { position: 2, stepId: 'summary', kind: 'command', disabled: false, status: Status.Pending, attempts: [] },
        ],
      })}
      onRunChanged={vi.fn()}
      onOpenRun={vi.fn()}
    />,
  )

  fireEvent.click(screen.getByRole('button', { name: 'Rerun from plan' }))
  const confirmPanel = await screen.findByRole('region', { name: 'Confirm execution action' })
  within(confirmPanel).getByText(safeReason)
  expect((within(confirmPanel).getByRole('button', { name: 'Confirm' }) as HTMLButtonElement).disabled).toBe(true)

  // Confirming retry when workspace changes mid-flight surfaces the safe reason.
  runsApi.PreviewControl.mockResolvedValueOnce({
    action: 'retry',
    allowed: true,
    summary: 'Retry failed step plan in place.',
    sequence: 12,
  })
  runsApi.RetryStep.mockRejectedValueOnce(new Error(safeReason))

  fireEvent.click(screen.getByRole('button', { name: 'Retry plan' }))
  const retryPanel = await screen.findByRole('region', { name: 'Confirm execution action' })
  fireEvent.click(within(retryPanel).getByRole('button', { name: 'Confirm' }))
  await screen.findByText(`Action could not be applied: ${safeReason}`)

  // Arbitrary backend diagnostics remain hidden behind the safe fallback.
  runsApi.RetryStep.mockRejectedValueOnce(new Error('/Users/alice/secret-token failure'))
  fireEvent.click(within(retryPanel).getByRole('button', { name: 'Confirm' }))
  const alert = await screen.findByRole('alert')
  expect(alert.textContent).toBe('Action could not be applied. Refresh the run state and try again.')
  expect(alert.textContent).not.toContain('/Users/alice')
  expect(alert.textContent).not.toContain('secret-token')
})
