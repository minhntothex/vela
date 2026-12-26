import { act, cleanup, configure, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import type { CommitIdentity, Profile, Project, Preferences } from '../bindings/github.com/minhntothex/vela/internal/storage/models'
import { Vela } from '../Vela'
import { safeBackendReason } from './workflows/safeBackendReason'

const invoke = vi.hoisted(() => vi.fn())
vi.mock('@wailsio/runtime', () => ({ Call: { ByName: invoke } }))

// The default second is too short when the whole suite runs on a busy machine.
configure({ asyncUtilTimeout: 10_000 })

let projects: Project[], profiles: Profile[], identities: CommitIdentity[], settings: Preferences

beforeEach(() => {
  window.history.replaceState(null, '', '/')
  projects = []
  profiles = []
  identities = []
  settings = { theme: 'dark', notifications: false, defaultWorkspace: '', shell: '', retentionDays: 0,
    maxAttempts: 1, maxConcurrentRuns: 1, timeoutSeconds: 0 }
  invoke.mockReset().mockImplementation(async (method: string, value: unknown) => {
    switch (method.split('.').pop()) {
      case 'ListProjects': return projects
      case 'PickWorkspace': return '/demo'
      case 'SaveProject': {
        const p = { ...value as Project, id: (value as Project).id || 'p1' }
        projects = [p]
        return p
      }
      case 'RemoveProject': projects = []; return
      case 'ListProfiles': return profiles
      case 'SaveProfile': profiles = [{ ...value as Profile, id: 'c1' }]; return profiles[0]
      case 'ListCommitIdentities': return identities
      case 'SaveCommitIdentity': {
        const item = value as CommitIdentity
        const saved = { id: item.id || 'id-' + (identities.length + 1), name: item.name.trim(), email: item.email.trim() }
        const index = identities.findIndex(other => other.id === saved.id)
        if (index < 0) identities = [...identities, saved]
        else identities = identities.map(other => other.id === saved.id ? saved : other)
        return saved
      }
      case 'RemoveCommitIdentity': identities = identities.filter(item => item.id !== value); return
      case 'ProjectGitIdentity': return { name: 'Example Person', email: 'person@example.com', found: true }
      case 'DetectProfile': return { profileIds: [value], path: '/demo/codex', version: '0.177.3', authentication: 'Unknown' }
      case 'MCPServerNames': return { names: ['browser', 'tickets'], unreadable: [] }
      case 'Settings': return settings
      case 'SaveSettings': settings = value as Preferences; return
      case 'SetTheme': settings = { ...settings, theme: String(value) }; return
      case 'StorageUsage': return { artifactBytes: 512, artifactCount: 1, databaseBytes: 4096 }
      case 'WorktreeUsage': return { folder: '/worktrees', count: 0, bytes: 0, unlisted: 0 }
      case 'AGYSessionUsage': return { count: 0, bytes: 0 }
      case 'ShowWorktreesFolder': return
      case 'PreviewCleanup': return { token: 'ticket', versions: 2, retentionDays: 7, bytes: 350 }
      case 'ConfirmCleanup': return
      // Overview shows its projects with its runs, from one load.
      case 'ListRuns': return { items: [], nextCursor: '', hasMore: false }
      default: throw Error(method)
    }
  })
})

afterEach(cleanup)

async function start(page: string) {
  render(<Vela info={Promise.resolve({ platform: 'darwin', architecture: 'arm64' })}/>)
  await screen.findByText('Desktop connected · darwin/arm64')
  fireEvent.click(within(screen.getByRole('navigation')).getByRole('button', { name: page }))
}
const click = async (name: string) => fireEvent.click(await screen.findByRole('button', { name }))
const change = (label: string | RegExp, value: string) => fireEvent.change(screen.getByLabelText(label), { target: { value } })
const calls = (name: string) => invoke.mock.calls.filter(([method]) => method.endsWith('.' + name))
// What the last profile save sent. The call sends JSON, which leaves out undefined fields.
const sent = () => JSON.parse(JSON.stringify(calls('SaveProfile').slice(-1)[0][1]))
// Answers one method differently for the rest of the test.
function on(name: string, reply: (...args: string[]) => unknown) {
  const answer = invoke.getMockImplementation()!
  invoke.mockImplementation(async (method: string, ...args: string[]) =>
    method.endsWith('.' + name) ? reply(...args) : answer(method, ...args))
}

test('profile Save displays approved causes and hides arbitrary service errors', async () => {
  await start('Agents')
  await click('Add profile')
  change('Profile name', 'Reader')
  for (const message of [
    'Remove environment references from the agent profile. Vela cannot apply them.',
    'That profile name is already in use. Choose another name.',
    'Enter an absolute executable path or leave it blank to search PATH.',
    'Enter a model ID or alias without spaces or leading flags.',
    'Unsupported effort for this agent. Edit the profile or use the CLI default.',
  ]) {
    invoke.mockRejectedValueOnce(new Error(message))
    await click('Save profile')
    await screen.findByText(message)
  }
  invoke.mockRejectedValueOnce(new Error('private diagnostic'))
  await click('Save profile')
  await screen.findByText(/Could not save the profile/)
  expect(screen.queryByText(/private diagnostic/)).toBeNull()
})

test('saves a picked workspace and removes it after confirmation', async () => {
  await start('Projects')
  await click('Add project')
  change('Project name', 'Demo')
  await click('Choose folder…')
  await screen.findByDisplayValue('/demo')
  change(/Context files/, 'rules=rules.md')
  await click('Save project')
  await screen.findByRole('button', { name: 'Remove Demo' })
  expect(projects[0].contextFiles).toEqual({ rules: 'rules.md' })
  cleanup()
  await start('Projects')
  await click('Remove Demo')
  expect(projects).toHaveLength(1)
  await click('Confirm removal')
  await screen.findByText('Add a project to run workflows in it.')
  expect(projects).toHaveLength(0)
})

const demo: Project = { id: 'p1', name: 'Demo', root: '/demo', workingDirectory: '.', defaultProfileId: '', environmentRefs: [], contextFiles: {} }

test('a recent project on Overview opens its own page', async () => {
  projects = [demo]
  await start('Overview')
  fireEvent.click((await screen.findByText('Demo')).closest('button')!)
  expect(window.location.hash).toBe('#/projects/p1')
  await screen.findByDisplayValue('/demo')
})

const custom = (id: string) => { change('Model', 'custom'); change('Model ID', id) }

test('offers known models per agent and opens a saved unknown model as custom', async () => {
  profiles = [{ id: 'c1', name: 'Old', agent: 'claude', executable: '', model: 'claude-next-9', effort: '', permission: 'read-only', environmentRefs: [] }]
  await start('Agents')
  await click('Old')
  expect((screen.getByLabelText('Model') as HTMLSelectElement).value).toBe('custom')
  expect((screen.getByLabelText('Model ID') as HTMLInputElement).value).toBe('claude-next-9')
  expect(screen.queryByRole('option', { name: 'gpt-5.5' })).toBeNull()
  await click('Save profile')
  await screen.findByRole('button', { name: 'Old' })
  expect(profiles[0]).toMatchObject({ model: 'claude-next-9' })
  await click('Old')
  change('Model', '')
  expect(screen.queryByLabelText('Model ID')).toBeNull()
  await click('Save profile')
  await screen.findByRole('button', { name: 'Old' })
  expect(profiles[0]).toMatchObject({ model: '' })
})

test('switching agents resets model and effort and offers max only for Claude', async () => {
  await start('Agents')
  await click('Add profile')
  change('Profile name', 'Planner')
  screen.getByText(/access to every listed Codex model/)
  expect(screen.queryByRole('option', { name: 'max' })).toBeNull()
  custom('synthetic')
  change('Effort', 'xhigh')
  change('Agent', 'claude')
  expect(screen.queryByText(/access to every listed Codex model/)).toBeNull()
  expect((screen.getByLabelText('Model') as HTMLSelectElement).value).toBe('')
  expect((screen.getByLabelText('Effort') as HTMLSelectElement).value).toBe('')
  change('Model', 'sonnet')
  change('Effort', 'max')
  level('Workspace write')
  await click('Save profile')
  await screen.findByRole('button', { name: 'Planner' })
  expect(profiles[0]).toMatchObject({ agent: 'claude', model: 'sonnet', effort: 'max', permission: 'workspace-write' })
})

const level = (name: string) => fireEvent.click(screen.getByRole('radio', { name }))
const box = (name: string) => screen.queryByRole('checkbox', { name }) as HTMLInputElement | null
const names = (role: 'radio' | 'checkbox') => screen.queryAllByRole(role).map(input => input.closest('label')!.textContent)
const ticked = () => screen.queryAllByRole('checkbox', { checked: true }).map(input => input.closest('label')!.textContent)
const old = { id: 'c1', name: 'Old', executable: '', model: '', effort: '', environmentRefs: [] }

test('each agent offers its own levels and switches, each with a description', async () => {
  await start('Agents')
  await click('Add profile')
  screen.getByRole('heading', { name: 'New profile' })
  expect(screen.queryByText('Agent profiles')).toBeNull()
  const described = () => [...screen.queryAllByRole('radio'), ...screen.queryAllByRole('checkbox')]
    .map(input => document.getElementById(input.getAttribute('aria-describedby') ?? '')?.textContent)
  expect(names('radio')).toEqual(['Read-only', 'Workspace write'])
  expect(names('checkbox')).toEqual(['Project instructions', 'MCP servers', 'Skills'])
  screen.getByRole('group', { name: 'Permission level' })
  screen.getByRole('group', { name: 'Also load' })
  expect(described()).toHaveLength(5)
  expect(described().join()).toMatch(/~\/\.codex\/AGENTS\.md always applies.*Codex configuration\. Their calls do not ask and run outside the sandbox/)
  change('Agent', 'claude')
  expect(names('radio')).toEqual(['Read-only', 'Read files', 'Workspace write', 'Run commands'])
  expect(names('checkbox')).toEqual(['Project instructions', 'MCP servers'])
  expect(described()).toEqual([
    expect.stringMatching(/No built-in tools/),
    expect.stringMatching(/reads and searches files in the workspace without asking/),
    expect.stringMatching(/asks before each write/),
    expect.stringMatching(/no sandbox and use your account's access\. Vela asks before every command/),
    expect.stringMatching(/CLAUDE\.md/),
    expect.stringMatching(/\.mcp\.json\. Vela asks before every call/),
  ])
  level('Run commands')
  fireEvent.click(box('Edit without asking')!)
  level('Read files')
  expect(box('Edit without asking')).toBeNull()
  level('Run commands')
  expect(box('Edit without asking')!.checked).toBe(false)
})

test('a new profile loads everything but MCP servers, and changing its agent sets the other defaults', async () => {
  await start('Agents')
  await click('Add profile')
  change('Profile name', 'Mover')
  expect(ticked()).toEqual(['Project instructions', 'Skills'])
  fireEvent.click(box('Skills')!)
  fireEvent.click(box('MCP servers')!)
  level('Every server')
  change('Agent', 'claude')
  expect(ticked()).toEqual(['Project instructions'])
  fireEvent.click(box('MCP servers')!)
  expect((screen.getByRole('radio', { name: 'Only the servers I choose' }) as HTMLInputElement).checked).toBe(true)
  fireEvent.click(await screen.findByRole('checkbox', { name: 'browser' }))
  level('Run commands')
  fireEvent.click(box('Project instructions')!)
  change('Agent', 'codex')
  expect((screen.getByRole('radio', { name: 'Read-only' }) as HTMLInputElement).checked).toBe(true)
  expect(ticked()).toEqual(['Project instructions', 'Skills'])
  change('Agent', 'claude')
  fireEvent.click(box('MCP servers')!)
  await screen.findByRole('checkbox', { name: 'browser' })
  expect(box('browser')!.checked).toBe(false)
  fireEvent.click(box('MCP servers')!)
  await click('Save profile')
  await screen.findByRole('button', { name: 'Mover' })
  expect(sent()).toEqual({ id: '', name: 'Mover', agent: 'claude', executable: '',
    model: '', effort: '', permission: 'read-only', environmentRefs: [], projectInstructions: true })
})

test.each(['codex', 'claude'])('an old %s profile saved unchanged keeps the new fields absent', async agent => {
  const stored = { ...old, agent, permission: 'workspace-write' }
  profiles = [stored]
  await start('Agents')
  await click('Old')
  screen.getByRole('heading', { name: 'Old' })
  expect(ticked()).toEqual([])
  await click('Save profile')
  await screen.findByRole('button', { name: 'Old' })
  expect(sent()).toEqual(stored)
})

test('a stored level or switch the agent does not have can be seen and fixed', async () => {
  profiles = [{ ...old, agent: 'codex', permission: 'run-commands' }]
  await start('Agents')
  await click('Old')
  screen.getByText('This profile has a level that Codex does not support. Choose a level.')
  expect(screen.queryAllByRole('radio', { checked: true })).toHaveLength(0)
  await click('Save profile')
  expect(calls('SaveProfile')).toHaveLength(0)
  level('Workspace write')
  await click('Save profile')
  await screen.findByRole('button', { name: 'Old' })
  expect(profiles[0]).toMatchObject({ permission: 'workspace-write' })
  cleanup()
  profiles = [{ ...old, agent: 'claude', permission: 'read-only', skills: true }]
  await start('Agents')
  await click('Old')
  screen.getByText('This profile has skills on, which Claude Code does not support. Saving turns them off.')
  await click('Save profile')
  await screen.findByRole('button', { name: 'Old' })
  expect(profiles[0].skills).toBeUndefined()
})

test('editing without asking is offered only for Claude with workspace write and cleared by a change', async () => {
  await start('Agents')
  await click('Add profile')
  change('Profile name', 'Writer')
  const option = () => screen.queryByLabelText('Edit without asking') as HTMLInputElement | null
  level('Workspace write')
  expect(option()).toBeNull()
  change('Agent', 'claude')
  expect(option()!.checked).toBe(false)
  screen.getByText(/Later command steps run the edited code with your account's access\./)
  fireEvent.click(option()!)
  level('Read-only')
  expect(option()).toBeNull()
  level('Workspace write')
  expect(option()!.checked).toBe(false)
  fireEvent.click(option()!)
  change('Agent', 'codex')
  expect(option()).toBeNull()
  change('Agent', 'claude')
  expect(option()!.checked).toBe(false)
  fireEvent.click(option()!)
  await click('Save profile')
  await screen.findByRole('button', { name: 'Writer' })
  expect(profiles[0]).toMatchObject({ agent: 'claude', permission: 'workspace-write', editWithoutAsking: true })
})

async function newProfile(agent: 'codex' | 'claude') {
  await start('Agents')
  await click('Add profile')
  change('Profile name', 'Reader')
  change('Agent', agent)
}
const read = () => click('Read server names from Codex')
const servers = () => fireEvent.click(box('MCP servers')!)

test.each([
  ['every server', { agent: 'codex', mcpServers: true }],
  ['a list', { agent: 'claude', mcpServers: true, mcpServerNames: ['tickets', 'gone'] }],
])('a stored profile with %s saved unchanged sends exactly what was stored', async (_, extra) => {
  const stored = { ...old, permission: 'read-only', ...extra }
  profiles = [stored]
  await start('Agents')
  await click('Old')
  const list = 'mcpServerNames' in extra
  expect((screen.getByRole('radio', { name: list ? 'Only the servers I choose' : 'Every server' }) as HTMLInputElement).checked).toBe(true)
  if (list) {
    await screen.findByRole('checkbox', { name: 'browser' })
    expect(calls('MCPServerNames')[0].slice(1)).toEqual(['claude', ''])
    expect(ticked()).toEqual(['MCP servers', 'tickets', 'gone · Not found'])
    // An unticked name that is not found stays on the list to be ticked again.
    const gone = screen.getByRole('checkbox', { name: /^gone/ }) as HTMLInputElement
    fireEvent.click(gone)
    expect(gone.checked).toBe(false)
    fireEvent.click(gone)
  }
  await click('Save profile')
  await screen.findByRole('button', { name: 'Old' })
  expect(sent()).toEqual(stored)
})

test('a switch turned on again starts with a list that has nothing chosen', async () => {
  profiles = [{ ...old, agent: 'claude', permission: 'read-only', mcpServers: true }]
  await start('Agents')
  await click('Old')
  expect((screen.getByRole('radio', { name: 'Every server' }) as HTMLInputElement).checked).toBe(true)
  servers()
  servers()
  expect((screen.getByRole('radio', { name: 'Only the servers I choose' }) as HTMLInputElement).checked).toBe(true)
  await screen.findByRole('checkbox', { name: 'browser' })
  expect(ticked()).toEqual(['MCP servers'])
})

test('chosen servers are saved as a list, and every server without one', async () => {
  // A server may carry the name of a form field.
  on('MCPServerNames', () => ({ names: ['path', 'browser'], unreadable: [] }))
  await newProfile('claude')
  change(/Executable path/, '/demo/claude')
  servers()
  fireEvent.click(await screen.findByRole('checkbox', { name: 'path' }))
  fireEvent.click(box('browser')!)
  await click('Save profile')
  await screen.findByRole('button', { name: 'Reader' })
  const saved = { id: '', name: 'Reader', agent: 'claude', executable: '/demo/claude', model: '', effort: '',
    permission: 'read-only', environmentRefs: [], projectInstructions: true, mcpServers: true }
  expect(sent()).toEqual({ ...saved, mcpServerNames: ['path', 'browser'] })
  await click('Reader')
  level('Every server')
  expect(box('path')).toBeNull()
  await click('Save profile')
  await screen.findByRole('button', { name: 'Reader' })
  expect(sent()).toEqual({ ...saved, id: 'c1' })
})

test('a list with nothing chosen is not saved and takes focus', async () => {
  await newProfile('claude')
  servers()
  await screen.findByRole('checkbox', { name: 'browser' })
  await click('Save profile')
  await screen.findByText('Choose at least one MCP server, or turn MCP servers off.')
  expect(document.activeElement).toBe(screen.getByRole('group', { name: 'MCP servers to use' }))
  expect(calls('SaveProfile')).toHaveLength(0)
  fireEvent.click(box('browser')!)
  expect(screen.queryByText(/Choose at least one/)).toBeNull()
  await click('Save profile')
  await screen.findByRole('button', { name: 'Reader' })
  expect(sent()).toMatchObject({ mcpServerNames: ['browser'] })
})

test('Claude Code server names show their failure, unreadable projects and an empty list', async () => {
  await newProfile('claude')
  invoke.mockRejectedValueOnce(new Error('private diagnostic'))
  servers()
  await screen.findByText('Could not load MCP servers.')
  on('MCPServerNames', () => ({ names: null, unreadable: ['Atlas', 'Beacon'] }))
  await click('Try again')
  await screen.findByText('Could not read the MCP servers of: Atlas, Beacon.')
  expect(screen.queryByText(/No added project has servers/)).toBeNull()
  on('MCPServerNames', () => ({ names: null, unreadable: null }))
  servers()
  servers()
  await screen.findByText('No added project has servers in .mcp.json.')
})

test('Codex server names are read only on request, with the executable in the form', async () => {
  on('MCPServerNames', () => ({ names: ['docs', 'search'], unreadable: [] }))
  await newProfile('codex')
  servers()
  screen.getByText(/plugins and apps cannot be chosen one by one, and are off with a list/)
  expect(calls('MCPServerNames')).toHaveLength(0)
  change(/Executable path/, '/demo/codex')
  await read()
  await screen.findByRole('checkbox', { name: 'docs' })
  expect(calls('MCPServerNames')[0].slice(1)).toEqual(['codex', '/demo/codex'])
  screen.getByText('Server names read: 2.')
  // Another executable has other servers. What was ticked stays, with no mark.
  fireEvent.click(box('docs')!)
  change(/Executable path/, '/demo/other')
  expect(box('search')).toBeNull()
  expect(box('docs')!.checked).toBe(true)
  expect(screen.queryByText(/Not found/)).toBeNull()
})

test.each(['executable path', 'agent'])('a reply that arrives after the %s changed is not shown', async changed => {
  let answer!: (value: unknown) => void
  on('MCPServerNames', agent => agent === 'claude' ? { names: ['browser'] } : new Promise(resolve => { answer = resolve }))
  await newProfile('codex')
  servers()
  await read()
  if (changed === 'agent') {
    change('Agent', 'claude')
    servers()
    await screen.findByRole('checkbox', { name: 'browser' })
  } else change(/Executable path/, '/demo/other')
  await act(async () => answer({ names: ['docs'] }))
  expect(box('docs')).toBeNull()
  if (changed !== 'agent') expect((screen.getByRole('button', { name: 'Read server names from Codex' }) as HTMLButtonElement).disabled).toBe(false)
})

test('a cancelled read is not a failure and a failed one shows only a safe reason', async () => {
  await newProfile('codex')
  servers()
  invoke.mockRejectedValueOnce(new Error('check cancelled'))
  await read()
  await screen.findByText('Reading cancelled.')
  expect(screen.queryByRole('alert')).toBeNull()
  invoke.mockRejectedValueOnce(new Error('private diagnostic'))
  await read()
  await screen.findByText('Vela could not read the MCP servers of Codex. Verify the executable path.')
  expect(screen.queryByText(/private diagnostic|Reading cancelled/)).toBeNull()
  invoke.mockRejectedValueOnce(new Error('Choose at most 64 MCP servers.'))
  await read()
  await screen.findByText('Choose at most 64 MCP servers.')
  // Names already read outlast a second read that is cancelled.
  await read()
  await screen.findByRole('checkbox', { name: 'browser' })
  invoke.mockRejectedValueOnce(new Error('check cancelled'))
  await read()
  await screen.findByText('Reading cancelled.')
  expect(box('browser')).not.toBeNull()
  expect(screen.queryByText(/Server names read/)).toBeNull()
})

test.each([
  'Choose at least one MCP server, or turn MCP servers off.',
  'Choose at most 64 MCP servers.',
  'An MCP server name must be a single line of up to 200 bytes.',
  'Vela could not read the MCP servers of Codex. Verify the executable path.',
  'check cancelled',
])('the backend reason "%s" is shown as written', reason => {
  expect(safeBackendReason(new Error(reason))).toBe(reason)
})

const row = (name: string) => within(screen.getByRole('button', { name }).closest('article')!)
const checkRow = (name: string) => row(name).getByRole('button', { name: 'Check CLI' }) as HTMLButtonElement

test('Check CLI says one line, only on the row that was pressed', async () => {
  const profile = { ...old, agent: 'claude', permission: 'read-only' }
  profiles = [{ ...profile, id: 'a', name: 'Ready' }, { ...profile, id: 'b', name: 'Out' }, { ...profile, id: 'c', name: 'Unsure', agent: 'codex' }]
  let answer!: (value: unknown) => void
  on('DetectProfile', () => new Promise(resolve => { answer = resolve }))
  await start('Agents')
  await screen.findByRole('button', { name: 'Ready' })
  for (const [name, found, text, color] of [
    ['Ready', { version: '2.0.0', authentication: 'Available' }, 'Claude Code 2.0.0 · Signed in', 'text-success'],
    ['Out', { version: '2.0.0', authentication: 'Unavailable' }, 'Claude Code 2.0.0 · Not signed in', 'text-destructive'],
    ['Unsure', { version: 'Unknown', authentication: 'Unknown' }, 'Codex version unknown · Sign-in not checked', 'text-success'],
  ] as const) {
    fireEvent.click(checkRow(name))
    row(name).getByText('Checking')
    expect(checkRow(name).getAttribute('aria-busy')).toBe('true')
    expect(screen.getAllByRole('button', { name: 'Check CLI' }).every(button => (button as HTMLButtonElement).disabled)).toBe(true)
    await act(async () => answer({ ...found, path: '/demo/cli' }))
    const line = row(name).getByText(text).closest('p')!
    expect(line.title).toBe('/demo/cli')
    expect(line.className).toContain(color)
    expect(line.closest('[aria-live="polite"]')).not.toBeNull()
  }
  // Each row keeps what its own check said.
  row('Ready').getByText('Claude Code 2.0.0 · Signed in')
  expect(screen.queryByText('Capabilities unknown until checked.')).toBeNull()
  expect(calls('DetectProfile').map(call => call[1])).toEqual(['a', 'b', 'c'])
})

test('a failed check reports on its row and a cancelled one is not a failure', async () => {
  profiles = [{ ...old, agent: 'codex', permission: 'read-only' }]
  await start('Agents')
  await screen.findByRole('button', { name: 'Old' })
  for (const [error, text] of [
    ['Enter an absolute executable path or leave it blank to search PATH.', 'Check failed. Enter an absolute executable path or leave it blank to search PATH.'],
    // The reason that speaks of a project does not describe a wrong executable.
    ['check the workspace and project-relative paths', 'Check failed. Verify the executable path.'],
    ['private diagnostic', 'Check failed. Verify the executable path.'],
  ]) {
    invoke.mockRejectedValueOnce(new Error(error))
    await click('Check CLI')
    expect((await screen.findByRole('alert')).textContent).toBe(text)
  }
  invoke.mockRejectedValueOnce(new Error('check cancelled'))
  await click('Check CLI')
  await screen.findByText('Check cancelled.')
  expect(screen.queryByRole('alert')).toBeNull()
})

test('checks only a saved profile on an explicit action', async () => {
  await start('Agents')
  await click('Add profile')
  change('Profile name', 'Reviewer')
  custom('synthetic')
  change('Effort', 'xhigh')
  change(/Environment references/, 'API_KEY, TEAM')
  await click('Save profile')
  await screen.findByRole('button', { name: 'Reviewer' })
  expect(profiles[0].environmentRefs).toEqual(['API_KEY', 'TEAM'])
  expect(profiles[0].permission).toBe('read-only')
  expect(profiles[0]).toMatchObject({ agent: 'codex', model: 'synthetic', effort: 'xhigh' })
  expect(calls('DetectProfile')).toHaveLength(0)
  await click('Check CLI')
  await screen.findByText('Codex 0.177.3 · Sign-in not checked')
  expect(invoke).toHaveBeenCalledWith(expect.stringMatching(/Local\.DetectProfile$/), 'c1')
})

test('restores settings, previews cleanup and requires a separate confirmation', async () => {
  settings.shell = '/bin/zsh'
  settings.maxAttempts = 4
  await start('Settings')
  await screen.findByText('Run defaults')
  expect(screen.getByRole('main').dataset.theme).toBe('Dark')
  expect(screen.queryByLabelText('Maximum attempts')).toBeNull()
  expect(screen.queryByLabelText('Default shell')).toBeNull()
  fireEvent.click(screen.getAllByRole('button', { name: 'Light theme' })[0])
  change('Retention in days', '7')
  await click('Save settings')
  await screen.findByText('Settings saved.')
  expect(settings).toMatchObject({ theme: 'light', retentionDays: 7, shell: '/bin/zsh', maxAttempts: 4 })
  cleanup()
  await start('Settings')
  await screen.findByDisplayValue('7')
  expect(screen.getByRole('main').dataset.theme).toBe('Light')
  await click('Preview cleanup')
  await screen.findByText('2 versions · 350 bytes')
  await click('Cancel')
  expect(calls('ConfirmCleanup')).toHaveLength(0)
  await click('Preview cleanup')
  await click('Confirm cleanup')
  await screen.findByText('Cleanup complete.')
  expect(calls('ConfirmCleanup')).toEqual([['github.com/minhntothex/vela/internal/app.Local.ConfirmCleanup', 'ticket', true]])
})

test('a theme that cannot be saved is reported as an error until the next choice', async () => {
  await start('Settings')
  await screen.findByText('Run defaults')
  const choose = (mode: string) => fireEvent.click(screen.getAllByRole('button', { name: mode + ' theme' })[0])
  invoke.mockRejectedValueOnce(new Error('private diagnostic'))
  choose('Light')
  expect((await screen.findByRole('alert')).textContent).toBe('Theme changed for this session only.')
  choose('Dark')
  expect(screen.queryByRole('alert')).toBeNull()
})

// A keyboard press: the control has focus when it is used.
const press = async (name: string) => {
  const button = await screen.findByRole('button', { name })
  button.focus()
  fireEvent.click(button)
}
const focused = (name: string) => waitFor(() => expect(document.activeElement).toBe(screen.getByRole('button', { name })))

test('focus follows a project form, a removal confirmation and the cleanup preview', async () => {
  projects = [demo]
  await start('Projects')
  await press('Add project')
  expect(document.activeElement).toBe(screen.getByLabelText('Project name'))
  await press('Cancel')
  await focused('Add project')
  await press('Demo')
  await press('Cancel')
  await focused('Demo')
  await press('Remove Demo')
  await focused('Cancel')
  await press('Cancel')
  await focused('Remove Demo')
  await press('Remove Demo')
  await press('Confirm removal')
  await focused('Add project')

  fireEvent.click(within(screen.getByRole('navigation')).getByRole('button', { name: 'Settings' }))
  await press('Preview cleanup')
  await focused('Cancel')
  await press('Cancel')
  await focused('Preview cleanup')
  await press('Preview cleanup')
  await press('Confirm cleanup')
  await focused('Preview cleanup')
})

test('a removed profile leaves focus on the button that adds one', async () => {
  profiles = [{ id: 'c1', name: 'Old', agent: 'codex', executable: '', model: '', effort: '', permission: 'read-only', environmentRefs: [] }]
  on('RemoveProfile', () => { profiles = [] })
  await start('Agents')
  await press('Remove Old')
  await press('Confirm removal')
  await focused('Add profile')
})

test('a profile page takes focus and gives it back to its row', async () => {
  profiles = [{ id: 'c1', name: 'Old', agent: 'claude', executable: '', model: '', effort: '', permission: 'read-only', environmentRefs: [] }]
  await start('Agents')
  await press('Old')
  expect(window.location.hash).toBe('#/agents/c1')
  await waitFor(() => expect(document.activeElement).toBe(screen.getByLabelText('Profile name')))
  await press('Cancel')
  expect(window.location.hash).toBe('#/agents')
  await focused('Old')
})

test('an address without its record offers the way back to the list', async () => {
  window.history.replaceState(null, '', '/#/agents/gone')
  render(<Vela info={Promise.resolve({ platform: 'darwin', architecture: 'arm64' })}/>)
  await screen.findByText('Could not load the profile.')
  await click('Back to agents')
  expect(window.location.hash).toBe('#/agents')
})

test('Settings manages commit identities: add, edit, cancel, Escape, focus, errors and remove', async () => {
  await start('Settings')
  await screen.findByText('No identities yet. Commits use what Git gives them.')
  screen.getByText('Vela uses these only for commits that you approve in Vela. It never changes your Git configuration.')

  // Add form opens with focus on Name, Escape cancels and returns focus to Add identity.
  await press('Add identity')
  const nameInput = screen.getByLabelText('Name') as HTMLInputElement
  expect(document.activeElement).toBe(nameInput)
  fireEvent.keyDown(nameInput, { key: 'Escape' })
  await focused('Add identity')
  expect(screen.queryByLabelText('Name')).toBeNull()

  // Failed save shows error and keeps typed values.
  await press('Add identity')
  change('Name', 'Alex Rivera')
  change('Email', 'bad-email')
  invoke.mockRejectedValueOnce(new Error('Enter an email address containing @.'))
  await press('Save identity')
  await screen.findByText('Enter an email address containing @.')
  expect((screen.getByLabelText('Name') as HTMLInputElement).value).toBe('Alex Rivera')
  expect((screen.getByLabelText('Email') as HTMLInputElement).value).toBe('bad-email')

  // Save succeeds and returns focus to Add identity.
  change('Email', 'alex@example.com')
  await press('Save identity')
  await screen.findByText('alex@example.com')
  await focused('Add identity')

  // Edit opens in place, Cancel returns focus to Edit button, Save updates and returns focus.
  await press('Edit Alex Rivera')
  expect(document.activeElement).toBe(screen.getByLabelText('Name'))
  await press('Cancel')
  await focused('Edit Alex Rivera')

  await press('Edit Alex Rivera')
  change('Name', 'Alex Updated')
  await press('Save identity')
  await screen.findByText('Alex Updated')
  await focused('Edit Alex Updated')

  // Refused removal shows the backend sentence; confirmed removal removes it.
  invoke.mockRejectedValueOnce(new Error('Used by atlas and beacon. Choose another identity there first.'))
  await press('Remove Alex Updated')
  await press('Confirm removal')
  await screen.findByText('Used by atlas and beacon. Choose another identity there first.')
  expect(identities).toHaveLength(1)

  await press('Confirm removal')
  await screen.findByText('No identities yet. Commits use what Git gives them.')
  expect(identities).toHaveLength(0)
})

test('failed commit identities load shows retry and keeps other Settings sections', async () => {
  on('ListCommitIdentities', () => Promise.reject(new Error('database busy')))
  await start('Settings')
  await screen.findByText('Could not load commit identities.')
  screen.getByRole('button', { name: 'Try again' })
  screen.getByText('Run defaults')
  screen.getByText('Local storage')
  screen.getByText('Keyboard shortcuts')
})

test('Project form selects commit identity, shows Git identity lines and does not block on slow lookup', async () => {
  identities = [
    { id: 'id-1', name: 'Alex Rivera', email: 'alex@example.com' },
    { id: 'id-2', name: 'Work Name', email: 'work@example.com' },
  ]
  // 1. New project shows no Git identity line and saves a chosen identity.
  await start('Projects')
  await click('Add project')
  change('Project name', 'Atlas')
  await click('Choose folder…')
  await screen.findByDisplayValue('/demo')
  expect(calls('ProjectGitIdentity')).toHaveLength(0)
  expect(screen.queryByText(/^Git uses |^Git has no|^Could not read Git/)).toBeNull()
  change('Commit identity', 'id-1')
  await click('Save project')
  await screen.findByRole('button', { name: 'Atlas' })
  expect(projects[0].commitIdentityId).toBe('id-1')

  // 2. Saved project with What Git uses shows each of the three lines.
  projects = [{ ...demo, commitIdentityId: '' }]
  cleanup()
  await start('Projects')
  await click('Demo')
  await screen.findByText('Git uses Example Person <person@example.com> here.')

  cleanup()
  on('ProjectGitIdentity', () => ({ name: '', email: '', found: false }))
  await start('Projects')
  await click('Demo')
  await screen.findByText('Git has no name and email here. Set them in Git or choose an identity.')

  cleanup()
  on('ProjectGitIdentity', () => Promise.reject(new Error("Could not read Git's name and email.")))
  await start('Projects')
  await click('Demo')
  await screen.findByText("Could not read Git's name and email.")

  // 3. Slow lookup does not delay the form or block saving.
  cleanup()
  on('ProjectGitIdentity', () => new Promise(() => {}))
  await start('Projects')
  await click('Demo')
  await screen.findByDisplayValue('/demo')
  change('Commit identity', 'id-2')
  await click('Save project')
  await screen.findByRole('button', { name: 'Demo' })
  expect(projects[0].commitIdentityId).toBe('id-2')

  // 4. Failed identity list load preserves the chosen identity on save.
  cleanup()
  projects = [{ ...demo, commitIdentityId: 'id-2' }]
  on('ListCommitIdentities', () => Promise.reject(new Error('load failed')))
  await start('Projects')
  await click('Demo')
  await screen.findByText('Could not load commit identities.')
  await click('Save project')
  await screen.findByRole('button', { name: 'Demo' })
  expect(projects[0].commitIdentityId).toBe('id-2')
})

test('Project form saves and loads Start runs in their own Git worktree', async () => {
  await start('Projects')
  await click('Add project')
  change('Project name', 'Atlas')
  await click('Choose folder…')
  await screen.findByDisplayValue('/demo')
  const wt = screen.getByRole('checkbox', { name: 'Start runs in their own Git worktree' }) as HTMLInputElement
  expect(wt.checked).toBe(false)
  fireEvent.click(wt)
  expect(wt.checked).toBe(true)
  await click('Save project')
  await screen.findByRole('button', { name: 'Atlas' })
  expect(projects[0].worktreeByDefault).toBe(true)

  await click('Atlas')
  const reloaded = await screen.findByRole('checkbox', { name: 'Start runs in their own Git worktree' }) as HTMLInputElement
  expect(reloaded.checked).toBe(true)
  fireEvent.click(reloaded)
  await click('Save project')
  await screen.findByRole('button', { name: 'Atlas' })
  expect(projects[0].worktreeByDefault).toBeUndefined()
})

test('Settings Local storage shows worktrees usage, unlisted note, Show in Finder, and independent retry on failure', async () => {
  // 1. None.
  await start('Settings')
  await screen.findByText('No worktrees.')
  expect(screen.queryByRole('button', { name: 'Show in Finder' })).toBeNull()

  // 2. Some with unlisted and Show in Finder.
  cleanup()
  on('WorktreeUsage', () => ({ folder: '/worktrees', count: 3, bytes: 2048, unlisted: 1 }))
  await start('Settings')
  await screen.findByText('3 worktrees · 2,048 bytes')
  screen.getByText('1 of them belongs to no run. Vela does not remove these.')
  await click('Show in Finder')
  expect(calls('ShowWorktreesFolder')).toHaveLength(1)

  // Failure opening Finder shows safe error.
  on('ShowWorktreesFolder', () => Promise.reject(new Error('The folder does not exist.')))
  await click('Show in Finder')
  await screen.findByText('The folder does not exist.')

  // 3. WorktreeUsage failure does not block Database/Artifacts and has its own Retry.
  cleanup()
  on('WorktreeUsage', () => Promise.reject(new Error('disk error')))
  await start('Settings')
  await screen.findByText('4,096 bytes')
  await screen.findByText('Could not load worktree storage.')
  on('WorktreeUsage', () => ({ folder: '/worktrees', count: 1, bytes: 1024, unlisted: 0 }))
  await click('Try again')
  await screen.findByText('1 worktree · 1,024 bytes')
  expect(screen.queryByText(/belongs? to no run/)).toBeNull()
})

test('Settings Local storage shows Antigravity sessions usage and cleanup preview', async () => {
  await start('Settings')
  await screen.findByText('No kept sessions.')

  cleanup()
  on('AGYSessionUsage', () => ({ count: 2, bytes: 4096 }))
  on('PreviewCleanup', () => ({ token: 'tok-agy', versions: 1, agyFolders: 1, agyBytes: 2048, retentionDays: 7, bytes: 2398 }))
  await start('Settings')
  await screen.findByText('2 sessions · 4,096 bytes')
  await click('Preview cleanup')
  await screen.findByText('1 versions · 1 Antigravity session · 2,398 bytes')
})
