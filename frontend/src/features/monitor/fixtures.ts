import { runs, steps } from '../sample'

export type SampleRun = typeof runs[number]
export type State = 'Completed' | 'Failed' | 'Running' | 'Awaiting approval' | 'Pending'
export type Attempt = {
  state: 'Completed' | 'Failed' | 'Running'
  seconds: number
  lines: number
  error?: string
}
export type Stage = {
  name: string
  tool: string
  profile?: string
  model?: string
  state: State
  attempts: Attempt[]
}
export type LogLine = {
  time: string
  stream: 'stdout' | 'stderr'
  text: string
}

export function duration(seconds: number) {
  return seconds < 60 ? seconds + 's' : Math.floor(seconds / 60) + 'm ' + String(seconds % 60).padStart(2, '0') + 's'
}

export function defaultStageIndex(stages: Stage[]) {
  const active = stages.findIndex(item => item.state === 'Running')
  if (active >= 0) return active
  const failedIndex = stages.findIndex(item => item.state === 'Failed')
  if (failedIndex >= 0) return failedIndex
  const waiting = stages.findIndex(item => item.state === 'Awaiting approval')
  if (waiting >= 0) return waiting
  return 0
}

export function runProgress(stages: Stage[]) {
  const completed = stages.filter(item => item.state === 'Completed').length
  const total = stages.length
  const elapsed = stages.reduce((sum, item) =>
    sum + item.attempts.reduce((stepSum, attempt) => stepSum + attempt.seconds, 0), 0)
  const failed = stages.find(item => item.state === 'Failed')
  const running = stages.find(item => item.state === 'Running')
  const waiting = stages.find(item => item.state === 'Awaiting approval')
  let status: State = 'Pending'
  if (running) status = 'Running'
  else if (failed) status = 'Failed'
  else if (waiting) status = 'Awaiting approval'
  else if (total > 0 && completed === total) status = 'Completed'
  const current = running ?? failed ?? waiting ?? stages.at(-1)
  return { completed, total, elapsed, status, current, failedIndex: stages.findIndex(item => item.state === 'Failed') }
}

const done = (seconds: number, lines = 18): Attempt => ({ state: 'Completed', seconds, lines })
const failed = (seconds: number, error: string, lines = 12): Attempt => ({ state: 'Failed', seconds, lines, error })
const running = (seconds: number): Attempt => ({ state: 'Running', seconds, lines: seconds * 4 })

function stage(name: string, tool: string, ...attempts: Attempt[]): Stage {
  const agent = tool === 'Claude Code' || tool === 'Codex'
  return {
    name, tool, attempts, state: attempts.at(-1)?.state ?? 'Pending',
    profile: agent ? (tool === 'Codex' ? 'Local development' : 'Read only') : undefined,
    model: agent ? (tool === 'Codex' ? 'GPT-5' : 'Sonnet 4') : undefined,
  }
}

// A deterministic local replay. No service, filesystem or process access.
export function sampleStages(run: SampleRun, tick: number): Stage[] {
  if (run.id === 125) return [
    stage('Collect documents', 'Codex', done(9)),
    stage('Check links', 'docs check --links',
      failed(8, 'Index unavailable. The documentation cache was empty.'),
      failed(15, 'Broken link in guide.md at line 42. The target setup.md was not found.', 100_000)),
    stage('Publish report', 'Claude Code'),
  ]
  if (run.workflow === 'Code review') {
    const complete = run.status === 'Completed'
    return [
      stage('Inspect changes', 'Codex', done(28)),
      stage('Review changes', 'Claude Code',
        failed(12, 'The review timed out before a final response was received.'),
        complete ? done(84) : tick < 30 ? running(22 + tick) : done(52, 208)),
      stage('Review summary', 'Codex', ...(
        complete ? [done(45)] : tick < 30 ? [] : [running(tick - 29)]
      )),
    ]
  }
  const approved = run.status === 'Completed'
  return steps.map((step, i) => {
    if (step.tool === 'Approval') return {
      name: step.name, tool: step.description, attempts: [],
      state: approved ? 'Completed' : 'Awaiting approval',
    }
    if (i === 5 && !approved) return stage(step.name, step.description)
    return stage(step.name, step.description, done([38, 156, 9, 55, 0, 4][i], i === 2 ? 100_000 : 16))
  })
}

// Generate only the requested row. A running attempt appends four rows per second.
export function sampleLine(step: Stage, attempt: Attempt, index: number): LogLine {
  const total = Math.max(1, attempt.lines)
  const clamped = Math.max(0, Math.min(index, total - 1))
  const last = clamped === total - 1
  const ms = Math.floor((clamped + 1) * attempt.seconds * 1000 / total)
  const time = new Date(Date.UTC(2026, 0, 1, 10, 24, 0, ms)).toISOString().slice(11, 23)
  if (last && attempt.error) return { time, stream: 'stderr', text: attempt.error }
  if (last && attempt.state === 'Completed') return { time, stream: 'stdout', text: step.name + ' completed' }
  if (clamped === 0) return { time, stream: 'stdout', text: 'Starting ' + step.tool }
  let text = 'Processed section ' + clamped
  if (step.name === 'Check links') text = 'Checked /docs/reference/' + clamped + '.html'
  else if (step.name === 'Run tests') text = 'PASS    TestPagination/case_' + clamped
  else if (step.name === 'Review changes') text = 'Reviewed change ' + clamped + ' in src/components'
  return { time, stream: 'stdout', text }
}
