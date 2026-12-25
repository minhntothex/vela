import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import { Vela } from '../../Vela'
import { Status, type HistoryFilter, type HistoryPage, type RunSummary } from '../../bindings/github.com/minhntothex/vela/internal/storage/models'
import { Overview } from '../overview/Overview'
import { PROJECTS_CHANGED } from '../shared'
import { History } from './History'
import { RunList } from './RunRow'
import { EXECUTIONS_UPDATED_EVENT, formatDuration } from './runFormat'

const listRunsMock = vi.fn<(filter: HistoryFilter) => Promise<HistoryPage>>()
const listProjectsMock = vi.fn()
const listWorkflowsMock = vi.fn()

vi.mock('../../bindings/github.com/minhntothex/vela/internal/app/executions', () => ({
  ListRuns: (filter: HistoryFilter) => listRunsMock(filter),
}))
vi.mock('../../bindings/github.com/minhntothex/vela/internal/app/management', () => ({
  ListWorkflows: () => listWorkflowsMock(),
  ListProjects: () => listProjectsMock(),
  ListProfiles: async () => [],
  Settings: async () => ({ theme: 'system', defaultWorkspace: '', retentionDays: 0, notifications: true }),
}))
vi.mock('../../bindings/github.com/minhntothex/vela/internal/app/local', () => ({
  SetTheme: async () => {},
  StorageUsage: async () => ({ databaseBytes: 0, artifactBytes: 0, artifactCount: 0 }),
}))

const now = new Date().toISOString()

const fixtureRuns: RunSummary[] = [
  {
    runId: 'run-gate-99',
    projectId: 'proj-1',
    projectName: 'atlas-api',
    workflowId: 'wf-1',
    workflowVersionId: 'ver-1',
    workflowName: 'Feature delivery',
    status: Status.AwaitingApproval,
    currentStepId: 'approve',
    completedSteps: 4,
    totalSteps: 6,
    lastSequence: 12,
    startedAt: now,
    updatedAt: now,
    pendingApprovalId: 'gate-1',
  },
  {
    runId: 'run-fail-02',
    projectId: 'proj-2',
    projectName: 'atlas-web',
    workflowId: 'wf-2',
    workflowVersionId: 'ver-2',
    workflowName: 'Release check',
    status: Status.Failed,
    currentStepId: 'test',
    completedSteps: 2,
    totalSteps: 4,
    lastSequence: 7,
    startedAt: now,
    updatedAt: now,
    failureReason: 'timeout',
  },
  {
    runId: 'run-done-03',
    projectId: 'proj-1',
    projectName: 'atlas-api',
    workflowId: 'wf-1',
    workflowVersionId: 'ver-1',
    workflowName: 'Feature delivery',
    status: Status.Completed,
    completedSteps: 6,
    totalSteps: 6,
    lastSequence: 15,
    startedAt: now,
    updatedAt: now,
  },
]

function dispatchWails(name: string, data: unknown) {
  const host = (window as unknown as { _wails?: { dispatchWailsEvent?: (e: { name: string; data: unknown }) => void } })._wails
  if (!host?.dispatchWailsEvent) throw new Error('Wails event dispatcher unavailable')
  host.dispatchWailsEvent({ name, data })
}

beforeEach(() => {
  window.history.replaceState(null, '', '/')
  listRunsMock.mockReset()
  listProjectsMock.mockResolvedValue([
    { id: 'proj-1', name: 'atlas-api', root: '/tmp/atlas-api', workingDirectory: '.', defaultProfileId: '', environmentRefs: [], contextFiles: {} },
    { id: 'proj-2', name: 'atlas-web', root: '/tmp/atlas-web', workingDirectory: '.', defaultProfileId: '', environmentRefs: [], contextFiles: {} },
  ])
  listWorkflowsMock.mockResolvedValue([
    { id: 'wf-1', versionId: 'ver-1', name: 'Feature delivery' },
    { id: 'wf-2', versionId: 'ver-2', name: 'Release check' },
  ])
  listRunsMock.mockImplementation(async (filter: HistoryFilter) => {
    let filtered = fixtureRuns.slice()
    if (filter.projectId) filtered = filtered.filter(r => r.projectId === filter.projectId)
    if (filter.workflowId) filtered = filtered.filter(r => r.workflowId === filter.workflowId)
    if (filter.statuses?.length) filtered = filtered.filter(r => filter.statuses!.includes(r.status))
    if (filter.pendingDecisionOnly) {
      filtered = filtered.filter(r => Boolean(r.pendingApprovalId || (r.pendingPermissionCount ?? 0) > 0))
    }
    if (filter.query) {
      const q = filter.query.toLowerCase()
      filtered = filtered.filter(r =>
        [r.runId, r.projectName ?? '', r.workflowName, r.failureReason ?? ''].some(v => v.toLowerCase().includes(q)),
      )
    }
    if (filter.cursor === 'v1:page2') {
      return { items: filtered.slice(1, 2), nextCursor: '', hasMore: false }
    }
    if (filtered.length > 1 && !filter.query && !filter.projectId && !filter.pendingDecisionOnly && !filter.statuses?.length) {
      return { items: filtered.slice(0, 1), nextCursor: 'v1:page2', hasMore: true }
    }
    return { items: filtered, nextCursor: '', hasMore: false }
  })
})

afterEach(() => {
  cleanup()
  window.history.replaceState(null, '', '/')
})

async function renderApp() {
  render(<Vela info={Promise.resolve({ platform: 'darwin', architecture: 'arm64' })} />)
  await screen.findByText('Desktop connected · darwin/arm64')
}

test('paginated search filters history and resets cursor on filter changes', async () => {
  await renderApp()
  fireEvent.click(screen.getByRole('button', { name: 'Executions' }))

  // Page 1 returns first run with Next enabled and Previous disabled.
  await screen.findByRole('button', { name: /Feature delivery/ })
  // No run ID in a row, though the search still matches one.
  expect(screen.queryByText(/run-gate/)).toBeNull()
  const pagination = within(screen.getByRole('navigation', { name: 'History pagination' }))
  expect(pagination.getByText(/Page 1/)).toBeTruthy()
  const prevBtn = pagination.getByRole('button', { name: 'Previous' }) as HTMLButtonElement
  const nextBtn = pagination.getByRole('button', { name: 'Next' }) as HTMLButtonElement
  expect(prevBtn.disabled).toBe(true)
  expect(nextBtn.disabled).toBe(false)

  // Advance to page 2 using the keyset cursor.
  fireEvent.click(nextBtn)
  await screen.findByRole('button', { name: /Release check/ })
  expect(pagination.getByText(/Page 2/)).toBeTruthy()
  expect(listRunsMock).toHaveBeenLastCalledWith(expect.objectContaining({ cursor: 'v1:page2' }))

  // Return to page 1.
  fireEvent.click(prevBtn)
  await screen.findByRole('button', { name: /Feature delivery/ })
  expect(pagination.getByText(/Page 1/)).toBeTruthy()

  // Search + filter by project, workflow, status, and time resets cursor to ''.
  fireEvent.change(screen.getByLabelText('Search executions'), { target: { value: 'timeout' } })
  fireEvent.click(screen.getByRole('button', { name: /Filter by project/ }))
  fireEvent.click(await screen.findByRole('button', { name: /^atlas-web/ }))
  fireEvent.change(screen.getByLabelText('Filter by workflow'), { target: { value: 'wf-2' } })
  fireEvent.change(screen.getByLabelText('Filter by status'), { target: { value: Status.Failed } })
  fireEvent.change(screen.getByLabelText('Filter by time'), { target: { value: '24h' } })

  await screen.findByRole('button', { name: /Release check/ })
  const lastFilter = listRunsMock.mock.calls.at(-1)?.[0]
  expect(lastFilter).toMatchObject({
    query: 'timeout',
    projectId: 'proj-2',
    workflowId: 'wf-2',
    statuses: [Status.Failed],
    cursor: '',
  })
  expect(lastFilter?.after).toBeTruthy()
})

test('overview navigates directly to a pending decision in LiveMonitor and back', async () => {
  await renderApp()
  fireEvent.click(screen.getByRole('button', { name: 'Overview' }))

  const pendingList = await screen.findByRole('list', { name: 'Pending decisions' })
  const pendingButton = await within(pendingList).findByRole('button', { name: /Feature delivery/i })
  expect(within(pendingButton).getByText('Pending approval')).toBeTruthy()

  // Clicking the pending decision opens LiveMonitor for that runId.
  fireEvent.click(pendingButton)
  const monitor = await screen.findByRole('region', { name: 'Run run-gate-99' })
  const back = within(monitor).getByRole('button', { name: '← Executions' })
  fireEvent.click(back)

  // Returning from LiveMonitor restores the Executions history view.
  await screen.findByRole('heading', { level: 2, name: 'Executions' })
})

test('overview View pending link opens Executions pre-filtered to pending decisions', async () => {
  await renderApp()
  fireEvent.click(screen.getByRole('button', { name: 'Overview' }))
  fireEvent.click(await screen.findByRole('button', { name: 'View pending' }))

  await screen.findByRole('heading', { level: 2, name: 'Executions' })
  const toggle = screen.getByLabelText('Pending decisions only') as HTMLInputElement
  expect(toggle.checked).toBe(true)
  await waitFor(() => {
    expect(listRunsMock).toHaveBeenCalledWith(expect.objectContaining({ pendingDecisionOnly: true }))
  })
})

test('a loop limit notification has its own text and opens the run', async () => {
  await renderApp()
  act(() => {
    dispatchWails('vela:notification', {
      id: 'vela:run-gate-99:14', runId: 'run-gate-99', stepId: 'fix_rounds-limit', kind: 'loop_limit',
      title: 'Loop limit reached', body: 'Feature delivery · Continue with the last result or cancel the run', sequence: 14,
    })
  })
  const region = await screen.findByRole('region', { name: 'Notifications' })
  within(region).getByText('Loop limit reached')
  within(region).getByText('Feature delivery · Continue with the last result or cancel the run')
  expect(region.querySelector('.toast.loop_limit')).toBeTruthy()
  fireEvent.click(within(region).getByRole('button', { name: 'Open run' }))
  await screen.findByRole('region', { name: 'Run run-gate-99' })
})

test('a usage limit notification reads as a paused run', async () => {
  await renderApp()
  act(() => {
    dispatchWails('vela:notification', {
      id: 'usage:run-gate-99:14', runId: 'run-gate-99', stepId: 'implement', kind: 'usage_limit',
      title: 'Usage limit reached', body: 'Feature delivery · atlas-api · Codex · reset time unknown', sequence: 14,
    })
  })
  const region = await screen.findByRole('region', { name: 'Notifications' })
  within(region).getByText('Usage limit reached')
  // Paused waits for the person, so the toast has the amber tint.
  expect(region.querySelector('.toast.usage_limit')!.className).toContain('bg-warning/9')
  fireEvent.click(within(region).getByRole('button', { name: 'Open run' }))
  await screen.findByRole('region', { name: 'Run run-gate-99' })
})

test('in-app notifications, OS notification clicks, and hash links open LiveMonitor', async () => {
  await renderApp()

  // 1. In-app notification toast navigates to the matching run.
  act(() => {
    dispatchWails('vela:notification', {
      id: 'vela:run-gate-99:12',
      runId: 'run-gate-99',
      stepId: 'approve',
      kind: 'awaiting_approval',
      title: 'Approval required',
      body: 'Feature delivery · atlas-api · Pending decision at approve',
      sequence: 12,
    })
  })
  const region = await screen.findByRole('region', { name: 'Notifications' })
  within(region).getByText('Approval required')
  fireEvent.click(within(region).getByRole('button', { name: 'Open run' }))
  await screen.findByRole('region', { name: 'Run run-gate-99' })
  expect(screen.queryByRole('region', { name: 'Notifications' })).toBeNull()

  // 2. OS notification response event navigates directly to another run.
  act(() => {
    dispatchWails('vela:navigate:run', { runId: 'run-fail-02' })
  })
  await screen.findByRole('region', { name: 'Run run-fail-02' })

  // 3. Hash deep link opens a specific run directly.
  act(() => {
    window.location.hash = '#/runs/run-done-03'
    window.dispatchEvent(new HashChangeEvent('hashchange'))
  })
  await screen.findByRole('region', { name: 'Run run-done-03' })
})

test('ignores log-only batches, coalesces event bursts, and avoids loading flicker or catalog reloads', async () => {
  await renderApp()
  fireEvent.click(screen.getByRole('button', { name: 'Executions' }))
  await screen.findByRole('button', { name: /Feature delivery/ })

  const pagination = within(screen.getByRole('navigation', { name: 'History pagination' }))
  const nextBtn = pagination.getByRole('button', { name: 'Next' }) as HTMLButtonElement
  expect(nextBtn.disabled).toBe(false)

  const initialRunsCalls = listRunsMock.mock.calls.length
  const initialProjectCalls = listProjectsMock.mock.calls.length
  const initialWorkflowCalls = listWorkflowsMock.mock.calls.length

  // Send 30 log-only batches (no run events, no gap): must trigger zero refreshes.
  act(() => {
    for (let i = 1; i <= 30; i++) {
      dispatchWails('vela:execution:batch', {
        runId: 'run-gate-99',
        logs: [{ runId: 'run-gate-99', stepId: 'plan', attemptId: 'a1', seq: i, stream: 'stdout', text: `line ${i}` }],
      })
    }
  })
  await new Promise(resolve => setTimeout(resolve, 220))
  expect(listRunsMock.mock.calls.length).toBe(initialRunsCalls)
  expect(listProjectsMock.mock.calls.length).toBe(initialProjectCalls)
  expect(listWorkflowsMock.mock.calls.length).toBe(initialWorkflowCalls)

  // Hold the next ListRuns response briefly to verify background refresh never disables pagination.
  let releaseRefresh!: () => void
  const held = new Promise<void>(resolve => { releaseRefresh = resolve })
  const baseImpl = listRunsMock.getMockImplementation()!
  listRunsMock.mockImplementationOnce(async filter => {
    await held
    return baseImpl(filter)
  })

  // Send a burst of 20 run-event batches + 1 gap batch: must coalesce into 1 ListRuns call.
  act(() => {
    for (let i = 1; i <= 20; i++) {
      dispatchWails('vela:execution:batch', {
        runId: 'run-gate-99',
        events: [{ runId: 'run-gate-99', sequence: i, status: 'running', recordedAt: now }],
        lastSequence: i,
      })
    }
    dispatchWails('vela:execution:batch', {
      runId: 'run-gate-99',
      gap: true,
      lastSequence: 25,
    })
  })
  await waitFor(() => {
    expect(listRunsMock.mock.calls.length).toBe(initialRunsCalls + 1)
  })
  // Pagination button stays enabled while background refresh is in flight.
  expect(nextBtn.disabled).toBe(false)
  await act(async () => { releaseRefresh() })
  await new Promise(resolve => setTimeout(resolve, 200))
  expect(listRunsMock.mock.calls.length).toBe(initialRunsCalls + 1)
  expect(listProjectsMock.mock.calls.length).toBe(initialProjectCalls)
  expect(listWorkflowsMock.mock.calls.length).toBe(initialWorkflowCalls)

  // Switch to Overview: log-only batches trigger 0 calls, event burst triggers 1 refresh (3 ListRuns).
  fireEvent.click(screen.getByRole('button', { name: 'Overview' }))
  await screen.findByRole('list', { name: 'Pending decisions' })
  await waitFor(() => {
    expect(listRunsMock.mock.calls.length).toBe(initialRunsCalls + 4)
  })
  const overviewBaseCalls = listRunsMock.mock.calls.length

  act(() => {
    for (let i = 1; i <= 30; i++) {
      dispatchWails('vela:execution:batch', {
        runId: 'run-gate-99',
        logs: [{ runId: 'run-gate-99', stepId: 'plan', attemptId: 'a1', seq: i, stream: 'stdout', text: `log ${i}` }],
      })
    }
  })
  await new Promise(resolve => setTimeout(resolve, 220))
  expect(listRunsMock.mock.calls.length).toBe(overviewBaseCalls)

  act(() => {
    for (let i = 1; i <= 15; i++) {
      dispatchWails('vela:execution:batch', {
        runId: 'run-gate-99',
        events: [{ runId: 'run-gate-99', sequence: 30 + i, status: 'running', recordedAt: now }],
        lastSequence: 30 + i,
      })
    }
  })
  await waitFor(() => {
    expect(listRunsMock.mock.calls.length).toBe(overviewBaseCalls + 3)
  })
  await new Promise(resolve => setTimeout(resolve, 200))
  expect(listRunsMock.mock.calls.length).toBe(overviewBaseCalls + 3)
})

test('a history row names a loop step and keeps any other step ID', () => {
  const at = { ...fixtureRuns[1], currentStepId: 'fix-r2' }
  render(<RunList items={[{ ...at, currentStepName: 'fix · round 2' }, { ...at, runId: 'run-plain' }]}
    empty="None" onOpenRun={vi.fn()} />)
  const [loop, plain] = screen.getAllByRole('listitem')
  expect(loop.textContent).toContain('2/4 steps fix · round 2')
  expect(loop.textContent).not.toContain('fix-r2')
  expect(within(loop).getByTitle('fix · round 2').textContent).toBe('fix · round 2')
  expect(within(loop).getByTitle('timeout').textContent).toBe('timeout')
  expect(plain.textContent).toContain('2/4 steps Step fix-r2')
  expect(within(plain).getByTitle('Step fix-r2').textContent).toBe('Step fix-r2')
  expect(within(plain).getByTitle('timeout').textContent).toBe('timeout')
})


test('a history row shows the state as a sign and a word and titles the text it may cut', () => {
  const run = { ...fixtureRuns[1], status: Status.Failed, workflowName: 'Feature delivery', failureReason: 'exit status 1' }
  render(<RunList items={[run]} empty="None" onOpenRun={vi.fn()} />)

  const state = screen.getByText('Failed')
  expect(state.textContent).toBe('Failed')
  expect(state.querySelector('svg[aria-hidden]')).toBeTruthy()
  screen.getByTitle('Feature delivery')
  expect(screen.getByTitle('exit status 1').textContent).toBe('exit status 1')
})

test('shows live elapsed duration instead of 0s for running runs in history rows', () => {
  vi.useFakeTimers()
  try {
    const baseMs = Date.parse('2026-06-15T12:00:00.000Z')
    vi.setSystemTime(baseMs + 75_000)

    const startedAt = new Date(baseMs).toISOString()
    expect(formatDuration(startedAt, startedAt, Status.Running, baseMs + 75_000)).toBe('1m 15s')
    expect(formatDuration(startedAt, startedAt, Status.Completed, baseMs + 75_000)).toBe('0s')

    const runningRun: RunSummary = {
      runId: 'run-live-elapsed',
      projectId: 'proj-1',
      projectName: 'atlas-api',
      workflowId: 'wf-1',
      workflowVersionId: 'ver-1',
      workflowName: 'Feature delivery',
      status: Status.Running,
      currentStepId: 'implement',
      completedSteps: 1,
      totalSteps: 6,
      lastSequence: 3,
      startedAt,
      updatedAt: startedAt,
    }

    render(<RunList items={[runningRun]} empty="None" onOpenRun={vi.fn()} />)
    screen.getByText('1m 15s')

    act(() => {
      vi.advanceTimersByTime(1000)
    })
    screen.getByText('1m 16s')
  } finally {
    vi.useRealTimers()
  }
})

test('a toast that goes away leaves focus on the next toast, the page or the opened run', async () => {
  await renderApp()
  act(() => {
    for (const id of ['run-gate-99', 'run-fail-02']) {
      dispatchWails('vela:notification', { id, runId: id, kind: 'completed', title: id, body: '', sequence: 1 })
    }
  })
  // A keyboard press: the control has focus when it is used.
  const press = (name: string) => {
    const button = screen.getAllByRole('button', { name })[0]
    button.focus()
    fireEvent.click(button)
  }
  press('Dismiss run-fail-02')
  await waitFor(() => expect(document.activeElement).toBe(screen.getByRole('button', { name: 'Dismiss run-gate-99' })))
  press('Dismiss run-gate-99')
  await waitFor(() => expect(document.activeElement).toBe(screen.getByRole('button', { current: 'page' })))
  act(() => {
    dispatchWails('vela:notification', { id: 'again', runId: 'run-gate-99', kind: 'completed', title: 'Again', body: '', sequence: 2 })
  })
  press('Open run')
  await waitFor(() => expect(document.activeElement).toBe(screen.getByRole('button', { name: '← Executions' })))
})

const historyRows = () => within(screen.getByRole('region', { name: 'Run history' }))
const noRuns = { items: [], nextCursor: '', hasMore: false }

test('history shows a skeleton, then one failure with a retry and no empty message', async () => {
  listRunsMock.mockRejectedValueOnce(new Error('boom'))
  render(<History openRun={vi.fn()} />)
  expect(historyRows().getByText('Loading')).toBeTruthy()
  expect((await screen.findByRole('alert')).textContent).toContain('Could not load execution history.')
  expect(screen.queryByText('No matching executions.')).toBeNull()
  expect(screen.queryByText('Loading')).toBeNull()

  fireEvent.click(screen.getByRole('button', { name: 'Try again' }))
  await historyRows().findByRole('button', { name: /Feature delivery/ })
  expect(screen.queryByRole('alert')).toBeNull()
})

test('a failed refresh keeps the rows, and a failed filter change drops them', async () => {
  render(<History openRun={vi.fn()} />)
  await historyRows().findByRole('button', { name: /Feature delivery/ })

  listRunsMock.mockRejectedValue(new Error('boom'))
  act(() => { window.dispatchEvent(new Event(EXECUTIONS_UPDATED_EVENT)) })
  await screen.findByRole('alert')
  historyRows().getByRole('button', { name: /Feature delivery/ })

  fireEvent.change(screen.getByLabelText('Filter by status'), { target: { value: Status.Failed } })
  await screen.findByRole('alert')
  expect(historyRows().queryByRole('button', { name: /Feature delivery/ })).toBeNull()
  expect(screen.queryByText('No matching executions.')).toBeNull()
})

test('history says when nothing matches', async () => {
  listRunsMock.mockResolvedValue(noRuns)
  render(<History openRun={vi.fn()} />)
  await screen.findByText('No matching executions.')
})

test('a workflow filter that fails to load says so and can be tried again, with the runs usable', async () => {
  listWorkflowsMock.mockRejectedValueOnce(new Error('boom'))
  render(<History openRun={vi.fn()} />)
  expect((await screen.findByRole('alert')).textContent).toContain('Could not load workflows.')
  await historyRows().findByRole('button', { name: /Feature delivery/ })

  fireEvent.click(screen.getByRole('button', { name: 'Try again' }))
  await screen.findByRole('option', { name: 'Release check' })
  expect(screen.queryByRole('alert')).toBeNull()
})

test('the project filter works from the keyboard and stays clearable after its project is removed', async () => {
  render(<History openRun={vi.fn()} />)
  const trigger = screen.getByRole('button', { name: /Filter by project/ })
  trigger.focus()
  // Enter or Space on a button is a click.
  fireEvent.click(trigger)
  await screen.findByRole('button', { name: /^atlas-web/ })
  const search = screen.getByRole('searchbox', { name: 'Search projects' })
  await waitFor(() => expect(document.activeElement).toBe(search))
  fireEvent.change(search, { target: { value: 'web' } })
  fireEvent.keyDown(search, { key: 'Enter' })
  await waitFor(() => expect(listRunsMock).toHaveBeenLastCalledWith(expect.objectContaining({ projectId: 'proj-2' })))
  expect(document.activeElement).toBe(trigger)
  expect(trigger.textContent).toContain('atlas-web')

  listProjectsMock.mockResolvedValue([])
  await act(async () => { window.dispatchEvent(new Event(PROJECTS_CHANGED)) })
  expect(trigger.textContent).toContain('atlas-web')
  const clear = screen.getByRole('button', { name: 'Clear filters' })
  clear.focus()
  fireEvent.click(clear)
  expect(document.activeElement).toBe(screen.getByLabelText('Search executions'))
  expect(trigger.textContent).toContain('All projects')
  await waitFor(() => expect(listRunsMock).toHaveBeenLastCalledWith(expect.objectContaining({ projectId: '' })))
})

const overview = () => render(<Overview openRun={vi.fn()} openExecutions={vi.fn()} openProjects={vi.fn()} />)

test('overview has one failure for the page, and each section its own empty message', async () => {
  listRunsMock.mockRejectedValueOnce(new Error('boom'))
  overview()
  expect((await screen.findByRole('alert')).textContent).toContain('Could not load the overview.')
  expect(screen.queryByText(/^No /)).toBeNull()
  expect(screen.queryByRole('button', { name: 'View pending' })).toBeNull()

  listRunsMock.mockResolvedValue(noRuns)
  fireEvent.click(screen.getByRole('button', { name: 'Try again' }))
  await screen.findByText('No pending decisions.')
  screen.getByText('No active runs.')
  screen.getByText('No recent failures.')
  expect(screen.queryByRole('alert')).toBeNull()
})

test('overview keeps its buttons when the data arrives, and its content when a refresh fails', async () => {
  overview()
  const view = screen.getByRole('button', { name: 'View pending' })
  view.focus()
  expect(screen.getAllByText('Loading')).toHaveLength(4)
  await screen.findByRole('list', { name: 'Pending decisions' })
  expect(document.activeElement).toBe(view)
  expect(screen.queryByText(/run-gate/)).toBeNull()

  listRunsMock.mockRejectedValue(new Error('boom'))
  act(() => { window.dispatchEvent(new Event(EXECUTIONS_UPDATED_EVENT)) })
  await screen.findByRole('alert')
  screen.getByRole('list', { name: 'Pending decisions' })
})
