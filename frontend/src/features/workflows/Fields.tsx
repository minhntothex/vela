import { useEffect, useRef, useState, type ReactNode } from 'react'
import { ConditionReferences, ListProfiles } from '../../bindings/github.com/minhntothex/vela/internal/app/management'
import { Button, flush } from '../../components/ui/button'
import { LoadFailed, useLoad } from '../../components/LoadState'
import { useFocusNext } from '../../components/navigation'
import { Input } from '../../components/ui/input'
import { Label } from '../../components/ui/label'
import { Select } from '../../components/ui/select'
import { Textarea } from '../../components/ui/textarea'
import { box, explanation, toggle } from '../shared'
import { OutputSource, StepType, uniqueID, validID, type Definition, type Step, type Output } from './definition'
import { PromptField } from './PromptField'
import { Conditions } from './Conditions'
import { RepeatSteps } from './RepeatSteps'

const grid = 'grid grid-cols-[repeat(auto-fit,minmax(min(100%,160px),1fr))] items-start gap-x-4 gap-y-3'
const line = 'flex flex-wrap items-end gap-2'

function NamedFields<T extends { Required: boolean }>({ title, values, create, change, children }: {
  title: string
  values: Record<string, T | undefined> | null
  create: () => T
  change: (entries: Record<string, T>) => void
  children?: (value: T, patch: (updates: Partial<T>) => void) => ReactNode
}) {
  const entries = Object.entries(values ?? {}) as [string, T][]
  // A name that another row holds is not taken over. The field keeps what was typed until it is left.
  const [taken, setTaken] = useState<{ row: number; name: string }>()
  // Removing the last row takes the pressed button with it.
  const focusNext = useFocusNext()
  return <div className="flex flex-col gap-2">
    {entries.length > 0 && <div className="divide-y divide-border">
      {entries.map(([name, value], i) => {
        function replace(key: string, next: T) {
          const copy = entries.slice()
          copy[i] = [key, next]
          change(Object.fromEntries(copy))
        }
        const patch = (updates: Partial<T>) => replace(name, { ...value, ...updates })
        return <fieldset key={i} className="min-w-0 py-3 first:pt-0">
          <div className="flex flex-col gap-2">
            <div className={line}>
              <Input aria-label={title + ' name'} placeholder={title + ' name'} className="w-auto flex-1 basis-32"
                value={taken?.row === i ? taken.name : name} onBlur={() => setTaken(undefined)} onChange={e => {
                  const key = e.target.value
                  setTaken(key !== name && Object.hasOwn(values!, key) ? { row: i, name: key } : undefined)
                  if (!Object.hasOwn(values!, key)) replace(key, value)
                }} />
              <label className="flex min-h-8 items-center gap-1.5"><input type="checkbox" className="m-0" checked={value.Required}
                onChange={e => replace(name, { ...value, Required: e.target.checked })} />Required</label>
              <Button variant="outline" onClick={() => { focusNext(`[data-add="${title}"]`); change(Object.fromEntries(entries.filter((_, n) => n !== i))) }}>Remove {title.toLowerCase()}</Button>
            </div>
            {taken?.row === i
              ? <small role="alert" className="text-destructive">This name is already used.</small>
              : !validID(name) && <small className="text-destructive">Enter a unique identifier.</small>}
            {children?.(value, patch)}
          </div>
        </fieldset>
      })}
    </div>}
    <Button data-add={title} variant="link" className={flush} onClick={() => change({ ...Object.fromEntries(entries),
      [uniqueID(title.toLowerCase(), Object.keys(values ?? {}))]: create() })}>+ Add {title.toLowerCase()}</Button>
  </div>
}

export function Settings({ definition, update }: { definition: Definition; update: (next: Definition) => void }) {
  const description = definition.Description ?? ''
  return <div className="wf-settings flex flex-col gap-3">
    <Label>Workflow name<Input value={definition.Name} onChange={e => update({ ...definition, Name: e.target.value })} /></Label>
    <div className="flex flex-col gap-1">
      <Label>Description<Textarea rows={3} maxLength={500} className="font-sans text-[13px]" value={description}
        onChange={e => update({ ...definition, Description: e.target.value })} /></Label>
      {description.length >= 450 && <small className="self-end">{description.length} of 500 characters</small>}
    </div>
    <section aria-label="Inputs" className="flex flex-col gap-2 border-t border-border pt-3">
      <h3 className="text-[13px]">Inputs</h3>
      <NamedFields<{ Type: string; Required: boolean }> title="Input" values={definition.Inputs} create={() => ({ Type: 'string', Required: true })}
        change={Inputs => update({ ...definition, Inputs })} />
    </section>
    <RepeatSteps definition={definition} update={update} />
  </div>
}

export const PROFILES_CHANGED = 'vela-profiles-changed'
const readProfiles = async () => await ListProfiles() ?? []

function Items({ label, values, change }: { label: string; values: string[] | null; change: (next: string[]) => void }) {
  const root = useRef<HTMLDivElement>(null)
  const focus = useRef<'add' | number | null>(null)
  useEffect(() => {
    if (focus.current === 'add') root.current?.querySelector<HTMLButtonElement>('[data-add-item]')?.focus()
    else if (typeof focus.current === 'number') root.current?.querySelectorAll<HTMLTextAreaElement>('textarea')[focus.current]?.focus()
    focus.current = null
  }, [values?.length])
  return <div ref={root} className="col-span-full flex flex-col gap-2">
    {values?.map((value, i) => <div className={line} key={i}>
      <Label className="flex-1 basis-32">{label} {i + 1}<Textarea rows={1} value={value} onChange={e =>
        change(values.map((item, n) => n === i ? e.target.value : item))} /></Label>
      <Button variant="outline" aria-label={'Remove ' + label + ' ' + (i + 1)} onClick={() => { focus.current = 'add'; change(values.filter((_, n) => n !== i)) }}>Remove</Button>
    </div>)}
    <Button variant="link" className={flush} data-add-item onClick={() => { focus.current = values?.length ?? 0; change([...(values ?? []), '']) }}>+ Add {label.toLowerCase()}</Button>
  </div>
}

function ProfileField({ agent, value, change }: { agent: string; value: string; change: (next: string) => void }) {
  const profiles = useLoad(readProfiles, PROFILES_CHANGED)
  const select = useRef<HTMLSelectElement>(null)
  const options = (profiles.data ?? []).filter(p => p.agent === agent)
  // A workflow may name a profile by name or ID, so the matching option keeps the stored form.
  const stored = options.some(p => p.name === value || p.id === value)
  return <div className="flex min-w-0 flex-col gap-1">
    <Label>Profile<Select ref={select} value={value} onChange={e => change(e.target.value)}>
      <option value="">Project default</option>
      {options.map(p => <option key={p.id} value={p.id === value ? p.id : p.name}>{p.name}</option>)}
      {value && !stored && <option value={value}>{value}{profiles.data && ' (not found)'}</option>}
    </Select></Label>
    {agent === 'agy' && (!value || (profiles.data !== undefined && !stored)) && (
      <small className="text-warning">Choose an Antigravity profile for this step.</small>
    )}
    {profiles.error !== undefined && <LoadFailed {...profiles} name="the agent profiles"
      refresh={() => { select.current?.focus(); profiles.refresh() }} />}
  </div>
}

function SessionField({ definition, index, step, change }: {
  definition: Definition
  index: number
  step: Step
  change: (next?: string) => void
}) {
  const steps = definition.Steps ?? []
  const positions = new Map(steps.map((s, i) => [s.ID, i]))
  const inLoop = Boolean(definition.Loops?.some(loop => {
    const first = positions.get(loop.First)
    const last = positions.get(loop.Last)
    return first !== undefined && last !== undefined && index >= first && index <= last
  }))
  const earlier = steps.slice(0, index).filter(s => !s.Disabled && s.Type === StepType.Agent && s.Agent === step.Agent && s.ID)
  const validValues = new Set(earlier.map(s => s.ID))
  if (inLoop && step.ID) validValues.add(step.ID)
  const value = step.Continue ?? ''
  const unavailable = Boolean(value) && !validValues.has(value)
  return <div className="col-span-full flex min-w-0 flex-col gap-1">
    <Label>Session<Select value={value} onChange={e => change(e.target.value || undefined)}>
      <option value="">Start a new session</option>
      {earlier.map(s => <option key={s.ID} value={s.ID}>Continue {s.ID}</option>)}
      {inLoop && step.ID && <option value={step.ID}>Continue its own round before</option>}
      {unavailable && <option value={value}>{value} (not available)</option>}
    </Select></Label>
    {value && <small>The step knows everything the earlier session has read, whatever its own permissions are.</small>}
  </div>
}

export function Fields({ definition, index, step, patch, file, switchSource, active, workflowID = '' }: {
  definition: Definition
  index: number
  // The saved workflow's ID; without it no project context is suggested.
  workflowID?: string
  step: Step
  patch: (changes: Partial<Step>) => void
  file: boolean
  switchSource: (file: boolean) => void
  active: boolean
}) {
  const agent = step.Type === StepType.Agent
  const source = agent ? OutputSource.FinalResponse : OutputSource.Stdout
  const choiceKey = JSON.stringify([Object.keys(definition.Inputs ?? {}), definition.Loops, definition.Steps?.map(s =>
    [s.ID, s.Type, s.Disabled, Object.entries(s.Outputs ?? {}).map(([name, output]) => [name, output?.Required])])])
  const [choices, setChoices] = useState<{ key: string; index: number; refs?: string[]; error?: unknown }>()
  const [retries, retry] = useState(0)
  const when = useRef<HTMLDivElement>(null)
  const focusNext = useFocusNext()
  useEffect(() => {
    if (!active) { setChoices(undefined); return }
    let current = true
    const timer = setTimeout(() => {
      Promise.resolve().then(() => ConditionReferences(definition, index, workflowID)).then(refs => {
        if (current) setChoices({ key: choiceKey, index, refs: refs ?? [] })
      }, (error: unknown) => { if (current) setChoices({ key: choiceKey, index, error }) })
    }, 250)
    return () => { current = false; clearTimeout(timer) }
  }, [active, choiceKey, index, workflowID, retries])
  const currentChoices = choices?.key === choiceKey && choices.index === index ? choices : undefined
  return <>
    <div className={grid}>
      {agent && <>
        <Label>Agent<Select value={step.Agent} onChange={e => patch({ Agent: e.target.value })}>
          <option value="claude">Claude Code</option><option value="codex">Codex</option><option value="agy">Antigravity</option>
        </Select></Label>
        <ProfileField agent={step.Agent} value={step.Profile} change={Profile => patch({ Profile })} />
        <SessionField definition={definition} index={index} step={step} change={Continue => patch({ Continue })} />
      </>}
      {step.Type === StepType.Command && <Label>Executable<Input className="font-mono text-xs" value={step.Executable}
        onChange={e => patch({ Executable: e.target.value })} /></Label>}
      {step.Type === StepType.Approval && <Label>Target step ID<Input value={step.Target}
        onChange={e => patch({ Target: e.target.value })} /></Label>}
    </div>
    {agent && <div>
      <Label className={toggle}>
        <input type="checkbox" className={box} checked={Boolean(step.Questions)}
          aria-describedby="step-questions-note"
          onChange={e => patch({ Questions: e.target.checked ? true : undefined })} />
        May ask you questions
      </Label>
      <small id="step-questions-note" className={explanation}>The run waits for your answer, up to 30 minutes.</small>
    </div>}
    <div ref={when} className="flex flex-col gap-1 border-y border-border py-4">
      <Conditions conditions={step.When} references={currentChoices?.refs ?? [...new Set(step.When?.map(c => c.Ref).filter(Boolean) ?? [])]}
        approval={step.Type === StepType.Approval} onChange={When => patch({ When })} />
      {currentChoices && !currentChoices.refs && <LoadFailed name="condition references" error={currentChoices.error} refresh={() => {
        // The failure and its button go, so focus moves to the section's own button first.
        when.current?.querySelector<HTMLButtonElement>('section > button')?.focus()
        setChoices(undefined)
        retry(n => n + 1)
      }} />}
    </div>
    {agent && <PromptField key={String(file)} definition={definition} index={index} workflowID={workflowID} file={file}
      switchSource={switchSource} value={file ? step.PromptFile : step.Prompt}
      change={value => patch(file ? { PromptFile: value } : { Prompt: value })} />}
    {step.Type === StepType.Command && <>
      <Items label="Argument" values={step.Args} change={Args => patch({ Args })} />
      <div className="flex flex-col gap-2">
        {step.AcceptedExitCodes?.map((code, i) => <div className={line} key={i}>
          <Label className="flex-1 basis-32">Accepted exit code {i + 1}<Input type="number" min={0} max={255} value={code}
            onChange={e => patch({ AcceptedExitCodes: step.AcceptedExitCodes!.map((c, n) => n === i ? Number(e.target.value) : c) })} /></Label>
          <Button variant="outline" onClick={() => { focusNext('[data-add="code"]'); patch({ AcceptedExitCodes: step.AcceptedExitCodes!.filter((_, n) => n !== i) }) }}>Remove code</Button>
        </div>)}
        <Button data-add="code" variant="link" className={flush} onClick={() => patch({ AcceptedExitCodes: [...step.AcceptedExitCodes ?? [], 0] })}>+ Add accepted exit code</Button>
        {!step.AcceptedExitCodes?.length && <small>Default is 0</small>}
      </div>
    </>}
    {step.Type === StepType.Approval ? <>
      <Label>Action<Input value={step.Action} onChange={e => patch({ Action: e.target.value })} /></Label>
      <Label>Reason<Textarea rows={3} className="font-sans text-[13px]" value={step.Reason} onChange={e => patch({ Reason: e.target.value })} /></Label>
      <Items label="Evidence" values={step.Evidence} change={Evidence => patch({ Evidence })} />
    </> : <div>
      <details className="border-t border-border"><summary className="py-3">Outputs ({Object.keys(step.Outputs ?? {}).length})</summary>
        <div className="pb-3">
          <NamedFields<Output> title="Output" values={step.Outputs} change={Outputs => patch({ Outputs })}
            create={() => ({ Source: source, Filename: '', Path: '', Required: true })}>
            {(out, change) => <div className={grid}>
              <Label>Source<Select value={out.Source} onChange={e => change({ Source: e.target.value as OutputSource, Path: '' })}>
                <option value={source}>{agent ? 'Final response' : 'Standard output'}</option>
                <option value={OutputSource.FinalLine}>Final line</option>
                <option value={OutputSource.File}>Workspace file</option>
              </Select></Label>
              {out.Source === OutputSource.File && <Label>Workspace path<Input className="font-mono text-xs" value={out.Path} onChange={e => change({ Path: e.target.value })} /></Label>}
              <Label>Artifact filename<Input className="font-mono text-xs" value={out.Filename} onChange={e => change({ Filename: e.target.value })} /></Label>
              {out.Source === OutputSource.FinalLine && <small className="col-span-full">The last line of the output must be exactly one of the allowed values.</small>}
              {(out.Source === OutputSource.FinalLine || !!out.Values?.length) && <Items label="Allowed value" values={out.Values ?? null} change={Values => change({ Values })} />}
            </div>}
          </NamedFields>
        </div>
      </details>
      <details className="border-t border-border"><summary className="py-3">Execution settings</summary>
        <div className={grid + ' pb-3'}>
          <Label>Timeout (seconds)<Input type="number" min={0} step="any" placeholder="Default" value={step.Timeout / 1e9 || ''}
            onChange={e => patch({ Timeout: Math.round(Number(e.target.value) * 1e9) })} /></Label>
          <Label>Maximum attempts<Input type="number" min={1} placeholder="Default" value={step.Retry?.MaxAttempts ?? ''}
            onChange={e => patch({ Retry: e.target.value ? { MaxAttempts: Number(e.target.value) } : null })} /></Label>
        </div>
      </details>
    </div>}
  </>
}
