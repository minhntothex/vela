import { useEffect, useRef, useState, type ReactNode } from 'react'
import { ConditionReferences, ListProfiles } from '../../bindings/github.com/minhntothex/vela/internal/app/management'
import type { Profile } from '../../bindings/github.com/minhntothex/vela/internal/storage/models'
import { Button } from '../../components/ui/button'
import { Input } from '../../components/ui/input'
import { Label } from '../../components/ui/label'
import { Select } from '../../components/ui/select'
import { Textarea } from '../../components/ui/textarea'
import { OutputSource, StepType, uniqueID, validID, type Definition, type Step, type Output } from './definition'
import { PromptField } from './PromptField'
import { Conditions } from './Conditions'
import { loopProblem, RepeatSteps } from './RepeatSteps'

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
  return <div className="flex flex-col gap-2">
    {entries.map(([name, value], i) => {
      function replace(key: string, next: T) {
        const copy = entries.slice()
        copy[i] = [key, next]
        change(Object.fromEntries(copy))
      }
      const patch = (updates: Partial<T>) => replace(name, { ...value, ...updates })
      return <fieldset key={i} className="min-w-0 rounded-md border border-border p-3">
        <div className="flex flex-col gap-2">
          <div className={line}>
            <Label className="flex-1 basis-32">{title} name<Input value={name} onChange={e => {
              const key = e.target.value
              if (!Object.hasOwn(values!, key)) replace(key, value)
            }} /></Label>
            <label className="flex min-h-[30px] items-center gap-1.5"><input type="checkbox" className="m-0" checked={value.Required}
              onChange={e => replace(name, { ...value, Required: e.target.checked })} />Required</label>
            <Button variant="outline" onClick={() => change(Object.fromEntries(entries.filter((_, n) => n !== i)))}>Remove {title.toLowerCase()}</Button>
          </div>
          {!validID(name) && <small className="text-destructive">Enter a unique identifier.</small>}
          {children?.(value, patch)}
        </div>
      </fieldset>
    })}
    <Button variant="link" className="self-start" onClick={() => change({ ...Object.fromEntries(entries),
      [uniqueID(title.toLowerCase(), Object.keys(values ?? {}))]: create() })}>+ Add {title.toLowerCase()}</Button>
  </div>
}

export function Settings({ definition, update }: { definition: Definition; update: (next: Definition) => void }) {
  return <details className="wf-settings border-b border-border">
    <summary className="py-3">Workflow settings{definition.Loops?.some(loop => loopProblem(loop, definition.Steps ?? [])) &&
      <small className="text-destructive"> · Repeat steps needs fixing</small>}</summary>
    <div className="flex flex-col gap-3 pb-4">
      <Label>Workflow name<Input value={definition.Name} onChange={e => update({ ...definition, Name: e.target.value })} /></Label>
      <NamedFields<{ Type: string; Required: boolean }> title="Input" values={definition.Inputs} create={() => ({ Type: 'string', Required: true })}
        change={Inputs => update({ ...definition, Inputs })} />
      <RepeatSteps definition={definition} update={update} />
    </div>
  </details>
}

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
    <Button variant="link" className="self-start" data-add-item onClick={() => { focus.current = values?.length ?? 0; change([...(values ?? []), '']) }}>+ Add {label.toLowerCase()}</Button>
  </div>
}

export const PROFILES_CHANGED = 'vela-profiles-changed'

function ProfileField({ agent, value, change }: { agent: string; value: string; change: (next: string) => void }) {
  const [profiles, set] = useState<Profile[]>()
  useEffect(() => {
    let current = true
    const load = () => ListProfiles().then(v => { if (current) set(v ?? []) }, () => { if (current) set(undefined) })
    load()
    window.addEventListener(PROFILES_CHANGED, load)
    return () => { current = false; window.removeEventListener(PROFILES_CHANGED, load) }
  }, [])
  const options = (profiles ?? []).filter(p => p.agent === agent)
  // A workflow may name a profile by name or ID, so the matching option keeps the stored form.
  const stored = options.some(p => p.name === value || p.id === value)
  return <Label>Profile<Select value={value} onChange={e => change(e.target.value)}>
    <option value="">Project default</option>
    {options.map(p => <option key={p.id} value={p.id === value ? p.id : p.name}>{p.name}</option>)}
    {value && !stored && <option value={value}>{value}{profiles && ' (not found)'}</option>}
  </Select></Label>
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
  const [choices, setChoices] = useState<{ key: string; index: number; refs?: string[] }>()
  useEffect(() => {
    if (!active) { setChoices(undefined); return }
    let current = true
    const timer = setTimeout(() => {
      Promise.resolve().then(() => ConditionReferences(definition, index, workflowID)).then(refs => {
        if (current) setChoices({ key: choiceKey, index, refs: refs ?? [] })
      }, () => { if (current) setChoices({ key: choiceKey, index }) })
    }, 250)
    return () => { current = false; clearTimeout(timer) }
  }, [active, choiceKey, index, workflowID])
  const currentChoices = choices?.key === choiceKey && choices.index === index ? choices : undefined
  return <>
    <div className={grid}>
      <Label>Step ID<Input value={step.ID} onChange={e => patch({ ID: e.target.value })} /></Label>
      {agent && <>
        <Label>Agent<Select value={step.Agent} onChange={e => patch({ Agent: e.target.value })}>
          <option value="claude">Claude Code</option><option value="codex">Codex</option>
        </Select></Label>
        <ProfileField agent={step.Agent} value={step.Profile} change={Profile => patch({ Profile })} />
      </>}
      {step.Type === StepType.Command && <Label>Executable<Input className="font-mono text-xs" value={step.Executable}
        onChange={e => patch({ Executable: e.target.value })} /></Label>}
      {step.Type === StepType.Approval && <Label>Target step ID<Input value={step.Target}
        onChange={e => patch({ Target: e.target.value })} /></Label>}
    </div>
    <div className="flex flex-col gap-1">
      <Conditions conditions={step.When} references={currentChoices?.refs ?? [...new Set(step.When?.map(c => c.Ref).filter(Boolean) ?? [])]}
        approval={step.Type === StepType.Approval} onChange={When => patch({ When })} />
      {currentChoices && !currentChoices.refs && <small>Could not load condition references. Try editing again.</small>}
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
          <Button variant="outline" onClick={() => patch({ AcceptedExitCodes: step.AcceptedExitCodes!.filter((_, n) => n !== i) })}>Remove code</Button>
        </div>)}
        <Button variant="link" className="self-start" onClick={() => patch({ AcceptedExitCodes: [...step.AcceptedExitCodes ?? [], 0] })}>+ Add accepted exit code</Button>
        {!step.AcceptedExitCodes?.length && <small>Default is 0</small>}
      </div>
    </>}
    {step.Type === StepType.Approval ? <>
      <Label>Action<Input value={step.Action} onChange={e => patch({ Action: e.target.value })} /></Label>
      <Label>Reason<Textarea rows={3} value={step.Reason} onChange={e => patch({ Reason: e.target.value })} /></Label>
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
