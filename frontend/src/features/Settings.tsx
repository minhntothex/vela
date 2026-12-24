import { useEffect, useLayoutEffect, useRef, useState } from 'react'
import * as api from '../bindings/github.com/minhntothex/vela/internal/app/management'
import * as local from '../bindings/github.com/minhntothex/vela/internal/app/local'
import type { CleanupPreview } from '../bindings/github.com/minhntothex/vela/internal/app/models'
import type { Preferences as Stored } from '../bindings/github.com/minhntothex/vela/internal/storage/models'
import { Icon } from '../components/Icon'
import { LoadState, useLoad } from '../components/LoadState'
import { useFocusNext } from '../components/navigation'
import { Notice } from '../components/Notice'
import { Skeleton } from '../components/Skeleton'
import { Button } from '../components/ui/button'
import { Input } from '../components/ui/input'
import { Label } from '../components/ui/label'
import { actions, box, column, facts, Folder, formFields, line, note, Section, toggle, useAction } from './shared'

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
  return <form className="mb-2" onSubmit={event => {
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

function Storage() {
  const query = useLoad(usage)
  const { busy, run, notice, done } = useAction()
  const [preview, set] = useState<CleanupPreview>()
  const focusNext = useFocusNext()
  const back = () => focusNext('.management [data-cleanup="preview"]')
  return <section>
    <Section title="Local storage" />
    <LoadState query={query} name="storage usage" skeleton={<Skeleton shape="lines" count={2} />}>
      {data => <dl className={facts}><dt>Database</dt><dd>{bytes(data.databaseBytes)}</dd>
        <dt>Registered artifacts</dt><dd>{bytes(data.artifactBytes)} · {data.artifactCount} files</dd></dl>}
    </LoadState>
    <p className={note + ' my-2'}>Cleanup removes expired workflow versions without run snapshots. Projects, artifacts and run history stay intact. SQLite reuses freed space.</p>
    {preview ? <div className="border-b border-border pb-3">
      <strong>{preview.versions} versions · {bytes(preview.bytes)}</strong>
      <p className={note + ' mb-2'}>{preview.retentionDays ? preview.retentionDays + ' days of retention' : 'All versions are retained.'}</p>
      <div className="flex flex-wrap gap-2">
        <Button type="button" variant="outline" data-cleanup="close" disabled={busy} onClick={() => { back(); set(undefined) }}>
          {preview.token ? 'Cancel' : 'Close'}</Button>
        {preview.token && <Button type="button" variant="destructive" disabled={busy} aria-busy={busy || undefined} onClick={() => {
          back()
          void run(async () => {
            // The preview and its button stay while it runs. Its token is spent either way.
            try { await local.ConfirmCleanup(preview.token, true) } finally { set(undefined) }
            query.refresh()
            done('Cleanup complete.')
          }, 'Cleanup could not proceed. Preview again.')
        }}>Confirm cleanup</Button>}
      </div>
    </div> : <Button type="button" variant="link" data-cleanup="preview" disabled={busy} aria-busy={busy || undefined} onClick={() => {
      focusNext('.management [data-cleanup="close"]')
      void run(async () => {
        set(await local.PreviewCleanup())
      }, 'Preview unavailable.')
    }}>Preview cleanup</Button>}
    {notice}
  </section>
}

async function preferences() { return api.Settings() }

function Appearance({ theme, choose }: { theme: Theme; choose: (theme: Theme) => void }) {
  const icons = { Light: 'sun', Dark: 'moon', System: 'monitor' } as const
  return <div className="inline-flex gap-0.5 rounded-md border border-border bg-card p-0.5" role="group" aria-label="Appearance">
    {themes.map(mode => <Button key={mode} variant="ghost" size="icon" aria-pressed={mode === theme} aria-label={mode + ' theme'}
      className="h-[26px] w-auto min-w-[30px] flex-1 rounded-sm text-muted-foreground aria-pressed:bg-muted aria-pressed:text-foreground aria-pressed:shadow-[inset_0_-2px_0_var(--foreground)]"
      title={mode + ' theme'} onClick={() => choose(mode)}><Icon name={icons[mode]} size={16} /></Button>)}
  </div>
}

function Preferences({ theme }: { theme: Theme }) {
  const query = useLoad(preferences)
  return <div className={column}>
    <LoadState query={query} name="settings" skeleton={<Skeleton shape="lines" count={5} />}>
      {data => <>
        <SettingsForm settings={data} theme={theme} saved={query.refresh} />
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
  return <div className="max-w-[760px] text-[13px]">
    <Section title="Appearance" />
    <div className={line}><strong className="flex-1 font-medium">Theme</strong>
      <Appearance theme={theme} choose={mode => { fail(false); choose(mode) }} /></div>
    {failed && <Notice>Theme changed for this session only.</Notice>}
    <Preferences theme={theme} />
    <Section title="Keyboard shortcuts" />
    <dl className={facts}><dt>Switch screen</dt><dd>⌘ 1–6</dd><dt>Toggle sidebar</dt><dd>⌘ B</dd><dt>Select step</dt><dd>↑ or ↓ in the step list</dd>
      <dt>Toggle output</dt><dd>⌘ J</dd><dt>Resize panel</dt><dd>Arrow keys on a divider</dd></dl>
  </div>
}
