import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import { Workflows } from './Workflows'
import { Fields } from './Fields'
import { newStep, OutputSource, stepIssues, StepType, type Workflow } from './definition'

const api = vi.hoisted(() => ({
  ListWorkflows: vi.fn(), GetWorkflow: vi.fn(), ValidateWorkflow: vi.fn(), SaveWorkflow: vi.fn(),
  DuplicateWorkflow: vi.fn(), RemoveWorkflow: vi.fn(), ImportWorkflow: vi.fn(), ExportWorkflow: vi.fn(),
  ConfirmWorkflow: vi.fn(), ReviewWorkflow: vi.fn(), ListProfiles: vi.fn(), PromptReferences: vi.fn(),
  ValidateWorkflowYAML: vi.fn(), SaveWorkflowYAML: vi.fn(), ConditionReferences: vi.fn(), WorkflowWarnings: vi.fn(), WorkflowYAMLWarnings: vi.fn(),
}))
vi.mock('../../bindings/github.com/minhntothex/vela/internal/app/management', () => api)
vi.mock('../../bindings/github.com/minhntothex/vela/internal/app/runs', () => ({}))
// The library's dialogs share a helper with the management pages, which loads the desktop runtime;
// jsdom's drag events are too bare for its drop handlers.
vi.mock('../../bindings/github.com/minhntothex/vela/internal/desktop/service', () => ({}))
vi.mock('../../bindings/github.com/minhntothex/vela/internal/app/executions', () => ({}))

const plan = { ...newStep(StepType.Agent), ID: 'plan', Prompt: 'Write a plan',
  Outputs: { spec: { Source: OutputSource.FinalResponse, Filename: 'plan.md', Path: '', Required: true } } }
const build = { ...newStep(StepType.Command), ID: 'build', Executable: 'build',
  Args: ['{{ steps.plan.outputs.spec.path }}', '', 'with spaces'] }
const gate = { ...newStep(StepType.Approval), ID: 'approve', Target: 'build', Action: 'Build',
  Evidence: ['steps.plan.outputs.spec'] }
const saved: Workflow = { id: 'existing', versionId: 'v1', definition: {
  Name: 'Release', Version: 1, Inputs: null, Steps: [plan, gate, build],
} }
const summary = { id: saved.id, versionId: saved.versionId, name: saved.definition.Name }

beforeEach(() => {
  vi.resetAllMocks()
  window.history.replaceState(null, '', '/')
  api.ListWorkflows.mockResolvedValue([summary])
  api.ListProfiles.mockResolvedValue([{ id: 'p1', name: 'Deep', agent: 'codex' }, { id: 'p2', name: 'Quick', agent: 'claude' }])
  api.GetWorkflow.mockResolvedValue(saved)
  api.ConditionReferences.mockResolvedValue([])
  api.WorkflowWarnings.mockResolvedValue([])
  api.WorkflowYAMLWarnings.mockResolvedValue([])
  api.SaveWorkflow.mockImplementation(async (w: Workflow) => ({ ...w, id: w.id || 'saved', versionId: 'v2' }))
})
afterEach(() => {
  cleanup()
  expect(api.ConfirmWorkflow).not.toHaveBeenCalled()
  expect(api.ReviewWorkflow).not.toHaveBeenCalled()
})

async function library() {
  render(<Workflows active />)
  await screen.findByText('Release')
  expect(screen.queryByText('Run workflow')).toBeNull()
}
const click = (label: string) => fireEvent.click(screen.getByText(label))
const fill = (name: string, value: string) => fireEvent.change(screen.getByLabelText(name), { target: { value } })
async function editor() {
  await library()
  click('Release')
  await screen.findByLabelText('Prompt')
}

// A typed ID reaches the draft on Enter, as on leaving the field.
function rename(value: string) {
  fill('Step ID', value)
  fireEvent.keyDown(screen.getByLabelText('Step ID'), { key: 'Enter' })
}
const stepList = () => screen.getByRole('list', { name: 'Workflow steps' })
const stepRows = () => [...stepList().querySelectorAll<HTMLElement>('[data-step]')]
const move = (key: 'ArrowUp' | 'ArrowDown') => fireEvent.keyDown(stepList().querySelector('[aria-current="step"]')!, { altKey: true, key })
const arrange = () => fireEvent.click(screen.getByLabelText('Edit steps'))
async function add(type: 'Agent' | 'Command' | 'Approval') {
  fireEvent.keyDown(screen.getByLabelText('Add step'), { key: 'Enter' })
  fireEvent.click(await screen.findByRole('menuitem', { name: type }))
}
async function rowAction(id: string, item: string) {
  fireEvent.keyDown(screen.getByLabelText('Actions for ' + id), { key: 'Enter' })
  fireEvent.click(await screen.findByRole('menuitem', { name: item }))
}

const group = (n: number) => within(screen.getByRole('group', { name: 'Loop ' + n }))
const choice = (n: number, name: string) => group(n).getByLabelText(name) as HTMLSelectElement
const set = (n: number, name: string, value: string) => fireEvent.change(choice(n, name), { target: { value } })

test.each([
  ['disabling', () => click('Disable'), 'Step “plan” is disabled. Enable it or choose another step.'],
  ['deleting', () => click('Delete'), 'Step “plan” is not available. Choose another step.'],
  ['moving', () => move('ArrowDown'), 'The first step comes after the last step. Choose steps in workflow order.'],
])('%s a loop boundary step keeps the loop and names the problem', async (_name, change, problem) => {
  const Loops = [{ ID: 'rounds', First: 'plan', Last: 'build', Until: { Output: 'verdict', NotEquals: 'CHANGES' }, MaxRounds: 3 }]
  // No template reference, so only the loop can be wrong and Validate stays enabled.
  api.GetWorkflow.mockResolvedValue({ ...saved, definition: { ...saved.definition, Loops, Steps: [{ ...plan, Timeout: 60e9 }, { ...build, Args: null, Timeout: 60e9 }] } })
  await editor()
  expect(screen.queryByText(/Repeat steps needs fixing/)).toBeNull()
  change()
  expect(screen.getByText(/Repeat steps needs fixing/)).toBeTruthy()
  click('Workflow settings')
  expect(group(1).getByText(problem)).toBeTruthy()
  expect(choice(1, 'First step').value).toBe('plan')
  expect(choice(1, 'Last step').value).toBe('build')
  click('Done')
  api.ValidateWorkflow.mockRejectedValue(new Error('Choose existing loop endpoints in workflow order.'))
  click('Validate')
  expect((await screen.findByText('Choose existing loop endpoints in workflow order.')).closest('[role="alert"]')).toBeTruthy()
  expect(api.SaveWorkflow).not.toHaveBeenCalled()
  click('Workflow settings')
  expect(choice(1, 'First step').value).toBe('plan')
})

test('renaming a loop boundary step takes the loop with it', async () => {
  const Loops = [{ ID: 'rounds', First: 'plan', Last: 'build', Until: { Output: 'verdict', NotEquals: 'CHANGES' }, MaxRounds: 3 }]
  api.GetWorkflow.mockResolvedValue({ ...saved, definition: { ...saved.definition, Loops, Steps: [{ ...plan, Timeout: 60e9 }, { ...build, Args: null, Timeout: 60e9 }] } })
  await editor()
  rename('renamed')
  expect(screen.queryByText(/Repeat steps needs fixing/)).toBeNull()
  click('Workflow settings')
  expect(choice(1, 'First step').value).toBe('renamed')
  expect(choice(1, 'Last step').value).toBe('build')
})

test('two loops survive the form, the YAML tab and the form again', async () => {
  const Steps = ['a', 'b'].map(ID => ({ ...build, ID, Args: null, Timeout: 60e9 }))
  let stored: Workflow = { ...saved, definition: { ...saved.definition, Steps } }
  api.GetWorkflow.mockImplementation(async () => stored)
  api.SaveWorkflow.mockImplementation(async (w: Workflow) => stored = { ...w, versionId: 'v2' })
  // JSON stands in for YAML; the Go tests cover the format itself.
  api.ExportWorkflow.mockImplementation(async () => JSON.stringify(stored.definition))
  api.SaveWorkflowYAML.mockImplementation(async (id: string, _version: string, source: string) =>
    stored = { id, versionId: 'v3', definition: JSON.parse(source) })
  await library()
  click('Release')
  await screen.findByLabelText('Step ID')
  click('Workflow settings')
  for (const [n, id] of [[1, 'a'], [2, 'b']] as const) {
    click('+ Add loop')
    set(n, 'First step', id)
    set(n, 'Last step', id)
    fireEvent.click(group(n).getByText('Add verdict output'))
  }
  set(2, 'Stop rule', 'stop')
  set(2, 'Verdict value', 'PASS')
  click('Done')
  click('YAML')
  expect(await screen.findByText('Save form changes before opening YAML.')).toBeTruthy()

  api.ValidateWorkflow.mockRejectedValueOnce(new Error('Set a positive timeout for every loop step.'))
  click('Save')
  expect(await screen.findByText('Set a positive timeout for every loop step.')).toBeTruthy()
  expect(api.SaveWorkflow).not.toHaveBeenCalled()

  click('Save')
  await screen.findByText('Saved locally')
  const loops = [
    { ID: 'loop', First: 'a', Last: 'a', Until: { Output: 'verdict', NotEquals: 'CHANGES' }, MaxRounds: 5 },
    { ID: 'loop_2', First: 'b', Last: 'b', Until: { Output: 'verdict', Equals: 'PASS' }, MaxRounds: 5 },
  ]
  expect(stored.definition.Loops).toEqual(loops)
  click('YAML')
  const source = await screen.findByLabelText('Workflow YAML') as HTMLTextAreaElement
  fireEvent.change(source, { target: { value: source.value.replace('"Release"', '"Edited"') } })
  click('Save')
  await screen.findByText('Saved locally · Review before use')
  expect(stored.definition.Loops).toEqual(loops)
  click('Workflow settings')
  expect(choice(1, 'Stop rule').value).toBe('repeat')
  expect(choice(1, 'Verdict value').value).toBe('CHANGES')
  expect(choice(2, 'Stop rule').value).toBe('stop')
  expect(choice(2, 'Verdict value').value).toBe('PASS')
  expect(stored.definition.Steps![1].Outputs!.verdict!.Values).toEqual(['CHANGES', 'MINOR', 'PASS'])
})

// In the app the loop controls sit in a dialog, and closing it reloads the choices by itself.
// Fields is rendered directly so that only the changed definition can cause the reload.
test('a changed loop alone reloads the condition choices', async () => {
  const fields = (definition: Workflow['definition']) => <Fields definition={definition} index={2} step={build}
    patch={() => {}} file={false} switchSource={() => {}} active />
  const { rerender } = render(fields(saved.definition))
  await waitFor(() => expect(api.ConditionReferences).toHaveBeenCalledTimes(1))
  const loop = { ID: 'rounds', First: 'plan', Last: 'plan', Until: { Output: 'verdict', Equals: 'PASS' }, MaxRounds: 2 }
  rerender(fields({ ...saved.definition, Loops: [loop] }))
  await waitFor(() => expect(api.ConditionReferences).toHaveBeenCalledTimes(2))
  expect(api.ConditionReferences.mock.lastCall?.[0].Loops).toEqual([loop])
})

test('closing the workflow settings or changing a required output reloads the condition choices', async () => {
  await editor()
  await waitFor(() => expect(api.ConditionReferences).toHaveBeenCalledTimes(1))
  click('Workflow settings')
  click('+ Add loop')
  click('Done')
  await waitFor(() => expect(api.ConditionReferences).toHaveBeenCalledTimes(2))
  expect(api.ConditionReferences.mock.lastCall?.[0].Loops).toHaveLength(1)
  click('Outputs (1)')
  fireEvent.click(screen.getByLabelText('Required'))
  await waitFor(() => expect(api.ConditionReferences).toHaveBeenCalledTimes(3))
})

test('keeps edited output values in the draft during navigation', async () => {
  await editor()
  click('Outputs (1)')
  fill('Source', OutputSource.FinalLine)
  expect(screen.getByText('The last line of the output must be exactly one of the allowed values.')).toBeTruthy()
  click('+ Add allowed value')
  expect(document.activeElement).toBe(screen.getByLabelText('Allowed value 1'))
  click('+ Add allowed value')
  fireEvent.click(screen.getByRole('button', { name: 'Remove Allowed value 2' }))
  expect(document.activeElement).toBe(screen.getByText('+ Add allowed value'))
  fill('Allowed value 1', '  draft  ')
  fill('Selected step', '1')
  fill('Selected step', '0')
  click('Outputs (1)')
  expect((screen.getByLabelText('Allowed value 1') as HTMLTextAreaElement).value).toBe('  draft  ')
})

test.each([{ Equals: 'PASS' }, { NotEquals: 'CHANGES' }])('form edits preserve loops and final-line values with %o', async rule => {
  const loops = [{ ID: 'rounds', First: 'review', Last: 'review', Until: { Output: 'verdict', ...rule }, MaxRounds: 2 }]
  const verdict = { Source: OutputSource.FinalLine, Filename: 'verdict.txt', Path: '', Required: true, Values: ['PASS', 'CHANGES'] }
  api.GetWorkflow.mockResolvedValue({ ...saved, definition: { ...saved.definition, Loops: loops,
    Steps: [plan, gate, build, { ...build, ID: 'review', Outputs: { verdict }, Timeout: 60e9 }] } })
  await editor()
  fill('Selected step', '3')
  click('Outputs (1)')
  fill('Artifact filename', 'renamed.txt')
  click('Save')
  await waitFor(() => expect(api.SaveWorkflow).toHaveBeenCalled())
  expect(api.SaveWorkflow.mock.lastCall?.[0].definition.Loops).toEqual(loops)
  expect(api.SaveWorkflow.mock.lastCall?.[0].definition.Steps[3].Outputs.verdict).toEqual({ ...verdict, Filename: 'renamed.txt' })
})

test.each([
  ['plan', true], ['middle', true], ['build', true], ['after', false],
])('form guidance on an approval that targets %s', (target, refused) => {
  const Steps = [{ ...gate, Target: target, Evidence: [] }, plan, { ...build, ID: 'middle' }, build, { ...build, ID: 'after' }]
  const Loops = [{ ID: 'rounds', First: 'plan', Last: 'build', Until: { Output: 'verdict', Equals: 'PASS' }, MaxRounds: 2 }]
  for (const Disabled of [false, true]) {
    const issues = stepIssues({ ...saved.definition, Loops, Steps: [{ ...Steps[0], Disabled }, ...Steps.slice(1)] })[0]
    expect(issues.includes('Choose an approval target outside the loop.')).toBe(refused)
  }
})

test('form guidance accepts previous output within its loop', () => {
  const definition = { ...saved.definition, Loops: [{ ID: 'rounds', First: 'plan', Last: 'build', Until: { Output: 'verdict', Equals: 'PASS' }, MaxRounds: 2 }],
    Steps: [{ ...plan, Prompt: '{{ previous.plan.outputs.spec.content }}' }, build] }
  expect(stepIssues(definition)[0]).toEqual([])
  expect(stepIssues({ ...definition, Loops: [] })[0]).toContain('Use a required previous output from the same loop.')
})

test('form guidance rejects disabled previous producers and keeps self and required checks', () => {
  const middle = { ...build, ID: 'middle', Disabled: true, Outputs: { o: { Source: OutputSource.Stdout, Filename: 'o', Path: '', Required: true } } }
  const first = { ...plan, Prompt: '{{ previous.middle.outputs.o.content }}' }
  const definition = { ...saved.definition, Loops: [{ ID: 'rounds', First: 'plan', Last: 'middle', Until: { Output: 'o', Equals: 'PASS' }, MaxRounds: 2 }], Steps: [first, middle] }
  expect(stepIssues(definition)[0]).toContain('Enable “middle” to supply “o”.')
  const enabled = { ...definition, Steps: [first, { ...middle, Disabled: false }] }
  expect(stepIssues(enabled)[0]).toEqual([])
  const self = { ...first, Prompt: '{{ previous.plan.outputs.spec.content }}' }
  expect(stepIssues({ ...enabled, Steps: [self, enabled.Steps[1]] })[0]).toEqual([])
  const optional = { ...self, Outputs: { spec: { ...self.Outputs.spec, Required: false } } }
  expect(stepIssues({ ...enabled, Steps: [optional, enabled.Steps[1]] })[0]).toContain('Use a required previous output from the same loop.')
})

test('condition drafts survive navigation and reorder for every step kind', async () => {
  api.ConditionReferences.mockImplementation(async (_definition, index) => index === 0 ? ['inputs.ticket'] : ['inputs.ticket', 'steps.plan.outputs.spec.content'])
  await editor()
  click('+ Add condition')
  const conditions = () => within(screen.getByLabelText('Run only when'))
  await waitFor(() => conditions().getByText('inputs.ticket', { selector: 'option' }))
  expect(within(conditions().getByLabelText('Reference')).getByRole('option', { name: 'inputs.ticket' })).toBeTruthy()
  fill('Reference', 'inputs.ticket')
  fill('Test', 'equals')
  fill('Value', '  {{literal}}\n雪  ')
  fill('Selected step', '1')
  click('+ Add condition')
  expect(screen.getByText(/approval is skipped/)).toBeTruthy()
  fill('Selected step', '2')
  click('+ Add condition')
  fill('Selected step', '0')
  expect((screen.getByLabelText('Value') as HTMLTextAreaElement).value).toBe('  {{literal}}\n雪  ')
  fill('Value', '')
  move('ArrowDown')
  expect(stepRows()[1].textContent).toContain('plan')
  expect((screen.getByLabelText('Value') as HTMLTextAreaElement).value).toBe('')
  move('ArrowUp')
  fireEvent.click(screen.getByText('Validate'))
  await waitFor(() => expect(api.ValidateWorkflow).toHaveBeenCalled())
  expect(api.ValidateWorkflow.mock.lastCall?.[0].Steps[0].When).toEqual([{ Ref: 'inputs.ticket', Test: 'equals', Value: '' }])
  click('Save')
  await waitFor(() => expect(api.SaveWorkflow).toHaveBeenCalled())
  expect(api.SaveWorkflow.mock.lastCall?.[0].definition.Steps[0].When).toEqual([{ Ref: 'inputs.ticket', Test: 'equals', Value: '' }])
})

test('conditions retain stale references and ignore outdated choices', async () => {
  let resolveOld!: (refs: string[]) => void
  api.ConditionReferences.mockImplementation((_definition, index) => index === 0
    ? new Promise<string[]>(resolve => { resolveOld = resolve }) : Promise.resolve(['inputs.current']))
  api.GetWorkflow.mockResolvedValue({ ...saved, definition: { ...saved.definition, Steps: [
    { ...plan, When: [{ Ref: 'inputs.old', Test: 'present', Value: null }] }, gate, build,
  ] } })
  await editor()
  await waitFor(() => expect(resolveOld).toBeTypeOf('function'))
  fill('Selected step', '1')
  click('+ Add condition')
  await screen.findByRole('option', { name: 'inputs.current' })
  await act(async () => resolveOld(['inputs.stale']))
  expect(screen.queryByRole('option', { name: 'inputs.stale' })).toBeNull()
  fill('Selected step', '0')
  await waitFor(() => expect(api.ConditionReferences.mock.lastCall?.[1]).toBe(0))
  await act(async () => resolveOld([]))
  await screen.findByText('Reference is no longer available. Choose another reference.')
  expect((screen.getByLabelText('Reference') as HTMLSelectElement).value).toBe('inputs.old')
})

test('shows consumer warnings in form and YAML and discards stale responses', async () => {
  let resolveOld!: (warnings: { kind: string; consumer: string; producer: string; output: string; message: string }[]) => void
  const warning = { kind: 'conditionally_empty', consumer: 'build', producer: 'plan', output: 'spec', message: 'Output may be empty.' }
  api.WorkflowWarnings.mockImplementationOnce(() => new Promise(resolve => { resolveOld = resolve })).mockResolvedValue([warning])
  api.WorkflowYAMLWarnings.mockResolvedValue([warning])
  api.ExportWorkflow.mockResolvedValue('version: 1')
  await editor()
  await waitFor(() => expect(resolveOld).toBeTypeOf('function'))
  fill('Prompt', 'Changed')
  fill('Selected step', '2')
  await screen.findByText(/Step build · plan.spec: Output may be empty/)
  await act(async () => resolveOld([{ ...warning, message: 'Old warning' }]))
  expect(screen.queryByText(/Old warning/)).toBeNull()
  click('Save')
  await screen.findByText('Saved locally')
  api.GetWorkflow.mockResolvedValue(await api.SaveWorkflow.mock.results[0].value)
  click('YAML')
  const yaml = await screen.findByLabelText('Workflow YAML')
  await within(yaml.closest('section')!).findByText(/Step build · plan.spec: Output may be empty/)
  expect(api.WorkflowYAMLWarnings).toHaveBeenCalledWith('version: 1')
})

test('ignores warnings from an older YAML draft', async () => {
  let resolveOld!: (warnings: { kind: string; consumer: string; producer: string; output: string; message: string }[]) => void
  api.ExportWorkflow.mockResolvedValue('first')
  api.WorkflowYAMLWarnings.mockImplementation(source => source === 'first'
    ? new Promise(resolve => { resolveOld = resolve }) : Promise.resolve([]))
  await editor()
  click('YAML')
  await screen.findByLabelText('Workflow YAML')
  await waitFor(() => expect(resolveOld).toBeTypeOf('function'))
  fill('Workflow YAML', 'second')
  await waitFor(() => expect(api.WorkflowYAMLWarnings).toHaveBeenCalledWith('second'))
  await act(async () => resolveOld([{ kind: 'conditionally_empty', consumer: 'build', producer: 'plan', output: 'spec', message: 'Old YAML warning' }]))
  expect(screen.queryByText(/Old YAML warning/)).toBeNull()
})

test('coalesces automatic calls and avoids reference reloads for literal edits', async () => {
  api.ConditionReferences.mockResolvedValue(['inputs.ticket'])
  await editor()
  await waitFor(() => expect(api.ConditionReferences).toHaveBeenCalled())
  await waitFor(() => expect(api.WorkflowWarnings).toHaveBeenCalled())
  api.ConditionReferences.mockClear()
  api.WorkflowWarnings.mockClear()
  vi.useFakeTimers()
  try {
    fill('Prompt', 'one')
    fill('Prompt', 'two')
    fill('Prompt', 'three')
    expect(api.WorkflowWarnings).not.toHaveBeenCalled()
    await act(async () => { await vi.advanceTimersByTimeAsync(250) })
    expect(api.WorkflowWarnings).toHaveBeenCalledTimes(1)
    expect(api.ConditionReferences).not.toHaveBeenCalled()
    rename('one')
    rename('two')
    rename('three')
    await act(async () => { await vi.advanceTimersByTimeAsync(250) })
    expect(api.ConditionReferences).toHaveBeenCalledTimes(1)
    expect(api.WorkflowWarnings).toHaveBeenCalledTimes(2)
  } finally { vi.useRealTimers() }
})

test('explicit validation shows warnings for another step while automatic advice is pending', async () => {
  let finishOld!: (warnings: { kind: string; consumer: string; producer: string; output: string; message: string }[]) => void
  const warning = { kind: 'conditionally_empty', consumer: 'build', producer: 'plan', output: 'spec', message: 'Output may be empty.' }
  api.WorkflowWarnings.mockImplementationOnce(() => new Promise(resolve => { finishOld = resolve })).mockResolvedValue([warning])
  await editor()
  await waitFor(() => expect(finishOld).toBeTypeOf('function'))
  click('Validate')
  await waitFor(() => expect(api.ValidateWorkflow).toHaveBeenCalledTimes(1))
  const summary = await screen.findByRole('status')
  expect(summary.textContent).toContain('Step build · plan.spec: Output may be empty.')
  await act(async () => finishOld([{ ...warning, message: 'Outdated' }]))
  expect(screen.queryByText(/Outdated/)).toBeNull()
  fill('Prompt', 'New draft')
  expect(screen.queryByRole('status')).toBeNull()
})

test('coalesces automatic YAML warnings while keeping the latest draft', async () => {
  api.ExportWorkflow.mockResolvedValue('version: 1')
  await editor()
  click('YAML')
  await screen.findByLabelText('Workflow YAML')
  await waitFor(() => expect(api.WorkflowYAMLWarnings).toHaveBeenCalled())
  api.WorkflowYAMLWarnings.mockClear()
  vi.useFakeTimers()
  try {
    fill('Workflow YAML', 'one')
    fill('Workflow YAML', 'two')
    fill('Workflow YAML', 'three')
    expect(api.WorkflowYAMLWarnings).not.toHaveBeenCalled()
    await act(async () => { await vi.advanceTimersByTimeAsync(250) })
    expect(api.WorkflowYAMLWarnings).toHaveBeenCalledTimes(1)
    expect(api.WorkflowYAMLWarnings).toHaveBeenCalledWith('three')
  } finally { vi.useRealTimers() }
})

test('Insert variable uses the current draft, replaces the selection and returns the caret', async () => {
  const refs = ['{{ inputs.task }}', '{{ project.context.rules }}']
  api.PromptReferences.mockResolvedValue(refs)
  await editor()
  fill('Prompt', 'Before old after')
  const prompt = screen.getByLabelText('Prompt') as HTMLTextAreaElement
  prompt.setSelectionRange(7, 10)
  click('Insert variable')
  const menu = await screen.findByRole('menu', { name: 'Prompt variables' })
  const items = within(menu).getAllByRole('menuitem')
  expect(document.activeElement).toBe(items[0])
  fireEvent.keyDown(items[0], { key: 'ArrowDown' })
  expect(document.activeElement).toBe(items[1])
  fireEvent.keyDown(items[1], { key: 'Escape' })
  expect(document.activeElement).toBe(screen.getByRole('button', { name: 'Insert variable' }))
  expect(prompt.value).toBe('Before old after')
  click('Insert variable')
  fireEvent.click(await screen.findByRole('menuitem', { name: refs[1] }))
  expect(api.PromptReferences).toHaveBeenCalledWith(expect.objectContaining({ Name: 'Release' }), 0, 'existing')
  expect(prompt.value).toBe('Before ' + refs[1] + ' after')
  expect(document.activeElement).toBe(prompt)
  expect(prompt.selectionStart).toBe(7 + refs[1].length)
  click('Insert variable')
  fireEvent.click(await screen.findByRole('menuitem', { name: refs[0] }))
  expect(prompt.value).toBe('Before ' + refs[1] + refs[0] + ' after')
})

test('Copy variable preserves the prompt file path and confirms only successful copies', async () => {
  const ref = '{{ steps.plan.outputs.spec.content }}'
  const review = { ...newStep(StepType.Agent), ID: 'review', PromptFile: 'review.md' }
  api.GetWorkflow.mockResolvedValue({ ...saved, definition: { ...saved.definition, Steps: [plan, review] } })
  api.PromptReferences.mockResolvedValue([ref])
  const writeText = vi.fn().mockResolvedValueOnce(undefined).mockRejectedValueOnce(new Error('denied'))
  const original = Object.getOwnPropertyDescriptor(navigator, 'clipboard')
  Object.defineProperty(navigator, 'clipboard', { configurable: true, value: { writeText } })
  try {
    await editor()
    fill('Selected step', '1')
    click('Copy variable')
    fireEvent.click(await screen.findByRole('menuitem', { name: ref }))
    expect(api.PromptReferences).toHaveBeenCalledWith(expect.objectContaining({ Steps: [plan, review] }), 1, 'existing')
    await screen.findByText('Copied ' + ref + ' to the clipboard.')
    expect(writeText).toHaveBeenCalledWith(ref)
    click('Copy variable')
    fireEvent.click(await screen.findByRole('menuitem', { name: ref }))
    await screen.findByText(/Clipboard unavailable/)
    screen.getByDisplayValue('review.md')
  } finally {
    if (original) Object.defineProperty(navigator, 'clipboard', original)
    else Reflect.deleteProperty(navigator, 'clipboard')
  }
})

test('opening the menu refreshes references and never offers stale items', async () => {
  api.PromptReferences.mockResolvedValueOnce([]).mockRejectedValueOnce(new Error('private'))
  await editor()
  click('Insert variable')
  await screen.findByText('No variables available for this step.')
  click('Insert variable')
  click('Insert variable')
  await screen.findByText(/Could not load variables/)
  expect(screen.queryByRole('menuitem')).toBeNull()
})

test('inline and file drafts survive source changes, step navigation and renaming without mixing serialized sources', async () => {
  await editor()
  fill('Prompt', 'New unsaved work')
  fill('Prompt source', 'file')
  fill('Prompt source', 'inline')
  screen.getByDisplayValue('New unsaved work')
  fill('Prompt source', 'file')
  fill('Selected step', '1')
  fill('Selected step', '0')
  fill('Project-relative path', 'draft.md')
  fill('Prompt source', 'inline')
  screen.getByDisplayValue('New unsaved work')
  rename('renamed')
  fill('Prompt source', 'file')
  screen.getByDisplayValue('draft.md')
  rename('plan')
  click('Save')
  await screen.findByText('Saved locally')
  fill('Prompt source', 'inline')
  screen.getByDisplayValue('New unsaved work')
  click('Save')
  await screen.findByText('Saved locally')
  for (const [i, expected] of [
    { Prompt: '', PromptFile: 'draft.md' },
    { Prompt: 'New unsaved work', PromptFile: '' },
  ].entries()) {
    expect(api.ValidateWorkflow.mock.calls[i][0].Steps[0]).toMatchObject(expected)
    expect(api.SaveWorkflow.mock.calls[i][0].definition.Steps[0]).toMatchObject(expected)
  }
})

test.each([0, 1])('dragging the unselected agent onto selected index %i follows its prompt source', async selected => {
  const file = { ...newStep(StepType.Agent), ID: 'from_file', PromptFile: 'prompt.md' }
  api.GetWorkflow.mockResolvedValue({ ...saved, definition: { ...saved.definition, Steps: [plan, file] } })
  await editor()
  fill('Prompt source', 'file')
  fill('Project-relative path', 'inactive.md')
  fill('Prompt source', 'inline')
  rename('renamed')
  fill('Selected step', '1')
  fill('Prompt source', 'inline')
  fill('Prompt', 'Inactive text')
  fill('Prompt source', 'file')
  fill('Selected step', String(selected))
  arrange()
  const rows = stepRows()
  const dataTransfer = { setData: vi.fn(), effectAllowed: '' }
  fireEvent.dragStart(rows[1 - selected], { dataTransfer })
  fireEvent.dragOver(rows[selected], { dataTransfer })
  fireEvent.drop(rows[selected], { dataTransfer })
  expect((screen.getByLabelText('Step ID') as HTMLInputElement).value).toBe(selected ? 'renamed' : 'from_file')
  expect((screen.getByLabelText('Prompt source') as HTMLSelectElement).value).toBe(selected ? 'inline' : 'file')
  screen.getByDisplayValue(selected ? plan.Prompt : 'prompt.md')
  fill('Prompt source', selected ? 'file' : 'inline')
  screen.getByDisplayValue(selected ? 'inactive.md' : 'Inactive text')
  fill('Prompt source', selected ? 'inline' : 'file')
  click('Save')
  await screen.findByText('Saved locally')
  const expected = [file, { ...plan, ID: 'renamed' }]
  expect(api.ValidateWorkflow.mock.calls[0][0].Steps).toEqual(expected)
  expect(api.SaveWorkflow.mock.calls[0][0].definition.Steps).toEqual(expected)
})

test('create and edit a version with declared inputs, outputs and separate command arguments', async () => {
  await library()
  click('+ New workflow')
  click('Workflow settings')
  fill('Workflow name', 'Deliver')
  const removed = (what: string, add: string) => {
    click(add)
    screen.getByRole('button', { name: what }).focus()
    click(what)
    expect(document.activeElement).toBe(screen.getByRole('button', { name: add }))
  }
  removed('Remove input', '+ Add input')
  click('+ Add input')
  fill('Input name', 'task')
  click('Done')
  rename('plan')
  fill('Prompt', 'Write {{ inputs.task }}')
  click('Outputs (0)')
  click('+ Add output')
  fill('Output name', 'plan')
  fill('Artifact filename', 'plan.md')
  await add('Command')
  fill('Executable', 'go')
  click('+ Add argument')
  fill('Argument 1', 'two words')
  click('+ Add argument')
  click('Save')
  await screen.findByText('Saved locally')
  expect(api.SaveWorkflow).toHaveBeenCalledWith({
    id: '', versionId: '', definition: {
      Version: 1, Name: 'Deliver', Inputs: { task: { Type: 'string', Required: true } },
      Steps: [{ ...plan, Prompt: 'Write {{ inputs.task }}', Outputs: { plan: plan.Outputs.spec } },
        { ...newStep(StepType.Command), Executable: 'go', Args: ['two words', ''] }],
    },
  })
  fill('Executable', 'git')
  screen.getByText('Unsaved')
  click('Validate')
  await screen.findByText('Valid · Unsaved')
  expect(api.SaveWorkflow).toHaveBeenCalledTimes(1)
  click('Save')
  await waitFor(() => expect(api.SaveWorkflow).toHaveBeenCalledTimes(2))
  expect(api.SaveWorkflow.mock.lastCall?.[0]).toMatchObject({ id: 'saved', versionId: 'v2' })
  expect(api.ValidateWorkflow).toHaveBeenCalledTimes(3)
  await screen.findByText('Saved locally')
  removed('Remove code', '+ Add accepted exit code')
})

test('drag and keyboard reorder report the affected dependency and block saving until fixed', async () => {
  await editor()
  arrange()
  const rows = stepRows()
  const dataTransfer = { setData: vi.fn(), effectAllowed: '' }
  fireEvent.dragStart(rows[0], { dataTransfer })
  fireEvent.dragOver(rows[1], { dataTransfer })
  fireEvent.drop(rows[1], { dataTransfer })
  expect(screen.getByRole('alert').textContent).toContain('Move “plan” before “approve”')
  expect(stepRows()[0].textContent).toContain('supply “spec”')
  click('Save')
  expect(api.SaveWorkflow).not.toHaveBeenCalled()
  move('ArrowUp')
  screen.getByText('plan moved to 1 of 3')
  expect(screen.queryByRole('alert')).toBeNull()
  expect(document.activeElement).toBe(rows[0])
  fireEvent.keyDown(rows[0], { key: 'ArrowDown' })
  move('ArrowDown')
  expect(screen.getByRole('alert').textContent).toContain('before its target “build”')
  move('ArrowUp')
  fill('Reason', 'Check the plan')
  click('Save')
  await screen.findByText('Saved locally')
  expect(api.SaveWorkflow).toHaveBeenCalledWith({ ...saved, definition: {
    ...saved.definition, Steps: [plan, { ...gate, Reason: 'Check the plan' }, build],
  } })
})

test('step changes expose invalid references immediately and preserve unsaved text on failure', async () => {
  await editor()
  click('Disable')
  expect(screen.getByRole('alert').textContent).toContain('Enable “plan”')
  click('Enable')
  click('Duplicate')
  expect((screen.getByLabelText('Step ID') as HTMLInputElement).value).toBe('plan_copy')
  click('Delete')
  fill('Selected step', '1')
  fill('Evidence 1', 'steps.gone.outputs.spec')
  expect(screen.getByRole('alert').textContent).toContain('Restore “gone”')
  fill('Evidence 1', 'steps.plan.outputs.spec')
  fill('Selected step', '0')
  fill('Prompt source', 'file')
  fill('Project-relative path', 'prompts/plan.md')
  api.SaveWorkflow.mockRejectedValue(new Error('private details'))
  click('Save')
  await screen.findByRole('alert')
  expect(screen.queryByText(/private details/)).toBeNull()
  expect(api.SaveWorkflow.mock.calls[0][0].definition.Steps[0]).toMatchObject({ Prompt: '', PromptFile: 'prompts/plan.md' })
  click('Workflows')
  click('Keep editing')
  screen.getByDisplayValue('prompts/plan.md')
  click('Workflows')
  click('Discard changes')
  await screen.findByText('Release')
})

const source = 'version: 1\nname: Release\nsteps: [{id: check, type: command, executable: check}]\n'

test('switching views protects unsaved edits and preserves the inactive prompt', async () => {
  api.ExportWorkflow.mockResolvedValue(source)
  await editor()
  fill('Prompt', 'Keep this draft')
  click('YAML')
  screen.getByText('Save form changes before opening YAML.')
  expect(api.ExportWorkflow).not.toHaveBeenCalled()
  screen.getByDisplayValue('Keep this draft')
  fill('Prompt source', 'file')
  fill('Project-relative path', 'plan.md')
  click('Save')
  await screen.findByText('Saved locally')
  api.GetWorkflow.mockResolvedValue(await api.SaveWorkflow.mock.results[0].value)
  click('YAML')
  await screen.findByLabelText('Workflow YAML')
  fill('Workflow YAML', 'bad: [')
  click('Form')
  click('Keep editing')
  screen.getByDisplayValue('bad: [')
  click('Workflows')
  click('Keep editing')
  screen.getByDisplayValue('bad: [')
  click('Form')
  click('Discard changes')
  expect((screen.getByLabelText('Project-relative path') as HTMLInputElement).value).toBe('plan.md')
  fill('Prompt source', 'inline')
  screen.getByDisplayValue('Keep this draft')
})

test('a YAML save preserves inactive prompts by step ID after reordering', async () => {
  api.ExportWorkflow.mockResolvedValue(source)
  await editor()
  fill('Prompt source', 'file')
  fill('Project-relative path', 'inactive.md')
  fill('Prompt source', 'inline')
  click('Save')
  await screen.findByText('Saved locally')
  api.GetWorkflow.mockResolvedValue(await api.SaveWorkflow.mock.results[0].value)
  click('YAML')
  await screen.findByLabelText('Workflow YAML')
  fill('Workflow YAML', 'reordered')
  api.SaveWorkflowYAML.mockResolvedValue({ ...saved, versionId: 'v3',
    definition: { ...saved.definition, Steps: [{ ...build, Args: [] }, plan] } })
  click('Save')
  await screen.findByText('Saved locally · Review before use')
  fill('Selected step', '1')
  fill('Prompt source', 'file')
  screen.getByDisplayValue('inactive.md')
})

test('YAML uses Export, validates on demand and saves the existing version without granting review', async () => {
  api.ExportWorkflow.mockResolvedValue(source)
  const edited = source.replace('Release', 'Updated')
  api.SaveWorkflowYAML.mockResolvedValue({ ...saved, versionId: 'v2',
    definition: { ...saved.definition, Name: 'Updated', Steps: [{ ...build, ID: 'check', Args: [] }] } })
  await editor()
  fill('Selected step', '2')
  click('YAML')
  expect((await screen.findByLabelText('Workflow YAML') as HTMLTextAreaElement).value).toBe(source)
  screen.getByText(/Comments and key order are not preserved/)
  expect(api.ExportWorkflow).toHaveBeenCalledWith(saved.id)
  fill('Workflow YAML', edited)
  expect((screen.getByText('Run…') as HTMLButtonElement).disabled).toBe(true)
  click('Validate')
  await screen.findByText('Valid · Unsaved')
  expect(api.ValidateWorkflowYAML).toHaveBeenCalledWith(edited)
  expect(api.SaveWorkflowYAML).not.toHaveBeenCalled()
  click('Save')
  await screen.findByText('Saved locally · Review before use')
  expect(api.SaveWorkflowYAML).toHaveBeenCalledWith(saved.id, saved.versionId, edited)
  expect(api.ImportWorkflow).not.toHaveBeenCalled()
  expect(api.DuplicateWorkflow).not.toHaveBeenCalled()
  expect((screen.getByLabelText('Step ID') as HTMLInputElement).value).toBe('check')
  expect(screen.queryByLabelText('Workflow YAML')).toBeNull()
})

test('invalid and stale YAML stays editable with only safe advice', async () => {
  api.ExportWorkflow.mockResolvedValue(source)
  await editor()
  click('YAML')
  await screen.findByLabelText('Workflow YAML')
  fill('Workflow YAML', 'bad: [')
  const message = 'YAML line 1: Check YAML syntax and indentation.'
  api.ValidateWorkflowYAML.mockRejectedValueOnce(new Error(message))
  click('Validate')
  await screen.findByText(message)
  expect(api.SaveWorkflowYAML).not.toHaveBeenCalled()
  api.SaveWorkflowYAML.mockRejectedValueOnce(new Error(message))
  click('Save')
  await screen.findByText(message)
  screen.getByDisplayValue('bad: [')
  fill('Workflow YAML', 'edited')
  api.ValidateWorkflowYAML.mockRejectedValueOnce('step private: Use exit codes from 0 to 255.')
  click('Validate')
  await screen.findByText('Use exit codes from 0 to 255.')
  const stale = 'This version is out of date. Reopen the saved workflow.'
  api.SaveWorkflowYAML.mockRejectedValueOnce(new Error(stale))
  click('Save')
  await screen.findByText(stale)
  screen.getByDisplayValue('edited')
  expect(api.ImportWorkflow).not.toHaveBeenCalled()
})

test('opening YAML refuses an export from a newer saved version', async () => {
  await editor()
  api.ExportWorkflow.mockResolvedValue(source)
  api.GetWorkflow.mockResolvedValue({ ...saved, versionId: 'newer' })
  click('YAML')
  await screen.findByText('This version is out of date. Reopen the saved workflow.')
  expect(screen.queryByLabelText('Workflow YAML')).toBeNull()
})

test('export and import preserve the exact YAML and never grant trust', async () => {
  const yaml = 'version: 1\nname: Release\nsteps: [{id: check, type: command, executable: check}]\n'
  api.ExportWorkflow.mockResolvedValue(yaml)
  api.ImportWorkflow.mockResolvedValue({ ...saved, id: 'copy' })
  await library()
  click('Export')
  const output = await screen.findByLabelText('Exported YAML') as HTMLTextAreaElement
  expect(output.value).toBe(yaml)
  expect(api.ExportWorkflow).toHaveBeenCalledWith('existing')
  click('Close')
  click('Import YAML')
  fill('Workflow YAML', output.value)
  click('Import copy')
  await screen.findByText('Imported locally · Review before use')
  expect(api.ImportWorkflow).toHaveBeenCalledWith(yaml)
  expect(api.SaveWorkflow).not.toHaveBeenCalled()
})

test('Import shows the first YAML problem and keeps the source editable', async () => {
  await library()
  click('Import YAML')
  fill('Workflow YAML', 'version: 1\nunknown: value')
  const message = 'YAML line 2: Remove or correct the unknown YAML field.'
  api.ImportWorkflow.mockRejectedValueOnce({ message })
  click('Import copy')
  await screen.findByText(message)
  expect((screen.getByLabelText('Workflow YAML') as HTMLTextAreaElement).value).toContain('unknown: value')
})

test('validation and Save show the specific safe advice', async () => {
  await editor()
  fill('Prompt', 'Updated')
  for (const message of ['Give each step a unique ID.', 'step plan: Add a prompt or prompt file.', 'Enter a workflow name.']) {
    api.ValidateWorkflow.mockRejectedValueOnce(new Error(message))
    click('Save')
    await screen.findByText(message)
  }
  const message = 'This version is out of date. Reopen the saved workflow.'
  api.SaveWorkflow.mockRejectedValueOnce(message)
  click('Save')
  await screen.findByText(message)
})

test('invalid imports stay editable and rejected validation never saves or leaks service errors', async () => {
  await library()
  api.ImportWorkflow.mockRejectedValue(new Error('sensitive source'))
  click('Import YAML')
  fill('Workflow YAML', 'bad: [')
  click('Import copy')
  await screen.findByRole('alert')
  screen.getByDisplayValue('bad: [')
  expect(screen.queryByText(/sensitive source/)).toBeNull()
  click('Cancel')
  click('Release')
  await screen.findByLabelText('Prompt')
  fill('Prompt', '')
  api.ValidateWorkflow.mockRejectedValue(new Error('step plan: sensitive source'))
  click('Save')
  expect((await screen.findByRole('alert')).textContent).toContain('plan')
  expect(screen.queryByText(/sensitive source/)).toBeNull()
  expect(api.SaveWorkflow).not.toHaveBeenCalled()
})

test('duplicate names the new workflow and deletion requires explicit confirmation of the listed version', async () => {
  api.DuplicateWorkflow.mockResolvedValue({ ...saved, id: 'copy' })
  api.RemoveWorkflow.mockImplementation(async () => { api.ListWorkflows.mockResolvedValue([]) })
  await library()
  click('Duplicate')
  fill('Copy name', 'Second')
  click('Create copy')
  await screen.findByLabelText('Prompt')
  expect(api.DuplicateWorkflow).toHaveBeenCalledWith('existing', 'Second')
  click('Workflows')
  await screen.findByText('Release')
  click('Delete')
  expect(api.RemoveWorkflow).not.toHaveBeenCalled()
  click('Confirm deletion')
  await screen.findByText(/Create a workflow/)
  expect(api.RemoveWorkflow).toHaveBeenCalledWith('existing', 'v1')
})

test('references in command arguments and prompts require an earlier enabled named output', () => {
  const consumer = { ...plan, ID: 'review', Prompt: '{{ steps.plan.outputs.spec.content }}' }
  for (const step of [consumer, build]) {
    expect(stepIssues({ ...saved.definition, Steps: [step, plan] })[0][0]).toContain('Move “plan”')
    expect(stepIssues({ ...saved.definition, Steps: [{ ...plan, Outputs: null }, step] })[1][0]).toContain('Add output “spec”')
    expect(stepIssues({ ...saved.definition, Steps: [plan, step] })).toEqual([[], []])
  }
})

test('offers saved profiles of the step agent and keeps a value that matches none', async () => {
  api.GetWorkflow.mockResolvedValue({ ...saved, definition: { ...saved.definition,
    Steps: [{ ...plan, Agent: 'codex', Profile: 'missing' }] } })
  await editor()
  await screen.findByRole('option', { name: 'Deep' })
  expect(screen.queryByRole('option', { name: 'Quick' })).toBeNull()
  expect((screen.getByLabelText('Profile') as HTMLSelectElement).value).toBe('missing')
  screen.getByRole('option', { name: 'missing (not found)' })
  fill('Profile', 'Deep')
  click('Save')
  await screen.findByText('Saved locally')
  expect(api.SaveWorkflow.mock.lastCall![0].definition.Steps[0].Profile).toBe('Deep')
})

test('focus follows a library dialog and the discard question', async () => {
  api.ExportWorkflow.mockResolvedValue('version: 1\n')
  api.RemoveWorkflow.mockImplementation(async () => { api.ListWorkflows.mockResolvedValue([]) })
  await library()
  const button = (name: string) => screen.getByRole('button', { name })
  // A keyboard press: the control has focus when it is used.
  const press = (name: string) => { button(name).focus(); fireEvent.click(button(name)) }
  const focused = (target: () => Element) => waitFor(() => expect(document.activeElement).toBe(target()))
  // jsdom cannot show a modal, which would focus its first control. So that control is checked here.
  const first = () => document.querySelector('dialog input, dialog textarea, dialog button, dialog a')
  for (const [open, start, close] of [
    ['Duplicate', () => screen.getByLabelText('Copy name'), 'Cancel'],
    ['Delete', () => button('Cancel'), 'Cancel'],
    ['Import YAML', () => screen.getByLabelText('Choose YAML file'), 'Cancel'],
  ] as const) {
    press(open)
    expect(first()).toBe(start())
    press(close)
    await focused(() => button(open))
  }
  press('Export')
  // Its field comes with the YAML and takes focus then.
  await focused(() => screen.getByLabelText('Exported YAML'))
  press('Close')
  await focused(() => button('Export'))
  press('Delete')
  press('Confirm deletion')
  await focused(() => button('Refresh'))

  press('+ New workflow')
  press('Workflows')
  await focused(() => button('Keep editing'))
  press('Keep editing')
  await focused(() => button('Workflows'))
  press('Workflows')
  press('Discard changes')
  await focused(() => button('+ New workflow'))
})

test('the description is part of the row that opens the workflow', async () => {
  api.ListWorkflows.mockResolvedValue([{ ...summary, description: 'Ships one change.' }])
  await library()
  const description = screen.getByTitle('Ships one change.')
  expect(screen.getByRole('button', { name: 'Release', description: 'Ships one change.' })).toBe(description.closest('button'))
  fireEvent.click(description)
  await screen.findByLabelText('Prompt')
})

test('a failed action says why inside its dialog, which stays open over the list', async () => {
  api.DuplicateWorkflow.mockRejectedValue(new Error('private details'))
  api.RemoveWorkflow.mockRejectedValue(new Error('record unavailable, changed or in use'))
  api.ExportWorkflow.mockRejectedValueOnce(new Error('private details')).mockResolvedValue('version: 1\n')
  await library()
  const dialog = () => within(screen.getByRole('dialog'))
  click('Duplicate')
  click('Create copy')
  expect((await dialog().findByRole('alert')).textContent).toBe('Could not duplicate. Refresh the library and try again.')
  screen.getByText('Release')
  click('Cancel')
  click('Delete')
  click('Confirm deletion')
  expect((await dialog().findByRole('alert')).textContent).toBe('The saved record is unavailable. Refresh and try again.')
  click('Cancel')
  click('Export')
  await dialog().findByText('Could not load the YAML.')
  fireEvent.click(dialog().getByRole('button', { name: 'Try again' }))
  await screen.findByLabelText('Exported YAML')
  expect(screen.queryByText(/private details/)).toBeNull()
})

test('a busy dialog cannot be left, keeps its keys and closes with its screen', async () => {
  let removed!: () => void
  api.RemoveWorkflow.mockImplementation(() => new Promise<void>(resolve => { removed = resolve }))
  const shortcut = vi.fn()
  window.addEventListener('keydown', shortcut)
  try {
    const view = render(<Workflows active />)
    await screen.findByText('Release')
    click('Delete')
    fireEvent.keyDown(screen.getByRole('button', { name: 'Cancel' }), { key: '1', metaKey: true })
    expect(shortcut).not.toHaveBeenCalled()
    click('Confirm deletion')
    expect(screen.getByText('Confirm deletion').getAttribute('aria-busy')).toBe('true')
    fireEvent(screen.getByRole('dialog'), new Event('cancel', { cancelable: true }))
    screen.getByRole('dialog')
    view.rerender(<Workflows active={false} />)
    expect(document.querySelector('dialog')).toBeNull()
    await act(async () => removed())
    view.rerender(<Workflows active />)
    expect(document.querySelector('dialog')).toBeNull()
  } finally {
    window.removeEventListener('keydown', shortcut)
  }
})

test('the list shows its first load, a failure with a way to try again, and keeps rows on refresh', async () => {
  api.ListWorkflows.mockRejectedValueOnce(new Error('private details'))
  render(<Workflows active />)
  screen.getByText('Loading')
  await screen.findByText('Could not load local workflows.')
  click('Try again')
  await screen.findByText('Release')
  api.ListWorkflows.mockReturnValueOnce(new Promise(() => {}))
  click('Refresh')
  screen.getByText('Release')
  expect(screen.getByText('Refresh').getAttribute('aria-busy')).toBe('true')
})

const question = () => screen.findByText('Discard unsaved edits?')
const hash = () => window.location.hash

test('the discard question guards Back, Forward and an edited address, and Keep editing restores the address', async () => {
  await editor()
  expect(hash()).toBe('#/workflows/existing')
  fill('Prompt', 'Unsaved words')
  window.history.back()
  await question()
  expect(hash()).toBe('')
  click('Keep editing')
  expect(hash()).toBe('#/workflows/existing')
  screen.getByDisplayValue('Unsaved words')
  expect(screen.queryByText('Discard unsaved edits?')).toBeNull()

  // Forward onto the draft itself takes the question away.
  window.history.back()
  await question()
  window.history.forward()
  await waitFor(() => expect(screen.queryByText('Discard unsaved edits?')).toBeNull())
  screen.getByDisplayValue('Unsaved words')

  window.location.hash = '#/workflows/new'
  await question()
  click('Discard changes')
  await screen.findByRole('heading', { name: 'Untitled workflow' })
  expect(hash()).toBe('#/workflows/new')
  expect(screen.queryByDisplayValue('Unsaved words')).toBeNull()
})

test('Forward out of an unsaved draft asks first', async () => {
  await editor()
  click('Workflows')
  await screen.findByText('Release')
  window.history.back()
  await screen.findByLabelText('Prompt')
  fill('Prompt', 'Unsaved words')
  window.history.forward()
  await question()
  click('Discard changes')
  await screen.findByText('Release')
  expect(hash()).toBe('#/workflows')
})

test('the first save gives a new workflow its own address without another history entry', async () => {
  await library()
  click('+ New workflow')
  expect(hash()).toBe('#/workflows/new')
  const entries = window.history.length
  click('Save')
  await screen.findByText('Saved locally')
  expect(hash()).toBe('#/workflows/saved')
  expect(window.history.length).toBe(entries)
  expect(api.GetWorkflow).not.toHaveBeenCalled()
})

test('an address opens a usable editor without waiting for the list', async () => {
  api.ListWorkflows.mockReturnValueOnce(new Promise(() => {}))
  window.history.replaceState(null, '', '/#/workflows/existing')
  render(<Workflows active />)
  const prompt = await screen.findByLabelText('Prompt')
  expect(prompt.closest('[inert]')).toBeNull()
  click('Workflows')
  await screen.findByText('Release')
})

test('a missing workflow says so and leads back to the list', async () => {
  api.GetWorkflow.mockRejectedValue(new Error('private details'))
  window.history.replaceState(null, '', '/#/workflows/gone')
  render(<Workflows active />)
  await screen.findByText('Could not load the workflow.')
  expect(screen.queryByText(/private details/)).toBeNull()
  screen.getByRole('button', { name: 'Try again' })
  click('Back to workflows')
  await screen.findByText('Release')
  expect(hash()).toBe('#/workflows')
})

const stepID = () => screen.getByLabelText('Step ID') as HTMLInputElement
const disabled = (text: string) => (screen.getByText(text) as HTMLButtonElement).disabled
const focused = (target: () => Element) => waitFor(() => expect(document.activeElement).toBe(target()))

test('a typed step ID is an unsaved edit at once, and the first click on Save stores it', async () => {
  await editor()
  expect(disabled('Save')).toBe(true)
  stepID().focus()
  fireEvent.change(stepID(), { target: { value: 'design' } })
  // Enabled while still typing: the click that leaves the field must not be lost.
  expect(disabled('Save')).toBe(false)
  expect(disabled('Run…')).toBe(true)
  screen.getByText('Unsaved')
  expect(stepRows()[0].textContent).toContain('plan')
  const save = screen.getByText('Save')
  // As a press does: focus leaves the field first, then the click arrives.
  act(() => save.focus())
  fireEvent.click(save)
  await screen.findByText('Saved locally')
  const steps = api.SaveWorkflow.mock.lastCall![0].definition.Steps
  expect(steps[0].ID).toBe('design')
  expect(steps[1].Evidence).toEqual(['steps.design.outputs.spec'])
  expect(steps[2].Args[0]).toBe('{{ steps.design.outputs.spec.path }}')
  // No step read a prompt file at the rename, so a file added later calls for nothing.
  fill('Prompt source', 'file')
  fill('Project-relative path', 'later.md')
  expect(screen.queryByText(/References in prompt files/)).toBeNull()
})

test('a refused step ID stays in its field with the reason, and Escape takes it back', async () => {
  const shortcut = vi.fn()
  await editor()
  for (const [text, reason] of [
    ['', 'Enter a step ID.'],
    ['a b', 'Use letters, numbers, underscores or internal hyphens.'],
    ['build', 'Another step already uses this ID.'],
  ]) {
    rename(text)
    fireEvent.blur(stepID())
    expect(screen.getByRole('alert').textContent).toBe(reason)
    expect(stepID().value).toBe(text)
    expect(stepRows()[0].textContent).toContain('plan')
    expect([disabled('Save'), disabled('Validate'), disabled('Run…')]).toEqual([true, true, true])
  }
  window.addEventListener('keydown', shortcut)
  try {
    fireEvent.keyDown(stepID(), { key: 'Escape' })
    expect(shortcut).not.toHaveBeenCalled()
  } finally {
    window.removeEventListener('keydown', shortcut)
  }
  expect(stepID().value).toBe('plan')
  expect(screen.queryByRole('alert')).toBeNull()
  screen.getByText('Saved locally')
  expect(disabled('Save')).toBe(true)
})

test('leaving with a typed step ID asks first, and leaving the screen puts it in the draft', async () => {
  const view = render(<Workflows active />)
  fireEvent.click(await screen.findByText('Release'))
  await screen.findByLabelText('Prompt')
  stepID().focus()
  fireEvent.change(stepID(), { target: { value: 'design' } })
  view.rerender(<Workflows active={false} />)
  view.rerender(<Workflows active />)
  expect(stepRows()[0].textContent).toContain('design')
  fill('Step ID', 'draft')
  click('Workflows')
  await question()
})

test('a row menu acts on its own row, and focus follows what it did', async () => {
  await editor()
  await rowAction('build', 'Disable')
  expect(stepRows()[2].textContent).toContain('Disabled')
  expect(stepID().value).toBe('plan')
  await rowAction('build', 'Enable')
  await rowAction('approve', 'Duplicate')
  expect(stepRows().map(row => row.querySelector('strong')!.textContent)).toEqual(['plan', 'approve', 'approve_copy', 'build'])
  await focused(() => stepRows()[2])
  await rowAction('approve_copy', 'Delete')
  await focused(() => stepRows()[1])
  // A row that is not selected goes, and the selection stays on its step.
  fill('Selected step', '0')
  await rowAction('build', 'Delete')
  await focused(() => stepRows()[1])
  expect(stepID().value).toBe('plan')
  await rowAction('approve', 'Delete')
  await rowAction('plan', 'Delete')
  await focused(() => screen.getByLabelText('Add step'))
  screen.getByText('Add a step to start editing.')

  await add('Approval')
  await focused(stepID)
  expect([stepID().value, stepID().selectionStart, stepID().selectionEnd]).toEqual(['approval', 0, 8])
  await add('Command')
  await focused(stepID)
  expect(stepRows().map(row => row.querySelector('strong')!.textContent)).toEqual(['approval', 'command'])
  // The same from the step's own header.
  click('Delete')
  expect(document.activeElement).toBe(stepRows()[0])
})

test('rows are dragged only in edit mode, and Alt-arrows move them without it', async () => {
  await editor()
  const handles = () => stepRows().map(row => [row.getAttribute('draggable'), row.textContent!.includes('⠿')])
  // Each row's menu button follows it, and Tab reaches the one of the current row.
  const menus = () => stepRows().map(row => (row.nextElementSibling as HTMLElement).tabIndex)
  expect(handles()).toEqual(Array(3).fill(['false', false]))
  expect(menus()).toEqual([0, -1, -1])
  move('ArrowDown')
  screen.getByText('plan moved to 2 of 3')
  expect(menus()).toEqual([-1, 0, -1])
  expect(screen.getByLabelText('Edit steps').getAttribute('aria-pressed')).toBe('false')
  arrange()
  expect(screen.getByLabelText('Edit steps').getAttribute('aria-pressed')).toBe('true')
  expect(handles()).toEqual(Array(3).fill(['true', true]))
})

test('the settings dialog keeps its edits, its keys and the focus that opened it', async () => {
  const shortcut = vi.fn()
  await editor()
  const trigger = screen.getByText('Workflow settings').closest('button')!
  trigger.focus()
  fireEvent.click(trigger)
  const dialog = screen.getByRole('dialog', { name: 'Workflow settings' })
  window.addEventListener('keydown', shortcut)
  try {
    fireEvent.keyDown(screen.getByLabelText('Workflow name'), { key: '3', metaKey: true })
    expect(shortcut).not.toHaveBeenCalled()
  } finally {
    window.removeEventListener('keydown', shortcut)
  }
  fill('Workflow name', 'Deliver')
  fill('Description', 'Ships one change.')
  expect(screen.queryByText(/of 500 characters/)).toBeNull()
  click('+ Add input')
  click('+ Add input')
  const second = () => screen.getAllByLabelText('Input name')[1] as HTMLInputElement
  fireEvent.change(second(), { target: { value: 'input' } })
  expect([second().value, screen.getByRole('alert').textContent]).toEqual(['input', 'This name is already used.'])
  fireEvent.blur(second())
  expect([second().value, screen.queryByRole('alert')]).toEqual(['input_2', null])
  // Escape reaches a modal dialog as `cancel`.
  fireEvent(dialog, new Event('cancel', { cancelable: true }))
  expect(screen.queryByRole('dialog')).toBeNull()
  expect(document.activeElement).toBe(trigger)
  screen.getByRole('heading', { name: 'Deliver' })
  screen.getByTitle('Ships one change.')
  screen.getByText('Unsaved')
  expect(api.SaveWorkflow).not.toHaveBeenCalled()
  click('Workflow settings')
  fill('Description', 'x'.repeat(450))
  screen.getByText('450 of 500 characters')
  click('Done')
  expect(screen.queryByRole('dialog')).toBeNull()
  click('Save')
  await screen.findByText('Saved locally')
  expect(api.SaveWorkflow.mock.lastCall![0].definition).toMatchObject({ Name: 'Deliver', Description: 'x'.repeat(450),
    Inputs: { input: { Required: true }, input_2: { Required: true } } })
})

test('a new workflow has no YAML until it is saved', async () => {
  await library()
  click('+ New workflow')
  const yaml = () => screen.getByText('YAML') as HTMLButtonElement
  expect([yaml().disabled, yaml().title]).toEqual([true, 'Save the workflow first to open its YAML.'])
  click('Save')
  await screen.findByText('Saved locally')
  expect(yaml().disabled).toBe(false)
  expect(screen.getByText('Form').getAttribute('aria-pressed')).toBe('true')
  // It now has the ID that project context is suggested for.
  api.PromptReferences.mockResolvedValue([])
  click('Insert variable')
  await screen.findByText('No variables available for this step.')
  expect(api.PromptReferences.mock.lastCall?.[2]).toBe('saved')
})

test('the inactive prompt follows a rename and stays through a move and a duplicate', async () => {
  const review = { ...newStep(StepType.Agent), ID: 'review', Prompt: '{{ steps.plan.outputs.spec.content }}' }
  api.GetWorkflow.mockResolvedValue({ ...saved, definition: { ...saved.definition, Steps: [plan, review] } })
  await editor()
  fill('Selected step', '1')
  fill('Prompt source', 'file')
  fill('Project-relative path', 'review.md')
  fill('Selected step', '0')
  rename('design')
  screen.getByText('References in prompt files are not changed. Update them by hand.')
  fill('Selected step', '1')
  move('ArrowUp')
  move('ArrowDown')
  click('Duplicate')
  expect(stepID().value).toBe('review_copy')
  fill('Selected step', '1')
  fill('Prompt source', 'inline')
  screen.getByDisplayValue('{{ steps.design.outputs.spec.content }}')
})

test('profiles and condition references that fail to load say so and can be tried again', async () => {
  api.ListProfiles.mockRejectedValueOnce(new Error('private details'))
  api.ConditionReferences.mockRejectedValueOnce(new Error('private details'))
  await editor()
  for (const name of ['the agent profiles', 'condition references']) {
    const failure = (await screen.findByText('Could not load ' + name + '.')).closest('[role="alert"]')!
    fireEvent.click(within(failure.parentElement!).getByRole('button', { name: 'Try again' }))
    await waitFor(() => expect(screen.queryByText('Could not load ' + name + '.')).toBeNull())
  }
  screen.getByRole('option', { name: 'Quick' })
  await waitFor(() => expect(api.ConditionReferences).toHaveBeenCalledTimes(2))
  expect(screen.queryByText(/private details/)).toBeNull()
})
