import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { useRef, useState } from 'react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import { Status, type RunDetail } from '../../bindings/github.com/minhntothex/vela/internal/storage/models'
import { WorktreeFact, WorktreePanel } from './WorktreePanel'

const runsApi = vi.hoisted(() => ({
  RemoveWorktree: vi.fn(),
  ShowWorktree: vi.fn(),
}))

vi.mock('../../bindings/github.com/minhntothex/vela/internal/app/runs', () => runsApi)

function makeDetail(overrides: Partial<RunDetail> = {}): RunDetail {
  return {
    runId: 'run-wt-1',
    projectId: 'proj-1',
    projectName: 'atlas',
    workflowId: 'wf-1',
    workflowVersionId: 'ver-1',
    workflowName: 'Feature review',
    status: Status.Completed,
    nextStep: 1,
    lastSequence: 5,
    startedAt: '2026-01-01T10:00:00Z',
    updatedAt: '2026-01-01T10:01:00Z',
    inputs: null,
    steps: [],
    approvals: null,
    pendingPermissions: null,
    worktree: {
      folder: '/worktrees/run-wt-1',
      branch: 'vela/feature-review-runwt1',
      base: 'a3b4c5d6e7f8091a2b3c4d5e6f7a8b9c0d1e2f3a',
    },
    ...overrides,
  }
}

function Harness({ detail, onRunChanged = vi.fn() }: { detail: RunDetail; onRunChanged?: () => void }) {
  const [open, setOpen] = useState(false)
  const triggerRef = useRef<HTMLButtonElement>(null)
  return <div>
    <WorktreeFact detail={detail} open={open} triggerRef={triggerRef} onToggle={() => setOpen(v => !v)} />
    <WorktreePanel
      detail={detail}
      open={open}
      onClose={returnFocus => {
        setOpen(false)
        if (returnFocus) triggerRef.current?.focus()
      }}
      onRunChanged={onRunChanged}
    />
  </div>
}

beforeEach(() => {
  runsApi.RemoveWorktree.mockReset()
  runsApi.ShowWorktree.mockReset().mockResolvedValue(undefined)
})

afterEach(cleanup)

test('disclosure is closed by default, opens with details, closes on Escape and calls ShowWorktree', async () => {
  render(<Harness detail={makeDetail()} />)
  const trigger = screen.getByRole('button', { name: 'vela/feature-review-runwt1' })
  expect(trigger.getAttribute('aria-expanded')).toBe('false')
  expect(screen.queryByRole('region', { name: 'Worktree' })).toBeNull()

  fireEvent.click(trigger)
  expect(trigger.getAttribute('aria-expanded')).toBe('true')
  const region = screen.getByRole('region', { name: 'Worktree' })
  expect(region.textContent).toContain('/worktrees/run-wt-1')
  expect(region.textContent).toContain('a3b4c5d')

  const finder = screen.getByRole('button', { name: 'Show in Finder' })
  fireEvent.click(finder)
  await waitFor(() => expect(runsApi.ShowWorktree).toHaveBeenCalledWith('run-wt-1'))

  // Escape closes the panel and returns focus to the trigger.
  finder.focus()
  fireEvent.keyDown(region, { key: 'Escape' })
  expect(screen.queryByRole('region', { name: 'Worktree' })).toBeNull()
  expect(document.activeElement).toBe(trigger)
})

test.each([
  [Status.Completed, true],
  [Status.Failed, true],
  [Status.Cancelled, true],
  [Status.Interrupted, false],
  [Status.Running, false],
  [Status.Paused, false],
  [Status.AwaitingApproval, false],
  [Status.Pending, false],
])('status %s shows Review changes and Remove worktree = %s', (status, expectActions) => {
  render(<Harness detail={makeDetail({ status })} />)
  fireEvent.click(screen.getByRole('button', { name: 'vela/feature-review-runwt1' }))
  const remove = screen.queryByRole('button', { name: 'Remove worktree' })
  const review = screen.queryByRole('button', { name: 'Review changes' })
  expect(Boolean(remove)).toBe(expectActions)
  expect(Boolean(review)).toBe(expectActions)
  if (expectActions) {
    const buttons = screen.getAllByRole('button').map(b => b.textContent)
    expect(buttons.indexOf('Review changes')).toBeLessThan(buttons.indexOf('Show in Finder'))
  }
})

test('Remove worktree disables while running, handles kept/removed branch, declined confirmation and failure', async () => {
  const onRunChanged = vi.fn()
  let finish!: (value: { branch: string; branchKept: boolean }) => void
  runsApi.RemoveWorktree.mockReturnValueOnce(new Promise(resolve => { finish = resolve }))

  render(<Harness detail={makeDetail()} onRunChanged={onRunChanged} />)
  fireEvent.click(screen.getByRole('button', { name: 'vela/feature-review-runwt1' }))
  const removeBtn = screen.getByRole('button', { name: 'Remove worktree' }) as HTMLButtonElement
  removeBtn.focus()
  fireEvent.click(removeBtn)
  expect(removeBtn.disabled).toBe(true)
  expect(removeBtn.getAttribute('aria-busy')).toBe('true')

  finish({ branch: 'vela/feature-review-runwt1', branchKept: true })
  const removed = await screen.findByText('Worktree removed. Branch vela/feature-review-runwt1 was kept.')
  expect(document.activeElement).toBe(removed)
  expect(onRunChanged).toHaveBeenCalledTimes(1)

  // Removed branch message.
  cleanup()
  runsApi.RemoveWorktree.mockResolvedValueOnce({ branch: 'vela/feature-review-runwt1', branchKept: false })
  render(<Harness detail={makeDetail()} onRunChanged={onRunChanged} />)
  fireEvent.click(screen.getByRole('button', { name: 'vela/feature-review-runwt1' }))
  fireEvent.click(screen.getByRole('button', { name: 'Remove worktree' }))
  await screen.findByText('Worktree removed. Branch vela/feature-review-runwt1 was removed because it had no commits of its own.')

  // Declined confirmation says nothing.
  cleanup()
  runsApi.RemoveWorktree.mockRejectedValueOnce(new Error('Confirmation was cancelled.'))
  render(<Harness detail={makeDetail()} onRunChanged={onRunChanged} />)
  fireEvent.click(screen.getByRole('button', { name: 'vela/feature-review-runwt1' }))
  fireEvent.click(screen.getByRole('button', { name: 'Remove worktree' }))
  await waitFor(() => expect(runsApi.RemoveWorktree).toHaveBeenCalled())
  expect(screen.queryByRole('alert')).toBeNull()
  expect(screen.queryByRole('status')).toBeNull()

  // Failure shows error Notice.
  runsApi.RemoveWorktree.mockRejectedValueOnce(new Error('What would be lost has changed. Look again. Nothing was removed.'))
  fireEvent.click(screen.getByRole('button', { name: 'Remove worktree' }))
  await screen.findByText('What would be lost has changed. Look again. Nothing was removed.')
})

test('missing worktree shows Worktree removed with branch and no Finder or Remove buttons', () => {
  render(<Harness detail={makeDetail({
    worktree: {
      folder: '/worktrees/run-wt-1',
      branch: 'vela/feature-review-runwt1',
      base: 'a3b4c5d6e7f8091a2b3c4d5e6f7a8b9c0d1e2f3a',
      missing: true,
    },
  })} />)
  expect(screen.getByText('Worktree removed')).toBeTruthy()
  expect(screen.getByText('vela/feature-review-runwt1')).toBeTruthy()
  expect(screen.queryByRole('button', { name: 'Show in Finder' })).toBeNull()
  expect(screen.queryByRole('button', { name: 'Remove worktree' })).toBeNull()
  expect(screen.queryByRole('button', { name: 'Review changes' })).toBeNull()
})

test('published commits and pushes show in WorktreePanel, and as a disclosure when worktree is missing', () => {
  const records = {
    commits: [{
      commitHash: '11223344556677889900aabbccddeeff00112233',
      parentHash: 'a3b4c5d6e7f8091a2b3c4d5e6f7a8b9c0d1e2f3a',
      treeHash: '99887766554433221100ffeeddccbbaa99887766',
      branch: 'vela/feature-review-runwt1',
      name: 'Alex',
      email: 'alex@example.com',
      message: 'Fix bug',
      createdAt: '2026-01-01T10:02:00Z',
    }],
    pushes: [
      { commitHash: '11223344556677889900aabbccddeeff00112233', branch: 'vela/feature-review-runwt1', remote: 'origin', url: 'git@example.com:a/b.git', result: 'pushed', createdAt: '2026-01-01T10:03:00Z' },
      { commitHash: '11223344556677889900aabbccddeeff00112233', branch: 'vela/feature-review-runwt1', remote: 'backup', url: 'git@example.com:a/b.git', result: 'failed', createdAt: '2026-01-01T10:04:00Z' },
      { commitHash: '11223344556677889900aabbccddeeff00112233', branch: 'vela/feature-review-runwt1', remote: 'stage', url: 'git@example.com:a/b.git', result: 'unknown', createdAt: '2026-01-01T10:05:00Z' },
    ],
  }
  render(<Harness detail={makeDetail(records)} />)
  fireEvent.click(screen.getByRole('button', { name: 'vela/feature-review-runwt1' }))
  screen.getByText('Committed 1122334')
  screen.getByText('Pushed 1122334 to origin')
  screen.getByText('Push of 1122334 to backup failed')
  screen.getByText('Push of 1122334 to stage — result not known')

  // Missing worktree with records becomes a disclosure whose panel holds only the records.
  cleanup()
  render(<Harness detail={makeDetail({
    ...records,
    worktree: {
      folder: '/worktrees/run-wt-1',
      branch: 'vela/feature-review-runwt1',
      base: 'a3b4c5d6e7f8091a2b3c4d5e6f7a8b9c0d1e2f3a',
      missing: true,
    },
  })} />)
  const trigger = screen.getByRole('button', { name: /Worktree removed/ })
  expect(trigger.getAttribute('aria-expanded')).toBe('false')
  fireEvent.click(trigger)
  const region = screen.getByRole('region', { name: 'Worktree' })
  expect(region.textContent).toContain('Committed 1122334')
  expect(region.textContent).toContain('Pushed 1122334 to origin')
  expect(screen.queryByRole('button', { name: 'Review changes' })).toBeNull()
  expect(screen.queryByRole('button', { name: 'Show in Finder' })).toBeNull()
  expect(screen.queryByRole('button', { name: 'Remove worktree' })).toBeNull()
})
