import { cleanup, fireEvent, render, screen, within } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import { longestTime } from './loopPreview'
import { RunDialog } from './RunDialog'
import { newStep, StepType } from './definition'

const api = vi.hoisted(() => ({
  ActiveProject: vi.fn(), ReviewWorkflow: vi.fn(), ConfirmWorkflow: vi.fn(),
  PreviewRun: vi.fn(), StartRun: vi.fn(), CancelRun: vi.fn(), ListProfiles: vi.fn(),
}))
vi.mock('../../bindings/github.com/minhntothex/vela/internal/app/management', () => api)
vi.mock('../../bindings/github.com/minhntothex/vela/internal/app/runs', () => api)

const workflow = { id: 'flow', versionId: 'one', definition: {
  Version: 1, Name: 'Rounds', Inputs: {}, Steps: [{ ...newStep(StepType.Command), Executable: 'go' }],
} }
const review = { workflow, project: { id: 'p', name: 'Demo' }, workspace: '/demo', digest: 'digest', trusted: true }

// What the app returns for two loop steps over three rounds.
function round(source: string, n: number, extra: object = {}) {
  const id = n > 1 ? `${source}-r${n}` : source
  const earlier = `review · round ${n - 1}`
  const agent = source === 'fix'
  return { id, sourceId: source, loop: 'rounds', round: n, policy: agent ? 'Codex · workspace-write' : 'Local command · may modify files',
    profile: agent ? 'Writer' : '', executable: agent ? '/bin/codex' : '/bin/go',
    prompt: agent ? (n > 1 ? `Fix [Pending output ${earlier}.report]` : 'Fix ') : '',
    args: agent ? [] : ['test'], pending: agent && n > 1 ? [`${earlier}.report`] : null, ...extra }
}
const steps = [1, 2, 3].flatMap(n => [round('fix', n), round('review', n, n === 3 ? { args: ['test', '-race'] } : {})])

const preview = { workspace: '/demo', token: 'token', loops: [{ id: 'rounds', first: 'fix', last: 'review', rounds: 3 }],
  maxAgentTurns: 3, longestSeconds: 16_830, editsWithoutAsking: ['fix'],
  steps: [...steps, { id: 'rounds-limit', loop: 'rounds', policy: 'Loop limit', executable: '', profile: '', prompt: '', args: null, pending: null }] }

beforeEach(() => {
  vi.resetAllMocks()
  api.ActiveProject.mockResolvedValue('p')
  api.ListProfiles.mockResolvedValue([])
  api.ReviewWorkflow.mockResolvedValue(review)
  api.PreviewRun.mockResolvedValue(preview)
})
afterEach(cleanup)

async function open() {
  render(<RunDialog workflow={workflow} close={() => {}} />)
  fireEvent.click(await screen.findByRole('button', { name: 'Preview run' }))
  await screen.findByRole('heading', { name: 'Run preview' })
  return screen.getByRole('dialog')
}

const titles = (dialog: HTMLElement) => [...dialog.querySelectorAll('section > strong')].map(item => item.textContent)

test('names each loop with its upper bounds', async () => {
  const loops = within(await open()).getByRole('region', { name: 'Loops' })
  expect(loops.textContent).toContain('Loop rounds · fix to review · up to 3 rounds')
  expect(loops.textContent).toContain('Upper bounds. Pauses and manual retries are not counted.')
  expect([...loops.querySelectorAll('dd')].map(item => item.textContent))
    .toEqual(['At most 3', 'At most 4 h 40 min 30 s', 'fix'])
})

test('claims no longest time when a step has no timeout', async () => {
  api.PreviewRun.mockResolvedValue({ ...preview, longestSeconds: 600, untimedSteps: ['plan'], editsWithoutAsking: null })
  const loops = within(await open()).getByRole('region', { name: 'Loops' })
  expect([...loops.querySelectorAll('dd')].map(item => item.textContent))
    .toEqual(['At most 3', 'No fixed maximum. No timeout on plan; the rest takes at most 10 min.', 'No step'])
})

test('shows a loop step once and keeps every round that differs', async () => {
  const dialog = await open()
  expect(titles(dialog)).toEqual(['fix · Round 1', 'fix · Rounds 2–3', 'review · Rounds 1–2', 'review · Round 3'])
  expect(dialog.textContent).toContain('Fix [Pending output review.report]')
  expect(dialog.textContent).not.toContain('review-r2')
  expect(dialog.textContent).not.toContain('· round ')
  expect(dialog.textContent).toContain('["test","-race"]')
  // The limit record is not a command that went unchecked.
  expect(dialog.textContent).not.toContain('Command not checked.')
  expect(dialog.textContent).not.toContain('Loop limit ')
})

test.each([
  ['executable', { executable: '/other/go' }],
  ['policy', { policy: 'Another policy' }],
  ['profile', { profile: 'Other' }],
])('a round with another %s keeps its own row', async (_, change) => {
  api.PreviewRun.mockResolvedValue({ ...preview, steps: [1, 2, 3].map(n => round('review', n, n === 2 ? change : {})) })
  expect(titles(await open())).toEqual(['review · Rounds 1, 3', 'review · Round 2'])
})

test('a round with another condition outcome keeps its own row', async () => {
  const tests = [{ ref: 'inputs.ticket', test: 'present' }]
  api.PreviewRun.mockResolvedValue({ ...preview, steps: [1, 2].map(n => round('review', n)),
    conditions: [{ stepId: 'review', outcome: 'run', tests }, { stepId: 'review-r2', outcome: 'may_skip', tests }] })
  const dialog = await open()
  expect(titles(dialog)).toEqual(['review · Round 1', 'review · Round 2'])
  // Only the later round can also be left out by the loop.
  expect([...dialog.querySelectorAll('.condition-line')].map(line => line.textContent)).toEqual([
    'Condition met · Depends on inputs.ticket (test: present)',
    'May be skipped · Depends on inputs.ticket (test: present), or not needed if a round passes',
  ])
})

test('a workflow without loops shows no loop summary or totals', async () => {
  api.PreviewRun.mockResolvedValue({ workspace: '/demo', token: 'token', maxAgentTurns: 1, longestSeconds: 60,
    steps: [{ id: 'plan', executable: '/bin/claude', policy: 'Read only', profile: '', prompt: 'Plan', args: null, pending: null }] })
  const dialog = await open()
  expect(titles(dialog)).toEqual(['plan'])
  expect(screen.queryByRole('region', { name: 'Loops' })).toBeNull()
  expect(dialog.textContent).not.toContain('At most')
})

test('seconds read as a duration', () => {
  expect([0, 45, 90, 3600, 16_800].map(longestTime)).toEqual(['0 s', '45 s', '1 min 30 s', '1 h', '4 h 40 min'])
})
