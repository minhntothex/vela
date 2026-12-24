import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import type { Profile, Project, Preferences } from '../bindings/github.com/minhntothex/vela/internal/storage/models'
import { Vela } from '../Vela'

const invoke = vi.hoisted(() => vi.fn())
vi.mock('@wailsio/runtime', () => ({ Call: { ByName: invoke } }))

let projects: Project[], profiles: Profile[], active: string, settings: Preferences

beforeEach(() => {
  window.history.replaceState(null, '', '/')
  projects = []
  profiles = []
  active = ''
  settings = { theme: 'dark', notifications: false, defaultWorkspace: '', shell: '', retentionDays: 0,
    maxAttempts: 1, maxConcurrentRuns: 1, timeoutSeconds: 0 }
  invoke.mockReset().mockImplementation(async (method: string, value: unknown) => {
    switch (method.split('.').pop()) {
      case 'ListProjects': return projects
      case 'ActiveProject': return active
      case 'SelectProject': active = String(value); return
      case 'ProjectBranch': return 'feature/demo'
      case 'PickWorkspace': return '/demo'
      case 'SaveProject': {
        const p = { ...value as Project, id: 'p1' }
        projects = [p]
        return p
      }
      case 'RemoveProject': projects = []; active = ''; return
      case 'ListProfiles': return profiles
      case 'SaveProfile': profiles = [{ ...value as Profile, id: 'c1' }]; return profiles[0]
      case 'DetectProfile': return { profileIds: [value], path: '/demo/codex', version: '0.177.3', interrupt: 'Available',
        authentication: 'Unknown', questions: 'Unknown', permissions: 'Unavailable' }
      case 'Settings': return settings
      case 'SaveSettings': settings = value as Preferences; return
      case 'SetTheme': settings = { ...settings, theme: String(value) }; return
      case 'StorageUsage': return { artifactBytes: 512, artifactCount: 1, databaseBytes: 4096 }
      case 'PreviewCleanup': return { token: 'ticket', versions: 2, retentionDays: 7, bytes: 350 }
      case 'ConfirmCleanup': return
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

test('selects a picked workspace and removes it after confirmation', async () => {
  await start('Projects')
  await click('Add project')
  change('Project name', 'Demo')
  await click('Choose folder…')
  await screen.findByDisplayValue('/demo')
  change(/Context files/, 'rules=rules.md')
  await click('Save and select')
  await screen.findByRole('button', { name: 'Remove Demo' })
  expect(projects[0].contextFiles).toEqual({ rules: 'rules.md' })
  expect(active).toBe('p1')
  cleanup()
  await start('Projects')
  await click('Remove Demo')
  expect(projects).toHaveLength(1)
  await click('Confirm removal')
  await screen.findByText('Add a project to run workflows in it.')
  expect(projects).toHaveLength(0)
})

const custom = (id: string) => { change('Model', 'custom'); change('Model ID', id) }

test('offers known models per agent and opens a saved unknown model as custom', async () => {
  profiles = [{ id: 'c1', name: 'Old', agent: 'claude', executable: '', model: 'claude-next-9', effort: '', permission: 'read-only', environmentRefs: [] }]
  await start('Agents')
  await click('Edit')
  expect((screen.getByLabelText('Model') as HTMLSelectElement).value).toBe('custom')
  expect((screen.getByLabelText('Model ID') as HTMLInputElement).value).toBe('claude-next-9')
  expect(screen.queryByRole('option', { name: 'gpt-5.5' })).toBeNull()
  await click('Save profile')
  await screen.findByText('Old')
  expect(profiles[0]).toMatchObject({ model: 'claude-next-9' })
  await click('Edit')
  change('Model', '')
  expect(screen.queryByLabelText('Model ID')).toBeNull()
  await click('Save profile')
  await screen.findByText('Old')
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
  await screen.findByText('Planner')
  expect(profiles[0]).toMatchObject({ agent: 'claude', model: 'sonnet', effort: 'max', permission: 'workspace-write' })
})

const level = (name: string) => fireEvent.click(screen.getByRole('radio', { name }))
const box = (name: string) => screen.queryByRole('checkbox', { name }) as HTMLInputElement | null
const names = (role: 'radio' | 'checkbox') => screen.queryAllByRole(role).map(input => input.closest('label')!.textContent)
const old = { id: 'c1', name: 'Old', executable: '', model: '', effort: '', environmentRefs: [] }

test('each agent offers its own levels and switches, each with a description', async () => {
  await start('Agents')
  await click('Add profile')
  const described = () => [...screen.queryAllByRole('radio'), ...screen.queryAllByRole('checkbox')]
    .map(input => document.getElementById(input.getAttribute('aria-describedby') ?? '')?.textContent)
  expect(names('radio')).toEqual(['Read-only', 'Workspace write'])
  expect(names('checkbox')).toEqual(['Project instructions', 'MCP servers', 'Skills'])
  screen.getByRole('group', { name: 'Permission level' })
  screen.getByRole('group', { name: 'Also load' })
  expect(described()).toHaveLength(5)
  expect(described().join()).toMatch(/~\/\.codex\/AGENTS\.md always applies.*plugins and apps.*do not ask and run outside the sandbox/)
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

test('changing the agent clears the level and switches that no longer apply', async () => {
  await start('Agents')
  await click('Add profile')
  change('Profile name', 'Mover')
  fireEvent.click(box('Skills')!)
  fireEvent.click(box('MCP servers')!)
  change('Agent', 'claude')
  expect(box('MCP servers')!.checked).toBe(false)
  level('Run commands')
  fireEvent.click(box('Project instructions')!)
  change('Agent', 'codex')
  expect((screen.getByRole('radio', { name: 'Read-only' }) as HTMLInputElement).checked).toBe(true)
  expect(box('Project instructions')!.checked).toBe(false)
  fireEvent.click(box('Skills')!)
  await click('Save profile')
  await screen.findByText('Mover')
  expect(JSON.parse(JSON.stringify(profiles[0]))).toEqual({ id: 'c1', name: 'Mover', agent: 'codex', executable: '',
    model: '', effort: '', permission: 'read-only', environmentRefs: [], skills: true })
})

test.each(['codex', 'claude'])('an old %s profile saved unchanged keeps the new fields absent', async agent => {
  const stored = { ...old, agent, permission: 'workspace-write' }
  profiles = [stored]
  await start('Agents')
  await click('Edit')
  await click('Save profile')
  await screen.findByRole('button', { name: 'Edit' })
  const saved = invoke.mock.calls.find(([method]) => method.endsWith('.SaveProfile'))![1]
  // The call sends JSON, which leaves out undefined fields.
  expect(JSON.parse(JSON.stringify(saved))).toEqual(stored)
})

test('a stored level or switch the agent does not have can be seen and fixed', async () => {
  profiles = [{ ...old, agent: 'codex', permission: 'run-commands' }]
  await start('Agents')
  await click('Edit')
  screen.getByText('This profile has a level that Codex does not support. Choose a level.')
  expect(screen.queryAllByRole('radio', { checked: true })).toHaveLength(0)
  await click('Save profile')
  expect(invoke.mock.calls.some(([method]) => method.endsWith('.SaveProfile'))).toBe(false)
  level('Workspace write')
  await click('Save profile')
  await screen.findByRole('button', { name: 'Edit' })
  expect(profiles[0]).toMatchObject({ permission: 'workspace-write' })
  cleanup()
  profiles = [{ ...old, agent: 'claude', permission: 'read-only', skills: true }]
  await start('Agents')
  await click('Edit')
  screen.getByText('This profile has skills on, which Claude Code does not support. Saving turns them off.')
  await click('Save profile')
  await screen.findByRole('button', { name: 'Edit' })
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
  await screen.findByText('Writer')
  expect(profiles[0]).toMatchObject({ agent: 'claude', permission: 'workspace-write', editWithoutAsking: true })
})

test('one Check CLI updates matching profiles and a failed recheck clears only that group', async () => {
  const base = { agent: 'codex', executable: '', model: '', effort: '', permission: 'read-only', environmentRefs: [] }
  profiles = [
    { ...base, id: 'a', name: 'Default' },
    { ...base, id: 'b', name: 'Explicit', executable: '/demo/codex', model: 'synthetic' },
    { ...base, id: 'c', name: 'Separate', executable: '/demo/other' },
    { ...base, id: 'd', name: 'Different agent', agent: 'claude', executable: '/demo/codex' },
  ]
  await start('Agents')
  const buttons = await screen.findAllByRole('button', { name: 'Check CLI' })
  const shared = { profileIds: ['a', 'b'], path: '/demo/codex', version: '1.0.0', authentication: 'Available' }
  invoke.mockResolvedValueOnce(shared)
  fireEvent.click(buttons[0])
  expect(await screen.findAllByText('1.0.0')).toHaveLength(2)
  expect(screen.getAllByText(/Check shared/)).toHaveLength(2)
  expect(screen.getAllByText(/Capabilities unknown/)).toHaveLength(2)
  expect(invoke.mock.calls.filter(([method]) => method.endsWith('.DetectProfile'))).toHaveLength(1)
  invoke.mockResolvedValueOnce({ ...shared, profileIds: ['c'], path: '/demo/other', version: '2.0.0' })
  fireEvent.click(buttons[2])
  await screen.findByText('2.0.0')
  invoke.mockResolvedValueOnce({ ...shared, version: '1.1.0' })
  fireEvent.click(buttons[1])
  expect(await screen.findAllByText('1.1.0')).toHaveLength(2)
  expect(screen.queryByText('1.0.0')).toBeNull()
  invoke.mockRejectedValueOnce(new Error('cancelled'))
  fireEvent.click(buttons[0])
  await screen.findByText(/Check cancelled/)
  expect(screen.queryByText('1.1.0')).toBeNull()
  expect(screen.queryByText(/Check shared/)).toBeNull()
  screen.getByText('2.0.0')
})

test('checks only a saved profile on an explicit action and displays unknown capabilities', async () => {
  await start('Agents')
  await click('Add profile')
  change('Profile name', 'Reviewer')
  custom('synthetic')
  change('Effort', 'xhigh')
  change(/Environment references/, 'API_KEY, TEAM')
  await click('Save profile')
  await screen.findByText('Reviewer')
  expect(profiles[0].environmentRefs).toEqual(['API_KEY', 'TEAM'])
  expect(profiles[0].permission).toBe('read-only')
  expect(profiles[0]).toMatchObject({ agent: 'codex', model: 'synthetic', effort: 'xhigh' })
  expect(screen.queryByText('0.177.3')).toBeNull()
  await click('Check CLI')
  await screen.findByText('0.177.3')
  expect(invoke).toHaveBeenCalledWith(expect.stringMatching(/Local\.DetectProfile$/), 'c1')
  expect(screen.getAllByText('Unknown')).toHaveLength(2)
  screen.getByText('Unavailable')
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
  const confirmations = () => invoke.mock.calls.filter(([name]) => name.endsWith('.ConfirmCleanup'))
  expect(confirmations()).toHaveLength(0)
  await click('Preview cleanup')
  await click('Confirm cleanup')
  await screen.findByText('Cleanup complete.')
  expect(confirmations()).toEqual([['github.com/minhntothex/vela/internal/app.Local.ConfirmCleanup', 'ticket', true]])
})

// A keyboard press: the control has focus when it is used.
const press = async (name: string) => {
  const button = await screen.findByRole('button', { name })
  button.focus()
  fireEvent.click(button)
}
const focused = (name: string) => waitFor(() => expect(document.activeElement).toBe(screen.getByRole('button', { name })))

test('focus follows a project form, a removal confirmation and the cleanup preview', async () => {
  projects = [{ id: 'p1', name: 'Demo', root: '/demo', workingDirectory: '.', defaultProfileId: '', environmentRefs: [], contextFiles: {} }]
  await start('Projects')
  await press('Add project')
  expect(document.activeElement).toBe(screen.getByLabelText('Project name'))
  await press('Cancel')
  await focused('Add project')
  await press('Edit')
  await press('Cancel')
  await focused('Edit')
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
  const answer = invoke.getMockImplementation()!
  invoke.mockImplementation(async (method: string, value: unknown) => {
    if (!method.endsWith('.RemoveProfile')) return answer(method, value)
    profiles = []
  })
  await start('Agents')
  await press('Remove Old')
  await press('Confirm removal')
  await focused('Add profile')
})

test('a profile page takes focus and gives it back to its row', async () => {
  profiles = [{ id: 'c1', name: 'Old', agent: 'claude', executable: '', model: '', effort: '', permission: 'read-only', environmentRefs: [] }]
  await start('Agents')
  const edit = () => screen.getByRole('button', { name: 'Edit' })
  const press = (button: Element) => { (button as HTMLElement).focus(); fireEvent.click(button) }
  await screen.findByText('Old')
  press(edit())
  expect(window.location.hash).toBe('#/agents/c1')
  await waitFor(() => expect(document.activeElement).toBe(screen.getByLabelText('Profile name')))
  press(screen.getByRole('button', { name: 'Cancel' }))
  expect(window.location.hash).toBe('#/agents')
  await waitFor(() => expect(document.activeElement).toBe(edit()))
})

test('an address without its record offers the way back to the list', async () => {
  window.history.replaceState(null, '', '/#/agents/gone')
  render(<Vela info={Promise.resolve({ platform: 'darwin', architecture: 'arm64' })}/>)
  await screen.findByText('Could not load the profile.')
  await click('Back to agents')
  expect(window.location.hash).toBe('#/agents')
})
