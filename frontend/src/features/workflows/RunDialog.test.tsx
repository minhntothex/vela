import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, beforeAll, beforeEach, expect, test, vi } from 'vitest'
import { RunDialog } from './RunDialog'
import { Workflows } from './Workflows'
import { newStep, StepType } from './definition'

const api = vi.hoisted(() => ({
  ListProjects: vi.fn(), ProjectLogo: vi.fn(), ReviewWorkflow: vi.fn(), ConfirmWorkflow: vi.fn(),
  ListWorkflows: vi.fn(), GetWorkflow: vi.fn(), ListProfiles: vi.fn(),
  ConditionReferences: vi.fn(),
  PreviewRun: vi.fn(), StartRun: vi.fn(), CancelRun: vi.fn(),
}))
vi.mock('../../bindings/github.com/minhntothex/vela/internal/app/management', () => api)
vi.mock('../../bindings/github.com/minhntothex/vela/internal/app/runs', () => api)

const workflow = { id: 'flow', versionId: 'one', definition: {
  Version: 1, Name: 'Deliver', Inputs: { task: { Type: 'string', Required: true } },
  Steps: [
    { ...newStep(StepType.Agent), PromptFile: 'plan.md' },
    { ...newStep(StepType.Command), Executable: 'go', Args: ['test', 'with space', ''] },
  ],
} }
const project = { id: 'p', name: 'Demo', contextFiles: { rules: 'rules.md' } }
const review = { workflow, project, workspace: '/demo', digest: 'digest', trusted: false }
const preview = { workspace: '/demo', token: 'ticket', steps: [
  { id: 'plan', executable: '/bin/claude', prompt: '<img src=x> [Pending output prior.plan]', pending: ['prior.plan'], policy: 'Read only' },
] }

// jsdom has no layout, and the popups measure their trigger.
beforeAll(() => vi.stubGlobal('ResizeObserver', class { observe() {} unobserve() {} disconnect() {} }))
beforeEach(() => {
  vi.resetAllMocks()
  window.history.replaceState(null, '', '/')
  api.ListProjects.mockResolvedValue([project])
  api.ProjectLogo.mockResolvedValue('')
  api.ListProfiles.mockResolvedValue([])
  api.ConditionReferences.mockResolvedValue([])
  api.ReviewWorkflow.mockResolvedValue(review)
  api.ConfirmWorkflow.mockResolvedValue(undefined)
  api.PreviewRun.mockResolvedValue(preview)
  api.CancelRun.mockResolvedValue(undefined)
  api.StartRun.mockResolvedValue({ id: 'run', status: 'awaiting_approval', step: 'approve' })
})
afterEach(cleanup)
const click = (name: string) => fireEvent.click(screen.getByText(name))

async function open() {
  const close = vi.fn()
  render(<RunDialog workflow={workflow} project={project} close={close} />)
  const input = await screen.findByLabelText('task')
  fireEvent.change(input, { target: { value: '  ' } })
  screen.getByText('Fill in every required run input.')
  expect((screen.getByRole('button', { name: /preview/i }) as HTMLButtonElement).disabled).toBe(true)
  fireEvent.change(input, { target: { value: 'Test' } })
  return close
}

test('preview shows safe causes without exposing unexpected diagnostics', async () => {
  api.ReviewWorkflow.mockResolvedValue({ ...review, trusted: true })
  await open()
  for (const message of [
    'Executable missing or not runnable. Check its path and execute permission.',
    'Profile not found. Select an existing profile or use the CLI default.',
    'Remove environment references from the agent profile. Vela cannot apply them.',
    'Remove environment references from the project. Vela cannot apply them.',
    'Run inputs must be UTF-8 text without NUL characters.',
    'Remove credentials from run inputs.',
    'Project settings, context or prompt files changed. Reopen and review the workflow.',
    'Enter a model ID or alias without spaces or leading flags.',
    'Unsupported effort for this agent. Edit the profile or use the CLI default.',
  ]) {
    api.PreviewRun.mockRejectedValueOnce(new Error(JSON.stringify({ message })))
    click('Preview run')
    await screen.findByText(message)
  }
  api.PreviewRun.mockRejectedValueOnce('private diagnostic')
  click('Preview run')
  await screen.findByText(/Preview unavailable/)
  expect(screen.queryByText(/private diagnostic/)).toBeNull()
})

test('trust, preview and dispatch require separate actions on the reviewed project version', async () => {
  await open()
  screen.getByText('/demo')
  screen.getByText(/plan.md/)
  screen.getByText('rules.md')
  screen.getByText('["go","test","with space",""]')
  expect(api.ConfirmWorkflow).not.toHaveBeenCalled()
  expect(api.PreviewRun).not.toHaveBeenCalled()
  click('Trust this version and preview')
  await screen.findByText(/Pending outputs/)
  expect(screen.queryByRole('img')).toBeNull()
  screen.getByText(/<img src=x>/)
  expect(api.ConfirmWorkflow).toHaveBeenCalledWith('p', 'flow', 'one', 'digest')
  expect(api.PreviewRun).toHaveBeenCalledWith({ projectId: 'p', workflowId: 'flow', versionId: 'one',
    digest: 'digest', inputs: { task: 'Test' } })
  expect(api.StartRun).not.toHaveBeenCalled()
  screen.getByRole('button', { name: 'Start run' }).focus()
  click('Start run')
  const outcome = await screen.findByText('Awaiting approval')
  // Start run is gone: the area that says how it went has focus.
  expect(document.activeElement).toBe(outcome.parentElement)
  expect(api.StartRun).toHaveBeenCalledExactlyOnceWith('ticket')
  expect(screen.queryByText('Start run')).toBeNull()
})

test('a review that answers for another project or version offers no confirmation', async () => {
  api.ReviewWorkflow.mockResolvedValue({ ...review, project: { ...project, id: 'other' } })
  render(<RunDialog workflow={workflow} project={project} close={vi.fn()} />)
  await screen.findByText('Could not load the run review.')
  expect(api.ReviewWorkflow).toHaveBeenCalledWith('p', 'flow')
  expect(screen.queryByText('Trust this version and preview')).toBeNull()
  cleanup()
  api.ReviewWorkflow.mockResolvedValue({ ...review, workflow: { ...workflow, versionId: 'two' } })
  render(<RunDialog workflow={workflow} project={project} close={vi.fn()} />)
  await screen.findByText(/The workflow version changed\. Reopen the saved workflow\./)
  expect(screen.queryByText('Trust this version and preview')).toBeNull()
  expect(api.ConfirmWorkflow).not.toHaveBeenCalled()
})

test('the dialog names its project, shows a skeleton and can try a failed review again', async () => {
  const removed = 'This project was removed from Vela, so nothing can start in it.'
  api.ReviewWorkflow.mockRejectedValueOnce(new Error(removed))
  render(<RunDialog workflow={workflow} project={project} close={vi.fn()} />)
  expect(screen.getByRole('dialog').textContent).toContain('DemoDeliver')
  screen.getByText('Loading')
  await screen.findByText('Could not load the run review. ' + removed)
  const again = screen.getByRole('button', { name: 'Try again' })
  again.focus()
  fireEvent.click(again)
  const input = await screen.findByLabelText('task')
  await waitFor(() => expect(document.activeElement).toBe(input))
  expect(screen.queryByRole('alert')).toBeNull()
})

test('editing inputs discards the preview and closing never starts work', async () => {
  api.ReviewWorkflow.mockResolvedValue({ ...review, trusted: true })
  const close = await open()
  click('Preview run')
  await screen.findByText('Edit inputs and models')
  click('Edit inputs and models')
  expect(api.CancelRun).toHaveBeenCalledWith('ticket')
  expect(screen.queryByText('Start run')).toBeNull()
  click('Close')
  expect(close).toHaveBeenCalledOnce()
  expect(api.StartRun).not.toHaveBeenCalled()
})

test('cancel waits for cleanup and hides backend diagnostics', async () => {
  let finish!: (result: unknown) => void
  api.StartRun.mockImplementation(() => new Promise(resolve => { finish = resolve }))
  await open()
  click('Trust this version and preview')
  await screen.findByText('Start run')
  click('Start run')
  click('Cancel run')
  expect(api.CancelRun).toHaveBeenCalledWith('ticket')
  expect(screen.getByText('Waiting for cleanup').closest('[aria-busy="true"]')).not.toBeNull()
  finish({ status: 'failed', id: 'id', cleanupUncertain: true, reason: 'sensitive diagnostic' })
  await waitFor(() => screen.getByText('Cleanup unverified'))
  expect(screen.queryByText(/sensitive/)).toBeNull()
})

test('starting a run with onStarted closes the dialog and opens the run in monitor immediately', async () => {
  api.ReviewWorkflow.mockResolvedValue({ ...review, trusted: true })
  api.StartRun.mockResolvedValue({ id: 'run-async-42', status: 'running', step: '', cleanupUncertain: false })
  const close = vi.fn()
  const onStarted = vi.fn()
  render(<RunDialog workflow={workflow} project={project} close={close} onStarted={onStarted} />)
  const input = await screen.findByLabelText('task')
  fireEvent.change(input, { target: { value: 'Ship it' } })
  click('Preview run')
  await screen.findByText('Start run')
  click('Start run')
  await waitFor(() => {
    expect(close).toHaveBeenCalledOnce()
    expect(onStarted).toHaveBeenCalledWith('run-async-42')
  })
})

test('shows fixed safe backend start refusal reasons while hiding arbitrary errors', async () => {
  api.ReviewWorkflow.mockResolvedValue({ ...review, trusted: true })
  const safeMsg = 'Workspace state could not be verified. Check the folder and Git repository.'
  api.StartRun.mockRejectedValueOnce(new Error(safeMsg))
  await open()
  click('Preview run')
  await screen.findByText('Start run')
  click('Start run')
  await screen.findByText(safeMsg)

  const removedMsg = 'This project was removed from Vela, so nothing can start in it.'
  api.StartRun.mockRejectedValueOnce(new Error(removedMsg))
  click('Preview run')
  await screen.findByText('Start run')
  click('Start run')
  await screen.findByText(removedMsg)

  api.StartRun.mockRejectedValueOnce(new Error('/Users/alice/secret-path internal failure'))
  click('Preview run')
  await screen.findByText('Start run')
  click('Start run')
  const alert = await screen.findByRole('alert')
  expect(alert.textContent).toContain('Start was cancelled or could not be confirmed.')
  expect(alert.textContent).not.toContain('/Users/alice')
  expect(alert.textContent).not.toContain('secret-path')

  const previewRefusal = 'Workspace is busy with another active run.'
  api.PreviewRun.mockRejectedValueOnce(new Error(previewRefusal))
  click('Preview run')
  await screen.findByText(previewRefusal)
})

const agentStep = (id: string, capabilities: object, profile = '') =>
  ({ id, executable: '/bin/agent', prompt: 'Go', pending: null, policy: 'POLICY-TEXT', profile, capabilities })

test('agent steps show their level, switches and model in words, with each note once', async () => {
  const sandbox = "Claude's commands have no sandbox and use your account's access."
  const asks = 'Vela asks before every command Claude runs.'
  const personal = 'Codex always applies your personal instructions in ~/.codex/AGENTS.md.'
  api.ReviewWorkflow.mockResolvedValue({ ...review, trusted: true })
  api.PreviewRun.mockResolvedValue({ ...preview, steps: [
    agentStep('a', { agent: 'claude', level: 'read-only' }, 'Reader'),
    agentStep('b', { agent: 'claude', level: 'read-files', projectInstructions: true }),
    agentStep('c', { agent: 'claude', level: 'workspace-write' }),
    agentStep('d', { agent: 'claude', level: 'run-commands', mcpServers: true, editWithoutAsking: true, model: 'sonnet', effort: 'max', notes: [sandbox, asks] }),
    agentStep('e', { agent: 'claude', level: 'run-commands', notes: [sandbox, asks] }),
    agentStep('f', { agent: 'codex', level: 'read-only', notes: [personal] }),
    agentStep('g', { agent: 'codex', level: 'workspace-write', skills: true, mcpServers: true, mcpServerNames: ['docs', 'a, b'], notes: [personal] }),
    { id: 'h', executable: '/bin/go', args: ['test'], policy: 'Local command · may modify files', capabilities: null },
  ] })
  await open()
  expect(screen.queryByRole('region', { name: 'Run preview steps' })).toBeNull()
  click('Preview run')
  await screen.findByRole('heading', { name: 'Run preview' })
  // The keyboard can reach and scroll the preview, also with no control inside it.
  expect(screen.getByRole('region', { name: 'Run preview steps' }).tabIndex).toBe(0)
  const row = (id: string) => [...document.querySelectorAll('.wf-run section')]
    .find(section => section.querySelector(':scope > strong')?.textContent === id)!.textContent
  expect(row('a')).toContain('a · Claude Code · Read-only · Profile: ReaderNo built-in toolsModel: CLI default · Effort: CLI default')
  expect(row('b')).toContain('Read filesReads and searches workspace files without askingAlso loads: Project instructions')
  expect(row('c')).toContain('Workspace writeRead and edit tools, asks before writing')
  expect(row('d')).toContain('Run commandsRead, edit and command toolsAlso loads: MCP serversModel: sonnet · Effort: max'
    + "Edits files without asking. Later command steps run the edited code with your account's access.")
  expect(row('e')).toContain('Read, edit and command tools, asks before writing')
  expect(row('f')).toContain('Codex · Read-onlyModel:')
  expect(row('g')).toContain('Codex · Workspace writeAlso loads: MCP servers ("docs", "a, b"), Skills')
  expect(row('h')).toContain('h · Local command · may modify files')
  const dialog = screen.getByRole('dialog')
  expect(dialog.textContent).not.toMatch(/POLICY-TEXT|read-only|read-files|workspace-write|run-commands/)
  const notes = screen.getByRole('region', { name: 'Agent notes' })
  expect([...notes.querySelectorAll('li')].map(item => item.textContent)).toEqual([sandbox, asks, personal])
  expect(dialog.textContent!.split(sandbox)).toHaveLength(2)
})

test('deactivating Workflows closes an open RunDialog so a hidden modal cannot trap clicks', async () => {
  api.ListWorkflows.mockResolvedValue([{ id: workflow.id, versionId: workflow.versionId, name: workflow.definition.Name }])
  api.GetWorkflow.mockResolvedValue(workflow)
  const { rerender } = render(<Workflows active onOpenRun={vi.fn()} />)
  await screen.findByText('Deliver')
  click('Deliver')
  fireEvent.click(await screen.findByRole('button', { name: 'Run…' }))
  fireEvent.click(await screen.findByRole('button', { name: 'Demo' }))
  await waitFor(() => expect(document.querySelector('dialog.wf-run')).not.toBeNull())

  rerender(<Workflows active={false} onOpenRun={vi.fn()} />)
  await waitFor(() => {
    expect(document.querySelector('dialog.wf-run')).toBeNull()
  })
})

test('Run asks which project, tells two of one name apart and starts nothing by itself', async () => {
  api.ListWorkflows.mockResolvedValue([{ id: workflow.id, versionId: workflow.versionId, name: workflow.definition.Name }])
  api.GetWorkflow.mockResolvedValue(workflow)
  api.ListProjects.mockResolvedValueOnce([]).mockRejectedValueOnce(new Error('private details'))
    .mockResolvedValue([{ id: 'p', name: 'Demo', root: '/one' }, { id: 'q', name: 'Demo', root: '/two' }])
  render(<Workflows active />)
  fireEvent.click(await screen.findByText('Deliver'))
  const run = await screen.findByRole('button', { name: 'Run…' })
  fireEvent.click(run)
  expect((await screen.findByRole('link', { name: 'Add a project' })).getAttribute('href')).toBe('#/projects/new')
  fireEvent.click(run)
  fireEvent.click(run)
  await screen.findByText('Could not load projects.')
  fireEvent.click(screen.getByRole('button', { name: 'Try again' }))
  await screen.findByText('/one')
  expect(document.querySelector('dialog.wf-run')).toBeNull()
  expect(api.ReviewWorkflow).not.toHaveBeenCalled()
  fireEvent.click(screen.getByText('/two'))
  await waitFor(() => expect(api.ReviewWorkflow).toHaveBeenCalledWith('q', 'flow'))
  expect(api.ConfirmWorkflow).not.toHaveBeenCalled()
  expect(api.PreviewRun).not.toHaveBeenCalled()
  expect(api.StartRun).not.toHaveBeenCalled()
})

test('focus follows the run dialog from inputs to preview, back, and out', async () => {
  api.ReviewWorkflow.mockResolvedValue({ ...review, trusted: true,
    workflow: { ...workflow, definition: { ...workflow.definition, Inputs: null } } })
  api.ListWorkflows.mockResolvedValue([{ id: workflow.id, versionId: workflow.versionId, name: workflow.definition.Name }])
  api.GetWorkflow.mockResolvedValue({ ...workflow, definition: { ...workflow.definition, Inputs: null } })
  render(<Workflows active />)
  fireEvent.click(await screen.findByText('Deliver'))
  // A keyboard press: the control has focus when it is used.
  const press = async (name: string) => {
    const button = await screen.findByRole('button', { name })
    button.focus()
    fireEvent.click(button)
  }
  const focused = (target: () => Element) => waitFor(() => expect(document.activeElement).toBe(target()))
  await press('Run…')
  await press('Demo')
  await press('Preview run')
  await focused(() => screen.getByRole('region', { name: 'Run preview steps' }))
  await press('Edit inputs and models')
  // The first control of the returned form: the model section, above Preview run.
  await focused(() => document.querySelector('.wf-run summary')!)
  await press('Close')
  await focused(() => screen.getByRole('button', { name: 'Run…' }))
})

test('automatic resume checkbox is off by default, kept on back, and preview sentence comes from preview', async () => {
  const sentence = 'If a usage limit stops a read-only step, Vela resumes the run by itself after the reset, at most 3 times.'
  api.ReviewWorkflow.mockResolvedValue({ ...review, trusted: true })
  await open()

  const toggle = screen.getByRole('checkbox', { name: 'Resume by itself after a usage limit' }) as HTMLInputElement
  expect(toggle.checked).toBe(false)

  // Off: autoResume is omitted and preview shows no sentence.
  click('Preview run')
  await screen.findByText('Start run')
  expect(api.PreviewRun).toHaveBeenLastCalledWith({
    projectId: 'p', workflowId: 'flow', versionId: 'one', digest: 'digest', inputs: { task: 'Test' },
  })
  expect(screen.queryByText(sentence)).toBeNull()

  // Turn on, preview answers without autoResume: sentence must come from preview, not checkbox.
  click('Edit inputs and models')
  fireEvent.click(screen.getByRole('checkbox', { name: 'Resume by itself after a usage limit' }))
  click('Preview run')
  await screen.findByText('Start run')
  expect(api.PreviewRun).toHaveBeenLastCalledWith({
    projectId: 'p', workflowId: 'flow', versionId: 'one', digest: 'digest', inputs: { task: 'Test' }, autoResume: true,
  })
  expect(screen.queryByText(sentence)).toBeNull()

  // Going back keeps the checkbox checked; when preview has autoResume, the sentence shows without warning color.
  click('Edit inputs and models')
  expect((screen.getByRole('checkbox', { name: 'Resume by itself after a usage limit' }) as HTMLInputElement).checked).toBe(true)
  api.PreviewRun.mockResolvedValueOnce({ ...preview, autoResume: true })
  click('Preview run')
  const line = await screen.findByText(sentence)
  expect(line.className).not.toContain('text-warning')
})

test('automatic resume checkbox is hidden when a workflow has no enabled agent steps', async () => {
  const commandOnly = { ...workflow, definition: {
    Version: 1, Name: 'Commands only', Inputs: null,
    Steps: [
      { ...newStep(StepType.Agent), Disabled: true },
      { ...newStep(StepType.Command), Executable: 'go', Args: ['test'] },
    ],
  } }
  api.ReviewWorkflow.mockResolvedValue({ ...review, workflow: commandOnly, trusted: true })
  render(<RunDialog workflow={commandOnly} project={project} close={vi.fn()} />)
  await screen.findByText('Preview run')
  expect(screen.queryByRole('checkbox', { name: 'Resume by itself after a usage limit' })).toBeNull()
})

test('worktree switch defaults from project, sends exact request, and shows preview details', async () => {
  const withDefault = { ...review, trusted: true, project: { ...review.project, worktreeByDefault: true } }
  api.ReviewWorkflow.mockResolvedValue(withDefault)
  await open()

  const toggle = screen.getByRole('checkbox', { name: 'Run in its own Git worktree' }) as HTMLInputElement
  expect(toggle.checked).toBe(true)

  // With worktree on, request includes worktree: true and preview renders the Worktree section without the plain workspace line.
  api.PreviewRun.mockResolvedValueOnce({
    ...preview,
    worktree: {
      branch: 'vela/deliver-1234abcd',
      base: 'a3b4c5d6e7f8091a2b3c4d5e6f7a8b9c0d1e2f3a',
      folder: '/worktrees/run-1',
      new: true,
      changes: 2,
      ignored: ['node_modules', '.env'],
      ignoredTotal: 4,
      submodules: ['vendor/kit'],
      submodulesTotal: 2,
    },
  })
  click('Preview run')
  await screen.findByRole('heading', { name: 'Run preview' })
  expect(api.PreviewRun).toHaveBeenLastCalledWith({
    projectId: 'p', workflowId: 'flow', versionId: 'one', digest: 'digest', inputs: { task: 'Test' }, worktree: true,
  })
  const wtSection = screen.getByRole('region', { name: 'Worktree' })
  expect(wtSection.textContent).toContain('vela/deliver-1234abcd')
  expect(wtSection.textContent).toContain('a3b4c5d')
  expect(wtSection.textContent).toContain('/worktrees/run-1')
  expect(wtSection.textContent).toContain('2 uncommitted changes')
  expect(wtSection.textContent).toContain('4 ignored files or folders: node_modules, .env (+2 more)')
  expect(wtSection.textContent).toContain('submodules vendor/kit (+1 more)')
  expect(screen.queryByText(review.workspace)).toBeNull()

  // Preview with nothing missing omits "Not in it".
  click('Edit inputs and models')
  expect((screen.getByRole('checkbox', { name: 'Run in its own Git worktree' }) as HTMLInputElement).checked).toBe(true)
  api.PreviewRun.mockResolvedValueOnce({
    ...preview,
    worktree: {
      branch: 'vela/deliver-clean',
      base: '11223344556677889900',
      folder: '/worktrees/run-2',
      new: true,
    },
  })
  click('Preview run')
  await screen.findByRole('heading', { name: 'Run preview' })
  expect(screen.getByRole('region', { name: 'Worktree' }).textContent).not.toContain('Not in it')

  // Turning off omits worktree from PreviewRun request.
  click('Edit inputs and models')
  fireEvent.click(screen.getByRole('checkbox', { name: 'Run in its own Git worktree' }))
  click('Preview run')
  await screen.findByRole('heading', { name: 'Run preview' })
  expect(api.PreviewRun).toHaveBeenLastCalledWith({
    projectId: 'p', workflowId: 'flow', versionId: 'one', digest: 'digest', inputs: { task: 'Test' },
  })
  expect(Object.hasOwn(api.PreviewRun.mock.calls.at(-1)![0], 'worktree')).toBe(false)
})

test('worktree switch is shown for a command-only workflow and keeps user choice across review reload', async () => {
  const commandOnly = { ...workflow, definition: {
    Version: 1, Name: 'Commands only', Inputs: null,
    Steps: [{ ...newStep(StepType.Command), Executable: 'go', Args: ['test'] }],
  } }
  const proj = { ...review.project, worktreeByDefault: false }
  api.ReviewWorkflow.mockResolvedValue({ ...review, trusted: true, project: proj, workflow: commandOnly })
  const { rerender } = render(<RunDialog workflow={commandOnly} project={project} close={vi.fn()} />)
  const toggle = await screen.findByRole('checkbox', { name: 'Run in its own Git worktree' }) as HTMLInputElement
  expect(toggle.checked).toBe(false)
  expect(screen.queryByRole('checkbox', { name: 'Resume by itself after a usage limit' })).toBeNull()

  fireEvent.click(toggle)
  expect(toggle.checked).toBe(true)

  // Trigger a review reload with a new workflow object reference; user toggle must stay on.
  api.ReviewWorkflow.mockResolvedValueOnce({ ...review, trusted: true, project: proj, workflow: { ...commandOnly } })
  rerender(<RunDialog workflow={{ ...commandOnly }} project={project} close={vi.fn()} />)
  await waitFor(() => expect(api.ReviewWorkflow).toHaveBeenCalledTimes(2))
  expect((screen.getByRole('checkbox', { name: 'Run in its own Git worktree' }) as HTMLInputElement).checked).toBe(true)
})

test('preview shows session continuity on steps and kept sessions in agent notes', async () => {
  api.ReviewWorkflow.mockResolvedValue({ ...review, trusted: true })
  api.PreviewRun.mockResolvedValueOnce({
    ...preview,
    steps: [
      { ...agentStep('plan', { agent: 'claude', level: 'read-only' }), keepsSession: true },
      { ...agentStep('work', { agent: 'codex', level: 'workspace-write' }), sourceId: 'work', loop: 'fix', round: 1, continues: 'work', keepsSession: true },
      { ...agentStep('work-r2', { agent: 'codex', level: 'workspace-write' }), sourceId: 'work', loop: 'fix', round: 2, continues: 'work' },
      { ...agentStep('review', { agent: 'claude', level: 'read-only' }), continues: 'plan' },
    ],
  })
  await open()
  click('Preview run')
  await screen.findByRole('heading', { name: 'Run preview' })
  screen.getByText('Continues its own session from round 2 on')
  screen.getByText('Continues the session of plan')
  const notes = screen.getByRole('region', { name: 'Agent notes' })
  expect(notes.textContent).toContain('Claude Code keeps the sessions of plan in its own storage.')
  expect(notes.textContent).toContain('Codex keeps the sessions of work in its own storage.')
})
