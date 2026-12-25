// A comparison with one of everything the page can show. The two runs and their overview come from
// the world. Inputs, steps and contents are the same for every pair.
import {
  ComparisonMatch, ComparisonProfile, ComparisonReason, ComparisonResult, LineOp,
  type ComparedItem, type ComparisonRun, type ComparisonStep, type ComparisonStepSide, type CompareStepRequest,
  type RunComparison, type StepComparison,
} from '../../src/bindings/github.com/minhntothex/vela/internal/app/models'
import { Status } from '../../src/bindings/github.com/minhntothex/vela/internal/storage/models'
import { findRun, serve } from '../world'

const long = 'check-that-every-exported-report-still-opens-in-the-older-viewer'

const split = (text: string) => text.match(/[^\n]*\n|[^\n]+$/g) ?? []
const block = (op: LineOp, text: string) => ({ op, lines: split(text) })
const rules = (from: number, to: number) => Array.from({ length: to - from }, (_, i) => `Rule ${from + i + 1}: keep the change small and say what was not checked.\n`).join('')

const item = (result: ComparisonResult, overrides: Partial<ComparedItem> = {}): ComparedItem =>
  ({ match: ComparisonMatch.MatchBoth, comparison: { result }, ...overrides })
const same = (text: string, overrides: Partial<ComparedItem> = {}) =>
  item(ComparisonResult.ComparisonSame, { lines: [block(LineOp.LineSame, text)], ...overrides })
const different = (before: string, after: string, overrides: Partial<ComparedItem> = {}) =>
  item(ComparisonResult.ComparisonDifferent, { lines: [block(LineOp.LineRemoved, before), block(LineOp.LineAdded, after)], ...overrides })
const unknown = (earlierReason?: ComparisonReason, laterReason?: ComparisonReason, overrides: Partial<ComparedItem> = {}) =>
  item(ComparisonResult.ComparisonUnknown, { comparison: { result: ComparisonResult.ComparisonUnknown, earlierReason, laterReason }, ...overrides })

const side = (stepId: string, overrides: Partial<ComparisonStepSide> = {}): ComparisonStepSide => ({
  stepId, status: Status.Completed, reused: false,
  attempts: [{ id: stepId + '-1', number: 1, status: Status.Completed, durationMs: 42_000 }],
  ...overrides,
})
const agent = (model = '', effort = '', profileName = '') => ({
  agent: 'claude', model, effort, profileName,
  profile: profileName ? ComparisonProfile.ProfileNamed : ComparisonProfile.ProfileCLIDefault,
})
const settings = (result = ComparisonResult.ComparisonSame) => ({ result })
const row = (id: string, kind: string, earlier: Partial<ComparisonStepSide> | null = {}, later: Partial<ComparisonStepSide> | null = {}, overrides: Partial<ComparisonStep> = {}): ComparisonStep => ({
  sourceId: id, kind,
  match: !later ? ComparisonMatch.MatchOnlyEarlier : !earlier ? ComparisonMatch.MatchOnlyLater : ComparisonMatch.MatchBoth,
  earlier: earlier && side(id, earlier), later: later && side(id, later),
  ...overrides,
})
const agentRow = (id: string, earlier: Partial<ComparisonStepSide> = {}, later: Partial<ComparisonStepSide> = {}, overrides: Partial<ComparisonStep> = {}) =>
  row(id, 'agent', { agent: agent(), ...earlier }, { agent: agent(), ...later },
    { profile: settings(), model: settings(), effort: settings(), ...overrides })

function steps(earlierRunId: string): ComparisonStep[] {
  const skipped = { status: Status.Skipped, attempts: [], skipReason: 'loop_passed' }
  return [
    agentRow('write', { agent: agent('opus', 'high', 'Careful writer') }, {
      agent: agent('', '', 'Quick writer'),
      attempts: [
        { id: 'write-1', number: 1, status: Status.Failed, durationMs: 9_000 },
        { id: 'write-2', number: 2, status: Status.Completed, durationMs: 75_000 },
      ],
    }, { profile: settings(ComparisonResult.ComparisonDifferent), model: settings(ComparisonResult.ComparisonDifferent), effort: settings(ComparisonResult.ComparisonDifferent) }),
    row('build', 'command'),
    row(long, 'command', {}, null),
    row('summarize', 'agent', null, { agent: agent('haiku', 'medium') }),
    agentRow('fix', {}, {}, { loop: 'fix_rounds', round: 1 }),
    row('fix-r2', 'agent', { ...skipped, agent: agent() }, { agent: agent() }, { sourceId: 'fix', loop: 'fix_rounds', round: 2, profile: settings(), model: settings(), effort: settings() }),
    // The earlier run passed in round 1. The later one used up its rounds.
    row('fix_rounds-limit', 'loop_limit', skipped, { attempts: [] }, { sourceId: undefined, loop: 'fix_rounds', limit: true }),
    agentRow('review', {}, { reused: true, reusedFromRunId: earlierRunId, attempts: [] }),
    agentRow('publish', { agent: { agent: 'codex', profile: ComparisonProfile.ProfileNotRecorded } }, { status: Status.Failed, agent: { agent: 'codex', profile: ComparisonProfile.ProfileRemoved } },
      { profile: settings(ComparisonResult.ComparisonUnknown), model: settings(ComparisonResult.ComparisonUnknown), effort: settings(ComparisonResult.ComparisonUnknown) }),
    row('sign-off', 'approval', { attempts: [] }, { attempts: [], status: Status.Skipped, skipReason: 'condition' }),
  ]
}

const contents: Record<string, (req: CompareStepRequest) => Partial<StepComparison>> = {
  write: req => ({
    prompt: item(ComparisonResult.ComparisonDifferent, { lines: [
      block(LineOp.LineSame, 'Write the release notes.\n' + rules(0, 40)),
      block(LineOp.LineRemoved, 'Audience: maintainers.\n'),
      block(LineOp.LineAdded, `Audience: people who install the app (${req.laterAttemptId || 'last attempt'}).\n`),
      block(LineOp.LineSame, rules(40, 60)),
    ] }),
    outputs: [
      same('No breaking changes.\n', { name: 'summary' }),
      item(ComparisonResult.ComparisonHidden, { name: 'log', lines: [block(LineOp.LineSame, 'token=[redacted]\n')] }),
    ],
  }),
  build: () => ({
    executable: same('make'),
    args: [
      different('release\r\n', 'release\n'),
      { ...different('', 'VERBOSE=1'), match: ComparisonMatch.MatchOnlyLater, lines: [block(LineOp.LineAdded, 'VERBOSE=1')] },
    ],
    outputs: [
      item(ComparisonResult.ComparisonDifferent, { name: 'bundle', earlierBinary: true, laterBinary: true }),
      different(rules(0, 30), rules(30, 60), { name: 'report', coarse: true, laterTruncated: true }),
    ],
  }),
  [long]: () => ({
    executable: { match: ComparisonMatch.MatchOnlyEarlier, comparison: { result: ComparisonResult.ComparisonDifferent }, lines: [block(LineOp.LineRemoved, './scripts/open-reports')] },
  }),
  review: () => ({
    prompt: same('Review the notes.\n'),
    outputs: [unknown(undefined, ComparisonReason.ReasonNoOutput, { name: 'verdict', earlierText: 'VERDICT: PASS\n' })],
  }),
  summarize: () => ({
    prompt: item(ComparisonResult.ComparisonDifferent, { match: ComparisonMatch.MatchOnlyLater, lines: [block(LineOp.LineAdded, 'Summarize the notes.\n')] }),
  }),
  'fix-r2': () => ({
    prompt: unknown(ComparisonReason.ReasonSkipped, undefined, { laterText: 'Fix what the review found.\n' }),
  }),
  publish: () => ({
    prompt: unknown(ComparisonReason.ReasonCannotRebuild, ComparisonReason.ReasonFileUnavailable),
    outputs: [
      unknown(ComparisonReason.ReasonNeverStarted, undefined, { name: 'announcement', laterText: 'Vela 3 is out.' }),
      unknown(ComparisonReason.ReasonSkipped, ComparisonReason.ReasonNotRecorded, { name: 'link' }),
    ],
  }),
}

function overview(runId: string): ComparisonRun {
  const { detail } = findRun(runId)
  return {
    runId, parentRunId: detail.parentRunId, workflowName: detail.workflowName, workflowVersionId: detail.workflowVersionId,
    status: detail.status, startedAt: detail.startedAt, elapsedMs: Date.parse(detail.updatedAt) - Date.parse(detail.startedAt),
  }
}

function compare(first: string, second: string): RunComparison {
  const [earlier, later] = [overview(first), overview(second)].sort((a, b) => a.startedAt.localeCompare(b.startedAt))
  return {
    earlier, later, sameVersion: earlier.workflowVersionId === later.workflowVersionId, reordered: true,
    inputs: [
      different('Release 2.4', 'Release 3.0', { name: 'version' }),
      same('public', { name: 'channel' }),
      { ...different('', 'short'), name: 'tone', match: ComparisonMatch.MatchOnlyLater, lines: [block(LineOp.LineAdded, 'short')] },
    ],
    steps: steps(earlier.runId),
  }
}

export const CompareRuns = serve(compare)

export const CompareStep = serve((req: CompareStepRequest): StepComparison => {
  const comparison = compare(req.earlierRunId, req.laterRunId)
  const step = comparison.steps!.find(item => (item.earlier?.stepId ?? '') === req.earlierStepId && (item.later?.stepId ?? '') === req.laterStepId)!
  const content = contents[(step.later ?? step.earlier)!.stepId]?.(req) ?? (step.kind === 'agent' ? { prompt: same('Fix what the review found.\n') } : {})
  return { earlierRunId: req.earlierRunId, laterRunId: req.laterRunId, step, args: [], outputs: [], ...content }
})
