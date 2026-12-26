// The invented projects, profiles, workflows and runs.
import type { Workflow } from '../src/bindings/github.com/minhntothex/vela/internal/app/models'
import { LimitKind } from '../src/bindings/github.com/minhntothex/vela/internal/executor/models'
import { LineOp } from '../src/bindings/github.com/minhntothex/vela/internal/gitrepo/models'
import { ConditionOutcome, Status, type CommitIdentity, type Profile, type Project, type UsageLimit } from '../src/bindings/github.com/minhntothex/vela/internal/storage/models'
import { OutputSource, StepType, type Definition, type Output, type Step } from '../src/bindings/github.com/minhntothex/vela/internal/workflow/models'
import { newStep } from '../src/features/workflows/definition'
import {
  ask,
  currentStep,
  endAttempt,
  newRun,
  newTestRun,
  openApproval,
  reachLimit,
  startAttempt,
  world,
  type Run,
} from './world'

const project = (name: string, defaultProfileId: string, extra: Partial<Project> = {}): Project => ({
  id: name, name, root: `~/code/${name}`, workingDirectory: '.', defaultProfileId,
  contextFiles: {}, environmentRefs: [], ...extra,
})

const profiles: Profile[] = [
  { id: 'builder', name: 'Builder', agent: 'codex', executable: '', model: '', effort: '', permission: 'workspace-write', environmentRefs: [] },
  { id: 'reviewer', name: 'Reviewer', agent: 'claude', executable: '', model: 'sonnet', effort: 'medium', permission: 'read-files', projectInstructions: true, environmentRefs: [] },
  { id: 'operator', name: 'Operator', agent: 'claude', executable: '/opt/homebrew/bin/claude', model: 'opus', effort: 'max',
    permission: 'run-commands', editWithoutAsking: true, projectInstructions: true, mcpServers: true, environmentRefs: ['CI_USER', 'API_KEY'] },
  { id: 'scout', name: 'Scout', agent: 'claude', executable: '', model: 'haiku', effort: 'low', permission: 'read-only', environmentRefs: [] },
  { id: 'auditor', name: 'Auditor with every Codex switch turned on', agent: 'codex', executable: '', model: 'gpt-6-luna', effort: 'xhigh',
    permission: 'read-only', projectInstructions: true, mcpServers: true, skills: true, environmentRefs: [] },
  { id: 'triage', name: 'Triage', agent: 'claude', executable: '', model: 'haiku', effort: 'medium', permission: 'read-only',
    projectInstructions: true, mcpServers: true, mcpServerNames: ['browser', 'retired-search'], environmentRefs: [] },
  { id: 'agy-reader', name: 'AGY Reader', agent: 'agy', executable: '', model: 'gemini-4-hydrogen', effort: 'low', permission: 'read-only',
    projectInstructions: true, environmentRefs: [] },
  { id: 'agy-writer', name: 'AGY Writer', agent: 'agy', executable: '', model: 'gemini-4-carbon', effort: 'medium', permission: 'workspace-write',
    projectInstructions: true, environmentRefs: [] },
  { id: 'agy-runner', name: 'AGY Runner', agent: 'agy', executable: '', model: 'gemini-4-neon', effort: 'high', permission: 'run-commands',
    environmentRefs: [] },
]

const file = (Source: OutputSource, Filename: string, Values?: string[]): Output =>
  ({ Source, Filename, Path: '', Required: true, Values })

const step = (ID: string, Type: StepType, extra: Partial<Step> = {}): Step =>
  ({ ...newStep(Type), ID, Timeout: (Type === StepType.Approval ? 0 : 600e9) as Step['Timeout'], ...extra })

const plan = step('plan', StepType.Agent, { Profile: 'Reviewer',
  Prompt: 'Inspect the project and propose a testable plan for this task.\nDo not change files. Return the plan in Markdown.\n{{ inputs.task }}',
  Outputs: { plan: file(OutputSource.FinalResponse, 'plan.md') } })
const implement = step('implement', StepType.Agent, { Agent: 'codex', Profile: 'Builder',
  Prompt: 'Implement the following plan with tests. Do not commit or push.\n{{ steps.plan.outputs.plan.content }}' })
const test = step('test', StepType.Command, { Executable: 'go', Args: ['test', '-v', './...'],
  Outputs: { results: file(OutputSource.Stdout, 'tests.txt') } })
const review = step('review', StepType.Agent, { Profile: 'Reviewer',
  Prompt: 'Review the changes against the plan. Identify blocking issues and missing tests. Do not edit files.\nPlan:\n{{ steps.plan.outputs.plan.content }}\nTests:\n{{ steps.test.outputs.results.content }}',
  Outputs: { report: file(OutputSource.FinalResponse, 'review.md') } })
const approve = step('approve', StepType.Approval, { Action: 'Show the local diff summary', Target: 'summary',
  Reason: 'Inspect the test result and review before finishing.',
  Evidence: ['steps.test.outputs.results', 'steps.review.outputs.report'] })
const summary = step('summary', StepType.Command, { Executable: 'git', Args: ['diff', '--stat'] })

const workflow = (id: string, definition: Omit<Definition, 'Version'>): Workflow =>
  ({ id, versionId: `${id}-v1`, definition: { Version: 1, ...definition } })

const workflows = [
  workflow('feature-review', { Name: 'Feature review', Description: 'Plan, build, test and review one change.',
    Inputs: { task: { Type: 'string', Required: true } },
    Steps: [plan, implement, test, review, approve, summary] }),
  workflow('bug-fix', { Name: 'Bug fix', Inputs: { task: { Type: 'string', Required: true } },
    Steps: [
      step('fix', StepType.Agent, { Agent: 'codex', Profile: 'Builder',
        Prompt: 'Fix this bug.\n{{ inputs.task }}\nPrevious verdict: {{ previous.review.outputs.verdict.content }}' }),
      test,
      step('review', StepType.Agent, { Profile: 'Reviewer', Prompt: 'Review the fix. End with PASS or CHANGES on its own line.',
        Outputs: { report: file(OutputSource.FinalResponse, 'review.md'),
          verdict: file(OutputSource.FinalLine, 'verdict.txt', ['CHANGES', 'PASS']) } }),
      summary,
    ],
    Loops: [{ ID: 'fix_rounds', First: 'fix', Last: 'review', Until: { Output: 'verdict', Equals: 'PASS' }, MaxRounds: 2 }] }),
  workflow('release-notes', { Name: 'Release notes', Inputs: { announce: { Type: 'string', Required: false } },
    Steps: [
      step('draft', StepType.Agent, { Profile: 'Reviewer', Prompt: 'Draft release notes from the recent changes.',
        Outputs: { notes: file(OutputSource.FinalResponse, 'notes.md') } }),
      step('announce', StepType.Command, { Executable: 'make', Args: ['announce'],
        When: [{ Ref: 'inputs.announce', Test: 'present', Value: null }] }),
      step('check', StepType.Command, { Executable: 'make', Args: ['lint-docs'] }),
    ] }),
  workflow('dependency-update', { Name: 'Dependency update with a security review, a staged rollout and release notes for every service',
    Description: 'Updates one dependency at a time, checks its license and advisories, rolls it out in stages and writes the notes for each service.',
    Inputs: null, Steps: [plan, implement, test, review] }),
  workflow('docs-check', { Name: 'Documentation check', Inputs: null,
    Steps: [
      step('links', StepType.Command, { Executable: 'make', Args: ['check-links'] }),
      step('spelling', StepType.Command, { Executable: 'make', Args: ['spelling'], Disabled: true }),
      step('report', StepType.Agent, { Profile: 'Scout', Prompt: 'Summarize the broken links.' }),
    ] }),
  workflow('quick-look', { Name: 'Quick look', Inputs: null,
    Steps: [step('look', StepType.Agent, { Profile: 'Scout', Prompt: 'Describe this project in three lines.' })] }),
  workflow('agy-audit', { Name: 'Antigravity check', Description: 'Inspect a project with Antigravity.', Inputs: null,
    Steps: [step('inspect', StepType.Agent, { Agent: 'agy', Profile: 'AGY Reader', Prompt: 'Inspect the repository and summarize its layout.' })] }),
  // One prompt is a file, so a rename says that the file is not changed.
  workflow('project-tour', { Name: 'Project tour', Inputs: null,
    Steps: [
      step('outline', StepType.Agent, { Profile: 'Scout', Prompt: 'List the main parts of this project.',
        Outputs: { outline: file(OutputSource.FinalResponse, 'outline.md') } }),
      step('explain', StepType.Agent, { Profile: 'Scout', PromptFile: 'prompts/explain.md' }),
    ] }),
  // Its preview warns: the gate can be skipped, and a step edits files without asking.
  workflow('publish', { Name: 'Publish notes', Inputs: { ticket: { Type: 'string', Required: false } },
    Steps: [
      step('draft', StepType.Agent, { Profile: 'Operator', Prompt: 'Write the notes for this release.\n{{ inputs.ticket }}' }),
      step('confirm', StepType.Approval, { Action: 'Publish the notes', Target: 'publish', Reason: 'Check the notes before they go out.',
        When: [{ Ref: 'inputs.ticket', Test: 'present', Value: null }] }),
      step('publish', StepType.Command, { Executable: 'make', Args: ['publish'] }),
    ] }),
  workflow('session-fix', { Name: 'Fix with session continuity', Inputs: { task: { Type: 'string', Required: true } },
    Steps: [
      step('plan', StepType.Agent, { Profile: 'Reviewer', Prompt: 'Plan the fix.\n{{ inputs.task }}',
        Outputs: { plan: file(OutputSource.FinalResponse, 'plan.md') } }),
      step('fix', StepType.Agent, { Agent: 'codex', Profile: 'Builder', Continue: 'fix',
        Prompt: 'Apply the fix.\n{{ steps.plan.outputs.plan.content }}' }),
      step('review', StepType.Agent, { Profile: 'Reviewer', Continue: 'plan',
        Prompt: 'Review the fix. End with PASS or CHANGES.',
        Outputs: { verdict: file(OutputSource.FinalLine, 'verdict.txt', ['CHANGES', 'PASS']) } }),
    ],
    Loops: [{ ID: 'fix_rounds', First: 'fix', Last: 'review', Until: { Output: 'verdict', Equals: 'PASS' }, MaxRounds: 2 }] }),
]

const MINUTE = 60_000

interface Seed {
  id: string
  // The ID of a workflow of the library, or one that only this run has.
  workflow: string | Workflow
  project: string
  ago: number
  // How many steps have completed.
  done: number
}

// Completes the first steps of a run, a few seconds each.
function seed({ id, workflow: workflowId, project: projectId, ago, done }: Seed): [Run, number] {
  let at = Date.now() - ago * MINUTE
  const chosen = typeof workflowId === 'string' ? workflows.find(item => item.id === workflowId)! : workflowId
  const inputs: Record<string, string> = chosen.definition.Inputs?.task ? { task: 'Fix cache expiry' } : {}
  const run = newRun(id, chosen, world.projects.find(item => item.id === projectId)!, at, inputs)
  for (const step of run.detail.steps!.slice(0, done)) {
    run.detail.nextStep++
    if (step.limit) continue
    if (step.kind === 'approval') {
      openApproval(run, step, at)
      Object.assign(run.detail.approvals!.at(-1)!, { decision: 'approved', decidedMs: at += 8000 })
      run.detail.pendingApproval = null
      step.status = Status.Completed
      continue
    }
    startAttempt(run, step, at)
    endAttempt(run, step, Status.Completed, at += [24, 72, 9, 18, 4][run.detail.nextStep % 5] * 1000)
  }
  run.detail.status = run.detail.nextStep === run.detail.steps!.length ? Status.Completed : Status.Running
  return [run, at]
}

function attempt(run: Run, at: number, status: Status, reason?: string, lines?: number) {
  startAttempt(run, currentStep(run)!, at, lines)
  if (status !== Status.Running) endAttempt(run, currentStep(run)!, status, at + 30_000, reason)
  run.detail.status = status
}

// The current step stops at a usage limit. A protected one fails; any other pauses the run.
function reachUsageLimit(run: Run, at: number, reason: string, limit: Partial<UsageLimit> = {}, protectedStep = false) {
  const step = currentStep(run)!
  attempt(run, at, Status.Failed, reason)
  if (!protectedStep) {
    step.status = Status.Pending
    run.detail.status = Status.Paused
  }
  run.detail.usageLimit = { stepId: step.stepId, agent: step.agent!, kind: LimitKind.LimitUsage, changedWorkspace: false, ...limit }
}

// A command of 4 KiB, to check that all of it can be read before answering.
export const question = ['set -euo pipefail', 'cd ~/code/atlas',
  ...Array.from({ length: 80 }, (_, i) => `go test ./internal/cache -run 'TestExpiry/case_${String(i + 1).padStart(2, '0')}' -count=1`),
].join('\n').slice(0, 4096)

const commitIdentities: CommitIdentity[] = [
  { id: 'personal', name: 'Alex Rivera', email: 'alex@example.com' },
  { id: 'work', name: 'Alex Rivera (Work)', email: 'alex.work@example.com' },
]

export function seedWorld(longLogLines: number) {
  world.commitIdentities = structuredClone(commitIdentities)
  world.gitIdentities = new Map([
    ['atlas', { name: 'Alex Rivera', email: 'alex@example.com', found: true }],
    ['beacon', { name: '', email: '', found: false }],
    ['atlas-infrastructure-and-deployment-tooling', { name: 'Alex Rivera (Work)', email: 'alex.work@example.com', found: true }],
  ])
  world.projects = [
    project('atlas', 'reviewer', { contextFiles: { rules: 'docs/rules.md' }, commitIdentityId: 'work', worktreeByDefault: true }),
    project('beacon', ''),
    project('atlas-infrastructure-and-deployment-tooling', 'operator',
      { root: '~/code/platform/shared/services/atlas-infrastructure-and-deployment-tooling', workingDirectory: 'deploy/environments' }),
  ]
  world.profiles = structuredClone(profiles)
  world.workflows = structuredClone(workflows)
  world.trusted = new Set(['atlas:feature-review-v1'])

  // Older history, so that the list has a second page.
  for (let i = 30; i > 0; i--) {
    const workflowId = ['feature-review', 'release-notes'][i % 2]
    const [run] = seed({ id: ((i * 0x1f3a5b7c9d) % 0xffffffffff).toString(16).padStart(10, '0'), workflow: workflowId,
      project: ['atlas', 'beacon'][i % 3 % 2], ago: 1500 + i * 700, done: 99 })
    run.detail.status = Status.Completed
  }

  let [run, at] = seed({ id: '3310fa92c7', workflow: 'feature-review', project: 'atlas', ago: 1400, done: 1 })
  attempt(run, at, Status.Cancelled, 'Cancelled by you.')
  ;[run, at] = seed({ id: 'e5607d18aa', workflow: 'feature-review', project: 'beacon', ago: 300, done: 2 })
  attempt(run, at, Status.Failed, 'exit status 1')
  attempt(run, at + MINUTE, Status.Failed, 'exit status 1: TestCacheExpiry expected a refreshed entry')
  ;[run] = seed({ id: '04ab9f3c65', workflow: 'feature-review', project: 'atlas', ago: 120, done: 99 })
  run.detail.worktree = {
    folder: '/Users/demo/Library/Application Support/Vela/worktrees/04ab9f3c65',
    branch: 'vela/feature-review-04ab9f3c',
    base: '9f8e7d6c5b4a3210fedcba9876543210abcdef12',
    missing: true,
  }
  ;[run] = seed({ id: 'a7c4e91f20', workflow: 'feature-review', project: 'atlas', ago: 12, done: 99 })
  run.detail.worktree = {
    folder: '/Users/demo/Library/Application Support/Vela/worktrees/a7c4e91f20',
    branch: 'vela/feature-review-a7c4e91f',
    base: 'a3b4c5d6e7f8091a2b3c4d5e6f7a8b9c0d1e2f3a',
  }
  run.change = {
    unchanged: false,
    parent: 'b1c2d3e4f5a678901234567890abcdef12345678',
    tree: '9a8b7c6d5e4f3a2b1c0d9e8f7a6b5c4d3e2f1a0b',
    files: [
      { path: 'internal/cache/expiry.go', kind: 'modified', oldMode: '100644', newMode: '100644', added: 5, removed: 2 },
      { path: 'internal/cache/expiry_test.go', kind: 'added', oldMode: '000000', newMode: '100644', added: 4, removed: 0 },
      { path: 'internal/cache/legacy.go', kind: 'deleted', oldMode: '100644', newMode: '000000', added: 0, removed: 3 },
      { path: 'docs/cache-expiry.md', oldPath: 'docs/cache.md', kind: 'renamed', oldMode: '100644', newMode: '100644', added: 1, removed: 1 },
      { path: 'assets/diagram.png', kind: 'modified', oldMode: '100644', newMode: '100644', binary: true, oldSize: 4096, newSize: 5120 },
      { path: 'scripts/check.sh', kind: 'modified', oldMode: '100644', newMode: '100755', added: 0, removed: 0 },
      { path: 'internal/cache/generated.go', kind: 'modified', oldMode: '100644', newMode: '100644', added: 2, removed: 1 },
      { path: 'services/platform/shared/infrastructure/configuration/environments/production/cache-expiry-policy.yaml', kind: 'modified', oldMode: '100644', newMode: '100644', added: 1, removed: 1 },
    ],
    diffs: {
      'internal/cache/expiry.go': {
        binary: false,
        hidden: 0,
        hunks: [
          {
            oldStart: 12,
            newStart: 12,
            blocks: [
              { op: LineOp.LineSame, lines: ['func (c *Cache) Expired(key string, now time.Time) bool {\n'] },
              { op: LineOp.LineRemoved, lines: ['\treturn now.After(c.items[key].until)\n'] },
              { op: LineOp.LineAdded, lines: ['\titem, ok := c.items[key]\n', '\treturn !ok || !now.Before(item.until)\n'] },
              { op: LineOp.LineSame, lines: ['}\n'] },
            ],
          },
          {
            oldStart: 40,
            newStart: 41,
            blocks: [
              { op: LineOp.LineSame, lines: ['func (c *Cache) Refresh(key string, ttl time.Duration) {\n'] },
              { op: LineOp.LineRemoved, lines: ['\tc.items[key].until = time.Now().Add(ttl)\n'] },
              { op: LineOp.LineAdded, lines: ['\titem := c.items[key]\n', '\titem.until = c.clock().Add(ttl)\n', '\tc.items[key] = item\n'] },
              { op: LineOp.LineSame, lines: ['}\n'] },
            ],
          },
        ],
      },
      'internal/cache/expiry_test.go': {
        binary: false,
        hidden: 0,
        hunks: [{
          oldStart: 0,
          newStart: 1,
          blocks: [{ op: LineOp.LineAdded, lines: ['package cache\n', '\n', 'func TestExpiryBoundary(t *testing.T) {}\n', '// covers equal timestamp\n'] }],
        }],
      },
      'internal/cache/legacy.go': {
        binary: false,
        hidden: 0,
        hunks: [{
          oldStart: 1,
          newStart: 0,
          blocks: [{ op: LineOp.LineRemoved, lines: ['package cache\n', '\n', '// legacy expiry helper\n'] }],
        }],
      },
      'docs/cache-expiry.md': {
        binary: false,
        hidden: 0,
        hunks: [{
          oldStart: 1,
          newStart: 1,
          blocks: [
            { op: LineOp.LineRemoved, lines: ['# Cache\n'] },
            { op: LineOp.LineAdded, lines: ['# Cache expiry\n'] },
          ],
        }],
      },
      'scripts/check.sh': { binary: false, hidden: 0, hunks: [] },
      'internal/cache/generated.go': {
        binary: false,
        hidden: 42,
        hunks: [{
          oldStart: 1,
          newStart: 1,
          blocks: [
            { op: LineOp.LineRemoved, lines: ['// version 1\n'] },
            { op: LineOp.LineAdded, lines: ['// version 2\n', '// regenerated\n'] },
          ],
        }],
      },
      'services/platform/shared/infrastructure/configuration/environments/production/cache-expiry-policy.yaml': {
        binary: false,
        hidden: 0,
        hunks: [{
          oldStart: 4,
          newStart: 4,
          blocks: [
            { op: LineOp.LineRemoved, lines: ['ttlSeconds: 300\n'] },
            { op: LineOp.LineAdded, lines: ['ttlSeconds: 600\n'] },
          ],
        }],
      },
    },
    commits: [
      { hash: 'b1c2d3e4f5a678901234567890abcdef12345678', subject: 'Add cache expiry helper', name: 'Alex Rivera', email: 'alex@example.com' },
    ],
    commitsTotal: 1,
    hooks: ['pre-commit'],
    remotes: [
      {
        name: 'origin',
        url: 'git@example.com:team/atlas.git',
        canPush: true,
        unpushedBeforeBase: 2,
        unpushedCommits: [
          { hash: '7766554433221100fedcba9876543210abcdef01', subject: 'Prepare cache package', name: 'Alex Rivera', email: 'alex@example.com' },
          { hash: '66554433221100ffedcba9876543210abcdef02', subject: 'Update test fixtures', name: 'Alex Rivera', email: 'alex@example.com' },
        ],
      },
      {
        name: 'mirror',
        url: 'https://mirror.example.com/team/atlas.git',
        canPush: false,
        pushReason: 'This remote has more than one push URL.',
      },
    ],
  }

  ;[run] = seed({ id: 'c1e2a3b4d5', workflow: 'feature-review', project: 'atlas', ago: 20, done: 99 })
  run.detail.worktree = {
    folder: '/Users/demo/Library/Application Support/Vela/worktrees/c1e2a3b4d5',
    branch: 'vela/feature-review-c1e2a3b4',
    base: 'a3b4c5d6e7f8091a2b3c4d5e6f7a8b9c0d1e2f3a',
  }
  run.change = {
    unchanged: true,
    parent: 'a3b4c5d6e7f8091a2b3c4d5e6f7a8b9c0d1e2f3a',
    tree: 'a3b4c5d6e7f8091a2b3c4d5e6f7a8b9c0d1e2f3a',
    files: [],
    diffs: {},
    commits: [],
    commitsTotal: 0,
    remotes: [{ name: 'origin', url: 'git@example.com:team/atlas.git', canPush: true }],
  }

  ;[run, at] = seed({ id: 'f2a9c8d7e6', workflow: 'feature-review', project: 'atlas', ago: 15, done: 99 })
  run.detail.worktree = {
    folder: '/Users/demo/Library/Application Support/Vela/worktrees/f2a9c8d7e6',
    branch: 'vela/feature-review-f2a9c8d7',
    base: 'a3b4c5d6e7f8091a2b3c4d5e6f7a8b9c0d1e2f3a',
  }
  run.detail.commits = [{
    commitHash: 'd4e5f60718293a4b5c6d7e8f90123456789abcde',
    parentHash: 'a3b4c5d6e7f8091a2b3c4d5e6f7a8b9c0d1e2f3a',
    treeHash: '1234567890abcdef1234567890abcdef12345678',
    branch: 'vela/feature-review-f2a9c8d7',
    name: 'Alex Rivera (Work)',
    email: 'alex.work@example.com',
    message: 'Fix cache expiry boundary',
    createdAt: new Date(at + 5000).toISOString(),
  }]
  run.detail.pushes = [{
    commitHash: 'd4e5f60718293a4b5c6d7e8f90123456789abcde',
    branch: 'vela/feature-review-f2a9c8d7',
    remote: 'origin',
    url: 'git@example.com:team/atlas.git',
    result: 'failed',
    failureKind: 'unreachable',
    createdAt: new Date(at + 9000).toISOString(),
  }]
  run.change = {
    unchanged: true,
    parent: 'd4e5f60718293a4b5c6d7e8f90123456789abcde',
    tree: '1234567890abcdef1234567890abcdef12345678',
    files: [],
    diffs: {},
    commits: [{
      hash: 'd4e5f60718293a4b5c6d7e8f90123456789abcde',
      subject: 'Fix cache expiry boundary',
      name: 'Alex Rivera (Work)',
      email: 'alex.work@example.com',
    }],
    commitsTotal: 1,
    remotes: [{ name: 'origin', url: 'git@example.com:team/atlas.git', canPush: true }],
    failPush: true,
  }

  // Its announce step had no input to announce, so the condition skipped it.
  ;[run, at] = seed({ id: 'c93e51a7d0', workflow: 'release-notes', project: 'atlas', ago: 26, done: 1 })
  Object.assign(run.detail.steps![1], { status: Status.Skipped, conditionDecision: {
    outcome: ConditionOutcome.ConditionOwnFalse, results: [{ ref: 'inputs.announce', test: 'present', match: false }] } })
  run.detail.nextStep = 2
  attempt(run, at, Status.Completed)
  run.detail.nextStep = 3

  // Both rounds of the loop asked for changes.
  ;[run] = seed({ id: '5b8e0a7c31', workflow: 'bug-fix', project: 'atlas', ago: 14, done: 6 })
  reachLimit(run)

  ;[run] = seed({ id: 'a1f4c09e2b', workflow: 'feature-review', project: 'atlas', ago: 4, done: 4 })
  openApproval(run, currentStep(run)!, Date.now() - 2 * MINUTE)

  ;[run] = seed({ id: '9c21be77d4', workflow: 'feature-review', project: 'atlas', ago: 3, done: 3 })
  attempt(run, Date.now() - MINUTE, Status.Running)
  ask(run, currentStep(run)!, question)

  ;[run] = seed({ id: '2d8e4a90b6', workflow: 'feature-review', project: 'beacon', ago: 45, done: 2 })
  run.detail.status = Status.Paused
  ;[run, at] = seed({ id: '6fa013bc58', workflow: 'feature-review', project: 'atlas', ago: 500, done: 1 })
  attempt(run, at, Status.Interrupted, 'Vela closed while the step was running.')

  // The longest names and failure a history row has to hold.
  ;[run, at] = seed({ id: 'f14b6d20c8', workflow: 'dependency-update',
    project: 'atlas-infrastructure-and-deployment-tooling', ago: 200, done: 2 })
  attempt(run, at, Status.Failed,
    'exit status 2: the staged rollout check for the billing, search and notification services did not report healthy within 10 minutes')

  // Every state a step can be in, in enough steps to show the progress bar when they are many.
  const states = [Status.Completed, Status.Skipped, Status.Cancelled, Status.Interrupted,
    Status.Failed, Status.Running, Status.AwaitingApproval, Status.Pending]
  const every = workflow('every-state', { Name: 'Every step state', Inputs: null,
    Steps: states.flatMap(state => Array.from({ length: 8 }, (_, i) =>
      step(`${state}-${i + 1}`, StepType.Command, { Executable: 'make' }))) })
  const mixed = newRun('4c1d9e70ab', every, world.projects[0], Date.now() - 600 * MINUTE)
  mixed.detail.steps!.forEach((item, i) => { item.status = states[Math.floor(i / 8)] })
  Object.assign(mixed.detail, { status: Status.Failed, nextStep: 32 })

  // Two requests wait in the second round of a loop.
  ;[run] = seed({ id: '8c5a2f9e17', workflow: 'bug-fix', project: 'beacon', ago: 8, done: 5 })
  attempt(run, Date.now() - MINUTE, Status.Running)
  ask(run, currentStep(run)!, 'go mod download')
  ask(run, currentStep(run)!, 'go build ./...')

  ;[run, at] = seed({ id: 'b7e21f04a5', workflow: 'feature-review', project: 'atlas', ago: 35, done: 1 })
  reachUsageLimit(run, at, 'Agent: You have hit your weekly limit for this plan. It resets later today. Until then new turns are refused. '
    + 'See https://example.com/account/usage/weekly-limits-and-how-they-are-counted-for-every-model',
  { resetsMs: Date.now() + 3 * 60 * MINUTE, changedWorkspace: true })
  world.autoResume.set(run.detail.runId, {
    enabled: true, used: 1, max: 3, plannedMs: 0, waiting: false,
    reason: 'Automatic resume cannot be planned because the limited attempt changed workspace files.',
  })
  ;[run, at] = seed({ id: '4f8d2c19e0', workflow: 'quick-look', project: 'atlas', ago: 18, done: 0 })
  reachUsageLimit(run, at, 'Agent: Weekly limit reached', { resetsMs: Date.now() + 45 * MINUTE })
  world.autoResume.set(run.detail.runId, {
    enabled: true, used: 0, max: 3, plannedMs: Date.now() + 46 * MINUTE, waiting: false,
  })
  ;[run, at] = seed({ id: 'd04c6a9e13', workflow: 'feature-review', project: 'beacon', ago: 55, done: 1 })
  reachUsageLimit(run, at, 'Usage limit reached', { kind: LimitKind.LimitCredits })
  // Its agent step is behind an approval, which the library's workflows do not have.
  const guarded = workflow('guarded-release', { Name: 'Guarded release', Inputs: null, Steps: [
    step('draft', StepType.Agent, { Profile: 'Reviewer', Prompt: 'Draft the release notes.' }),
    step('confirm', StepType.Approval, { Action: 'Publish the notes', Target: 'publish', Reason: 'Check them first.' }),
    step('publish', StepType.Agent, { Agent: 'codex', Profile: 'Builder', Prompt: 'Publish the notes.' }),
  ] })
  ;[run, at] = seed({ id: 'e9a3507bc2', workflow: guarded, project: 'atlas', ago: 65, done: 2 })
  reachUsageLimit(run, at, 'Agent: Weekly limit reached', { resetsMs: Date.now() + 26 * 60 * MINUTE }, true)

  // Two seeded single-step test runs: one completed, one failed.
  const fr = workflows.find(item => item.id === 'feature-review')!
  const testOkAt = Date.now() - 9 * MINUTE
  const testOk = newTestRun('t1e5c0ffee', fr, world.projects[0], 'review', testOkAt, {}, {
    'steps.plan.outputs.plan.content': '# Plan\n\nRefresh expired cache entries on read.',
    'steps.test.outputs.results.content': 'PASS\nok  \tatlas/cache\t0.214s',
  })
  startAttempt(testOk, currentStep(testOk)!, testOkAt)
  endAttempt(testOk, currentStep(testOk)!, Status.Completed, testOkAt + 14_000)
  testOk.detail.nextStep = 1
  testOk.detail.status = Status.Completed

  const testFailAt = Date.now() - 22 * MINUTE
  const testFail = newTestRun('t2fa11ed00', fr, world.projects[1], 'test', testFailAt)
  startAttempt(testFail, currentStep(testFail)!, testFailAt)
  endAttempt(testFail, currentStep(testFail)!, Status.Failed, testFailAt + 8_000, 'exit status 1: TestStepTimeout exceeded 30s')
  testFail.detail.status = Status.Failed

  // Agent questions: one run waiting with single-choice + multi-choice (and attempt history of answered + expired),
  // and one run waiting with a text-only question.
  const qNow = Date.now()
  ;[run] = seed({ id: 'q1a2b3c4d5', workflow: 'feature-review', project: 'atlas', ago: 5, done: 0 })
  attempt(run, qNow - 4 * MINUTE, Status.Failed, 'No one answered')
  currentStep(run)!.attempts![0].questions = [
    {
      id: 'q-hist-ans', stepId: 'plan', attemptId: currentStep(run)!.attempts![0].id, provider: 'claude', requestId: 'req-h1',
      questions: [{ question: 'Should the cache evict entries on startup?', header: 'Startup' }],
      answers: ['Keep existing entries'], state: 'answered', createdMs: qNow - 4 * MINUTE, expiresMs: qNow + 26 * MINUTE, decidedMs: qNow - 3 * MINUTE,
    },
    {
      id: 'q-hist-exp', stepId: 'plan', attemptId: currentStep(run)!.attempts![0].id, provider: 'claude', requestId: 'req-h2',
      questions: [{ question: 'Which metric prefix should be used?', header: 'Metrics' }],
      state: 'expired', createdMs: qNow - 3 * MINUTE, expiresMs: qNow - 2 * MINUTE, decidedMs: qNow - 2 * MINUTE,
    },
  ]
  attempt(run, qNow - MINUTE, Status.Running)
  run.detail.pendingQuestions = [{
    id: 'q-live-choices', stepId: 'plan', attemptId: currentStep(run)!.attempts!.at(-1)!.id, provider: 'claude', requestId: 'req-q1',
    questions: [
      {
        header: 'Target environment',
        question: 'Which environment should the migration target first?',
        options: [
          { label: 'Staging', description: 'Run against staging before production' },
          { label: 'Local', description: 'Keep changes in the local SQLite database only' },
        ],
      },
      {
        header: 'Checks to include',
        question: 'Which extra checks should be added to the test plan?',
        multiSelect: true,
        options: [
          { label: 'Race detector', description: 'Run go test with -race' },
          { label: 'Benchmarks', description: 'Compare allocation counts' },
        ],
      },
    ],
    state: 'pending', createdMs: qNow - MINUTE, expiresMs: qNow + 29 * MINUTE,
  }]

  ;[run] = seed({ id: 'q2e3f4a5b6', workflow: 'feature-review', project: 'beacon', ago: 6, done: 0 })
  attempt(run, qNow - MINUTE, Status.Running)
  run.detail.pendingQuestions = [{
    id: 'q-live-text', stepId: 'plan', attemptId: currentStep(run)!.attempts!.at(-1)!.id, provider: 'codex', requestId: 'req-q2',
    questions: [
      { header: 'Scope', question: 'Which API endpoints must stay backwards-compatible for this release?' },
    ],
    state: 'pending', createdMs: qNow - MINUTE, expiresMs: qNow + 29 * MINUTE,
  }]

  // Log lines are 40 ms apart, so the attempt starts that long ago.
  const logSpan = longLogLines * 40
  ;[run] = seed({ id: '7bd20c4e11', workflow: 'feature-review', project: 'beacon', ago: logSpan / MINUTE + 3, done: 1 })
  attempt(run, Date.now() - logSpan, Status.Running, undefined, longLogLines)

  // Session continuity: kept session, continued session, and a failed continuation with missing session.
  ;[run, at] = seed({ id: 's35510n9a1', workflow: 'session-fix', project: 'atlas', ago: 22, done: 3 })
  const planAtt = run.detail.steps![0].attempts![0]
  planAtt.sessionId = 'sess-plan-0001a2b3c4d5e6f7'
  const fixR1Att = run.detail.steps![1].attempts![0]
  fixR1Att.sessionId = 'sess-fix-r1-998877665544'
  const revR1Att = run.detail.steps![2].attempts![0]
  revR1Att.sessionId = 'sess-rev-r1-112233445566'
  revR1Att.continuedFrom = { runId: 's35510n9a1', stepId: 'plan', attemptId: planAtt.id }
  attempt(run, at + 5000, Status.Failed, 'The session to continue is no longer available')
  run.detail.steps![3].attempts![0].continuedFrom = { runId: 's35510n9a1', stepId: 'fix', attemptId: fixR1Att.id }
}
