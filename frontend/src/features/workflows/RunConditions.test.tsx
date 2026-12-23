import { cleanup, fireEvent, render, screen, within } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import { RunDialog } from './RunDialog'
import { newStep, StepType } from './definition'

const api = vi.hoisted(() => ({
  ActiveProject: vi.fn(), ReviewWorkflow: vi.fn(), ConfirmWorkflow: vi.fn(),
  PreviewRun: vi.fn(), StartRun: vi.fn(), CancelRun: vi.fn(), ListProfiles: vi.fn(),
}))
vi.mock('../../bindings/github.com/minhntothex/vela/internal/app/management', () => api)
vi.mock('../../bindings/github.com/minhntothex/vela/internal/app/runs', () => api)

const literal = 'zq-compared-literal'
const workflow = { id: 'flow', versionId: 'one', definition: {
  Version: 1, Name: 'Conditional', Inputs: {}, Steps: [{ ...newStep(StepType.Command), Executable: 'go' }],
} }
const review = { workflow, project: { id: 'p', name: 'Demo' }, workspace: '/demo', digest: 'digest', trusted: true }

// The client type has no compared value. Inject one to prove the dialog ignores unknown fields.
const when = (ref: string, testName: string) => ({ ref, test: testName, value: literal })

const row = (id: string, extra: object = {}) => ({ id, executable: '/bin/' + id, profile: '', policy: 'Local command', prompt: '', args: [id + '-arg'], pending: null, ...extra })

const conditional = {
  token: 'ticket', workspace: '/demo',
  steps: [
    { id: 'intake', executable: '', profile: '', policy: 'Skipped by its condition · not checked', prompt: '', args: null, pending: null },
    row('checklist', { executable: '/bin/claude', args: null, advisory: 'The prompt is empty if its conditional producer is skipped, and the step would fail.' }),
    row('scan'),
    row('publish'),
  ],
  conditions: [
    { stepId: 'intake', outcome: 'skip', tests: [when('inputs.ticket', 'present')] },
    { stepId: 'scan', outcome: 'run', tests: [when('inputs.mode', 'equals')] },
    { stepId: 'confirm', outcome: 'skip', tests: [when('inputs.ticket', 'present')] },
    { stepId: 'publish', outcome: 'may_skip', tests: [when('steps.scan.outputs.changes.content', 'contains'), when('inputs.mode', 'absent')] },
  ],
  bypasses: [
    { gateId: 'confirm', targetId: 'publish', certain: true, tests: [when('inputs.ticket', 'present')] },
    { gateId: 'gate', targetId: 'scan', certain: false, tests: [when('steps.scan.outputs.changes.content', 'not_equals')] },
  ],
}

beforeEach(() => {
  vi.resetAllMocks()
  api.ActiveProject.mockResolvedValue('p')
  api.ListProfiles.mockResolvedValue([])
  api.ReviewWorkflow.mockResolvedValue(review)
  // The service returns a new object for every preview.
  api.PreviewRun.mockImplementation(async () => structuredClone(conditional))
  api.CancelRun.mockResolvedValue(undefined)
  api.StartRun.mockResolvedValue({ id: 'run', status: 'completed' })
})
afterEach(cleanup)

async function preview() {
  render(<RunDialog workflow={workflow} close={() => {}} />)
  fireEvent.click(await screen.findByText('Preview run'))
  await screen.findByText('Run preview')
}

const section = (id: string) => screen.getByText(id, { selector: 'section > strong' }).parentElement!.textContent
const start = () => screen.getByRole('button', { name: 'Start run' }) as HTMLButtonElement
const checkbox = () => screen.getByRole('checkbox', { name: 'I understand that these approvals can be bypassed' }) as HTMLInputElement

test('shows outcomes, gates, advisories and unchecked rows without compared values', async () => {
  await preview()

  expect(section('intake')).toBe('intake · Skipped by its condition · not checked Will be skipped · Depends on inputs.ticket (test: present)Command not checked.')
  expect(section('confirm')).toBe('confirm · ApprovalWill be skipped · Depends on inputs.ticket (test: present)')
  expect(section('publish')).toContain('May be skipped · Depends on steps.scan.outputs.changes.content (test: contains), inputs.mode (test: absent)')
  expect(section('scan')).toContain('Condition met · Depends on inputs.mode (test: equals)')
  expect(section('checklist')).toContain('Note: The prompt is empty if its conditional producer is skipped, and the step would fail.')
  expect(section('checklist')).not.toContain('Depends on')
  expect(document.body.textContent).not.toContain('null')
  expect(document.body.innerHTML).not.toContain(literal)
})

test('names every bypassed gate and target and blocks start until acknowledged', async () => {
  await preview()

  const warning = screen.getByRole('group', { name: 'Approval bypass warning' })
  within(warning).getByText('Warning: approval can be bypassed')
  expect(within(warning).getAllByRole('listitem').map(item => item.textContent)).toEqual([
    'Approval confirm will not be asked before step publish. Depends on inputs.ticket (test: present).',
    'Approval gate may not be asked before step scan. Depends on steps.scan.outputs.changes.content (test: not_equals).',
  ])
  within(warning).getByText('A target step may still be skipped by its own condition.')

  expect(start().disabled).toBe(true)
  expect(document.getElementById(start().getAttribute('aria-describedby')!)!.textContent)
    .toBe('Acknowledge the approval warning to start.')
  fireEvent.click(start())
  expect(api.StartRun).not.toHaveBeenCalled()

  fireEvent.click(checkbox())
  expect(start().disabled).toBe(false)
  expect(start().getAttribute('aria-describedby')).toBeNull()
  fireEvent.click(checkbox())
  expect(start().disabled).toBe(true)
  fireEvent.click(checkbox())
  fireEvent.click(start())
  await screen.findByText('Run completed')
  expect(api.StartRun).toHaveBeenCalledWith('ticket')
})

test('clears the acknowledgement when the preview changes', async () => {
  await preview()
  fireEvent.click(checkbox())

  fireEvent.click(screen.getByText('Edit inputs'))
  fireEvent.click(screen.getByText('Preview run'))
  await screen.findByText('Run preview')

  expect(checkbox().checked).toBe(false)
  expect(start().disabled).toBe(true)
})

test('asks for no acknowledgement without a bypass', async () => {
  api.PreviewRun.mockResolvedValue({ token: 'ticket', workspace: '/demo', steps: [row('scan')] })
  await preview()

  expect(screen.queryByRole('checkbox')).toBeNull()
  expect(screen.queryByText(/approval can be bypassed/)).toBeNull()
  expect(screen.queryByText(/Depends on/)).toBeNull()
  expect(start().disabled).toBe(false)
})
