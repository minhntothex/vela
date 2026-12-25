import { cleanup, configure, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import { Info } from '../src/bindings/github.com/minhntothex/vela/internal/desktop/service'
import { Vela } from '../src/Vela'
import { cases, openCase, type CaseID } from './cases'
import { onNotSimulated, reset, world } from './world'

// The test runs with the desktop's Vite config, so the swaps are made here.
vi.mock('@wailsio/runtime', () => import('./fixtures/runtime'))
vi.mock('../src/bindings/github.com/minhntothex/vela/internal/app/executions', () => import('./fixtures/executions'))
vi.mock('../src/bindings/github.com/minhntothex/vela/internal/app/management', () => import('./fixtures/management'))
vi.mock('../src/bindings/github.com/minhntothex/vela/internal/app/runs', () => import('./fixtures/runs'))
vi.mock('../src/bindings/github.com/minhntothex/vela/internal/app/local', () => import('./fixtures/local'))
vi.mock('../src/bindings/github.com/minhntothex/vela/internal/desktop/service', () => import('./fixtures/service'))

// The default second is too short when the whole suite runs on a busy machine.
configure({ asyncUtilTimeout: 10_000 })

let errors: ReturnType<typeof vi.spyOn>
beforeEach(() => { errors = vi.spyOn(console, 'error') })
afterEach(() => {
  cleanup()
  reset()
  expect(errors).not.toHaveBeenCalled()
  errors.mockRestore()
})

function open(id: CaseID, options: { stepTime?: number } = {}) {
  openCase(id, 'dark', { lines: 2000, delay: 100, tick: 20, stepTime: 20, ...options })
  render(<Vela info={Info()} />)
  setTimeout(() => { world.started = true })
}

// What shows that each case is the one its link promises.
const shows: Record<CaseID, () => Promise<unknown>> = {
  approval: async () => {
    await screen.findByLabelText('Workflow approval')
    await screen.findByRole('button', { name: 'Inspect review.md' })
  },
  question: async () => {
    const box = await screen.findByLabelText('claude request for step review')
    expect(box.textContent).toHaveLength(4096)
  },
  'agent-question': async () => {
    await screen.findByLabelText('Agent question')
    screen.getByText('The agent asks')
    screen.getByText('Which environment should the migration target first?')
    screen.getByText('Which extra checks should be added to the test plan?')
  },
  'agent-question-text': async () => {
    await screen.findByLabelText('Agent question')
    screen.getByText('Which API endpoints must stay backwards-compatible for this release?')
  },
  failed: () => screen.findByRole('button', { name: 'Retry test' }),
  'loop-limit': async () => {
    await screen.findByText('Loop fix_rounds used all 2 rounds')
    await screen.findByText('CHANGES')
  },
  'usage-limit': async () => {
    await screen.findByText('Codex stopped at step implement.')
    screen.getByText(/^Resets .+, in 3 hr\.$/)
  },
  'usage-limit-unknown': () => screen.findByText('The reset time is unknown.'),
  'usage-limit-protected': () => screen.findByText(/The step needs its approval again\. Use Rerun from confirm\./),
  'long-log': async () => {
    const shown = /–[\d,]+ of [\d,]+$/
    const count = () => Number(screen.getByText(shown).textContent!.split(' of ')[1].replace(',', ''))
    await screen.findByText(shown)
    // Only the last page is loaded, and lines keep arriving.
    const first = count()
    expect(first).toBeGreaterThanOrEqual(200)
    expect(first).toBeLessThan(2000)
    screen.getByRole('button', { name: 'Load older' })
    await waitFor(() => expect(count()).toBeGreaterThan(first))
  },
  completed: () => screen.findByText('Condition not met'),
  'step-test': async () => {
    await screen.findByText('Test of step review')
    await screen.findByRole('button', { name: 'Open workflow' })
    expect(screen.queryByRole('button', { name: 'Compare' })).toBeNull()
    expect(screen.queryByRole('button', { name: 'Run again' })).toBeNull()
  },
  worktree: () => screen.findByRole('button', { name: 'vela/feature-review-a7c4e91f' }),
  review: () => screen.findByRole('button', { name: /internal\/cache\/expiry\.go/ }),
  'review-empty': () => screen.findByText('There is nothing to commit.'),
  'review-push-failed': () => screen.findByRole('button', { name: 'Push…' }),
  session: async () => {
    await screen.findByText('The session to continue is no longer available')
    screen.getByText(/Rerun from fix.*makes a new session\./)
  },
  compare: () => screen.findByRole('button', { name: /^write/ }),
  overview: () => screen.findByText(/exit status 1: TestCacheExpiry/),
  library: () => screen.findByText('Release notes'),
  history: () => screen.findByText('Page 1 · 25 runs'),
  projects: () => screen.findByText('~/code/beacon'),
  agents: () => screen.findByText('Reviewer'),
  settings: () => screen.findByText('Run defaults'),
  empty: () => screen.findByText('No pending decisions.'),
  errors: () => screen.findByText(/Could not load local workflows/),
  slow: async () => {
    // Overview's first section, still in its skeleton.
    const title = await screen.findByRole('heading', { name: 'Pending decisions' })
    expect(title.parentElement!.nextElementSibling!.textContent).toBe('Loading')
    await screen.findByText(/exit status 1: TestCacheExpiry/)
  },
  loading: async () => {
    // The hidden workflow list loads too.
    await waitFor(() => expect(screen.getAllByText('Loading').some(el => !el.closest('[hidden]'))).toBe(true))
    expect(screen.queryByRole('button', { name: 'Add project' })).toBeNull()
  },
}

test.each(Object.keys(cases) as CaseID[])('the %s case shows its screen', async id => {
  open(id)
  await shows[id]()
  expect(document.querySelector('main')!.dataset.theme).toBe('Dark')
})

const press = async (name: string | RegExp) => fireEvent.click(await screen.findByRole('button', { name }))
const runState = () => document.querySelector('.em-header .state')!.textContent

test('every step of the comparison opens', async () => {
  open('compare')
  await screen.findByRole('button', { name: /^write/ })
  const rows = [...document.querySelectorAll<HTMLElement>('h4 button[aria-expanded]')]
  expect(rows).toHaveLength(10)
  rows.forEach(row => fireEvent.click(row))
  await waitFor(() => expect(screen.queryAllByText('Loading')).toHaveLength(0))
  expect(screen.queryByText(/^Could not load/)).toBeNull()
  screen.getByText('Argument 2')
  screen.getByText('Later run: The step has no output with this name.')
  const loop = screen.getByRole('button', { name: /^fix_rounds result/ }).textContent
  expect(loop).toContain('Passed in round 1')
  expect(loop).toContain('Rounds used up · Continued with the last result')
})

test('a comparison opens from a run, and leaving it puts focus where it was opened from', async () => {
  open('failed')
  await press('Compare')
  await press(/04ab9f3c65/)
  expect(window.location.hash).toBe('#/compare/e5607d18aa..04ab9f3c65')
  const back = await screen.findByRole('button', { name: '← Executions' })
  await waitFor(() => expect(document.activeElement).toBe(back))
  expect(document.querySelector('nav [aria-current="page"]')!.getAttribute('aria-label')).toBe('Executions')

  window.history.back()
  await waitFor(() => expect(document.activeElement?.getAttribute('data-row')).toBe('compare/e5607d18aa'))

  window.history.forward()
  await screen.findByRole('button', { name: /^write/ })
  await press('← Executions')
  await waitFor(() => expect(document.activeElement?.getAttribute('data-row')).toMatch(/^executions\/(e5607d18aa|04ab9f3c65)$/))
})

test('approving completes the run and says so', async () => {
  open('approval')
  await press('Approve and continue')
  await waitFor(() => expect(runState()).toBe('Completed'))
  within(screen.getByRole('region', { name: 'Notifications' })).getByText('Run completed')
})

test('a rejected run reruns to a new approval that keeps the earlier evidence', async () => {
  open('approval')
  await press('Reject')
  await press('Rerun with feedback')
  await press('Confirm')
  await screen.findByRole('button', { name: /^Parent run/ })
  // The test step is reused; only the review runs again.
  await screen.findByRole('button', { name: 'Inspect tests.txt' })
  screen.getByRole('button', { name: 'Inspect review.md' })
})

test('allowing a tool lets the run reach its approval', async () => {
  open('question')
  await press('Allow tool')
  await screen.findByLabelText('Workflow approval')
})

test('answering agent questions lets the run continue', async () => {
  open('agent-question')
  await screen.findByLabelText('Agent question')
  fireEvent.click(screen.getByRole('radio', { name: /Staging/ }))
  fireEvent.click(screen.getByRole('checkbox', { name: /Race detector/ }))
  await press('Send answer')
  await screen.findByLabelText('Workflow approval')
})

test('continuing past the limit completes the run', async () => {
  open('loop-limit')
  await press('Continue with last result')
  await press('Confirm')
  await waitFor(() => expect(runState()).toBe('Completed'))
})

test('resuming after a usage limit runs the step again', async () => {
  open('usage-limit')
  await press('Resume')
  await screen.findByText(/^The limit may still be active until /)
  await press('Confirm')
  // The run goes on to its own approval, and the limit is gone.
  await screen.findByLabelText('Workflow approval')
  expect(screen.queryByText('Usage limit reached')).toBeNull()
})

test('retrying adds an attempt and cancelling stops the run', async () => {
  // Slow steps, so that the run can be cancelled while one runs.
  open('failed', { stepTime: 60_000 })
  await press('Retry test')
  await press('Confirm')
  await screen.findByText('Attempt 3')
  await press('Cancel')
  await press('Confirm')
  await waitFor(() => expect(runState()).toBe('Cancelled'))
  await press('Run again')
  await press('Confirm')
  await screen.findByRole('button', { name: /^Parent run/ })
})

test('a run starts from its dialog', async () => {
  open('library')
  fireEvent.click(await screen.findByRole('button', { name: 'Feature review' }))
  await press('Run…')
  await press(/^atlas ?~/)
  fireEvent.change(await screen.findByRole('textbox', { name: 'task' }), { target: { value: 'Add a cache' } })
  await press('Preview run')
  await press('Start run')
  // It runs to its own approval.
  await screen.findByLabelText('Workflow approval')
})

test('a saved profile stays, and what is not simulated says so', async () => {
  const notice = vi.fn()
  open('agents')
  onNotSimulated(notice)
  await press('Add profile')
  fireEvent.change(screen.getByLabelText('Profile name'), { target: { value: 'Planner' } })
  await press('Save profile')
  await screen.findByText('Planner')

  fireEvent.click(document.querySelector('nav button[aria-label="Workflows"]')!)
  await press('Import YAML')
  fireEvent.change(screen.getByRole('textbox', { name: 'Workflow YAML' }), { target: { value: 'version: 1' } })
  await press('Import copy')
  await waitFor(() => expect(notice).toHaveBeenCalledWith('The preview does not simulate importing YAML.'))
})

test('returning from Review changes puts focus back on the Review changes button', async () => {
  open('worktree')
  await press('vela/feature-review-a7c4e91f')
  await press('Review changes')
  await screen.findByRole('heading', { name: 'Review changes' })
  await press('← Run')
  const reviewBtn = await screen.findByRole('button', { name: 'Review changes' })
  await waitFor(() => expect(document.activeElement).toBe(reviewBtn))
})
