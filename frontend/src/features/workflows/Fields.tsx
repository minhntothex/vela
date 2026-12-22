import { useEffect, useRef, useState, type ReactNode } from 'react'
import { ConditionReferences, ListProfiles } from '../../bindings/github.com/minhntothex/vela/internal/app/management'
import type { Profile } from '../../bindings/github.com/minhntothex/vela/internal/storage/models'
import { OutputSource, StepType, uniqueID, validID, type Definition, type Step, type Output } from './definition'
import { PromptField } from './PromptField'
import { Conditions } from './Conditions'
import { loopProblem, RepeatSteps } from './RepeatSteps'

function NamedFields<T extends { Required: boolean }>({ title, values, create, change, children }: {
  title: string
  values: Record<string, T | undefined> | null
  create: () => T
  change: (entries: Record<string, T>) => void
  children?: (value: T, patch: (updates: Partial<T>) => void) => ReactNode
}) {
  const entries = Object.entries(values ?? {}) as [string, T][]
  return <>
    {entries.map(([name, value], i) => {
      function replace(key: string, next: T) {
        const copy = entries.slice()
        copy[i] = [key, next]
        change(Object.fromEntries(copy))
      }
      const patch = (updates: Partial<T>) => replace(name, { ...value, ...updates })
      return <fieldset key={i}>
        <div className="wf-line">
          <label>{title} name<input value={name} onChange={e => {
            const key = e.target.value
            if (!Object.hasOwn(values!, key)) replace(key, value)
          }} /></label>
          <label className="wf-check"><input type="checkbox" checked={value.Required}
            onChange={e => replace(name, { ...value, Required: e.target.checked })} />Required</label>
          <button onClick={() => change(Object.fromEntries(entries.filter((_, n) => n !== i)))}>Remove {title.toLowerCase()}</button>
        </div>
        {!validID(name) && <small className="Failed">Enter a unique identifier.</small>}
        {children?.(value, patch)}
      </fieldset>
    })}
    <button className="link" onClick={() => change({ ...Object.fromEntries(entries),
      [uniqueID(title.toLowerCase(), Object.keys(values ?? {}))]: create() })}>+ Add {title.toLowerCase()}</button>
  </>
}

export function Settings({ definition, update }: { definition: Definition; update: (next: Definition) => void }) {
  return <details className="wf-settings">
    <summary>Workflow settings{definition.Loops?.some(loop => loopProblem(loop, definition.Steps ?? [])) &&
      <small className="Failed"> · Repeat steps needs fixing</small>}</summary>
    <label>Workflow name<input value={definition.Name} onChange={e => update({ ...definition, Name: e.target.value })} /></label>
    <NamedFields<{ Type: string; Required: boolean }> title="Input" values={definition.Inputs} create={() => ({ Type: 'string', Required: true })}
      change={Inputs => update({ ...definition, Inputs })} />
    <RepeatSteps definition={definition} update={update} />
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
  return <div ref={root}>
    {values?.map((value, i) => <div className="wf-line" key={i}>
      <label>{label} {i + 1}<textarea rows={1} value={value} onChange={e =>
        change(values.map((item, n) => n === i ? e.target.value : item))} /></label>
      <button aria-label={'Remove ' + label + ' ' + (i + 1)} onClick={() => { focus.current = 'add'; change(values.filter((_, n) => n !== i)) }}>Remove</button>
    </div>)}
    <button className="link" data-add-item onClick={() => { focus.current = values?.length ?? 0; change([...(values ?? []), '']) }}>+ Add {label.toLowerCase()}</button>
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
  return <label>Profile<select value={value} onChange={e => change(e.target.value)}>
    <option value="">Project default</option>
    {options.map(p => <option key={p.id} value={p.id === value ? p.id : p.name}>{p.name}</option>)}
    {value && !stored && <option value={value}>{value}{profiles && ' (not found)'}</option>}
  </select></label>
}

export function Fields({ definition, index, step, patch, file, switchSource, active }: {
  definition: Definition
  index: number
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
      Promise.resolve().then(() => ConditionReferences(definition, index)).then(refs => {
        if (current) setChoices({ key: choiceKey, index, refs: refs ?? [] })
      }, () => { if (current) setChoices({ key: choiceKey, index }) })
    }, 250)
    return () => { current = false; clearTimeout(timer) }
  }, [active, choiceKey, index])
  const currentChoices = choices?.key === choiceKey && choices.index === index ? choices : undefined
  return <>
    <div className="fields">
      <label>Step ID<input value={step.ID} onChange={e => patch({ ID: e.target.value })} /></label>
      {agent && <>
        <label>Agent<select value={step.Agent} onChange={e => patch({ Agent: e.target.value })}>
          <option value="claude">Claude Code</option><option value="codex">Codex</option>
        </select></label>
        <ProfileField agent={step.Agent} value={step.Profile} change={Profile => patch({ Profile })} />
      </>}
      {step.Type === StepType.Command && <label>Executable<input value={step.Executable}
        onChange={e => patch({ Executable: e.target.value })} /></label>}
      {step.Type === StepType.Approval && <label>Target step ID<input value={step.Target}
        onChange={e => patch({ Target: e.target.value })} /></label>}
    </div>
    <div className="wf-conditions">
      <Conditions conditions={step.When} references={currentChoices?.refs ?? [...new Set(step.When?.map(c => c.Ref).filter(Boolean) ?? [])]}
        approval={step.Type === StepType.Approval} onChange={When => patch({ When })} />
      {currentChoices && !currentChoices.refs && <small>Could not load condition references. Try editing again.</small>}
    </div>
    {agent && <PromptField key={String(file)} definition={definition} index={index} file={file}
      switchSource={switchSource} value={file ? step.PromptFile : step.Prompt}
      change={value => patch(file ? { PromptFile: value } : { Prompt: value })} />}
    {step.Type === StepType.Command && <>
      <Items label="Argument" values={step.Args} change={Args => patch({ Args })} />
      {step.AcceptedExitCodes?.map((code, i) => <div className="wf-line" key={i}>
        <label>Accepted exit code {i + 1}<input type="number" min={0} max={255} value={code}
          onChange={e => patch({ AcceptedExitCodes: step.AcceptedExitCodes!.map((c, n) => n === i ? Number(e.target.value) : c) })} /></label>
        <button onClick={() => patch({ AcceptedExitCodes: step.AcceptedExitCodes!.filter((_, n) => n !== i) })}>Remove code</button>
      </div>)}
      <button className="link" onClick={() => patch({ AcceptedExitCodes: [...step.AcceptedExitCodes ?? [], 0] })}>+ Add accepted exit code</button>
      {!step.AcceptedExitCodes?.length && <small>Default is 0</small>}
    </>}
    {step.Type === StepType.Approval ? <>
      <label>Action<input value={step.Action} onChange={e => patch({ Action: e.target.value })} /></label>
      <label>Reason<textarea rows={3} value={step.Reason} onChange={e => patch({ Reason: e.target.value })} /></label>
      <Items label="Evidence" values={step.Evidence} change={Evidence => patch({ Evidence })} />
    </> : <>
      <details><summary>Outputs ({Object.keys(step.Outputs ?? {}).length})</summary>
        <NamedFields<Output> title="Output" values={step.Outputs} change={Outputs => patch({ Outputs })}
          create={() => ({ Source: source, Filename: '', Path: '', Required: true })}>
          {(out, change) => <div className="fields">
            <label>Source<select value={out.Source} onChange={e => change({ Source: e.target.value as OutputSource, Path: '' })}>
              <option value={source}>{agent ? 'Final response' : 'Standard output'}</option>
              <option value={OutputSource.FinalLine}>Final line</option>
              <option value={OutputSource.File}>Workspace file</option>
            </select></label>
            {out.Source === OutputSource.File && <label>Workspace path<input value={out.Path} onChange={e => change({ Path: e.target.value })} /></label>}
            <label>Artifact filename<input value={out.Filename} onChange={e => change({ Filename: e.target.value })} /></label>
            {out.Source === OutputSource.FinalLine && <small>The last line of the output must be exactly one of the allowed values.</small>}
            {(out.Source === OutputSource.FinalLine || !!out.Values?.length) && <Items label="Allowed value" values={out.Values ?? null} change={Values => change({ Values })} />}
          </div>}
        </NamedFields>
      </details>
      <details><summary>Execution settings</summary>
        <div className="fields">
          <label>Timeout (seconds)<input type="number" min={0} step="any" placeholder="Default" value={step.Timeout / 1e9 || ''}
            onChange={e => patch({ Timeout: Math.round(Number(e.target.value) * 1e9) })} /></label>
          <label>Maximum attempts<input type="number" min={1} placeholder="Default" value={step.Retry?.MaxAttempts ?? ''}
            onChange={e => patch({ Retry: e.target.value ? { MaxAttempts: Number(e.target.value) } : null })} /></label>
        </div>
      </details>
    </>}
  </>
}
