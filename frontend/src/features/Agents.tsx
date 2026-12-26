import { Fragment, useId, useRef, useState, type InputHTMLAttributes } from 'react'
import * as api from '../bindings/github.com/minhntothex/vela/internal/app/management'
import * as local from '../bindings/github.com/minhntothex/vela/internal/app/local'
import type { Detection } from '../bindings/github.com/minhntothex/vela/internal/app/models'
import type { Profile } from '../bindings/github.com/minhntothex/vela/internal/storage/models'
import { Icon } from '../components/Icon'
import { LoadFailed, LoadState, useLoad } from '../components/LoadState'
import { useFocusNext } from '../components/navigation'
import { Notice } from '../components/Notice'
import { Skeleton } from '../components/Skeleton'
import { Button } from '../components/ui/button'
import { Input } from '../components/ui/input'
import { Label } from '../components/ui/label'
import { Select } from '../components/ui/select'
import { cn } from '../lib/utils'
import { at, go, useRoute } from '../route'
import { AGENTS, LEVELS, SWITCHES, type Switch } from './capabilities'
import { skeletonInPanel } from './executions/RunRow'
import { ModelFields } from './ModelFields'
import { above, actions, box, column, Environment, explanation, fields, firstTitle, formFields, grow, listPanel, lonePanel, note, refs, Remove, Row, RowName, seam, Section, toggle, useAction, warning } from './shared'
import { PROFILES_CHANGED } from './workflows/Fields'
import { safeBackendReason } from './workflows/safeBackendReason'

const blankProfile: Profile = { id: '', name: '', agent: 'codex', executable: '', model: '', effort: '', permission: 'read-only', environmentRefs: [] }

// What a new profile loads: everything its agent has, except MCP servers.
const defaults = (agent: string): Partial<Record<Switch, boolean>> => ({ projectInstructions: true, skills: agent === 'codex' })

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
  agy: {
    'read-only': 'Antigravity reads files in the project. Vela gives it the list of file names. It cannot search, write files or run commands.',
    'workspace-write': 'Antigravity also writes files in the project and asks before each write. It cannot run commands.',
    'run-commands': "Antigravity also runs commands in its sandbox without network access or your home folder, and asks before every command. Its own file tools change files in the project without asking.",
  },
}
const SWITCH_TEXT: Record<string, Partial<Record<Switch, string>>> = {
  codex: {
    projectInstructions: "Codex loads the project's AGENTS.md files. Your personal ~/.codex/AGENTS.md always applies, with this on or off.",
    mcpServers: 'MCP servers of your Codex configuration. Their calls do not ask and run outside the sandbox.',
    skills: "Your own skills and the project's skills.",
  },
  claude: {
    projectInstructions: 'Claude is given CLAUDE.md from the workspace, or AGENTS.md if there is none. Files that it imports are not included.',
    mcpServers: "The servers in the project's .mcp.json. Vela asks before every call.",
  },
  agy: {
    projectInstructions: 'Vela adds the AGENTS.md at the top of the workspace to the prompt; other instruction files do not load.',
  },
}

function Choice({ label, text, ...input }: { label: string; text?: string } & InputHTMLAttributes<HTMLInputElement>) {
  const id = useId()
  return <div className="mt-2.5">
    <Label className={toggle}><input {...input} className={box} aria-describedby={text && id} />{label}</Label>
    {text && <small id={id} className={explanation}>{text}</small>}
  </div>
}

// The workspace message is about a project, which a wrong executable path is not.
function pathReason(err: unknown) {
  const reason = safeBackendReason(err)
  return reason === safeBackendReason('check the workspace and project-relative paths') ? null : reason
}

type Ticks = { saved: string[]; ticked: string[]; tick: (names: string[]) => void }

// `found` is undefined while the names are unknown, when nothing is marked as missing.
function ServerBoxes({ found, saved, ticked, tick }: Ticks & { found?: string[] }) {
  // A server's name is free text, so no box has a `name` that a form field could collide with.
  return [...new Set([...(found ?? []), ...saved, ...ticked])].map(name =>
    <Label key={name} className={cn(toggle, 'mt-2 items-start')}>
      <input type="checkbox" className={cn(box, 'mt-0.5')} checked={ticked.includes(name)}
        onChange={e => tick(e.target.checked ? [...ticked, name] : ticked.filter(other => other !== name))} />
      <span className="min-w-0 wrap-anywhere">{name}{found && !found.includes(name) && <span className="text-warning"> · Not found</span>}</span>
    </Label>)
}

const claudeServers = () => local.MCPServerNames('claude', '')

function ClaudeServers(ticks: Ticks) {
  const query = useLoad(claudeServers)
  const found = query.data && (query.data.names ?? [])
  const unreadable = query.data?.unreadable ?? []
  return <>
    {unreadable.length > 0 && <Notice tone="warning" className={'mt-2 ' + warning}>Could not read the MCP servers of: {unreadable.join(', ')}.</Notice>}
    <LoadState query={query} name="MCP servers" skeleton={<Skeleton shape="lines" count={2} />}>{() => null}</LoadState>
    <ServerBoxes {...ticks} found={found} />
    {found && !found.length && !unreadable.length && !ticks.saved.length && !ticks.ticked.length &&
      <p className={note + ' mt-2'}>No added project has servers in .mcp.json.</p>}
  </>
}

// Reading the names runs the executable after a native question, so only a press does it.
function CodexServers({ path, ...ticks }: Ticks & { path: string }) {
  const about = useId()
  const [reading, setReading] = useState(false)
  const [result, set] = useState<{ path: string; names?: string[]; failure?: unknown }>()
  // A reply about an executable that is no longer in the form says nothing about this one.
  const shown = result?.path === path ? result : undefined
  const cancelled = safeBackendReason(shown?.failure) === 'check cancelled'
  const answer = !reading && shown?.failure === undefined ? shown?.names : undefined
  async function read() {
    // Names already read stay while it reads again, and when that is cancelled or fails.
    const names = shown?.names
    setReading(true)
    set({ path, names })
    try { set({ path, names: (await local.MCPServerNames('codex', path)).names ?? [] }) }
    catch (failure) { set({ path, names, failure }) }
    finally { setReading(false) }
  }
  return <>
    <p className={note + ' mt-2'}>Servers of plugins and apps cannot be chosen one by one, and are off with a list.</p>
    <Button type="button" variant="outline" className="mt-2" disabled={reading} aria-busy={reading || undefined}
      aria-describedby={about} onClick={() => void read()}>Read server names from Codex</Button>
    <small id={about} className="mt-1 block">Vela asks first, then runs Codex to read the server names. No prompt is sent.</small>
    <div aria-live="polite">
      {cancelled && <p className={note + ' mt-2'}>Reading cancelled.</p>}
      {answer && (answer.length
        ? <span className="sr-only">Server names read: {answer.length}.</span>
        : <p className={note + ' mt-2'}>Codex has no MCP servers to choose.</p>)}
    </div>
    {shown?.failure !== undefined && !cancelled &&
      <Notice>{pathReason(shown.failure) ?? 'Vela could not read the MCP servers of Codex. Verify the executable path.'}</Notice>}
    <ServerBoxes {...ticks} found={shown?.names} />
  </>
}

// The fieldsets stay plain blocks: in a grid one, WebKit writes a legend one letter a line.
const choices = 'choices col-span-full min-w-0'
const legend = 'text-[13px] font-medium whitespace-nowrap'

function ProfileForm({ profile, close }: { profile: Profile; close: () => void }) {
  const { busy, run, notice } = useAction()
  const [agent, select] = useState(profile.agent)
  const [permission, allow] = useState(profile.permission || 'read-only')
  const [unasked, ask] = useState(!!profile.editWithoutAsking)
  const [on, turn] = useState<Partial<Record<Switch, boolean>>>(() => profile.id ? {
    projectInstructions: profile.projectInstructions, mcpServers: profile.mcpServers, skills: profile.skills,
  } : defaults(profile.agent))
  const [path, setPath] = useState(profile.executable)
  // A stored profile with the switch on and no list loads every server.
  const [every, setEvery] = useState(!!profile.mcpServers && !profile.mcpServerNames)
  const [ticked, tick] = useState(profile.mcpServerNames ?? [])
  const [refused, refuse] = useState(false)
  const servers = useRef<HTMLDivElement>(null)
  const levels = LEVEL_TEXT[agent] ?? {}
  const switches = SWITCH_TEXT[agent] ?? {}
  const editable = agent === 'claude' && (permission === 'workspace-write' || permission === 'run-commands')
  // A switch that is off stays absent, as in profiles saved before it existed.
  const kept = (name: Switch) => (name in switches && on[name]) || undefined
  const ticks = { saved: profile.mcpServerNames ?? [], ticked, tick }
  return <form className={firstTitle} onSubmit={event => {
    event.preventDefault()
    const listed = kept('mcpServers') && !every
    if (listed && !ticked.length) {
      refuse(true)
      servers.current?.focus()
      return
    }
    const data = Object.fromEntries(new FormData(event.currentTarget)) as Record<string, string>
    run(async () => {
      await api.SaveProfile({ ...profile, name: data.name.trim(), agent, executable: path,
        environmentRefs: refs(data.env), model: data.model, effort: data.effort, permission,
        editWithoutAsking: (editable && unasked) || undefined, projectInstructions: kept('projectInstructions'),
        mcpServers: kept('mcpServers'), mcpServerNames: listed ? ticked : undefined, skills: kept('skills') })
      window.dispatchEvent(new Event(PROFILES_CHANGED))
      close()
    }, err => safeBackendReason(err) ?? 'Could not save the profile. Reopen Agents and try again.')
  }}>
    <Section title={<span className="block truncate text-[19px]" title={profile.name || undefined}>{profile.id ? profile.name : 'New profile'}</span>} />
    <div className={formFields}>
      <Label>Profile name<Input name="name" required autoFocus defaultValue={profile.name}/></Label>
      <Label>Agent<Select value={agent} onChange={e => {
        select(e.target.value)
        // A switch means something else for the other agent, so none carries over.
        ask(false)
        turn(defaults(e.target.value))
        setEvery(false)
        tick([])
        refuse(false)
        if (!LEVEL_TEXT[e.target.value][permission]) allow('read-only')
      }} disabled={!!profile.id}>
        <option value="codex">Codex</option><option value="claude">Claude Code</option><option value="agy">Antigravity</option>
      </Select></Label>
      <Label className="col-span-full">Executable path<Input className="font-mono text-xs" value={path} onChange={e => setPath(e.target.value)} placeholder={'Search PATH for ' + agent} />
        <small>Use an absolute path if Finder cannot locate the CLI.</small></Label>
      <div className={'col-span-full [&>small]:order-last [&>small]:col-span-full ' + fields} key={agent}>
        <ModelFields agent={agent} model={profile.model} effort={profile.effort} />
      </div>
      {/* The seams stand beside the fieldsets: a line on a fieldset would run through its legend. */}
      <hr className={seam} />
      <fieldset className={choices}>
        <legend className={legend}>Permission level</legend>
        {!levels[permission] && <p role="alert" className={'mt-2.5 mb-0 text-warning ' + warning}>This profile has a level that {AGENTS[agent] ?? agent} does not support. Choose a level.</p>}
        {Object.entries(levels).map(([value, text]) => <Choice key={value} label={LEVELS[value]} text={text}
          type="radio" name="permission" required checked={permission === value}
          onChange={() => { allow(value); ask(false) }} />)}
      </fieldset>
      {editable && <div className="col-span-full">
        <Label className={toggle}><input type="checkbox" className={box} checked={unasked} onChange={e => ask(e.target.checked)} />Edit without asking</Label>
        <small className={explanation}>Claude edits files without asking. Later command steps run the edited code with your account's access.
          Vela still asks for dot files, AGENTS.md, CLAUDE.md, prompt files and context files.</small>
      </div>}
      <hr className={seam} />
      <fieldset className={choices}>
        <legend className={legend}>Also load</legend>
        {on.skills && !switches.skills && <p className={'mt-2.5 mb-0 text-warning ' + warning}>This profile has skills on, which {AGENTS[agent] ?? agent} does not support. Saving turns them off.</p>}
        {(Object.entries(switches) as [Switch, string][]).map(([name, text]) => <Fragment key={name}>
          <Choice label={SWITCHES[name]} text={text} type="checkbox" checked={!!on[name]} onChange={e => {
            turn({ ...on, [name]: e.target.checked })
            // Switched on again, the list starts as it would the first time.
            if (name === 'mcpServers' && e.target.checked) { setEvery(false); tick([]); refuse(false) }
          }} />
          {name === 'mcpServers' && on.mcpServers && <div className="mb-1 pl-[22px]">
            <div role="radiogroup" aria-label="Which MCP servers">
              <Choice label="Only the servers I choose" type="radio" name="mcp-mode" checked={!every} onChange={() => setEvery(false)} />
              <Choice label="Every server" text={agent === 'codex' ? 'Includes the servers of plugins and apps.' : undefined}
                type="radio" name="mcp-mode" checked={every} onChange={() => setEvery(true)} />
            </div>
            {!every && <div ref={servers} role="group" aria-label="MCP servers to use" tabIndex={-1} className="rounded-sm focus-visible:outline-offset-2">
              {refused && !ticked.length && <Notice>Choose at least one MCP server, or turn MCP servers off.</Notice>}
              {agent === 'codex' ? <CodexServers path={path} {...ticks} /> : <ClaudeServers {...ticks} />}
            </div>}
          </div>}
        </Fragment>)}
      </fieldset>
      <hr className={seam} />
      <Environment names={profile.environmentRefs} />
      <small className="col-span-full">The installation check sends no prompt.</small>
      {notice}
      <div className={actions}><Button type="button" variant="outline" disabled={busy} onClick={close}>Cancel</Button>
        <Button disabled={busy} aria-busy={busy || undefined}>Save profile</Button></div>
    </div>
  </form>
}

// What the last Check CLI of one profile said.
type Result = { text: string; tone?: 'success' | 'error'; failed?: boolean; path?: string }

function detected(agent: string, found: Detection): Result {
  const signIn = found.authentication === 'Available' ? 'Signed in'
    : found.authentication === 'Unavailable' ? 'Not signed in' : 'Sign-in not checked'
  const version = found.version === 'Unknown' ? 'version unknown' : found.version
  return { text: `${AGENTS[agent] ?? agent} ${version} · ${signIn}`, path: found.path,
    tone: found.authentication === 'Unavailable' ? 'error' : 'success' }
}

function CheckLine({ result, checking }: { result?: Result; checking: boolean }) {
  if (checking) return <small className="block">Checking</small>
  if (!result) return <small className="block">Capabilities unknown until checked.</small>
  if (result.failed) return <Notice className={cn(above, 'w-fit py-0 text-xs')}>{result.text}</Notice>
  if (!result.tone) return <small className="block">{result.text}</small>
  return <p title={result.path} className={cn(above, 'm-0 flex w-fit items-start gap-1.5 text-xs', result.tone === 'error' ? 'text-destructive' : 'text-success')}>
    <span className="mt-px flex-none"><Icon name={result.tone === 'error' ? 'cross' : 'check'} size={14} /></span>
    <span className="min-w-0">{result.text}</span>
  </p>
}

function AgentRow({ profile, result, checking, check, removing, removed }: {
  profile: Profile
  result?: Result
  // The profile being checked, or nothing. One check runs at a time.
  checking: string
  check: () => void
  removing: () => void
  removed: () => void
}) {
  const { busy, run, notice } = useAction()
  const mine = checking === profile.id
  return <Row>
    <div className={grow}>
      <RowName name={profile.name} detail={profile.executable} row={'agents/' + profile.id} disabled={busy || mine} open={() => go('Agents', profile.id)} />
      <small className="block truncate">
        {AGENTS[profile.agent] ?? profile.agent} · {profile.executable ? <span className="font-mono">{profile.executable}</span> : 'Search PATH'}</small>
    </div>
    <Button type="button" variant="outline" className={above} disabled={busy || !!checking} aria-busy={mine || undefined} onClick={check}>Check CLI</Button>
    <Remove name={profile.name} busy={busy} disabled={mine} remove={() => {
      removing()
      void run(async () => {
        await api.RemoveProfile(profile.id)
        window.dispatchEvent(new Event(PROFILES_CHANGED))
        removed()
      }, 'Remove project references before deleting this profile.')
    }} />
    <div aria-live="polite" className="basis-full"><CheckLine result={result} checking={mine} /></div>
    {notice && <div className="basis-full">{notice}</div>}
  </Row>
}

async function profiles() { return (await api.ListProfiles()) ?? [] }

// The list, or at `#/agents/new` and `#/agents/:id` the form of one profile.
export function Profiles() {
  const { id } = useRoute()
  const query = useLoad(profiles)
  const [results, setResults] = useState<Partial<Record<string, Result>>>({})
  const [checking, setChecking] = useState('')
  const focusNext = useFocusNext()
  async function check(profile: Profile) {
    setChecking(profile.id)
    let result: Result
    try { result = detected(profile.agent, await local.DetectProfile(profile.id)) }
    catch (err) {
      result = safeBackendReason(err) === 'check cancelled' ? { text: 'Check cancelled.' }
        : { text: 'Check failed. ' + (pathReason(err) ?? 'Verify the executable path.'), failed: true }
    }
    setResults(previous => ({ ...previous, [profile.id]: result }))
    setChecking('')
  }
  // A save that ends after the user left the form must not bring them back.
  function close() {
    if (at('Agents', id)) go('Agents')
    // What was checked may no longer be what is saved.
    setResults({})
    query.refresh()
  }
  const back = <Button type="button" variant="link" data-page-start onClick={() => go('Agents')}>Back to agents</Button>

  if (id) return <div className={cn(column, lonePanel, '[&>div]:mt-1')}>
    <LoadState query={query} name="the profile" skeleton={<Skeleton shape="lines" count={6} />} back={back}>
      {data => {
        const profile = id === 'new' ? blankProfile : data.find(p => p.id === id)
        if (!profile) return <LoadFailed name="the profile" refresh={query.refresh} back={back} />
        return <ProfileForm key={id} profile={profile} close={close} />
      }}
    </LoadState>
  </div>

  return <div className={cn(column, firstTitle)}>
    <Section title="Agent profiles">
      {query.data && <Button type="button" data-row="agents/new" onClick={() => go('Agents', 'new')}>Add profile</Button>}
    </Section>
    <div className={cn(listPanel, skeletonInPanel)}>
      <LoadState query={query} name="agent profiles" skeleton={<Skeleton />}
        empty={data => !data.length && 'Save a Codex or Claude Code profile to check your installation.'}>
        {data => data.map(p => <AgentRow key={p.id} profile={p} result={results[p.id]} checking={checking}
          check={() => void check(p)} removed={query.refresh}
          removing={() => focusNext('.management [data-row="agents/new"]')} />)}
      </LoadState>
    </div>
  </div>
}
