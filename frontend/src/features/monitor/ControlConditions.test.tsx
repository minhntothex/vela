import { cleanup, fireEvent, render, screen } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import { Status, type RunDetail, type StepDetail } from '../../bindings/github.com/minhntothex/vela/internal/storage/models'
import { ExecutionControls } from './ExecutionControls'
import { ResolvedInputsPanel } from './ResolvedInputsPanel'

const runs = vi.hoisted(() => ({
  CancelActiveRun: vi.fn(), PauseRun: vi.fn(), PreviewControl: vi.fn(), RerunFromStep: vi.fn(),
  ResumeRun: vi.fn(), RetryStep: vi.fn(), RunAgain: vi.fn(), SkipStep: vi.fn(),
}))
vi.mock('../../bindings/github.com/minhntothex/vela/internal/app/runs', () => runs)
const executions = vi.hoisted(() => ({ GetResolvedStepInputs: vi.fn() }))
vi.mock('../../bindings/github.com/minhntothex/vela/internal/app/executions', () => executions)

const literal = 'zq-compared-literal'

function step(stepId: string, position: number, status = Status.Completed): StepDetail {
  return { stepId, position, kind: 'command', disabled: false, status, attempts: [] }
}

function detail(status: Status): RunDetail {
  return {
    runId: 'run', workflowId: 'wf', workflowVersionId: 'v', workflowName: 'Conditions', status, nextStep: 1,
    lastSequence: 3, startedAt: '', updatedAt: '', inputs: {}, approvals: [], pendingPermissions: [],
    steps: [step('intake', 0, Status.Skipped), step('checklist', 1), step('scan', 2), step('publish', 3)],
  }
}

const plan = {
  allowed: true, summary: 'Plan', sequence: 3,
  reusedSteps: ['setup'],
  stepsToRun: ['checklist', 'scan', 'publish'],
  invalidatedSteps: ['scan'],
  mayBeSkipped: ['scan'],
  skippedByCondition: ['intake'],
  // The client type has no compared value. Inject one to prove the controls ignore unknown fields.
  bypasses: [{ gateId: 'confirm', targetId: 'publish', certain: false, tests: [{ ref: 'inputs.ticket', test: 'equals', value: literal }] }],
}

beforeEach(() => {
  vi.resetAllMocks()
  runs.PreviewControl.mockResolvedValue(plan)
})
afterEach(cleanup)

const controls = (status: Status, selected = 'intake') =>
  render(<ExecutionControls detail={detail(status)} selectedStep={detail(status).steps!.find(s => s.stepId === selected)}
    onRunChanged={() => {}} onOpenRun={() => {}} />)

test.each([
  ['resume', Status.Paused, 'Resume'],
  ['retry', Status.Failed, 'Retry checklist'],
  ['rerun', Status.Completed, 'Rerun from intake'],
  ['run_again', Status.Completed, 'Run again'],
])('lists skips and bypasses before confirming %s', async (action, status, button) => {
  controls(status)
  fireEvent.click(screen.getByRole('button', { name: button }))
  const region = await screen.findByRole('region', { name: 'Confirm execution action' })

  expect(runs.PreviewControl).toHaveBeenCalledWith(expect.objectContaining({ action }))
  expect([...region.querySelectorAll('dl > div')].map(row => [...row.children].map(cell => cell.textContent).join(': '))).toEqual([
    'Reused steps: setup',
    'Steps that will run: checklist, publish',
    'Steps that may be skipped: scan',
    'Steps skipped by a condition: intake',
    'Invalidated results: scan',
  ])
  expect(screen.getByRole('group', { name: 'Approval bypass warning' }).textContent)
    .toContain('Approval confirm may not be asked before step publish. Depends on inputs.ticket (test: equals).')
  expect(document.body.innerHTML).not.toContain(literal)
  expect(runs.ResumeRun).not.toHaveBeenCalled()
})

test('names the rerun start step even when its condition skips it', async () => {
  controls(Status.Completed)
  fireEvent.click(screen.getByRole('button', { name: 'Rerun from intake' }))
  await screen.findByText('Rerun from intake', { selector: 'strong' })
})

test.each([
  'Another step\'s condition reads this step\'s output, so it cannot be skipped.',
  'Steps protected by an approval cannot be retried, even when a condition skipped that approval. Start a linked rerun.',
])('shows the safe refusal: %s', async reason => {
  runs.RetryStep.mockRejectedValue(new Error(JSON.stringify({ message: reason })))
  controls(Status.Failed)
  fireEvent.click(screen.getByRole('button', { name: 'Retry checklist' }))
  fireEvent.click(await screen.findByRole('button', { name: 'Confirm' }))
  expect((await screen.findByRole('alert')).textContent).toBe(`Action could not be applied: ${reason}`)
})

test('resolved inputs say a step was skipped by a condition and show the note', async () => {
  executions.GetResolvedStepInputs.mockResolvedValue({ runId: 'run', stepId: 'intake', kind: 'agent', inputs: {}, skippedByCondition: true })
  const run = detail(Status.Completed)
  const view = render(<ResolvedInputsPanel detail={run} step={run.steps![0]} refreshKey={3} />)
  await screen.findByText('Skipped by a condition. Its inputs were not resolved.')

  executions.GetResolvedStepInputs.mockResolvedValue({ runId: 'run', stepId: 'checklist', kind: 'agent', inputs: {}, note: 'The resolved prompt is blank. Add text or fill in its inputs.' })
  view.rerender(<ResolvedInputsPanel detail={run} step={run.steps![1]} refreshKey={3} />)
  await screen.findByText('The resolved prompt is blank. Add text or fill in its inputs.')
  expect(screen.queryByText(/Skipped by a condition/)).toBeNull()
})
