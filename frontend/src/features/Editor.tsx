import { useState } from 'react'
import { Divider } from '../components/Divider'
import { Icon } from '../components/Icon'
import { moveSelection } from '../components/navigation'
import { steps, runs } from './sample'

function StepIcon({ index }: { index: number }) {
  const { tool } = steps[index]
  return <span className={'step-icon ' + tool}><Icon name={tool} size={20} /></span>
}

function Configuration({ index }: { index: number }) {
  const step = steps[index]
  const agent = step.tool === 'Claude' || step.tool === 'Codex'
  return <section className="configuration scroll" aria-label="Step configuration" key={index}>
    <div className="step-heading">
      <StepIcon index={index} />
      <div><small>Step {index + 1} of {steps.length} · {agent ? 'Agent' : step.tool}</small><h3>{step.name}</h3></div>
    </div>
    <div className="fields">
      {agent && <div className="field"><strong>Agent</strong><div><Icon name={step.tool} />{step.description}</div></div>}
      {step.fields.map(([label, value]) => <div className="field" key={label}><strong>{label}</strong><div>{value}</div></div>)}
    </div>
    {step.prompt && <div className="prompt">
      <div className="label-line"><strong>Prompt</strong><small>Inline</small></div>
      <pre>{step.prompt.split(/({{.*?}})/g).map((chunk, i) => i % 2 ? <mark key={i}>{chunk}</mark> : chunk)}</pre>
    </div>}
    {step.tool !== 'Approval' && <details>
      <summary>Execution settings</summary>
      <dl>
        <dt>Timeout</dt><dd>{step.tool === 'Codex' ? '30 minutes' : 'Project default'}</dd>
        <dt>Retry policy</dt><dd>No retries</dd>
        {agent && <><dt>Working directory</dt><dd>Project root</dd></>}
        <dt>Environment</dt><dd>Project default</dd>
        {step.artifact && <><dt>Required output</dt><dd>{step.artifact}</dd></>}
      </dl>
    </details>}
  </section>
}

export function Editor({ open, toggle }: { open: boolean; toggle: () => void }) {
  const [index, select] = useState(1)
  const [width, setWidth] = useState(31)
  const [height, setHeight] = useState(30)
  const step = steps[index]
  return <div className="editor">
    <div className="step-list" id="steps" style={{ flexBasis: width + '%' }}>
      <div className="list-heading"><h3>Steps</h3><small>{steps.length}</small></div>
      <ol className="scroll" aria-label="Workflow steps">
        {steps.map((item, i) => <li key={item.name}>
          <button type="button" aria-current={i === index ? 'step' : undefined} tabIndex={i === index ? 0 : -1}
            onClick={() => select(i)}
            onKeyDown={event => {
              const next = moveSelection(event, i, steps.length)
              if (next === undefined) return
              select(next)
              event.currentTarget.closest('ol')?.querySelectorAll('button')[next].focus()
            }}>
            <span className="number">{i + 1}</span>
            <StepIcon index={i} />
            <span><strong>{item.name}</strong><small>{item.description}</small></span>
          </button>
        </li>)}
      </ol>
      <select aria-label="Selected step" value={index} onChange={e => select(Number(e.target.value))}>
        {steps.map((item, i) => <option key={item.name} value={i}>{i + 1}. {item.name}</option>)}
      </select>
    </div>
    <Divider panel="steps" label="Resize steps" vertical value={width} min={25} max={45} onChange={setWidth} />
    <div className="inspector">
      <Configuration index={index} />
      {open && <Divider panel="output-panel" label="Resize output" value={height} min={20} max={55} onChange={setHeight} />}
      <section id="output-panel" aria-label="Step output" className="output" style={{ flexBasis: open ? height + '%' : 'auto' }}>
        <button className="output-toggle" onClick={toggle} aria-expanded={open} aria-controls="output" aria-keyshortcuts="Meta+j Control+j">
          <Icon name="Command" /><strong>Output</strong><small>Run #{runs[0].id}</small>
          {step.duration ? <span className="success"><Icon name="check" size={15} />Completed</span> :
            <span className="pending">{step.tool === 'Approval' ? 'Awaiting approval' : 'Pending'}</span>}
          <Icon name={open ? 'down' : 'up'} />
        </button>
        <div id="output" hidden={!open} className="scroll">
          <div className="output-meta">
            {step.duration && <><Icon name="clock" size={14}/>{step.duration}</>}
            {step.artifact && <><Icon name="file" size={14}/>{step.artifact}</>}
          </div>
          <pre>{step.output ?? (step.tool === 'Approval' ? 'Waiting for review of tests.txt and review.md.' : 'Output will appear after approval and execution.')}</pre>
        </div>
      </section>
    </div>
  </div>
}
