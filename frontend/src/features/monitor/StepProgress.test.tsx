import { cleanup, render, screen } from '@testing-library/react'
import { afterEach, expect, test } from 'vitest'
import { Status, type StepDetail } from '../../bindings/github.com/minhntothex/vela/internal/storage/models'
import { StepProgress } from './StepProgress'

afterEach(cleanup)

const step = (stepId: string, overrides: Partial<StepDetail> = {}): StepDetail =>
  ({ stepId, position: 0, kind: 'command', disabled: false, status: Status.Pending, attempts: [], ...overrides })

const draw = (steps: StepDetail[], current?: StepDetail) => {
  render(<StepProgress steps={steps} current={current} settled={0} text="progress" />)
  return [...screen.getByRole('progressbar').children] as HTMLElement[]
}

test('a cell carries its step name in attributes only, and the current step is marked', () => {
  const steps = [step('plan', { status: Status.Completed }),
    step('review-r2', { sourceId: 'review', loop: 'fix', round: 2, status: Status.Running })]
  const cells = draw(steps, steps[1])
  expect(cells.map(cell => cell.title)).toEqual(['plan', 'review · round 2'])
  expect(cells.map(cell => cell.firstElementChild!.getAttribute('data-name'))).toEqual(['plan', 'review · round 2'])
  expect(cells.map(cell => cell.getAttribute('data-current'))).toEqual([null, 'true'])
  // As text, a name would be found twice by those who look for the step list.
  expect(screen.getByRole('progressbar').textContent).toBe('')
})

test('at a loop limit the current step is the limit record, which has no cell', () => {
  const cells = draw([step('fix'), step('review')], step('fix-limit', { limit: true, loop: 'fix' }))
  expect(cells.some(cell => cell.hasAttribute('data-current'))).toBe(false)
})

test('a run without steps is one unnamed cell', () => {
  const cells = draw([])
  expect(cells).toHaveLength(1)
  expect(cells[0].hasAttribute('title') || cells[0].hasAttribute('data-current')).toBe(false)
})
