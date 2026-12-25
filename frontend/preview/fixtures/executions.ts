import type {
  ArtifactPreview,
  ArtifactPreviewRequest,
  FileSaveResult,
  LogExport,
  LogExportRequest,
  LogReadRequest,
  ReplayPage,
  ResolvedStepInputs,
} from '../../src/bindings/github.com/minhntothex/vela/internal/app/models'
import type { LogEntry, LogPage } from '../../src/bindings/github.com/minhntothex/vela/internal/artifacts/models'
import {
  Status,
  type HistoryFilter,
  type HistoryPage,
  type RunDetail,
  type RunSummary,
} from '../../src/bindings/github.com/minhntothex/vela/internal/storage/models'
import { stepName } from '../../src/features/monitor/loopSteps'
import { findRun, LINE, logLine, notSimulated, outputs, serve, stepDefinition, world, type Run } from '../world'

export { CompareRuns, CompareStep } from './compare'

function summary({ detail }: Run): RunSummary {
  const steps = detail.steps!.filter(step => !step.limit)
  const current = detail.status === Status.Completed ? undefined : detail.steps![detail.nextStep]
  return {
    runId: detail.runId, projectId: detail.projectId, projectName: detail.projectName,
    workflowId: detail.workflowId, workflowVersionId: detail.workflowVersionId, workflowName: detail.workflowName,
    status: detail.status, currentStepId: current?.stepId,
    currentStepName: current?.loop ? stepName(current) : undefined,
    completedSteps: steps.filter(step => step.status === Status.Completed || step.status === Status.Skipped).length,
    totalSteps: steps.length, lastSequence: detail.lastSequence, startedAt: detail.startedAt,
    updatedAt: detail.updatedAt,
    failureReason: detail.status === Status.Failed || detail.usageLimit ? current?.attempts?.at(-1)?.reason : undefined,
    usageLimit: Boolean(detail.usageLimit) || undefined,
    pendingApprovalId: detail.pendingApproval?.id,
    pendingPermissionCount: detail.pendingPermissions?.length,
    pendingQuestionCount: detail.pendingQuestions?.length || undefined,
    testStep: detail.testStep || undefined,
  }
}

export const ListRuns = serve((filter: HistoryFilter): HistoryPage => {
  const query = filter.query.toLowerCase()
  const found = world.runs.map(summary)
    .filter(run => (!filter.projectId || run.projectId === filter.projectId)
      && (!filter.workflowId || run.workflowId === filter.workflowId)
      && (!filter.statuses?.length || filter.statuses.includes(run.status))
      && (!filter.after || run.startedAt >= filter.after)
      && (!filter.before || run.startedAt <= filter.before)
      && (!filter.pendingDecisionOnly || Boolean(run.pendingApprovalId || run.pendingPermissionCount || run.pendingQuestionCount))
      && (!filter.tests || (filter.tests === 'exclude' ? !run.testStep : filter.tests === 'only' ? Boolean(run.testStep) : true))
      && [run.runId, run.projectName, run.workflowName, run.testStep ? `Test of step ${run.testStep}` : '', run.failureReason].join(' ').toLowerCase().includes(query))
    .sort((a, b) => b.startedAt.localeCompare(a.startedAt))
  const from = Number(filter.cursor || 0)
  const end = from + filter.limit
  const hasMore = end < found.length
  return { items: found.slice(from, end), nextCursor: hasMore ? String(end) : '', hasMore }
})

export const GetRunSnapshot = serve((runID: string): RunDetail => findRun(runID).detail)

export const ReplayRunEvents = serve((runID: string, afterSequence: number, limit: number): ReplayPage => {
  const run = findRun(runID)
  const events = run.events.filter(event => event.sequence > afterSequence)
  return { runId: runID, events: events.slice(0, limit), lastSequence: run.detail.lastSequence,
    hasMore: events.length > limit }
})

// Lines are made when they are read, so a long log costs nothing to hold.
export const ReadAttemptLogs = serve((req: LogReadRequest): LogPage => {
  const count = world.logs.get(req.attemptId)?.count ?? 0
  const query = req.query.trim().toLowerCase()
  const entries: LogEntry[] = []
  const keep = (index: number) => {
    const entry = logLine(req.attemptId, index)
    if ((!req.stream || entry.stream === req.stream) && entry.text.toLowerCase().includes(query)) entries.push(entry)
  }
  let next: number
  if (req.backward) {
    let index = req.cursor < 0 ? count : Math.min(count, Math.floor(req.cursor / LINE))
    while (index > 0 && entries.length < req.limit) keep(--index)
    entries.reverse()
    next = index
  } else {
    next = Math.max(0, Math.ceil(req.cursor / LINE))
    while (next < count && entries.length < req.limit) keep(next++)
  }
  return {
    entries, startOffset: (entries[0]?.offset ?? next * LINE),
    endOffset: (req.backward && req.cursor < 0 ? count : entries.length ? entries.at(-1)!.endOffset / LINE : next) * LINE,
    nextCursor: next * LINE, totalBytes: count * LINE,
    hasOlder: req.backward && next > 0, hasMore: !req.backward && next < count,
  }
})

export const GetResolvedStepInputs = serve((runID: string, stepID: string): ResolvedStepInputs => {
  const run = findRun(runID)
  const step = run.detail.steps!.find(item => item.stepId === stepID)!
  const definition = stepDefinition(run, step)
  const fill = (text: string) => text.replace(/{{\s*([^}]+?)\s*}}/g, (all, reference: string) => {
    const trimmed = reference.trim()
    if (run.samples && Object.hasOwn(run.samples, trimmed)) return run.samples[trimmed]
    const [root, name, , output] = trimmed.split('.')
    if (root === 'inputs') return run.detail.inputs?.[name] ?? all
    const found = outputs(run.detail.steps!.find(item => item.stepId === name)).find(item => item.name === output)
    return world.contents.get(`${found?.attemptId}:${output}`)?.trimEnd() ?? `[Pending output ${name}.${output}]`
  })
  return {
    runId: runID, stepId: stepID, kind: step.kind, inputs: run.detail.inputs,
    prompt: fill(definition.Prompt) || undefined,
    executable: definition.Executable || undefined, args: definition.Args?.map(fill),
    feedback: stepID === run.detail.fromStep ? run.detail.feedback : undefined,
    skippedByCondition: step.status === Status.Skipped && Boolean(step.conditionDecision),
  }
})

export const PreviewArtifact = serve((req: ArtifactPreviewRequest): ArtifactPreview => {
  const attempt = findRun(req.runId).detail.steps!.flatMap(step => step.attempts ?? [])
    .find(item => item.id === req.attemptId)
  const found = attempt?.artifacts?.find(item => item.name === req.name)
  const content = world.contents.get(`${req.attemptId}:${req.name}`)
  if (!found || content === undefined) throw new Error('Artifact not found.')
  return { ...found, format: found.filename.endsWith('.md') ? 'markdown' : 'text', content }
})

export const SaveArtifact = serve((_req: ArtifactPreviewRequest): FileSaveResult => notSimulated('saving an artifact to a file'))
export const SaveAttemptLogs = serve((_req: LogExportRequest): FileSaveResult => notSimulated('saving a log to a file'))
export const ExportAttemptLogs = serve((_req: LogExportRequest): LogExport => notSimulated('exporting a log'))
