import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import { RunDialog } from './RunDialog'
import { Workflows } from './Workflows'
import { newStep, StepType } from './definition'

const api = vi.hoisted(() => ({
  ActiveProject: vi.fn(), ReviewWorkflow: vi.fn(), ConfirmWorkflow: vi.fn(),
  ListWorkflows: vi.fn(), GetWorkflow: vi.fn(), ListProfiles: vi.fn(),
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

beforeEach(() => {
  vi.resetAllMocks()
  api.ActiveProject.mockResolvedValue('p')
  api.ListProfiles.mockResolvedValue([])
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
  render(<RunDialog workflow={workflow} close={close} />)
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
  click('Start run')
  await screen.findByText('Awaiting approval')
  expect(api.StartRun).toHaveBeenCalledExactlyOnceWith('ticket')
  expect(screen.queryByText('Start run')).toBeNull()
})

test('a project switch or newer workflow prevents confirmation', async () => {
  await open()
  api.ActiveProject.mockResolvedValue('other')
  click('Trust this version and preview')
  await screen.findByText('The active project changed. Reopen the run dialog.')
  expect(api.ConfirmWorkflow).not.toHaveBeenCalled()
  expect(api.PreviewRun).not.toHaveBeenCalled()
  cleanup()
  api.ActiveProject.mockResolvedValue('p')
  api.ListProfiles.mockResolvedValue([])
  api.ReviewWorkflow.mockResolvedValue({ ...review, workflow: { ...workflow, versionId: 'two' } })
  render(<RunDialog workflow={workflow} close={vi.fn()} />)
  await screen.findByText('The workflow version changed. Reopen the saved workflow.')
  expect(screen.queryByText('Trust this version and preview')).toBeNull()
})

test('editing inputs discards the preview and closing never starts work', async () => {
  api.ReviewWorkflow.mockResolvedValue({ ...review, trusted: true })
  const close = await open()
  click('Preview run')
  await screen.findByText('Edit inputs')
  click('Edit inputs')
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
  screen.getByText('Waiting for cleanup…')
  finish({ status: 'failed', id: 'id', cleanupUncertain: true, reason: 'sensitive diagnostic' })
  await waitFor(() => screen.getByText('Cleanup unverified'))
  expect(screen.queryByText(/sensitive/)).toBeNull()
})

test('starting a run with onStarted closes the dialog and opens the run in monitor immediately', async () => {
  api.ReviewWorkflow.mockResolvedValue({ ...review, trusted: true })
  api.StartRun.mockResolvedValue({ id: 'run-async-42', status: 'running', step: '', cleanupUncertain: false })
  const close = vi.fn()
  const onStarted = vi.fn()
  render(<RunDialog workflow={workflow} close={close} onStarted={onStarted} />)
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

  const mismatchMsg = 'This run belongs to another project. Select the run\'s project before continuing.'
  api.StartRun.mockRejectedValueOnce(new Error(mismatchMsg))
  click('Preview run')
  await screen.findByText('Start run')
  click('Start run')
  await screen.findByText(mismatchMsg)

  api.StartRun.mockRejectedValueOnce(new Error('/Users/alice/secret-path internal failure'))
  click('Preview run')
  await screen.findByText('Start run')
  click('Start run')
  const alert = await screen.findByRole('alert')
  expect(alert.textContent).toContain('Start was cancelled or could not be confirmed.')
  expect(alert.textContent).not.toContain('/Users/alice')
  expect(alert.textContent).not.toContain('secret-path')

  const previewRefusal = 'This run belongs to another project. Select the run\'s project before continuing.'
  api.PreviewRun.mockRejectedValueOnce(new Error(previewRefusal))
  click('Preview run')
  await screen.findByText(previewRefusal)
})

test('deactivating Workflows closes an open RunDialog so a hidden modal cannot trap clicks', async () => {
  api.ListWorkflows.mockResolvedValue([{ id: workflow.id, versionId: workflow.versionId, name: workflow.definition.Name }])
  api.GetWorkflow.mockResolvedValue(workflow)
  const { rerender } = render(<Workflows active onOpenRun={vi.fn()} />)
  await screen.findByText('Deliver')
  click('Deliver')
  await screen.findByRole('button', { name: 'Run…' })
  fireEvent.click(screen.getByRole('button', { name: 'Run…' }))
  await waitFor(() => expect(document.querySelector('dialog.wf-run')).not.toBeNull())

  rerender(<Workflows active={false} onOpenRun={vi.fn()} />)
  await waitFor(() => {
    expect(document.querySelector('dialog.wf-run')).toBeNull()
  })
})
