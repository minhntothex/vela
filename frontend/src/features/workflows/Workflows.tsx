import { useCallback, useEffect, useRef, useState } from 'react'
import { Icon } from '../../components/Icon'
import { LoadFailed, useLoad } from '../../components/LoadState'
import { useFocusNext } from '../../components/navigation'
import { PageHeader } from '../../components/PageHeader'
import { Skeleton } from '../../components/Skeleton'
import { Button } from '../../components/ui/button'
import { Input } from '../../components/ui/input'
import { Label } from '../../components/ui/label'
import { Textarea } from '../../components/ui/textarea'
import { at, go, useRoute } from '../../route'
import { RunDialog } from './RunDialog'
import { safeBackendReason } from './safeBackendReason'
import { Editor } from '../Editor'
import { newStep, stepIssues, StepType, type Workflow, type WorkflowSummary } from './definition'

import * as api from '../../bindings/github.com/minhntothex/vela/internal/app/management'
import type { WorkflowWarning } from '../../bindings/github.com/minhntothex/vela/internal/app/models'
type Panel = 'import' | 'export' | 'duplicate' | 'delete' | 'discard' | 'discardYaml'
const unavailable = 'Could not load local workflows. Check the desktop connection and refresh.'
const alert = 'max-h-[24%] flex-none overflow-auto border-b border-border bg-warning/10 px-5 py-2 text-[13px] text-warning'
const muted = 'text-xs text-muted-foreground'

// The workflow that the address names, until it is loaded into the editor.
function Opening({ id, open }: { id: string; open: (workflow: Workflow) => void }) {
  const query = useLoad(useCallback(() => api.GetWorkflow(id), [id]))
  useEffect(() => { if (query.data) open(query.data) }, [query.data])
  return <section className="page scroll flex-1" aria-label="Workflow">
    {query.error === undefined ? <Skeleton shape="block" /> : <LoadFailed {...query} name="the workflow"
      back={<Button variant="link" data-page-start onClick={() => go('Workflows')}>Back to workflows</Button>} />}
  </section>
}

export function Workflows({ active, onOpenRun }: { active: boolean; onOpenRun?: (runId: string) => void }) {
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
  const asked = useRef(false)
  const root = useRef<HTMLDivElement>(null)
  // A panel and the control that opened it replace each other, so focus is sent after them.
  const focusNext = useFocusNext()
  const [run, setRun] = useState(false)
  const [advice, setAdvice] = useState<{ definition: Workflow['definition']; source?: string; warnings: WorkflowWarning[] }>()
  const [summary, setSummary] = useState<{ definition: Workflow['definition']; warnings: WorkflowWarning[]; unavailable?: boolean }>()
  const adviceVersion = useRef(0)
  const route = useRoute()
  // The page of this screen that the address names while it is shown, and the one the draft stands for.
  const page = active && route.screen === 'Workflows' ? route.id ?? '' : undefined
  const held = draft ? draft.id || 'new' : ''
  const opening = !draft && page !== 'new' ? page : undefined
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
  const name = draft?.definition.Name || 'Untitled workflow'
  const steps = draft?.definition.Steps?.length ?? 0

  function clear() {
    setRun(false)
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
    asked.current = true
    return request(unavailable, async () => setList(await api.ListWorkflows() ?? []))
  }
  // First read when the list is shown: until it ends, an editor opened by its address could not be used.
  useEffect(() => {
    if (!asked.current && !draft && !opening && page !== 'new') void refresh()
  }, [draft, opening, page])

  function edit(workflow: Workflow, message = '') {
    clear()
    setYaml(undefined)
    setDraft(workflow)
    setDirty(!workflow.id)
    setNotice(message)
  }

  function close() {
    clear()
    setYaml(undefined)
    setDraft(undefined)
    setDirty(false)
  }

  function back() {
    close()
    setList([])
    void refresh()
  }

  // A workflow made from the list takes its own address, unless the user has left the list.
  function created(workflow: Workflow, message = '') {
    edit(workflow, message)
    if (at('Workflows')) go('Workflows', workflow.id)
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
      if (save) {
        const saved = await api.SaveWorkflow(draft)
        edit(saved, 'Saved locally')
        if (!draft.id && at('Workflows', 'new')) go('Workflows', saved.id, { replace: true })
      } else {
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

  // Back to the control that opened the panel or the discard bar.
  function cancelPanel() {
    focusNext(`[data-opens="${panel}-${selected?.id ?? ''}"]`)
    clear()
  }

  function show(action: Panel, item?: WorkflowSummary) {
    clear()
    setSelected(item)
    if (action === 'duplicate') setText(item!.name + ' copy')
    setPanel(action)
  }

  // The address leads and the draft follows. An unsaved draft is only left after a question.
  useEffect(() => {
    if (page === undefined) return
    if (page === held) {
      if (panel === 'discard') clear()
    } else if (dirty) {
      if (panel !== 'discard') show('discard')
    } else if (busy && held) {
      return
    } else if (page === 'new') {
      edit({ id: '', versionId: '',
        definition: { Version: 1, Name: 'Untitled workflow', Inputs: null, Steps: [newStep(StepType.Agent)] } })
    } else if (held) {
      if (page) close()
      else back()
    }
  }, [page, held, dirty, busy, panel])

  function readFile(file: File) {
    void request('Choose a UTF-8 YAML file up to 8 MiB.', async () => {
      setText('')
      if (file.size > 8 * 1024 * 1024) throw new Error()
      setText(new TextDecoder('utf-8', { fatal: true }).decode(await file.arrayBuffer()))
    })
  }

  return <div ref={root} className="wf flex min-h-0 flex-1 flex-col wrap-anywhere" hidden={!active}>
    {run && draft && <RunDialog workflow={draft} close={() => { focusNext('[data-run]'); setRun(false) }} onStarted={onOpenRun} />}
    <PageHeader>
      {draft ? <>
        <Button variant="link" data-opens="discard-" data-page-start disabled={busy} onClick={() => go('Workflows')}>Workflows</Button>
        <Icon name="right" size={15} />
        <span>Editor</span>
      </> : <>
        <h2>Workflows</h2>
        {!opening && <>
          <Button variant="link" data-opens="import-" disabled={busy} onClick={() => show('import')}>Import YAML</Button>
          <Button data-row="workflows/new" disabled={busy} onClick={() => go('Workflows', 'new')}>+ New workflow</Button>
        </>}
      </>}
    </PageHeader>
    {draft && <header className="flex flex-none flex-wrap items-center gap-x-3 gap-y-1 border-b border-border px-5 py-2">
      <div className="min-w-0 flex-1 basis-48">
        <h2 className="truncate text-[15px] tracking-[-.2px]" title={name}>{name}</h2>
        <div className={muted}>
          {!yaml && <span>{steps} {steps === 1 ? 'step' : 'steps'} · </span>}
          <small aria-live="polite">{notice || (dirty ? 'Unsaved' : 'Saved locally')}</small>
        </div>
      </div>
      {draft.id && <Button variant="link" data-opens="discardYaml-" disabled={!editing} onClick={switchView}>{yaml ? 'Form' : 'YAML'}</Button>}
      <Button variant="outline" disabled={!editing || invalid} onClick={() => check(false)}>Validate</Button>
      <Button variant="outline" disabled={!editing || invalid || !dirty} onClick={() => check(true)}>Save</Button>
      <Button data-run disabled={!editing || dirty || invalid} title={dirty ? 'Save changes before running' : 'Review and preview'}
        onClick={() => setRun(true)}>Run…</Button>
    </header>}
    {error && <div className={alert} role="alert">{error}</div>}
    {!yaml && summary && draft && summary.definition === draft.definition && (summary.unavailable || summary.warnings.length > 0) &&
      <div className={alert + ' flex flex-col items-start gap-1 before:hidden'} role="status">
        {summary.unavailable ? 'Could not load workflow warnings.' : summary.warnings.map((warning, i) =>
          <span key={i}>Step {warning.consumer} · {warning.producer}.{warning.output}: {warning.message}</span>)}
      </div>}
    {discarding && draft && <div className={alert + ' flex flex-wrap items-center gap-2'}>
      Discard unsaved edits?
      <Button variant="outline" className="ml-auto" autoFocus disabled={busy} onClick={() => {
        cancelPanel()
        // The address goes back to the draft that stays.
        if (panel === 'discard') go('Workflows', held)
      }}>Keep editing</Button>
      <Button variant="destructive" disabled={busy} onClick={() => {
        if (panel === 'discardYaml') {
          focusNext('[data-opens="discardYaml-"]')
          edit(draft)
          return
        }
        // Where the address already leads: the list, at the row of this draft, or another page.
        focusNext(page ? '[data-page-start]' : `[data-row="workflows/${held}"]`)
        if (page) close()
        else back()
      }}>Discard changes</Button>
    </div>}
    {draft ? <div className="min-h-0 flex-1" inert={!editing}>
      {yaml && <section className="wf-yaml flex h-full flex-col gap-1.5 px-5 py-3 text-[13px]">
        <label htmlFor="workflow-source" className="font-medium">Workflow YAML</label>
        <small id="yaml-note" className={muted}>Comments and key order are not preserved. Saving creates a new version for review.</small>
        {warnings.map((warning, i) => <p className="wf-warning m-0 text-warning" key={i}>
          Step {warning.consumer} · {warning.producer}.{warning.output}: {warning.message}
        </p>)}
        <Textarea id="workflow-source" className="min-h-0 flex-1 resize-none [tab-size:2]" aria-describedby="yaml-note"
          spellCheck={false} value={yaml.value}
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
    </div> : opening ? <Opening key={opening} id={opening} open={edit} /> : <section className="page scroll flex-1" aria-label="Workflow library">
      <div className="max-w-[760px] text-[13px]">
        <div className="mt-[22px] flex min-h-[34px] items-center justify-between gap-3 border-b border-border pb-1.5">
          <h3 className="text-[13px]">Local workflows</h3>
          <Button variant="link" data-refresh disabled={busy} onClick={() => { clear(); void refresh() }}>Refresh</Button>
        </div>
        {panel && <fieldset disabled={busy} className="min-w-0">
          <div className="flex flex-wrap items-center justify-end gap-2 border-b border-border py-3">
            {panel === 'import' && <>
              <h3 className="w-full text-[13px]">Import a workflow</h3>
              <p className={'m-0 w-full ' + muted}>Import saves a new local copy. It does not grant trust, open referenced files or run steps.</p>
              <input type="file" className="m-0 w-full text-xs" aria-label="Choose YAML file" accept=".yaml,.yml"
                onChange={e => {
                  const file = e.target.files?.[0]
                  if (file) readFile(file)
                  e.target.value = ''
                }} />
              <Label className="w-full">Workflow YAML<Textarea rows={10} value={text} onChange={e => setText(e.target.value)} /></Label>
              <Button disabled={!text.trim()} onClick={() => {
                focusNext('[data-opens="discard-"]')
                void request('Import failed. Check the V1 YAML, step order and required fields.',
                  async () => created(await api.ImportWorkflow(text), 'Imported locally · Review before use'))
              }}>Import copy</Button>
            </>}
            {panel === 'export' && <>
              <Label className="w-full">Exported YAML<Textarea data-first rows={12} readOnly value={text} onFocus={e => e.target.select()} /></Label>
              <a className="mr-auto text-primary underline" download="workflow.yaml"
                href={'data:text/yaml;charset=utf-8,' + encodeURIComponent(text)}>Download YAML</a>
            </>}
            {panel === 'duplicate' && selected && <>
              <Label className="w-full">Copy name<Input data-first value={text} onChange={e => setText(e.target.value)} /></Label>
              <Button disabled={!text.trim()} onClick={() => {
                focusNext('[data-opens="discard-"]')
                void request('Could not duplicate. Refresh the library and try again.',
                  async () => created(await api.DuplicateWorkflow(selected.id, text)))
              }}>Create copy</Button>
            </>}
            {panel === 'delete' && selected && <>
              <p className="m-0 w-full">Remove “{selected.name}” from the library? Existing run snapshots will be kept.</p>
              <Button variant="destructive" onClick={() => {
                focusNext('[data-refresh]')
                void request('Could not delete this version. Refresh the library and try again.', async () => {
                  await api.RemoveWorkflow(selected.id, selected.versionId)
                  setList(list.filter(item => item.id !== selected.id))
                  clear()
                })
              }}>Confirm deletion</Button>
            </>}
            <Button variant="outline" data-first={panel === 'delete' || undefined} onClick={cancelPanel}>{panel === 'export' ? 'Close' : 'Cancel'}</Button>
          </div>
        </fieldset>}
        {!panel && !list.length && !error && <p className="m-0 border-b border-border px-1 py-3.5 text-muted-foreground">
          {busy ? 'Loading…' : 'Create a workflow or import a YAML file to get started.'}
        </p>}
        {!panel && list.map(item => <div className="flex min-h-[52px] flex-wrap items-center gap-2 border-b border-border px-1 py-[7px]" key={item.id}>
          <button type="button" className="wf-open m-0 min-w-0 flex-1 basis-44 justify-start rounded-sm px-1 py-1 text-left font-[550] text-foreground hover:enabled:bg-muted"
            data-row={'workflows/' + item.id} disabled={busy} onClick={() => go('Workflows', item.id)}>
            <strong className="min-w-0 truncate font-[550]" title={item.name}>{item.name}</strong>
          </button>
          <Button variant="outline" data-opens={'duplicate-' + item.id} disabled={busy}
            onClick={() => { focusNext('[data-first]'); show('duplicate', item) }}>Duplicate</Button>
          <Button variant="outline" data-opens={'export-' + item.id} disabled={busy} onClick={() => {
            focusNext('[data-first]')
            void request('Could not export. Refresh the library and try again.', async () => {
              const yaml = await api.ExportWorkflow(item.id)
              show('export', item)
              setText(yaml)
            })
          }}>Export</Button>
          <Button variant="outline" data-opens={'delete-' + item.id} disabled={busy}
            onClick={() => { focusNext('[data-first]'); show('delete', item) }}>Delete</Button>
        </div>)}
      </div>
    </section>}
  </div>
}
