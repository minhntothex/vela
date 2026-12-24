// The saved workflows, and the dialogs of what can be done with them.
import { useCallback, useState } from 'react'
import * as api from '../../bindings/github.com/minhntothex/vela/internal/app/management'
import { Dialog } from '../../components/Dialog'
import { LoadState, useLoad, type Load } from '../../components/LoadState'
import { useFocusNext } from '../../components/navigation'
import { PageHeader } from '../../components/PageHeader'
import { Skeleton } from '../../components/Skeleton'
import { Button } from '../../components/ui/button'
import { Input } from '../../components/ui/input'
import { Label } from '../../components/ui/label'
import { Textarea } from '../../components/ui/textarea'
import { cn } from '../../lib/utils'
import { go } from '../../route'
import { skeletonInPanel } from '../executions/RunRow'
import { useAction } from '../shared'
import type { Workflow, WorkflowSummary } from './definition'
import { safeBackendReason } from './safeBackendReason'

const panel = 'overflow-hidden rounded-xl border border-border bg-card'

// Opens a workflow that an action has just made.
type Created = (workflow: Workflow, message?: string) => void

function ImportDialog({ close, created }: { close: () => void; created: Created }) {
  const [text, setText] = useState('')
  const { busy, run, notice } = useAction()
  // What was asked for still happens, so the dialog stays until it has.
  const dismiss = () => { if (!busy) close() }
  function readFile(file: File) {
    void run(async () => {
      setText('')
      if (file.size > 8 * 1024 * 1024) throw new Error()
      setText(new TextDecoder('utf-8', { fatal: true }).decode(await file.arrayBuffer()))
    }, 'Choose a UTF-8 YAML file up to 8 MiB.')
  }
  return <Dialog title="Import a workflow" onClose={dismiss} actions={<>
    <Button variant="outline" disabled={busy} onClick={dismiss}>Cancel</Button>
    <Button disabled={busy || !text.trim()} aria-busy={busy || undefined} onClick={() => run(
      async () => created(await api.ImportWorkflow(text), 'Imported locally · Review before use'),
      err => safeBackendReason(err, 'yaml') ?? 'Import failed. Check the V1 YAML, step order and required fields.')}>
      Import copy
    </Button>
  </>}>
    <div className="grid gap-3">
      <p className="m-0 text-xs text-muted-foreground">Import saves a new local copy. It does not grant trust, open referenced files or run steps.</p>
      <input type="file" className="m-0 w-full text-xs" aria-label="Choose YAML file" accept=".yaml,.yml" disabled={busy}
        onChange={e => {
          const file = e.target.files?.[0]
          if (file) readFile(file)
          e.target.value = ''
        }} />
      <Label>Workflow YAML<Textarea rows={10} value={text} onChange={e => setText(e.target.value)} /></Label>
      {notice}
    </div>
  </Dialog>
}

function DuplicateDialog({ item, close, created }: { item: WorkflowSummary; close: () => void; created: Created }) {
  const [name, setName] = useState(item.name + ' copy')
  const { busy, run, notice } = useAction()
  const dismiss = () => { if (!busy) close() }
  return <Dialog title="Duplicate workflow" onClose={dismiss} actions={<>
    <Button variant="outline" disabled={busy} onClick={dismiss}>Cancel</Button>
    <Button disabled={busy || !name.trim()} aria-busy={busy || undefined} onClick={() => run(
      async () => created(await api.DuplicateWorkflow(item.id, name)),
      err => safeBackendReason(err) ?? 'Could not duplicate. Refresh the library and try again.')}>
      Create copy
    </Button>
  </>}>
    <div className="grid gap-3">
      <Label>Copy name<Input value={name} onChange={e => setName(e.target.value)} /></Label>
      {notice}
    </div>
  </Dialog>
}

function ExportDialog({ item, close }: { item: WorkflowSummary; close: () => void }) {
  const query = useLoad(useCallback(() => api.ExportWorkflow(item.id), [item.id]))
  return <Dialog title="Export workflow" onClose={close} actions={<>
    {query.data !== undefined && <a className="mr-auto self-center text-primary underline" download="workflow.yaml"
      href={'data:text/yaml;charset=utf-8,' + encodeURIComponent(query.data)}>Download YAML</a>}
    <Button variant="outline" onClick={close}>Close</Button>
  </>}>
    <LoadState query={query} name="the YAML" skeleton={<Skeleton shape="block" />}>
      {yaml => <Label>Exported YAML<Textarea autoFocus rows={12} readOnly value={yaml} onFocus={e => e.target.select()} /></Label>}
    </LoadState>
  </Dialog>
}

function DeleteDialog({ item, close, removed }: { item: WorkflowSummary; close: () => void; removed: () => void }) {
  const { busy, run, notice } = useAction()
  const dismiss = () => { if (!busy) close() }
  return <Dialog title="Delete workflow" onClose={dismiss} actions={<>
    <Button variant="outline" disabled={busy} onClick={dismiss}>Cancel</Button>
    <Button variant="destructive" disabled={busy} aria-busy={busy || undefined} onClick={() => run(async () => {
      await api.RemoveWorkflow(item.id, item.versionId)
      removed()
    }, err => safeBackendReason(err) ?? 'Could not delete this version. Refresh the library and try again.')}>
      Confirm deletion
    </Button>
  </>}>
    <div className="grid gap-3">
      <p className="m-0">Remove “{item.name}” from the library? Existing run snapshots will be kept.</p>
      {notice}
    </div>
  </Dialog>
}

type Open = { action: 'import' } | { action: 'duplicate' | 'export' | 'delete'; item: WorkflowSummary; opener: Element }

export function Library({ active, query, created }: { active: boolean; query: Load<WorkflowSummary[]>; created: Created }) {
  const [open, setOpen] = useState<Open>()
  const focusNext = useFocusNext()
  const close = () => setOpen(undefined)
  // A modal dialog on a hidden screen would leave the whole app inert.
  if (!active && open) close()

  return <>
    <PageHeader>
      <h2>Workflows</h2>
      <Button variant="link" onClick={() => setOpen({ action: 'import' })}>Import YAML</Button>
      <Button data-row="workflows/new" onClick={() => go('Workflows', 'new')}>+ New workflow</Button>
    </PageHeader>
    <section className="page scroll flex-1" aria-label="Workflow library">
      <div className="text-[13px]">
        <div className="mt-1 mb-2 flex min-h-[34px] flex-wrap items-center justify-between gap-3">
          <h3 className="text-[14px]">Local workflows</h3>
          <Button variant="link" data-refresh disabled={query.loading} aria-busy={query.loading || undefined} onClick={query.refresh}>Refresh</Button>
        </div>
        {/* A failed refresh stands above the panel, so the empty message is drawn inside it here. */}
        <LoadState query={query} name="local workflows" skeleton={<div className={cn(panel, skeletonInPanel)}><Skeleton /></div>}>
          {list => <div className={panel}>
            {!list.length && <p className="m-0 px-4 py-3.5 text-muted-foreground">Create a workflow or import a YAML file to get started.</p>}
            {list.map(item => {
              const act = (action: 'duplicate' | 'export' | 'delete') => (event: { currentTarget: Element }) =>
                setOpen({ action, item, opener: event.currentTarget })
              return <div className="flex min-h-[52px] flex-wrap items-center gap-x-2 border-b border-border pr-4 pl-3 last:border-b-0 hover:bg-foreground/4" key={item.id}>
                <button type="button" className="wf-open m-0 flex min-w-0 flex-1 basis-44 flex-col items-start justify-center gap-0 self-stretch rounded-sm border-transparent bg-transparent px-1 py-[7px] text-left text-foreground hover:enabled:bg-transparent"
                  data-row={'workflows/' + item.id} onClick={() => go('Workflows', item.id)}
                  aria-labelledby={'wf-name-' + item.id} aria-describedby={item.description ? 'wf-about-' + item.id : undefined}>
                  <strong id={'wf-name-' + item.id} className="max-w-full truncate text-[14px] font-medium" title={item.name}>{item.name}</strong>
                  {item.description && <small id={'wf-about-' + item.id} className="max-w-full truncate" title={item.description}>{item.description}</small>}
                </button>
                <div className="flex flex-wrap items-center gap-2 py-[7px]">
                  <Button variant="outline" onClick={act('duplicate')}>Duplicate</Button>
                  <Button variant="outline" onClick={act('export')}>Export</Button>
                  <Button variant="destructive" onClick={act('delete')}>Delete</Button>
                </div>
              </div>
            })}
          </div>}
        </LoadState>
      </div>
    </section>
    {/* The shortcuts of the app do not leave a dialog, which would lose what was typed in it. */}
    {open && <div onKeyDown={event => event.stopPropagation()}>
      {open.action === 'import' ? <ImportDialog close={close} created={created} />
        : open.action === 'duplicate' ? <DuplicateDialog item={open.item} close={close} created={created} />
        : open.action === 'export' ? <ExportDialog item={open.item} close={close} />
        : <DeleteDialog item={open.item} close={close} removed={() => {
          // The row with the button that opened this goes away with the next read.
          focusNext('[data-refresh]', open.opener)
          close()
          query.refresh()
        }} />}
    </div>}
  </>
}
