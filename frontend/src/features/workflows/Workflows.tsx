import { useCallback, useEffect, useRef, useState } from 'react'
import { Icon } from '../../components/Icon'
import { LoadFailed, useLoad } from '../../components/LoadState'
import { useFocusNext } from '../../components/navigation'
import { PageHeader } from '../../components/PageHeader'
import { ProjectIcon } from '../../components/ProjectIcon'
import { SearchMenu } from '../../components/SearchMenu'
import { Skeleton } from '../../components/Skeleton'
import { Button } from '../../components/ui/button'
import { Textarea } from '../../components/ui/textarea'
import { at, go, useRoute } from '../../route'
import { Library } from './Library'
import { RunDialog } from './RunDialog'
import { safeBackendReason } from './safeBackendReason'
import { Editor } from '../Editor'
import { newStep, stepIssues, StepType, type Workflow } from './definition'

import * as api from '../../bindings/github.com/minhntothex/vela/internal/app/management'
import type { WorkflowWarning } from '../../bindings/github.com/minhntothex/vela/internal/app/models'
type Panel = 'discard' | 'discardYaml'
const alert = 'max-h-[24%] flex-none overflow-auto border-b border-border bg-warning/10 px-5 py-2 text-[13px] text-warning'
const muted = 'text-xs text-muted-foreground'

const workflows = async () => await api.ListWorkflows() ?? []
// What the Run menu offers. The folder tells apart two projects with the same name.
const projects = async () => (await api.ListProjects() ?? []).map(project => ({
  id: project.id, name: project.name, detail: project.root, icon: <ProjectIcon projectID={project.id} />,
}))

// The workflow that the address names, until it is loaded into the editor.
function Opening({ id, open }: { id: string; open: (workflow: Workflow) => void }) {
  const query = useLoad(useCallback(() => api.GetWorkflow(id), [id]))
  useEffect(() => { if (query.data) open(query.data) }, [query.data])
  return <section className="page scroll flex-1" aria-label="Workflow">
    {query.error === undefined ? <Skeleton shape="block" /> : <LoadFailed {...query} name="the workflow"
      back={<Button variant="link" data-page-start onClick={() => go('Workflows')}>Back to workflows</Button>} />}
  </section>
}

export function Workflows({ active, onOpenRun, unsaved }: {
  active: boolean
  onOpenRun?: (runId: string) => void
  // Holds the address of the draft while it has unsaved edits.
  unsaved?: { current: string | undefined }
}) {
  const list = useLoad(workflows)
  const [draft, setDraft] = useState<Workflow>()
  const [dirty, setDirty] = useState(false)
  const [yaml, setYaml] = useState<{ original: string; value: string }>()
  const [panel, setPanel] = useState<Panel>()
  const [error, setError] = useState('')
  const [notice, setNotice] = useState('')
  const [busy, setBusy] = useState(false)
  const pending = useRef(false)
  const root = useRef<HTMLDivElement>(null)
  // A panel and the control that opened it replace each other, so focus is sent after them.
  const focusNext = useFocusNext()
  // The project picked for a run, while its dialog is open.
  const [run, setRun] = useState<{ id: string; name: string }>()
  const [advice, setAdvice] = useState<{ definition: Workflow['definition']; source?: string; warnings: WorkflowWarning[] }>()
  const [summary, setSummary] = useState<{ definition: Workflow['definition']; warnings: WorkflowWarning[]; unavailable?: boolean }>()
  const adviceVersion = useRef(0)
  const route = useRoute()
  // The page of this screen that the address names while it is shown, and the one the draft stands for.
  const page = active && route.screen === 'Workflows' ? route.id ?? '' : undefined
  const held = draft ? draft.id || 'new' : ''
  const opening = draft ? undefined : page
  const discarding = panel !== undefined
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
    if (!active && run) setRun(undefined)
  }, [active, run])

  useEffect(() => { if (unsaved) unsaved.current = dirty ? held : undefined }, [dirty, held, unsaved])

  const issues = draft ? stepIssues(draft.definition) : []
  const invalid = !yaml && issues.some(row => row.length)
  const name = draft?.definition.Name || 'Untitled workflow'
  const steps = draft?.definition.Steps?.length ?? 0

  function clear() {
    setRun(undefined)
    setPanel(undefined)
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
      setError(safeBackendReason(err, yaml ? 'yaml' : draft?.definition.Steps) ?? failure)
    } finally {
      pending.current = false
      setBusy(false)
    }
  }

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
    list.refresh()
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

  // Back to the control that opened the discard bar.
  function cancelPanel() {
    focusNext(`[data-opens="${panel}-"]`)
    clear()
  }

  function show(action: Panel) {
    clear()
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

  return <div ref={root} className="wf flex min-h-0 flex-1 flex-col wrap-anywhere" hidden={!active}>
    {run && draft && <RunDialog workflow={draft} project={run} close={() => { focusNext('[data-run]'); setRun(undefined) }} onStarted={onOpenRun} />}
    {(draft || opening) && <PageHeader>
      {draft ? <>
        <Button variant="link" data-opens="discard-" data-page-start disabled={busy} onClick={() => go('Workflows')}>Workflows</Button>
        <Icon name="right" size={15} />
        <span>Editor</span>
      </> : <h2>Workflows</h2>}
    </PageHeader>}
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
      {/* The menu is outside this hidden screen in the page, so it leaves with the screen. */}
      {active && <SearchMenu label="Projects" load={projects}
        empty={<>No project yet. <a className="text-primary underline" href="#/projects/new">Add a project</a></>}
        onPick={project => setRun({ id: project.id, name: project.name })}
        trigger={<Button data-run disabled={!editing || dirty || invalid} title={dirty ? 'Save changes before running' : 'Review and preview'}>Run…</Button>} />}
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
    </div> : opening ? opening !== 'new' && <Opening key={opening} id={opening} open={edit} />
      : <Library active={active} query={list} created={created} />}
  </div>
}
