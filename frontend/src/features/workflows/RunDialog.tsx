import { useCallback, useEffect, useRef, useState } from 'react'
import * as api from '../../bindings/github.com/minhntothex/vela/internal/app/management'
import * as runs from '../../bindings/github.com/minhntothex/vela/internal/app/runs'
import type { Review, RunPreview, RunResult, StepCapabilities, StepCondition, Workflow, WorktreePreview } from '../../bindings/github.com/minhntothex/vela/internal/app/models'
import type { Profile } from '../../bindings/github.com/minhntothex/vela/internal/storage/models'
import { LoadState, useLoad } from '../../components/LoadState'
import { useFocusNext } from '../../components/navigation'
import { Notice } from '../../components/Notice'
import { ProjectIcon } from '../../components/ProjectIcon'
import { Skeleton } from '../../components/Skeleton'
import { Button } from '../../components/ui/button'
import { Label } from '../../components/ui/label'
import { Textarea } from '../../components/ui/textarea'
import { AGENTS, LEVELS, SWITCHES, type Switch } from '../capabilities'
import { AUTO_RESUME_NOTICE, box, explanation, toggle } from '../shared'
import { BypassWarning, describeTests } from './ConditionNotes'
import { StepType } from './definition'
import { longestTime, previewRows } from './loopPreview'
import { safeBackendReason } from './safeBackendReason'
import { StepModels, type ModelChoices } from './StepModels'

const heading = 'mt-5 mb-1.5 text-[13px] first:mt-0'
const note = 'm-0 mb-2 text-xs text-muted-foreground'
const row = 'border-t border-border py-3'
const facts = 'grid grid-cols-[minmax(90px,35%)_minmax(0,1fr)] gap-x-4 gap-y-1.5 text-xs'
// A `pre` is mono, for commands, paths and prompts; the words of an approval add font-sans.
const block = 'mt-1.5 rounded-md bg-muted p-2.5 text-xs'
const prose = block + ' font-sans'

function Scope({ review }: { review: Review }) {
  return <>
    <h3 className={heading}>Project context</h3>
    <dl className={facts + ' ' + row}>
      <dt className="text-muted-foreground">Workspace</dt><dd className="font-mono">{review.workspace}</dd>
      {Object.entries(review.project.contextFiles ?? {}).map(([key, path]) =>
        <div key={key} className="contents"><dt className="text-muted-foreground">{key}</dt><dd className="font-mono">{path}</dd></div>)}
    </dl>
    <h3 className={heading}>Workflow review</h3>
    <p className={note}>Check each command, prompt and file reference. Commands can change local files. Agents may send prompts to their provider.</p>
    {review.workflow.definition.Steps?.map((step, i) => <section key={step.ID} className={row}>
      <strong>{i + 1}. {step.ID}</strong> · {step.Agent || step.Type} {step.Profile} {step.Disabled && ' · Disabled'}
      {step.PromptFile && <pre className={block}>Prompt file · {step.PromptFile}</pre>}
      {step.Prompt && <pre className={block}>{step.Prompt}</pre>}
      {step.Executable && <pre className={block}>{JSON.stringify([step.Executable, ...step.Args ?? []])}</pre>}
      {step.Action && <pre className={prose}>{step.Action} → {step.Target}{'\n'}{step.Reason}{'\n'}{step.Evidence?.join(', ')}</pre>}
      {Object.entries(step.Outputs ?? {}).map(([name, out]) => <pre key={name} className={block}>{name} · {out?.Path || out?.Source} → {out?.Filename}</pre>)}
    </section>)}
  </>
}

const OUTLOOKS: Record<string, string> = { run: 'Condition met', may_skip: 'May be skipped', skip: 'Will be skipped' }

// The outcome can depend on any of the tests, so none is reported as failed.
// later marks a round that its loop can also leave out.
function ConditionLine({ item, later }: { item: StepCondition; later?: boolean }) {
  return <div className="condition-line mt-1.5 font-medium">{OUTLOOKS[item.outcome] ?? item.outcome} · Depends on {describeTests(item.tests)}
    {later && item.outcome === 'may_skip' && ', or not needed if a round passes'}</div>
}

// What the loops of this run can cost at most.
function LoopSummary({ preview }: { preview: RunPreview }) {
  const untimed = preview.untimedSteps ?? []
  const longest = longestTime(preview.longestSeconds ?? 0)
  return <section aria-label="Loops" className={row}>
    {preview.loops!.map(loop => <div key={loop.id}>
      <strong>Loop {loop.id}</strong> · {loop.first} to {loop.last} · up to {loop.rounds} rounds
    </div>)}
    <p className={note + ' mt-2'}>A loop stops at the first round that passes. If its rounds are used up, the run pauses for you to continue with the last result or cancel.</p>
    <p className={note}>Upper bounds. Pauses and manual retries are not counted.</p>
    <dl className={facts + ' pt-2.5 pb-5'}>
      <dt className="text-muted-foreground">Agent turns</dt><dd>At most {preview.maxAgentTurns ?? 0}</dd>
      <dt className="text-muted-foreground">Longest time</dt><dd>{untimed.length
        ? `No fixed maximum. No timeout on ${untimed.join(', ')}; the rest takes at most ${longest}.`
        : `At most ${longest}`}</dd>
      <dt className="text-muted-foreground">Edits files without asking</dt><dd>{preview.editsWithoutAsking?.join(', ') || 'No step'}</dd>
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
  const loads = (Object.keys(SWITCHES) as Switch[]).filter(name => value[name])
    // Names come from configuration files, so each is quoted. Without a list every server loads.
    .map(name => SWITCHES[name] + (name === 'mcpServers' && value.mcpServerNames ? ` (${value.mcpServerNames.map(server => JSON.stringify(server)).join(', ')})` : ''))
  return <>
    {tools && <div>{tools}</div>}
    {loads.length > 0 && <div>Also loads: {loads.join(', ')}</div>}
    <div>Model: {value.model || 'CLI default'} · Effort: {value.effort || 'CLI default'}
      {value.changedForRun && ' · Chosen for this run'}</div>
    {value.editWithoutAsking && <div className="condition-line mt-1.5 font-medium text-warning">
      Edits files without asking. Later command steps run the edited code with your account's access.</div>}
  </>
}

function WorktreeSection({ worktree }: { worktree: WorktreePreview }) {
  const lacks: string[] = []
  if (worktree.changes === 1) lacks.push('1 uncommitted change')
  else if ((worktree.changes ?? 0) > 1) lacks.push(`${worktree.changes} uncommitted changes`)
  const ignoredTotal = worktree.ignoredTotal ?? 0
  if (ignoredTotal > 0) {
    const base = ignoredTotal === 1 ? '1 ignored file or folder' : `${ignoredTotal} ignored files or folders`
    const names = worktree.ignored ?? []
    const extra = ignoredTotal > names.length ? ` (+${ignoredTotal - names.length} more)` : ''
    lacks.push(names.length ? `${base}: ${names.join(', ')}${extra}` : base)
  }
  const subTotal = worktree.submodulesTotal ?? 0
  if (subTotal > 0) {
    const names = worktree.submodules ?? []
    if (names.length) {
      const label = subTotal === 1 ? 'submodule ' : 'submodules '
      const extra = subTotal > names.length ? ` (+${subTotal - names.length} more)` : ''
      lacks.push(label + names.join(', ') + extra)
    } else {
      lacks.push(subTotal === 1 ? '1 submodule' : `${subTotal} submodules`)
    }
  }
  return <section aria-label="Worktree" className={row}>
    <h4 className="mb-1.5 text-[13px] font-medium">Worktree</h4>
    <dl className={facts}>
      <dt className="text-muted-foreground">Branch</dt><dd className="font-mono">{worktree.branch}</dd>
      <dt className="text-muted-foreground">Base commit</dt><dd className="font-mono" title={worktree.base}>{worktree.base.slice(0, 7)}</dd>
      <dt className="text-muted-foreground">Folder</dt><dd className="font-mono">{worktree.folder}</dd>
      {lacks.length > 0 && <>
        <dt className="text-muted-foreground">Not in it</dt>
        <dd><ul className="m-0 list-none p-0">{lacks.map(line => <li key={line}>{line}</li>)}</ul></dd>
      </>}
    </dl>
  </section>
}

function Preview({ preview, acknowledged, onAcknowledge }:
  { preview: RunPreview; acknowledged: boolean; onAcknowledge: (checked: boolean) => void }) {
  // Approval gates have conditions but no preview row.
  const gates = (preview.conditions ?? []).filter(item => !preview.steps?.some(step => step.id === item.stepId))
  const notes = [...new Set(preview.steps?.flatMap(step => step.capabilities?.notes ?? []))]
  return <>
    <h3 className={heading}>Run preview</h3>
    {!preview.worktree && <p className="m-0 mb-2 font-mono text-xs">{preview.workspace}</p>}
    {preview.autoResume && <p className={note}>{AUTO_RESUME_NOTICE}</p>}
    {preview.worktree && <WorktreeSection worktree={preview.worktree} />}
    <BypassWarning bypasses={preview.bypasses}>
      <label className="mt-2 flex items-start gap-2 font-medium"><input type="checkbox" className="m-0 size-4 flex-none"
        checked={acknowledged} onChange={e => onAcknowledge(e.target.checked)} />
        {' '}I understand that these approvals can be bypassed</label>
    </BypassWarning>
    {preview.loops?.length ? <LoopSummary preview={preview} /> : null}
    {notes.length > 0 && <section aria-label="Agent notes" className={row}>
      <h4 className="text-[13px] font-medium">Notes for the agent steps</h4>
      <ul className="mt-1.5 list-disc pl-[18px]">{notes.map(note => <li key={note}>{note}</li>)}</ul>
    </section>}
    {gates.map(item => <section key={item.stepId} className={row}>
      <strong>{item.stepId}</strong> · Approval
      <ConditionLine item={item} />
    </section>)}
    {previewRows(preview).map(({ title, step, condition }) => <section key={step.id} className={row}>
      <strong>{title}</strong> · {step.capabilities ? <>
        {AGENTS[step.capabilities.agent] ?? step.capabilities.agent} · {LEVELS[step.capabilities.level] ?? step.capabilities.level}
        {step.profile && ` · Profile: ${step.profile}`}
        <Capabilities value={step.capabilities} />
      </> : <>{step.policy} {step.profile}</>}
      {condition && <ConditionLine item={condition} later={(step.round ?? 0) > 1} />}
      {step.advisory && <div className="condition-line mt-1.5 font-medium text-warning">Note: {step.advisory}</div>}
      {/* A step that was not checked has no executable. */}
      {!step.executable ? <p className={note + ' mt-1.5'}>Command not checked.</p> : <>
        <pre className={block}>{step.executable}</pre>
        {step.pending?.length ? <small className="mt-2 block text-warning">Pending outputs · {step.pending.join(', ')}</small> : null}
        {(step.prompt || step.args) && <pre className={block}>{step.prompt || JSON.stringify(step.args)}</pre>}
      </>}
    </section>)}
  </>
}

export function RunDialog({ workflow, project, close, onStarted }: {
  workflow: Workflow
  project: { id: string; name: string }
  close: () => void
  onStarted?: (runId: string) => void
}) {
  const dialog = useRef<HTMLDialogElement>(null)
  const scroll = useRef<HTMLDivElement>(null)
  const mounted = useRef(true)
  const focusNext = useFocusNext()
  const read = useCallback(async () => {
    const value = await api.ReviewWorkflow(project.id, workflow.id)
    if (value.project.id !== project.id) throw new Error()
    if (value.workflow.id !== workflow.id || value.workflow.versionId !== workflow.versionId) throw new Error('The workflow version changed. Reopen the saved workflow.')
    return value
  }, [project.id, workflow])
  const request = useLoad(read)
  const review = request.data
  // The digest confirmed in this dialog; the review was read before that.
  const [confirmed, setConfirmed] = useState('')
  const trusted = review !== undefined && (review.trusted || confirmed === review.digest)
  // null when they could not be loaded.
  const [profiles, setProfiles] = useState<Profile[] | null>()
  const [choices, setChoices] = useState<ModelChoices>({})
  const [worktree, setWorktree] = useState(false)
  const worktreeEdited = useRef(false)
  const [autoResume, setAutoResume] = useState(false)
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
    // Only the model and effort controls need the profiles.
    api.ListProfiles().then(list => { if (current) setProfiles(list ?? []) }, () => { if (current) setProfiles(null) })
    return () => { current = false; mounted.current = false; el.close?.() }
  }, [])
  useEffect(() => {
    if (review && !worktreeEdited.current) setWorktree(Boolean(review.project.worktreeByDefault))
  }, [review])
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
      if (!trusted) {
        await api.ConfirmWorkflow(project.id, workflow.id, workflow.versionId, review.digest)
        setConfirmed(review.digest)
      }
      const next = await runs.PreviewRun({ projectId: project.id, workflowId: workflow.id,
        versionId: workflow.versionId, digest: review.digest, inputs,
        modelChoices: Object.keys(choices).length ? choices : undefined,
        ...(autoResume && { autoResume: true }),
        ...(worktree && { worktree: true }) })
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

  return <dialog ref={dialog} aria-labelledby="run-title"
    className="wf-run m-auto max-h-[90vh] w-[min(680px,94vw)] flex-col overflow-hidden rounded-xl border border-border bg-card p-0 text-[13px] text-foreground wrap-anywhere open:flex backdrop:bg-black/50"
    onKeyDown={event => event.stopPropagation()} onCancel={event => { event.preventDefault(); dismiss() }}>
    {/* The project is read first and drawn under the title: no small label stands above a heading. */}
    <div className="flex flex-none flex-col-reverse border-b border-border px-6 py-3 max-[701px]:px-3">
      <small className="flex items-center gap-1.5">
        <ProjectIcon projectID={project.id} size={14} />
        <span className="truncate" title={project.name}>{project.name}</span>
      </small>
      <h2 id="run-title" className="truncate text-[19px] tracking-[-.015em]" title={workflow.definition.Name}>{workflow.definition.Name}</h2>
    </div>
    {/* A long preview may hold nothing that takes focus, so the keyboard scrolls the area itself. */}
    <div className="scroll flex-auto px-6 py-4 max-[701px]:px-3" ref={scroll} aria-busy={running || undefined}
      tabIndex={review ? -1 : undefined} {...(preview && !result && !running && { role: 'region', 'aria-label': 'Run preview steps', tabIndex: 0 })}>
      {result ? <>
        <h3 className={heading}>{result.cleanupUncertain ? 'Cleanup unverified' : result.status === 'awaiting_approval' ? 'Awaiting approval' : 'Run ' + result.status}</h3>
        <p className={note}>Run {result.id} {result.step && ' · Step ' + result.step}</p>
        {result.cleanupUncertain && <p className="m-0 text-warning">The workspace is reserved until cleanup can be verified.</p>}
      </> : running ? <p className="m-0" aria-live="polite">{cancelling ? 'Waiting for cleanup' : 'Confirming and starting run'}</p>
        : preview ? <Preview preview={preview} acknowledged={acknowledged === preview}
          onAcknowledge={checked => setAcknowledged(checked ? preview : undefined)} />
        : <LoadState name="the run review" skeleton={<Skeleton shape="lines" />} query={{ ...request, refresh: () => {
          focusNext('.wf-run textarea, .wf-run summary, .wf-run [data-preview]')
          request.refresh()
        } }}>{review => <>
          <h3 className={heading}>Run inputs</h3>
          <p className={note}>Use nonsecret values. Vela stores them with this run.</p>
          {missing && <p className="m-0 mb-2 text-warning">Fill in every required run input.</p>}
          {Object.keys(inputs).map(name => <Label key={name} className="mb-3">{name}{workflow.definition.Inputs?.[name]?.Required && ' · Required'}
            <Textarea className="font-sans text-[13px]" aria-label={name} required={workflow.definition.Inputs?.[name]?.Required} disabled={busy} rows={2}
              value={inputs[name]} onChange={e => setInputs({ ...inputs, [name]: e.target.value })} /></Label>)}
          {agentSteps.length > 0 && profiles !== undefined && <StepModels steps={agentSteps} project={review.project}
            profiles={profiles} choices={choices} disabled={busy} onChange={setChoices} />}
          <div className="mt-4">
            <Label className={toggle}>
              <input type="checkbox" className={box} checked={worktree} disabled={busy}
                aria-describedby="run-worktree-note"
                onChange={e => { worktreeEdited.current = true; setWorktree(e.target.checked) }} />
              Run in its own Git worktree
            </Label>
            <small id="run-worktree-note" className={explanation}>
              Changes stay in a separate folder on a new branch until you review them. The project folder is not touched.
            </small>
          </div>
          {agentSteps.length > 0 && <div className="mt-4">
            <Label className={toggle}>
              <input type="checkbox" className={box} checked={autoResume} disabled={busy}
                aria-describedby="run-auto-resume-note"
                onChange={e => setAutoResume(e.target.checked)} />
              Resume by itself after a usage limit
            </Label>
            <small id="run-auto-resume-note" className={explanation}>
              Only for steps that read files at most and have no MCP servers. Vela must stay open. At most 3 times per run.
            </small>
          </div>}
          <Scope review={review} />
        </>}</LoadState>}
    </div>
    {error && <div className="max-h-24 flex-none overflow-auto border-t border-border px-6 max-[701px]:px-3"><Notice>{error}</Notice></div>}
    <div className="flex flex-none flex-wrap items-center justify-end gap-3 border-t border-border px-6 py-3 max-[701px]:px-3">
      {/* Start run and Cancel run each go away with their work: the area above takes focus. */}
      {running ? <Button variant="destructive" disabled={cancelling} aria-busy={cancelling || undefined}
        onClick={() => { focusNext('.wf-run .scroll'); void cancel() }}>Cancel run</Button> : <>
        <Button variant="outline" className="mr-auto" disabled={busy} onClick={dismiss}>{result ? 'Done' : 'Close'}</Button>
        {!result && preview && <Button variant="outline" onClick={() => {
          focusNext('.wf-run textarea, .wf-run summary, .wf-run [data-preview]')
          void runs.CancelRun(preview.token).catch(() => {})
          setPreview(undefined)
        }}>{agentSteps.length ? 'Edit inputs and models' : 'Edit inputs'}</Button>}
        {!result && review && (preview
          ? <>
            {blocked && <small id="run-blocked" className="text-warning">Acknowledge the approval warning to start.</small>}
            <Button disabled={blocked} aria-describedby={blocked ? 'run-blocked' : undefined}
              onClick={() => { focusNext('.wf-run .scroll'); void start() }}>Start run</Button>
          </>
          : <Button data-preview disabled={busy || missing} aria-busy={busy || undefined}
            onClick={() => { focusNext('.wf-run [role="region"]'); void prepare() }}>
            {trusted ? 'Preview run' : 'Trust this version and preview'}
          </Button>)}
      </>}
    </div>
  </dialog>
}
