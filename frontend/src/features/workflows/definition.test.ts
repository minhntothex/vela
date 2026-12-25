import { expect, test } from 'vitest'
import { newStep, renameStep, stepIssues, StepType, type Definition, type Step } from './definition'

const agent = (ID: string, extra: Partial<Step> = {}): Step => ({ ...newStep(StepType.Agent), ID, ...extra })
const definition = (steps: Step[], extra: Partial<Definition> = {}): Definition =>
  ({ Version: 1, Name: 'Deliver', Inputs: null, Steps: steps, ...extra })

test.each([
  // [text of another step, the same text after plan is renamed to design]
  ['{{ steps.plan.outputs.spec.content }}', '{{ steps.design.outputs.spec.content }}'],
  ['{{steps.plan.outputs.spec.path}}', '{{steps.design.outputs.spec.path}}'],
  ['{{\n  previous.plan.outputs.spec.content\t}}', '{{\n  previous.design.outputs.spec.content\t}}'],
  ['{{ steps.plan.outputs.a.content }} and {{ steps.plan.outputs.b.content }}', '{{ steps.design.outputs.a.content }} and {{ steps.design.outputs.b.content }}'],
  ['{{ steps.plan }}', '{{ steps.design }}'],
  // Whole segments only.
  ['{{ steps.planner.outputs.spec.content }}', '{{ steps.planner.outputs.spec.content }}'],
  ['{{ steps.pre-plan.outputs.spec.content }}', '{{ steps.pre-plan.outputs.spec.content }}'],
  ['{{ steps.plan-b.outputs.spec.content }}', '{{ steps.plan-b.outputs.spec.content }}'],
  // An input, a context name or an output called like the step.
  ['{{ inputs.plan }} {{ project.context.plan }}', '{{ inputs.plan }} {{ project.context.plan }}'],
  ['{{ steps.build.outputs.plan.content }}', '{{ steps.build.outputs.plan.content }}'],
  // Outside braces, or in a template that is never closed.
  ['steps.plan.outputs.spec.content', 'steps.plan.outputs.spec.content'],
  ['{ steps.plan } {{ steps.plan', '{ steps.plan } {{ steps.plan'],
  ['{{ notsteps.plan.outputs.spec.content }}', '{{ notsteps.plan.outputs.spec.content }}'],
])('renaming follows %j in prompts, arguments and drafts', (before, after) => {
  const source = definition([agent('plan'), agent('other', { Prompt: before }),
    { ...newStep(StepType.Command), ID: 'run', Args: [before] }])
  const renamed = renameStep(source, 0, 'design', ['', before])
  expect(renamed.definition.Steps![0].ID).toBe('design')
  expect(renamed.definition.Steps![1].Prompt).toBe(after)
  expect(renamed.definition.Steps![2].Args).toEqual([after])
  expect(renamed.drafts).toEqual(['', after])
  // Pure: the source stays.
  expect(source.Steps![0].ID).toBe('plan')
  expect(source.Steps![1].Prompt).toBe(before)
})

test('renaming follows conditions, approval targets, evidence and loop bounds', () => {
  const Until = { Output: 'plan', Equals: 'plan' }
  const source = definition([
    agent('plan', { Prompt: '{{ previous.plan.outputs.plan.content }}', PromptFile: '' }),
    agent('build', { PromptFile: '{{ steps.plan }}.md', Outputs: { plan: undefined },
      When: [{ Ref: 'steps.plan.outputs.plan.content', Test: 'equals', Value: 'steps.plan' }, { Ref: 'inputs.plan', Test: 'present', Value: null }] }),
    { ...newStep(StepType.Approval), ID: 'gate', Target: 'plan', Evidence: ['steps.plan.outputs.plan', ' previous.plan.outputs.plan ', 'steps.build.outputs.plan'] },
  ], { Inputs: { plan: { Type: 'string', Required: true } }, Loops: [{ ID: 'plan', First: 'plan', Last: 'plan', Until, MaxRounds: 2 }] })
  const { definition: next } = renameStep(source, 0, 'design')
  expect(next.Steps![0].Prompt).toBe('{{ previous.design.outputs.plan.content }}')
  expect(next.Steps![1].PromptFile).toBe('{{ steps.plan }}.md')
  expect(next.Steps![1].Outputs).toEqual({ plan: undefined })
  expect(next.Steps![1].When).toEqual([{ Ref: 'steps.design.outputs.plan.content', Test: 'equals', Value: 'steps.plan' }, { Ref: 'inputs.plan', Test: 'present', Value: null }])
  expect(next.Steps![2].Target).toBe('design')
  expect(next.Steps![2].Evidence).toEqual(['steps.design.outputs.plan', ' previous.design.outputs.plan ', 'steps.build.outputs.plan'])
  expect(next.Loops).toEqual([{ ID: 'plan', First: 'design', Last: 'design', Until, MaxRounds: 2 }])
  expect(next.Inputs).toEqual(source.Inputs)
})

test.each([['plan'], ['']])('only the step itself changes when its old ID %j does not name it', old => {
  const source = definition([agent(old), agent(old, { Prompt: '{{ steps.plan.outputs.spec.content }}' }),
    { ...newStep(StepType.Approval), ID: 'gate', Target: old }],
  { Loops: [{ ID: 'rounds', First: old, Last: old, Until: { Output: 'verdict' }, MaxRounds: 2 }] })
  // A step without an ID is named by no reference, even when it is the only one.
  if (!old) source.Steps!.splice(1, 1, agent('other', { Prompt: '{{ steps.plan.outputs.spec.content }}' }))
  const { definition: next, drafts } = renameStep(source, 0, 'design', ['{{ steps.plan }}'])
  expect(next.Steps![0].ID).toBe('design')
  expect(next.Steps!.slice(1)).toEqual(source.Steps!.slice(1))
  expect(next.Loops).toEqual(source.Loops)
  expect(drafts).toEqual(['{{ steps.plan }}'])
})

test('renameStep updates Continue and stepIssues validates Continue rules', () => {
  const source = definition([
    agent('plan', { Agent: 'claude' }),
    agent('work', { Agent: 'claude', Continue: 'plan' }),
  ])
  const { definition: renamed } = renameStep(source, 0, 'design')
  expect(renamed.Steps![1].Continue).toBe('design')

  expect(stepIssues(definition([
    agent('a', { Agent: 'claude', Continue: 'missing' }),
  ]))[0]).toContain('Choose an existing step to continue a session.')

  expect(stepIssues(definition([
    agent('a', { Agent: 'claude', Disabled: true }),
    agent('b', { Agent: 'claude', Continue: 'a' }),
  ]))[1]).toContain('Enable the continued step, or start a new session.')

  expect(stepIssues(definition([
    { ...newStep(StepType.Command), ID: 'cmd' },
    agent('b', { Agent: 'claude', Continue: 'cmd' }),
  ]))[1]).toContain('Choose an agent step to continue a session.')

  expect(stepIssues(definition([
    agent('a', { Agent: 'codex' }),
    agent('b', { Agent: 'claude', Continue: 'a' }),
  ]))[1]).toContain('Choose a step that uses the same agent to continue its session.')

  expect(stepIssues(definition([
    agent('a', { Agent: 'claude', Continue: 'a' }),
  ]))[0]).toContain('A step can continue its own session only inside a loop.')

  expect(stepIssues(definition([
    agent('a', { Agent: 'claude', Continue: 'b' }),
    agent('b', { Agent: 'claude' }),
  ]))[0]).toContain('Choose an earlier step to continue a session.')
})
