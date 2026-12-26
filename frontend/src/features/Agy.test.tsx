import { useState } from 'react'
import { cleanup, configure, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeAll, beforeEach, expect, test, vi } from 'vitest'
import type { Profile, Project, RunDetail } from '../bindings/github.com/minhntothex/vela/internal/storage/models'
import { Status } from '../bindings/github.com/minhntothex/vela/internal/storage/models'
import { Profiles } from './Agents'
import { Editor } from './Editor'
import { DecisionPanel } from './monitor/DecisionPanel'
import { RunDialog } from './workflows/RunDialog'
import { newStep, StepType, type Definition } from './workflows/definition'

const invoke = vi.hoisted(() => vi.fn())
vi.mock('@wailsio/runtime', () => ({
  Call: { ByName: invoke },
  Events: { On: vi.fn(() => () => {}) },
}))

configure({ asyncUtilTimeout: 10_000 })

beforeAll(() => {
  vi.stubGlobal('ResizeObserver', class { observe() {} unobserve() {} disconnect() {} })
})

let profiles: Profile[] = []

beforeEach(() => {
  profiles = []
  invoke.mockReset().mockImplementation(async (method: string, value: unknown) => {
    switch (method.split('.').pop()) {
      case 'ListProfiles': return profiles
      case 'SaveProfile': {
        const saved = { ...value as Profile, id: (value as Profile).id || 'p-agy' }
        profiles = [...profiles.filter(p => p.id !== saved.id), saved]
        return saved
      }
      case 'RemoveProfile': return
      case 'DetectProfile': return {
        profileIds: ['p-agy'], path: '/usr/local/bin/agy', version: '1.6.4',
        authentication: 'Unknown', interrupt: 'Available', permissions: 'Available', questions: 'Available',
      }
      case 'MCPServerNames': return { names: [], unreadable: [] }
      case 'ListProjects': return [{ id: 'proj1', name: 'Demo', root: '/demo', workingDirectory: '.', contextFiles: {} } satisfies Partial<Project>]
      case 'ProjectLogo': return ''
      case 'ConditionReferences': return []
      case 'PromptReferences': return []
      case 'ReviewWorkflow': return {
        workflow: {
          id: 'agy-flow', versionId: 'v1', definition: {
            Version: 1, Name: 'AGY check', Inputs: {},
            Steps: [{ ...newStep(StepType.Agent), ID: 'scan', Agent: 'agy', Profile: 'AGY Reader', Prompt: 'Check.' }],
          },
        },
        project: { id: 'proj1', name: 'Demo', contextFiles: {} },
        workspace: '/demo', digest: 'd1', trusted: true,
      }
      case 'PreviewRun': return {
        workspace: '/demo', token: 'tok',
        steps: [{
          id: 'scan', executable: '/usr/local/bin/agy', prompt: 'The project folder is /demo. Use absolute paths inside it.\n\nCheck.',
          policy: 'Antigravity · read-only · reads files in the project · Model: gemini-4-neon · Effort: medium.',
          keepsSession: true,
          capabilities: {
            agent: 'agy', level: 'read-only',
            projectInstructions: true, mcpServers: false, skills: false, editWithoutAsking: false,
            notes: [
              'Antigravity runs with a private configuration, so your own Antigravity rules, hooks, servers and skills do not load.',
              'Vela sends the names of the project files, up to 2,000, without files that Git ignores.',
            ],
          },
        }],
      }
      case 'CancelRun': return
      case 'PermissionInteractions': return []
      case 'QuestionInteractions': return []
      default: throw new Error(`unexpected call: ${method}`)
    }
  })
})

afterEach(cleanup)

test('Agents profile form supports Antigravity, hides unsupported switches, and saves via form submit', async () => {
  render(<Profiles />)
  fireEvent.click(await screen.findByRole('button', { name: 'Add profile' }))

  const agentSelect = screen.getByLabelText('Agent') as HTMLSelectElement
  // Start from Claude at Read files, then switch to Antigravity.
  fireEvent.change(agentSelect, { target: { value: 'claude' } })
  fireEvent.click(screen.getByLabelText(/Read files/i))
  expect(screen.getByLabelText(/MCP servers/i)).toBeTruthy()

  // Switch to Codex: Skills and MCP servers are shown.
  fireEvent.change(agentSelect, { target: { value: 'codex' } })
  expect(screen.getByLabelText(/Skills/i)).toBeTruthy()
  expect(screen.getByLabelText(/MCP servers/i)).toBeTruthy()

  // Switch to Antigravity: Read files, MCP servers, Skills, Edit without asking disappear; model & effort are required.
  fireEvent.change(agentSelect, { target: { value: 'agy' } })
  expect(screen.queryByLabelText(/Read files/i)).toBeNull()
  expect(screen.queryByLabelText(/MCP servers/i)).toBeNull()
  expect(screen.queryByLabelText(/Skills/i)).toBeNull()
  expect(screen.queryByLabelText(/Edit without asking/i)).toBeNull()

  expect(screen.getByLabelText(/Read-only/i)).toBeTruthy()
  expect(screen.getByLabelText(/Workspace write/i)).toBeTruthy()
  expect(screen.getByLabelText(/Run commands/i)).toBeTruthy()
  expect(screen.getByLabelText(/Project instructions/i)).toBeTruthy()
  expect(screen.getByText(/Vela adds the AGENTS\.md at the top of the workspace/)).toBeTruthy()
  expect(screen.getByText('Not every model has every effort.')).toBeTruthy()

  const modelSelect = screen.getByLabelText('Model') as HTMLSelectElement
  const effortSelect = screen.getByLabelText('Effort') as HTMLSelectElement
  expect(within(modelSelect).getByRole('option', { name: 'Choose a model' })).toBeTruthy()
  expect(within(effortSelect).getByRole('option', { name: 'Choose an effort' })).toBeTruthy()
  expect(within(modelSelect).queryByRole('option', { name: 'CLI default' })).toBeNull()
  expect(within(effortSelect).queryByRole('option', { name: 'CLI default' })).toBeNull()
  expect(modelSelect.required).toBe(true)
  expect(effortSelect.required).toBe(true)

  // Keyboard / form fill and save.
  const nameInput = screen.getByLabelText('Profile name')
  nameInput.focus()
  fireEvent.change(nameInput, { target: { value: 'AGY Writer' } })
  fireEvent.change(modelSelect, { target: { value: 'gemini-4-neon' } })
  fireEvent.change(effortSelect, { target: { value: 'high' } })
  fireEvent.click(screen.getByLabelText(/Workspace write/i))
  fireEvent.submit(nameInput.closest('form')!)

  await waitFor(() => {
    const saveCalls = invoke.mock.calls.filter(([m]) => m.endsWith('.SaveProfile'))
    expect(saveCalls.length).toBe(1)
    expect(saveCalls[0][1]).toMatchObject({
      name: 'AGY Writer',
      agent: 'agy',
      permission: 'workspace-write',
      model: 'gemini-4-neon',
      effort: 'high',
    })
    const saved = saveCalls[0][1] as Profile
    expect(saved.mcpServers).toBeFalsy()
    expect(saved.skills).toBeFalsy()
    expect(saved.editWithoutAsking).toBeFalsy()
  })
})

test('Editor shows Antigravity label and warns when an Antigravity step has no profile', async () => {
  profiles = [{
    id: 'agy-1', name: 'AGY Reader', agent: 'agy', executable: '',
    permission: 'read-only', model: 'gemini-4-neon', effort: 'medium',
    projectInstructions: true, mcpServers: false, skills: false, editWithoutAsking: false,
    environmentRefs: [],
  }]
  const initial: Definition = {
    Version: 1, Name: 'Check', Inputs: {},
    Steps: [{ ...newStep(StepType.Agent), ID: 'plan', Agent: 'agy', Profile: '', Prompt: 'Check.' }],
  }
  function Harness() {
    const [def, setDef] = useState(initial)
    return (
      <Editor
        hidden={false} active screenActive workflowID="wf1"
        definition={def} changed={false} invalid={false}
        loadProjects={async () => []} emptyProjects={null}
        onTestStep={vi.fn()} issues={[[]]} warnings={[]}
        update={setDef} onTyping={vi.fn()}
      />
    )
  }
  render(<Harness />)

  // Step list shows Antigravity display name.
  const stepList = screen.getByRole('list', { name: 'Workflow steps' })
  expect(await within(stepList).findByText('Antigravity')).toBeTruthy()
  // Warning appears when no Antigravity profile is selected.
  expect(await screen.findByText('Choose an Antigravity profile for this step.')).toBeTruthy()

  // Selecting an Antigravity profile clears the warning.
  fireEvent.change(screen.getByLabelText(/^Profile/i), { target: { value: 'AGY Reader' } })
  await waitFor(() => {
    expect(screen.queryByText('Choose an Antigravity profile for this step.')).toBeNull()
  })
})

test('RunDialog preview shows Antigravity tools summary and notes', async () => {
  profiles = [{
    id: 'agy-1', name: 'AGY Reader', agent: 'agy', executable: '',
    permission: 'read-only', model: 'gemini-4-neon', effort: 'medium',
    projectInstructions: true, mcpServers: false, skills: false, editWithoutAsking: false,
    environmentRefs: [],
  }]
  const wf = {
    id: 'agy-flow', versionId: 'v1', definition: {
      Version: 1, Name: 'AGY check', Inputs: {},
      Steps: [{ ...newStep(StepType.Agent), ID: 'scan', Agent: 'agy', Profile: 'AGY Reader', Prompt: 'Check.' }],
    },
  }
  render(<RunDialog workflow={wf} project={{ id: 'proj1', name: 'Demo' }} close={vi.fn()} />)

  fireEvent.click(await screen.findByRole('button', { name: /preview/i }))
  expect(await screen.findByText('Reads files in the project')).toBeTruthy()
  expect(await screen.findByText(/The project folder is \/demo\. Use absolute paths inside it\./)).toBeTruthy()
  expect(await screen.findByText(/Antigravity runs with a private configuration/)).toBeTruthy()
  expect(await screen.findByText('Vela sends the names of the project files, up to 2,000, without files that Git ignores.')).toBeTruthy()
  expect(await screen.findByText('Vela keeps the Antigravity sessions of scan in its own storage. Cleanup in Settings removes them after the retention time.')).toBeTruthy()
})

test('DecisionPanel polls PermissionInteractions for running Antigravity steps and not Codex', async () => {
  const baseDetail = (agent: string): RunDetail => ({
    runId: 'run-1', workflowId: 'wf-1', workflowVersionId: 'v1', workflowName: 'Check',
    projectId: 'p1', projectName: 'Demo', workspace: '/demo', status: Status.Running,
    startedAt: 1, updatedAt: 1, lastSequence: 1,
    steps: [{
      stepId: 's1', type: 'agent', agent, status: Status.Running,
      attempts: 1, startedAt: 1, updatedAt: 1,
    }],
    pendingPermissions: [], pendingQuestions: [],
  } as unknown as RunDetail)

  const { rerender } = render(
    <DecisionPanel detail={baseDetail('codex')} onRunChanged={vi.fn()} onInspectEvidence={vi.fn()} onRequestRerunWithFeedback={vi.fn()} />,
  )
  await waitFor(() => {
    expect(invoke.mock.calls.filter(([m]) => m.endsWith('.PermissionInteractions')).length).toBe(0)
  })

  rerender(
    <DecisionPanel detail={baseDetail('agy')} onRunChanged={vi.fn()} onInspectEvidence={vi.fn()} onRequestRerunWithFeedback={vi.fn()} />,
  )
  await waitFor(() => {
    expect(invoke.mock.calls.filter(([m]) => m.endsWith('.PermissionInteractions')).length).toBeGreaterThanOrEqual(1)
  })
})
