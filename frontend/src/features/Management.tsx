import { useEffect, useId, useLayoutEffect, useRef, useState, type InputHTMLAttributes, type ReactNode } from 'react'
import * as api from '../bindings/github.com/minhntothex/vela/internal/app/management'
import * as local from '../bindings/github.com/minhntothex/vela/internal/app/local'
import { PickWorkspace } from '../bindings/github.com/minhntothex/vela/internal/desktop/service'
import type { CleanupPreview, Detection } from '../bindings/github.com/minhntothex/vela/internal/app/models'
import type { Profile, Project, Preferences as Settings } from '../bindings/github.com/minhntothex/vela/internal/storage/models'
import { Icon } from '../components/Icon'
import { useFocusNext } from '../components/navigation'
import { Button } from '../components/ui/button'
import { Input } from '../components/ui/input'
import { Label } from '../components/ui/label'
import { Select } from '../components/ui/select'
import { Textarea } from '../components/ui/textarea'
import { cn } from '../lib/utils'
import { AGENTS, LEVELS, SWITCHES, type Switch } from './capabilities'
import { ModelFields } from './ModelFields'
import type { Theme } from './Screens'
import { PROFILES_CHANGED } from './workflows/Fields'
import { safeBackendReason } from './workflows/safeBackendReason'

const changed = 'vela-projects-changed'

// One column of hairline rows, without cards.
const column = 'management max-w-[760px] text-[13px] wrap-anywhere'
export const line = 'flex min-h-[52px] flex-wrap items-center gap-x-3 gap-y-1 border-b border-border px-1 py-[7px]'
const grow = 'min-w-0 flex-1 basis-44'
export const facts = 'grid grid-cols-[150px_minmax(0,1fr)] gap-x-4 gap-y-1 border-b border-border px-1 pt-2.5 pb-3.5 text-xs'
const fields = 'grid grid-cols-[repeat(auto-fit,minmax(min(100%,240px),1fr))] items-start gap-x-5 gap-y-3.5'
// The section line spans the column; only the fields under it are narrower.
const formFields = 'mt-3.5 max-w-[640px] ' + fields
const actions = 'col-span-full flex flex-wrap justify-end gap-2'
const note = 'm-0 text-xs text-muted-foreground'
const toggle = 'toggle flex-row items-center gap-2'
const box = 'm-0 size-3.5 flex-none accent-primary'
// Under the label of its radio or checkbox: the box and the gap are 22px.
const explanation = 'mt-1 block pl-[22px]'

export function Section({ title, children }: { title: string; children?: ReactNode }) {
  return <div className="mt-[22px] flex min-h-[34px] flex-wrap items-center justify-between gap-3 border-b border-border pb-1.5">
    <h3 className="text-[13px]">{title}</h3>
    {children}
  </div>
}

function useQuery<T>(read: () => Promise<T>) {
  const [data, set] = useState<T>()
  const [failed, fail] = useState(false)
  const [revision, reload] = useState(0)
  useEffect(() => {
    let current = true
    const refresh = () => reload(n => n + 1)
    window.addEventListener(changed, refresh)
    read().then(value => { if (current) { set(value); fail(false) } },
      () => { if (current) { set(undefined); fail(true) } })
    return () => { current = false; window.removeEventListener(changed, refresh) }
  }, [read, revision])
  return { data, failed, refresh: () => reload(n => n + 1) }
}

function useAction() {
  const [busy, setBusy] = useState(false)
  const [message, show] = useState('')
  async function run(action: () => Promise<void>, error: string | ((err: unknown) => string)) {
    setBusy(true)
    show('')
    try { await action() } catch (err) { show(typeof error === 'string' ? error : error(err)) } finally { setBusy(false) }
  }
  return { busy, run, show, notice: message && <p role="alert" className="col-span-full m-0 py-2 text-warning">{message}</p> }
}

// Serialize preference writes so a late theme response cannot undo a newer selection.
let writes = Promise.resolve()
function persist(action: () => PromiseLike<void>) {
  const result = writes.then(action)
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

async function projects() {
  const [list, active] = await Promise.all([api.ListProjects(), api.ActiveProject()])
  return { list: list ?? [], active }
}
async function selection() {
  const { list, active } = await projects()
  const current = list.find(p => p.id === active)
  if (current) return { current, branch: await local.ProjectBranch(active) }
}

// The shell reads this once: page headers remount with each screen and would flash "Select project".
export function useActiveWorkspace() {
  return useQuery(selection)
}

export function ActiveWorkspace({ data, failed }: { data: Awaited<ReturnType<typeof selection>>; failed: boolean }) {
  return <span className="active-workspace flex min-w-0 items-center gap-2 overflow-hidden"><strong className="block max-w-52 truncate text-foreground">{data?.current.name ?? 'Select project'}</strong>
    <span className="flex min-w-0 items-center gap-1 text-xs wrap-anywhere"><Icon name="branch" size={13} />{failed ? 'Unavailable' : data?.branch || (data ? 'Local folder' : 'Projects')}</span></span>
}

export function RecentProjects({ open }: { open: () => void }) {
  const { data } = useQuery(projects)
  return <>{data?.list.length ? data.list.slice(-3).reverse().map(p =>
    <button type="button" key={p.id} onClick={open}
      className="m-0 flex min-h-[52px] w-full items-center justify-start gap-3 rounded-none border-b border-border px-1 py-[7px] text-left font-normal text-foreground hover:enabled:bg-muted">
      <strong className="block min-w-0 flex-1 truncate font-[550]" title={p.name}>{p.name}</strong>
      <small className="block max-w-[55%] truncate" title={p.id === data.active ? undefined : p.workingDirectory}>{p.id === data.active ? 'Active' : p.workingDirectory}</small>
      <Icon name="right" size={14} /></button>) :
    <Button type="button" variant="link" className="mt-2" onClick={open}>Manage projects</Button>}</>
}

function refs(field: string) {
  return field.split(/[,\s]+/).filter(Boolean)
}
function Environment({ names }: { names: string[] | null }) {
  return <Label className="col-span-full">Environment references<Input name="env" defaultValue={names?.join(', ')} placeholder="API_KEY, CI_USER" />
    <small>Variable names only. Never paste credentials.</small></Label>
}

function Folder({ value, label, update }: { value: string; label: string; update: (s: string) => void }) {
  const { busy, run, notice } = useAction()
  return <div className="col-span-full flex min-w-0 flex-col items-start gap-1">
    <Label className="w-full">{label}<Input value={value} onChange={e => update(e.target.value)} placeholder="/path/to/project" /></Label>
    <Button type="button" variant="link" disabled={busy} onClick={() => run(async () => {
      const path = await PickWorkspace()
      if (path) update(path)
    }, 'Cannot open folder picker.')}>Choose folder…</Button>{notice}</div>
}

function Remove({ name, remove, disabled }: { name: string; remove: () => void; disabled: boolean }) {
  // undefined until asked, so that only a cancelled confirmation takes focus.
  const [confirm, ask] = useState<boolean>()
  return confirm ? <div className="flex flex-wrap justify-end gap-2">
    <Button type="button" variant="outline" autoFocus disabled={disabled} onClick={() => ask(false)}>Cancel</Button>
    <Button type="button" variant="destructive" disabled={disabled} onClick={remove}>Confirm removal</Button>
  </div> : <Button type="button" variant="outline" autoFocus={confirm === false} aria-label={'Remove ' + name}
    disabled={disabled} onClick={() => ask(true)}>Remove</Button>
}

const blankProject: Project = { id: '', name: '', root: '', workingDirectory: '.', defaultProfileId: '', environmentRefs: [], contextFiles: {} }

function ProjectForm({ project, profiles, close, save }: {
  project: Project; profiles: Profile[]; close: () => void; save: (project: Project) => Promise<void>
}) {
  const [root, setRoot] = useState(project.root)
  const { busy, run, notice } = useAction()
  return <form className="mb-2" onSubmit={event => {
    event.preventDefault()
    const data = Object.fromEntries(new FormData(event.currentTarget)) as Record<string, string>
    run(async () => {
      const entries = data.context.split('\n').filter(row => row.trim()).map(row => {
        const i = row.indexOf('=')
        if (i < 1) throw Error()
        return [row.slice(0, i).trim(), row.slice(i + 1).trim()]
      })
      const contextFiles = Object.fromEntries(entries)
      if (Object.keys(contextFiles).length !== entries.length) throw Error()
      const saved = await api.SaveProject({ ...project, root, name: data.name.trim(), workingDirectory: data.dir,
        defaultProfileId: data.profile, environmentRefs: refs(data.env), contextFiles })
      await save(saved)
    }, 'Check the name, folder, relative paths, context entries and variable names.')
  }}>
    <Section title={project.id ? 'Edit project' : 'Add project'} />
    <div className={formFields}>
      <Label className="col-span-full">Project name<Input required autoFocus name="name" defaultValue={project.name} /></Label>
      <Folder label="Project folder" value={root} update={setRoot} />
      <Label>Working directory<Input name="dir" defaultValue={project.workingDirectory} /></Label>
      <Label>Default profile<Select name="profile" defaultValue={project.defaultProfileId}>
        <option value="">No default</option>{profiles.map(p => <option key={p.id} value={p.id}>{p.name}</option>)}
      </Select></Label>
      <Label className="col-span-full">Context files<Textarea name="context" rows={3} placeholder="rules=docs/rules.md"
        defaultValue={Object.entries(project.contextFiles ?? {}).map(([k, v]) => k + '=' + v).join('\n')} />
        <small>One name=relative/path per line, relative to the working directory.</small></Label>
      <Environment names={project.environmentRefs} />
      {notice}
      <div className={actions}><Button type="button" variant="outline" disabled={busy} onClick={close}>Cancel</Button>
        <Button disabled={busy || !root}>Save and select</Button></div>
    </div>
  </form>
}

async function projectData() {
  const [data, profiles, prefs] = await Promise.all([projects(), api.ListProfiles(), api.Settings()])
  return { ...data, profiles: profiles ?? [], defaultRoot: prefs.defaultWorkspace }
}

export function Projects() {
  const { data, failed } = useQuery(projectData)
  const [draft, edit] = useState<Project>()
  // The ID of the project whose form closed last, '' for a new one: its button takes focus back.
  const [left, leave] = useState<string>()
  const focusNext = useFocusNext()
  const { busy, run, notice } = useAction()
  if (!data) return <p className="text-[13px] text-muted-foreground">{failed ? 'Projects unavailable.' : 'Loading projects…'}</p>
  const close = () => { leave(draft?.id); edit(undefined) }
  return <div className={column}>
    <Section title="Local workspaces">
      {!draft && <Button type="button" data-add autoFocus={left === ''} onClick={() => edit({ ...blankProject, root: data.defaultRoot })}>Add project</Button>}
    </Section>
    <p className={note + ' border-b border-border px-1 py-2'}>Removing a project leaves its files on disk.</p>
    {draft && <ProjectForm project={draft} profiles={data.profiles} close={close}
      save={async saved => {
        await run(async () => { await api.SelectProject(saved.id) }, 'Project saved. Select it from the list.')
        window.dispatchEvent(new Event(changed))
        close()
      }} />}
    {notice}
    {!draft && data.list.map(p => <article key={p.id} className={line}>
      <div className={grow}>
        <strong className="block truncate font-[550]" title={p.name}>{p.name}</strong>
        <small className="block truncate font-mono" title={p.root}>{p.root}</small>
      </div>
      {p.id === data.active ? <span className="flex items-center gap-1 text-xs font-[550] text-success"><Icon name="check" size={14} />Active</span> :
        <Button type="button" variant="outline" disabled={busy} onClick={() => run(async () => {
          await api.SelectProject(p.id)
          window.dispatchEvent(new Event(changed))
        }, 'Could not select project.')}>Select</Button>}
      <Button type="button" variant="outline" autoFocus={left === p.id} disabled={busy} onClick={() => edit(p)}>Edit</Button>
      <Remove name={p.name} disabled={busy} remove={() => {
        focusNext('.management [data-add]')
        void run(async () => {
          await api.RemoveProject(p.id)
          window.dispatchEvent(new Event(changed))
        }, 'Could not remove project.')
      }} />
    </article>)}
  </div>
}

const blankProfile: Profile = { id: '', name: '', agent: 'codex', executable: '', model: '', effort: '', permission: 'read-only', environmentRefs: [] }

// The levels and switches each agent has, with what each one does for it.
const LEVEL_TEXT: Record<string, Record<string, string>> = {
  codex: {
    'read-only': 'Codex reads files and runs commands that change nothing, inside its read-only sandbox, without asking.',
    'workspace-write': 'Codex also edits files in the workspace, inside its sandbox without network access. It does not ask.',
  },
  claude: {
    'read-only': 'No built-in tools: Claude cannot open, change or run anything on its own.',
    'read-files': 'Claude reads and searches files in the workspace without asking. Its built-in tools cannot change files or run commands.',
    'workspace-write': 'Claude also edits files in the workspace. It asks before each write unless Edit without asking is on. Its built-in tools run no commands.',
    'run-commands': "Claude also edits files and runs commands. Commands have no sandbox and use your account's access. Vela asks before every command, even with Edit without asking on.",
  },
}
const SWITCH_TEXT: Record<string, Partial<Record<Switch, string>>> = {
  codex: {
    projectInstructions: "Codex loads the project's AGENTS.md files. Your personal ~/.codex/AGENTS.md always applies, with this on or off.",
    mcpServers: 'The servers, plugins and apps of your Codex configuration. Their calls do not ask and run outside the sandbox.',
    skills: "Your own skills and the project's skills.",
  },
  claude: {
    projectInstructions: 'Claude is given CLAUDE.md from the workspace, or AGENTS.md if there is none. Files that it imports are not included.',
    mcpServers: "The servers in the project's .mcp.json. Vela asks before every call.",
  },
}

function Choice({ label, text, ...input }: { label: string; text: string } & InputHTMLAttributes<HTMLInputElement>) {
  const id = useId()
  return <div className="mt-2.5">
    <Label className={toggle}><input {...input} className={box} aria-describedby={id} />{label}</Label>
    <small id={id} className={explanation}>{text}</small>
  </div>
}

// The fieldsets stay plain blocks: in a grid one, WebKit writes a legend one letter a line.
const choices = 'choices col-span-full min-w-0'
const legend = 'text-[13px] font-semibold whitespace-nowrap'

function ProfileForm({ profile, close }: { profile: Profile; close: () => void }) {
  const { busy, run, notice } = useAction()
  const [agent, select] = useState(profile.agent)
  const [permission, allow] = useState(profile.permission || 'read-only')
  const [unasked, ask] = useState(!!profile.editWithoutAsking)
  const [on, turn] = useState<Partial<Record<Switch, boolean>>>(() => ({
    projectInstructions: profile.projectInstructions, mcpServers: profile.mcpServers, skills: profile.skills,
  }))
  const levels = LEVEL_TEXT[agent] ?? {}
  const switches = SWITCH_TEXT[agent] ?? {}
  const editable = agent === 'claude' && (permission === 'workspace-write' || permission === 'run-commands')
  // A switch that is off stays absent, as in profiles saved before it existed.
  const kept = (name: Switch) => (name in switches && on[name]) || undefined
  return <form className="mb-2" onSubmit={event => {
    event.preventDefault()
    const data = Object.fromEntries(new FormData(event.currentTarget)) as Record<string, string>
    run(async () => {
      await api.SaveProfile({ ...profile, name: data.name.trim(), agent, executable: data.path,
        environmentRefs: refs(data.env), model: data.model, effort: data.effort, permission,
        editWithoutAsking: (editable && unasked) || undefined, projectInstructions: kept('projectInstructions'),
        mcpServers: kept('mcpServers'), skills: kept('skills') })
      window.dispatchEvent(new Event(PROFILES_CHANGED))
      close()
    }, err => safeBackendReason(err) ?? 'Could not save the profile. Reopen Agents and try again.')
  }}>
    <Section title={profile.id ? 'Edit profile' : 'Add profile'} />
    <div className={formFields}>
      <Label>Profile name<Input name="name" required autoFocus defaultValue={profile.name}/></Label>
      <Label>Agent<Select value={agent} onChange={e => {
        select(e.target.value)
        // A switch means something else for the other agent, so none carries over.
        ask(false)
        turn({})
        if (!LEVEL_TEXT[e.target.value][permission]) allow('read-only')
      }} disabled={!!profile.id}>
        <option value="codex">Codex</option><option value="claude">Claude Code</option>
      </Select></Label>
      <Label className="col-span-full">Executable path<Input name="path" defaultValue={profile.executable} placeholder={'Search PATH for ' + agent} />
        <small>Use an absolute path if Finder cannot locate the CLI.</small></Label>
      <div className={'col-span-full [&>small]:order-last [&>small]:col-span-full ' + fields} key={agent}>
        <ModelFields agent={agent} model={profile.model} effort={profile.effort} />
      </div>
      <fieldset className={choices}>
        <legend className={legend}>Permission level</legend>
        {!levels[permission] && <p role="alert" className="mt-2.5 mb-0 text-warning">This profile has a level that {AGENTS[agent] ?? agent} does not support. Choose a level.</p>}
        {Object.entries(levels).map(([value, text]) => <Choice key={value} label={LEVELS[value]} text={text}
          type="radio" name="permission" required checked={permission === value}
          onChange={() => { allow(value); ask(false) }} />)}
      </fieldset>
      {editable && <div className="col-span-full">
        <Label className={toggle}><input type="checkbox" className={box} checked={unasked} onChange={e => ask(e.target.checked)} />Edit without asking</Label>
        <small className={explanation}>Claude edits files without asking. Later command steps run the edited code with your account's access.
          Vela still asks for dot files, AGENTS.md, CLAUDE.md, prompt files and context files.</small>
      </div>}
      <fieldset className={choices}>
        <legend className={legend}>Also load</legend>
        {on.skills && !switches.skills && <p className="mt-2.5 mb-0 text-warning">This profile has skills on, which {AGENTS[agent] ?? agent} does not support. Saving turns them off.</p>}
        {(Object.entries(switches) as [Switch, string][]).map(([name, text]) => <Choice key={name} label={SWITCHES[name]} text={text}
          type="checkbox" checked={!!on[name]} onChange={e => turn({ ...on, [name]: e.target.checked })} />)}
      </fieldset>
      <Environment names={profile.environmentRefs} />
      <small className="col-span-full">The installation check sends no prompt.</small>
      {notice}
      <div className={actions}><Button type="button" variant="outline" disabled={busy} onClick={close}>Cancel</Button>
        <Button disabled={busy}>Save profile</Button></div>
    </div>
  </form>
}

function AgentCard({ profile, edit, focusEdit, removing: onRemove, refresh, caps, check, checking }: {
  profile: Profile
  edit: () => void
  focusEdit: boolean
  removing: () => void
  refresh: () => void
  caps?: Detection
  check: () => void
  checking: boolean
}) {
  const { busy: removing, run, notice } = useAction()
  const busy = removing || checking
  const target = `${profile.agent === 'codex' ? 'Codex' : 'Claude Code'} · ${profile.executable || 'Search PATH'}`
  return <section className="border-b border-border pb-2.5">
    <article className={cn(line, 'border-b-0 pb-0')}>
      <div className={grow}>
        <strong className="block truncate font-[550]" title={profile.name}>{profile.name}</strong>
        <small className="block truncate" title={target}>{target}</small>
      </div>
      <Button type="button" variant="link" disabled={busy} onClick={check}>Check CLI</Button>
      <Button type="button" variant="outline" autoFocus={focusEdit} disabled={busy} onClick={edit}>Edit</Button>
      <Remove name={profile.name} disabled={busy} remove={() => {
        onRemove()
        void run(async () => {
          await api.RemoveProfile(profile.id)
          window.dispatchEvent(new Event(PROFILES_CHANGED))
          refresh()
        }, 'Remove project references before deleting this profile.')
      }} />
    </article>
    {notice}
    {(caps?.profileIds?.length ?? 0) > 1 && <small className="block px-1">Check shared with other profiles using this CLI.</small>}
    {caps ? <dl className={cn(facts, 'border-b-0 pb-0')}>
      <dt>Installation</dt><dd className="font-mono">{caps.path}</dd>
      <dt>Version</dt><dd>{caps.version}</dd>
      <dt>Authentication</dt><dd>{caps.authentication}</dd>
      <dt>Interrupt</dt><dd>{caps.interrupt}</dd>
      <dt>Permission requests</dt><dd>{caps.permissions}</dd>
      <dt>Questions</dt><dd>{caps.questions}</dd>
    </dl> : <small className="block px-1">Capabilities unknown until checked.</small>}
  </section>
}

async function profiles() { return (await api.ListProfiles()) ?? [] }

export function Profiles() {
  const { data, failed, refresh } = useQuery(profiles)
  const [draft, edit] = useState<Profile>()
  const [checks, setChecks] = useState<Detection[]>([])
  const [left, leave] = useState<string>()
  const focusNext = useFocusNext()
  const { busy, run, notice } = useAction()
  function check(id: string) {
    return run(async () => {
      setChecks(previous => previous.filter(c => !c.profileIds?.includes(id)))
      const result = await local.DetectProfile(id)
      setChecks(previous => [result, ...previous.filter(c => !c.profileIds?.some(key => result.profileIds?.includes(key)))])
    }, 'Check cancelled or CLI unavailable. Verify the executable path.')
  }
  function reloadProfiles() {
    setChecks([])
    refresh()
  }
  if (!data) return <p className="text-[13px] text-muted-foreground">{failed ? 'Profiles unavailable.' : 'Loading profiles…'}</p>
  return <div className={column}>
    <Section title="Agent profiles">
      {!draft && <Button type="button" data-add autoFocus={left === ''} disabled={busy} onClick={() => edit(blankProfile)}>Add profile</Button>}
    </Section>
    {!draft && notice}
    {!draft && !data.length && <p className="m-0 border-b border-border px-1 py-3.5 text-muted-foreground">Save a Codex or Claude Code profile to check your installation.</p>}
    {draft ? <ProfileForm profile={draft} close={() => { leave(draft.id); edit(undefined); reloadProfiles() }} /> :
      data.map(p => <AgentCard key={p.id} profile={p} edit={() => edit(p)} focusEdit={left === p.id} refresh={reloadProfiles}
        removing={() => focusNext('.management [data-add]')}
        checking={busy} check={() => check(p.id)} caps={checks.find(c => c.profileIds?.includes(p.id))} />)}
  </div>
}

function SettingsForm({ settings, theme, saved }: { settings: Settings; theme: Theme; saved: () => void }) {
  const [workspace, set] = useState(settings.defaultWorkspace)
  const { busy, run, show, notice } = useAction()
  return <form className="mb-2" onSubmit={event => {
    event.preventDefault()
    const data = Object.fromEntries(new FormData(event.currentTarget)) as Record<string, string>
    run(async () => {
      await persist(() => api.SaveSettings({ theme: theme.toLowerCase(), defaultWorkspace: workspace,
        shell: settings.shell, notifications: !!data.notify, maxConcurrentRuns: Number(data.concurrent),
        maxAttempts: settings.maxAttempts, timeoutSeconds: Number(data.timeout), retentionDays: Number(data.days) }))
      saved()
      show('Settings saved.')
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
      <div className={actions}><Button disabled={busy}>Save settings</Button></div>
    </div>
  </form>
}

const bytes = (n: number) => n.toLocaleString() + ' bytes'
async function usage() { return local.StorageUsage() }

function Storage() {
  const { data, failed, refresh } = useQuery(usage)
  const { busy, run, notice, show } = useAction()
  const [preview, set] = useState<CleanupPreview>()
  const focusNext = useFocusNext()
  const back = () => focusNext('.management [data-cleanup="preview"]')
  return <section>
    <Section title="Local storage" />
    {data && <dl className={facts}><dt>Database</dt><dd>{bytes(data.databaseBytes)}</dd>
      <dt>Registered artifacts</dt><dd>{bytes(data.artifactBytes)} · {data.artifactCount} files</dd></dl>}
    {failed && <p className="m-0 py-2 text-muted-foreground">Usage unavailable.</p>}
    <p className={note + ' my-2'}>Cleanup removes expired workflow versions without run snapshots. Projects, artifacts and run history stay intact. SQLite reuses freed space.</p>
    {preview ? <div className="border-b border-border pb-3">
      <strong>{preview.versions} versions · {bytes(preview.bytes)}</strong>
      <p className={note + ' mb-2'}>{preview.retentionDays ? preview.retentionDays + ' days of retention' : 'All versions are retained.'}</p>
      <div className="flex flex-wrap gap-2">
        <Button type="button" variant="outline" data-cleanup="close" disabled={busy} onClick={() => { back(); set(undefined) }}>
          {preview.token ? 'Cancel' : 'Close'}</Button>
        {preview.token && <Button type="button" variant="destructive" disabled={busy} onClick={() => {
          back()
          void run(async () => {
            set(undefined)
            await local.ConfirmCleanup(preview.token, true)
            refresh()
            show('Cleanup complete.')
          }, 'Cleanup could not proceed. Preview again.')
        }}>Confirm cleanup</Button>}
      </div>
    </div> : <Button type="button" variant="link" data-cleanup="preview" disabled={busy} onClick={() => {
      focusNext('.management [data-cleanup="close"]')
      void run(async () => {
        set(await local.PreviewCleanup())
      }, 'Preview unavailable.')
    }}>Preview cleanup</Button>}
    {notice}
  </section>
}

async function preferences() { return api.Settings() }

export function Preferences({ theme }: { theme: Theme }) {
  const { data, failed, refresh } = useQuery(preferences)
  const [warning, warn] = useState(false)
  useEffect(() => {
    const onFailure = () => warn(true)
    window.addEventListener('vela-theme-failed', onFailure)
    return () => window.removeEventListener('vela-theme-failed', onFailure)
  }, [])
  return <div className={column}>
    {warning && <p role="alert" className="m-0 py-2 text-warning">Theme changed for this session only.</p>}
    {failed && <p className="m-0 py-2 text-muted-foreground">Settings unavailable.</p>}
    {data && <SettingsForm settings={data} theme={theme} saved={refresh} />}
    {data && <Storage key={data.retentionDays} />}
  </div>
}
