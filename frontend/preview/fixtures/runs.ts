import type {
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

export const PreviewRun = serve((req: RunRequest): RunPreview => {
  const workflow = world.workflows.find(item => item.id === req.workflowId)!
  const project = world.projects.find(item => item.id === req.projectId)!
  const token = nextID('preview')
  world.previews.set(token, req)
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
      return {
        id: step.ID, executable: step.Type === StepType.Agent ? `/usr/local/bin/${step.Agent}` : step.Executable,
        profile: step.Profile, policy: step.Type === StepType.Command ? 'Command' : '', prompt: step.Prompt,
        args: step.Args, pending: null,
        capabilities: step.Type === StepType.Agent ? { agent: step.Agent, level: profile?.permission ?? 'read-only',
          model: choice?.model ?? profile?.model, effort: choice?.effort ?? profile?.effort,
          editWithoutAsking: profile?.editWithoutAsking, changedForRun: Boolean(choice) } : undefined,
      }
    }),
  }
})

export const CancelRun = serve((token: string): void => { world.previews.delete(token) })

export const StartRun = serve((token: string): RunResult => {
  const req = world.previews.get(token)
  if (!req) throw new Error('The preview expired.')
  world.previews.delete(token)
  const run = newRun(newRunID(), world.workflows.find(item => item.id === req.workflowId)!,
    world.projects.find(item => item.id === req.projectId)!, Date.now(), req.inputs as Record<string, string> ?? {})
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

export const DescribeStepTest = serve((_req: DescribeStepTestRequest): StepTestDescription => notSimulated('testing one step'))

export const CopySamples = serve((_req: CopySamplesRequest): CopiedSample[] => notSimulated('copying samples from a run'))


export const AnswerQuestion = serve((_req: AnswerQuestionRequest): void => notSimulated('answering an agent question'))

export const PrepareChange = serve((_runID: string): ChangeReview => notSimulated('reviewing the change of a worktree'))

export const ChangeFile = serve((_token: string, _path: string): FileDiff => notSimulated('the difference of a file'))

export const CommitChange = serve((_req: CommitChangeRequest): CommitChangeResult => notSimulated('committing a change'))

export const PushChange = serve((_req: PushChangeRequest): PushChangeResult => notSimulated('pushing a branch'))
