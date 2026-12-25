import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeAll, beforeEach, expect, test, vi } from 'vitest'
import { Status, type HistoryFilter, type HistoryPage } from '../../bindings/github.com/minhntothex/vela/internal/storage/models'
import { OutputSource } from '../../bindings/github.com/minhntothex/vela/internal/workflow/models'
import { CompareButton } from '../compare/CompareButton'
import { History } from '../executions/History'
import { RunList } from '../executions/RunRow'
import { RunDialog } from './RunDialog'
import { Workflows } from './Workflows'
import { newStep, StepType, type Workflow } from './definition'

const mgmt = vi.hoisted(() => ({
  ListProjects: vi.fn(),
  ProjectLogo: vi.fn(),
  ReviewWorkflow: vi.fn(),
  ConfirmWorkflow: vi.fn(),
  ListWorkflows: vi.fn(),
  GetWorkflow: vi.fn(),
  ListProfiles: vi.fn(),
  WorkflowWarnings: vi.fn(),
  WorkflowYAMLWarnings: vi.fn(),
  ExportWorkflow: vi.fn(),
  ConditionReferences: vi.fn(),
}))

const runsApi = vi.hoisted(() => ({
  PreviewRun: vi.fn(),
  StartRun: vi.fn(),
  CancelRun: vi.fn(),
  DescribeStepTest: vi.fn(),
  CopySamples: vi.fn(),
}))

const execApi = vi.hoisted(() => ({
  ListRuns: vi.fn<(filter: HistoryFilter) => Promise<HistoryPage>>(),
}))

vi.mock('../../bindings/github.com/minhntothex/vela/internal/app/management', () => mgmt)
vi.mock('../../bindings/github.com/minhntothex/vela/internal/app/runs', () => runsApi)
vi.mock('../../bindings/github.com/minhntothex/vela/internal/app/executions', () => execApi)

const project = {
  id: 'proj-1',
  name: 'Atlas',
  root: '/repo/atlas',
  workingDirectory: '.',
  contextFiles: { rules: 'rules.md' },
  environmentRefs: [],
  defaultProfileId: '',
  worktreeByDefault: true,
}

const workflow: Workflow = {
  id: 'wf-1',
  versionId: 'v1',
  definition: {
    Version: 1,
    Name: 'Feature review',
    Inputs: {
      task: { Type: 'string', Required: true },
      extra: { Type: 'string', Required: false },
    },
    Steps: [
      {
        ...newStep(StepType.Agent),
        ID: 'plan',
        Agent: 'claude',
        Prompt: 'Plan {{ inputs.task }}',
        Outputs: { plan: { Source: OutputSource.FinalResponse, Filename: 'plan.md', Path: '', Required: true } },
      },
      {
        ...newStep(StepType.Agent),
        ID: 'review',
        Agent: 'claude',
        Prompt: 'Review {{ inputs.task }} {{ steps.plan.outputs.plan.content }}',
        Outputs: {
          verdict: { Source: OutputSource.FinalLine, Filename: 'v.txt', Path: '', Required: true, Values: ['CHANGES', 'PASS'] },
        },
      },
      {
        ...newStep(StepType.Command),
        ID: 'check',
        Executable: 'go',
        Args: ['test', './...'],
      },
      {
        ...newStep(StepType.Approval),
        ID: 'gate',
        Action: 'Deploy',
        Target: 'deploy',
        Reason: 'Check before deploy',
      },
      {
        ...newStep(StepType.Command),
        ID: 'deploy',
        Executable: 'make',
        Args: ['deploy'],
      },
      {
        ...newStep(StepType.Command),
        ID: 'disabled_cmd',
        Disabled: true,
        Executable: 'make',
        Args: ['lint'],
      },
    ],
  },
}

const review = { workflow, project, workspace: '/repo/atlas', digest: 'dig-1', trusted: true }

beforeAll(() => vi.stubGlobal('ResizeObserver', class { observe() {} unobserve() {} disconnect() {} }))

beforeEach(() => {
  vi.resetAllMocks()
  window.history.replaceState(null, '', '#/workflows/wf-1')
  mgmt.ListProjects.mockResolvedValue([project])
  mgmt.ProjectLogo.mockResolvedValue('')
  mgmt.ListWorkflows.mockResolvedValue([{ id: workflow.id, name: workflow.definition.Name, stepCount: 6, updatedAt: new Date().toISOString() }])
  mgmt.GetWorkflow.mockResolvedValue(workflow)
  mgmt.ListProfiles.mockResolvedValue([])
  mgmt.WorkflowWarnings.mockResolvedValue([])
  mgmt.WorkflowYAMLWarnings.mockResolvedValue([])
  mgmt.ExportWorkflow.mockResolvedValue('version: 1\nname: Feature review\n')
  mgmt.ConditionReferences.mockResolvedValue([])
  mgmt.ReviewWorkflow.mockResolvedValue(review)
  mgmt.ConfirmWorkflow.mockResolvedValue(undefined)
  runsApi.CancelRun.mockResolvedValue(undefined)
  runsApi.DescribeStepTest.mockResolvedValue({
    inputs: [{ name: 'task', required: true }],
    samples: [
      { expression: 'steps.plan.outputs.plan.content', producer: 'plan', output: 'plan' },
      { expression: 'previous.review.outputs.verdict.content', producer: 'review', output: 'verdict', previous: true, finalLine: true, values: ['CHANGES', 'PASS'] },
    ],
    test: { step: 'review' },
  })
  runsApi.PreviewRun.mockResolvedValue({
    token: 'tok-test',
    workspace: '/repo/atlas',
    test: {
      step: 'review',
      conditions: [{ ref: 'inputs.task', test: 'present' }],
      loop: 'fix_rounds',
      earlierApprovals: ['gate'],
      startsNewSession: true,
    },
    steps: [{ id: 'review', executable: '/bin/claude', prompt: 'resolved', policy: 'Read only', pending: null }],
  })
  runsApi.StartRun.mockResolvedValue({ id: 'run-test-1', status: 'running', step: 'review', cleanupUncertain: false })
  execApi.ListRuns.mockResolvedValue({ items: [], nextCursor: '', hasMore: false })
})

afterEach(cleanup)

test('Test… button states, YAML view, keyboard close and focus return', async () => {
  render(<Workflows active />)
  await screen.findByRole('button', { name: 'Test…' })

  // Enabled agent step: Test… is enabled.
  const testBtn = () => screen.getByRole('button', { name: 'Test…' }) as HTMLButtonElement
  expect(testBtn().disabled).toBe(false)

  // Command step: enabled.
  fireEvent.click(screen.getByRole('button', { name: /3\s*check/ }))
  expect(testBtn().disabled).toBe(false)

  // Approval step: Test… is absent.
  fireEvent.click(screen.getByRole('button', { name: /4\s*gate/ }))
  expect(screen.queryByRole('button', { name: 'Test…' })).toBeNull()

  // Approval target step: disabled with reason and aria-describedby.
  fireEvent.click(screen.getByRole('button', { name: /5\s*deploy/ }))
  expect(testBtn().disabled).toBe(true)
  expect(testBtn().title).toBe('Steps protected by an approval cannot be tested')
  expect(document.getElementById(testBtn().getAttribute('aria-describedby')!)?.textContent)
    .toBe('Steps protected by an approval cannot be tested')

  // Disabled step: disabled with reason.
  fireEvent.click(screen.getByRole('button', { name: /6\s*disabled_cmd/ }))
  expect(testBtn().disabled).toBe(true)
  expect(testBtn().title).toBe('Enable the step and save first')
  expect(document.getElementById(testBtn().getAttribute('aria-describedby')!)?.textContent)
    .toBe('Enable the step and save first')

  // Switch to YAML view: Test… is not rendered.
  fireEvent.click(screen.getByRole('button', { name: 'YAML' }))
  await screen.findByRole('textbox', { name: 'Workflow YAML' })
  expect(screen.queryByRole('button', { name: 'Test…' })).toBeNull()
  fireEvent.click(screen.getByRole('button', { name: 'Form' }))

  // Back to enabled step: open project menu, pick Atlas, close dialog with Escape -> focus returns to Test….
  fireEvent.click(screen.getByRole('button', { name: /2\s*review/ }))
  fireEvent.click(testBtn())
  fireEvent.click(await screen.findByRole('button', { name: /Atlas/ }))
  await screen.findByText('Test of step review')
  fireEvent(screen.getByRole('dialog'), new Event('cancel', { cancelable: true }))
  await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
  await waitFor(() => expect(document.activeElement).toBe(testBtn()))

  // Unsaved edits disable Test… with Save changes before testing.
  fireEvent.change(screen.getByLabelText('Prompt'), { target: { value: 'Edited prompt' } })
  expect(testBtn().disabled).toBe(true)
  expect(testBtn().title).toBe('Save changes before testing')
})

test('untrusted review waits for Trust this version before calling DescribeStepTest, and shows refusals', async () => {
  mgmt.ReviewWorkflow.mockResolvedValue({ ...review, trusted: false })
  runsApi.DescribeStepTest.mockRejectedValueOnce(new Error('Steps protected by an approval cannot be tested.'))
  render(<RunDialog workflow={workflow} project={project} stepId="review" close={vi.fn()} />)

  await screen.findByText('Workflow review')
  expect(runsApi.DescribeStepTest).not.toHaveBeenCalled()
  fireEvent.click(screen.getByRole('button', { name: 'Trust this version' }))

  await waitFor(() => expect(mgmt.ConfirmWorkflow).toHaveBeenCalledWith('proj-1', 'wf-1', 'v1', 'dig-1'))
  await waitFor(() => expect(runsApi.DescribeStepTest).toHaveBeenCalledWith({
    projectId: 'proj-1', workflowId: 'wf-1', versionId: 'v1', digest: 'dig-1', stepId: 'review',
  }))
  await screen.findByText(/Steps protected by an approval cannot be tested\./)
  // Retry succeeds.
  fireEvent.click(screen.getByRole('button', { name: 'Try again' }))
  await screen.findByText('Empty means that the step was skipped or had no result.')
})

test('step without inputs and samples shows note and Edit inputs button', async () => {
  runsApi.DescribeStepTest.mockResolvedValue({ inputs: [], samples: [], test: { step: 'check' } })
  render(<RunDialog workflow={workflow} project={project} stepId="check" close={vi.fn()} />)

  await screen.findByText('This step needs no inputs or samples.')
  expect(screen.queryByText('Samples')).toBeNull()
  expect(screen.queryByRole('button', { name: 'Copy from a run…' })).toBeNull()
  expect(screen.queryByLabelText(/Resume by itself/)).toBeNull()

  fireEvent.click(screen.getByRole('button', { name: 'Preview test' }))
  await screen.findByRole('button', { name: 'Edit inputs' })
  expect(runsApi.PreviewRun).toHaveBeenCalledWith({
    projectId: 'proj-1',
    workflowId: 'wf-1',
    versionId: 'v1',
    digest: 'dig-1',
    inputs: {},
    modelChoices: undefined,
    worktree: true,
    test: { stepId: 'check', samples: {} },
  })
})

test('samples, CopySamples (found, missing, edit clears reason, late answer dropped), preview notices and start', async () => {
  const onStarted = vi.fn()
  const close = vi.fn()
  const now = new Date().toISOString()
  execApi.ListRuns.mockResolvedValue({
    items: [
      { runId: 'a1f4c09e2b', workflowId: 'wf-1', workflowVersionId: 'v1', workflowName: 'Feature review', status: Status.Completed, completedSteps: 6, totalSteps: 6, lastSequence: 10, startedAt: now, updatedAt: now },
      { runId: 'b2e5d10f3c', workflowId: 'wf-1', workflowVersionId: 'v1', workflowName: 'Feature review', status: Status.Completed, completedSteps: 6, totalSteps: 6, lastSequence: 10, startedAt: now, updatedAt: now },
    ],
    nextCursor: '',
    hasMore: false,
  })

  let resolveFirst!: (v: unknown) => void
  runsApi.CopySamples
    .mockImplementationOnce(() => new Promise(res => { resolveFirst = res }))
    .mockResolvedValueOnce([
      { expression: 'steps.plan.outputs.plan.content', found: true, text: 'Copied plan' },
      { expression: 'previous.review.outputs.verdict.content', found: false, reason: 'That step did not produce this output.' },
    ])

  render(<RunDialog workflow={workflow} project={project} stepId="review" close={close} onStarted={onStarted} />)
  await screen.findByText('Empty means that the step was skipped or had no result.')
  screen.getByText('steps.plan.outputs.plan.content')
  screen.getByText('previous.review.outputs.verdict.content')

  const planField = screen.getByLabelText('Output plan of step plan') as HTMLTextAreaElement
  const verdictSelect = screen.getByLabelText('Previous round of output verdict of step review') as HTMLSelectElement
  expect(planField.className).toContain('font-mono')
  expect([...verdictSelect.options].map(o => o.text)).toEqual(['Empty', 'CHANGES', 'PASS'])

  // Trigger first copy (stays pending), then pick a second run so the first answer arrives late and is dropped.
  let resolveSecond!: (v: unknown) => void
  runsApi.CopySamples.mockReset()
  runsApi.CopySamples
    .mockImplementationOnce(() => new Promise(res => { resolveFirst = res }))
    .mockImplementationOnce(() => new Promise(res => { resolveSecond = res }))

  fireEvent.click(screen.getByRole('button', { name: 'Copy from a run…' }))
  fireEvent.click(await screen.findByRole('button', { name: /a1f4c09e2b/ }))
  await waitFor(() => expect(execApi.ListRuns).toHaveBeenCalledWith(expect.objectContaining({ workflowId: 'wf-1', tests: 'exclude' })))
  expect(runsApi.CopySamples).toHaveBeenCalledWith({
    projectId: 'proj-1', workflowId: 'wf-1', versionId: 'v1', digest: 'dig-1', stepId: 'review', runId: 'a1f4c09e2b',
  })

  // Pre-fill verdict before second copy returns found:false so we verify existing text is preserved.
  fireEvent.change(verdictSelect, { target: { value: 'CHANGES' } })

  // Pick a second run while the first copy is still in flight.
  fireEvent.click(screen.getByRole('button', { name: 'Copy from a run…' }))
  fireEvent.click(await screen.findByRole('button', { name: /b2e5d10f3c/ }))
  await waitFor(() => expect(runsApi.CopySamples).toHaveBeenCalledWith({
    projectId: 'proj-1', workflowId: 'wf-1', versionId: 'v1', digest: 'dig-1', stepId: 'review', runId: 'b2e5d10f3c',
  }))

  resolveSecond([
    { expression: 'steps.plan.outputs.plan.content', found: true, text: 'Copied plan' },
    { expression: 'previous.review.outputs.verdict.content', found: false, reason: 'That step did not produce this output.' },
  ])
  await screen.findByText('Copied 1 of 2 samples from run b2e5d10f.')
  expect(planField.value).toBe('Copied plan')
  expect(verdictSelect.value).toBe('CHANGES')
  screen.getByText('That step did not produce this output.')

  // Late answer from the first run is dropped.
  resolveFirst([
    { expression: 'steps.plan.outputs.plan.content', found: true, text: 'Stale plan' },
    { expression: 'previous.review.outputs.verdict.content', found: true, text: 'PASS' },
  ])
  await Promise.resolve()
  expect(planField.value).toBe('Copied plan')
  expect(verdictSelect.value).toBe('CHANGES')

  // Editing the field removes its reason.
  fireEvent.change(verdictSelect, { target: { value: '' } })
  expect(screen.queryByText('That step did not produce this output.')).toBeNull()

  // Fill required input, preview test, verify notices and buttons, then start test.
  fireEvent.change(screen.getByLabelText('task'), { target: { value: 'Fix bug' } })
  fireEvent.click(screen.getByRole('button', { name: 'Preview test' }))

  await screen.findByRole('button', { name: 'Edit samples' })
  expect(runsApi.PreviewRun).toHaveBeenCalledWith({
    projectId: 'proj-1',
    workflowId: 'wf-1',
    versionId: 'v1',
    digest: 'dig-1',
    inputs: { task: 'Fix bug' },
    modelChoices: undefined,
    worktree: true,
    test: {
      stepId: 'review',
      samples: {
        'steps.plan.outputs.plan.content': 'Copied plan',
        'previous.review.outputs.verdict.content': '',
      },
    },
  })
  const testRegion = screen.getByRole('region', { name: 'Run preview steps' })
  within(testRegion).getByText('Test of step review')
  within(testRegion).getByText('Conditions not evaluated: inputs.task present')
  within(testRegion).getByText('Belongs to loop fix_rounds · runs once')
  within(testRegion).getByText('Earlier approvals not asked: gate')
  within(testRegion).getByText('Starts a new session')

  fireEvent.click(screen.getByRole('button', { name: 'Start test' }))
  await waitFor(() => expect(runsApi.StartRun).toHaveBeenCalledWith('tok-test'))
  await waitFor(() => expect(onStarted).toHaveBeenCalledWith('run-test-1'))
})

test('RunRow label, History kind filter + Clear filters, and CompareButton exclude tests', async () => {
  const now = new Date().toISOString()
  execApi.ListRuns.mockResolvedValue({
    items: [{
      runId: 'test-1', projectId: 'proj-1', projectName: 'Atlas', workflowId: 'wf-1', workflowVersionId: 'v1',
      workflowName: 'Feature review', status: Status.Completed, completedSteps: 1, totalSteps: 1,
      lastSequence: 4, startedAt: now, updatedAt: now, testStep: 'review',
    }],
    nextCursor: '',
    hasMore: false,
  })

  const { unmount } = render(<RunList items={[{
    runId: 'test-1', projectId: 'proj-1', projectName: 'Atlas', workflowId: 'wf-1', workflowVersionId: 'v1',
    workflowName: 'Feature review', status: Status.Completed, completedSteps: 1, totalSteps: 1,
    lastSequence: 4, startedAt: now, updatedAt: now, testStep: 'review',
  }]} empty="None" onOpenRun={vi.fn()} />)
  const rowBtn = screen.getByRole('button', { name: /Feature review.*Test of step review/ })
  within(rowBtn).getByText('Test of step review')
  unmount()

  render(<History openRun={vi.fn()} />)
  await screen.findByText('Test of step review')
  const kind = screen.getByLabelText('Filter by kind') as HTMLSelectElement
  expect(kind.value).toBe('')
  expect(execApi.ListRuns.mock.calls[0][0].tests).toBeUndefined()

  fireEvent.change(kind, { target: { value: 'exclude' } })
  await waitFor(() => expect(execApi.ListRuns).toHaveBeenLastCalledWith(expect.objectContaining({ tests: 'exclude' })))

  fireEvent.change(kind, { target: { value: 'only' } })
  await waitFor(() => expect(execApi.ListRuns).toHaveBeenLastCalledWith(expect.objectContaining({ tests: 'only' })))

  fireEvent.click(screen.getByRole('button', { name: 'Clear filters' }))
  expect(kind.value).toBe('')
  await waitFor(() => expect(execApi.ListRuns.mock.calls.at(-1)![0].tests).toBeUndefined())
  cleanup()

  render(<CompareButton runId="r1" workflowId="wf-1" />)
  fireEvent.click(screen.getByRole('button', { name: 'Compare' }))
  await waitFor(() => expect(execApi.ListRuns).toHaveBeenLastCalledWith(expect.objectContaining({ workflowId: 'wf-1', tests: 'exclude' })))
})
