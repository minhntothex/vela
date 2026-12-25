// The invented state, held in memory, and what moves a run forward. It is just
// believable enough to click through: no engine and no validation.
import type { AutoResumeStatus, ChangeCommitItem, ChangeFileItem, ChangeRemote, GitIdentity, RunRequest, Workflow } from '../src/bindings/github.com/minhntothex/vela/internal/app/models'
import type { FileDiff } from '../src/bindings/github.com/minhntothex/vela/internal/gitrepo/models'
import type { LogEntry } from '../src/bindings/github.com/minhntothex/vela/internal/artifacts/models'
import type { RunEvent } from '../src/bindings/github.com/minhntothex/vela/internal/events/models'
import {
  Status,
  type ApprovalSummary,
  type ArtifactSummary,
  type CommitIdentity,
  type Preferences,
  type Profile,
  type Project,
  type RunDetail,
  type StepDetail,
} from '../src/bindings/github.com/minhntothex/vela/internal/storage/models'
import { OutputSource, StepType, type Step } from '../src/bindings/github.com/minhntothex/vela/internal/workflow/models'
import { emit } from './fixtures/runtime'

export interface WorktreeChangeState {
  unchanged: boolean
  parent: string
  tree: string
  files: ChangeFileItem[]
  filesHidden?: number
  diffs: Record<string, FileDiff>
  commits: ChangeCommitItem[]
  commitsTotal: number
  hooks?: string[]
  hasLfs?: boolean
  remotes: ChangeRemote[]
  failPush?: boolean
}

export interface Run {
  detail: RunDetail
  events: RunEvent[]
  workflow: Workflow
  samples?: Record<string, string>
  pauseRequested?: boolean
  change?: WorktreeChangeState
}

interface Log {
  count: number
  from: number
  command: boolean
}

export type Mode = 'ok' | 'errors' | 'slow' | 'loading'

function empty() {
  return {
    mode: 'ok' as Mode,
    delay: 2000,
    stepTime: 2500,
    // Until the app has started, the theme is read at once, so that a failing or
    // slow backend still shows the theme of the link.
    started: false,
    projects: [] as Project[],
    profiles: [] as Profile[],
    commitIdentities: [] as CommitIdentity[],
    gitIdentities: new Map<string, GitIdentity>(),
    workflows: [] as Workflow[],
    trusted: new Set<string>(),
    settings: { theme: 'system', defaultWorkspace: '~/code', shell: '/bin/zsh', timeoutSeconds: 600,
      maxAttempts: 1, retentionDays: 30, maxConcurrentRuns: 1, notifications: true } as Preferences,
    runs: [] as Run[],
    logs: new Map<string, Log>(),
    contents: new Map<string, string>(),
    // The text of each open tool request, by its ID.
    questions: new Map<string, string>(),
    previews: new Map<string, RunRequest>(),
    autoResume: new Map<string, AutoResumeStatus>(),
    changeReview: null as { token: string; runId: string; tree: string; parent: string } | null,
  }
}

export let world = empty()

let serial = 0
export const nextID = (prefix: string) => `${prefix}-${++serial}`

const timers = new Set<ReturnType<typeof setTimeout>>()
let ticker: ReturnType<typeof setInterval> | undefined

export function reset() {
  timers.forEach(clearTimeout)
  timers.clear()
  clearInterval(ticker)
  world = empty()
}

export function later(run: () => void) {
  const timer = setTimeout(() => { timers.delete(timer); run() }, world.stepTime)
  timers.add(timer)
}

export const iso = (at = Date.now()) => new Date(at).toISOString()

let notSimulatedNotice: (text: string) => void = () => {}
export function onNotSimulated(show: (text: string) => void) { notSimulatedNotice = show }

// The screens replace unknown backend errors with their own words, so the
// preview says on its own strip what happened.
export function notSimulated(what: string): never {
  const text = `The preview does not simulate ${what}.`
  notSimulatedNotice(text)
  throw new Error(text)
}

// Every fixture function goes through here: the delay, the failure, and copies
// on the way in and out, as a real backend would give.
export function serve<A extends unknown[], R>(call: (...args: A) => R, startup = false) {
  return async (...args: A): Promise<R> => {
    if (!startup || world.started) {
      if (world.mode === 'slow') await new Promise(resolve => setTimeout(resolve, world.delay))
      if (world.mode === 'errors') throw new Error('The preview backend is set to fail.')
      if (world.mode === 'loading') await new Promise(() => {})
    }
    return structuredClone(call(...structuredClone(args)))
  }
}

export function findRun(runId: string): Run {
  const run = world.runs.find(item => item.detail.runId === runId)
  if (!run) throw new Error('Run not found.')
  return run
}

export const stepDefinition = (run: Run, step: StepDetail): Step =>
  run.workflow.definition.Steps!.find(item => item.ID === (step.sourceId ?? step.stepId))!

// One step per round and one limit record per loop, as the stored run has them.
function expand(workflow: Workflow): StepDetail[] {
  const steps = workflow.definition.Steps ?? []
  const out: StepDetail[] = []
  const add = (step: Step, extra: Partial<StepDetail> = {}) => out.push({
    stepId: step.ID, position: out.length, kind: step.Type, disabled: step.Disabled,
    status: Status.Pending, attempts: [],
    ...(step.Type === StepType.Agent && { agent: step.Agent, profile: step.Profile }),
    ...(step.Type === StepType.Approval && { action: step.Action, target: step.Target }),
    ...extra,
  })
  for (let i = 0; i < steps.length; i++) {
    const loop = workflow.definition.Loops?.find(item => item.First === steps[i].ID)
    const end = steps.findIndex(item => item.ID === loop?.Last)
    // A saved draft can hold a loop without a usable last step.
    if (!loop || end < i) { add(steps[i]); continue }
    for (let round = 1; round <= loop.MaxRounds; round++) {
      for (const step of steps.slice(i, end + 1)) {
        add(step, { stepId: round > 1 ? `${step.ID}-r${round}` : step.ID, sourceId: step.ID, loop: loop.ID, round })
      }
    }
    out.push({ stepId: `${loop.ID}-limit`, loop: loop.ID, limit: true, position: out.length, kind: 'loop_limit',
      disabled: false, status: Status.Pending, attempts: [] })
    i = end
  }
  return out
}

export function newRun(runId: string, workflow: Workflow, project: Project, at: number, inputs: Record<string, string> = {}): Run {
  const run: Run = {
    workflow: structuredClone(workflow),
    events: [],
    detail: {
      runId, projectId: project.id, projectName: project.name, workflowId: workflow.id,
      workflowVersionId: workflow.versionId, workflowName: workflow.definition.Name, status: Status.Running,
      nextStep: 0, lastSequence: 1, startedAt: iso(at), updatedAt: iso(at), inputs,
      steps: expand(workflow), approvals: [], pendingPermissions: [],
    },
  }
  world.runs.unshift(run)
  return run
}

export function newTestRun(
  runId: string,
  workflow: Workflow,
  project: Project,
  stepId: string,
  at: number,
  inputs: Record<string, string> = {},
  samples: Record<string, string> = {},
): Run {
  const step = workflow.definition.Steps!.find(item => item.ID === stepId)!
  const run: Run = {
    workflow: structuredClone(workflow),
    events: [],
    samples: { ...samples },
    detail: {
      runId, projectId: project.id, projectName: project.name, workflowId: workflow.id,
      workflowVersionId: workflow.versionId, workflowName: workflow.definition.Name, status: Status.Running,
      nextStep: 0, lastSequence: 1, startedAt: iso(at), updatedAt: iso(at), inputs,
      testStep: stepId,
      steps: [{
        stepId: step.ID, sourceId: step.ID, position: 0, kind: step.Type, disabled: false,
        status: Status.Pending, attempts: [],
        ...(step.Type === StepType.Agent && { agent: step.Agent, profile: step.Profile }),
      }],
      approvals: [], pendingPermissions: [],
    },
  }
  world.runs.unshift(run)
  return run
}

export const currentStep = (run: Run): StepDetail | undefined => run.detail.steps![run.detail.nextStep]

export const liveAttempt = (run: Run) =>
  currentStep(run)?.attempts?.find(item => item.status === Status.Running)

function hash(text: string) {
  let value = 0
  for (const char of text) value = (value * 31 + char.charCodeAt(0)) >>> 0
  return value.toString(16).padStart(8, '0').repeat(8)
}

function content(run: Run, step: StepDetail, source: OutputSource, filename: string): string {
  if (source === OutputSource.FinalLine) return 'CHANGES\n'
  if (source === OutputSource.Stdout) {
    return '=== RUN   TestCacheExpiry\n--- PASS: TestCacheExpiry (0.01s)\n=== RUN   TestEmptyKey\n--- PASS: TestEmptyKey (0.00s)\nPASS\nok  \tatlas/cache\t0.214s\n'
  }
  if (filename === 'plan.md') {
    return '# Plan\n\n1. Refresh an expired entry on the next read.\n2. Cover the empty key and the exact time limit.\n\nFiles: `cache/store.go`, `cache/store_test.go`.\n'
  }
  return `# Cache expiry review\n\nExpired entries refresh on the next read. A fresh entry returns at once, without a second request.\n\n## What changed\n\n- Added a check for stale entries.\n- Covered empty keys and expiry at the exact time limit.\n\n## Result\n\nNo blocking issues. 42 tests passed, 0 failed.\n\nRecorded by step \`${step.stepId}\` of run \`${run.detail.runId}\`.\n`
}

function artifacts(run: Run, step: StepDetail, attemptId: string): ArtifactSummary[] {
  return Object.entries(stepDefinition(run, step).Outputs ?? {}).map(([name, output]) => {
    const text = content(run, step, output!.Source, output!.Filename)
    world.contents.set(`${attemptId}:${name}`, text)
    return { runId: run.detail.runId, stepId: step.stepId, attemptId, name, source: output!.Source,
      filename: output!.Filename, size: text.length, sha256: hash(attemptId + name) }
  })
}

export function startAttempt(run: Run, step: StepDetail, at = Date.now(), lines = 3) {
  const id = nextID('att')
  step.status = Status.Running
  step.attempts = [...step.attempts ?? [], { id, number: (step.attempts?.length ?? 0) + 1,
    status: Status.Running, startedAt: iso(at), artifacts: [] }]
  world.logs.set(id, { count: lines, from: at, command: step.kind === 'command' })
  run.detail.status = Status.Running
  run.detail.usageLimit = undefined
  run.detail.updatedAt = iso(at)
}

export function endAttempt(run: Run, step: StepDetail, status: Status, at = Date.now(), reason?: string) {
  const attempt = step.attempts![step.attempts!.length - 1]
  Object.assign(attempt, { status, reason, finishedAt: iso(at) })
  if (status === Status.Completed) {
    attempt.artifacts = artifacts(run, step, attempt.id)
    const log = world.logs.get(attempt.id)!
    log.count = Math.max(log.count, 16)
  }
  step.status = status
  run.detail.updatedAt = iso(at)
}

// What a step produced, in this run or in the one it was reused from.
export const outputs = (step?: StepDetail) => step?.attempts?.at(-1)?.artifacts ?? step?.artifacts ?? []

export function openApproval(run: Run, step: StepDetail, at = Date.now()) {
  const evidence = (stepDefinition(run, step).Evidence ?? []).flatMap(reference => {
    const [, producer, , name] = reference.split('.')
    return outputs(run.detail.steps!.find(item => item.stepId === producer)).filter(item => item.name === name)
  })
  const approval: ApprovalSummary = { id: nextID('approval'), stepId: step.stepId, target: step.target!,
    action: step.action, decision: '', evidenceVersion: hash(run.detail.runId + step.stepId),
    expiresMs: at + 86_400_000, createdMs: at, evidence }
  step.status = Status.AwaitingApproval
  run.detail.status = Status.AwaitingApproval
  run.detail.pendingApproval = approval
  run.detail.approvals = [...run.detail.approvals ?? [], approval]
}

export function reachLimit(run: Run) {
  run.detail.status = Status.Paused
  run.detail.limitReached = true
}

export function ask(run: Run, step: StepDetail, text: string) {
  const id = nextID('permission')
  world.questions.set(id, text)
  run.detail.pendingPermissions = [...run.detail.pendingPermissions ?? [], { id, stepId: step.stepId,
    attemptId: step.attempts!.at(-1)!.id, provider: 'claude', requestId: 'toolu_01preview',
    expiresMs: Date.now() + 86_400_000, createdMs: Date.now() }]
}

function notify(run: Run, kind: string, title: string, detail?: string) {
  const { runId, workflowName, projectName, lastSequence, testStep } = run.detail
  if (!world.settings.notifications) return
  emit('vela:notification', { id: `${runId}:${lastSequence}`, runId, kind, title,
    body: [testStep ? `Test of step ${testStep}` : workflowName, projectName, detail].filter(Boolean).join(' · '), sequence: lastSequence })
}

// The screens reload the snapshot after a terminal event.
export function changed(run: Run) {
  const event: RunEvent = { runId: run.detail.runId, sequence: ++run.detail.lastSequence,
    status: run.detail.status, recordedAt: iso(), terminal: true }
  run.detail.updatedAt = event.recordedAt
  run.events.push(event)
  emit('vela:execution:batch', { runId: event.runId, events: [event], lastSequence: event.sequence })
}

// Starts the step the run is at, or stops where it needs a decision or ends.
export function advance(run: Run) {
  const { detail } = run
  let step = currentStep(run)
  while (step && (step.disabled || step.status === Status.Skipped)) step = detail.steps![++detail.nextStep]
  if (!step) {
    detail.status = Status.Completed
    changed(run)
    notify(run, 'completed', 'Run completed')
  } else if (run.pauseRequested) {
    run.pauseRequested = false
    detail.status = Status.Paused
    changed(run)
  } else if (step.limit) {
    reachLimit(run)
    changed(run)
    notify(run, 'loop_limit', 'Loop limit reached', 'Continue with the last result or cancel the run')
  } else if (step.kind === 'approval') {
    openApproval(run, step)
    changed(run)
    notify(run, 'awaiting_approval', 'Approval required', `Pending decision at ${step.stepId}`)
  } else {
    startAttempt(run, step)
    changed(run)
    finishLater(run)
  }
}

// Completes the running step after a moment, if nothing else ended it first.
export function finishLater(run: Run) {
  const attempt = liveAttempt(run)?.id
  if (!attempt) return
  later(() => {
    if (run.detail.status !== Status.Running || liveAttempt(run)?.id !== attempt) return
    endAttempt(run, currentStep(run)!, Status.Completed)
    run.detail.pendingPermissions = []
    run.detail.nextStep++
    advance(run)
  })
}

export function logLine(attemptId: string, index: number): LogEntry {
  const log = world.logs.get(attemptId)!
  const n = index + 1
  return {
    seq: n,
    timestamp: iso(log.from + index * 40),
    stream: index === 0 ? 'system' : index % 97 === 96 ? 'stderr' : 'stdout',
    text: index === 0 ? 'Attempt started'
      : index % 97 === 96 ? `warning: cache entry ${n} is stale, reading it again`
        : log.command ? `--- PASS: TestCache/case_${n} (0.00s)` : `Reading internal/cache/entry_${n}.go`,
    offset: index * LINE,
    endOffset: n * LINE,
  }
}

// The preview's log offsets advance by a fixed size per line.
export const LINE = 256

// Lines keep arriving for the step each running run is on.
export function startTicker(every = 700) {
  clearInterval(ticker)
  ticker = setInterval(() => {
    for (const run of world.runs) {
      const attempt = run.detail.status === Status.Running ? liveAttempt(run) : undefined
      if (!attempt) continue
      const log = world.logs.get(attempt.id)!
      const chunk = { ...logLine(attempt.id, log.count++), runId: run.detail.runId,
        stepId: currentStep(run)!.stepId, attemptId: attempt.id }
      emit('vela:execution:batch', { runId: run.detail.runId, logs: [chunk], lastSequence: run.detail.lastSequence })
    }
  }, every)
}
