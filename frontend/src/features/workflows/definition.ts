import { OutputSource, StepType, type Definition, type Step } from '../../bindings/github.com/minhntothex/vela/internal/workflow/models'
export { OutputSource, StepType }
export type { Definition, Step, Output } from '../../bindings/github.com/minhntothex/vela/internal/workflow/models'
export type { Workflow, WorkflowSummary } from '../../bindings/github.com/minhntothex/vela/internal/app/models'

export function uniqueID(base: string, ids: string[]) {
  let id = base
  for (let n = 2; ids.includes(id); n++) id = base + '_' + n
  return id
}

export function newStep(Type: StepType, steps: Step[] = []): Step {
  return {
    ID: uniqueID(Type, steps.map(s => s.ID)), Type, Disabled: false,
    Timeout: 0, Retry: null, Outputs: null, Agent: Type === StepType.Agent ? 'claude' : '',
    Profile: '', Prompt: '', PromptFile: '', Executable: '', Args: null,
    AcceptedExitCodes: null, Action: '', Target: '', Reason: '', Evidence: null,
  }
}

export const validID = (name: string) => /^[a-zA-Z0-9_][a-zA-Z0-9_-]*$/.test(name)

// steps.ID and previous.ID: the ID is a whole segment of the reference.
const producer = /^(\s*(?:steps|previous)\.)([^.\s]+)(?=\.|\s*$)/
const renameReference = (reference: string, from: string, to: string) =>
  reference.replace(producer, (match, root: string, id: string) => id === from ? root + to : match)

// Gives the step at `index` another ID. When the old one named this step only, every reference to
// it follows. `drafts` are inline prompts that are not in use, and follow too. Prompt files and
// their paths never change.
export function renameStep(definition: Definition, index: number, to: string, drafts: string[] = []) {
  const steps = definition.Steps ?? []
  const from = steps[index].ID
  const only = from !== '' && steps.filter(step => step.ID === from).length === 1
  const named = (id: string) => only && id === from ? to : id
  const reference = (value: string) => only ? renameReference(value, from, to) : value
  // Cut at braces the way the backend reads a template.
  const text = (value: string) => value.replace(/{{([\s\S]*?)}}/g, (_, expression: string) => '{{' + reference(expression) + '}}')
  return {
    definition: {
      ...definition,
      Steps: steps.map((step, i) => ({
        ...step,
        ID: i === index ? to : step.ID,
        Prompt: text(step.Prompt),
        Args: step.Args && step.Args.map(text),
        When: step.When && step.When.map(condition => ({ ...condition, Ref: reference(condition.Ref) })),
        Continue: step.Continue ? named(step.Continue) : step.Continue,
        Target: named(step.Target),
        Evidence: step.Evidence && step.Evidence.map(reference),
      })),
      Loops: definition.Loops && definition.Loops.map(loop => ({ ...loop, First: named(loop.First), Last: named(loop.Last) })),
    },
    drafts: drafts.map(text),
  }
}

// Immediate guidance for edits. Go remains authoritative on validation and save.
export function stepIssues(definition: Definition) {
  const steps = definition.Steps ?? []
  const positions = new Map(steps.map((s, i) => [s.ID, i]))
  return steps.map((step, index) => {
    const issues = new Set<string>()
    const id = step.ID || 'step ' + (index + 1)
    if (!validID(step.ID)) issues.add('Use letters, numbers, underscores or internal hyphens for the step ID.')
    if (positions.get(step.ID) !== index) issues.add('Give each step a unique ID.')
    function reference(expression: string, evidence: boolean) {
      const parts = expression.trim().split('.')
      const [root, producer, group, output, field] = parts
      if (!parts.every(validID)) return issues.add('Check the syntax of the reference.')
      if (!evidence && root === 'inputs' && parts.length === 2) {
        if (!Object.hasOwn(definition.Inputs ?? {}, producer)) issues.add('Declare input “' + producer + '” in workflow settings.')
        return
      }
      if (!evidence && root === 'project' && producer === 'context' && parts.length === 3) return
      if (!evidence && root === 'previous' && group === 'outputs' && parts.length === 5 && field === 'content') {
        const pos = positions.get(producer)
        const sameLoop = definition.Loops?.some(loop => {
          const first = positions.get(loop.First), last = positions.get(loop.Last)
          return first !== undefined && last !== undefined && pos !== undefined && index >= first && index <= last && pos >= first && pos <= last
        })
        if (sameLoop && pos !== undefined && steps[pos].Disabled)
          issues.add('Enable “' + producer + '” to supply “' + output + '”.')
        else if (!sameLoop || pos === undefined || !steps[pos].Outputs?.[output]?.Required)
          issues.add('Use a required previous output from the same loop.')
        return
      }
      if (root !== 'steps' || group !== 'outputs' ||
        (evidence ? parts.length !== 4 : parts.length !== 5 || !['content', 'path'].includes(field))) {
        issues.add(evidence ? 'Use steps.ID.outputs.NAME for evidence.' : 'Use a valid input, context or output reference.')
        return
      }
      const pos = positions.get(producer)
      if (pos === undefined) issues.add('Restore “' + producer + '” or update the reference.')
      else if (pos === index) issues.add('Reference an earlier step instead of this step.')
      else if (pos > index) issues.add('Move “' + producer + '” before “' + id + '” to supply “' + output + '”.')
      else if (steps[pos].Disabled) issues.add('Enable “' + producer + '” to supply “' + output + '”.')
      else if (!Object.hasOwn(steps[pos].Outputs ?? {}, output)) issues.add('Add output “' + output + '” to “' + producer + '” or update the reference.')
    }
    for (const text of [step.Prompt, ...step.Args ?? []]) {
      for (const match of text.matchAll(/{{([\s\S]*?)(}}|$)/g)) {
        if (!match[2]) issues.add('Close the reference with }}.')
        else reference(match[1], false)
      }
    }
    if (step.Type === StepType.Agent && step.Continue) {
      const target = positions.get(step.Continue)
      if (target === undefined) issues.add('Choose an existing step to continue a session.')
      else if (steps[target].Disabled) issues.add('Enable the continued step, or start a new session.')
      else if (steps[target].Type !== StepType.Agent) issues.add('Choose an agent step to continue a session.')
      else if (steps[target].Agent !== step.Agent) issues.add('Choose a step that uses the same agent to continue its session.')
      else if (target === index) {
        const inLoop = definition.Loops?.some(loop => {
          const first = positions.get(loop.First), last = positions.get(loop.Last)
          return first !== undefined && last !== undefined && index >= first && index <= last
        })
        if (!inLoop) issues.add('A step can continue its own session only inside a loop.')
      } else if (target > index) issues.add('Choose an earlier step to continue a session.')
    }
    if (step.Type === StepType.Approval) {
      const target = positions.get(step.Target)
      if (target !== undefined && definition.Loops?.some(loop => {
        const first = positions.get(loop.First), last = positions.get(loop.Last)
        return first !== undefined && last !== undefined && target >= first && target <= last
      })) issues.add('Choose an approval target outside the loop.')
      if (target === undefined || steps[target].Disabled || steps[target].Type === StepType.Approval)
        issues.add('Choose an enabled agent or command as the target.')
      else if (target <= index) issues.add('Move “' + id + '” before its target “' + step.Target + '”.')
      if (step.Disabled) issues.add('Enable this approval to protect its target.')
      step.Evidence?.forEach(item => reference(item, true))
    }
    return [...issues]
  })
}
