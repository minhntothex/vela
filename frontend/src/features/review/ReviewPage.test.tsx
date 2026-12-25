import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import type { ChangeReview } from '../../bindings/github.com/minhntothex/vela/internal/app/models'
import { LineOp, type FileDiff } from '../../bindings/github.com/minhntothex/vela/internal/gitrepo/models'
import { ReviewPage } from './ReviewPage'

const runsApi = vi.hoisted(() => ({
  PrepareChange: vi.fn(),
  ChangeFile: vi.fn(),
  CommitChange: vi.fn(),
  PushChange: vi.fn(),
}))

const execApi = vi.hoisted(() => ({
  GetRunSnapshot: vi.fn(),
}))

vi.mock('../../bindings/github.com/minhntothex/vela/internal/app/runs', () => runsApi)
vi.mock('../../bindings/github.com/minhntothex/vela/internal/app/executions', () => execApi)

function makeReview(overrides: Partial<ChangeReview> = {}): ChangeReview {
  return {
    token: 'tok-1',
    runId: 'run-1',
    base: 'a3b4c5d6e7f8091a2b3c4d5e6f7a8b9c0d1e2f3a',
    parent: 'b1c2d3e4f5a678901234567890abcdef12345678',
    branch: 'vela/feature-run1',
    tree: '9a8b7c6d5e4f3a2b1c0d9e8f7a6b5c4d3e2f1a0b',
    unchanged: false,
    files: [
      { path: 'a.go', kind: 'modified', oldMode: '100644', newMode: '100644', added: 3, removed: 1 },
      { path: 'new.go', kind: 'added', oldMode: '000000', newMode: '100644', added: 2, removed: 0 },
      { path: 'old.go', kind: 'deleted', oldMode: '100644', newMode: '000000', added: 0, removed: 2 },
      { path: 'docs/new.md', oldPath: 'docs/old.md', kind: 'renamed', oldMode: '100644', newMode: '100644', added: 1, removed: 1 },
      { path: 'link.txt', kind: 'type', oldMode: '100644', newMode: '120000', added: 0, removed: 0 },
      { path: 'bin.png', kind: 'modified', oldMode: '100644', newMode: '100644', binary: true, oldSize: 1024, newSize: 2048 },
      { path: 'run.sh', kind: 'modified', oldMode: '100644', newMode: '100755', added: 0, removed: 0 },
      { path: 'stop.sh', kind: 'modified', oldMode: '100755', newMode: '100644', added: 0, removed: 0 },
    ],
    filesTotal: 8,
    filesHidden: 0,
    commits: [],
    commitsTotal: 0,
    identity: { id: 'work', name: 'Alex Work', email: 'work@example.com', source: 'project' },
    identities: [
      { id: 'work', name: 'Alex Work', email: 'work@example.com' },
      { id: 'home', name: 'Alex Home', email: 'home@example.com' },
    ],
    gitIdentity: { name: 'Alex Git', email: 'git@example.com' },
    remotes: [
      { name: 'origin', url: 'git@example.com:team/repo.git', canPush: true },
      { name: 'mirror', url: 'https://mirror.example.com/repo.git', canPush: false, pushReason: 'This remote has more than one push URL.' },
    ],
    ...overrides,
  }
}

beforeEach(() => {
  window.history.replaceState(null, '', '#/review/run-1')
  runsApi.PrepareChange.mockReset()
  runsApi.ChangeFile.mockReset()
  runsApi.CommitChange.mockReset()
  runsApi.PushChange.mockReset()
  execApi.GetRunSnapshot.mockReset().mockResolvedValue({ workflowName: 'Feature review' })
})

afterEach(cleanup)

test('renders every file row kind, mode, binary, lazy ChangeFile once per file, hunks, hidden lines, and empty diff', async () => {
  runsApi.PrepareChange.mockResolvedValue(makeReview({ filesTotal: 10, filesHidden: 2 }))
  const diffMap: Record<string, FileDiff> = {
    'a.go': {
      binary: false,
      hidden: 15,
      hunks: [
        { oldStart: 12, newStart: 12, blocks: [{ op: LineOp.LineAdded, lines: ['+line\n'] }] },
        { oldStart: 30, newStart: 33, blocks: [{ op: LineOp.LineRemoved, lines: ['-old\n'] }] },
      ],
    },
    'run.sh': { binary: false, hidden: 0, hunks: [] },
  }
  runsApi.ChangeFile.mockImplementation(async (_tok: string, path: string) => diffMap[path])

  render(<ReviewPage runId="run-1" />)
  await screen.findByText('vela/feature-run1')
  screen.getByText('Feature review')
  screen.getByText('a3b4c5d')
  screen.getByText(/Changes · 10 files \(\+6 −4\)/)
  screen.getByText(/2 files are not listed/)

  // Kinds, rename, modes, binary (no button for binary).
  screen.getByText('Added')
  screen.getByText('Deleted')
  screen.getByText('Renamed')
  screen.getByText('docs/old.md → docs/new.md')
  screen.getByText('Type changed')
  screen.getByText(/100644 → 120000/)
  screen.getByText(/Now executable/)
  screen.getByText(/No longer executable/)
  screen.getByText(/Binary · 1,024 bytes → 2,048 bytes/)
  expect(screen.queryByRole('button', { name: /bin\.png/ })).toBeNull()

  // Opening a.go loads once; closing and reopening does not call ChangeFile again.
  const aBtn = screen.getByRole('button', { name: /a\.go/ })
  expect(aBtn.getAttribute('aria-expanded')).toBe('false')
  fireEvent.click(aBtn)
  await screen.findByText('Line 12')
  screen.getByText('Line 30 → 33')
  screen.getByText('15 more lines are not shown.')
  expect(runsApi.ChangeFile).toHaveBeenCalledTimes(1)
  expect(runsApi.ChangeFile).toHaveBeenCalledWith('tok-1', 'a.go')

  fireEvent.click(aBtn)
  fireEvent.click(aBtn)
  expect(runsApi.ChangeFile).toHaveBeenCalledTimes(1)

  // Empty hunks shows no-content-change message.
  fireEvent.click(screen.getByRole('button', { name: /run\.sh/ }))
  await screen.findByText('File content did not change.')
})

test('shows published commits/pushes, step commits, and nothing-to-commit state without form', async () => {
  runsApi.PrepareChange.mockResolvedValue(makeReview({
    unchanged: true,
    files: [],
    filesTotal: 0,
    commitsTotal: 0,
    recordedCommits: [{
      commitHash: '1111111222222233333333444444445555555566',
      parentHash: 'a3b4c5d6e7f8091a2b3c4d5e6f7a8b9c0d1e2f3a',
      treeHash: '9a8b7c6d5e4f3a2b1c0d9e8f7a6b5c4d3e2f1a0b',
      branch: 'vela/feature-run1',
      name: 'Alex',
      email: 'alex@example.com',
      message: 'First line\nSecond line',
      createdAt: '2026-01-01T10:00:00Z',
    }],
    recordedPushes: [
      { commitHash: '1111111222222233333333444444445555555566', branch: 'vela/feature-run1', remote: 'origin', url: 'git@example.com:a/b.git', result: 'pushed', createdAt: '2026-01-01T10:01:00Z' },
      { commitHash: '1111111222222233333333444444445555555566', branch: 'vela/feature-run1', remote: 'stage', url: 'git@example.com:a/b.git', result: 'unknown', createdAt: '2026-01-01T10:02:00Z' },
      { commitHash: '1111111222222233333333444444445555555566', branch: 'vela/feature-run1', remote: 'backup', url: 'git@example.com:a/b.git', result: 'failed', createdAt: '2026-01-01T10:03:00Z' },
    ],
  }))
  render(<ReviewPage runId="run-1" />)
  await screen.findByText('There is nothing to commit.')
  screen.getByText('Published by Vela')
  screen.getByText('First line')
  screen.getByText('Pushed')
  screen.getByText('Not known')
  screen.getByText('It may have arrived on the remote; pushing again is safe.')
  screen.getByText('Failed')
  expect(screen.queryByRole('button', { name: /Commit/ })).toBeNull()
  expect(screen.queryByRole('button', { name: /Push/ })).toBeNull()
})

test('identities: project, git, none with saved, and none without saved', async () => {
  // 1. Project identity.
  runsApi.PrepareChange.mockResolvedValueOnce(makeReview())
  render(<ReviewPage runId="run-1" />)
  await screen.findByText('Chosen in the project.')
  expect((screen.getByLabelText(/Author/) as HTMLSelectElement).value).toBe('id:work')

  // 2. Git identity.
  cleanup()
  runsApi.PrepareChange.mockResolvedValueOnce(makeReview({
    identity: { name: 'Alex Git', email: 'git@example.com', source: 'git' },
  }))
  render(<ReviewPage runId="run-1" />)
  await screen.findByText('From Git in this worktree.')
  expect((screen.getByLabelText(/Author/) as HTMLSelectElement).value).toBe('git')

  // 3. None with saved identities: empty first option, required.
  cleanup()
  runsApi.PrepareChange.mockResolvedValueOnce(makeReview({
    identity: { source: 'none' },
    gitIdentity: undefined,
  }))
  render(<ReviewPage runId="run-1" />)
  await screen.findByRole('option', { name: 'Choose an identity…' })
  expect((screen.getByLabelText(/Author/) as HTMLSelectElement).value).toBe('')

  // 4. None without saved identities: no select, link to Settings.
  cleanup()
  runsApi.PrepareChange.mockResolvedValueOnce(makeReview({
    identity: { source: 'none' },
    identities: [],
    gitIdentity: undefined,
  }))
  render(<ReviewPage runId="run-1" />)
  await screen.findByText(/No commit identity is configured/)
  expect(screen.queryByLabelText(/Author/)).toBeNull()
  screen.getByRole('button', { name: 'Settings' })
})

test('notes, exact requests for commit alone, commit+push, push existing, and push when unchanged', async () => {
  runsApi.PrepareChange.mockResolvedValue(makeReview({
    commits: [
      { hash: 'cccccccccccccccccccccccccccccccccccccccc', subject: 'Step work', name: 'Bot', email: 'bot@example.com' },
    ],
    commitsTotal: 3,
    hooks: ['pre-commit', 'pre-push'],
    hasLfs: true,
    remotes: [
      {
        name: 'origin',
        url: 'git@example.com:team/repo.git',
        canPush: true,
        unpushedBeforeBase: 3,
        unpushedCommits: [
          { hash: '7777777111111111111111111111111111111111', subject: 'Earlier local', name: 'Alex', email: 'alex@example.com' },
        ],
      },
      { name: 'mirror', url: 'https://mirror.example.com/repo.git', canPush: false, pushReason: 'This remote has more than one push URL.' },
    ],
  }))
  runsApi.CommitChange.mockResolvedValue({ commit: 'ddddddd111111111111111111111111111111111' })
  runsApi.PushChange.mockResolvedValue({
    commit: 'cccccccccccccccccccccccccccccccccccccccc',
    branch: 'vela/feature-run1',
    remote: 'origin',
    pushed: true,
    result: 'pushed',
  })

  render(<ReviewPage runId="run-1" />)
  await screen.findByText('Commits made by steps')
  screen.getByText('Vela did not make these commits.')
  screen.getByText('(+2 more)')
  screen.getByText(/Repository hooks \(pre-commit, pre-push\) exist and do not run/)
  screen.getByText(/This change has files stored by Git LFS/)
  screen.getByText(/This remote has more than one push URL/)
  screen.getByText(/After the commit, this run can no longer be rerun from a step/)

  // Commit alone: exact request has no remote.
  fireEvent.change(screen.getByLabelText(/Commit message/), { target: { value: 'Ship fix' } })
  fireEvent.click(screen.getByRole('button', { name: 'Commit…' }))
  await waitFor(() => expect(runsApi.CommitChange).toHaveBeenCalledWith({
    token: 'tok-1',
    message: 'Ship fix',
    identityId: 'work',
  }))

  // Choose remote -> unpushed commits note appears + Commit and push… + Push existing commits only…
  fireEvent.change(screen.getByRole('combobox', { name: 'Push' }), { target: { value: 'origin' } })
  screen.getByText(/also sends 3 earlier commits before the base/)
  screen.getByText('Earlier local')

  // Push existing commits only…
  fireEvent.click(screen.getByRole('button', { name: 'Push existing commits only…' }))
  await waitFor(() => expect(runsApi.PushChange).toHaveBeenCalledWith({
    token: 'tok-1',
    remote: 'origin',
  }))

  // Commit and push…
  fireEvent.change(screen.getByLabelText(/Commit message/), { target: { value: 'Ship with push' } })
  fireEvent.click(screen.getByRole('button', { name: 'Commit and push…' }))
  await waitFor(() => expect(runsApi.CommitChange).toHaveBeenLastCalledWith({
    token: 'tok-1',
    message: 'Ship with push',
    identityId: 'work',
    remote: 'origin',
  }))

  // Unchanged with commitsTotal > 0: Push… is primary, no message/author/commit.
  cleanup()
  runsApi.PrepareChange.mockResolvedValue(makeReview({
    unchanged: true,
    files: [],
    filesTotal: 0,
    commits: [{ hash: 'cccccccccccccccccccccccccccccccccccccccc', subject: 'Step work', name: 'Bot', email: 'bot@example.com' }],
    commitsTotal: 1,
  }))
  render(<ReviewPage runId="run-1" />)
  const pushBtn = await screen.findByRole('button', { name: 'Push…' }) as HTMLButtonElement
  expect(pushBtn.disabled).toBe(true)
  expect(screen.queryByLabelText(/Commit message/)).toBeNull()
  fireEvent.change(screen.getByRole('combobox', { name: 'Push' }), { target: { value: 'origin' } })
  expect(pushBtn.disabled).toBe(false)
  fireEvent.click(pushBtn)
  await waitFor(() => expect(runsApi.PushChange).toHaveBeenLastCalledWith({ token: 'tok-1', remote: 'origin' }))
})

test('declined confirmation, stale review, failed push after commit + retry with new token, and focus', async () => {
  runsApi.PrepareChange
    .mockResolvedValueOnce(makeReview({ token: 'tok-1' }))
    .mockResolvedValueOnce(makeReview({
      token: 'tok-2',
      unchanged: true,
      files: [],
      filesTotal: 0,
      commitsTotal: 1,
      commits: [{ hash: 'eeeeeee111111111111111111111111111111111', subject: 'Fix', name: 'Alex Work', email: 'work@example.com' }],
    }))
    .mockResolvedValueOnce(makeReview({ token: 'tok-3', unchanged: true, files: [], filesTotal: 0, commitsTotal: 1 }))

  render(<ReviewPage runId="run-1" />)
  await screen.findByText('vela/feature-run1')
  fireEvent.change(screen.getByLabelText(/Commit message/), { target: { value: 'Fix' } })
  fireEvent.change(screen.getByRole('combobox', { name: 'Push' }), { target: { value: 'origin' } })

  // 1. Declined confirmation: no alert, form kept, focus returns to button.
  runsApi.CommitChange.mockRejectedValueOnce(new Error('Confirmation was cancelled.'))
  const btn = screen.getByRole('button', { name: 'Commit and push…' })
  btn.focus()
  fireEvent.click(btn)
  await waitFor(() => expect(runsApi.CommitChange).toHaveBeenCalledTimes(1))
  expect(screen.queryByRole('alert')).toBeNull()
  expect((screen.getByLabelText(/Commit message/) as HTMLTextAreaElement).value).toBe('Fix')
  await waitFor(() => expect(document.activeElement).toBe(btn))

  // 2. Stale review error: Notice + Refresh button, focus returns to button.
  runsApi.CommitChange.mockRejectedValueOnce(new Error('This review is out of date. Refresh it.'))
  fireEvent.click(btn)
  await screen.findByText('This review is out of date. Refresh it.')
  expect(screen.getAllByRole('button', { name: 'Refresh' }).length).toBeGreaterThanOrEqual(2)
  await waitFor(() => expect(document.activeElement).toBe(btn))

  // 3. Commit succeeds, push fails -> result banner takes focus, PrepareChange refreshes to tok-2, retry Push uses tok-2.
  runsApi.CommitChange.mockResolvedValueOnce({
    commit: 'eeeeeee111111111111111111111111111111111',
    pushed: false,
    pushResult: 'failed',
    pushMessage: 'Could not reach the remote repository.',
    indexNotice: 'The commit was made, but the worktree index was not updated.',
    recordError: 'The commit was made, but Vela could not record it in history.',
  })
  fireEvent.click(btn)
  const heading = await screen.findByText(/Committed/)
  const banner = heading.closest('[role="status"]')!
  expect(banner.textContent).toContain('Committed eeeeeee on vela/feature-run1.')
  expect(banner.textContent).toContain('Could not reach the remote repository.')
  expect(banner.textContent).toContain('The commit was made, but the worktree index was not updated.')
  expect(banner.textContent).toContain('The commit was made, but Vela could not record it in history.')
  await waitFor(() => expect(document.activeElement).toBe(banner))

  // Now page refreshed to tok-2 with unchanged: true; remote 'origin' was preserved across refresh.
  const retryPush = await screen.findByRole('button', { name: 'Push…' })
  runsApi.PushChange.mockResolvedValueOnce({
    commit: 'eeeeeee111111111111111111111111111111111',
    branch: 'vela/feature-run1',
    remote: 'origin',
    pushed: true,
    result: 'pushed',
  })
  fireEvent.click(retryPush)
  await waitFor(() => expect(runsApi.PushChange).toHaveBeenCalledWith({ token: 'tok-2', remote: 'origin' }))
})

test('refresh keeps form when identity remains, resets when identity is gone, and ignores late ChangeFile from old token', async () => {
  let rejectOldFile!: (err: Error) => void
  runsApi.ChangeFile.mockReturnValueOnce(new Promise((_res, rej) => { rejectOldFile = rej }))
  runsApi.PrepareChange
    .mockResolvedValueOnce(makeReview({ token: 'tok-old' }))
    .mockResolvedValueOnce(makeReview({ token: 'tok-new-1' }))
    .mockResolvedValueOnce(makeReview({
      token: 'tok-new-2',
      identity: { name: 'Alex Git', email: 'git@example.com', source: 'git' },
      identities: [{ id: 'work', name: 'Alex Work', email: 'work@example.com' }],
    }))

  render(<ReviewPage runId="run-1" />)
  await screen.findByText('vela/feature-run1')
  fireEvent.change(screen.getByLabelText(/Commit message/), { target: { value: 'Draft msg' } })
  fireEvent.change(screen.getByLabelText(/Author/), { target: { value: 'id:home' } })
  fireEvent.change(screen.getByRole('combobox', { name: 'Push' }), { target: { value: 'origin' } })

  // Start loading a.go under tok-old, then Refresh before it settles.
  fireEvent.click(screen.getByRole('button', { name: /a\.go/ }))
  fireEvent.click(screen.getByRole('button', { name: 'Refresh' }))
  await waitFor(() => expect(runsApi.PrepareChange).toHaveBeenCalledTimes(2))

  // Late rejection from tok-old must not show any error on tok-new-1.
  rejectOldFile(new Error('This review is out of date. Refresh it.'))
  await new Promise(r => setTimeout(r, 10))
  expect(screen.queryByRole('alert')).toBeNull()
  // File closed on refresh, form values kept.
  expect(screen.getByRole('button', { name: /a\.go/ }).getAttribute('aria-expanded')).toBe('false')
  expect((screen.getByLabelText(/Commit message/) as HTMLTextAreaElement).value).toBe('Draft msg')
  expect((screen.getByLabelText(/Author/) as HTMLSelectElement).value).toBe('id:home')
  expect((screen.getByLabelText(/^Push$/) as HTMLSelectElement).value).toBe('origin')

  // Second refresh where 'home' identity was removed falls back to new default ('git').
  fireEvent.click(screen.getByRole('button', { name: 'Refresh' }))
  await waitFor(() => expect(runsApi.PrepareChange).toHaveBeenCalledTimes(3))
  await waitFor(() => expect((screen.getByLabelText(/Author/) as HTMLSelectElement).value).toBe('git'))
  expect((screen.getByLabelText(/Commit message/) as HTMLTextAreaElement).value).toBe('Draft msg')
})
