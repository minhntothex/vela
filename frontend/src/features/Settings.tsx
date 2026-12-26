import { useEffect, useLayoutEffect, useRef, useState } from 'react'
import * as api from '../bindings/github.com/minhntothex/vela/internal/app/management'
import * as local from '../bindings/github.com/minhntothex/vela/internal/app/local'
import * as runs from '../bindings/github.com/minhntothex/vela/internal/app/runs'
import type { CleanupPreview } from '../bindings/github.com/minhntothex/vela/internal/app/models'
import type { CommitIdentity, Preferences as Stored } from '../bindings/github.com/minhntothex/vela/internal/storage/models'
import { Icon } from '../components/Icon'
import { LoadState, useLoad } from '../components/LoadState'
import { useFocusNext } from '../components/navigation'
import { Notice } from '../components/Notice'
import { Skeleton } from '../components/Skeleton'
import { Button } from '../components/ui/button'
import { Input } from '../components/ui/input'
import { Label } from '../components/ui/label'
import { segment, segments } from '../components/ui/segments'
import { cn } from '../lib/utils'
import { actions, box, column, facts, fields, firstTitle, Folder, formFields, grow, line, listPanel, lonePanel, note, panel, Remove, Row, Section, toggle, useAction } from './shared'
import { safeBackendReason } from './workflows/safeBackendReason'

export const themes = ['Light', 'Dark', 'System'] as const
export type Theme = typeof themes[number]

// Serialize preference writes so a late theme response cannot undo a newer selection.
let writes = Promise.resolve()
function persist(action: () => PromiseLike<void>) {
  const result = writes.then(action)
  // Only keeps the queue going: the caller gets the failure through `result`.
  writes = result.catch(() => {})
  return result
}

export function useAppearance() {
  const [theme, set] = useState<Theme>('System')
  const edited = useRef(false)
  useEffect(() => {
    let mounted = true
    writes.then(() => api.Settings()).then(p => {
      if (mounted && !edited.current) set(p.theme === 'dark' ? 'Dark' : p.theme === 'light' ? 'Light' : 'System')
    // Silent here: the Settings page loads the same preferences and shows that failure.
    }).catch(() => {})
    return () => { mounted = false }
  }, [])
  // The tokens live on the document element. The stylesheet derives color-scheme from the class.
  useLayoutEffect(() => {
    const system = window.matchMedia?.('(prefers-color-scheme: dark)')
    const apply = () => {
      document.documentElement.classList.toggle('dark', theme === 'Dark' || (theme === 'System' && Boolean(system?.matches)))
    }
    apply()
    if (theme !== 'System') return
    system?.addEventListener('change', apply)
    return () => system?.removeEventListener('change', apply)
  }, [theme])
  function choose(next: Theme) {
    edited.current = true
    set(next)
    persist(() => local.SetTheme(next.toLowerCase())).catch(() => {
      window.dispatchEvent(new Event('vela-theme-failed'))
    })
  }
  return [theme, choose] as const
}

function SettingsForm({ settings, theme, saved }: { settings: Stored; theme: Theme; saved: () => void }) {
  const [workspace, set] = useState(settings.defaultWorkspace)
  const { busy, run, done, notice } = useAction()
  return <form onSubmit={event => {
    event.preventDefault()
    const data = Object.fromEntries(new FormData(event.currentTarget)) as Record<string, string>
    run(async () => {
      await persist(() => api.SaveSettings({ theme: theme.toLowerCase(), defaultWorkspace: workspace,
        shell: settings.shell, notifications: !!data.notify, maxConcurrentRuns: Number(data.concurrent),
        maxAttempts: settings.maxAttempts, timeoutSeconds: Number(data.timeout), retentionDays: Number(data.days) }))
      saved()
      done('Settings saved.')
    }, 'Check the workspace and run limits.')
  }}>
    <Section title="Run defaults" />
    <div className={formFields}>
      <Folder label="Default workspace" value={workspace} update={set} />
      <Label>Concurrent runs<Input name="concurrent" type="number" min={1} required defaultValue={settings.maxConcurrentRuns}/></Label>
      <Label>Timeout in seconds<Input name="timeout" type="number" min={0} required defaultValue={settings.timeoutSeconds}/></Label>
      <Label>Retention in days<Input name="days" type="number" min={0} required defaultValue={settings.retentionDays}/></Label>
      <small className="col-span-full">Zero disables the default timeout or keeps all versions. Retries require a repeatable step. Imported workflows require review.</small>
      <Label className={'col-span-full ' + toggle}><input type="checkbox" className={box} name="notify" defaultChecked={settings.notifications}/>Notifications</Label>
      {notice}
      <div className={actions}><Button disabled={busy} aria-busy={busy || undefined}>Save settings</Button></div>
    </div>
  </form>
}

const bytes = (n: number) => n.toLocaleString() + ' bytes'
async function usage() { return local.StorageUsage() }
async function worktreeUsage() { return runs.WorktreeUsage() }
async function agySessionUsage() { return runs.AGYSessionUsage() }
async function commitIdentities() { return (await api.ListCommitIdentities()) ?? [] }

function CommitIdentityForm({ initial, cancel, saved }: {
  initial: CommitIdentity
  cancel: () => void
  saved: (from: Element | null) => void
}) {
  const [name, setName] = useState(initial.name)
  const [email, setEmail] = useState(initial.email)
  const { busy, run, notice } = useAction()
  return <form className="border-b border-border px-4 py-3 last:border-b-0"
    onKeyDown={event => {
      if (event.key === 'Escape') {
        event.preventDefault()
        cancel()
      }
    }}
    onSubmit={event => {
      event.preventDefault()
      const from = document.activeElement
      void run(async () => {
        await api.SaveCommitIdentity({ id: initial.id, name, email })
        saved(from)
      }, err => safeBackendReason(err) ?? 'Could not save the identity.')
    }}>
    <div className={fields}>
      <Label>Name<Input autoFocus value={name} onChange={e => setName(e.target.value)} /></Label>
      <Label>Email<Input className="font-mono text-xs" value={email} onChange={e => setEmail(e.target.value)} /></Label>
      {notice}
      <div className="col-span-full flex flex-wrap justify-end gap-2">
        <Button type="button" variant="outline" disabled={busy} onClick={cancel}>Cancel</Button>
        <Button type="submit" variant="outline" disabled={busy} aria-busy={busy || undefined}>Save identity</Button>
      </div>
    </div>
  </form>
}

function CommitIdentityRow({ item, onEdit, onRemoved }: {
  item: CommitIdentity
  onEdit: () => void
  onRemoved: (from: Element | null) => void
}) {
  const { busy, run, notice } = useAction()
  return <Row>
    <div className={grow}>
      <strong className="block truncate text-[14px] font-medium" title={item.name}>{item.name}</strong>
      <small className="block truncate font-mono" title={item.email}>{item.email}</small>
    </div>
    <div className="flex flex-wrap items-center justify-end gap-2">
      <Button type="button" variant="outline" data-identity={'edit-' + item.id} disabled={busy}
        aria-label={'Edit ' + item.name} onClick={onEdit}>Edit</Button>
      <Remove name={item.name} busy={busy} remove={() => {
        const from = document.activeElement
        void run(async () => {
          await api.RemoveCommitIdentity(item.id)
          onRemoved(from)
        }, err => safeBackendReason(err) ?? 'Could not remove identity.')
      }} />
    </div>
    {notice && <div className="basis-full">{notice}</div>}
  </Row>
}

function CommitIdentities() {
  const query = useLoad(commitIdentities)
  const [editing, setEditing] = useState<{ kind: 'add' } | { kind: 'edit'; item: CommitIdentity } | null>(null)
  const focusNext = useFocusNext()
  const closeTo = (selector: string) => {
    focusNext(selector)
    setEditing(null)
  }
  return <section>
    <Section title="Commit identities">
      {query.data && <Button type="button" variant="outline" data-identity="add"
        onClick={() => setEditing({ kind: 'add' })}>Add identity</Button>}
    </Section>
    <p className={note + ' mb-2'}>Vela uses these only for commits that you approve in Vela. It never changes your Git configuration.</p>
    <div className={listPanel}>
      <LoadState query={query} name="commit identities" skeleton={<Skeleton shape="lines" count={2} />}
        empty={data => !data.length && editing?.kind !== 'add' && 'No identities yet. Commits use what Git gives them.'}>
        {data => <>
          {data.map(item => editing?.kind === 'edit' && editing.item.id === item.id
            ? <CommitIdentityForm key={'edit-' + item.id} initial={item}
              cancel={() => closeTo(`.management [data-identity="edit-${item.id}"]`)}
              saved={from => {
                focusNext(`.management [data-identity="edit-${item.id}"]`, from)
                setEditing(null)
                query.refresh()
              }} />
            : <CommitIdentityRow key={item.id} item={item}
              onEdit={() => setEditing({ kind: 'edit', item })}
              onRemoved={from => {
                focusNext('.management [data-identity="add"]', from)
                query.refresh()
              }} />)}
          {editing?.kind === 'add' && <CommitIdentityForm key="add" initial={{ id: '', name: '', email: '' }}
            cancel={() => closeTo('.management [data-identity="add"]')}
            saved={from => {
              focusNext('.management [data-identity="add"]', from)
              setEditing(null)
              query.refresh()
            }} />}
        </>}
      </LoadState>
    </div>
  </section>
}

function Storage() {
  const query = useLoad(usage)
  const worktrees = useLoad(worktreeUsage)
  const agySessions = useLoad(agySessionUsage)
  const { busy, run, notice, done } = useAction()
  const [worktreeError, setWorktreeError] = useState('')
  const [preview, set] = useState<CleanupPreview>()
  const focusNext = useFocusNext()
  const back = () => focusNext('.management [data-cleanup="preview"]')
  return <section>
    <Section title="Local storage" />
    <div className={panel}>
      {/* The skeleton and a failed load stand in the panel; the facts run to its edges. */}
      <div className="border-b border-border [&>div]:px-4 [&>div]:py-2">
        <LoadState query={query} name="storage usage" skeleton={<Skeleton shape="lines" count={2} />}>
          {data => <dl className={facts}><div><dt>Database</dt><dd>{bytes(data.databaseBytes)}</dd></div>
            <div><dt>Registered artifacts</dt><dd>{bytes(data.artifactBytes)} · {data.artifactCount} files</dd></div></dl>}
        </LoadState>
      </div>
      <div className="border-b border-border px-4 py-3">
        <LoadState query={worktrees} name="worktree storage" skeleton={<Skeleton shape="lines" count={1} />}>
          {data => <div className="flex flex-col items-start gap-2">
            <div className="grid w-full grid-cols-[150px_minmax(0,1fr)] gap-x-4 text-xs">
              <span className="text-muted-foreground">Worktrees</span>
              <span className={data.count > 0 ? 'font-mono' : 'text-muted-foreground'}>
                {data.count === 0
                  ? 'No worktrees.'
                  : `${data.count === 1 ? '1 worktree' : `${data.count} worktrees`} · ${bytes(data.bytes)}`}
              </span>
            </div>
            {data.unlisted > 0 && <p className={note}>
              {data.unlisted} of them {data.unlisted === 1 ? 'belongs' : 'belong'} to no run. Vela does not remove these.
            </p>}
            {data.count > 0 && <Button type="button" variant="outline" onClick={() => {
              setWorktreeError('')
              void runs.ShowWorktreesFolder().catch(err => {
                setWorktreeError(safeBackendReason(err) ?? 'Could not open the worktrees folder in Finder.')
              })
            }}>Show in Finder</Button>}
            {worktreeError && <Notice>{worktreeError}</Notice>}
          </div>}
        </LoadState>
      </div>
      <div className="border-b border-border px-4 py-3">
        <LoadState query={agySessions} name="Antigravity session storage" skeleton={<Skeleton shape="lines" count={1} />}>
          {data => <div className="grid w-full grid-cols-[150px_minmax(0,1fr)] gap-x-4 text-xs">
            <span className="text-muted-foreground">Antigravity sessions</span>
            <span className={data.count > 0 ? 'font-mono' : 'text-muted-foreground'}>
              {data.count === 0
                ? 'No kept sessions.'
                : `${data.count === 1 ? '1 session' : `${data.count} sessions`} · ${bytes(data.bytes)}`}
            </span>
          </div>}
        </LoadState>
      </div>
      <div className="flex flex-col items-start gap-2 px-4 py-3">
        <p className={note}>Cleanup removes expired workflow versions without run snapshots, and Antigravity sessions of finished runs, after the retention time. Projects, artifacts and run history stay intact. SQLite reuses freed space.</p>
        {preview ? <div>
          <strong>
            {preview.versions} versions
            {preview.agyFolders ? ` · ${preview.agyFolders} Antigravity ${preview.agyFolders === 1 ? 'session' : 'sessions'}` : ''}
            {' · '}{bytes(preview.bytes)}
          </strong>
          <p className={note + ' mb-2'}>{preview.retentionDays ? preview.retentionDays + ' days of retention' : 'Retention is 0 days, so versions and sessions of runs are kept.'}</p>
          <div className="flex flex-wrap gap-2">
            <Button type="button" variant="outline" data-cleanup="close" disabled={busy} onClick={() => { back(); set(undefined) }}>
              {preview.token ? 'Cancel' : 'Close'}</Button>
            {preview.token && <Button type="button" variant="destructive" disabled={busy} aria-busy={busy || undefined} onClick={() => {
              back()
              void run(async () => {
                // The preview and its button stay while it runs. Its token is spent either way.
                try { await local.ConfirmCleanup(preview.token, true) } finally { set(undefined) }
                query.refresh()
                agySessions.refresh()
                done('Cleanup complete.')
              }, 'Cleanup could not proceed. Preview again.')
            }}>Confirm cleanup</Button>}
          </div>
        </div> : <Button type="button" variant="outline" data-cleanup="preview" disabled={busy} aria-busy={busy || undefined} onClick={() => {
          focusNext('.management [data-cleanup="close"]')
          void run(async () => {
            set(await local.PreviewCleanup())
          }, 'Preview unavailable.')
        }}>Preview cleanup</Button>}
        {notice}
      </div>
    </div>
  </section>
}

async function preferences() { return api.Settings() }

function Appearance({ theme, choose }: { theme: Theme; choose: (theme: Theme) => void }) {
  const icons = { Light: 'sun', Dark: 'moon', System: 'monitor' } as const
  return <div className={segments} role="group" aria-label="Appearance">
    {themes.map(mode => <button key={mode} type="button" aria-pressed={mode === theme} aria-label={mode + ' theme'}
      className={segment} title={mode + ' theme'} onClick={() => choose(mode)}><Icon name={icons[mode]} size={16} /></button>)}
  </div>
}

function Preferences({ theme }: { theme: Theme }) {
  const query = useLoad(preferences)
  return <div className={cn(column, lonePanel, '[&>div]:mt-[22px]')}>
    <LoadState query={query} name="settings" skeleton={<Skeleton shape="lines" count={5} />}>
      {data => <>
        <SettingsForm settings={data} theme={theme} saved={query.refresh} />
        <CommitIdentities />
        <Storage key={data.retentionDays} />
      </>}
    </LoadState>
  </div>
}

export function Settings({ theme, choose }: { theme: Theme; choose: (theme: Theme) => void }) {
  const [failed, fail] = useState(false)
  useEffect(() => {
    const onFailure = () => fail(true)
    window.addEventListener('vela-theme-failed', onFailure)
    return () => window.removeEventListener('vela-theme-failed', onFailure)
  }, [])
  return <div className={cn('max-w-[760px] text-[13px]', firstTitle)}>
    <Section title="Appearance" />
    <div className={panel}><div className={line}><strong className="flex-1 font-medium">Theme</strong>
      <Appearance theme={theme} choose={mode => { fail(false); choose(mode) }} /></div></div>
    {failed && <Notice>Theme changed for this session only.</Notice>}
    <Preferences theme={theme} />
    <Section title="Keyboard shortcuts" />
    {/* Sentences and key names, not what a machine wrote. */}
    <dl className={cn(panel, facts, '[&_dd]:font-sans')}>
      {[['Switch screen', '⌘ 1–6'], ['Toggle sidebar', '⌘ B'], ['Select step', '↑ or ↓ in the step list'], ['Toggle output', '⌘ J'], ['Resize panel', 'Arrow keys on a divider']]
        .map(([name, keys]) => <div key={name}><dt>{name}</dt><dd>{keys}</dd></div>)}
    </dl>
  </div>
}
