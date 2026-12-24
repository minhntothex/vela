import { useEffect, useRef } from 'react'
import { Button, flush } from '../../components/ui/button'
import { Input } from '../../components/ui/input'
import { Label } from '../../components/ui/label'
import { Select } from '../../components/ui/select'
import { OutputSource, StepType, uniqueID, validID, type Definition, type Step } from './definition'

type Loop = NonNullable<Definition['Loops']>[number]

// Immediate guidance on a loop's boundary steps. Go remains authoritative.
export function loopProblem(loop: Loop, steps: Step[]) {
  const ends = [loop.First, loop.Last]
  if (ends.includes('')) return 'Choose the first and last step.'
  const gone = ends.find(id => !steps.some(step => step.ID === id))
  if (gone) return 'Step “' + gone + '” is not available. Choose another step.'
  const off = steps.find(step => step.Disabled && ends.includes(step.ID))
  if (off) return 'Step “' + off.ID + '” is disabled. Enable it or choose another step.'
  const first = steps.findIndex(step => step.ID === loop.First), last = steps.findIndex(step => step.ID === loop.Last)
  if (first > last) return 'The first step comes after the last step. Choose steps in workflow order.'
  for (const step of steps.slice(first, last + 1)) {
    if (step.Type === StepType.Approval) return 'Step “' + step.ID + '” is an approval. Move it outside the loop.'
    if (!(step.Timeout > 0)) return 'Step “' + step.ID + '” needs a timeout. Set it in the step\'s settings.'
  }
}

export function RepeatSteps({ definition, update }: { definition: Definition; update: (definition: Definition) => void }) {
  const steps = definition.Steps ?? []
  const loops = definition.Loops ?? []
  const section = useRef<HTMLElement>(null)
  // The control to focus once an added or removed one has been rendered.
  const focus = useRef('')
  useEffect(() => {
    if (!focus.current) return
    section.current?.querySelector<HTMLElement>(focus.current)?.focus()
    focus.current = ''
  })
  function replace(index: number, next: Loop) {
    update({ ...definition, Loops: loops.map((loop, i) => i === index ? next : loop) })
  }
  const expanded = loops.reduce<number | null>((total, loop) => {
    const first = steps.findIndex(step => step.ID === loop.First)
    const last = steps.findIndex(step => step.ID === loop.Last)
    return total === null || first < 0 || last < first || loop.MaxRounds < 2 || loop.MaxRounds > 10
      ? null : total + (last - first + 1) * (loop.MaxRounds - 1) + 1
  }, steps.length)

  return <section ref={section} aria-label="Repeat steps" className="wf-repeat flex flex-col gap-2 border-t border-border pt-3">
    <h3 className="text-[13px]">Repeat steps</h3>
    {loops.length > 0 && <small>{expanded === null ? 'Choose valid steps and rounds to count steps.' : `${expanded} of 100 expanded steps`}</small>}
    {loops.length > 0 && expanded !== null && expanded > 100 && <small className="text-destructive">Reduce loops to at most 100 expanded steps.</small>}
    {loops.length > 0 && <div className="divide-y divide-border">{loops.map((loop, index) => {
      const last = steps.find(step => step.ID === loop.Last)
      const outputs = Object.entries(last?.Outputs ?? {}).filter(([, output]) => output?.Source === OutputSource.FinalLine)
      const choices = last?.Outputs?.[loop.Until.Output]?.Values ?? []
      const stopValue = loop.Until.NotEquals ?? loop.Until.Equals ?? ''
      const repeats = loop.Until.NotEquals != null
      const until = (value: string, repeat = repeats) => replace(index, { ...loop,
        Until: repeat ? { Output: loop.Until.Output, NotEquals: value } : { Output: loop.Until.Output, Equals: value } })
      const problem = loopProblem(loop, steps)
      // The hairline is on a box of its own: a legend would sit in a border of the fieldset.
      return <div key={index} className="py-3 first:pt-0"><fieldset data-loop={index} className="min-w-0">
        <legend className="mb-2 text-xs font-medium whitespace-nowrap">Loop {index + 1}</legend>
        <div className="grid grid-cols-[repeat(auto-fit,minmax(min(100%,160px),1fr))] items-start gap-3">
        <Label>Loop ID<Input value={loop.ID} onChange={e => replace(index, { ...loop, ID: e.target.value })} /></Label>
        {(!validID(loop.ID) || loops.some((other, i) => i !== index && other.ID === loop.ID)) &&
          <small className="col-span-full text-destructive">Give each loop a unique valid ID.</small>}
        {(['First', 'Last'] as const).map(end => <Label key={end}>{end} step
          <Select value={loop[end]} onChange={e => replace(index, { ...loop, [end]: e.target.value })}>
            <option value="">Choose a step</option>
            {steps.map((step, i) => <option key={i} value={step.ID}>{step.ID}{step.Disabled && ' · Disabled'}</option>)}
            {loop[end] && !steps.some(step => step.ID === loop[end]) && <option value={loop[end]}>{loop[end]} (not available)</option>}
          </Select>
        </Label>)}
        {problem && <small className="col-span-full text-destructive">{problem}</small>}
        <Label>Verdict output<Select data-verdict value={loop.Until.Output}
          onChange={e => replace(index, { ...loop, Until: { ...loop.Until, Output: e.target.value } })}>
          <option value="">Choose an output</option>
          {outputs.map(([name]) => <option key={name} value={name}>{name}</option>)}
          {loop.Until.Output && !outputs.some(([name]) => name === loop.Until.Output) && <option value={loop.Until.Output}>{loop.Until.Output} (not available)</option>}
        </Select></Label>
        {last && last.Type !== StepType.Approval && outputs.length === 0 && <Button type="button" variant="outline" className="self-end justify-self-start" onClick={() => {
          const names = Object.keys(last.Outputs ?? {})
          const files = Object.values(last.Outputs ?? {}).map(output => output?.Filename)
          let name = uniqueID('verdict', names)
          while (files.includes(name + '.txt')) { names.push(name); name = uniqueID('verdict', names) }
          focus.current = `[data-loop="${index}"] [data-verdict]`
          update({ ...definition,
            Steps: steps.map(step => step !== last ? step : { ...step, Outputs: { ...step.Outputs,
              [name]: { Source: OutputSource.FinalLine, Filename: name + '.txt', Path: '', Required: true, Values: ['CHANGES', 'MINOR', 'PASS'] } } }),
            Loops: loops.map((item, i) => i === index ? { ...item, Until: { ...item.Until, Output: name } } : item) })
        }}>Add verdict output</Button>}
        <Label>Stop rule<Select value={repeats ? 'repeat' : 'stop'} onChange={e => until(stopValue, e.target.value === 'repeat')}>
          <option value="stop">Stop when the verdict is</option><option value="repeat">Repeat while the verdict is</option>
        </Select></Label>
        <Label>Verdict value<Select value={stopValue} onChange={e => until(e.target.value)}>
          <option value="">Choose a value</option>
          {choices.filter(Boolean).map((value, i) => <option key={i} value={value}>{value}</option>)}
          {stopValue && !choices.includes(stopValue) && <option value={stopValue}>{stopValue}{loop.Until.Output && ' (not available)'}</option>}
        </Select></Label>
        <Label>Rounds<Select value={loop.MaxRounds} onChange={e => replace(index, { ...loop, MaxRounds: Number(e.target.value) })}>
          {Array.from({ length: 9 }, (_, i) => i + 2).map(rounds => <option key={rounds} value={rounds}>{rounds}</option>)}
          {(loop.MaxRounds < 2 || loop.MaxRounds > 10) && <option value={loop.MaxRounds}>{loop.MaxRounds} (not available)</option>}
        </Select></Label>
        <Button type="button" variant="outline" className="self-end justify-self-start" aria-label={'Remove loop ' + (index + 1)} onClick={() => {
          focus.current = '[data-add-loop]'
          update({ ...definition, Loops: loops.filter((_, i) => i !== index) })
        }}>Remove</Button>
        </div>
      </fieldset></div>
    })}</div>}
    <Button type="button" variant="link" className={flush} data-add-loop onClick={() => {
      focus.current = `[data-loop="${loops.length}"] input`
      update({ ...definition, Loops: [...loops, { ID: uniqueID('loop', loops.map(loop => loop.ID)), First: '', Last: '', Until: { Output: '', NotEquals: 'CHANGES' }, MaxRounds: 5 }] })
    }}>+ Add loop</Button>
  </section>
}
