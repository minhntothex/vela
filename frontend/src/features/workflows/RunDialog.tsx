import { useEffect, useRef, useState } from 'react'
import * as api from '../../bindings/github.com/minhntothex/vela/internal/app/management'
import * as runs from '../../bindings/github.com/minhntothex/vela/internal/app/runs'
import type { Review, RunPreview, RunResult, StepCapabilities, StepCondition, Workflow } from '../../bindings/github.com/minhntothex/vela/internal/app/models'
import type { Profile } from '../../bindings/github.com/minhntothex/vela/internal/storage/models'
import { AGENTS, LEVELS, SWITCHES, type Switch } from '../capabilities'
import { BypassWarning, describeTests } from './ConditionNotes'
import { StepType } from './definition'
import { longestTime, previewRows } from './loopPreview'
import { safeBackendReason } from './safeBackendReason'
import { StepModels, type ModelChoices } from './StepModels'
import './run.css'

function Scope({ review }: { review: Review }) {
  return <>
    <h3>Project context</h3>
    <dl>
      <dt>Workspace</dt><dd>{review.workspace}</dd>
      {Object.entries(review.project.contextFiles ?? {}).map(([key, path]) =>
        <div key={key}><dt>{key}</dt><dd>{path}</dd></div>)}
    </dl>
    <h3>Workflow review</h3>
    <p>Check each command, prompt and file reference. Commands can change local files. Agents may send prompts to their provider.</p>
    {review.workflow.definition.Steps?.map((step, i) => <section key={step.ID}>
      <strong>{i + 1}. {step.ID}</strong> · {step.Agent || step.Type} {step.Profile} {step.Disabled && ' · Disabled'}
      {step.PromptFile && <pre>Prompt file · {step.PromptFile}</pre>}
      {step.Prompt && <pre>{step.Prompt}</pre>}
      {step.Executable && <pre>{JSON.stringify([step.Executable, ...step.Args ?? []])}</pre>}
      {step.Action && <pre>{step.Action} → {step.Target}{'\n'}{step.Reason}{'\n'}{step.Evidence?.join(', ')}</pre>}
      {Object.entries(step.Outputs ?? {}).map(([name, out]) => <pre key={name}>{name} · {out?.Path || out?.Source} → {out?.Filename}</pre>)}
    </section>)}
  </>
}

const OUTLOOKS: Record<string, string> = { run: 'Condition met', may_skip: 'May be skipped', skip: 'Will be skipped' }

// The outcome can depend on any of the tests, so none is reported as failed.
// later marks a round that its loop can also leave out.
function ConditionLine({ item, later }: { item: StepCondition; later?: boolean }) {
  return <div className="condition-line">{OUTLOOKS[item.outcome] ?? item.outcome} · Depends on {describeTests(item.tests)}
    {later && item.outcome === 'may_skip' && ', or not needed if a round passes'}</div>
}

// What the loops of this run can cost at most.
function LoopSummary({ preview }: { preview: RunPreview }) {
  const untimed = preview.untimedSteps ?? []
  const longest = longestTime(preview.longestSeconds ?? 0)
  return <section aria-label="Loops">
    {preview.loops!.map(loop => <div key={loop.id}>
      <strong>Loop {loop.id}</strong> · {loop.first} to {loop.last} · up to {loop.rounds} rounds
    </div>)}
    <p>A loop stops at the first round that passes. If its rounds are used up, the run pauses for you to continue with the last result or cancel.</p>
    <p>Upper bounds. Pauses and manual retries are not counted.</p>
    <dl>
      <dt>Agent turns</dt><dd>At most {preview.maxAgentTurns ?? 0}</dd>
      <dt>Longest time</dt><dd>{untimed.length
        ? `No fixed maximum. No timeout on ${untimed.join(', ')}; the rest takes at most ${longest}.`
        : `At most ${longest}`}</dd>
      <dt>Edits files without asking</dt><dd>{preview.editsWithoutAsking?.join(', ') || 'No step'}</dd>
    </dl>
  </section>
}

const TOOLS: Record<string, string> = {
  'read-only': 'No built-in tools',
  'read-files': 'Reads and searches workspace files without asking',
  'workspace-write': 'Read and edit tools',
  'run-commands': 'Read, edit and command tools',
}

// What an agent step may do and load. Its notes are listed once for the run.
function Capabilities({ value }: { value: StepCapabilities }) {
  const writes = value.level === 'workspace-write' || value.level === 'run-commands'
  const tools = value.agent === 'claude'
    && [TOOLS[value.level], writes && !value.editWithoutAsking && 'asks before writing'].filter(Boolean).join(', ')
  const loads = (Object.keys(SWITCHES) as Switch[]).filter(name => value[name]).map(name => SWITCHES[name])
  return <>
    {tools && <div>{tools}</div>}
    {loads.length > 0 && <div>Also loads: {loads.join(', ')}</div>}
    <div>Model: {value.model || 'CLI default'} · Effort: {value.effort || 'CLI default'}
      {value.changedForRun && ' · Chosen for this run'}</div>
    {value.editWithoutAsking && <div className="condition-line">
      Edits files without asking. Later command steps run the edited code with your account's access.</div>}
  </>
}

function Preview({ preview, acknowledged, onAcknowledge }:
  { preview: RunPreview; acknowledged: boolean; onAcknowledge: (checked: boolean) => void }) {
  // Approval gates have conditions but no preview row.
  const gates = (preview.conditions ?? []).filter(item => !preview.steps?.some(step => step.id === item.stepId))
  const notes = [...new Set(preview.steps?.flatMap(step => step.capabilities?.notes ?? []))]
  return <>
    <h3>Run preview</h3>
    <p>{preview.workspace}</p>
    <BypassWarning bypasses={preview.bypasses}>
      <label><input type="checkbox" checked={acknowledged} onChange={e => onAcknowledge(e.target.checked)} />
        {' '}I understand that these approvals can be bypassed</label>
    </BypassWarning>
    {preview.loops?.length ? <LoopSummary preview={preview} /> : null}
    {notes.length > 0 && <section aria-label="Agent notes">
      <h4>Notes for the agent steps</h4>
      <ul>{notes.map(note => <li key={note}>{note}</li>)}</ul>
    </section>}
    {gates.map(item => <section key={item.stepId}>
      <strong>{item.stepId}</strong> · Approval
      <ConditionLine item={item} />
    </section>)}
    {previewRows(preview).map(({ title, step, condition }) => <section key={step.id}>
      <strong>{title}</strong> · {step.capabilities ? <>
        {AGENTS[step.capabilities.agent] ?? step.capabilities.agent} · {LEVELS[step.capabilities.level] ?? step.capabilities.level}
        {step.profile && ` · Profile: ${step.profile}`}
        <Capabilities value={step.capabilities} />
      </> : <>{step.policy} {step.profile}</>}
      {condition && <ConditionLine item={condition} later={(step.round ?? 0) > 1} />}
      {step.advisory && <div className="condition-line">Note: {step.advisory}</div>}
      {/* A step that was not checked has no executable. */}
      {!step.executable ? <p>Command not checked.</p> : <>
        <pre>{step.executable}</pre>
        {step.pending?.length ? <small className="pending">Pending outputs · {step.pending.join(', ')}</small> : null}
        {(step.prompt || step.args) && <pre>{step.prompt || JSON.stringify(step.args)}</pre>}
      </>}
    </section>)}
  </>
}

export function RunDialog({ workflow, close, onStarted }: { workflow: Workflow; close: () => void; onStarted?: (runId: string) => void }) {
  const dialog = useRef<HTMLDialogElement>(null)
  const scroll = useRef<HTMLDivElement>(null)
  const mounted = useRef(true)
  const [review, setReview] = useState<Review>()
  // null when they could not be loaded.
  const [profiles, setProfiles] = useState<Profile[] | null>()
  const [choices, setChoices] = useState<ModelChoices>({})
  const [inputs, setInputs] = useState<Record<string, string>>(() =>
    Object.fromEntries(Object.keys(workflow.definition.Inputs ?? {}).map(name => [name, ''])))
  const [preview, setPreview] = useState<RunPreview>()
  const [result, setResult] = useState<RunResult>()
  const [busy, setBusy] = useState(false)
  const [running, setRunning] = useState(false)
  const [cancelling, setCancelling] = useState(false)
  const [error, setError] = useState('')
  const missing = Object.entries(workflow.definition.Inputs ?? {}).some(([name, input]) => input?.Required && !inputs[name].trim())
  // Tied to the preview object, so any new preview needs a new acknowledgement.
  const [acknowledged, setAcknowledged] = useState<RunPreview>()
  const blocked = Boolean(preview?.bypasses?.length) && acknowledged !== preview
  const agentSteps = (review?.workflow.definition.Steps ?? []).filter(step => step.Type === StepType.Agent && !step.Disabled)

  useEffect(() => {
    mounted.current = true
    const el = dialog.current!
    if (el.showModal) el.showModal()
    else el.open = true
    let current = true
    async function load() {
      const project = await api.ActiveProject()
      if (!project) throw new Error('Select a project before previewing a run.')
      const value = await api.ReviewWorkflow(project, workflow.id)
      if (value.project.id !== project) throw new Error('The active project changed. Reopen the run dialog.')
      if (value.workflow.id !== workflow.id || value.workflow.versionId !== workflow.versionId) throw new Error('The workflow version changed. Reopen the saved workflow.')
      if (current) setReview(value)
    }
    load().catch(err => { if (current) setError(safeBackendReason(err) ?? 'Select a project, check its files and reopen the saved workflow.') })
    // Only the model and effort controls need the profiles.
    api.ListProfiles().then(list => { if (current) setProfiles(list ?? []) }, () => { if (current) setProfiles(null) })
    return () => { current = false; mounted.current = false; el.close?.() }
  }, [workflow])
  useEffect(() => { if (scroll.current) scroll.current.scrollTop = 0 }, [preview, result, running])

  function dismiss() {
    if (running || busy) return
    if (preview && !result) void runs.CancelRun(preview.token).catch(() => {})
    close()
  }
  async function prepare() {
    if (!review || missing || busy) return
    // An empty custom model ID would otherwise mean the CLI default.
    const unfinished = [...scroll.current?.querySelectorAll<HTMLInputElement>('input[name="model"]') ?? []]
      .find(input => !input.checkValidity())
    if (unfinished) {
      unfinished.closest('details')!.open = true
      unfinished.focus()
      setError('Enter a model ID or alias without spaces or leading flags.')
      return
    }
    setBusy(true)
    setError('')
    try {
      const project = await api.ActiveProject()
      if (project !== review.project.id) throw new Error('The active project changed. Reopen the run dialog.')
      if (!review.trusted) {
        await api.ConfirmWorkflow(project, workflow.id, workflow.versionId, review.digest)
        setReview({ ...review, trusted: true })
      }
      const next = await runs.PreviewRun({ projectId: project, workflowId: workflow.id,
        versionId: workflow.versionId, digest: review.digest, inputs,
        modelChoices: Object.keys(choices).length ? choices : undefined })
      if (!next.token || next.workspace !== review.workspace) throw new Error()
      setPreview(next)
    } catch (err) {
      const reason = safeBackendReason(err)
      setError(reason ?? 'Preview unavailable. Reopen the workflow and try again.')
    } finally { setBusy(false) }
  }
  async function start() {
    if (!preview || running || blocked) return
    setRunning(true)
    setError('')
    setCancelling(false)
    try {
      const res = await runs.StartRun(preview.token)
      if (!mounted.current) return
      if (res.id && !res.cleanupUncertain && onStarted) {
        close()
        onStarted(res.id)
        return
      }
      setResult(res)
    } catch (err) {
      if (!mounted.current) return
      setPreview(undefined)
      const reason = safeBackendReason(err)
      setError(reason ?? 'Start was cancelled or could not be confirmed. Check the workspace and run state before trying again.')
    } finally {
      if (mounted.current) setRunning(false)
    }
  }
  async function cancel() {
    if (!preview || cancelling) return
    setCancelling(true)
    try { await runs.CancelRun(preview.token) }
    catch { setError('Cancellation could not be confirmed. Wait for the run result.'); setCancelling(false) }
  }

  return <dialog ref={dialog} className="wf-run" aria-labelledby="run-title"
    onKeyDown={event => event.stopPropagation()} onCancel={event => { event.preventDefault(); dismiss() }}>
    <div className="wf-run-title"><small>{review?.project.name || 'Selected project'}</small><h2 id="run-title">{workflow.definition.Name}</h2></div>
    {/* A long preview may hold nothing that takes focus, so the keyboard scrolls the area itself. */}
    <div className="scroll" ref={scroll}
      {...(preview && !result && !running && { role: 'region', 'aria-label': 'Run preview steps', tabIndex: 0 })}>
      {result ? <>
        <h3>{result.cleanupUncertain ? 'Cleanup unverified' : result.status === 'awaiting_approval' ? 'Awaiting approval' : 'Run ' + result.status}</h3>
        <p>Run {result.id} {result.step && ' · Step ' + result.step}</p>
        {result.cleanupUncertain && <p>The workspace is reserved until cleanup can be verified.</p>}
      </> : running ? <p aria-live="polite">{cancelling ? 'Waiting for cleanup…' : 'Confirming and starting run…'}</p>
        : preview ? <Preview preview={preview} acknowledged={acknowledged === preview}
          onAcknowledge={checked => setAcknowledged(checked ? preview : undefined)} /> : review ? <>
          <h3>Run inputs</h3>
          <p>Use nonsecret values. Vela stores them with this run.</p>
          {missing && <p>Fill in every required run input.</p>}
          {Object.keys(inputs).map(name => <label key={name}>{name}{workflow.definition.Inputs?.[name]?.Required && ' · Required'}
            <textarea aria-label={name} required={workflow.definition.Inputs?.[name]?.Required} disabled={busy} rows={2}
              value={inputs[name]} onChange={e => setInputs({ ...inputs, [name]: e.target.value })} /></label>)}
          {agentSteps.length > 0 && profiles !== undefined && <StepModels steps={agentSteps} project={review.project}
            profiles={profiles} choices={choices} disabled={busy} onChange={setChoices} />}
          <Scope review={review} />
        </> : !error && <p>Checking project and workflow…</p>}
    </div>
    {error && <p role="alert">{error}</p>}
    <div className="wf-run-actions">
      {running ? <button className="link" disabled={cancelling} onClick={cancel}>Cancel run</button> : <>
        <button disabled={busy} onClick={dismiss}>{result ? 'Done' : 'Close'}</button>
        {!result && preview && <button onClick={() => {
          void runs.CancelRun(preview.token).catch(() => {})
          setPreview(undefined)
        }}>{agentSteps.length ? 'Edit inputs and models' : 'Edit inputs'}</button>}
        {!result && review && (preview
          ? <>
            {blocked && <small id="run-blocked">Acknowledge the approval warning to start.</small>}
            <button className="action" disabled={blocked} aria-describedby={blocked ? 'run-blocked' : undefined} onClick={start}>Start run</button>
          </>
          : <button className="action" disabled={busy || missing} onClick={prepare}>
            {review.trusted ? 'Preview run' : 'Trust this version and preview'}
          </button>)}
      </>}
    </div>
  </dialog>
}
