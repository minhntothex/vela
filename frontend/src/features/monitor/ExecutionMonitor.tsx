import { useEffect, useRef, useState } from 'react'
import { Divider } from '../../components/Divider'
import { Icon, type IconName } from '../../components/Icon'
import { moveSelection } from '../../components/navigation'
import { AttemptLog } from './AttemptLog'
import { defaultStageIndex, duration, runProgress, sampleStages, type SampleRun, type Stage } from './fixtures'
import './monitor.css'

export interface ExecutionMonitorProps {
  run: SampleRun
  onBack?: () => void
  tick?: number
  tickMs?: number
}

function stageIcon(stage: Stage): IconName {
  if (stage.tool === 'Claude Code') return 'Claude'
  if (stage.tool === 'Codex') return 'Codex'
  if (stage.tool === 'Manual decision') return 'Approval'
  return 'Command'
}

function stepSummary(stage: Stage) {
  if (!stage.attempts.length) {
    return stage.state === 'Awaiting approval' ? 'Waiting for decision' : 'Not started'
  }
  const total = stage.attempts.reduce((sum, item) => sum + item.seconds, 0)
  return `${stage.attempts.length} ${stage.attempts.length === 1 ? 'attempt' : 'attempts'} · ${duration(total)}`
}

export function ExecutionMonitor({ run, onBack, tick, tickMs = 1000 }: ExecutionMonitorProps) {
  const [ticks, setTicks] = useState(() => ({ runId: run.id, value: 0 }))
  const effectiveTick = tick ?? (ticks.runId === run.id ? ticks.value : 0)
  const stages = sampleStages(run, effectiveTick)
  const progress = runProgress(stages)

  const [width, setWidth] = useState(32)
  const [selection, setSelection] = useState<{ runId: number; stage: number; attempts: Record<number, number> }>(() => ({
    runId: run.id,
    stage: defaultStageIndex(stages),
    attempts: {},
  }))
  const listRef = useRef<HTMLOListElement>(null)

  const rawStageIndex = selection.runId === run.id ? selection.stage : defaultStageIndex(stages)
  const stageIndex = Math.max(0, Math.min(rawStageIndex, Math.max(0, stages.length - 1)))
  const stage = stages[stageIndex]
  const savedAttempt = selection.runId === run.id ? selection.attempts[stageIndex] : undefined
  const attemptIndex = stage?.attempts.length
    ? (savedAttempt === undefined ? stage.attempts.length - 1 : Math.max(0, Math.min(savedAttempt, stage.attempts.length - 1)))
    : -1
  const attempt = attemptIndex >= 0 ? stage.attempts[attemptIndex] : undefined

  const shouldTick = tick === undefined && tickMs > 0 && progress.status === 'Running'
  useEffect(() => {
    if (!shouldTick) return
    const id = window.setInterval(() => {
      setTicks(prev => ({ runId: run.id, value: prev.runId === run.id ? prev.value + 1 : 1 }))
    }, tickMs)
    return () => window.clearInterval(id)
  }, [run.id, shouldTick, tickMs])

  function selectStage(next: number) {
    setSelection(prev => ({
      runId: run.id,
      stage: next,
      attempts: prev.runId === run.id ? prev.attempts : {},
    }))
  }

  function selectAttempt(next: number) {
    setSelection(prev => ({
      runId: run.id,
      stage: stageIndex,
      attempts: { ...(prev.runId === run.id ? prev.attempts : {}), [stageIndex]: next },
    }))
  }

  const activeState = attempt?.state ?? stage?.state ?? progress.status

  return <section className="em" aria-label={`Execution monitor for run #${run.id}`}>
    <div className="em-header">
      <div className="em-header-top">
        <div className="em-header-title">
          {onBack && <button type="button" className="link" onClick={onBack}>← Executions</button>}
          <span className="run-id">#{run.id}</span>
          <h2>{run.workflow}</h2>
          <small>{run.project} · {run.when}</small>
        </div>
        <span className={'state ' + progress.status.split(' ')[0]}>{progress.status}</span>
      </div>
      <div className="em-progress">
        <span>{progress.completed} of {progress.total} steps completed</span>
        <progress value={progress.completed} max={progress.total} aria-label="Step progress" />
        <small>
          {progress.status === 'Completed'
            ? 'All steps completed'
            : `Current step: ${progress.current?.name ?? '—'}`}
        </small>
        <small className="em-elapsed"><Icon name="clock" size={13} />{duration(progress.elapsed)}</small>
      </div>
    </div>

    {progress.failedIndex >= 0 && progress.failedIndex !== stageIndex && (
      <div className="em-banner" role="status">
        <span>Run failed at step {progress.failedIndex + 1}: {stages[progress.failedIndex].name}</span>
        <button type="button" className="link" onClick={() => selectStage(progress.failedIndex)}>
          Inspect failure
        </button>
      </div>
    )}

    <div className="em-body">
      <div className="step-list em-steps" id="em-steps" style={{ flexBasis: width + '%' }}>
        <div className="list-heading">
          <h3>Steps</h3>
          <small>{progress.completed}/{progress.total}</small>
        </div>
        <ol ref={listRef} className="scroll" aria-label="Execution steps">
          {stages.map((item, i) => <li key={item.name}>
            <button type="button" aria-current={i === stageIndex ? 'step' : undefined}
              tabIndex={i === stageIndex ? 0 : -1}
              onClick={() => selectStage(i)}
              onKeyDown={event => {
                const next = moveSelection(event, i, stages.length)
                if (next === undefined) return
                selectStage(next)
                listRef.current?.querySelectorAll('button')[next]?.focus()
              }}>
              <span className="number">{i + 1}</span>
              <span className={'step-icon ' + stageIcon(item)}><Icon name={stageIcon(item)} size={18} /></span>
              <span className="em-step-copy">
                <strong>{item.name}</strong>
                <small>{item.tool}</small>
                <span className="em-step-meta">
                  <span className={'state ' + item.state.split(' ')[0]}>{item.state}</span>
                  <small>{stepSummary(item)}</small>
                </span>
              </span>
            </button>
          </li>)}
        </ol>
        <select aria-label="Selected step" value={stageIndex} onChange={e => selectStage(Number(e.target.value))}>
          {stages.map((item, i) => <option key={item.name} value={i}>{i + 1}. {item.name} ({item.state})</option>)}
        </select>
      </div>

      <Divider panel="em-steps" label="Resize execution steps" vertical value={width} min={24} max={46} onChange={setWidth} />

      {stage && <div className="em-detail">
        <div className="em-detail-head">
          <div className="step-heading">
            <span className={'step-icon ' + stageIcon(stage)}><Icon name={stageIcon(stage)} size={22} /></span>
            <div>
              <small>Step {stageIndex + 1} of {stages.length} · {stage.tool}</small>
              <h3>{stage.name}</h3>
            </div>
            <span className={'state ' + activeState.split(' ')[0]}>{activeState}</span>
          </div>
          <dl className="em-meta" aria-label="Step details">
            <div><dt>Attempt</dt><dd>{attempt ? `${attemptIndex + 1} of ${stage.attempts.length}` : 'None'}</dd></div>
            <div><dt>Elapsed</dt><dd>{attempt ? duration(attempt.seconds) : '—'}</dd></div>
            {stage.profile && <div><dt>Profile</dt><dd>{stage.profile}</dd></div>}
            {stage.model && <div><dt>Model</dt><dd>{stage.model}</dd></div>}
            <div><dt>Tool</dt><dd>{stage.tool}</dd></div>
          </dl>
        </div>

        {stage.attempts.length > 0 && <div className="em-attempts" role="group" aria-label="Attempts">
          {stage.attempts.map((item, i) => <button key={i} type="button"
            aria-pressed={i === attemptIndex} onClick={() => selectAttempt(i)}>
            <strong>Attempt {i + 1}</strong>
            <span className={'state ' + item.state.split(' ')[0]}>{item.state}</span>
            <small>{duration(item.seconds)} · {item.lines.toLocaleString('en-US')} lines</small>
          </button>)}
        </div>}

        {attempt?.error && <div className="em-error" role="alert">
          <strong>Attempt {attemptIndex + 1} failed</strong>
          <p>{attempt.error}</p>
        </div>}

        {attempt
          ? <AttemptLog key={`${run.id}-${stageIndex}-${attemptIndex}`} step={stage} attempt={attempt} />
          : <div className="em-empty" role="status">
            <strong>{stage.state === 'Awaiting approval' ? 'Awaiting manual approval' : 'Step has not started'}</strong>
            <p>
              {stage.state === 'Awaiting approval'
                ? 'Inspect the completed step outputs and evidence before approving this step.'
                : progress.failedIndex >= 0 && progress.failedIndex < stageIndex
                  ? `Blocked because step ${progress.failedIndex + 1} (${stages[progress.failedIndex].name}) failed.`
                  : 'Logs and attempt details will appear once execution reaches this step.'}
            </p>
          </div>}
      </div>}
    </div>
  </section>
}
