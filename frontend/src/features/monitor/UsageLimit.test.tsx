import { act, cleanup, fireEvent, render, screen, within } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import { LimitKind } from '../../bindings/github.com/minhntothex/vela/internal/executor/models'
import { Status, type RunDetail, type RunSummary, type StepDetail, type UsageLimit } from '../../bindings/github.com/minhntothex/vela/internal/storage/models'
import { formatReset } from '../executions/runFormat'
import { RunList } from '../executions/RunRow'
import { LiveMonitor } from './LiveMonitor'
import { liveRunProgress } from './liveState'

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

const HOUR = 3_600_000

const step = (stepId: string, overrides: Partial<StepDetail> = {}): StepDetail => ({ stepId, position: 0, kind: 'agent',
  agent: 'codex', disabled: false, status: Status.Pending, attempts: [], ...overrides })

const failedAttempt = (reason: string) => [{ id: 'att', number: 1, status: Status.Failed, reason,
  startedAt: '2026-01-01T10:00:00Z', finishedAt: '2026-01-01T10:00:05Z', artifacts: [] }]

const limit = (overrides: Partial<UsageLimit> = {}): UsageLimit => ({ stepId: 'implement', agent: 'codex',
  kind: LimitKind.LimitUsage, resetsMs: Date.now() + 3 * HOUR, changedWorkspace: false, ...overrides })

function run(overrides: Partial<RunDetail> = {}, reason = 'Agent: Weekly limit reached'): RunDetail {
  return { runId: 'run', workflowId: 'wf', workflowVersionId: 'v', workflowName: 'Limit', status: Status.Paused,
    nextStep: 1, lastSequence: 9, startedAt: '2026-01-01T10:00:00Z', updatedAt: '2026-01-01T10:01:00Z', inputs: {},
    steps: [step('plan', { status: Status.Completed }), step('implement', { attempts: failedAttempt(reason) })],
    approvals: [], pendingPermissions: [], usageLimit: limit(), ...overrides }
}

// The approval in front of the limited step protects it, so the run has failed.
const protectedRun = () => run({ status: Status.Failed, nextStep: 2, steps: [
  step('plan', { status: Status.Completed }),
  step('confirm', { kind: 'approval', agent: undefined, target: 'implement', status: Status.Completed }),
  step('implement', { status: Status.Failed, attempts: failedAttempt('Agent: Weekly limit reached') }),
] })

beforeEach(() => {
  window.sessionStorage.clear()
  vi.resetAllMocks()
  runs.PermissionInteractions.mockResolvedValue([])
  api.ReplayRunEvents.mockResolvedValue({ runId: 'run', events: [], lastSequence: 9, hasMore: false })
  api.ReadAttemptLogs.mockResolvedValue({ entries: [], startOffset: 0, endOffset: 0, nextCursor: 0, totalBytes: 0, hasOlder: false, hasMore: false })
  api.GetResolvedStepInputs.mockResolvedValue({ inputs: {}, pending: [] })
})
afterEach(() => {
  cleanup()
  vi.useRealTimers()
})

// The panel's text, or null when the page has none.
async function open(detail: RunDetail) {
  api.GetRunSnapshot.mockResolvedValue(detail)
  render(<LiveMonitor runId="run" onBack={() => {}} />)
  await screen.findByRole('toolbar', { name: 'Execution controls' })
  return screen.queryByText('Usage limit reached', { selector: 'strong' })?.parentElement ?? null
}

test('the panel of a paused run names the step, the message, the reset time and the changed files', async () => {
  const message = 'Agent: ' + 'https://example.com/usage/'.repeat(20)
  const usageLimit = limit({ changedWorkspace: true })
  const panel = (await open(run({ usageLimit }, message)))!
  expect(panel.getAttribute('role')).toBe('status')
  within(panel).getByText('Codex stopped at step implement.')
  expect(within(panel).getByText(message).className).toContain('overflow-wrap')
  within(panel).getByText(`Resets ${formatReset(usageLimit.resetsMs!).at}, in 3 hr.`)
  within(panel).getByText('The attempt changed files, and those changes stay. Resume continues with them.')
  within(panel).getByText('Resume tries the step again, now or later.')
  // The buttons stay in the bar.
  expect(within(panel).queryByRole('button')).toBeNull()
  expect(panel.textContent).not.toContain('approval')
})

test('a passed reset time, no message and unchanged files', async () => {
  const usageLimit = limit({ agent: 'claude', resetsMs: Date.now() - HOUR })
  const panel = (await open(run({ usageLimit }, 'Usage limit reached')))!
  within(panel).getByText('Claude Code stopped at step implement.')
  within(panel).getByText(`The limit was due to reset on ${formatReset(usageLimit.resetsMs!).at}, so you can resume now.`)
  // Only the heading has the fixed text: there was no message to show.
  expect(within(panel).getAllByText('Usage limit reached')).toHaveLength(1)
  expect(panel.textContent).not.toContain('changed files')
})

test('credits say that waiting may not help, and an unknown time says so', async () => {
  const panel = (await open(run({ usageLimit: limit({ kind: LimitKind.LimitCredits, resetsMs: undefined }) })))!
  within(panel).getByText('The reset time is unknown.')
  within(panel).getByText('Waiting may not help. Add credits or raise the limit, then resume.')
  expect(panel.textContent).not.toContain('now or later')
})

test('a protected step needs its approval again, through the rerun the bar offers', async () => {
  const panel = (await open(protectedRun()))!
  within(panel).getByText('The step needs its approval again. Use Rerun from confirm.')
  screen.getByRole('button', { name: 'Rerun from confirm' })
  expect(panel.textContent).not.toContain('resume')
  expect(panel.textContent).not.toContain('Resume')

  // The bar's button follows the selected step.
  fireEvent.click(within(screen.getByRole('list', { name: 'Execution steps' })).getByRole('button', { name: /plan/ }))
  within(panel).getByText('The step needs its approval again. Select step implement, then use Rerun from confirm.')
  screen.getByRole('button', { name: 'Rerun from plan' })
})

// A resumed run can fail before its next attempt, and keeps the old limit.
test('a failed run without an approval claims neither an approval nor a resume', async () => {
  const usageLimit = limit({ resetsMs: Date.now() - HOUR, changedWorkspace: true })
  const panel = (await open(run({ status: Status.Failed, usageLimit })))!
  within(panel).getByText(`The limit was due to reset on ${formatReset(usageLimit.resetsMs!).at}.`)
  within(panel).getByText('The attempt changed files, and those changes stay.')
  expect(panel.textContent).not.toMatch(/resume|approval/i)
})

test('a run that goes on, or is at another step, has no panel', async () => {
  expect(await open(run({ status: Status.Running }))).toBeNull()
  cleanup()
  expect(await open(run({ nextStep: 0 }))).toBeNull()
})

test('the reset line moves on while the run waits', async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true })
  const panel = (await open(run({ usageLimit: limit({ resetsMs: Date.now() + 40_000 }) })))!
  within(panel).getByText(/, in 1 min\.$/)
  await act(() => vi.advanceTimersByTimeAsync(60_000))
  within(panel).getByText(/so you can resume now\.$/)
})

test.each([
  ['a time to come', () => Date.now() + 3 * HOUR, (at: string) => `The limit may still be active until ${at}. Resuming early is allowed.`],
  ['a passed time', () => Date.now() - HOUR, (at: string) => `The limit was due to reset on ${at}.`],
  ['an unknown time', () => undefined, () => 'The reset time is unknown.'],
])('the resume confirmation with %s', async (_, time, line) => {
  const resetsMs = time()
  runs.PreviewControl.mockResolvedValue({ action: 'resume', allowed: true, summary: 'Resume.', sequence: 9,
    needsFeedback: false, usageLimit: limit({ resetsMs }) })
  await open(run())
  fireEvent.click(screen.getByRole('button', { name: 'Resume' }))
  const confirm = await screen.findByRole('region', { name: 'Confirm execution action' })
  within(confirm).getByText(line(resetsMs ? formatReset(resetsMs).at : ''))
})

test('the reset time has its date, and counts minutes, hours and days', () => {
  const now = new Date(2026, 11, 25, 12, 0).getTime()
  const after = (ms: number) => formatReset(now + ms, now).left
  expect([after(0), after(-1), after(1), after(59 * 60_000), after(HOUR), after(47 * HOUR), after(6 * 24 * HOUR)])
    .toEqual(['', '', 'in 1 min', 'in 59 min', 'in 1 hr', 'in 47 hr', 'in 6 days'])
  // The hour reads as the machine writes it, with 12 or 24 hours.
  expect(formatReset(new Date(2026, 11, 25, 21, 5).getTime(), now).at).toMatch(/25.* at .*(21|9):05/)
})

test('lists say Usage limit under the status, quietly', () => {
  const summary = (runId: string, status: Status): RunSummary => ({ runId, workflowId: 'wf', workflowVersionId: 'v',
    workflowName: runId, status, completedSteps: 1, totalSteps: 2, lastSequence: 9, usageLimit: true,
    startedAt: '2026-01-01T10:00:00Z', updatedAt: '2026-01-01T10:01:00Z' })
  render(<RunList items={[summary('stopped', Status.Paused), summary('guarded', Status.Failed)]} empty="" onOpenRun={() => {}} />)
  const rows = within(screen.getByRole('list', { name: 'Runs' })).getAllByRole('listitem')
  for (const [i, state] of ['Paused', 'Failed'].entries()) {
    within(rows[i]).getByText(state)
    const note = within(rows[i]).getByText('Usage limit')
    expect(note.className).toContain('text-muted-foreground')
    // Not hidden in the narrow layout, and no tint of a row that waits for a decision.
    expect(note.closest('[class*="sr-only"]')).toBeNull()
    expect(rows[i].className).not.toContain('bg-warning')
  }
})

test('a paused run names the step it stopped at, not the last one', () => {
  const paused = run()
  paused.steps!.push(step('summary'))
  expect(liveRunProgress(paused).current?.stepId).toBe('implement')
})
