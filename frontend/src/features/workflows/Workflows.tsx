import { useEffect, useRef, useState, type ReactNode } from 'react'
import { Icon } from '../../components/Icon'
import { PageHeader } from '../../components/PageHeader'
import { Button } from '../../components/ui/button'
import { RunDialog } from './RunDialog'
import { safeBackendReason } from './safeBackendReason'
import { Editor } from '../Editor'
import { newStep, stepIssues, StepType, type Workflow, type WorkflowSummary } from './definition'
import './workflows.css'

import * as api from '../../bindings/github.com/minhntothex/vela/internal/app/management'
import type { WorkflowWarning } from '../../bindings/github.com/minhntothex/vela/internal/app/models'
type Panel = 'import' | 'export' | 'duplicate' | 'delete' | 'discard' | 'discardYaml'
const unavailable = 'Could not load local workflows. Check the desktop connection and refresh.'

export function Workflows({ active, onOpenRun, project }: { active: boolean; onOpenRun?: (runId: string) => void; project?: ReactNode }) {
  const [list, setList] = useState<WorkflowSummary[]>([])
  const [draft, setDraft] = useState<Workflow>()
  const [dirty, setDirty] = useState(false)
  const [yaml, setYaml] = useState<{ original: string; value: string }>()
  const [panel, setPanel] = useState<Panel>()
  const [selected, setSelected] = useState<WorkflowSummary>()
  const [text, setText] = useState('')
  const [error, setError] = useState('')
  const [notice, setNotice] = useState('')
  const [busy, setBusy] = useState(false)
  const pending = useRef(false)
  const root = useRef<HTMLDivElement>(null)
  const [run, setRun] = useState(false)
  const [advice, setAdvice] = useState<{ definition: Workflow['definition']; source?: string; warnings: WorkflowWarning[] }>()
  const [summary, setSummary] = useState<{ definition: Workflow['definition']; warnings: WorkflowWarning[]; unavailable?: boolean }>()
  const adviceVersion = useRef(0)
  const discarding = panel === 'discard' || panel === 'discardYaml'
  const editing = !run && active && !busy && !discarding

  useEffect(() => {
    if (!draft || !active) return
    let current = true
    const definition = draft.definition
    const source = yaml?.value
    const version = ++adviceVersion.current
    const timer = setTimeout(() => {
      if (version !== adviceVersion.current) return
      Promise.resolve().then(() => source === undefined ? api.WorkflowWarnings(definition) : api.WorkflowYAMLWarnings(source))
        .then(warnings => { if (current && version === adviceVersion.current) setAdvice({ definition, source, warnings: warnings ?? [] }) },
          () => { if (current && version === adviceVersion.current) setAdvice({ definition, source, warnings: [] }) })
    }, 250)
    return () => { current = false; clearTimeout(timer) }
  }, [draft?.definition, yaml?.value, active])
  const warnings = advice?.definition === draft?.definition && advice?.source === yaml?.value ? advice?.warnings ?? [] : []

  useEffect(() => {
    const focused = document.activeElement
    if (!active && focused instanceof HTMLElement && root.current?.contains(focused)) focused.blur()
    if (!active && run) setRun(false)
  }, [active, run])

  const issues = draft ? stepIssues(draft.definition) : []
  const invalid = !yaml && issues.some(row => row.length)

  function clear() {
    setPanel(undefined)
    setText('')
    setError('')
    setNotice('')
    setSummary(undefined)
  }

  async function request(failure: string, operation: () => Promise<void>) {
    if (pending.current) return
    pending.current = true
    setBusy(true)
    setError('')
    setNotice('')
    try {
      await operation()
    } catch (err) {
      setError(safeBackendReason(err, yaml || panel === 'import' ? 'yaml' : draft?.definition.Steps) ?? failure)
    } finally {
      pending.current = false
      setBusy(false)
    }
  }

  function refresh() {
    return request(unavailable, async () => setList(await api.ListWorkflows() ?? []))
  }
  useEffect(() => { void refresh() }, [])

  function edit(workflow: Workflow, message = '') {
    clear()
    setYaml(undefined)
    setDraft(workflow)
    setDirty(!workflow.id)
    setNotice(message)
  }

  function back() {
    clear()
    setYaml(undefined)
    setDraft(undefined)
    setDirty(false)
    setList([])
    void refresh()
  }

  function switchView() {
    if (!draft?.id) return
    if (yaml) {
      if (dirty) show('discardYaml')
      else edit(draft)
    } else if (dirty) {
      setError('Save form changes before opening YAML.')
    } else {
      void request('Could not load YAML. Reopen the saved workflow.', async () => {
        const source = await api.ExportWorkflow(draft.id)
        if ((await api.GetWorkflow(draft.id)).versionId !== draft.versionId) {
          throw new Error('This version is out of date. Reopen the saved workflow.')
        }
        setYaml({ original: source, value: source })
      })
    }
  }

  function check(save: boolean) {
    if (!draft || invalid) return
    void request('Could not save this version. Check the connection or reopen the latest version.', async () => {
      if (yaml) {
        if (save) {
          const saved = await api.SaveWorkflowYAML(draft.id, draft.versionId, yaml.value)
          edit(saved, 'Saved locally · Review before use')
        } else {
          await api.ValidateWorkflowYAML(yaml.value)
          setNotice(dirty ? 'Valid · Unsaved' : 'Valid · Saved locally')
        }
        return
      }
      try {
        await api.ValidateWorkflow(draft.definition)
      } catch (reason) {
        const step = reason instanceof Error && /^step ([\w-]+):/.exec(reason.message)
        setError(safeBackendReason(reason, draft.definition.Steps) ?? (step && draft.definition.Steps?.some(s => s.ID === step[1])
          ? 'Check the configuration of step ' + step[1] + '.'
          : 'Could not validate. Check the name, step IDs, required fields and desktop connection.'))
        return
      }
      if (save) edit(await api.SaveWorkflow(draft), 'Saved locally')
      else {
        setNotice(dirty ? 'Valid · Unsaved' : 'Valid · Saved locally')
        const definition = draft.definition
        const version = ++adviceVersion.current
        Promise.resolve().then(() => api.WorkflowWarnings(definition)).then(warnings => {
          if (version === adviceVersion.current) {
            setAdvice({ definition, warnings: warnings ?? [] })
            setSummary({ definition, warnings: warnings ?? [] })
          }
        }, () => {
          if (version === adviceVersion.current) setSummary({ definition, warnings: [], unavailable: true })
        })
      }
    })
  }

  function show(action: Panel, item?: WorkflowSummary) {
    clear()
    setSelected(item)
    if (action === 'duplicate') setText(item!.name + ' copy')
    setPanel(action)
  }

  function readFile(file: File) {
    void request('Choose a UTF-8 YAML file up to 8 MiB.', async () => {
      setText('')
      if (file.size > 8 * 1024 * 1024) throw new Error()
      setText(new TextDecoder('utf-8', { fatal: true }).decode(await file.arrayBuffer()))
    })
  }

  return <div ref={root} className="wf" hidden={!active}>
    {run && draft && <RunDialog workflow={draft} close={() => setRun(false)} onStarted={onOpenRun} />}
    <PageHeader>
      {draft && <><Button variant="link" disabled={busy} onClick={() => dirty ? show('discard') : back()}>Workflows</Button>
        <Icon name="right" size={15} /></>}
      <h2>{draft ? draft.definition.Name || 'Untitled workflow' : 'Workflows'}</h2>
      {draft ? <>
        <small aria-live="polite">{notice || (dirty ? 'Unsaved' : 'Saved locally')}</small>
        {draft.id && <Button variant="link" disabled={!editing} onClick={switchView}>{yaml ? 'Form' : 'YAML'}</Button>}
        <Button variant="outline" disabled={!editing || invalid} onClick={() => check(false)}>Validate</Button>
        <Button variant="outline" disabled={!editing || invalid || !dirty} onClick={() => check(true)}>Save</Button>
        <Button disabled={!editing || dirty || invalid} title={dirty ? 'Save changes before running' : 'Review and preview'}
          onClick={() => setRun(true)}>Run…</Button>
      </> : <>
        <Button variant="link" disabled={busy} onClick={() => show('import')}>Import YAML</Button>
        <Button disabled={busy} onClick={() => edit({ id: '', versionId: '',
          definition: { Version: 1, Name: 'Untitled workflow', Inputs: null, Steps: [newStep(StepType.Agent)] } })}>
          + New workflow
        </Button>
      </>}
      {project}
    </PageHeader>
    {error && <div className="wf-alert" role="alert">{error}</div>}
    {!yaml && summary && draft && summary.definition === draft.definition && (summary.unavailable || summary.warnings.length > 0) &&
      <div className="wf-alert" role="status">
        {summary.unavailable ? 'Could not load workflow warnings.' : summary.warnings.map((warning, i) =>
          <span key={i}>Step {warning.consumer} · {warning.producer}.{warning.output}: {warning.message}</span>)}
      </div>}
    {discarding && draft && <div className="wf-alert">
      Discard unsaved edits?
      <button disabled={busy} onClick={clear}>Keep editing</button>
      <button disabled={busy} onClick={() => panel === 'discardYaml' ? edit(draft) : back()}>Discard changes</button>
    </div>}
    {draft ? <div className="editor-host" inert={!editing}>
      {yaml && <section className="wf-yaml">
        <label htmlFor="workflow-source">Workflow YAML</label>
        <small id="yaml-note">Comments and key order are not preserved. Saving creates a new version for review.</small>
        {warnings.map((warning, i) => <p className="wf-warning" key={i}>
          Step {warning.consumer} · {warning.producer}.{warning.output}: {warning.message}
        </p>)}
        <textarea id="workflow-source" aria-describedby="yaml-note" spellCheck={false} value={yaml.value}
          onChange={event => {
            clear()
            setYaml({ ...yaml, value: event.target.value })
            setDirty(event.target.value !== yaml.original)
          }} />
      </section>}
      <Editor hidden={!!yaml} active={editing && !yaml} definition={draft.definition} issues={issues} warnings={warnings} update={definition => {
        clear()
        setDraft({ ...draft, definition })
        setDirty(true)
      }} />
    </div> : <section className="page scroll" aria-label="Workflow library">
      <div className="label-line"><h3>Local workflows</h3>
        <button className="link" disabled={busy} onClick={() => { clear(); void refresh() }}>Refresh</button>
      </div>
      {panel && <fieldset disabled={busy}>
        {panel === 'import' && <>
          <h3>Import a workflow</h3>
          <p>Import saves a new local copy. It does not grant trust, open referenced files or run steps.</p>
          <input type="file" aria-label="Choose YAML file" accept=".yaml,.yml" onChange={e => {
            const file = e.target.files?.[0]
            if (file) readFile(file)
            e.target.value = ''
          }} />
          <label>Workflow YAML<textarea rows={10} value={text} onChange={e => setText(e.target.value)} /></label>
          <button className="action" disabled={!text.trim()} onClick={() => request(
            'Import failed. Check the V1 YAML, step order and required fields.',
            async () => edit(await api.ImportWorkflow(text), 'Imported locally · Review before use')
          )}>Import copy</button>
        </>}
        {panel === 'export' && <>
          <label>Exported YAML<textarea rows={12} readOnly value={text} onFocus={e => e.target.select()} /></label>
          <a download="workflow.yaml" href={'data:text/yaml;charset=utf-8,' + encodeURIComponent(text)}>Download YAML</a>
        </>}
        {panel === 'duplicate' && selected && <>
          <label>Copy name<input value={text} onChange={e => setText(e.target.value)} /></label>
          <button className="action" disabled={!text.trim()} onClick={() => request('Could not duplicate. Refresh the library and try again.',
            async () => edit(await api.DuplicateWorkflow(selected.id, text)))}>Create copy</button>
        </>}
        {panel === 'delete' && selected && <>
          <p>Remove “{selected.name}” from the library? Existing run snapshots will be kept.</p>
          <button className="action" onClick={() => request('Could not delete this version. Refresh the library and try again.', async () => {
            await api.RemoveWorkflow(selected.id, selected.versionId)
            setList(list.filter(item => item.id !== selected.id))
            clear()
          })}>Confirm deletion</button>
        </>}
        <button onClick={clear}>{panel === 'export' ? 'Close' : 'Cancel'}</button>
      </fieldset>}
      {!panel && !list.length && !error && <p>{busy ? 'Loading…' : 'Create a workflow or import a YAML file to get started.'}</p>}
      {!panel && list.map(item => <div className="row" key={item.id}>
        <button className="wf-open" disabled={busy} onClick={() => request(unavailable,
          async () => edit(await api.GetWorkflow(item.id)))}>
          <Icon name="Workflows" /><strong>{item.name}</strong>
        </button>
        <button disabled={busy} onClick={() => show('duplicate', item)}>Duplicate</button>
        <button disabled={busy} onClick={() => request('Could not export. Refresh the library and try again.', async () => {
          const yaml = await api.ExportWorkflow(item.id)
          show('export', item)
          setText(yaml)
        })}>Export</button>
        <button disabled={busy} onClick={() => show('delete', item)}>Delete</button>
      </div>)}
    </section>}
  </div>
}
