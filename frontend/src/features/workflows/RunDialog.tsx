import { useEffect, useRef, useState } from 'react'
import * as api from '../../bindings/github.com/minhntothex/vela/internal/app/management'
import * as runs from '../../bindings/github.com/minhntothex/vela/internal/app/runs'
import type { Review, RunPreview, RunResult, Workflow } from '../../bindings/github.com/minhntothex/vela/internal/app/models'
import './run.css'

const SAFE_START_REASONS = new Set([
  'Enter a model ID or alias without spaces or leading flags.',
  'Unsupported effort for this agent. Edit the profile or use the CLI default.',
  'Workspace files or Git state changed since the checkpoint. Review the changes or start a fresh run.',
  'Workspace is busy with another active run.',
  'Workspace state could not be verified. Check the folder and Git repository.',
  'Previous attempt outcome is uncertain. Inspect workspace state before continuing.',
  'This run belongs to another project. Select the run\'s project before continuing.',
  'Workflow review is required before continuing.',
  'Approval review is required before continuing.',
  'Confirmation was cancelled.',
  'Maximum concurrent runs reached. Wait for an active run to finish.',
  'Execution state changed; refresh before repeating this action.',
])

function safeBackendReason(err: unknown): string | null {
  let raw = ''
  if (err instanceof Error) raw = err.message
  else if (typeof err === 'string') raw = err
  else if (err && typeof err === 'object' && 'message' in err && typeof (err as { message?: unknown }).message === 'string') {
    raw = (err as { message: string }).message
  }
  const trimmed = raw.trim()
  if (!trimmed) return null
  if (SAFE_START_REASONS.has(trimmed)) return trimmed
  if (trimmed.startsWith('{') && trimmed.endsWith('}')) {
    try {
      const parsed = JSON.parse(trimmed) as { message?: unknown }
      if (typeof parsed.message === 'string') {
        const inner = parsed.message.trim()
        if (SAFE_START_REASONS.has(inner)) return inner
      }
    } catch {
      return null
    }
  }
  return null
}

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

function Preview({ preview }: { preview: RunPreview }) {
  return <>
    <h3>Run preview</h3>
    <p>{preview.workspace}</p>
    {preview.steps?.map(step => <section key={step.id}>
      <strong>{step.id}</strong> · {step.policy} {step.profile}
      <pre>{step.executable}</pre>
      {step.pending?.length ? <small className="pending">Pending outputs · {step.pending.join(', ')}</small> : null}
      <pre>{step.prompt || JSON.stringify(step.args)}</pre>
    </section>)}
  </>
}

export function RunDialog({ workflow, close, onStarted }: { workflow: Workflow; close: () => void; onStarted?: (runId: string) => void }) {
  const dialog = useRef<HTMLDialogElement>(null)
  const scroll = useRef<HTMLDivElement>(null)
  const mounted = useRef(true)
  const [review, setReview] = useState<Review>()
  const [inputs, setInputs] = useState<Record<string, string>>(() =>
    Object.fromEntries(Object.keys(workflow.definition.Inputs ?? {}).map(name => [name, ''])))
  const [preview, setPreview] = useState<RunPreview>()
  const [result, setResult] = useState<RunResult>()
  const [busy, setBusy] = useState(false)
  const [running, setRunning] = useState(false)
  const [cancelling, setCancelling] = useState(false)
  const [error, setError] = useState('')
  const missing = Object.entries(workflow.definition.Inputs ?? {}).some(([name, input]) => input?.Required && !inputs[name].trim())

  useEffect(() => {
    mounted.current = true
    const el = dialog.current!
    if (el.showModal) el.showModal()
    else el.open = true
    let current = true
    async function load() {
      const project = await api.ActiveProject()
      if (!project) throw new Error()
      const value = await api.ReviewWorkflow(project, workflow.id)
      if (value.project.id !== project || value.workflow.id !== workflow.id || value.workflow.versionId !== workflow.versionId) throw new Error()
      if (current) setReview(value)
    }
    load().catch(() => { if (current) setError('Select a project, check its files and reopen the saved workflow.') })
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
    setBusy(true)
    setError('')
    try {
      const project = await api.ActiveProject()
      if (project !== review.project.id) throw new Error()
      if (!review.trusted) {
        await api.ConfirmWorkflow(project, workflow.id, workflow.versionId, review.digest)
        setReview({ ...review, trusted: true })
      }
      const next = await runs.PreviewRun({ projectId: project, workflowId: workflow.id,
        versionId: workflow.versionId, digest: review.digest, inputs })
      if (!next.token || next.workspace !== review.workspace) throw new Error()
      setPreview(next)
    } catch (err) {
      const reason = safeBackendReason(err)
      setError(reason ?? 'Preview unavailable. Check the project, files, inputs and executable paths. Use read-only profiles without environment overrides. Reopen to review changes.')
    } finally { setBusy(false) }
  }
  async function start() {
    if (!preview || running) return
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
    <div className="scroll" ref={scroll}>
      {result ? <>
        <h3>{result.cleanupUncertain ? 'Cleanup unverified' : result.status === 'awaiting_approval' ? 'Awaiting approval' : 'Run ' + result.status}</h3>
        <p>Run {result.id} {result.step && ' · Step ' + result.step}</p>
        {result.cleanupUncertain && <p>The workspace is reserved until cleanup can be verified.</p>}
      </> : running ? <p aria-live="polite">{cancelling ? 'Waiting for cleanup…' : 'Confirming and starting run…'}</p>
        : preview ? <Preview preview={preview} /> : review ? <>
          <h3>Run inputs</h3>
          <p>Use nonsecret values. Vela stores them with this run.</p>
          {Object.keys(inputs).map(name => <label key={name}>{name}{workflow.definition.Inputs?.[name]?.Required && ' · Required'}
            <textarea aria-label={name} required={workflow.definition.Inputs?.[name]?.Required} disabled={busy} rows={2}
              value={inputs[name]} onChange={e => setInputs({ ...inputs, [name]: e.target.value })} /></label>)}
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
        }}>Edit inputs</button>}
        {!result && review && (preview
          ? <button className="action" onClick={start}>Start run</button>
          : <button className="action" disabled={busy || missing} onClick={prepare}>
            {review.trusted ? 'Preview run' : 'Trust this version and preview'}
          </button>)}
      </>}
    </div>
  </dialog>
}
