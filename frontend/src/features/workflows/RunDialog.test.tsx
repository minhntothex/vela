import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import { RunDialog } from './RunDialog'
import { newStep, StepType } from './definition'

const api = vi.hoisted(() => ({
  ActiveProject: vi.fn(), ReviewWorkflow: vi.fn(), ConfirmWorkflow: vi.fn(),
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
  { id: 'plan', prompt: '<img src=x> [Pending output prior.plan]', pending: ['prior.plan'], policy: 'Read only' },
] }

beforeEach(() => {
  vi.resetAllMocks()
  api.ActiveProject.mockResolvedValue('p')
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
  expect((screen.getByRole('button', { name: /preview/i }) as HTMLButtonElement).disabled).toBe(true)
  fireEvent.change(input, { target: { value: 'Test' } })
  return close
}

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
  await screen.findByRole('alert')
  expect(api.ConfirmWorkflow).not.toHaveBeenCalled()
  expect(api.PreviewRun).not.toHaveBeenCalled()
  cleanup()
  api.ActiveProject.mockResolvedValue('p')
  api.ReviewWorkflow.mockResolvedValue({ ...review, workflow: { ...workflow, versionId: 'two' } })
  render(<RunDialog workflow={workflow} close={vi.fn()} />)
  await screen.findByRole('alert')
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
