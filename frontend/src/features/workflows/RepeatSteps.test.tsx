import { cleanup, fireEvent, render, screen, within } from '@testing-library/react'
import { useState } from 'react'
import { afterEach, expect, test } from 'vitest'
import { loopProblem, RepeatSteps } from './RepeatSteps'
import { newStep, OutputSource, StepType, type Definition } from './definition'

afterEach(cleanup)

const command = (ID: string) => ({ ...newStep(StepType.Command), ID, Executable: 'echo', Timeout: 60e9 })
const empty: Definition = { Version: 1, Name: 'Example', Inputs: null, Steps: [command('a'), command('b')] }

function Example({ start = empty }) {
  const [definition, update] = useState(start)
  return <><RepeatSteps definition={definition} update={update} /><output data-testid="draft">{JSON.stringify(definition)}</output></>
}
const draft = () => JSON.parse(screen.getByTestId('draft').textContent!) as Definition
const loop = (n: number) => within(screen.getByRole('group', { name: 'Loop ' + n }))

test('adds, fills and removes a loop from the keyboard', () => {
  render(<Example />)
  const add = screen.getByRole('button', { name: '+ Add loop' })
  // Tab follows document order, so no control may opt out of it or reorder it.
  function tab() {
    const controls = [...document.querySelectorAll<HTMLElement>('button, input, select')]
    expect(controls.every(control => control.tabIndex === 0)).toBe(true)
    const next = controls[controls.indexOf(document.activeElement as HTMLElement) + 1]
    next.focus()
    return next
  }
  // A browser turns Enter on a focused button into a click, and arrow keys on a select into a change.
  const press = () => fireEvent.click(document.activeElement!)
  const choose = (name: string, value: string) => {
    expect(tab()).toBe(loop(1).getByLabelText(name))
    fireEvent.change(document.activeElement!, { target: { value } })
  }

  add.focus()
  press()
  expect(document.activeElement).toBe(loop(1).getByLabelText('Loop ID'))
  choose('First step', 'a')
  choose('Last step', 'b')
  choose('Verdict output', '')
  expect(tab().textContent).toBe('Add verdict output')
  press()
  expect(document.activeElement).toBe(loop(1).getByLabelText('Verdict output'))
  expect(tab()).toBe(loop(1).getByLabelText('Stop rule'))
  expect(tab()).toBe(loop(1).getByLabelText('Verdict value'))
  choose('Rounds', '3')
  expect(screen.getByText('7 of 100 expanded steps')).toBeTruthy()
  expect(draft().Loops).toEqual([{ ID: 'loop', First: 'a', Last: 'b', Until: { Output: 'verdict', NotEquals: 'CHANGES' }, MaxRounds: 3 }])
  expect(draft().Steps![1].Outputs!.verdict).toEqual({ Source: OutputSource.FinalLine, Filename: 'verdict.txt', Path: '',
    Required: true, Values: ['CHANGES', 'MINOR', 'PASS'] })
  expect(tab()).toBe(screen.getByRole('button', { name: 'Remove loop 1' }))
  press()
  expect(document.activeElement).toBe(add)
  expect(draft().Loops).toEqual([])
})

test('a new loop needs only two steps and the verdict output', () => {
  render(<Example />)
  fireEvent.click(screen.getByRole('button', { name: '+ Add loop' }))
  const value = loop(1).getByLabelText('Verdict value') as HTMLSelectElement
  expect((loop(1).getByLabelText('Rounds') as HTMLSelectElement).value).toBe('5')
  expect((loop(1).getByLabelText('Stop rule') as HTMLSelectElement).value).toBe('repeat')
  expect(value.selectedOptions[0].textContent).toBe('CHANGES')
  expect(screen.getByText('Choose the first and last step.')).toBeTruthy()
  fireEvent.click(screen.getByRole('button', { name: '+ Add loop' }))
  expect(draft().Loops!.map(item => item.ID)).toEqual(['loop', 'loop_2'])
  expect(document.activeElement).toBe(loop(2).getByLabelText('Loop ID'))
  fireEvent.change(loop(2).getByLabelText('Loop ID'), { target: { value: 'loop' } })
  expect(screen.getAllByText('Give each loop a unique valid ID.')).toHaveLength(2)
})

test('adding a verdict output leaves existing outputs unchanged', () => {
  const kept = { Source: OutputSource.File, Filename: 'verdict_2.txt', Path: 'notes', Required: false }
  const taken = { Source: OutputSource.Stdout, Filename: 'out.txt', Path: '', Required: true }
  render(<Example start={{ ...empty, Steps: [command('a'), { ...command('b'), Outputs: { verdict: taken, other: kept } }],
    Loops: [{ ID: 'x', First: 'a', Last: 'b', Until: { Output: '', NotEquals: 'CHANGES' }, MaxRounds: 2 }] }} />)
  fireEvent.click(screen.getByRole('button', { name: 'Add verdict output' }))
  const outputs = draft().Steps![1].Outputs!
  expect(outputs).toMatchObject({ verdict: taken, other: kept, verdict_3: { Filename: 'verdict_3.txt', Source: OutputSource.FinalLine } })
  expect(draft().Loops![0].Until.Output).toBe('verdict_3')
  expect(screen.queryByRole('button', { name: 'Add verdict output' })).toBeNull()
})

test('keeps unavailable steps, values and rounds from a draft visible', () => {
  render(<Example start={{ ...empty, Loops: [{ ID: 'x', First: 'gone', Last: 'b', Until: { Output: 'result', Equals: 'unknown' }, MaxRounds: 12 }] }} />)
  for (const [label, value] of [['First step', 'gone'], ['Verdict output', 'result'], ['Verdict value', 'unknown'], ['Rounds', '12']]) {
    const select = loop(1).getByLabelText(label) as HTMLSelectElement
    expect(select.value).toBe(value)
    expect(select.selectedOptions[0].textContent).toBe(value + ' (not available)')
  }
  expect((loop(1).getByLabelText('Stop rule') as HTMLSelectElement).value).toBe('stop')
  expect(screen.getByText('Step “gone” is not available. Choose another step.')).toBeTruthy()
  fireEvent.change(loop(1).getByLabelText('Stop rule'), { target: { value: 'repeat' } })
  expect(draft().Loops![0].Until).toEqual({ Output: 'result', NotEquals: 'unknown' })
})

test('counts expanded steps against the limit', () => {
  const Steps = Array.from({ length: 12 }, (_, i) => command('s' + i))
  render(<Example start={{ ...empty, Steps, Loops: [{ ID: 'x', First: 's0', Last: 's11', Until: { Output: '', NotEquals: 'CHANGES' }, MaxRounds: 10 }] }} />)
  expect(screen.getByText('121 of 100 expanded steps')).toBeTruthy()
  expect(screen.getByText('Reduce loops to at most 100 expanded steps.')).toBeTruthy()
})

test('names the problem with a boundary step', () => {
  const bounds = { ID: 'x', First: 'a', Last: 'b', Until: { Output: '', NotEquals: 'CHANGES' }, MaxRounds: 2 }
  expect(loopProblem(bounds, [command('a'), command('b')])).toBeUndefined()
  expect(loopProblem(bounds, [command('b'), command('a')])).toBe('The first step comes after the last step. Choose steps in workflow order.')
  expect(loopProblem(bounds, [command('a'), { ...command('b'), Disabled: true }])).toBe('Step “b” is disabled. Enable it or choose another step.')
  const gate = { ...newStep(StepType.Approval), ID: 'gate' }
  expect(loopProblem(bounds, [command('a'), gate, command('b')])).toBe('Step “gate” is an approval. Move it outside the loop.')
  const untimed = [command('a'), { ...command('mid'), Timeout: 0 }, { ...command('b'), Timeout: 0 }]
  expect(loopProblem(bounds, untimed)).toBe('Step “mid” needs a timeout. Set it in the step\'s settings.')
})

test('says nothing about the limit without a loop', () => {
  render(<Example start={{ ...empty, Steps: Array.from({ length: 101 }, (_, i) => command('s' + i)) }} />)
  expect(screen.queryByText(/expanded steps/)).toBeNull()
})
