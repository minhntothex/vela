import { cleanup, fireEvent, render, screen, within } from '@testing-library/react'
import { useState } from 'react'
import { afterEach, expect, test, vi } from 'vitest'
import { Conditions, type Condition } from './Conditions'

afterEach(cleanup)

function Editor({ initial = null, references = ['inputs.ticket', 'steps.scan.outputs.result.content'], approval = false }: {
  initial?: Condition[] | null; references?: string[]; approval?: boolean
}) {
  const [conditions, setConditions] = useState(initial)
  return <><Conditions conditions={conditions} references={references} approval={approval} onChange={setConditions} />
    <output data-testid="conditions">{JSON.stringify(conditions)}</output></>
}

test('adds, edits and removes multiple conditions without losing other rows', () => {
  render(<Editor />)
  expect(screen.getByText(/All conditions must match/)).toBeTruthy()
  fireEvent.click(screen.getByRole('button', { name: /Add condition/ }))
  fireEvent.change(screen.getByLabelText('Reference'), { target: { value: 'inputs.ticket' } })
  fireEvent.click(screen.getByRole('button', { name: /Add condition/ }))
  const second = within(screen.getByRole('group', { name: 'Condition 2' }))
  fireEvent.change(second.getByLabelText('Reference'), { target: { value: 'steps.scan.outputs.result.content' } })
  fireEvent.change(second.getByLabelText('Test'), { target: { value: 'contains' } })
  fireEvent.change(second.getByLabelText('Value'), { target: { value: '  {{literal}} 漢字  ' } })
  expect(screen.getByTestId('conditions').textContent).toBe(JSON.stringify([
    { Ref: 'inputs.ticket', Test: 'present', Value: null },
    { Ref: 'steps.scan.outputs.result.content', Test: 'contains', Value: '  {{literal}} 漢字  ' },
  ]))
  fireEvent.click(screen.getByRole('button', { name: 'Remove condition 1' }))
  expect((screen.getByLabelText('Reference') as HTMLSelectElement).value).toBe('steps.scan.outputs.result.content')
  screen.getByRole('button', { name: 'Remove condition 1' }).focus()
  fireEvent.click(screen.getByRole('button', { name: 'Remove condition 1' }))
  expect(screen.getByTestId('conditions').textContent).toBe('null')
  expect(document.activeElement).toBe(screen.getByRole('button', { name: /Add condition/ }))
})

test('switches between null and empty values and preserves comparison text', () => {
  render(<Editor initial={[{ Ref: 'inputs.ticket', Test: 'present', Value: null }]} />)
  fireEvent.change(screen.getByLabelText('Test'), { target: { value: 'equals' } })
  expect(screen.getByTestId('conditions').textContent).toContain('"Value":""')
  fireEvent.change(screen.getByLabelText('Value'), { target: { value: ' hello ' } })
  fireEvent.change(screen.getByLabelText('Test'), { target: { value: 'not_equals' } })
  expect((screen.getByLabelText('Value') as HTMLTextAreaElement).value).toBe(' hello ')
  fireEvent.change(screen.getByLabelText('Test'), { target: { value: 'absent' } })
  expect(screen.queryByLabelText('Value')).toBeNull()
  expect(screen.getByTestId('conditions').textContent).toContain('"Value":null')
})

test('keeps stale references visible and warns about conditional approvals', () => {
  const onChange = vi.fn()
  render(<Conditions conditions={[{ Ref: 'inputs.old', Test: 'equals', Value: '' }]} references={['inputs.new']} approval onChange={onChange} />)
  expect((screen.getByLabelText('Reference') as HTMLSelectElement).value).toBe('inputs.old')
  expect(screen.getByText(/Reference is no longer available/)).toBeTruthy()
  expect(screen.getByRole('alert').textContent).toMatch(/target may run without this gate/)
  fireEvent.change(screen.getByLabelText('Value'), { target: { value: 'x' } })
  expect(onChange).toHaveBeenCalledWith([{ Ref: 'inputs.old', Test: 'equals', Value: 'x' }])
})

test('preserves multiline literals and untouched CRLF across edits to another row', () => {
  const initial = [
    { Ref: 'inputs.ticket', Test: 'equals', Value: '  {{literal}}\n漢字  ' },
    { Ref: 'steps.scan.outputs.result.content', Test: 'equals', Value: 'first\r\nsecond' },
  ]
  render(<Editor initial={initial} />)
  const first = within(screen.getByRole('group', { name: 'Condition 1' }))
  const second = within(screen.getByRole('group', { name: 'Condition 2' }))
  expect((first.getByLabelText('Value') as HTMLTextAreaElement).value).toBe(initial[0].Value)
  expect(screen.getByRole('region', { name: 'Run only when' })).toBeTruthy()
  expect(screen.getByRole('heading', { name: 'Run only when' })).toBeTruthy()
  const edited = '  {{literal}}\n漢字\n next  '
  fireEvent.change(first.getByLabelText('Value'), { target: { value: edited } })
  expect((first.getByLabelText('Value') as HTMLTextAreaElement).value).toBe(edited)
  fireEvent.change(second.getByLabelText('Reference'), { target: { value: 'inputs.ticket' } })
  expect(JSON.parse(screen.getByTestId('conditions').textContent!)).toEqual([
    { ...initial[0], Value: edited },
    { ...initial[1], Ref: 'inputs.ticket' },
  ])
})
