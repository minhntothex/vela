// What the pages share: panels, section titles, list rows and forms.
import { useState, type ReactNode } from 'react'
import { PickWorkspace } from '../bindings/github.com/minhntothex/vela/internal/desktop/service'
import { Notice } from '../components/Notice'
import { Button } from '../components/ui/button'
import { Input } from '../components/ui/input'
import { Label } from '../components/ui/label'

export const PROJECTS_CHANGED = 'vela-projects-changed'
export const AUTO_RESUME_NOTICE = 'If a usage limit stops a read-only step, Vela resumes the run by itself after the reset, at most 3 times.'

export const column = 'management text-[13px] wrap-anywhere'
// On the first child of a page: its title stands 8px below the page header.
export const firstTitle = '[&>:first-child]:mt-1'
export const panel = 'overflow-hidden rounded-xl border border-border bg-card'
export const line = 'flex min-h-[52px] flex-wrap items-center gap-x-3 gap-y-1 border-b border-border px-4 py-2 last:border-b-0'
// The panel of a list draws what `LoadState` puts in it: a failed load and the empty message.
export const listPanel = panel + ' [&>p]:border-b-0 [&>p]:px-4 [&>div:not([data-slot])]:px-4 [&>div:not([data-slot])]:py-2 [&>div:not([data-slot]):not(:last-child)]:border-b [&>div:not([data-slot]):not(:last-child)]:border-border'
// Around a `LoadState` whose content brings its own panels: the skeleton and the failure get one.
export const lonePanel = '[&>div]:max-w-[760px] [&>div]:rounded-xl [&>div]:border [&>div]:border-border [&>div]:bg-card [&>div]:px-4 [&>div]:py-2'
export const grow = 'min-w-0 flex-1 basis-44'
// Rows of a name and its value, each pair in a `div`.
export const facts = 'text-xs [&_dd]:font-mono [&>div]:grid [&>div]:grid-cols-[150px_minmax(0,1fr)] [&>div]:gap-x-4 [&>div]:border-b [&>div]:border-border [&>div]:px-4 [&>div]:py-2 [&>div:last-child]:border-b-0'
export const fields = 'grid grid-cols-[repeat(auto-fit,minmax(min(100%,240px),1fr))] items-start gap-x-5 gap-y-3.5'
// A form is one panel of a readable width.
export const formFields = 'max-w-[760px] rounded-xl border border-border bg-card p-4 ' + fields
// Between two groups of fields, from edge to edge of the panel.
export const seam = 'col-span-full -mx-4 border-border'
export const actions = 'col-span-full -mx-4 -mb-4 flex flex-wrap justify-end gap-2 border-t border-border px-4 py-3'
export const note = 'm-0 text-xs text-muted-foreground'
export const warning = 'rounded-md bg-warning/10 px-3 py-2'
export const toggle = 'flex-row items-center gap-2'
export const box = 'm-0 size-3.5 flex-none accent-primary'
// Under the label of its radio or checkbox: the box and the gap are 22px.
export const explanation = 'mt-1 block pl-[22px]'

export function Section({ title, children }: { title: ReactNode; children?: ReactNode }) {
  return <div className="mt-[22px] mb-2 flex min-h-[34px] flex-wrap items-center justify-between gap-3">
    <h3 className="min-w-0 text-[14px]">{title}</h3>
    {children}
  </div>
}

export function useAction() {
  const [busy, setBusy] = useState(false)
  const [message, set] = useState<{ text: string; tone: 'error' | 'success' }>()
  const done = (text: string) => set({ text, tone: 'success' })
  async function run(action: () => Promise<void>, error: string | ((err: unknown) => string)) {
    setBusy(true)
    set(undefined)
    try { await action() } catch (err) {
      set({ text: typeof error === 'string' ? error : error(err), tone: 'error' })
    } finally { setBusy(false) }
  }
  return { busy, run, done, notice: message && <Notice tone={message.tone} className="col-span-full">{message.text}</Notice> }
}

// A list row that opens its record. The name is the button, its hit area covers the row and the
// whole row lights up, so whatever else is pressed or hovered on the row sits above that area.
export const above = 'relative z-10'

export function Row({ children }: { children: ReactNode }) {
  return <article className={line + ' relative hover:bg-foreground/4'}>{children}</article>
}

// `detail` is the line under the name. The button covers it, so the button's title carries it.
export function RowName({ name, detail, row, open, disabled }: { name: string; detail?: string; row: string; open: () => void; disabled: boolean }) {
  return <button type="button" data-row={row} title={detail ? name + '\n' + detail : name} disabled={disabled} onClick={open}
    className="m-0 max-w-full justify-start rounded-sm p-0 text-left text-[14px] font-medium text-foreground after:absolute after:inset-0 hover:enabled:bg-transparent focus-visible:outline-offset-2">
    <span className="min-w-0 truncate">{name}</span>
  </button>
}

export function refs(field: string) {
  return field.split(/[,\s]+/).filter(Boolean)
}

export function Environment({ names }: { names: string[] | null }) {
  return <Label className="col-span-full">Environment references<Input name="env" defaultValue={names?.join(', ')} placeholder="API_KEY, CI_USER" />
    <small>Variable names only. Never paste credentials.</small></Label>
}

export function Folder({ value, label, update }: { value: string; label: string; update: (s: string) => void }) {
  const { busy, run, notice } = useAction()
  return <div className="col-span-full flex min-w-0 flex-col items-start gap-1.5">
    <Label className="w-full">{label}<Input className="font-mono text-xs" value={value} onChange={e => update(e.target.value)} placeholder="/path/to/project" /></Label>
    <Button type="button" variant="outline" disabled={busy} aria-busy={busy || undefined} onClick={() => run(async () => {
      const path = await PickWorkspace()
      if (path) update(path)
    }, 'Cannot open folder picker.')}>Choose folder…</Button>{notice}</div>
}

// busy: the removal is running. disabled: something else on the row is.
export function Remove({ name, remove, busy, disabled }: { name: string; remove: () => void; busy: boolean; disabled?: boolean }) {
  // undefined until asked, so that only a cancelled confirmation takes focus.
  const [confirm, ask] = useState<boolean>()
  const off = busy || disabled
  return confirm ? <div className={above + ' flex flex-wrap justify-end gap-2'}>
    <Button type="button" variant="outline" autoFocus disabled={off} onClick={() => ask(false)}>Cancel</Button>
    <Button type="button" variant="destructive" disabled={off} aria-busy={busy || undefined} onClick={remove}>Confirm removal</Button>
  </div> : <Button type="button" variant="destructive" className={above} autoFocus={confirm === false} aria-label={'Remove ' + name}
    disabled={off} onClick={() => ask(true)}>Remove</Button>
}
