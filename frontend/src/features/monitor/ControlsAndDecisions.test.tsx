import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { useLayoutEffect } from 'react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import type { ControlPreview, PermissionInteraction, ReplayPage, ResolvedStepInputs, RunResult } from '../../bindings/github.com/minhntothex/vela/internal/app/models'
import type { LogPage } from '../../bindings/github.com/minhntothex/vela/internal/artifacts/models'
import { Status, type HistoryPage, type RunDetail } from '../../bindings/github.com/minhntothex/vela/internal/storage/models'
import { Vela } from '../../Vela'
import { DecisionPanel } from './DecisionPanel'
import { LiveMonitor } from './LiveMonitor'

vi.mock('@wailsio/runtime', () => ({
  Events: {
    On: vi.fn(() => () => {}),
  },
}))

const execApi = vi.hoisted(() => ({
  ListRuns: vi.fn(),
  GetRunSnapshot: vi.fn(),
  ReplayRunEvents: vi.fn(),
  ReadAttemptLogs: vi.fn(),
  SaveAttemptLogs: vi.fn(),
  SaveArtifact: vi.fn(),
  PreviewArtifact: vi.fn(),
  GetResolvedStepInputs: vi.fn(),
}))

const runsApi = vi.hoisted(() => ({
  PreviewControl: vi.fn(),
  PauseRun: vi.fn(),
  CancelActiveRun: vi.fn(),
  ResumeRun: vi.fn(),
  RetryStep: vi.fn(),
  SkipStep: vi.fn(),
  RerunFromStep: vi.fn(),
  RunAgain: vi.fn(),
  DecideApproval: vi.fn(),
  ReopenApproval: vi.fn(),
  PermissionInteractions: vi.fn(),
  RespondPermission: vi.fn(),
  PreviewRun: vi.fn(),
  StartRun: vi.fn(),
  CancelRun: vi.fn(),
}))

vi.mock('../../bindings/github.com/minhntothex/vela/internal/app/executions', () => execApi)
vi.mock('../../bindings/github.com/minhntothex/vela/internal/app/runs', () => runsApi)
const workflowApi = vi.hoisted(() => ({
  ListWorkflows: vi.fn(async (): Promise<unknown[]> => []),
  ListProjects: vi.fn(async (): Promise<unknown[]> => []),
  GetWorkflow: vi.fn(),
  ReviewWorkflow: vi.fn(),
}))

vi.mock('../../bindings/github.com/minhntothex/vela/internal/app/management', () => ({
  ...workflowApi,
  ProjectLogo: async () => '',
  ListProfiles: async () => [],
  Settings: async () => ({ theme: 'system', defaultWorkspace: '', retentionDays: 0, notifications: false }),
}))
vi.mock('../../bindings/github.com/minhntothex/vela/internal/app/local', () => ({
  SetTheme: async () => {},
  StorageUsage: async () => ({ databaseBytes: 0, artifactBytes: 0, artifactCount: 0 }),
}))

const emptyLogs: LogPage = {
  entries: [],
  startOffset: 0,
  endOffset: 0,
  nextCursor: 0,
  totalBytes: 0,
  hasOlder: false,
  hasMore: false,
}

function makeSteps(overrides: {
  testStatus?: Status
  approveStatus?: Status
  summaryStatus?: Status
  reusedPlanFrom?: string
} = {}) {
  return [
    {
      stepId: 'plan',
      position: 0,
      kind: 'agent',
      disabled: false,
      status: Status.Completed,
      agent: 'claude',
      profile: 'Read only',
      reusedFrom: overrides.reusedPlanFrom
        ? { runId: overrides.reusedPlanFrom, stepId: 'plan', attemptId: 'att-plan-1' }
        : null,
      attempts: overrides.reusedPlanFrom ? [] : [{
        id: 'att-plan-1',
        number: 1,
        status: Status.Completed,
        startedAt: '2026-01-01T10:00:00Z',
        finishedAt: '2026-01-01T10:00:10Z',
        artifacts: [],
      }],
    },
    {
      stepId: 'implement',
      position: 1,
      kind: 'agent',
      disabled: false,
      status: Status.Completed,
      agent: 'codex',
      profile: 'Local dev',
      attempts: [{
        id: 'att-impl-1',
        number: 1,
        status: Status.Completed,
        startedAt: '2026-01-01T10:00:11Z',
        finishedAt: '2026-01-01T10:00:25Z',
        artifacts: [],
      }],
    },
    {
      stepId: 'test',
      position: 2,
      kind: 'command',
      disabled: false,
      status: overrides.testStatus ?? Status.Failed,
      attempts: overrides.testStatus === Status.Completed
        ? [
          { id: 'att-test-1', number: 1, status: Status.Failed, reason: 'exit status 1', startedAt: '2026-01-01T10:00:26Z', finishedAt: '2026-01-01T10:00:30Z', artifacts: [] },
          { id: 'att-test-2', number: 2, status: Status.Completed, startedAt: '2026-01-01T10:00:31Z', finishedAt: '2026-01-01T10:00:35Z', artifacts: [] },
        ]
        : [{ id: 'att-test-1', number: 1, status: Status.Failed, reason: 'exit status 1', startedAt: '2026-01-01T10:00:26Z', finishedAt: '2026-01-01T10:00:30Z', artifacts: [] }],
    },
    {
      stepId: 'approve',
      position: 3,
      kind: 'approval',
      disabled: false,
      status: overrides.approveStatus ?? Status.Pending,
      action: 'Show diff summary',
      target: 'summary',
      attempts: [],
    },
    {
      stepId: 'summary',
      position: 4,
      kind: 'command',
      disabled: false,
      status: overrides.summaryStatus ?? Status.Pending,
      attempts: overrides.summaryStatus === Status.Completed
        ? [{ id: 'att-sum-1', number: 1, status: Status.Completed, startedAt: '2026-01-01T10:00:40Z', finishedAt: '2026-01-01T10:00:42Z', artifacts: [] }]
        : [],
    },
  ]
}

beforeEach(() => {
  window.sessionStorage.clear()
  window.history.replaceState(null, '', '/')
  vi.clearAllMocks()
  execApi.ListRuns.mockResolvedValue({ items: [], nextCursor: '', hasMore: false } satisfies HistoryPage)
  execApi.ReadAttemptLogs.mockResolvedValue(emptyLogs)
  execApi.ReplayRunEvents.mockResolvedValue({ runId: '', events: [], lastSequence: 0, hasMore: false } satisfies ReplayPage)
  runsApi.PermissionInteractions.mockResolvedValue([] satisfies PermissionInteraction[])
})

afterEach(() => {
  cleanup()
  window.history.replaceState(null, '', '/')
})

// A *ByRole query over the whole app computes a role and name for every element
// under it, and the first one also warms up the tools. Find the element by label or
// text, which still fails on a duplicate,
// then check its role and name among its siblings.
const buttonRole = (el: HTMLElement, name: string | RegExp) => within(el.parentElement!).getByRole('button', { name })
// The section has the run's name while its snapshot is still loading; the workflow heading does not.
const loadedRun = (id: string, workflow: string) => screen.findByText(workflow, { selector: `section[aria-label="Run ${id}"] h2` })
test('exercises failure, retry, rejection feedback, linked rerun, and approval through Vela UI', async () => {
  const evidenceArt = {
    runId: 'run-parent',
    stepId: 'test',
    attemptId: 'att-test-2',
    name: 'results',
    source: 'stdout',
    filename: 'tests.txt',
    size: 64,
    sha256: 'aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa',
  }

  let parentState: RunDetail = {
    runId: 'run-parent',
    projectName: 'atlas-api',
    workflowId: 'wf-1',
    workflowVersionId: 'ver-1',
    workflowName: 'Feature delivery',
    status: Status.Failed,
    nextStep: 2,
    lastSequence: 6,
    startedAt: '2026-01-01T10:00:00Z',
    updatedAt: '2026-01-01T10:00:30Z',
    inputs: { task: 'cursor pagination' },
    steps: makeSteps({ testStatus: Status.Failed }),
    approvals: [],
    pendingPermissions: [],
  }

  let childState: RunDetail = {
    runId: 'run-child',
    parentRunId: 'run-parent',
    projectName: 'atlas-api',
    workflowId: 'wf-1',
    workflowVersionId: 'ver-1',
    workflowName: 'Feature delivery',
    status: Status.AwaitingApproval,
    nextStep: 3,
    lastSequence: 9,
    startedAt: '2026-01-01T10:01:00Z',
    updatedAt: '2026-01-01T10:01:30Z',
    fromStep: 'implement',
    feedback: 'Cover empty cursor case',
    inputs: { task: 'cursor pagination' },
    steps: makeSteps({ testStatus: Status.Completed, approveStatus: Status.AwaitingApproval, reusedPlanFrom: 'run-parent' }),
    pendingApproval: {
      id: 'gate-child-1',
      stepId: 'approve',
      target: 'summary',
      action: 'Show diff summary',
      decision: 'pending',
      evidenceVersion: 'bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb',
      expiresMs: Date.now() + 60_000,
      createdMs: Date.now(),
      evidence: [{ ...evidenceArt, runId: 'run-child' }],
    },
    approvals: [],
    pendingPermissions: [],
  }

  execApi.GetRunSnapshot.mockImplementation(async (id: string) => id === 'run-child' ? childState : parentState)

  runsApi.PreviewControl.mockImplementation(async (req: { action: string; stepId: string }): Promise<ControlPreview> => {
    if (req.action === 'retry') {
      return {
        action: 'retry',
        allowed: true,
        reusedSteps: ['plan', 'implement'],
        stepsToRun: ['test', 'approve', 'summary'],
        summary: 'Retry failed step test in place.',
        sequence: 6,
      }
    }
    return {
      action: 'rerun',
      allowed: true,
      reusedSteps: ['plan'],
      stepsToRun: ['implement', 'test', 'approve', 'summary'],
      invalidatedSteps: ['implement', 'test'],
      summary: 'Create a linked rerun starting from implement.',
      needsFeedback: true,
      sequence: 10,
    }
  })

  runsApi.RetryStep.mockImplementation(async (): Promise<RunResult> => {
    parentState = {
      ...parentState,
      status: Status.AwaitingApproval,
      nextStep: 3,
      lastSequence: 8,
      steps: makeSteps({ testStatus: Status.Completed, approveStatus: Status.AwaitingApproval }),
      pendingApproval: {
        id: 'gate-parent-1',
        stepId: 'approve',
        target: 'summary',
        action: 'Show diff summary',
        decision: 'pending',
        evidenceVersion: 'aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa',
        expiresMs: Date.now() + 60_000,
        createdMs: Date.now(),
        evidence: [evidenceArt],
      },
    }
    return { id: 'run-parent', status: 'awaiting_approval', step: 'approve', cleanupUncertain: false }
  })

  runsApi.DecideApproval.mockImplementation(async (req: { runId: string; decision: string; feedback: string }): Promise<RunResult> => {
    if (req.runId === 'run-parent' && req.decision === 'rejected') {
      parentState = {
        ...parentState,
        status: Status.Cancelled,
        lastSequence: 10,
        steps: makeSteps({ testStatus: Status.Completed, approveStatus: Status.Cancelled }),
        pendingApproval: null,
        approvals: [{
          id: 'gate-parent-1',
          stepId: 'approve',
          target: 'summary',
          action: 'Show diff summary',
          decision: 'rejected',
          feedback: req.feedback,
          evidenceVersion: 'aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa',
          expiresMs: Date.now() + 60_000,
          createdMs: Date.now(),
        }],
      }
      return { id: 'run-parent', status: 'cancelled', step: 'approve', cleanupUncertain: false }
    }
    childState = {
      ...childState,
      status: Status.Completed,
      nextStep: 5,
      lastSequence: 12,
      steps: makeSteps({
        testStatus: Status.Completed,
        approveStatus: Status.Completed,
        summaryStatus: Status.Completed,
        reusedPlanFrom: 'run-parent',
      }),
      pendingApproval: null,
    }
    return { id: 'run-child', status: 'completed', step: '', cleanupUncertain: false }
  })

  runsApi.RerunFromStep.mockResolvedValue({
    id: 'run-child',
    status: 'awaiting_approval',
    step: 'approve',
    cleanupUncertain: false,
  } satisfies RunResult)

  // Open Vela directly at the failed parent run.
  window.history.replaceState(null, '', '/#/runs/run-parent')
  render(<Vela info={Promise.resolve({ platform: 'darwin', architecture: 'arm64' })} />)

  await loadedRun('run-parent', 'Feature delivery')
  const alerts = document.querySelectorAll('[role="alert"]')
  expect(alerts).toHaveLength(1)
  expect(within(alerts[0].parentElement!).getByRole('alert').textContent).toContain('exit status 1')

  // 1. Retry failed step after reviewing which steps will run.
  fireEvent.click(buttonRole(screen.getByText('Retry test', { selector: 'button' }), 'Retry test'))
  const confirmRetry = await screen.findByLabelText('Confirm execution action', { selector: '[role="region"]' })
  within(confirmRetry).getByText('plan, implement')
  within(confirmRetry).getByText('test, approve, summary')
  fireEvent.click(within(confirmRetry).getByRole('button', { name: 'Confirm' }))

  // 2. Workflow approval panel appears; reject with feedback.
  const approvalPanel = await screen.findByLabelText('Workflow approval', { selector: 'section' })
  within(approvalPanel).getByText('Workflow decision')
  within(approvalPanel).getByRole('button', { name: 'Inspect tests.txt' })
  fireEvent.change(within(approvalPanel).getByLabelText('Approval feedback'), {
    target: { value: 'Cover empty cursor case' },
  })
  fireEvent.click(within(approvalPanel).getByRole('button', { name: 'Reject' }))

  expect(runsApi.DecideApproval).toHaveBeenCalledWith(expect.objectContaining({
    runId: 'run-parent',
    stepId: 'approve',
    approvalId: 'gate-parent-1',
    decision: 'rejected',
    feedback: 'Cover empty cursor case',
  }))

  // 3. Click "Rerun with feedback", verify prefilled feedback & step impact, confirm linked rerun.
  const rerunBtn = buttonRole(await screen.findByText('Rerun with feedback', { selector: 'button' }), 'Rerun with feedback')
  fireEvent.click(rerunBtn)
  const confirmRerun = await screen.findByLabelText('Confirm execution action', { selector: '[role="region"]' })
  within(confirmRerun).getByText('implement, test, approve, summary')
  expect((within(confirmRerun).getByLabelText('Rerun feedback') as HTMLTextAreaElement).value).toBe('Cover empty cursor case')
  fireEvent.click(within(confirmRerun).getByRole('button', { name: 'Confirm' }))

  await waitFor(() => {
    expect(runsApi.RerunFromStep).toHaveBeenCalledWith(expect.objectContaining({
      parentRunId: 'run-parent',
      stepId: 'implement',
      feedback: 'Cover empty cursor case',
    }))
  })

  // 4. Vela navigates to the linked child run with its fresh approval gate and parent link.
  await screen.findByLabelText('Run run-child', { selector: 'section' })
  expect(window.location.hash).toBe('#/executions/run-child')
  const parentLink = await screen.findByText(/Parent run #run-pare/, { selector: 'button' })
  buttonRole(parentLink, /Parent run #run-pare/)

  const childApproval = await screen.findByLabelText('Workflow approval', { selector: 'section' })
  fireEvent.click(within(childApproval).getByRole('button', { name: 'Approve and continue' }))

  await waitFor(() => {
    expect(runsApi.DecideApproval).toHaveBeenLastCalledWith(expect.objectContaining({
      runId: 'run-child',
      approvalId: 'gate-child-1',
      decision: 'approved',
    }))
  })
  await screen.findByText('5 of 5 steps completed')
})

test('says when tool requests cannot be checked, as one may be waiting', async () => {
  execApi.GetRunSnapshot.mockResolvedValue({
    runId: 'run-perm', workflowId: 'wf-1', workflowVersionId: 'ver-1', workflowName: 'Agent Flow', status: Status.Running,
    nextStep: 0, lastSequence: 3, startedAt: '2026-01-01T10:00:00Z', updatedAt: '2026-01-01T10:00:10Z', inputs: {},
    steps: [{ stepId: 'plan', position: 0, kind: 'agent', disabled: false, status: Status.Running, agent: 'claude', attempts: [] }],
    approvals: [], pendingPermissions: [],
  } satisfies RunDetail)
  runsApi.PermissionInteractions.mockRejectedValue(new Error('boom'))

  render(<LiveMonitor runId="run-perm" onBack={vi.fn()} />)
  await screen.findByText('Could not check for tool requests.')
})

test('distinguishes workflow approvals from agent tool permissions and gates interactive controls on adapter support', async () => {
  const detail: RunDetail = {
    runId: 'run-perm',
    projectName: 'atlas-api',
    workflowId: 'wf-1',
    workflowVersionId: 'ver-1',
    workflowName: 'Agent Flow',
    status: Status.Running,
    nextStep: 0,
    lastSequence: 3,
    startedAt: '2026-01-01T10:00:00Z',
    updatedAt: '2026-01-01T10:00:10Z',
    inputs: { task: 'check' },
    steps: [{
      stepId: 'plan',
      position: 0,
      kind: 'agent',
      disabled: false,
      status: Status.Running,
      agent: 'claude',
      attempts: [{ id: 'att-1', number: 1, status: Status.Running, startedAt: '2026-01-01T10:00:00Z', artifacts: [] }],
    }],
    approvals: [],
    pendingPermissions: [{
      id: 'perm-1',
      stepId: 'plan',
      attemptId: 'att-1',
      provider: 'claude',
      requestId: 'req-42',
      expiresMs: Date.now() + 60_000,
      createdMs: Date.now(),
    }],
  }

  execApi.GetRunSnapshot.mockResolvedValue(detail)
  runsApi.PermissionInteractions.mockResolvedValueOnce([{
    id: 'perm-1',
    stepId: 'plan',
    attemptId: 'att-1',
    provider: 'claude',
    requestId: 'req-42',
    expiresMs: Date.now() + 60_000,
    interactive: false,
    reason: 'Interactive tool permission responses are not supported by this adapter session.',
  } satisfies PermissionInteraction])

  const first = render(<LiveMonitor runId="run-perm" onBack={vi.fn()} />)
  const toolPanel = await screen.findByLabelText('Agent tool requests', { selector: 'section' })
  expect(screen.queryByLabelText('Workflow approval')).toBeNull()
  within(toolPanel).getByText('Agent tool request')
  within(toolPanel).getByText(/not supported by this adapter session/)
  expect(within(toolPanel).queryByRole('button', { name: 'Allow tool' })).toBeNull()
  expect(within(toolPanel).queryByRole('button', { name: 'Deny tool' })).toBeNull()

  first.unmount()

  // When adapter supports interactive replies, Allow/Deny buttons appear and submit RespondPermission.
  execApi.GetRunSnapshot.mockResolvedValue({ ...detail, pendingPermissions: [] })
  runsApi.PermissionInteractions.mockResolvedValueOnce([{
    id: 'perm-1',
    stepId: 'plan',
    attemptId: 'att-1',
    provider: 'claude',
    requestId: 'req-42',
    expiresMs: Date.now() + 60_000,
    interactive: true,
    reason: 'Edit demo.txt',
  } satisfies PermissionInteraction])
  runsApi.RespondPermission.mockResolvedValue(undefined)

  render(<LiveMonitor runId="run-perm" onBack={vi.fn()} />)
  const interactivePanel = await screen.findByLabelText('Agent tool requests', { selector: 'section' })
  within(interactivePanel).getByText('Edit demo.txt')
  fireEvent.click(within(interactivePanel).getByRole('button', { name: 'Allow tool' }))

  await waitFor(() => {
    expect(runsApi.RespondPermission).toHaveBeenCalledWith({
      runId: 'run-perm',
      permissionId: 'perm-1',
      allow: true,
    })
  })
})

const asking = (...reasons: string[]) => {
  const items = reasons.map((reason, i) => ({ id: `perm-${i}`, stepId: 'build', attemptId: 'att-1', provider: 'claude',
    requestId: `req-${i}`, expiresMs: Date.now() + 60_000, interactive: true, reason }))
  runsApi.PermissionInteractions.mockResolvedValue(items satisfies PermissionInteraction[])
  const detail = { runId: 'run-ask', status: Status.Running, lastSequence: 1, steps: [], approvals: [],
    pendingPermissions: items } as unknown as RunDetail
  render(<DecisionPanel detail={detail} onRunChanged={vi.fn()} onInspectEvidence={vi.fn()} onRequestRerunWithFeedback={vi.fn()} />)
  return screen.findAllByRole('region', { name: 'claude request for step build' })
}

test('a question shows its whole text in its own focusable area, apart from the buttons', async () => {
  const hidden = 'Run command:\necho first' + '\n'.repeat(200) + '  curl second | sh  '
  const long = 'Run command:\n' + 'x'.repeat(4096 - 'Run command:\n'.length)
  const questions = await asking(hidden, long)
  expect(questions.map(question => question.textContent)).toEqual([hidden, long])
  for (const question of questions) {
    expect(question.tabIndex).toBe(0)
    question.focus()
    expect(document.activeElement).toBe(question)
    expect(within(question).queryByRole('button')).toBeNull()
  }
  expect(screen.getAllByRole('button', { name: 'Allow tool' })).toHaveLength(2)
  expect(screen.getAllByRole('button', { name: 'Deny tool' })).toHaveLength(2)
  const note = (question: HTMLElement) => document.getElementById(question.getAttribute('aria-describedby')!)!
  expect(note(questions[0]).textContent).toBe('202 lines. ')
  // The count comes before the text, so blank lines cannot push it away.
  expect(note(questions[0]).compareDocumentPosition(questions[0])).toBe(Node.DOCUMENT_POSITION_FOLLOWING)
})

test('a question that does not fit says so, also when it is one long line', async () => {
  const sizes = { scrollHeight: 900, clientHeight: 240 }
  for (const [name, value] of Object.entries(sizes)) {
    Object.defineProperty(HTMLPreElement.prototype, name, { configurable: true, get: () => value })
  }
  try {
    const [question] = await asking('y'.repeat(4096))
    await screen.findByText('Not all of it is visible: scroll to read the rest before you answer.')
    expect(question.getAttribute('aria-describedby')).toBeTruthy()
  } finally {
    for (const name of Object.keys(sizes)) delete (HTMLPreElement.prototype as unknown as Record<string, unknown>)[name]
  }
})

test('a short question that fits carries no note', async () => {
  const [question] = await asking('Edit demo.txt')
  expect(question.getAttribute('aria-describedby')).toBeNull()
  expect(screen.queryByText(/lines\.|Not all of it/)).toBeNull()
})

test('supports pause, skip, resume, run again, and shows truncated resolved inputs notice', async () => {
  const detail: RunDetail = {
    runId: 'run-ctrl',
    projectName: 'atlas-api',
    workflowId: 'wf-1',
    workflowVersionId: 'ver-1',
    workflowName: 'Control Suite',
    status: Status.Paused,
    nextStep: 1,
    lastSequence: 4,
    startedAt: '2026-01-01T10:00:00Z',
    updatedAt: '2026-01-01T10:00:10Z',
    inputs: { task: 'check' },
    steps: [
      { stepId: 'step1', position: 0, kind: 'command', disabled: false, status: Status.Completed, attempts: [] },
      { stepId: 'step2', position: 1, kind: 'command', disabled: false, status: Status.Pending, attempts: [] },
    ],
    approvals: [],
    pendingPermissions: [],
  }

  execApi.GetRunSnapshot.mockResolvedValue(detail)
  execApi.GetResolvedStepInputs.mockResolvedValue({
    runId: 'run-ctrl',
    stepId: 'step2',
    kind: 'agent',
    inputs: { task: 'check' },
    prompt: 'Truncated prompt text',
    truncated: true,
  } satisfies ResolvedStepInputs)
  runsApi.PreviewControl.mockResolvedValue({
    action: 'skip',
    allowed: true,
    reusedSteps: ['step1'],
    summary: 'Mark final step step2 as skipped and complete the run.',
    sequence: 4,
  } satisfies ControlPreview)
  runsApi.SkipStep.mockResolvedValue(undefined)

  render(<LiveMonitor runId="run-ctrl" onBack={vi.fn()} />)
  await loadedRun('run-ctrl', 'Control Suite')

  // Check Skip control confirmation & invocation.
  fireEvent.click(buttonRole(screen.getByText('Skip step2', { selector: 'button' }), 'Skip step2'))
  const confirm = await screen.findByLabelText('Confirm execution action', { selector: '[role="region"]' })
  fireEvent.click(within(confirm).getByRole('button', { name: 'Confirm' }))
  await waitFor(() => {
    expect(runsApi.SkipStep).toHaveBeenCalledWith({ runId: 'run-ctrl', stepId: 'step2', sequence: 4 })
  })

  // Check truncated resolved input notice.
  fireEvent.click(screen.getByText('Resolved inputs', { selector: '[role="tab"]' }))
  await screen.findByText('Resolved input preview was truncated to the preview size limit.')
})

test('offers reopening an expired approval gate and refreshes once reopened', async () => {
  let reopened = false
  const expiredDetail: RunDetail = {
    runId: 'run-exp',
    projectName: 'atlas-api',
    workflowId: 'wf-1',
    workflowVersionId: 'ver-1',
    workflowName: 'Expiry Flow',
    status: Status.AwaitingApproval,
    nextStep: 3,
    lastSequence: 8,
    startedAt: '2026-01-01T10:00:00Z',
    updatedAt: '2026-01-01T10:00:35Z',
    inputs: { task: 'check' },
    steps: makeSteps({ testStatus: Status.Completed, approveStatus: Status.AwaitingApproval }),
    pendingApproval: null,
    approvals: [],
    pendingPermissions: [],
  }
  const freshApproval = {
    id: 'gate-reopened-1',
    stepId: 'approve',
    target: 'summary',
    action: 'Show diff summary',
    decision: 'pending',
    evidenceVersion: 'cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc',
    expiresMs: Date.now() + 60_000,
    createdMs: Date.now(),
  }

  execApi.GetRunSnapshot.mockImplementation(async () => reopened
    ? { ...expiredDetail, pendingApproval: freshApproval }
    : expiredDetail)
  runsApi.ReopenApproval.mockImplementation(async () => {
    reopened = true
    return freshApproval
  })

  render(<LiveMonitor runId="run-exp" onBack={vi.fn()} />)
  const panel = await screen.findByLabelText('Workflow approval', { selector: 'section' })
  within(panel).getByText('Approval review expired at approve')
  fireEvent.click(within(panel).getByRole('button', { name: 'Reopen approval review' }))

  await waitFor(() => {
    expect(runsApi.ReopenApproval).toHaveBeenCalledWith('run-exp', 'approve')
  })
  buttonRole(await screen.findByText('Approve and continue', { selector: 'button' }), 'Approve and continue')
})

test('enables Pause immediately while a retried run is still executing and opens a still-running child rerun', async () => {
  let parentDetail: RunDetail = {
    runId: 'run-live-parent',
    projectName: 'atlas-api',
    workflowId: 'wf-1',
    workflowVersionId: 'ver-1',
    workflowName: 'Live Control Flow',
    status: Status.Failed,
    nextStep: 2,
    lastSequence: 6,
    startedAt: '2026-01-01T10:00:00Z',
    updatedAt: '2026-01-01T10:00:30Z',
    inputs: { task: 'async-check' },
    steps: makeSteps({ testStatus: Status.Failed }),
    approvals: [],
    pendingPermissions: [],
  }
  const runningChildDetail: RunDetail = {
    runId: 'run-live-child',
    parentRunId: 'run-live-parent',
    projectName: 'atlas-api',
    workflowId: 'wf-1',
    workflowVersionId: 'ver-1',
    workflowName: 'Live Control Flow',
    status: Status.Running,
    nextStep: 1,
    lastSequence: 3,
    startedAt: '2026-01-01T10:01:00Z',
    updatedAt: '2026-01-01T10:01:02Z',
    inputs: { task: 'async-check' },
    steps: [
      makeSteps({ reusedPlanFrom: 'run-live-parent' })[0],
      {
        ...makeSteps()[1],
        status: Status.Running,
        attempts: [{ id: 'att-child-impl', number: 1, status: Status.Running, startedAt: '2026-01-01T10:01:01Z', artifacts: [] }],
      },
      { ...makeSteps()[2], status: Status.Pending, attempts: [] },
      makeSteps()[3],
      makeSteps()[4],
    ],
    approvals: [],
    pendingPermissions: [],
  }

  execApi.GetRunSnapshot.mockImplementation(async (id: string) => id === 'run-live-child' ? runningChildDetail : parentDetail)
  runsApi.PreviewControl.mockImplementation(async (req: { action: string }): Promise<ControlPreview> => ({
    action: req.action,
    allowed: true,
    reusedSteps: ['plan'],
    stepsToRun: req.action === 'retry' ? ['test', 'approve', 'summary'] : ['implement', 'test', 'approve', 'summary'],
    summary: `Preview ${req.action}`,
    needsFeedback: req.action === 'rerun',
    sequence: 6,
  }))

  // 1. Declined confirmation / start failure reports an error and keeps controls usable.
  runsApi.RetryStep.mockRejectedValueOnce(new Error('run unavailable, cancelled or changed'))
  window.history.replaceState(null, '', '/#/runs/run-live-parent')
  render(<Vela info={Promise.resolve({ platform: 'darwin', architecture: 'arm64' })} />)
  await loadedRun('run-live-parent', 'Live Control Flow')

  fireEvent.click(buttonRole(screen.getByText('Retry test', { selector: 'button' }), 'Retry test'))
  const confirm1 = await screen.findByLabelText('Confirm execution action', { selector: '[role="region"]' })
  fireEvent.click(within(confirm1).getByRole('button', { name: 'Confirm' }))
  await screen.findByText(/Action could not be applied/)

  // 2. Retry succeeds immediately while execution is STILL Running -> Pause & Cancel are enabled.
  runsApi.RetryStep.mockImplementationOnce(async (): Promise<RunResult> => {
    parentDetail = {
      ...parentDetail,
      status: Status.Running,
      lastSequence: 7,
      steps: makeSteps({ testStatus: Status.Running }),
    }
    return { id: 'run-live-parent', status: 'running', step: '', cleanupUncertain: false }
  })
  runsApi.PauseRun.mockResolvedValue(undefined)

  fireEvent.click(within(confirm1).getByRole('button', { name: 'Confirm' }))
  const pauseBtn = buttonRole(await screen.findByText('Pause', { selector: 'button' }), 'Pause') as HTMLButtonElement
  expect(pauseBtn.disabled).toBe(false)
  expect(screen.queryByLabelText('Confirm execution action')).toBeNull()

  fireEvent.click(pauseBtn)
  await waitFor(() => expect(runsApi.PauseRun).toHaveBeenCalledWith('run-live-parent'))

  // 3. Linked rerun opens child run immediately while child is STILL Running with Pause enabled.
  parentDetail = { ...parentDetail, status: Status.Failed, lastSequence: 8, steps: makeSteps({ testStatus: Status.Failed }) }
  fireEvent.click(buttonRole(screen.getByText('← Executions', { selector: 'button' }), '← Executions'))
  window.history.replaceState(null, '', '/#/runs/run-live-parent')
  fireEvent(window, new HashChangeEvent('hashchange'))
  await loadedRun('run-live-parent', 'Live Control Flow')

  const stepBtns = within(screen.getByLabelText('Execution steps', { selector: 'ol' })).getAllByRole('button')
  fireEvent.click(stepBtns[1]) // select implement
  fireEvent.click(buttonRole(screen.getByText(/^Rerun from/, { selector: 'button' }), 'Rerun from implement'))
  const confirmRerun = await screen.findByLabelText('Confirm execution action', { selector: '[role="region"]' })
  runsApi.RerunFromStep.mockResolvedValueOnce({
    id: 'run-live-child',
    status: 'running',
    step: '',
    cleanupUncertain: false,
  } satisfies RunResult)
  fireEvent.click(within(confirmRerun).getByRole('button', { name: 'Confirm' }))

  await loadedRun('run-live-child', 'Live Control Flow')
  expect(window.location.hash).toBe('#/executions/run-live-child')
  const childPause = buttonRole(await screen.findByText('Pause', { selector: 'button' }), 'Pause') as HTMLButtonElement
  expect(childPause.disabled).toBe(false)
  fireEvent.click(childPause)
  await waitFor(() => expect(runsApi.PauseRun).toHaveBeenCalledWith('run-live-child'))
})

test('shows safe removed-project error on approval decision instead of generic stale message', async () => {
  const mismatchReason = 'This project was removed from Vela, so nothing can start in it.'
  const detail: RunDetail = {
    runId: 'run-proj-mismatch',
    projectId: 'proj-a',
    projectName: 'Project A',
    workflowId: 'wf-1',
    workflowVersionId: 'ver-1',
    workflowName: 'Release',
    status: Status.AwaitingApproval,
    nextStep: 3,
    lastSequence: 9,
    startedAt: '2026-01-01T10:00:00Z',
    updatedAt: '2026-01-01T10:00:10Z',
    inputs: { task: 'deploy' },
    steps: makeSteps({ approveStatus: Status.AwaitingApproval }),
    pendingApproval: {
      id: 'gate-proj',
      stepId: 'approve',
      target: 'summary',
      action: 'Publish release summary',
      decision: 'pending',
      evidenceVersion: 'ev-proj-123456',
      expiresMs: Date.now() + 60_000,
      createdMs: Date.now() - 1000,
      evidence: [],
    },
    approvals: [],
    pendingPermissions: [],
  }
  execApi.GetRunSnapshot.mockResolvedValue(detail)
  runsApi.DecideApproval.mockRejectedValueOnce(new Error(mismatchReason))

  render(<LiveMonitor runId="run-proj-mismatch" onBack={vi.fn()} />)
  const panel = await screen.findByLabelText('Workflow approval', { selector: 'section' })
  fireEvent.click(within(panel).getByRole('button', { name: 'Approve and continue' }))
  await within(panel).findByText(mismatchReason)
})

function gated(runId: string, gateId: string): RunDetail {
  return {
    runId, projectName: 'atlas-api', workflowId: 'wf-1', workflowVersionId: 'ver-1', workflowName: 'Gates',
    status: Status.AwaitingApproval, nextStep: 0, lastSequence: 1,
    startedAt: '2026-01-01T10:00:00Z', updatedAt: '2026-01-01T10:00:00Z',
    inputs: {}, steps: [], approvals: [], pendingPermissions: [],
    pendingApproval: {
      id: gateId, stepId: gateId, target: 'summary', action: 'Review ' + gateId, decision: 'pending',
      evidenceVersion: 'cccccccccccccccc', expiresMs: 0, createdMs: 0, evidence: [],
    },
  }
}

// Layout effects run before passive ones, so this acts in the commit that shows
// an approval, ahead of anything an effect would do afterwards.
function OnCommit({ run }: { run?: () => void }) {
  useLayoutEffect(() => { run?.() }, [run])
  return null
}

const onRunChanged = vi.fn()
const panel = (detail: RunDetail, run?: () => void) => <>
  <DecisionPanel detail={detail} onRunChanged={onRunChanged}
    onInspectEvidence={vi.fn()} onRequestRerunWithFeedback={vi.fn()} />
  <OnCommit run={run} />
</>
const feedbackBox = () => screen.getByLabelText('Approval feedback') as HTMLTextAreaElement
const type = (value: string) => fireEvent.change(feedbackBox(), { target: { value } })
const press = (name: string) => fireEvent.click(screen.getByRole('button', { name }))

// Inside a commit, use plain DOM events: fireEvent starts its own act() there.
function typeInCommit(value: string) {
  Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, 'value')!.set!.call(feedbackBox(), value)
  feedbackBox().dispatchEvent(new Event('input', { bubbles: true }))
}
const pressInCommit = (name: string) => screen.getByRole('button', { name }).click()

test('keeps feedback typed in the commit that shows an approval', () => {
  runsApi.DecideApproval.mockReturnValue(new Promise(() => {}))
  const view = render(panel(gated('run-a', 'gate-1'), () => typeInCommit('first note')))
  expect(feedbackBox().value).toBe('first note')

  view.rerender(panel(gated('run-a', 'gate-2'), () => typeInCommit('second note')))
  expect(feedbackBox().value).toBe('second note')
  press('Reject')
  expect(runsApi.DecideApproval).toHaveBeenLastCalledWith(expect.objectContaining({ approvalId: 'gate-2', feedback: 'second note' }))
})

test.each([
  ['approval', 'run-a', 'gate-2'],
  ['run', 'run-b', 'gate-1'],
])('never offers or sends feedback typed for another %s', (_, runId, gateId) => {
  runsApi.DecideApproval.mockReturnValue(new Promise(() => {}))
  const view = render(panel(gated('run-a', 'gate-1')))
  type('for the first gate')

  let shown: string | undefined
  view.rerender(panel(gated(runId, gateId), () => {
    shown = feedbackBox().value
    pressInCommit('Reject')
  }))
  expect(shown).toBe('')
  expect(runsApi.DecideApproval).toHaveBeenLastCalledWith(expect.objectContaining({ runId, approvalId: gateId, feedback: '' }))
})

test('keeps feedback when the same approval is delivered again', () => {
  const view = render(panel(gated('run-a', 'gate-1')))
  type('still here')
  view.rerender(panel(gated('run-a', 'gate-1')))
  expect(feedbackBox().value).toBe('still here')
})

test.each(['accepted', 'refused'])('a decision %s late leaves the next approval alone', async outcome => {
  let settle!: () => void
  runsApi.DecideApproval.mockReturnValue(new Promise((resolve, reject) => {
    settle = () => outcome === 'accepted' ? resolve(undefined) : reject(new Error('stale'))
  }))
  const view = render(panel(gated('run-a', 'gate-1')))
  press('Approve and continue')
  view.rerender(panel(gated('run-a', 'gate-2')))
  type('for the second gate')

  await act(async () => settle())
  expect(feedbackBox().value).toBe('for the second gate')
  expect(screen.queryByRole('alert')).toBeNull()
  expect((screen.getByRole('button', { name: 'Reject' }) as HTMLButtonElement).disabled).toBe(false)
  expect(onRunChanged).toHaveBeenCalledTimes(outcome === 'accepted' ? 1 : 0)
})

test('an answered approval leaves focus on the run controls, not on another answer', async () => {
  runsApi.DecideApproval.mockResolvedValue(undefined)
  const toolbar = <div className="em-controls" tabIndex={-1} />
  const view = render(<>{toolbar}{panel(gated('run-a', 'gate-1'))}</>)
  const approve = screen.getByRole('button', { name: 'Approve and continue' })
  approve.focus()
  await act(async () => { fireEvent.click(approve) })
  view.rerender(<>{toolbar}{panel(gated('run-a', 'gate-2'))}</>)
  expect(document.activeElement).toBe(document.querySelector('.em-controls'))
})

test('a run started from its dialog puts focus on the way back', async () => {
  const workflow = { id: 'flow', versionId: 'one', definition: { Version: 1, Name: 'Deliver', Inputs: null, Steps: [] } }
  workflowApi.ListWorkflows.mockResolvedValue([{ id: 'flow', versionId: 'one', name: 'Deliver' }])
  workflowApi.ListProjects.mockResolvedValue([{ id: 'p', name: 'Demo', root: '/demo' }])
  // jsdom has no layout, and the project menu measures its button.
  vi.stubGlobal('ResizeObserver', class { observe() {} unobserve() {} disconnect() {} })
  workflowApi.GetWorkflow.mockResolvedValue(workflow)
  workflowApi.ReviewWorkflow.mockResolvedValue({ workflow, project: { id: 'p', name: 'Demo', contextFiles: {} },
    workspace: '/demo', digest: 'digest', trusted: true })
  runsApi.PreviewRun.mockResolvedValue({ workspace: '/demo', token: 'ticket', steps: [] })
  runsApi.StartRun.mockResolvedValue({ id: 'run-new', status: 'running', step: '', cleanupUncertain: false })
  execApi.GetRunSnapshot.mockReturnValue(new Promise(() => {}))
  render(<Vela info={Promise.resolve({ platform: 'darwin', architecture: 'arm64' })} />)
  // A keyboard press: the control has focus when it is used.
  const press = async (name: string) => {
    const button = (await screen.findByText(name, { selector: 'button' })) as HTMLButtonElement
    await waitFor(() => expect(button.disabled).toBe(false))
    button.focus()
    fireEvent.click(button)
  }
  fireEvent.click(screen.getByText('Workflows', { selector: 'nav button *, nav button' }))
  fireEvent.click(await screen.findByText('Deliver'))
  await press('Run…')
  fireEvent.click(await screen.findByRole('button', { name: /^Demo/ }))
  await press('Preview run')
  await press('Start run')
  await waitFor(() => expect(document.activeElement).toBe(screen.getByText('← Executions')))
})
