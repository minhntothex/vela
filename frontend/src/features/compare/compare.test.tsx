import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import {
  ComparisonMatch, ComparisonProfile, ComparisonReason, ComparisonResult, LineOp,
  type ComparedItem, type ComparisonStep, type ComparisonStepSide, type RunComparison, type StepComparison,
} from '../../bindings/github.com/minhntothex/vela/internal/app/models'
import { Status, type RunSummary } from '../../bindings/github.com/minhntothex/vela/internal/storage/models'
import { CompareButton } from './CompareButton'
import { ComparePage } from './ComparePage'
import { LineView } from './LineView'

vi.mock('@wailsio/runtime', () => ({ Events: { On: () => () => {} } }))
const api = vi.hoisted(() => ({ CompareRuns: vi.fn(), CompareStep: vi.fn(), ListRuns: vi.fn() }))
vi.mock('../../bindings/github.com/minhntothex/vela/internal/app/executions', () => api)

beforeEach(() => { window.history.replaceState(null, '', '#/'); vi.resetAllMocks() })
afterEach(cleanup)

const attempt = (number: number) => ({ id: 'att' + number, number, status: Status.Completed, durationMs: number * 1000 })
const side = (overrides: Partial<ComparisonStepSide> = {}): ComparisonStepSide => ({
  stepId: 'write', status: Status.Completed, reused: false, attempts: [attempt(1)],
  agent: { agent: 'codex', profile: ComparisonProfile.ProfileCLIDefault }, ...overrides,
})
const step = (overrides: Partial<ComparisonStep> = {}): ComparisonStep => ({
  kind: 'agent', match: ComparisonMatch.MatchBoth, sourceId: 'write', earlier: side(), later: side(), ...overrides,
})
const comparison = (steps: ComparisonStep[], status = Status.Completed): RunComparison => {
  const run = { workflowName: 'Review', workflowVersionId: 'version-1', status, startedAt: '2026-01-01T10:00:00Z', elapsedMs: 61_000 }
  return { earlier: { ...run, runId: 'a' }, later: { ...run, runId: 'b' }, sameVersion: true, inputs: [], steps }
}
const item = (result: ComparisonResult, text: string, overrides: Partial<ComparedItem> = {}): ComparedItem => ({
  match: ComparisonMatch.MatchBoth, comparison: { result },
  lines: [{ op: LineOp.LineRemoved, lines: [text + ' before'] }, { op: LineOp.LineAdded, lines: [text + ' after'] }], ...overrides,
})
const content = (overrides: Partial<StepComparison> = {}): StepComparison =>
  ({ earlierRunId: 'a', laterRunId: 'b', step: step(), args: [], outputs: [], ...overrides })

async function openStep(rows = [step()]) {
  api.CompareRuns.mockResolvedValue(comparison(rows))
  render(<ComparePage earlier="a" later="b" />)
  fireEvent.click(await screen.findByRole('button', { name: /^write/ }))
}

const run = (runId: string, hour: number): RunSummary =>
  ({ runId, workflowId: 'wf', status: Status.Completed, startedAt: `2026-01-01T${hour}:00:00Z` }) as RunSummary

async function choose(name: RegExp) {
  fireEvent.click(screen.getByRole('button', { name: 'Compare' }))
  fireEvent.click(await screen.findByRole('button', { name }))
}

test('the menu lists the other runs, the parent first, and puts the run that started first on the left', async () => {
  // Newest first. The last two started at the same time.
  api.ListRuns.mockResolvedValue({ items: [run('new', 12), run('mid', 11), run('twin', 11), run('old', 10)] })
  render(<CompareButton runId="mid" workflowId="wf" parentRunId="old" />)

  fireEvent.click(screen.getByRole('button', { name: 'Compare' }))
  const menu = await screen.findByRole('dialog', { name: 'Runs' })
  await within(menu).findAllByRole('listitem')
  expect(within(menu).getAllByRole('listitem').map(row => row.querySelector('small')!.textContent))
    .toEqual(['old · Parent run', 'new', 'twin'])
  expect(api.ListRuns).toHaveBeenCalledWith(expect.objectContaining({ workflowId: 'wf', limit: 200 }))
  // The second line is searched when no name matches.
  fireEvent.change(within(menu).getByRole('searchbox'), { target: { value: 'parent' } })
  expect(within(menu).getAllByRole('listitem')).toHaveLength(1)
  fireEvent.keyDown(within(menu).getByRole('searchbox'), { key: 'Enter' })
  expect(window.location.hash).toBe('#/compare/old..mid')

  await choose(/new/)
  expect(window.location.hash).toBe('#/compare/mid..new')
  await choose(/twin/)
  expect(window.location.hash).toBe('#/compare/twin..mid')
})

test('the menu says so when there is no other run', async () => {
  api.ListRuns.mockResolvedValue({ items: [run('mid', 11)] })
  render(<CompareButton runId="mid" workflowId="wf" />)
  fireEvent.click(screen.getByRole('button', { name: 'Compare' }))
  expect(await screen.findByText('No other runs of this workflow.')).toBeTruthy()
})

test('a step in one run only says which', async () => {
  api.CompareRuns.mockResolvedValue(comparison([
    step({ sourceId: 'gone', match: ComparisonMatch.MatchOnlyEarlier, earlier: side({ stepId: 'gone' }), later: null }),
    step({ sourceId: 'new', match: ComparisonMatch.MatchOnlyLater, earlier: null, later: side({ stepId: 'new' }) }),
  ]))
  render(<ComparePage earlier="a" later="b" />)
  expect((await screen.findByRole('button', { name: /^gone/ })).textContent).toContain('Only in the earlier run')
  expect(screen.getByRole('button', { name: /^new/ }).textContent).toContain('Only in the later run')
  // Both runs are finished.
  expect(screen.queryByRole('button', { name: 'Refresh' })).toBeNull()
})

test('a loop reads as waiting only where its last round ran through', async () => {
  const round = (n: number, later: Status = Status.Completed) =>
    step({ sourceId: 'fix', loop: 'fix_rounds', round: n, earlier: side({ stepId: 'fix' + n }), later: side({ stepId: 'fix' + n, status: later }) })
  const record = side({ stepId: 'fix_rounds-limit', status: Status.Pending, attempts: [] })
  api.CompareRuns.mockResolvedValue(comparison([
    round(1), round(2, Status.Pending),
    step({ kind: 'loop_limit', loop: 'fix_rounds', limit: true, sourceId: '', earlier: record, later: record }),
  ], Status.Paused))
  render(<ComparePage earlier="a" later="b" />)
  expect((await screen.findByRole('button', { name: /^fix_rounds result/ })).textContent)
    .toMatch(/Earlier run: Rounds used up · Waiting for your decision.*Later run: No result yet/)
})

test('a result that cannot be told, a hidden one and one from a newer backend never read Same', async () => {
  api.CompareStep.mockResolvedValue(content({
    prompt: item(ComparisonResult.ComparisonUnknown, '', {
      lines: null, comparison: { result: ComparisonResult.ComparisonUnknown, earlierReason: ComparisonReason.ReasonFileUnavailable }, laterText: 'the later prompt',
    }),
    outputs: [
      item(ComparisonResult.ComparisonHidden, '', { name: 'secret', lines: [{ op: LineOp.LineSame, lines: ['***'] }] }),
      item('later-kind' as ComparisonResult, 'x', { name: 'newer' }),
    ],
  }))
  await openStep()
  expect(await screen.findByText('Earlier run: A file it needs is gone or has changed.')).toBeTruthy()
  expect(screen.getByText('the later prompt')).toBeTruthy()
  expect(screen.getByText('Different, but only in removed secrets or beyond the shown part')).toBeTruthy()
  expect(screen.getAllByText('Cannot be compared')).toHaveLength(2)
  expect(screen.queryByText('***')).toBeNull()
  fireEvent.click(screen.getByRole('button', { name: 'Show content of Output secret' }))
  expect(screen.getByText('***')).toBeTruthy()
  expect(screen.queryAllByText('Same')).toHaveLength(0)
})

test('a failed read of a step offers to try again', async () => {
  api.CompareStep.mockRejectedValueOnce(new Error('nope')).mockResolvedValue(content({ prompt: item(ComparisonResult.ComparisonDifferent, 'prompt') }))
  await openStep()
  expect(await screen.findByText('Could not load this step.')).toBeTruthy()
  fireEvent.click(screen.getByRole('button', { name: 'Try again' }))
  expect(await screen.findByText('prompt after')).toBeTruthy()
  // Closing keeps the answer.
  const row = screen.getByRole('button', { name: /^write/ })
  fireEvent.click(row)
  fireEvent.click(row)
  expect(api.CompareStep).toHaveBeenCalledTimes(2)
})

test('an answer for the attempt that was chosen before is ignored', async () => {
  let answer!: (value: StepComparison) => void
  api.CompareStep.mockReturnValueOnce(new Promise(resolve => { answer = resolve }))
    .mockResolvedValue(content({ prompt: item(ComparisonResult.ComparisonDifferent, 'first attempt') }))
  await openStep([step({ later: side({ attempts: [attempt(1), attempt(2)] }) })])
  expect(api.CompareStep).toHaveBeenLastCalledWith(expect.objectContaining({ earlierAttemptId: 'att1', laterAttemptId: 'att2' }))

  fireEvent.change(screen.getByRole('combobox', { name: 'Later run attempt of write' }), { target: { value: 'att1' } })
  expect(api.CompareStep).toHaveBeenLastCalledWith(expect.objectContaining({ laterAttemptId: 'att1' }))
  expect(await screen.findByText('first attempt after')).toBeTruthy()
  await act(async () => answer(content({ prompt: item(ComparisonResult.ComparisonDifferent, 'last attempt') })))
  expect(screen.queryByText('last attempt after')).toBeNull()
  expect(screen.getByText('first attempt after')).toBeTruthy()
})

test('Refresh is there while a run can still change, and reads the open step again', async () => {
  api.CompareRuns.mockResolvedValueOnce(comparison([step()], Status.Running)).mockResolvedValue(comparison([step()]))
  api.CompareStep.mockResolvedValueOnce(content({ prompt: item(ComparisonResult.ComparisonDifferent, 'old') }))
    .mockResolvedValue(content({ prompt: item(ComparisonResult.ComparisonDifferent, 'new') }))
  render(<ComparePage earlier="a" later="b" />)
  fireEvent.click(await screen.findByRole('button', { name: /^write/ }))
  expect(await screen.findByText('old after')).toBeTruthy()

  const refresh = screen.getByRole('button', { name: 'Refresh' })
  refresh.focus()
  fireEvent.click(refresh)
  expect(await screen.findByText('new after')).toBeTruthy()
  await waitFor(() => expect(screen.queryByRole('button', { name: 'Refresh' })).toBeNull())
  expect(document.activeElement).toBe(screen.getByRole('button', { name: '← Executions' }))
})

test('long parts fold, long changes come 500 lines at a time, and focus follows', () => {
  const lines = (word: string, n: number) => Array.from({ length: n }, (_, i) => `${word} ${i}\n`)
  render(<LineView blocks={[{ op: 'same', lines: lines('same', 20) }, { op: 'added', lines: lines('added', 1200) }]} />)
  expect(screen.queryByText('same 0')).toBeNull()
  expect(screen.getByText('same 19')).toBeTruthy()
  expect(screen.getByText('Added')).toBeTruthy()
  expect(screen.queryByText('added 500')).toBeNull()

  const fold = screen.getByRole('button', { name: 'Show 17 unchanged lines' })
  fold.focus()
  fireEvent.click(fold)
  expect(document.activeElement!.textContent).toBe('same 0')

  const more = screen.getByRole('button', { name: 'Show next 500 lines' })
  more.focus()
  fireEvent.click(more)
  expect(screen.getByText('added 999')).toBeTruthy()
  expect(screen.queryByText('added 1000')).toBeNull()
  // The button stays while lines are left.
  expect(document.activeElement).toBe(more)
  fireEvent.click(more)
  expect(screen.getByText('added 1199')).toBeTruthy()
  expect(document.activeElement!.textContent).toBe('added 1000')
})

test('a diff of very many parts stops until more is asked for', () => {
  const blocks = Array.from({ length: 3000 }, (_, i) => ({ op: i % 2 ? 'added' : 'same', lines: [`line ${i}\n`] }))
  render(<LineView blocks={blocks} />)
  expect(screen.queryByText('line 2000')).toBeNull()
  const more = screen.getByRole('button', { name: 'Show more lines' })
  more.focus()
  fireEvent.click(more)
  expect(screen.getByText('line 2499')).toBeTruthy()
  expect(screen.queryByText('line 2500')).toBeNull()
})

test('a CRLF ending and a missing final newline are told in words', () => {
  render(<LineView whole blocks={[{ op: 'removed', lines: ['a\r\n'] }, { op: 'added', lines: ['a'] }]} />)
  expect(screen.getByText('CRLF')).toBeTruthy()
  expect(screen.getByText('No newline at end')).toBeTruthy()
})
