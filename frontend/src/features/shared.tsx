// What the Projects, Agents and Settings pages share.
import { useState, type ReactNode } from 'react'
import { PickWorkspace } from '../bindings/github.com/minhntothex/vela/internal/desktop/service'
import { Notice } from '../components/Notice'
import { Button } from '../components/ui/button'
import { Input } from '../components/ui/input'
import { Label } from '../components/ui/label'

export const PROJECTS_CHANGED = 'vela-projects-changed'

// One column of hairline rows, without cards.
export const column = 'management max-w-[760px] text-[13px] wrap-anywhere'
export const line = 'flex min-h-[52px] flex-wrap items-center gap-x-3 gap-y-1 border-b border-border px-1 py-[7px]'
export const grow = 'min-w-0 flex-1 basis-44'
export const facts = 'grid grid-cols-[150px_minmax(0,1fr)] gap-x-4 gap-y-1 border-b border-border px-1 pt-2.5 pb-3.5 text-xs'
export const fields = 'grid grid-cols-[repeat(auto-fit,minmax(min(100%,240px),1fr))] items-start gap-x-5 gap-y-3.5'
// The section line spans the column; only the fields under it are narrower.
export const formFields = 'mt-3.5 max-w-[640px] ' + fields
export const actions = 'col-span-full flex flex-wrap justify-end gap-2'
export const note = 'm-0 text-xs text-muted-foreground'
export const toggle = 'toggle flex-row items-center gap-2'
export const box = 'm-0 size-3.5 flex-none accent-primary'
// Under the label of its radio or checkbox: the box and the gap are 22px.
export const explanation = 'mt-1 block pl-[22px]'

export function Section({ title, children }: { title: ReactNode; children?: ReactNode }) {
  return <div className="mt-[22px] flex min-h-[34px] flex-wrap items-center justify-between gap-3 border-b border-border pb-1.5">
    <h3 className="text-[13px]">{title}</h3>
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
  return <article className={line + ' relative hover:bg-muted'}>{children}</article>
}

export function RowName({ name, row, open, disabled }: { name: string; row: string; open: () => void; disabled: boolean }) {
  return <button type="button" data-row={row} title={name} disabled={disabled} onClick={open}
    className="m-0 max-w-full justify-start rounded-sm p-0 text-left font-medium text-foreground after:absolute after:inset-0 hover:enabled:bg-transparent focus-visible:outline-offset-2">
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
  return <div className="col-span-full flex min-w-0 flex-col items-start gap-1">
    <Label className="w-full">{label}<Input value={value} onChange={e => update(e.target.value)} placeholder="/path/to/project" /></Label>
    <Button type="button" variant="link" disabled={busy} aria-busy={busy || undefined} onClick={() => run(async () => {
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
  </div> : <Button type="button" variant="outline" className={above} autoFocus={confirm === false} aria-label={'Remove ' + name}
    disabled={off} onClick={() => ask(true)}>Remove</Button>
}
