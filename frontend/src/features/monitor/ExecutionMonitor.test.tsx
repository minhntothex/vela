import { act, cleanup, fireEvent, render, screen, within } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'
import { runs } from '../sample'
import { AttemptLog } from './AttemptLog'
import { ExecutionMonitor } from './ExecutionMonitor'
import type { Attempt, Stage } from './fixtures'

afterEach(() => {
  cleanup()
  vi.useRealTimers()
})

const awaitingRun = runs.find(r => r.id === 128)!
const runningRun = runs.find(r => r.id === 127)!
const failedRun = runs.find(r => r.id === 125)!

test('displays step progress, errors, and multi-attempt switching for a failed run', () => {
  render(<ExecutionMonitor run={failedRun} tickMs={0} />)

  screen.getByRole('heading', { level: 2, name: 'Documentation check' })
  screen.getByText('1 of 3 steps completed')
  const progress = screen.getByRole('progressbar', { name: 'Step progress' }) as HTMLProgressElement
  expect(progress.value).toBe(1)
  expect(progress.max).toBe(3)
  screen.getByText('Current step: Check links')

  // Defaults to the failed step and its latest attempt (Attempt 2).
  const stepList = within(screen.getByRole('list', { name: 'Execution steps' }))
  expect(stepList.getByRole('button', { current: 'step' }).textContent).toContain('Check links')

  const alert = screen.getByRole('alert')
  expect(alert.textContent).toContain('Attempt 2 failed')
  expect(alert.textContent).toContain('Broken link in guide.md at line 42. The target setup.md was not found.')

  const attempts = within(screen.getByRole('group', { name: 'Attempts' }))
  const attemptButtons = attempts.getAllByRole('button')
  expect(attemptButtons).toHaveLength(2)
  expect(attemptButtons[1].getAttribute('aria-pressed')).toBe('true')

  // Switch to Attempt 1 and verify metadata, error, and log lines update.
  fireEvent.click(attemptButtons[0])
  expect(attemptButtons[0].getAttribute('aria-pressed')).toBe('true')
  expect(attemptButtons[1].getAttribute('aria-pressed')).toBe('false')
  expect(screen.getByRole('alert').textContent).toContain('Index unavailable. The documentation cache was empty.')
  screen.getByText('1–12 of 12')

  const details = within(screen.getByLabelText('Step details'))
  details.getByText('1 of 2')
  details.getByText('8s')

  // Navigate to a pending step after the failure and jump back via the failure banner.
  const stepButtons = stepList.getAllByRole('button')
  fireEvent.keyDown(stepButtons[1], { key: 'ArrowDown' })
  expect(document.activeElement).toBe(stepButtons[2])
  expect(stepList.getByRole('button', { current: 'step' })).toBe(stepButtons[2])
  screen.getByText('Step has not started')
  screen.getByText(/Blocked because step 2 \(Check links\) failed/)
  expect(screen.queryByRole('alert')).toBeNull()

  fireEvent.click(screen.getByRole('button', { name: 'Inspect failure' }))
  expect(stepList.getByRole('button', { current: 'step' })).toBe(stepButtons[1])
  expect(screen.getByRole('alert').textContent).toContain('Index unavailable')
})

test('preserves selected attempt across live progress updates and step transitions', () => {
  vi.useFakeTimers()
  render(<ExecutionMonitor run={runningRun} tickMs={1000} />)

  screen.getByText('1 of 3 steps completed')
  screen.getByText('Current step: Review changes')

  const details = within(screen.getByLabelText('Step details'))
  details.getByText('Read only')
  details.getByText('Sonnet 4')
  details.getByText('2 of 2')

  // Pin Attempt 1 (failed) while Attempt 2 is still running.
  const attempts = within(screen.getByRole('group', { name: 'Attempts' }))
  const [attempt1, attempt2] = attempts.getAllByRole('button')
  fireEvent.click(attempt1)
  expect(attempt1.getAttribute('aria-pressed')).toBe('true')
  expect(screen.getByRole('alert').textContent).toContain('The review timed out before a final response was received.')

  // Advance 30 ticks so Review changes completes and Review summary begins running.
  act(() => {
    vi.advanceTimersByTime(30_000)
  })

  screen.getByText('2 of 3 steps completed')
  screen.getByText('Current step: Review summary')

  // The user's selected step (Review changes) and attempt (Attempt 1) remain preserved.
  const stepList = within(screen.getByRole('list', { name: 'Execution steps' }))
  expect(stepList.getByRole('button', { current: 'step' }).textContent).toContain('Review changes')
  expect(attempt1.getAttribute('aria-pressed')).toBe('true')
  expect(screen.getByRole('alert').textContent).toContain('The review timed out before a final response was received.')
  screen.getByText('1–12 of 12')

  // Switching to Attempt 2 clears the error and shows its completed 208 lines.
  fireEvent.click(attempt2)
  expect(screen.queryByRole('alert')).toBeNull()
  screen.getByText('197–208 of 208')

  // Switching to step 3 shows the newly running attempt.
  fireEvent.click(stepList.getAllByRole('button')[2])
  screen.getByRole('heading', { level: 3, name: 'Review summary' })
  screen.getByText('1–4 of 4')
})

test('virtualizes 100,000 log lines across top, middle, bottom, and keyboard scrolling', () => {
  render(<ExecutionMonitor run={failedRun} tickMs={0} />)

  const viewport = screen.getByRole('region', { name: 'Attempt logs' })
  const logList = screen.getByRole('list', { name: 'Log lines' })
  const follow = screen.getByRole('button', { name: 'Follow tail' })

  // Starts at the tail of 100,000 lines with bounded DOM nodes.
  expect(logList.style.height).toBe('2400000px')
  expect(follow.getAttribute('aria-pressed')).toBe('true')
  screen.getByText('99,989–100,000 of 100,000')

  const tailRows = within(logList).getAllByRole('listitem')
  expect(tailRows.length).toBeLessThanOrEqual(30)
  const lastRow = tailRows.at(-1)!
  expect(lastRow.getAttribute('aria-posinset')).toBe('100000')
  expect(lastRow.getAttribute('aria-setsize')).toBe('100000')
  expect(lastRow.dataset.stream).toBe('stderr')
  expect(lastRow.textContent).toContain('Broken link in guide.md at line 42')

  // Scroll to the top of the 100,000-line log.
  viewport.scrollTop = 0
  fireEvent.scroll(viewport)
  expect(follow.getAttribute('aria-pressed')).toBe('false')
  screen.getByText('1–12 of 100,000')

  const topRows = within(logList).getAllByRole('listitem')
  expect(topRows.length).toBeLessThanOrEqual(30)
  expect(topRows[0].getAttribute('aria-posinset')).toBe('1')
  expect(topRows[0].dataset.stream).toBe('stdout')
  expect(topRows[0].textContent).toContain('Starting docs check --links')

  // Scroll to line 50,001 in the middle.
  viewport.scrollTop = 50_000 * 24
  fireEvent.scroll(viewport)
  screen.getByText('50,001–50,012 of 100,000')
  const middleRows = within(logList).getAllByRole('listitem')
  expect(middleRows.length).toBeLessThanOrEqual(30)
  const row50001 = middleRows.find(row => row.getAttribute('aria-posinset') === '50001')
  expect(row50001?.textContent).toContain('Checked /docs/reference/50000.html')
  expect(logList.firstElementChild?.getAttribute('style')).toContain('translateY(' + (50_000 - 6) * 24 + 'px)')

  // Keyboard navigation moves by page, line, Home, and End.
  fireEvent.keyDown(viewport, { key: 'PageDown' })
  screen.getByText('50,013–50,024 of 100,000')
  fireEvent.keyDown(viewport, { key: 'Home' })
  screen.getByText('1–12 of 100,000')
  fireEvent.keyDown(viewport, { key: 'ArrowDown' })
  screen.getByText('2–13 of 100,000')

  // Clicking Follow tail jumps back to line 100,000.
  fireEvent.click(follow)
  expect(follow.getAttribute('aria-pressed')).toBe('true')
  screen.getByText('99,989–100,000 of 100,000')
})

test('handles awaiting approval runs, 100,000-line completed logs, and run switching', () => {
  const { rerender } = render(<ExecutionMonitor run={awaitingRun} tickMs={0} />)

  screen.getByText('4 of 6 steps completed')
  screen.getByText('Current step: Approve summary')
  screen.getByText('Awaiting manual approval')

  // Select Run tests (100,000 stdout lines).
  const stepList = within(screen.getByRole('list', { name: 'Execution steps' }))
  fireEvent.click(stepList.getAllByRole('button')[2])
  screen.getByRole('heading', { level: 3, name: 'Run tests' })
  screen.getByText('99,989–100,000 of 100,000')

  const logList = screen.getByRole('list', { name: 'Log lines' })
  expect(within(logList).getAllByRole('listitem').length).toBeLessThanOrEqual(30)
  expect(within(logList).getAllByRole('listitem').at(-1)?.textContent).toContain('Run tests completed')

  // Switching run prop resets selection to the new run's active step.
  rerender(<ExecutionMonitor run={failedRun} tickMs={0} />)
  screen.getByRole('heading', { level: 2, name: 'Documentation check' })
  screen.getByRole('heading', { level: 3, name: 'Check links' })
})

test('follow tail tracks new streaming lines until user scrolls up', () => {
  const { rerender } = render(<ExecutionMonitor run={runningRun} tick={0} />)

  screen.getByText('77–88 of 88')
  const viewport = screen.getByRole('region', { name: 'Attempt logs' })

  // While following tail, new lines keep the tail visible.
  rerender(<ExecutionMonitor run={runningRun} tick={2} />)
  screen.getByText('85–96 of 96')

  // Scroll to top to pause tail-following.
  viewport.scrollTop = 0
  fireEvent.scroll(viewport)
  expect(screen.getByRole('button', { name: 'Follow tail' }).getAttribute('aria-pressed')).toBe('false')
  screen.getByText('1–12 of 96')

  // Further lines increase total count without moving the viewport.
  rerender(<ExecutionMonitor run={runningRun} tick={5} />)
  screen.getByText('1–12 of 108')
  expect(viewport.scrollTop).toBe(0)
})

test('renders empty log state safely when an attempt has zero lines', () => {
  const emptyAttempt: Attempt = { state: 'Running', seconds: 0, lines: 0 }
  const stage: Stage = { name: 'Prepare', tool: 'Codex', state: 'Running', attempts: [emptyAttempt] }
  render(<AttemptLog step={stage} attempt={emptyAttempt} />)

  screen.getByText('0 of 0')
  screen.getByText('No log lines yet.')
})

test('updates virtualized window when viewport height changes', () => {
  let resizeCallback: ResizeObserverCallback | undefined
  class MockResizeObserver {
    constructor(cb: ResizeObserverCallback) { resizeCallback = cb }
    observe() {}
    unobserve() {}
    disconnect() {}
  }
  const original = globalThis.ResizeObserver
  vi.stubGlobal('ResizeObserver', MockResizeObserver)

  try {
    render(<ExecutionMonitor run={failedRun} tickMs={0} />)
    const viewport = screen.getByRole('region', { name: 'Attempt logs' })
    const logList = screen.getByRole('list', { name: 'Log lines' })

    screen.getByText('99,989–100,000 of 100,000')
    Object.defineProperty(viewport, 'clientHeight', { value: 480, configurable: true })
    act(() => {
      resizeCallback?.([], {} as ResizeObserver)
    })

    screen.getByText('99,981–100,000 of 100,000')
    expect(within(logList).getAllByRole('listitem').length).toBeLessThanOrEqual(36)
  } finally {
    vi.stubGlobal('ResizeObserver', original)
  }
})
