import { cleanup, configure, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'

configure({ asyncUtilTimeout: 10_000 })
import { Status, type RunDetail, type RunSummary } from '../../bindings/github.com/minhntothex/vela/internal/storage/models'
import { RunList } from '../executions/RunRow'
import { decisionLabel } from '../executions/runFormat'
import { Fields } from '../workflows/Fields'
import { RunDialog } from '../workflows/RunDialog'
import { newStep, StepType, type Definition, type Step } from '../workflows/definition'
import { LiveMonitor } from './LiveMonitor'

const listeners = vi.hoisted(() => new Map<string, (ev: { data?: unknown }) => void>())

const execApi = vi.hoisted(() => ({
  GetRunSnapshot: vi.fn(),
  ReplayRunEvents: vi.fn(),
  ReadAttemptLogs: vi.fn(),
  SaveAttemptLogs: vi.fn(),
  GetResolvedStepInputs: vi.fn(),
  PreviewArtifact: vi.fn(),
}))

const runsApi = vi.hoisted(() => ({
  PreviewControl: vi.fn(),
  CancelActiveRun: vi.fn(),
  PauseRun: vi.fn(),
  ResumeRun: vi.fn(),
  RetryStep: vi.fn(),
  SkipStep: vi.fn(),
  RerunFromStep: vi.fn(),
  RunAgain: vi.fn(),
  ContinuePastLimit: vi.fn(),
  DecideApproval: vi.fn(),
  ReopenApproval: vi.fn(),
  PermissionInteractions: vi.fn(),
  RespondPermission: vi.fn(),
  QuestionInteractions: vi.fn(),
  AnswerQuestion: vi.fn(),
  AutoResumeStatus: vi.fn(),
  CancelAutoResume: vi.fn(),
  PreviewRun: vi.fn(),
  StartRun: vi.fn(),
  CancelRun: vi.fn(),
}))

const mgmtApi = vi.hoisted(() => ({
  ProjectLogo: vi.fn(),
  ListProfiles: vi.fn(),
  ConditionReferences: vi.fn(),
  ReviewWorkflow: vi.fn(),
  ConfirmWorkflow: vi.fn(),
}))

vi.mock('@wailsio/runtime', () => ({
  Events: {
    On: (name: string, fn: (ev: { data?: unknown }) => void) => {
      listeners.set(name, fn)
      return () => { listeners.delete(name) }
    },
  },
}))
vi.mock('../../bindings/github.com/minhntothex/vela/internal/app/executions', () => execApi)
vi.mock('../../bindings/github.com/minhntothex/vela/internal/app/runs', () => runsApi)
vi.mock('../../bindings/github.com/minhntothex/vela/internal/app/management', () => mgmtApi)

function baseDetail(overrides: Partial<RunDetail> = {}): RunDetail {
  const now = new Date().toISOString()
  return {
    runId: 'run-q-1',
    projectId: 'proj-1',
    projectName: 'Atlas',
    workflowId: 'wf-1',
    workflowVersionId: 'v1',
    workflowName: 'Feature review',
    status: Status.Running,
    nextStep: 0,
    lastSequence: 3,
    startedAt: now,
    updatedAt: now,
    inputs: {},
    steps: [{
      stepId: 'plan',
      sourceId: 'plan',
      position: 0,
      kind: 'agent',
      disabled: false,
      status: Status.Running,
      agent: 'codex',
      attempts: [{ id: 'att-1', number: 1, status: Status.Running, startedAt: now, artifacts: [] }],
      artifacts: [],
    }],
    approvals: [],
    pendingPermissions: [],
    pendingQuestions: [],
    ...overrides,
  }
}

beforeEach(() => {
  vi.resetAllMocks()
  listeners.clear()
  mgmtApi.ProjectLogo.mockResolvedValue('')
  mgmtApi.ListProfiles.mockResolvedValue([])
  mgmtApi.ConditionReferences.mockResolvedValue([])
  execApi.ReplayRunEvents.mockResolvedValue({ runId: 'run-q-1', events: [], lastSequence: 3, hasMore: false })
  execApi.ReadAttemptLogs.mockResolvedValue({ entries: [], startOffset: 0, endOffset: 0, nextCursor: 0, totalBytes: 0, hasOlder: false, hasMore: false })
  runsApi.PermissionInteractions.mockResolvedValue([])
  runsApi.QuestionInteractions.mockResolvedValue([])
  runsApi.AnswerQuestion.mockResolvedValue(undefined)
})

afterEach(cleanup)

test('Fields checkbox toggles May ask you questions and omits key when off', () => {
  const step: Step = { ...newStep(StepType.Agent), ID: 'plan', Agent: 'claude' }
  const def: Definition = { Version: 1, Name: 'Flow', Inputs: null, Steps: [step] }
  const patch = vi.fn()
  const { rerender } = render(
    <Fields definition={def} index={0} step={step} patch={patch} file={false} switchSource={vi.fn()} active workflowID="wf-1" />,
  )

  const box = screen.getByLabelText('May ask you questions') as HTMLInputElement
  expect(box.checked).toBe(false)
  screen.getByText('The run waits for your answer, up to 30 minutes.')
  fireEvent.click(box)
  expect(patch).toHaveBeenCalledWith({ Questions: true })

  rerender(
    <Fields definition={def} index={0} step={{ ...step, Questions: true }} patch={patch} file={false} switchSource={vi.fn()} active workflowID="wf-1" />,
  )
  fireEvent.click(screen.getByLabelText('May ask you questions'))
  expect(patch).toHaveBeenLastCalledWith({ Questions: undefined })
  expect(JSON.parse(JSON.stringify({ ...step, Questions: undefined }))).not.toHaveProperty('Questions')
})

test('RunDialog preview shows May ask you questions and Codex multi-turn note', async () => {
  const wf = {
    id: 'wf-1', versionId: 'v1', definition: {
      Version: 1, Name: 'Loop Ask', Inputs: null,
      Steps: [{ ...newStep(StepType.Agent), ID: 'fix', Agent: 'codex', Questions: true, Prompt: 'Fix it' }],
    },
  }
  const proj = { id: 'p1', name: 'Atlas', root: '/repo', workingDirectory: '.', contextFiles: {}, environmentRefs: [], defaultProfileId: '' }
  mgmtApi.ReviewWorkflow.mockResolvedValue({ workflow: wf, project: proj, workspace: '/repo', digest: 'd1', trusted: true })
  runsApi.PreviewRun.mockResolvedValue({
    token: 'tok-1', workspace: '/repo',
    loops: [{ id: 'lp', first: 'fix', last: 'fix', rounds: 2 }],
    maxAgentTurns: 2, longestSeconds: 600,
    steps: [{
      id: 'fix', executable: '/usr/local/bin/codex', profile: 'Builder', policy: '', prompt: 'Fix it', args: null, pending: null,
      mayAsk: true,
      capabilities: {
        agent: 'codex', level: 'read-only',
        notes: ['A step that may ask waits up to 30 minutes for an answer, and its timeout goes on meanwhile.'],
      },
    }],
  })
  render(<RunDialog workflow={wf} project={proj} close={vi.fn()} />)
  fireEvent.click(await screen.findByRole('button', { name: 'Preview run' }))

  await screen.findByText('May ask you questions')
  screen.getByText('At most 2 (a Codex step with questions can use more than one turn)')
  screen.getByText('A step that may ask waits up to 30 minutes for an answer, and its timeout goes on meanwhile.')
})

test('single, multi-select, own text, exact AnswerQuestion payload, byte limit, refusal, refresh while typing, expiry and focus', async () => {
  const expiresMs = Date.now() + 25 * 60_000
  const pendingQ = {
    id: 'q-1', stepId: 'plan', attemptId: 'att-1', provider: 'codex', requestId: 'req-1',
    questions: [
      { header: 'Env', question: 'Pick target?', options: [{ label: 'Staging', description: 'Safe' }, { label: 'Prod' }] },
      { header: 'Checks', question: 'Pick checks?', multiSelect: true, options: [{ label: 'Race' }, { label: 'Lint' }] },
      { question: 'Any note?' },
    ],
    state: 'pending', createdMs: Date.now() - 60_000, expiresMs,
  }
  const detail = baseDetail({ pendingQuestions: [pendingQ] })
  execApi.GetRunSnapshot.mockResolvedValue(detail)
  runsApi.QuestionInteractions.mockResolvedValue([{
    id: 'q-1', stepId: 'plan', attemptId: 'att-1', provider: 'codex', requestId: 'req-1',
    questions: pendingQ.questions, expiresMs, interactive: true,
  }])

  render(<LiveMonitor runId="run-q-1" onBack={vi.fn()} />)
  const card = await screen.findByLabelText('Agent question')
  within(card).getByText('The agent asks')
  within(card).getByText('The answer is sent to the provider and stored with the run. It approves nothing.')

  const send = () => within(card).getByRole('button', { name: 'Send answer' }) as HTMLButtonElement
  expect(send().disabled).toBe(true)

  // A single choice is an option or the own answer; typing chooses the own answer, and an option keeps the text.
  fireEvent.click(within(card).getByRole('radio', { name: /Staging/ }))
  fireEvent.change(within(card).getByLabelText('Own answer for Pick target?'), { target: { value: 'port 8080' } })
  const radio = (name: RegExp) => within(card).getByRole('radio', { name }) as HTMLInputElement
  expect(radio(/Own answer/).checked).toBe(true)
  expect(radio(/Staging/).checked).toBe(false)
  fireEvent.click(within(card).getByRole('checkbox', { name: /Race/ }))
  fireEvent.click(within(card).getByRole('checkbox', { name: /Lint/ }))
  const noteField = within(card).getByLabelText('Any note?') as HTMLTextAreaElement
  fireEvent.change(noteField, { target: { value: 'Keep v1 API' } })
  expect(send().disabled).toBe(false)

  // Snapshot refresh while typing preserves what was typed.
  listeners.get('vela:execution:batch')?.({ data: { runId: 'run-q-1', events: [{ runId: 'run-q-1', sequence: 3, status: Status.Running }], lastSequence: 3 } })
  await waitFor(() => expect(execApi.GetRunSnapshot).toHaveBeenCalledTimes(2))
  expect(noteField.value).toBe('Keep v1 API')

  // Multi-byte UTF-8 > 4096 bytes blocks sending before calling backend.
  fireEvent.change(noteField, { target: { value: 'é'.repeat(2049) } })
  within(card).getByText(/4,098 bytes; maximum is 4,096 bytes/)
  expect(send().disabled).toBe(true)

  // Valid length + backend refusal keeps typed text.
  fireEvent.change(noteField, { target: { value: 'Keep v1 API' } })
  runsApi.AnswerQuestion.mockRejectedValueOnce(new Error('Remove credentials from the answer.'))
  fireEvent.click(send())
  await within(card).findByText('Remove credentials from the answer.')
  expect(noteField.value).toBe('Keep v1 API')

  // Succeeding sends exact composed answers.
  fireEvent.click(send())
  await waitFor(() => expect(runsApi.AnswerQuestion).toHaveBeenLastCalledWith({
    runId: 'run-q-1',
    questionId: 'q-1',
    answers: ['port 8080', 'Race, Lint', 'Keep v1 API'],
  }))

  // Expiry / removal moves focus out of card to controls toolbar.
  noteField.focus()
  execApi.GetRunSnapshot.mockResolvedValue(baseDetail({ pendingQuestions: [] }))
  listeners.get('vela:execution:batch')?.({ data: { runId: 'run-q-1', events: [{ runId: 'run-q-1', sequence: 3, status: Status.Running }], lastSequence: 3 } })
  await waitFor(() => expect(screen.queryByLabelText('Agent question')).toBeNull())
  await waitFor(() => expect(document.activeElement).toBe(document.querySelector('.em-controls')))
})

test('read-only question after restart, questions-off hint, attempt history, and list labels', async () => {
  const now = Date.now()
  const detail = baseDetail({
    status: Status.Failed,
    pendingQuestions: [{
      id: 'q-ro', stepId: 'plan', attemptId: 'att-1', provider: 'claude', requestId: 'req-ro',
      questions: [{ question: 'Still waiting?' }], state: 'pending', createdMs: now - 60_000, expiresMs: now + 600_000,
    }],
    steps: [{
      stepId: 'plan', sourceId: 'plan', position: 0, kind: 'agent', disabled: false, status: Status.Failed, agent: 'codex',
      attempts: [{
        id: 'att-1', number: 1, status: Status.Failed,
        reason: 'The agent asked a question, but questions are off for this step',
        startedAt: new Date(now - 120_000).toISOString(), finishedAt: new Date(now).toISOString(),
        artifacts: [],
        questions: [
          { id: 'qh1', stepId: 'plan', attemptId: 'att-1', provider: 'codex', requestId: 'r1', questions: [{ question: 'Q1?' }], answers: ['A1'], state: 'answered', createdMs: now - 90_000, expiresMs: now, decidedMs: now - 80_000 },
          { id: 'qh2', stepId: 'plan', attemptId: 'att-1', provider: 'codex', requestId: 'r2', questions: [{ question: 'Q2?' }], state: 'expired', createdMs: now - 70_000, expiresMs: now, decidedMs: now - 60_000 },
          { id: 'qh3', stepId: 'plan', attemptId: 'att-1', provider: 'codex', requestId: 'r3', questions: [{ question: 'Q3?' }], state: 'cancelled', createdMs: now - 50_000, expiresMs: now, decidedMs: now - 40_000 },
        ],
      }],
      artifacts: [],
    }],
  })
  execApi.GetRunSnapshot.mockResolvedValue(detail)
  runsApi.QuestionInteractions.mockResolvedValue([{
    id: 'q-ro', stepId: 'plan', attemptId: 'att-1', provider: 'claude', requestId: 'req-ro',
    questions: [{ question: 'Still waiting?' }], expiresMs: now + 600_000, interactive: false,
  }])

  const { unmount } = render(<LiveMonitor runId="run-q-1" onBack={vi.fn()} />)
  const card = await screen.findByLabelText('Agent question')
  within(card).getByText('Still waiting?')
  within(card).getByText(/Vela restarted while this question was waiting/)
  expect(within(card).queryByRole('button', { name: 'Send answer' })).toBeNull()

  screen.getByText(/Turn on "May ask you questions" on this step/)
  const history = screen.getByLabelText('Attempt questions')
  within(history).getByText('Answer: A1')
  within(history).getAllByText('No one answered')
  within(history).getAllByText('Cancelled')
  unmount()

  // decisionLabel and RunList marking.
  const base: RunSummary = {
    runId: 'r1', workflowId: 'w1', workflowVersionId: 'v1', workflowName: 'Flow',
    status: Status.Running, completedSteps: 0, totalSteps: 1, lastSequence: 1,
    startedAt: new Date(now).toISOString(), updatedAt: new Date(now).toISOString(),
  }
  expect(decisionLabel({ ...base, pendingQuestionCount: 1 })).toBe('1 question')
  expect(decisionLabel({ ...base, pendingQuestionCount: 2 })).toBe('2 questions')
  expect(decisionLabel({ ...base, pendingPermissionCount: 1, pendingQuestionCount: 2 })).toBe('1 pending permission')
  expect(decisionLabel({ ...base, pendingApprovalId: 'a1', pendingQuestionCount: 2 })).toBe('Pending approval')

  render(<RunList items={[{ ...base, pendingQuestionCount: 1 }]} empty="None" onOpenRun={vi.fn()} />)
  screen.getByText('1 question')
})
