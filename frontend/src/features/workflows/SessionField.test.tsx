import { cleanup, fireEvent, render, screen } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'
import { newStep, StepType, type Definition, type Step } from './definition'
import { Fields } from './Fields'

vi.mock('../../bindings/github.com/minhntothex/vela/internal/app/management', () => ({
  ListProfiles: async () => [],
  ConditionReferences: async () => [],
}))

afterEach(cleanup)

const agent = (ID: string, extra: Partial<Step> = {}): Step =>
  ({ ...newStep(StepType.Agent), ID, Agent: 'claude', Prompt: 'go', ...extra })

test('Session select offers valid earlier same-agent steps, self in a loop, unavailable stored value, and explanation', () => {
  const patch = vi.fn()
  const def: Definition = {
    Version: 1,
    Name: 'Flow',
    Inputs: null,
    Steps: [
      agent('plan'),
      agent('disabled_plan', { Disabled: true }),
      agent('codex_step', { Agent: 'codex' }),
      { ...newStep(StepType.Command), ID: 'cmd', Executable: 'true' },
      agent('work'),
      agent('later'),
    ],
    Loops: [{ ID: 'loop1', First: 'work', Last: 'work', Until: { Output: 'v' }, MaxRounds: 2 }],
  }

  const { rerender } = render(
    <Fields definition={def} index={4} step={def.Steps![4]} patch={patch} file={false} switchSource={vi.fn()} active />,
  )

  const select = screen.getByLabelText('Session') as HTMLSelectElement
  const labels = [...select.options].map(o => o.textContent)
  expect(labels).toEqual([
    'Start a new session',
    'Continue plan',
    'Continue its own round before',
  ])
  expect(screen.queryByText(/The step knows everything/)).toBeNull()

  // Choosing a step patches Continue; choosing default clears it to undefined.
  fireEvent.change(select, { target: { value: 'plan' } })
  expect(patch).toHaveBeenLastCalledWith({ Continue: 'plan' })

  const chosen = { ...def.Steps![4], Continue: 'plan' }
  rerender(<Fields definition={{ ...def, Steps: def.Steps!.map((s, i) => i === 4 ? chosen : s) }}
    index={4} step={chosen} patch={patch} file={false} switchSource={vi.fn()} active />)
  screen.getByText('The step knows everything the earlier session has read, whatever its own permissions are.')

  fireEvent.change(screen.getByLabelText('Session'), { target: { value: '' } })
  expect(patch).toHaveBeenLastCalledWith({ Continue: undefined })

  // A stored name that is no longer valid (e.g. after switching agent or disabling) stays visible with (not available).
  const switched = { ...def.Steps![4], Agent: 'codex', Continue: 'plan' }
  rerender(<Fields definition={{ ...def, Steps: def.Steps!.map((s, i) => i === 4 ? switched : s) }}
    index={4} step={switched} patch={patch} file={false} switchSource={vi.fn()} active />)
  const invalidLabels = [...(screen.getByLabelText('Session') as HTMLSelectElement).options].map(o => o.textContent)
  expect(invalidLabels).toContain('Continue codex_step')
  expect(invalidLabels).toContain('plan (not available)')
})
