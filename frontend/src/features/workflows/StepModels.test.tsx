import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import { RunDialog } from './RunDialog'
import { newStep, StepType } from './definition'

const api = vi.hoisted(() => ({
  ReviewWorkflow: vi.fn(), ConfirmWorkflow: vi.fn(), ListProfiles: vi.fn(),
  PreviewRun: vi.fn(), StartRun: vi.fn(), CancelRun: vi.fn(),
}))
vi.mock('../../bindings/github.com/minhntothex/vela/internal/app/management', () => api)
vi.mock('../../bindings/github.com/minhntothex/vela/internal/app/runs', () => api)

const agent = (ID: string, Agent: string, Profile = '', extra: object = {}) =>
  ({ ...newStep(StepType.Agent), ID, Agent, Profile, Prompt: 'Go', ...extra })
const profiles = [
  { id: 'c1', name: 'Writer', agent: 'claude', model: 'sonnet', effort: 'low' },
  { id: 'x1', name: 'Default', agent: 'codex', model: 'custom-base', effort: '' },
  { id: 'x2', name: 'Twice', agent: 'codex', model: '', effort: '' },
  { id: 'x3', name: 'Twice', agent: 'codex', model: '', effort: '' },
]
const command = { ...newStep(StepType.Command), Executable: 'go' }

beforeEach(() => {
  vi.resetAllMocks()
  api.ListProfiles.mockResolvedValue(profiles)
  api.CancelRun.mockResolvedValue(undefined)
  api.PreviewRun.mockResolvedValue({ token: 'ticket', workspace: '/demo', steps: [] })
})
afterEach(cleanup)

async function open(steps: object[], defaultProfileId = '') {
  const workflow = { id: 'flow', versionId: 'one', definition: { Version: 1, Name: 'Choose', Inputs: {}, Steps: steps } }
  api.ReviewWorkflow.mockResolvedValue({ workflow, project: { id: 'p', name: 'Demo', defaultProfileId },
    workspace: '/demo', digest: 'digest', trusted: true })
  render(<RunDialog workflow={workflow as never} project={{ id: 'p', name: 'Demo' }} close={vi.fn()} />)
  await screen.findByRole('button', { name: 'Preview run' })
}
const step = (id: string) => within(screen.getByRole('group', { name: `Model and effort for ${id}`, hidden: true }))
const summary = (id: string) => screen.getByRole('group', { name: `Model and effort for ${id}`, hidden: true })
  .closest('details')!.querySelector('summary')!.textContent
const set = (id: string, label: string, value: string) =>
  fireEvent.change(step(id).getByLabelText(label), { target: { value } })
const sent = () => api.PreviewRun.mock.lastCall![0].modelChoices
async function preview() {
  const calls = api.PreviewRun.mock.calls.length
  fireEvent.click(screen.getByRole('button', { name: 'Preview run' }))
  await screen.findByRole('button', { name: 'Start run' })
  expect(api.PreviewRun.mock.calls).toHaveLength(calls + 1)
}

test('lists each enabled agent step once, closed, with the values of its profile in effect', async () => {
  await open([agent('named', 'claude', 'Writer'), agent('by-id', 'claude', 'c1'), agent('project', 'codex'),
    agent('other-agent', 'claude'), agent('off', 'claude', 'Writer', { Disabled: true }), command], 'x1')
  const section = screen.getByRole('region', { name: 'Model and effort' })
  expect([...section.querySelectorAll('summary')].map(item => item.textContent)).toEqual([
    'named · Claude Code · Model: sonnet · Effort: low',
    'by-id · Claude Code · Model: sonnet · Effort: low',
    'project · Codex · Model: custom-base · Effort: CLI default',
    // The project's default is for another agent, so the CLI defaults apply.
    'other-agent · Claude Code · Model: CLI default · Effort: CLI default',
  ])
  expect([...section.querySelectorAll('details')].some(item => item.open)).toBe(false)
  expect((step('project').getByLabelText('Model ID') as HTMLInputElement).value).toBe('custom-base')
  // The same choices as the profile form, for the step's agent.
  expect(step('project').queryByRole('option', { name: 'max', hidden: true })).toBeNull()
  expect(step('named').getByRole('option', { name: 'max', hidden: true })).toBeTruthy()
})

test('without a choice or a default nothing is sent', async () => {
  await open([agent('plain', 'codex')])
  expect(summary('plain')).toBe('plain · Codex · Model: CLI default · Effort: CLI default')
  await preview()
  expect(sent()).toBeUndefined()
})

test('sends both values of a changed step only, and the other step of the same profile sends nothing', async () => {
  await open([agent('first', 'claude', 'Writer'), agent('second', 'claude', 'Writer')])
  set('first', 'Effort', 'max')
  expect(summary('first')).toBe('first · Claude Code · Model: sonnet · Effort: max · Changed for this run')
  expect(summary('second')).toBe('second · Claude Code · Model: sonnet · Effort: low')
  await preview()
  expect(sent()).toEqual({ first: { model: 'sonnet', effort: 'max' } })
})

test('back to the profile values sends nothing, by the button or by hand', async () => {
  await open([agent('first', 'claude', 'Writer')])
  set('first', 'Model', 'opus')
  fireEvent.click(step('first').getByRole('option', { name: 'opus', hidden: true }))
  fireEvent.click(screen.getByText('Use the profile\'s values'))
  expect((step('first').getByLabelText('Model') as HTMLSelectElement).value).toBe('sonnet')
  expect(screen.queryByText('Use the profile\'s values')).toBeNull()
  expect(document.activeElement?.tagName).toBe('SUMMARY')
  set('first', 'Model', 'custom')
  set('first', 'Model ID', 'my-model')
  set('first', 'Model', 'sonnet')
  expect(screen.queryByText('Use the profile\'s values')).toBeNull()
  await preview()
  expect(sent()).toBeUndefined()
})

test('a changed choice after a preview blocks the start until the next preview', async () => {
  await open([agent('first', 'claude', 'Writer')])
  await preview()
  expect(sent()).toBeUndefined()
  fireEvent.click(screen.getByRole('button', { name: 'Edit inputs and models' }))
  expect(api.CancelRun).toHaveBeenCalledWith('ticket')
  set('first', 'Model', 'haiku')
  expect(screen.queryByRole('button', { name: 'Start run' })).toBeNull()
  await preview()
  expect(sent()).toEqual({ first: { model: 'haiku', effort: 'low' } })
  // The choice survives a round trip to the preview.
  fireEvent.click(screen.getByRole('button', { name: 'Edit inputs and models' }))
  expect(summary('first')).toContain('Model: haiku · Effort: low · Changed for this run')
  expect((step('first').getByLabelText('Model') as HTMLSelectElement).value).toBe('haiku')
  expect(api.StartRun).not.toHaveBeenCalled()
})

test('the fields cannot change while a preview is pending', async () => {
  let finish = (_: object) => {}
  api.PreviewRun.mockImplementation(() => new Promise(resolve => { finish = resolve }))
  await open([agent('first', 'claude', 'Writer')])
  fireEvent.click(screen.getByRole('button', { name: 'Preview run' }))
  await waitFor(() => expect((summary('first'), screen.getByRole('group', { name: 'Model and effort for first', hidden: true }) as HTMLFieldSetElement).disabled).toBe(true))
  finish({ token: 'ticket', workspace: '/demo', steps: [] })
  await screen.findByRole('button', { name: 'Start run' })
})

test('an empty or invalid custom model blocks the preview and shows its step', async () => {
  await open([agent('first', 'claude', 'Writer')])
  set('first', 'Model', 'custom')
  for (const value of ['', '-flag']) {
    set('first', 'Model ID', value)
    fireEvent.click(screen.getByRole('button', { name: 'Preview run' }))
    await screen.findByText('Enter a model ID or alias without spaces or leading flags.')
    expect(step('first').getByLabelText('Model ID').closest('details')!.open).toBe(true)
    expect(document.activeElement).toBe(step('first').getByLabelText('Model ID'))
  }
  expect(api.PreviewRun).not.toHaveBeenCalled()
  set('first', 'Model ID', 'my-model')
  await preview()
  expect(sent()).toEqual({ first: { model: 'my-model', effort: 'low' } })
})

test('a profile that cannot be told offers no fields, sends nothing and leaves the refusal to the app', async () => {
  const refusal = 'Profile not found. Select an existing profile or use the CLI default.'
  api.PreviewRun.mockRejectedValue(new Error(refusal))
  await open([agent('gone', 'claude', 'Gone'), agent('twice', 'codex', 'Twice'), agent('wrong', 'codex', 'Writer'), agent('kept', 'claude', 'Writer')])
  for (const id of ['gone', 'twice', 'wrong']) screen.getByText(`${id}: model and effort cannot be changed. Check the step's profile.`)
  expect(screen.getAllByRole('group', { name: /Model and effort for/, hidden: true })).toHaveLength(1)
  fireEvent.click(screen.getByRole('button', { name: 'Preview run' }))
  await screen.findByText(refusal)
  expect(sent()).toBeUndefined()
})

test('profiles that cannot be loaded do not stop a preview', async () => {
  api.ListProfiles.mockRejectedValue(new Error('private diagnostic'))
  await open([agent('first', 'claude', 'Writer')])
  await screen.findByText('The profiles could not be loaded, so model and effort cannot be changed here.')
  await preview()
  expect(sent()).toBeUndefined()
  expect(screen.queryByText(/private diagnostic/)).toBeNull()
})

test('the preview says which steps have a choice for this run', async () => {
  const row = (id: string, capabilities: object) => ({ id, executable: '/bin/claude', prompt: 'Go', policy: 'policy', capabilities })
  api.PreviewRun.mockResolvedValue({ token: 'ticket', workspace: '/demo', steps: [
    row('first', { agent: 'claude', level: 'run-commands', model: 'opus', effort: 'low', changedForRun: true }),
    row('second', { agent: 'claude', level: 'run-commands', model: 'sonnet', effort: 'low' }),
  ] })
  await open([agent('first', 'claude', 'Writer'), agent('second', 'claude', 'Writer')])
  await preview()
  const text = (id: string) => [...document.querySelectorAll('.wf-run section > strong')]
    .find(item => item.textContent === id)!.parentElement!.textContent
  expect(text('first')).toContain('Model: opus · Effort: low · Chosen for this run')
  expect(text('second')).not.toContain('Chosen for this run')
})

test('a step offers no fields when the default profile is gone, or when an Antigravity step has none', async () => {
  await open([agent('gone', 'codex'), agent('agy', 'agy')], 'removed')
  expect(screen.queryByRole('group', { name: /Model and effort for/, hidden: true })).toBeNull()
  cleanup()
  // The default is for another agent. Antigravity has no CLI default to fall back to.
  await open([agent('plain', 'claude'), agent('agy', 'agy')], 'x1')
  expect(step('plain').getByLabelText('Model')).toBeTruthy()
  expect(screen.queryByRole('group', { name: 'Model and effort for agy', hidden: true })).toBeNull()
})
