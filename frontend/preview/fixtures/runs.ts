import type {
  AGYSessionUsage as AGYSessionUsageSummary,
  AnswerQuestionRequest,
  ApprovalDecisionRequest,
  AutoResumeStatus as AutoResumeState,
  ChangeReview,
  CommitChangeRequest,
  CommitChangeResult,
  ControlPreview,
  ControlPreviewRequest,
  CopiedSample,
  CopySamplesRequest,
  DescribeStepTestRequest,
  LinkedRerunRequest,
  PermissionInteraction,
  PermissionResponseRequest,
  PushChangeRequest,
  PushChangeResult,
  QuestionInteraction,
  RunPreview,
  RunRequest,
  RunResult,
  StepControlRequest,
  StepTestDescription,
  StepTestInput,
  StepTestSample,
  TestPreview,
  Workflow,
  WorktreeRemoval,
  WorktreeUsage as WorktreeUsageSummary,
} from '../../src/bindings/github.com/minhntothex/vela/internal/app/models'
import type { FileDiff } from '../../src/bindings/github.com/minhntothex/vela/internal/gitrepo/models'
import { Status, type ApprovalSummary, type StepDetail } from '../../src/bindings/github.com/minhntothex/vela/internal/storage/models'
import { StepType } from '../../src/bindings/github.com/minhntothex/vela/internal/workflow/models'
import { emit } from './runtime'
import {
  advance,
  changed,
  currentStep,
  endAttempt,
  findRun,
  finishLater,
  liveAttempt,
  newRun,
  newTestRun,
  nextID,
  notSimulated,
  outputs,
  serve,
  startAttempt,
  stepDefinition,
  world,
  type Run,
} from '../world'

const result = (run: Run): RunResult =>
  ({ id: run.detail.runId, status: run.detail.status, step: currentStep(run)?.stepId ?? '', cleanupUncertain: false })

const newRunID = () => (Date.now().toString(16) + nextID('r').slice(2)).slice(-10)

function stepTestInfo(workflow: Workflow, stepId: string): StepTestDescription {
  const steps = workflow.definition.Steps ?? []
  const idx = steps.findIndex(s => s.ID === stepId)
  if (idx < 0) throw new Error('That step is not in this workflow.')
  const step = steps[idx]
  if (step.Type === StepType.Approval) throw new Error('Approval steps cannot be tested.')
  if (step.Disabled) throw new Error('Enable the step and save the workflow before testing it.')
  if (steps.some(s => s.Type === StepType.Approval && s.Target === stepId)) {
    throw new Error('Steps protected by an approval cannot be tested.')
  }
  const inputs: StepTestInput[] = []
  const samples: StepTestSample[] = []
  const seenInputs = new Set<string>()
  const seenSamples = new Set<string>()
  const texts = [step.Prompt, ...(step.Args ?? [])].filter(Boolean)
  for (const text of texts) {
    for (const match of text.matchAll(/{{\s*([^}]+?)\s*}}/g)) {
      const expr = match[1].trim()
      const parts = expr.split('.')
      if (parts[0] === 'inputs' && parts.length === 2 && !seenInputs.has(parts[1])) {
        seenInputs.add(parts[1])
        inputs.push({ name: parts[1], required: Boolean(workflow.definition.Inputs?.[parts[1]]?.Required) })
      } else if ((parts[0] === 'steps' || parts[0] === 'previous') && parts.length === 5 && parts[2] === 'outputs' && parts[4] === 'content' && !seenSamples.has(expr)) {
        seenSamples.add(expr)
        const producer = steps.find(s => s.ID === parts[1])
        const out = producer?.Outputs?.[parts[3]]
        samples.push({
          expression: expr,
          producer: parts[1],
          output: parts[3],
          previous: parts[0] === 'previous' || undefined,
          finalLine: out?.Source === 'final_line' || undefined,
          values: out?.Values ? [...out.Values] : undefined,
        })
      }
    }
  }
  const loop = (workflow.definition.Loops ?? []).find(l => {
    const first = steps.findIndex(s => s.ID === l.First)
    const last = steps.findIndex(s => s.ID === l.Last)
    return first >= 0 && last >= 0 && idx >= first && idx <= last
  })
  const earlierApprovals = steps.slice(0, idx).filter(s => !s.Disabled && s.Type === StepType.Approval).map(s => s.ID)
  const test: TestPreview = {
    step: stepId,
    conditions: step.When?.length ? step.When.map(c => ({ ref: c.Ref, test: c.Test })) : undefined,
    loop: loop?.ID,
    earlierApprovals: earlierApprovals.length ? earlierApprovals : undefined,
    startsNewSession: Boolean(step.Continue) || undefined,
  }
  return { inputs, samples, test }
}

function resolvePreviewText(text: string, inputs?: { [key: string]: string | undefined } | null, samples?: { [key: string]: string | undefined } | null): string {
  return text.replace(/{{\s*([^}]+?)\s*}}/g, (all, raw: string) => {
    const expr = raw.trim()
    if (samples && Object.hasOwn(samples, expr)) return samples[expr] ?? ''
    const parts = expr.split('.')
    if (parts[0] === 'inputs' && parts.length === 2) return inputs?.[parts[1]] ?? ''
    return all
  })
}

function agyPreviewPrompt(agent: string, level: string, workspace: string, prompt: string): string {
  return agent === 'agy' ? `The project folder is ${workspace}. Use absolute paths inside it.${level === 'run-commands' ? ' Commands start in another, empty folder, so change to the project folder first in each command.' : ''}\n\n${prompt}` : prompt
}

function previewNotes(agent: string, level: string, mayAsk: boolean): string[] | undefined {
  const notes: string[] = []
  if (agent === 'agy') {
    notes.push('Antigravity runs with a private configuration, so your own Antigravity rules, hooks, servers and skills do not load.')
    if (level === 'read-only' || level === 'workspace-write') {
      notes.push('Vela sends the names of the project files, up to 2,000, without files that Git ignores.')
    }
    if (level === 'workspace-write') {
      notes.push('One denied request fails the step.')
    }
  }
  if (mayAsk) notes.push('A step that may ask waits up to 30 minutes for an answer, and its timeout goes on meanwhile.')
  return notes.length ? notes : undefined
}

export const PreviewRun = serve((req: RunRequest): RunPreview => {
  const workflow = world.workflows.find(item => item.id === req.workflowId)!
  const project = world.projects.find(item => item.id === req.projectId)!
  const token = nextID('preview')
  world.previews.set(token, req)
  if (req.test) {
    const info = stepTestInfo(workflow, req.test.stepId)
    const step = (workflow.definition.Steps ?? []).find(s => s.ID === req.test!.stepId)!
    const profile = world.profiles.find(item => item.name === step.Profile)
    const choice = req.modelChoices?.[step.ID]
    return {
      token, workspace: project.root,
      test: info.test,
      worktree: req.worktree ? {
        branch: `vela/${workflow.id}-preview`,
        base: 'a3b4c5d6e7f8091a2b3c4d5e6f7a8b9c0d1e2f3a',
        folder: `/Users/demo/Library/Application Support/Vela/worktrees/${token}`,
        new: true,
        changes: 2,
        ignored: ['node_modules', '.env', 'dist'],
        ignoredTotal: 5,
        submodules: ['vendor/kit'],
        submodulesTotal: 1,
      } : undefined,
      steps: [{
        id: step.ID, executable: step.Type === StepType.Agent ? `/usr/local/bin/${step.Agent}` : step.Executable,
        profile: step.Profile, policy: step.Type === StepType.Command ? 'Command' : '',
        prompt: step.Prompt ? agyPreviewPrompt(step.Agent, profile?.permission ?? 'read-only', project.root, resolvePreviewText(step.Prompt, req.inputs, req.test.samples)) : '',
        args: step.Args ? step.Args.map(a => resolvePreviewText(a, req.inputs, req.test!.samples)) : null,
        pending: null,
        mayAsk: step.Questions || undefined,
        capabilities: step.Type === StepType.Agent ? { agent: step.Agent, level: profile?.permission ?? 'read-only',
          model: choice?.model ?? profile?.model, effort: choice?.effort ?? profile?.effort,
          editWithoutAsking: profile?.editWithoutAsking, changedForRun: Boolean(choice),
          notes: previewNotes(step.Agent, profile?.permission ?? 'read-only', Boolean(step.Questions)) } : undefined,
      }],
    }
  }
  const steps = (workflow.definition.Steps ?? []).filter(step => !step.Disabled && step.Type !== StepType.Approval)
  const gates = (workflow.definition.Steps ?? []).filter(step => step.Type === StepType.Approval && step.When?.length)
  const loops = (workflow.definition.Loops ?? []).map(loop =>
    ({ id: loop.ID, first: loop.First, last: loop.Last, rounds: loop.MaxRounds }))
  return {
    token, workspace: project.root,
    autoResume: req.autoResume || undefined,
    worktree: req.worktree ? {
      branch: `vela/${workflow.id}-preview`,
      base: 'a3b4c5d6e7f8091a2b3c4d5e6f7a8b9c0d1e2f3a',
      folder: `/Users/demo/Library/Application Support/Vela/worktrees/${token}`,
      new: true,
      changes: 2,
      ignored: ['node_modules', '.env', 'dist'],
      ignoredTotal: 5,
      submodules: ['vendor/kit'],
      submodulesTotal: 1,
    } : undefined,
    loops: loops.length ? loops : undefined,
    maxAgentTurns: steps.filter(step => step.Type === StepType.Agent).length * (loops[0]?.rounds ?? 1),
    longestSeconds: 3600,
    bypasses: gates.map(({ ID, Target, When }) => ({ gateId: ID, targetId: Target, certain: false,
      tests: When!.map(({ Ref, Test }) => ({ ref: Ref, test: Test })) })),
    conditions: gates.map(({ ID, When }) => ({ stepId: ID, outcome: 'may_skip',
      tests: When!.map(({ Ref, Test }) => ({ ref: Ref, test: Test })) })),
    steps: steps.map(step => {
      const profile = world.profiles.find(item => item.name === step.Profile)
      const choice = req.modelChoices?.[step.ID]
      const kept = steps.some(other => other.Continue === step.ID)
      return {
        id: step.ID, executable: step.Type === StepType.Agent ? `/usr/local/bin/${step.Agent}` : step.Executable,
        profile: step.Profile, policy: step.Type === StepType.Command ? 'Command' : '',
        prompt: step.Prompt ? agyPreviewPrompt(step.Agent, profile?.permission ?? 'read-only', project.root, step.Prompt) : step.Prompt,
        args: step.Args, pending: null,
        continues: step.Continue || undefined,
        keepsSession: kept || undefined,
        mayAsk: step.Questions || undefined,
        capabilities: step.Type === StepType.Agent ? { agent: step.Agent, level: profile?.permission ?? 'read-only',
          model: choice?.model ?? profile?.model, effort: choice?.effort ?? profile?.effort,
          editWithoutAsking: profile?.editWithoutAsking, changedForRun: Boolean(choice),
          notes: previewNotes(step.Agent, profile?.permission ?? 'read-only', Boolean(step.Questions)) } : undefined,
      }
    }),
  }
})

export const CancelRun = serve((token: string): void => { world.previews.delete(token) })

export const StartRun = serve((token: string): RunResult => {
  const req = world.previews.get(token)
  if (!req) throw new Error('The preview expired.')
  world.previews.delete(token)
  const wf = world.workflows.find(item => item.id === req.workflowId)!
  const proj = world.projects.find(item => item.id === req.projectId)!
  const run = req.test
    ? newTestRun(newRunID(), wf, proj, req.test.stepId, Date.now(), req.inputs as Record<string, string> ?? {}, req.test.samples as Record<string, string> ?? {})
    : newRun(newRunID(), wf, proj, Date.now(), req.inputs as Record<string, string> ?? {})
  if (req.worktree) {
    run.detail.worktree = {
      folder: `/Users/demo/Library/Application Support/Vela/worktrees/${run.detail.runId}`,
      branch: `vela/${run.workflow.id}-${run.detail.runId.slice(0, 8)}`,
      base: 'a3b4c5d6e7f8091a2b3c4d5e6f7a8b9c0d1e2f3a',
    }
  }
  advance(run)
  return result(run)
})

export const CancelActiveRun = serve((runID: string): void => {
  const run = findRun(runID)
  const step = currentStep(run)
  if (step && liveAttempt(run)) endAttempt(run, step, Status.Cancelled)
  else if (step) step.status = Status.Cancelled
  Object.assign(run.detail, { status: Status.Cancelled, limitReached: false, usageLimit: undefined, pendingApproval: null, pendingPermissions: [] })
  changed(run)
})

export const PauseRun = serve((runID: string): void => {
  const run = findRun(runID)
  run.pauseRequested = true
  finishLater(run)
})

export const ResumeRun = serve((runID: string): RunResult => {
  const run = findRun(runID)
  advance(run)
  return result(run)
})

export const ContinuePastLimit = serve((req: StepControlRequest): RunResult => {
  const run = findRun(req.runId)
  currentStep(run)!.status = Status.Completed
  run.detail.limitReached = false
  run.detail.nextStep++
  advance(run)
  return result(run)
})

export const RetryStep = serve((req: StepControlRequest): RunResult => {
  const run = findRun(req.runId)
  startAttempt(run, currentStep(run)!)
  changed(run)
  finishLater(run)
  return result(run)
})

export const SkipStep = serve((req: StepControlRequest): void => {
  const run = findRun(req.runId)
  currentStep(run)!.status = Status.Skipped
  run.detail.nextStep++
  run.detail.status = Status.Paused
  run.detail.usageLimit = undefined
  changed(run)
})

// A rerun or a run again is a new linked run that keeps the steps before start.
function child(parent: Run, start: number, feedback?: string): RunResult {
  const run = newRun(newRunID(), parent.workflow,
    world.projects.find(item => item.id === parent.detail.projectId) ?? world.projects[0], Date.now(),
    parent.detail.inputs as Record<string, string>)
  run.detail.parentRunId = parent.detail.runId
  run.detail.feedback = feedback || undefined
  run.detail.fromStep = parent.detail.steps![start].stepId
  parent.detail.steps!.slice(0, start).forEach((step, i) => {
    const attempt = step.attempts?.at(-1)
    run.detail.steps![i] = { ...structuredClone(step), attempts: [],
      artifacts: outputs(step),
      reusedFrom: attempt ? { runId: parent.detail.runId, stepId: step.stepId, attemptId: attempt.id } : step.reusedFrom }
  })
  run.detail.nextStep = start
  advance(run)
  return result(run)
}

function rerunStart(run: Run, stepId: string): number {
  const steps = run.detail.steps!
  let index = Math.max(0, steps.findIndex(step => step.stepId === stepId))
  while (index > 0 && steps[index - 1].kind === 'approval') index--
  return index
}

export const RerunFromStep = serve((req: LinkedRerunRequest): RunResult => {
  const parent = findRun(req.parentRunId)
  return child(parent, rerunStart(parent, req.stepId), req.feedback)
})

export const RunAgain = serve((runID: string): RunResult => child(findRun(runID), 0))

const SUMMARIES: Record<string, string> = {
  cancel: 'Cancel the run. Completed results stay recorded.',
  resume: 'Resume the run from its current step.',
  continue_limit: 'Continue with the last result and resume the run.',
  retry: 'Run the failed step again in this run.',
  skip: 'Skip the step without running it. The next step does not start yet.',
  rerun: 'Start a linked run that reuses the earlier results.',
  run_again: 'Start a new run from step 1 with no inherited results.',
}

export const PreviewControl = serve((req: ControlPreviewRequest): ControlPreview => {
  const run = findRun(req.runId)
  const ids = (steps: StepDetail[]) => steps.filter(step => !step.limit).map(step => step.stepId)
  const steps = run.detail.steps!
  const start = req.action === 'run_again' ? 0 : req.action === 'rerun' ? rerunStart(run, req.stepId)
    : req.action === 'continue_limit' ? run.detail.nextStep + 1 : run.detail.nextStep
  const runs = req.action !== 'cancel' && req.action !== 'skip'
  const limit = req.action === 'resume' ? run.detail.usageLimit : undefined
  const changedFiles = limit?.changedWorkspace ? ' The attempt that hit the usage limit changed files, and those changes stay.' : ''
  return {
    action: req.action, allowed: true, summary: (SUMMARIES[req.action] ?? '') + changedFiles, sequence: run.detail.lastSequence,
    usageLimit: limit,
    autoResume: runs && Boolean(world.autoResume.get(req.runId)?.enabled) || undefined,
    reusedSteps: req.action === 'cancel' || req.action === 'run_again' ? [] : ids(steps.slice(0, start)),
    stepsToRun: runs ? ids(steps.slice(start)) : [],
    needsFeedback: req.action === 'rerun' && stepDefinition(run, steps[start]).Type === StepType.Agent,
  }
})

export const DecideApproval = serve((req: ApprovalDecisionRequest): RunResult => {
  const run = findRun(req.runId)
  const approval = run.detail.approvals!.find(item => item.id === req.approvalId)!
  Object.assign(approval, { decision: req.decision, feedback: req.feedback || undefined, decidedMs: Date.now() })
  run.detail.pendingApproval = null
  if (req.decision === 'approved') {
    currentStep(run)!.status = Status.Completed
    run.detail.status = Status.Running
    run.detail.nextStep++
    advance(run)
  } else {
    currentStep(run)!.status = Status.Cancelled
    run.detail.status = Status.Cancelled
    changed(run)
  }
  return result(run)
})

export const ReopenApproval = serve((_runID: string, _stepID: string): ApprovalSummary => notSimulated('reopening an expired approval'))

export const PermissionInteractions = serve((runID: string): PermissionInteraction[] =>
  findRun(runID).detail.pendingPermissions!.map(item => ({
    id: item.id, stepId: item.stepId, attemptId: item.attemptId, provider: item.provider,
    requestId: item.requestId, expiresMs: item.expiresMs, interactive: true, reason: world.questions.get(item.id),
  })))

export const RespondPermission = serve((req: PermissionResponseRequest): void => {
  const run = findRun(req.runId)
  run.detail.pendingPermissions = run.detail.pendingPermissions!.filter(item => item.id !== req.permissionId)
  changed(run)
  // The step keeps waiting until every request is answered.
  if (!run.detail.pendingPermissions.length) finishLater(run)
})

export const AutoResumeStatus = serve((runID: string): AutoResumeState =>
  world.autoResume.get(runID) ?? {
    enabled: false,
    used: 0,
    max: 0,
    plannedMs: 0,
    waiting: false,
  })

export const CancelAutoResume = serve((runID: string): void => {
  const current = world.autoResume.get(runID)
  if (current && current.plannedMs > 0) {
    world.autoResume.set(runID, {
      ...current,
      plannedMs: 0,
      waiting: false,
      reason: 'Automatic resume was cancelled. You can still resume the run manually.',
    })
    emit('vela:auto-resume', runID)
  }
})

export const RemoveWorktree = serve((runID: string): WorktreeRemoval => {
  const run = findRun(runID)
  const worktree = run.detail.worktree
  if (!worktree) throw new Error('This run does not have a Git worktree.')
  if (worktree.missing) throw new Error('The worktree is already gone.')
  worktree.missing = true
  changed(run)
  return { branch: worktree.branch, branchKept: true }
})

export const AGYSessionUsage = serve((): AGYSessionUsageSummary => ({ count: 1, bytes: 49_152 }))

export const WorktreeUsage = serve((): WorktreeUsageSummary => {
  const active = world.runs.filter(r => r.detail.worktree && !r.detail.worktree.missing).length
  const unlisted = active > 0 ? 1 : 0
  return {
    folder: '/Users/demo/Library/Application Support/Vela/worktrees',
    count: active + unlisted,
    bytes: (active + unlisted) * 137_333_333,
    unlisted,
  }
})

export const ShowWorktree = serve((_runID: string): void => notSimulated('opening a folder in Finder'))

export const ShowWorktreesFolder = serve((): void => notSimulated('opening a folder in Finder'))

export const QuestionInteractions = serve((runID: string): QuestionInteraction[] =>
  (findRun(runID).detail.pendingQuestions ?? []).map(item => ({
    id: item.id, stepId: item.stepId, attemptId: item.attemptId, provider: item.provider,
    requestId: item.requestId, questions: item.questions, expiresMs: item.expiresMs, interactive: true,
  })))

export const DescribeStepTest = serve((req: DescribeStepTestRequest): StepTestDescription => {
  const workflow = world.workflows.find(item => item.id === req.workflowId)
  if (!workflow) throw new Error('The workflow version changed. Reopen the saved workflow.')
  return stepTestInfo(workflow, req.stepId)
})

export const CopySamples = serve((req: CopySamplesRequest): CopiedSample[] => {
  const workflow = world.workflows.find(item => item.id === req.workflowId)
  if (!workflow) throw new Error('The workflow version changed. Reopen the saved workflow.')
  const info = stepTestInfo(workflow, req.stepId)
  const source = findRun(req.runId)
  if (source.detail.workflowId !== workflow.id || source.detail.testStep) {
    throw new Error('Choose a real run of this workflow.')
  }
  return (info.samples ?? []).map(sample => {
    const rows = (source.detail.steps ?? []).filter(s => (s.sourceId || s.stepId) === sample.producer)
    if (!rows.length) return { expression: sample.expression, found: false, reason: 'That step is not in this run.' }
    const chosen = sample.previous ? rows[0] : rows[rows.length - 1]
    if (chosen.status === Status.Skipped) {
      return { expression: sample.expression, found: true, text: '', sourceStep: sample.producer, round: chosen.round }
    }
    const art = outputs(chosen).find(a => a.name === sample.output)
    if (!art) return { expression: sample.expression, found: false, sourceStep: sample.producer, round: chosen.round, reason: 'That step did not produce this output.' }
    const text = world.contents.get(`${art.attemptId}:${art.name}`)
    if (text === undefined) return { expression: sample.expression, found: false, sourceStep: sample.producer, round: chosen.round, reason: 'The saved output file is missing or changed.' }
    return { expression: sample.expression, found: true, text: sample.finalLine ? text.trim() : text, sourceStep: sample.producer, round: chosen.round }
  })
})


export const AnswerQuestion = serve((req: AnswerQuestionRequest): void => {
  const run = findRun(req.runId)
  const pending = run.detail.pendingQuestions ?? []
  const found = pending.find(q => q.id === req.questionId)
  if (!found) throw new Error('interactive tool response is not supported or request is no longer active')
  run.detail.pendingQuestions = pending.filter(q => q.id !== req.questionId)
  const step = run.detail.steps?.find(s => s.stepId === found.stepId)
  const attempt = step?.attempts?.find(a => a.id === found.attemptId)
  if (attempt) {
    attempt.questions = [...(attempt.questions ?? []), { ...found, state: 'answered', answers: req.answers, decidedMs: Date.now() }]
  }
  changed(run)
  if (!run.detail.pendingQuestions.length) finishLater(run)
})

export const PrepareChange = serve((runID: string): ChangeReview => {
  const run = findRun(runID)
  const wt = run.detail.worktree
  if (!wt) throw new Error('This run does not have a Git worktree.')
  if (wt.missing) throw new Error("The run's worktree is gone, so this run cannot continue.")
  const state = run.change ?? {
    unchanged: true,
    parent: wt.base,
    tree: wt.base,
    files: [],
    diffs: {},
    commits: [],
    commitsTotal: 0,
    remotes: [{ name: 'origin', url: `git@example.com:team/${run.detail.projectId ?? 'project'}.git`, canPush: true }],
  }
  const project = world.projects.find(item => item.id === run.detail.projectId)
  const identities = world.commitIdentities.map(item => ({ id: item.id, name: item.name, email: item.email }))
  const git = project ? world.gitIdentities.get(project.id) : undefined
  const gitIdentity = git?.found ? { name: git.name, email: git.email } : undefined
  const projectChoice = project?.commitIdentityId
    ? identities.find(item => item.id === project.commitIdentityId)
    : undefined
  const identity = projectChoice
    ? { id: projectChoice.id, name: projectChoice.name, email: projectChoice.email, source: 'project' }
    : gitIdentity
      ? { name: gitIdentity.name, email: gitIdentity.email, source: 'git' }
      : { source: 'none' }

  const token = nextID('change')
  world.changeReview = { token, runId: runID, tree: state.tree, parent: state.parent }
  return {
    token,
    runId: runID,
    base: wt.base,
    parent: state.parent,
    branch: wt.branch,
    tree: state.tree,
    unchanged: state.unchanged,
    files: state.files,
    filesTotal: state.files.length + (state.filesHidden ?? 0),
    filesHidden: state.filesHidden,
    commits: state.commits,
    commitsTotal: state.commitsTotal,
    hasLfs: state.hasLfs,
    identity,
    identities,
    gitIdentity,
    remotes: state.remotes,
    hooks: state.hooks,
    recordedCommits: run.detail.commits ?? [],
    recordedPushes: run.detail.pushes ?? [],
  }
})

export const ChangeFile = serve((token: string, path: string): FileDiff => {
  const active = world.changeReview
  if (!active || active.token !== token) throw new Error('This review is out of date. Refresh it.')
  const run = findRun(active.runId)
  const diff = run.change?.diffs[path]
  if (!diff) throw new Error('That file is not part of this review.')
  return diff
})

export const CommitChange = serve((req: CommitChangeRequest): CommitChangeResult => {
  const active = world.changeReview
  if (!active || active.token !== req.token) throw new Error('This review is out of date. Refresh it.')
  const run = findRun(active.runId)
  const wt = run.detail.worktree!
  const state = run.change
  if (!state || state.unchanged) throw new Error('There is nothing to commit.')
  if (!req.message.trim()) throw new Error('Enter a valid UTF-8 commit message without NUL characters.')
  const chosen = req.identityId
    ? world.commitIdentities.find(item => item.id === req.identityId)
    : world.gitIdentities.get(run.detail.projectId ?? '')
  if (!chosen || ('found' in chosen && !chosen.found)) {
    throw new Error('The commit identity changed or is no longer available. Refresh the review.')
  }
  const commitHash = (Date.now().toString(16) + 'abcdef1234567890abcdef1234567890abcdef12').slice(0, 40)
  world.changeReview = null
  const createdAt = new Date().toISOString()
  run.detail.commits = [...(run.detail.commits ?? []), {
    commitHash,
    parentHash: state.parent,
    treeHash: state.tree,
    branch: wt.branch,
    name: chosen.name,
    email: chosen.email,
    message: req.message,
    createdAt,
  }]
  state.parent = commitHash
  state.unchanged = true
  state.files = []
  state.diffs = {}
  state.commits = [{
    hash: commitHash,
    subject: req.message.split(/\r?\n/)[0] ?? '',
    name: chosen.name,
    email: chosen.email,
  }, ...state.commits]
  state.commitsTotal += 1

  const out: CommitChangeResult = { commit: commitHash }
  if (req.remote) {
    const rem = state.remotes.find(item => item.name === req.remote)
    if (!rem) throw new Error('The chosen remote is not part of this review. Refresh it.')
    if (!rem.canPush) throw new Error(rem.pushReason || 'The push was rejected by the remote.')
    const failed = Boolean(state.failPush)
    out.pushed = !failed
    out.pushResult = failed ? 'failed' : 'pushed'
    out.pushFailureKind = failed ? 'unreachable' : ''
    out.pushMessage = failed ? 'Could not reach the remote repository.' : ''
    run.detail.pushes = [...(run.detail.pushes ?? []), {
      commitHash,
      branch: wt.branch,
      remote: rem.name,
      url: rem.url,
      result: out.pushResult,
      failureKind: out.pushFailureKind,
      createdAt,
    }]
  }
  changed(run)
  return out
})

export const PushChange = serve((req: PushChangeRequest): PushChangeResult => {
  const active = world.changeReview
  if (!active || active.token !== req.token) throw new Error('This review is out of date. Refresh it.')
  const run = findRun(active.runId)
  const wt = run.detail.worktree!
  const state = run.change
  if (!state || state.commitsTotal === 0) throw new Error('There are no commits beyond the base to push.')
  const rem = state.remotes.find(item => item.name === req.remote)
  if (!rem) throw new Error('The chosen remote is not part of this review. Refresh it.')
  if (!rem.canPush) throw new Error(rem.pushReason || 'The push was rejected by the remote.')
  const failed = Boolean(state.failPush)
  const result = failed ? 'failed' : 'pushed'
  const failureKind = failed ? 'unreachable' : ''
  const message = failed ? 'Could not reach the remote repository.' : ''
  run.detail.pushes = [...(run.detail.pushes ?? []), {
    commitHash: state.parent,
    branch: wt.branch,
    remote: rem.name,
    url: rem.url,
    result,
    failureKind,
    createdAt: new Date().toISOString(),
  }]
  changed(run)
  return {
    commit: state.parent,
    branch: wt.branch,
    remote: rem.name,
    pushed: !failed,
    result,
    failureKind,
    message,
  }
})
