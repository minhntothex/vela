// One matched step of two runs. It reads its content when it is first opened.
import { useCallback, useId, useState, type ReactNode } from 'react'
import { CompareStep } from '../../bindings/github.com/minhntothex/vela/internal/app/executions'
import {
  ComparisonMatch, ComparisonProfile, type ComparisonStep, type ComparisonStepSide, type RunComparison,
} from '../../bindings/github.com/minhntothex/vela/internal/app/models'
import { Status } from '../../bindings/github.com/minhntothex/vela/internal/storage/models'
import { Icon } from '../../components/Icon'
import { LoadState, useLoad } from '../../components/LoadState'
import { Skeleton } from '../../components/Skeleton'
import { Select } from '../../components/ui/select'
import { AGENTS } from '../capabilities'
import { State } from '../monitor/LiveMonitor'
import { duration, statusClass, statusLabel } from '../monitor/liveState'
import { stepName } from '../monitor/loopSteps'
import { Compared, Result, resultWord, RunLink, SidesTable } from './Compared'

const kinds: Record<string, string> = { agent: 'Agent', command: 'Command', approval: 'Approval', loop_limit: 'Loop' }
const stopped: string[] = [Status.Failed, Status.Cancelled, Status.Interrupted]
type RunKey = 'earlier' | 'later'
const skips: Record<string, string> = { condition: 'Skipped by a condition', loop_passed: 'Round not needed' }

export const formatMs = (ms: number | null | undefined) => ms == null ? '—' : duration(Math.max(0, Math.floor(ms / 1000)))

// What a side of a row reads as. The record of a loop reads as on the run page: it is skipped
// when a round passed, and completed when the rounds were used up.
function outcome(comparison: RunComparison, step: ComparisonStep, key: RunKey): { state: string; text: string } {
  const { status } = step[key]!
  if (!step.limit) return { state: statusClass(status), text: statusLabel(status) }
  if (status === Status.Completed) return { state: 'Completed', text: 'Rounds used up · Continued with the last result' }
  const rounds = (comparison.steps ?? []).filter(item => item.loop === step.loop && !item.limit && item[key])
  if (status !== Status.Skipped) {
    const run = comparison[key].status
    // A paused run whose last round ran through is waiting at the limit.
    const highest = Math.max(...rounds.map(item => item.round!))
    if (run === Status.Paused && rounds.filter(item => item.round === highest).at(-1)?.[key]!.status === Status.Completed) {
      return { state: 'Awaiting', text: 'Rounds used up · Waiting for your decision' }
    }
    return { state: 'Pending', text: stopped.includes(run) ? 'No result · Run ' + run : 'No result yet' }
  }
  const unneeded = new Set(rounds.filter(item => item[key]!.skipReason === 'loop_passed').map(item => item.round))
  const ran = rounds.filter(item => !unneeded.has(item.round)).map(item => item.round!)
  return { state: 'Completed', text: 'Passed in round ' + Math.max(1, ...ran) }
}

// The attempt that a side shows: the chosen one while it is still there, else the last.
function shownAttempt(side: ComparisonStepSide | null | undefined, chosen: string) {
  const attempts = side?.attempts ?? []
  return attempts.find(attempt => attempt.id === chosen) ?? attempts.at(-1)
}

function profile(side: ComparisonStepSide) {
  const agent = side.agent!
  const name = agent.profile === ComparisonProfile.ProfileNamed ? agent.profileName
    : agent.profile === ComparisonProfile.ProfileCLIDefault ? 'CLI default'
      : agent.profile === ComparisonProfile.ProfileRemoved ? 'Removed profile' : 'Not recorded'
  // Two agents' defaults read alike, so the agent is named.
  return agent.agent ? (AGENTS[agent.agent] ?? agent.agent) + ' · ' + name : name
}

const setting = (side: ComparisonStepSide, value: string | undefined) =>
  side.agent!.profile === ComparisonProfile.ProfileNotRecorded ? 'Not recorded' : value || 'CLI default'

export function StepRow({ step, comparison }: { step: ComparisonStep; comparison: RunComparison }) {
  const [open, setOpen] = useState(false)
  const [opened, setOpened] = useState(false)
  const [chosen, setChosen] = useState({ earlier: '', later: '' })
  const id = useId()
  const { earlier, later } = step
  const name = stepName({
    stepId: (later ?? earlier)!.stepId, sourceId: step.sourceId ?? '', loop: step.loop, round: step.round, limit: step.limit,
  })
  const only = step.match === ComparisonMatch.MatchOnlyEarlier ? 'Only in the earlier run'
    : step.match === ComparisonMatch.MatchOnlyLater ? 'Only in the later run' : ''

  // `relative` keeps the hidden words of a row inside the scrolling page.
  return <div className="relative border-b border-border last:border-b-0">
    <h4 className="m-0">
      <button type="button" aria-expanded={open} aria-controls={id} onClick={() => { setOpen(!open); setOpened(true) }}
        className="m-0 flex min-h-11 w-full flex-wrap items-center justify-start gap-x-3 gap-y-1 rounded-none px-4 py-2 text-left font-normal text-foreground focus-visible:-outline-offset-2">
        <span className={'flex text-muted-foreground' + (open ? ' rotate-90' : '')}><Icon name="right" size={14} /></span>
        <span className="min-w-0 grow basis-40">
          <span className="text-[13px] font-medium wrap-anywhere">{name}</span>
          <small className="ml-2 text-muted-foreground">{kinds[step.kind] ?? step.kind}</small>
          {only && <small className="block text-muted-foreground">{only}</small>}
        </span>
        {([['Earlier run', 'earlier'], ['Later run', 'later']] as const).map(([run, key]) => {
          const result = step[key] && outcome(comparison, step, key)
          return <span key={key} className="w-36 narrow:w-32">
            <span className="sr-only">{run}: </span>
            {result ? <State value={result.state}>{result.text}</State>
              : <span className="text-xs text-muted-foreground">Not in this run</span>}
          </span>
        })}
      </button>
    </h4>
    <div id={id} hidden={!open}>
      {opened && <Open step={step} name={name} comparison={comparison} chosen={chosen} choose={setChosen} />}
    </div>
  </div>
}

function Open({ step, name, comparison, chosen, choose }: {
  step: ComparisonStep
  name: string
  comparison: RunComparison
  chosen: { earlier: string; later: string }
  choose: (chosen: { earlier: string; later: string }) => void
}) {
  const sides = (['earlier', 'later'] as const).map(key => ({ key, side: step[key], attempt: shownAttempt(step[key], chosen[key]) }))
  const [earlier, later] = sides
  const row = (label: ReactNode, value: (side: ComparisonStepSide, item: typeof earlier) => ReactNode): [ReactNode, ReactNode, ReactNode] => {
    const [a, b] = sides.map(item => item.side ? value(item.side, item) : <span className="text-muted-foreground">Not in this run</span>)
    return [label, a, b]
  }
  const labelled = (label: string, result: string | undefined) => <>
    {label}
    {result && <span className="block"><Result word={resultWord(result)} /></span>}
  </>

  const rows = [
    row('Status', (side, { key }) => {
      const result = outcome(comparison, step, key)
      return <>
        <State value={result.state}>{result.text}</State>
        {!step.limit && side.skipReason && <span className="block text-muted-foreground">{skips[side.skipReason] ?? 'Skipped'}</span>}
        {side.reused && <span className="block">Reused from run {side.reusedFromRunId ? <RunLink id={side.reusedFromRunId} /> : 'an earlier one'}</span>}
      </>
    }),
  ]
  // The record of a loop runs nothing. A reused result has no attempts of its own.
  if (!step.limit) {
    rows.push(
      row('Duration', (side, { attempt }) => side.reused ? '—' : formatMs(attempt?.durationMs)),
      row('Attempts', side => side.reused ? '—' : side.attempts?.length ?? 0),
    )
  }
  if (step.kind === 'agent') {
    rows.push(
      row(labelled('Profile', step.profile?.result), side => side.agent ? profile(side) : 'Not recorded'),
      row(labelled('Model', step.model?.result), side => side.agent ? setting(side, side.agent.model) : 'Not recorded'),
      row(labelled('Effort', step.effort?.result), side => side.agent ? setting(side, side.agent.effort) : 'Not recorded'),
    )
  }
  if (sides.some(({ side }) => (side?.attempts?.length ?? 0) > 1)) {
    rows.push(row('Shown attempt', (side, { key, attempt }) => (side.attempts?.length ?? 0) > 1
      ? <Select className="max-w-full" aria-label={(key === 'earlier' ? 'Earlier' : 'Later') + ' run attempt of ' + name}
        value={attempt!.id} onChange={event => choose({ ...chosen, [key]: event.target.value })}>
        {side.attempts!.map(item => <option key={item.id} value={item.id}>Attempt {item.number} · {statusLabel(item.status)}</option>)}
      </Select>
      : '—'))
  }

  const request = {
    earlierRunId: comparison.earlier.runId,
    laterRunId: comparison.later.runId,
    earlierStepId: earlier.side?.stepId ?? '',
    laterStepId: later.side?.stepId ?? '',
    earlierAttemptId: earlier.attempt?.id ?? '',
    laterAttemptId: later.attempt?.id ?? '',
  }
  return <div className="border-t border-border">
    <SidesTable label={'Settings and results of ' + name} rows={rows} />
    {/* A new pair of attempts starts over, so a late answer for the old pair goes nowhere. */}
    <Content key={request.earlierAttemptId + '|' + request.laterAttemptId} request={request} revision={comparison} />
  </div>
}

// `revision` changes when the comparison is read again, and the content is then read again too.
function Content({ request, revision }: { request: Parameters<typeof CompareStep>[0]; revision: RunComparison }) {
  const { earlierRunId, laterRunId, earlierStepId, laterStepId, earlierAttemptId, laterAttemptId } = request
  const read = useCallback(
    () => CompareStep({ earlierRunId, laterRunId, earlierStepId, laterStepId, earlierAttemptId, laterAttemptId }),
    [earlierRunId, laterRunId, earlierStepId, laterStepId, earlierAttemptId, laterAttemptId, revision],
  )
  const query = useLoad(read)
  // The padding is for a failed read, which `LoadState` draws beside the content.
  return <div className="[&>div:not([data-content])]:px-4 [&>div:not([data-content])]:py-2">
    <LoadState query={query} name="this step" skeleton={<div className="border-t border-border"><Skeleton /></div>}>
      {data => <div data-content>
        {data.prompt && <Compared name="Prompt" item={data.prompt} heading="h5" />}
        {data.executable && <Compared name="Executable" item={data.executable} heading="h5" />}
        {data.args?.map((item, i) => <Compared key={'arg' + i} name={'Argument ' + (i + 1)} item={item} heading="h5" />)}
        {data.outputs?.map(item => <Compared key={'output' + item.name} name={'Output ' + item.name} item={item} heading="h5" />)}
      </div>}
    </LoadState>
  </div>
}
