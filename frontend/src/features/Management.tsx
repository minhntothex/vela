import { useEffect, useId, useRef, useState, type InputHTMLAttributes } from 'react'
import * as api from '../bindings/github.com/minhntothex/vela/internal/app/management'
import * as local from '../bindings/github.com/minhntothex/vela/internal/app/local'
import { PickWorkspace } from '../bindings/github.com/minhntothex/vela/internal/desktop/service'
import type { CleanupPreview, Detection } from '../bindings/github.com/minhntothex/vela/internal/app/models'
import type { Profile, Project, Preferences as Settings } from '../bindings/github.com/minhntothex/vela/internal/storage/models'
import { Icon } from '../components/Icon'
import { AGENTS, LEVELS, SWITCHES, type Switch } from './capabilities'
import type { Theme } from './Screens'
import { PROFILES_CHANGED } from './workflows/Fields'
import { safeBackendReason } from './workflows/safeBackendReason'
import './management.css'

const changed = 'vela-projects-changed'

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
  return { busy, run, show, notice: message && <p role="alert">{message}</p> }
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

export function ActiveWorkspace() {
  const { data, failed } = useQuery(selection)
  return <span className="active-workspace"><strong>{data?.current.name ?? 'Select project'}</strong>
    <small><Icon name="branch" size={13} />{failed ? 'Unavailable' : data?.branch || (data ? 'Local folder' : 'Projects')}</small></span>
}

export function RecentProjects({ open }: { open: () => void }) {
  const { data } = useQuery(projects)
  return <>{data?.list.length ? data.list.slice(-3).reverse().map(p =>
    <button className="row" key={p.id} onClick={open}><Icon name="Projects"/><strong>{p.name}</strong>
      <small>{p.id === data.active ? 'Active' : p.workingDirectory}</small><Icon name="right"/></button>) :
    <button className="link" onClick={open}>Manage projects</button>}</>
}

function refs(field: string) {
  return field.split(/[,\s]+/).filter(Boolean)
}
function Environment({ names }: { names: string[] | null }) {
  return <label>Environment references<input name="env" defaultValue={names?.join(', ')} placeholder="API_KEY, CI_USER" />
    <small>Variable names only. Never paste credentials.</small></label>
}

function Folder({ value, label, update }: { value: string; label: string; update: (s: string) => void }) {
  const { busy, run, notice } = useAction()
  return <div><label>{label}<input value={value} onChange={e => update(e.target.value)} placeholder="/path/to/project" /></label>
    <button type="button" className="link" disabled={busy} onClick={() => run(async () => {
      const path = await PickWorkspace()
      if (path) update(path)
    }, 'Cannot open folder picker.')}>Choose folder…</button>{notice}</div>
}

function Remove({ name, remove, disabled }: { name: string; remove: () => void; disabled: boolean }) {
  const [confirm, ask] = useState(false)
  return confirm ? <div className="actions">
    <button disabled={disabled} onClick={() => ask(false)}>Cancel</button>
    <button className="danger" disabled={disabled} onClick={remove}>Confirm removal</button>
  </div> : <button aria-label={'Remove ' + name} disabled={disabled} onClick={() => ask(true)}>Remove</button>
}

const blankProject: Project = { id: '', name: '', root: '', workingDirectory: '.', defaultProfileId: '', environmentRefs: [], contextFiles: {} }

function ProjectForm({ project, profiles, close, save }: {
  project: Project; profiles: Profile[]; close: () => void; save: (project: Project) => Promise<void>
}) {
  const [root, setRoot] = useState(project.root)
  const { busy, run, notice } = useAction()
  return <form onSubmit={event => {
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
    <h3>{project.id ? 'Edit project' : 'Add project'}</h3>
    <label>Project name<input required name="name" defaultValue={project.name} /></label>
    <Folder label="Project folder" value={root} update={setRoot} />
    <div className="fields">
      <label>Working directory<input name="dir" defaultValue={project.workingDirectory} /></label>
      <label>Default profile<select name="profile" defaultValue={project.defaultProfileId}>
        <option value="">No default</option>{profiles.map(p => <option key={p.id} value={p.id}>{p.name}</option>)}
      </select></label>
    </div>
    <label>Context files<textarea name="context" rows={3} placeholder="rules=docs/rules.md"
      defaultValue={Object.entries(project.contextFiles ?? {}).map(([k, v]) => k + '=' + v).join('\n')} />
      <small>One name=relative/path per line, relative to the working directory.</small></label>
    <Environment names={project.environmentRefs} />
    {notice}
    <div className="actions"><button type="button" disabled={busy} onClick={close}>Cancel</button>
      <button className="action" disabled={busy || !root}>Save and select</button></div>
  </form>
}

async function projectData() {
  const [data, profiles, prefs] = await Promise.all([projects(), api.ListProfiles(), api.Settings()])
  return { ...data, profiles: profiles ?? [], defaultRoot: prefs.defaultWorkspace }
}

export function Projects() {
  const { data, failed } = useQuery(projectData)
  const [draft, edit] = useState<Project>()
  const { busy, run, notice } = useAction()
  if (!data) return <p>{failed ? 'Projects unavailable.' : 'Loading projects…'}</p>
  return <div className="management">
    <div className="label-line"><h3>Local workspaces</h3>
      {!draft && <button className="action" onClick={() => edit({ ...blankProject, root: data.defaultRoot })}>Add project</button>}</div>
    <small>Removing a project leaves its files on disk.</small>
    {draft && <ProjectForm project={draft} profiles={data.profiles} close={() => edit(undefined)}
      save={async saved => {
        await run(async () => { await api.SelectProject(saved.id) }, 'Project saved. Select it from the list.')
        window.dispatchEvent(new Event(changed))
        edit(undefined)
      }} />}
    {notice}
    {!draft && data.list.map(p => <article key={p.id}>
      <div><strong>{p.name}</strong><small>{p.root}</small></div>
      <div className="actions">
        {p.id === data.active ? <span className="selected">Active</span> :
          <button disabled={busy} onClick={() => run(async () => {
            await api.SelectProject(p.id)
            window.dispatchEvent(new Event(changed))
          }, 'Could not select project.')}>Select</button>}
        <button disabled={busy} onClick={() => edit(p)}>Edit</button>
        <Remove name={p.name} disabled={busy} remove={() => run(async () => {
          await api.RemoveProject(p.id)
          window.dispatchEvent(new Event(changed))
        }, 'Could not remove project.')} />
      </div>
    </article>)}
  </div>
}

const blankProfile: Profile = { id: '', name: '', agent: 'codex', executable: '', model: '', effort: '', permission: 'read-only', environmentRefs: [] }

// Refresh from `codex debug models --bundled` (codex 0.179.0) and `claude --help` model aliases.
const knownModels: Record<string, string[]> = {
  codex: ['gpt-6.3-astra', 'gpt-6.2-sol', 'gpt-6.2-astra', 'gpt-6-astra', 'gpt-6.1-sol', 'gpt-6.1-terra',
    'gpt-6-sol', 'gpt-6-luna', 'gpt-5.6-sol', 'gpt-5.6-terra', 'gpt-5.6-luna', 'gpt-5.5'],
  claude: ['fable', 'opus', 'sonnet', 'haiku'],
}

function ModelField({ agent, model }: { agent: string; model: string }) {
  const known = knownModels[agent] ?? []
  const [choice, choose] = useState(!model || known.includes(model) ? model : 'custom')
  return <>
    <label>Model<select name={choice === 'custom' ? undefined : 'model'} value={choice} onChange={e => choose(e.target.value)}>
      <option value="">CLI default</option>
      {known.map(id => <option key={id}>{id}</option>)}
      <option value="custom">Custom…</option>
    </select></label>
    {agent === 'codex' && <small>Your account may not have access to every listed Codex model.</small>}
    {choice === 'custom' && <label>Model ID<input name="model" required defaultValue={known.includes(model) ? '' : model}
      pattern={String.raw`[A-Za-z0-9][A-Za-z0-9._:\/\-]*(\[1m\])?`} title="Enter a model ID or alias without spaces or leading flags." /></label>}
  </>
}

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
  return <div>
    <label className="toggle"><input {...input} aria-describedby={id} />{label}</label>
    <small id={id}>{text}</small>
  </div>
}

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
  return <form onSubmit={event => {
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
    <h3>{profile.id ? 'Edit profile' : 'Add profile'}</h3>
    <div className="fields">
      <label>Profile name<input name="name" required defaultValue={profile.name}/></label>
      <label>Agent<select value={agent} onChange={e => {
        select(e.target.value)
        // A switch means something else for the other agent, so none carries over.
        ask(false)
        turn({})
        if (!LEVEL_TEXT[e.target.value][permission]) allow('read-only')
      }} disabled={!!profile.id}>
        <option value="codex">Codex</option><option value="claude">Claude Code</option>
      </select></label>
    </div>
    <label>Executable path<input name="path" defaultValue={profile.executable} placeholder={'Search PATH for ' + agent} />
      <small>Use an absolute path if Finder cannot locate the CLI.</small></label>
    <div className="fields" key={agent}>
      <ModelField agent={agent} model={profile.model} />
      <label>Effort<select name="effort" defaultValue={profile.effort}>
        <option value="">CLI default</option>
        {['low', 'medium', 'high', 'xhigh'].map(level => <option key={level}>{level}</option>)}
        {agent === 'claude' && <option>max</option>}
      </select></label>
    </div>
    <fieldset className="choices">
      <legend>Permission level</legend>
      {!levels[permission] && <p role="alert">This profile has a level that {AGENTS[agent] ?? agent} does not support. Choose a level.</p>}
      {Object.entries(levels).map(([value, text]) => <Choice key={value} label={LEVELS[value]} text={text}
        type="radio" name="permission" required checked={permission === value}
        onChange={() => { allow(value); ask(false) }} />)}
    </fieldset>
    {editable && <>
      <label className="toggle"><input type="checkbox" checked={unasked} onChange={e => ask(e.target.checked)} />Edit without asking</label>
      <small>Claude edits files without asking. Later command steps run the edited code with your account's access.
        Vela still asks for dot files, AGENTS.md, CLAUDE.md, prompt files and context files.</small>
    </>}
    <fieldset className="choices">
      <legend>Also load</legend>
      {on.skills && !switches.skills && <p>This profile has skills on, which {AGENTS[agent] ?? agent} does not support. Saving turns them off.</p>}
      {(Object.entries(switches) as [Switch, string][]).map(([name, text]) => <Choice key={name} label={SWITCHES[name]} text={text}
        type="checkbox" checked={!!on[name]} onChange={e => turn({ ...on, [name]: e.target.checked })} />)}
    </fieldset>
    <Environment names={profile.environmentRefs} />
    <small>The installation check sends no prompt.</small>
    {notice}
    <div className="actions"><button type="button" disabled={busy} onClick={close}>Cancel</button>
      <button className="action" disabled={busy}>Save profile</button></div>
  </form>
}

function AgentCard({ profile, edit, refresh, caps, check, checking }: {
  profile: Profile
  edit: () => void
  refresh: () => void
  caps?: Detection
  check: () => void
  checking: boolean
}) {
  const { busy: removing, run, notice } = useAction()
  const busy = removing || checking
  return <section>
    <article>
      <div><strong>{profile.name}</strong><small>{profile.agent === 'codex' ? 'Codex' : 'Claude Code'} · {profile.executable || 'Search PATH'}</small></div>
      <div className="actions">
        <button className="link" disabled={busy} onClick={check}>Check CLI</button>
        <button disabled={busy} onClick={edit}>Edit</button>
        <Remove name={profile.name} disabled={busy} remove={() => run(async () => {
          await api.RemoveProfile(profile.id)
          window.dispatchEvent(new Event(PROFILES_CHANGED))
          refresh()
        }, 'Remove project references before deleting this profile.')} />
      </div>
    </article>
    {notice}
    {(caps?.profileIds?.length ?? 0) > 1 && <small>Check shared with other profiles using this CLI.</small>}
    {caps ? <dl>
      <dt>Installation</dt><dd>{caps.path}</dd>
      <dt>Version</dt><dd>{caps.version}</dd>
      <dt>Authentication</dt><dd>{caps.authentication}</dd>
      <dt>Interrupt</dt><dd>{caps.interrupt}</dd>
      <dt>Permission requests</dt><dd>{caps.permissions}</dd>
      <dt>Questions</dt><dd>{caps.questions}</dd>
    </dl> : <small>Capabilities unknown until checked.</small>}
  </section>
}

async function profiles() { return (await api.ListProfiles()) ?? [] }

export function Profiles() {
  const { data, failed, refresh } = useQuery(profiles)
  const [draft, edit] = useState<Profile>()
  const [checks, setChecks] = useState<Detection[]>([])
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
  if (!data) return <p>{failed ? 'Profiles unavailable.' : 'Loading profiles…'}</p>
  return <div className="management">
    <div className="label-line"><h3>Agent profiles</h3>
      {!draft && <button className="action" disabled={busy} onClick={() => edit(blankProfile)}>Add profile</button>}</div>
    {!draft && notice}
    {!draft && !data.length && <p>Save a Codex or Claude Code profile to check your installation.</p>}
    {draft ? <ProfileForm profile={draft} close={() => { edit(undefined); reloadProfiles() }} /> :
      data.map(p => <AgentCard key={p.id} profile={p} edit={() => edit(p)} refresh={reloadProfiles}
        checking={busy} check={() => check(p.id)} caps={checks.find(c => c.profileIds?.includes(p.id))} />)}
  </div>
}

function SettingsForm({ settings, theme, saved }: { settings: Settings; theme: Theme; saved: () => void }) {
  const [workspace, set] = useState(settings.defaultWorkspace)
  const { busy, run, show, notice } = useAction()
  return <form onSubmit={event => {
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
    <h3>Run defaults</h3>
    <div className="fields">
      <Folder label="Default workspace" value={workspace} update={set} />
      <label>Concurrent runs<input name="concurrent" type="number" min={1} required defaultValue={settings.maxConcurrentRuns}/></label>
      <label>Timeout in seconds<input name="timeout" type="number" min={0} required defaultValue={settings.timeoutSeconds}/></label>
      <label>Retention in days<input name="days" type="number" min={0} required defaultValue={settings.retentionDays}/></label>
    </div>
    <small>Zero disables the default timeout or keeps all versions. Retries require a repeatable step. Imported workflows require review.</small>
    <label className="toggle"><input type="checkbox" name="notify" defaultChecked={settings.notifications}/>Notifications</label>
    {notice}
    <div className="actions"><button className="action" disabled={busy}>Save settings</button></div>
  </form>
}

const bytes = (n: number) => n.toLocaleString() + ' bytes'
async function usage() { return local.StorageUsage() }

function Storage() {
  const { data, failed, refresh } = useQuery(usage)
  const { busy, run, notice, show } = useAction()
  const [preview, set] = useState<CleanupPreview>()
  return <section>
    <h3>Local storage</h3>
    {data && <dl><dt>Database</dt><dd>{bytes(data.databaseBytes)}</dd>
      <dt>Registered artifacts</dt><dd>{bytes(data.artifactBytes)} · {data.artifactCount} files</dd></dl>}
    {failed && <p>Usage unavailable.</p>}
    <p>Cleanup removes expired workflow versions without run snapshots. Projects, artifacts and run history stay intact. SQLite reuses freed space.</p>
    {preview ? <div className="preview">
      <strong>{preview.versions} versions · {bytes(preview.bytes)}</strong>
      <p>{preview.retentionDays ? preview.retentionDays + ' days of retention' : 'All versions are retained.'}</p>
      <div className="actions">
        <button disabled={busy} onClick={() => set(undefined)}>{preview.token ? 'Cancel' : 'Close'}</button>
        {preview.token && <button disabled={busy} className="danger" onClick={() => run(async () => {
          set(undefined)
          await local.ConfirmCleanup(preview.token, true)
          refresh()
          show('Cleanup complete.')
        }, 'Cleanup could not proceed. Preview again.')}>Confirm cleanup</button>}
      </div>
    </div> : <button className="link" disabled={busy} onClick={() => run(async () => {
      set(await local.PreviewCleanup())
    }, 'Preview unavailable.')}>Preview cleanup</button>}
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
  return <div className="management">
    {warning && <p role="alert">Theme changed for this session only.</p>}
    {failed && <p>Settings unavailable.</p>}
    {data && <SettingsForm settings={data} theme={theme} saved={refresh} />}
    {data && <Storage key={data.retentionDays} />}
  </div>
}
