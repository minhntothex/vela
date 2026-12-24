import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import {
  ConditionOutcome,
  Status,
  type ArtifactSummary,
  type RunDetail,
  type StepDetail,
} from '../../bindings/github.com/minhntothex/vela/internal/storage/models'
import { LiveMonitor } from './LiveMonitor'

vi.mock('@wailsio/runtime', () => ({ Events: { On: () => () => {} } }))

const runs = vi.hoisted(() => ({
  PermissionInteractions: vi.fn(), CancelActiveRun: vi.fn(), PauseRun: vi.fn(), PreviewControl: vi.fn(),
  RerunFromStep: vi.fn(), ResumeRun: vi.fn(), RetryStep: vi.fn(), RunAgain: vi.fn(), SkipStep: vi.fn(),
  ContinuePastLimit: vi.fn(),
}))
vi.mock('../../bindings/github.com/minhntothex/vela/internal/app/runs', () => runs)

const api = vi.hoisted(() => ({
  GetRunSnapshot: vi.fn(), ReplayRunEvents: vi.fn(), ReadAttemptLogs: vi.fn(), SaveAttemptLogs: vi.fn(),
  SaveArtifact: vi.fn(), PreviewArtifact: vi.fn(), GetResolvedStepInputs: vi.fn(),
}))
vi.mock('../../bindings/github.com/minhntothex/vela/internal/app/executions', () => api)

const generated = 'steps.review.outputs.verdict.content'
const passed = { status: Status.Skipped, skipReason: 'loop_passed' }

function artifact(stepId: string, name: string, source: string): ArtifactSummary {
  return { runId: 'run', stepId, attemptId: 'att', name, source, filename: name + '.md', size: 7, sha256: 'a'.repeat(64) }
}

function completed(stepId: string, artifacts: ArtifactSummary[] = []): Partial<StepDetail> {
  return { status: Status.Completed, attempts: [{ id: 'att', number: 1, status: Status.Completed,
    startedAt: '2026-01-01T10:00:00Z', finishedAt: '2026-01-01T10:00:05Z', artifacts }] }
}

function step(sourceId: string, round: number, overrides: Partial<StepDetail> = {}): StepDetail {
  const stepId = round > 1 ? `${sourceId}-r${round}` : sourceId
  return { stepId, sourceId, loop: 'fix_rounds', round, position: 0, kind: 'agent', agent: 'codex', disabled: false,
    ...completed(stepId), ...(round > 1 ? { generatedResults: [{ ref: generated, test: 'equals', match: true }] } : {}),
    ...overrides } as StepDetail
}

const skipped = (sourceId: string, round: number) => step(sourceId, round, { ...passed, attempts: [] })

const record = (overrides: Partial<StepDetail> = {}): StepDetail => ({ stepId: 'fix_rounds-limit', loop: 'fix_rounds',
  limit: true, position: 0, kind: 'loop_limit', disabled: false, status: Status.Pending, attempts: [], ...overrides })

const after = (status: Status): StepDetail => ({ stepId: 'after', sourceId: 'after', position: 0, kind: 'command',
  disabled: false, status, attempts: [] })

function run(steps: StepDetail[], overrides: Partial<RunDetail> = {}): RunDetail {
  return { runId: 'run', workflowId: 'wf', workflowVersionId: 'v', workflowName: 'Loops', status: Status.Completed,
    nextStep: steps.length, lastSequence: 9, startedAt: '2026-01-01T10:00:00Z', updatedAt: '2026-01-01T10:01:00Z',
    inputs: {}, steps, approvals: [], pendingPermissions: [], ...overrides }
}

// Round 2 passed; its lint step was skipped by the user's own condition.
const passedRun = () => run([
  step('fix', 1), step('lint', 1), step('review', 1),
  step('fix', 2), step('lint', 2, { status: Status.Skipped, attempts: [], skipReason: 'condition', conditionDecision: {
    outcome: ConditionOutcome.ConditionOwnFalse, results: [{ ref: 'inputs.lint', test: 'present', match: false }] } }),
  step('review', 2),
  skipped('fix', 3), skipped('lint', 3), skipped('review', 3),
  record(passed),
  after(Status.Completed),
])

const limitRun = (overrides: Partial<RunDetail> = {}) => run([
  step('fix', 1), step('review', 1),
  step('fix', 2), step('review', 2, completed('review-r2', [
    artifact('review-r2', 'report', 'final_response'), artifact('review-r2', 'verdict', 'final_line')])),
  record(),
  after(Status.Pending),
], { status: Status.Paused, nextStep: 4, limitReached: true, ...overrides })

beforeEach(() => {
  window.sessionStorage.clear()
  vi.resetAllMocks()
  runs.PermissionInteractions.mockResolvedValue([])
  api.ReplayRunEvents.mockResolvedValue({ runId: 'run', events: [], lastSequence: 9, hasMore: false })
  api.ReadAttemptLogs.mockResolvedValue({ entries: [], startOffset: 0, endOffset: 0, nextCursor: 0, totalBytes: 0, hasOlder: false, hasMore: false })
  api.PreviewArtifact.mockImplementation(async ({ name }: { name: string }) =>
    ({ content: name === 'verdict' ? 'CHANGES' : 'Two findings remain.', format: 'text', binary: false, truncated: false }))
  api.GetResolvedStepInputs.mockResolvedValue({ inputs: {}, pending: [] })
  api.SaveAttemptLogs.mockResolvedValue({ cancelled: true, filename: '', bytes: 0 })
})
afterEach(cleanup)

async function open(detail: RunDetail) {
  api.GetRunSnapshot.mockResolvedValue(detail)
  render(<LiveMonitor runId="run" onBack={() => {}} />)
  return screen.findByRole('list', { name: 'Execution steps' })
}

const buttonNames = (list: HTMLElement) =>
  within(list).getAllByRole('button').map(button => button.querySelector('strong')!.textContent)

test('groups loop steps by round and collapses the rounds that were not needed', async () => {
  const list = await open(passedRun())
  within(list).getByText('Loop fix_rounds · Round 1 of 3')
  within(list).getByText('Loop fix_rounds · Round 2 of 3')
  expect(within(list).queryByText('Loop fix_rounds · Round 3 of 3')).toBeNull()
  within(list).getByText('Round 3 was not needed: a round passed.')
  within(list).getByText('Passed in round 2')
  expect(buttonNames(list)).toEqual(['fix · round 1', 'lint · round 1', 'review · round 1',
    'fix · round 2', 'lint · round 2', 'review · round 2', 'after'])
  // The limit record is neither counted nor selectable.
  screen.getByText('6 of 10 steps completed · 4 skipped')
  expect(screen.getByRole('progressbar', { name: 'Step progress' }).children).toHaveLength(10)

  fireEvent.click(within(list).getByRole('button', { name: /lint · round 2/ }))
  screen.getByText('Its condition was not met. Failed check: inputs.lint (test: present).')
  expect(document.body.textContent).not.toContain(generated)

  // Arrow keys cross the lines that are not buttons.
  const last = within(list).getByRole('button', { name: /review · round 2/ })
  fireEvent.click(last)
  fireEvent.keyDown(last, { key: 'ArrowDown' })
  expect(within(list).getByRole('button', { name: /after/ }).getAttribute('aria-current')).toBe('step')

  // The narrow layout has the same lines.
  const select = screen.getByLabelText('Selected step')
  expect((within(select).getByText('Round 3 was not needed: a round passed.') as HTMLOptionElement).disabled).toBe(true)
  within(select).getByText('Loop fix_rounds result: Passed in round 2')
})

test('ten rounds that were not needed stay one line', async () => {
  const later = Array.from({ length: 9 }, (_, i) => skipped('fix', i + 2))
  // A selection saved in a collapsed round falls back to a step that is shown.
  window.sessionStorage.setItem('vela:monitor:selection:run', JSON.stringify({ stepId: 'fix-r5' }))
  const list = await open(run([step('fix', 1), ...later, record(passed)]))
  within(list).getByText('Rounds 2 to 10 were not needed: a round passed.')
  expect(buttonNames(list)).toEqual(['fix · round 1'])
  expect(within(list).getByRole('button').getAttribute('tabindex')).toBe('0')
})

test('log, export, resolved inputs and artifacts follow a step of a later round', async () => {
  const list = await open(passedRun())
  fireEvent.click(within(list).getByRole('button', { name: /review · round 2/ }))
  screen.getByRole('heading', { name: 'review · round 2' })
  await waitFor(() => expect(api.ReadAttemptLogs).toHaveBeenLastCalledWith(expect.objectContaining({ stepId: 'review-r2' })))
  fireEvent.click(await screen.findByRole('button', { name: 'Export' }))
  await waitFor(() => expect(api.SaveAttemptLogs).toHaveBeenCalledWith(expect.objectContaining({ stepId: 'review-r2' })))
  fireEvent.click(screen.getByRole('tab', { name: 'Resolved inputs' }))
  await waitFor(() => expect(api.GetResolvedStepInputs).toHaveBeenCalledWith('run', 'review-r2'))
})

test('a run at its limit shows the last verdict and report and offers only continue or cancel', async () => {
  runs.PreviewControl.mockResolvedValue({ allowed: true, summary: 'Continue with the last result and resume the run.',
    sequence: 9, reusedSteps: ['fix', 'review', 'fix-r2', 'review-r2'], stepsToRun: ['after'] })
  runs.ContinuePastLimit.mockResolvedValue({ id: 'run' })
  const list = await open(limitRun())

  screen.getByText('Loop fix_rounds used all 2 rounds')
  await screen.findByText('CHANGES')
  screen.getByText(/Do not edit workspace files by hand now: that prevents continuing\./)
  await within(await screen.findByRole('region', { name: 'Artifact preview' })).findByText('Two findings remain.')
  expect(within(list).getByRole('button', { name: /review · round 2/ }).getAttribute('aria-current')).toBe('step')
  within(list).getByText('Rounds used up · Waiting for your decision')
  screen.getByText('Current step: fix_rounds result')

  const controls = screen.getByRole('toolbar', { name: 'Execution controls' })
  expect(within(controls).getAllByRole('button').map(button => button.textContent))
    .toEqual(['Continue with last result', 'Cancel run'])

  fireEvent.click(within(controls).getByRole('button', { name: 'Continue with last result' }))
  const confirm = await screen.findByRole('region', { name: 'Confirm execution action' })
  expect(runs.PreviewControl).toHaveBeenCalledWith({ runId: 'run', action: 'continue_limit', stepId: 'fix_rounds-limit' })
  within(confirm).getByText('fix · round 1, review · round 1, fix · round 2, review · round 2')
  fireEvent.click(within(confirm).getByRole('button', { name: 'Confirm' }))
  await waitFor(() => expect(runs.ContinuePastLimit).toHaveBeenCalledWith({ runId: 'run', stepId: 'fix_rounds-limit', sequence: 9 }))
  expect(runs.ResumeRun).not.toHaveBeenCalled()
})

test('a refused continue shows the fixed reason and reloads the run', async () => {
  const reason = 'The loop is not waiting at its limit. Refresh the run.'
  runs.PreviewControl.mockResolvedValue({ allowed: true, summary: 'Plan', sequence: 9 })
  runs.ContinuePastLimit.mockRejectedValue(new Error(JSON.stringify({ message: reason })))
  await open(limitRun())
  const loads = api.GetRunSnapshot.mock.calls.length
  fireEvent.click(screen.getByRole('button', { name: 'Continue with last result' }))
  fireEvent.click(await screen.findByRole('button', { name: 'Confirm' }))
  await screen.findByText('Action could not be applied: ' + reason)
  await waitFor(() => expect(api.GetRunSnapshot.mock.calls.length).toBeGreaterThan(loads))
})

test('a pause at the record with rounds left to use is an ordinary pause', async () => {
  await open(limitRun({ limitReached: false }))
  const controls = screen.getByRole('toolbar', { name: 'Execution controls' })
  expect(within(controls).getAllByRole('button').map(button => button.textContent)).toEqual(['Resume', 'Cancel'])
  expect(screen.queryByText(/used all/)).toBeNull()
})

test('a limit with no verdict file says the verdict is unavailable', async () => {
  const detail = limitRun()
  detail.steps![3].attempts![0].artifacts = []
  await open(detail)
  await screen.findByText('unavailable')
  expect(screen.queryByText('Loading…')).toBeNull()
})

test('a run cancelled at its limit reports no failed step', async () => {
  const detail = limitRun({ status: Status.Cancelled, limitReached: false })
  detail.steps![4] = record({ status: Status.Cancelled })
  const list = await open(detail)
  within(list).getByText('No result · Run cancelled')
  screen.getByText('Current step: fix_rounds result')
  expect(screen.queryByText(/Run failed at step/)).toBeNull()
  expect(screen.queryByRole('button', { name: /^(Retry|Skip|Resume)/ })).toBeNull()
})

test('a rerun after a passed loop does not blame unneeded rounds on a condition', async () => {
  runs.PreviewControl.mockResolvedValue({ allowed: true, summary: 'Plan', sequence: 9, stepsToRun: ['after'],
    skippedByCondition: ['lint-r2', 'fix-r3', 'lint-r3', 'review-r3', 'fix_rounds-limit'] })
  const list = await open(passedRun())
  fireEvent.click(within(list).getByRole('button', { name: /after/ }))
  fireEvent.click(screen.getByRole('button', { name: 'Rerun from after' }))
  const confirm = await screen.findByRole('region', { name: 'Confirm execution action' })
  const row = (term: string) => within(confirm).getByText(term).nextElementSibling!.textContent
  // Round 2 ran, so its lint step was left out by the user's own condition.
  expect(row('Steps skipped by a condition')).toBe('lint · round 2')
  expect(row('Later-round steps that will not run')).toBe('fix · round 3, lint · round 3, review · round 3')
})

test('rerun and run again say which models and efforts they keep, by source step', async () => {
  runs.PreviewControl.mockResolvedValue({ allowed: true, summary: 'Plan', sequence: 9, stepsToRun: ['after'],
    modelChoices: { fix: { model: 'opus', effort: '' }, review: { model: '', effort: 'max' } } })
  const list = await open(passedRun())
  fireEvent.click(within(list).getByRole('button', { name: /after/ }))
  for (const action of ['Rerun from after', 'Run again']) {
    fireEvent.click(screen.getByRole('button', { name: action }))
    const confirm = await screen.findByRole('region', { name: 'Confirm execution action' })
    const kept = within(confirm).getByText('Model and effort kept from this run').nextElementSibling!
    // A loop step is named once, not by its first round.
    expect([...kept.children].map(item => item.textContent))
      .toEqual(['fix · Model: opus · Effort: CLI default', 'review · Model: CLI default · Effort: max'])
    fireEvent.click(within(confirm).getByRole('button', { name: 'Dismiss' }))
  }
  runs.PreviewControl.mockResolvedValue({ allowed: true, summary: 'Plan', sequence: 9 })
  fireEvent.click(screen.getByRole('button', { name: 'Run again' }))
  await screen.findByRole('region', { name: 'Confirm execution action' })
  expect(screen.queryByText('Model and effort kept from this run')).toBeNull()
})

test('a run that was continued says so', async () => {
  const detail = limitRun({ status: Status.Completed, nextStep: 6, limitReached: false })
  detail.steps![4] = record({ status: Status.Completed })
  detail.steps![5] = after(Status.Completed)
  const list = await open(detail)
  within(list).getByText('Rounds used up · Continued with the last result')
  expect(screen.queryByRole('button', { name: /Rerun from fix_rounds/ })).toBeNull()
})

test('focus returns to the control after a dismissed confirmation, and to the toolbar after a confirmed one', async () => {
  runs.PreviewControl.mockResolvedValue({ allowed: true, summary: 'Plan', sequence: 9 })
  runs.ContinuePastLimit.mockResolvedValue({ id: 'run' })
  await open(limitRun())
  // A keyboard press: the control has focus when it is used.
  const press = (button: HTMLElement) => { button.focus(); fireEvent.click(button) }
  const controls = screen.getByRole('toolbar', { name: 'Execution controls' })
  const opener = within(controls).getByRole('button', { name: 'Continue with last result' })
  const confirmation = () => screen.findByRole('region', { name: 'Confirm execution action' })
  for (const close of ['Dismiss', 'Cancel']) {
    press(opener)
    press(within(await confirmation()).getByRole('button', { name: close }))
    expect(document.activeElement).toBe(opener)
  }
  // Opened by a click that focused nothing, closed from the keyboard.
  opener.blur()
  fireEvent.click(opener)
  press(within(await confirmation()).getByRole('button', { name: 'Cancel' }))
  expect(document.activeElement).toBe(controls)
  press(opener)
  press(within(await confirmation()).getByRole('button', { name: 'Confirm' }))
  await waitFor(() => expect(document.activeElement).toBe(controls))
})
