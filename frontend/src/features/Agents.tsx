import { useId, useState, type InputHTMLAttributes } from 'react'
import * as api from '../bindings/github.com/minhntothex/vela/internal/app/management'
import * as local from '../bindings/github.com/minhntothex/vela/internal/app/local'
import type { Detection } from '../bindings/github.com/minhntothex/vela/internal/app/models'
import type { Profile } from '../bindings/github.com/minhntothex/vela/internal/storage/models'
import { LoadFailed, LoadState, useLoad } from '../components/LoadState'
import { useFocusNext } from '../components/navigation'
import { Skeleton } from '../components/Skeleton'
import { Button } from '../components/ui/button'
import { Input } from '../components/ui/input'
import { Label } from '../components/ui/label'
import { Select } from '../components/ui/select'
import { cn } from '../lib/utils'
import { at, go, useRoute } from '../route'
import { AGENTS, LEVELS, SWITCHES, type Switch } from './capabilities'
import { ModelFields } from './ModelFields'
import { actions, box, column, Environment, explanation, facts, fields, formFields, grow, line, refs, Remove, Section, toggle, useAction } from './shared'
import { PROFILES_CHANGED } from './workflows/Fields'
import { safeBackendReason } from './workflows/safeBackendReason'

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

function AgentCard({ profile, removing: onRemove, refresh, caps, check, checking }: {
  profile: Profile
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
      <Button type="button" variant="outline" data-row={'agents/' + profile.id} disabled={busy} onClick={() => go('Agents', profile.id)}>Edit</Button>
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

// The list, or at `#/agents/new` and `#/agents/:id` the form of one profile.
export function Profiles() {
  const { id } = useRoute()
  const query = useLoad(profiles)
  const [checks, setChecks] = useState<Detection[]>([])
  const focusNext = useFocusNext()
  const { busy, run, notice } = useAction()
  function check(profileID: string) {
    return run(async () => {
      setChecks(previous => previous.filter(c => !c.profileIds?.includes(profileID)))
      const result = await local.DetectProfile(profileID)
      setChecks(previous => [result, ...previous.filter(c => !c.profileIds?.some(key => result.profileIds?.includes(key)))])
    }, 'Check cancelled or CLI unavailable. Verify the executable path.')
  }
  function reloadProfiles() {
    setChecks([])
    query.refresh()
  }
  // A save that ends after the user left the form must not bring them back.
  function close() {
    if (at('Agents', id)) go('Agents')
    reloadProfiles()
  }
  const back = <Button type="button" variant="link" data-page-start onClick={() => go('Agents')}>Back to agents</Button>

  if (id) return <div className={column}>
    <LoadState query={query} name="the profile" skeleton={<Skeleton shape="lines" count={6} />} back={back}>
      {data => {
        const profile = id === 'new' ? blankProfile : data.find(p => p.id === id)
        if (!profile) return <LoadFailed name="the profile" refresh={query.refresh} back={back} />
        return <ProfileForm key={id} profile={profile} close={close} />
      }}
    </LoadState>
  </div>

  return <div className={column}>
    <Section title="Agent profiles">
      {query.data && <Button type="button" data-row="agents/new" disabled={busy} onClick={() => go('Agents', 'new')}>Add profile</Button>}
    </Section>
    {notice}
    <LoadState query={query} name="agent profiles" skeleton={<Skeleton />}
      empty={data => !data.length && 'Save a Codex or Claude Code profile to check your installation.'}>
      {data => data.map(p => <AgentCard key={p.id} profile={p} refresh={reloadProfiles}
        removing={() => focusNext('.management [data-row="agents/new"]')}
        checking={busy} check={() => check(p.id)} caps={checks.find(c => c.profileIds?.includes(p.id))} />)}
    </LoadState>
  </div>
}
