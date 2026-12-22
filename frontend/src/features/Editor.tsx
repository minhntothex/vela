import { useEffect, useRef, useState } from 'react'
import { Divider } from '../components/Divider'
import { Icon } from '../components/Icon'
import { moveSelection } from '../components/navigation'
import { Fields, Settings } from './workflows/Fields'
import { StepType, newStep, uniqueID, type Definition, type Step } from './workflows/definition'
import type { WorkflowWarning } from '../bindings/github.com/minhntothex/vela/internal/app/models'

function tool(step: Step) {
  if (step.Type === StepType.Command) return 'Command'
  if (step.Type === StepType.Approval) return 'Approval'
  return step.Agent === 'codex' ? 'Codex' : 'Claude'
}

function StepIcon({ step }: { step: Step }) {
  return <span className={'step-icon ' + tool(step)}><Icon name={tool(step)} size={20} /></span>
}

interface Props {
  hidden: boolean
  active: boolean
  definition: Definition
  issues: string[][]
  warnings: WorkflowWarning[]
  update: (definition: Definition) => void
}

export function Editor({ hidden, active, definition, issues, warnings, update }: Props) {
  const [index, select] = useState(0)
  const [width, setWidth] = useState(31)
  const [height, setHeight] = useState(25)
  const [open, setOpen] = useState(true)
  const dragged = useRef<number | undefined>(undefined)
  const [over, setOver] = useState<number>()
  const steps = definition.Steps ?? []
  // Keep editor-only state paired with each step across edits and reorders.
  // Only the active prompt belongs in the definition sent to Go.
  const [views, setViews] = useState(() => steps.map((item, key) => ({
    key, file: !!item.PromptFile, inactive: '',
  })))
  // Insertions use negative keys so they cannot collide with a YAML reload.
  const nextKey = useRef(-1)
  const [beforeYAML, setBeforeYAML] = useState<Definition>()
  const rows = steps.map((item, i) => ({ item, view: views[i] }))
  const step = steps[index]
  const view = views[index]
  const list = useRef<HTMLOListElement>(null)
  const config = useRef<HTMLElement>(null)
  useEffect(() => {
    if (config.current?.closest('[hidden], [inert]')) return
    list.current?.querySelector('[aria-current="step"]')?.scrollIntoView?.({ block: 'nearest' })
    if (config.current) config.current.scrollTop = 0
  }, [view?.key, index])
  useEffect(() => {
    function shortcut(event: KeyboardEvent) {
      if ((event.metaKey || event.ctrlKey) && !event.altKey && !event.shiftKey && event.key.toLowerCase() === 'j') {
        event.preventDefault()
        setOpen(value => !value)
      }
    }
    if (active) window.addEventListener('keydown', shortcut)
    return () => window.removeEventListener('keydown', shortcut)
  }, [active])

  // YAML can reorder or replace steps. Only carry an inactive prompt across
  // a save when the same agent step still uses the same prompt source.
  if (hidden && !beforeYAML) setBeforeYAML(definition)
  if (!hidden && beforeYAML) {
    setBeforeYAML(undefined)
    if (beforeYAML !== definition) {
      const previous = new Map(beforeYAML.Steps?.map((item, i) => [item.ID, { item, view: views[i] }]))
      setViews(steps.map((item, key) => {
        const old = previous.get(item.ID)
        const file = !!item.PromptFile
        const keep = item.Type === StepType.Agent && old?.item.Type === StepType.Agent && old.view.file === file
        return { key, file, inactive: keep ? old.view.inactive : '' }
      }))
      select(0)
      return null
    }
  }

  function replace(nextRows: typeof rows, next: number) {
    setViews(nextRows.map(row => row.view))
    update({ ...definition, Steps: nextRows.map(row => row.item) })
    select(next)
  }
  function patch(changes: Partial<Step>, nextView = view) {
    const copy = rows.slice()
    copy[index] = { item: { ...step, ...changes }, view: nextView }
    replace(copy, index)
  }
  function switchSource(file: boolean) {
    if (file === view.file) return
    const inactive = view.file ? step.PromptFile : step.Prompt
    patch({ Prompt: file ? '' : view.inactive, PromptFile: file ? view.inactive : '' },
      { ...view, file, inactive })
  }
  function insert(item: Step, file = !!item.PromptFile) {
    const copy = rows.slice()
    const at = Math.min(index + 1, steps.length)
    copy.splice(at, 0, { item, view: { key: nextKey.current--, file, inactive: '' } })
    replace(copy, at)
  }
  function move(from: number, to: number) {
    if (to < 0 || to >= steps.length || from === to) return
    const copy = rows.slice()
    copy.splice(to, 0, ...copy.splice(from, 1))
    replace(copy, to)
  }

  const first = issues.findIndex(row => row.length > 0)
  return <div className="editor" hidden={hidden}>
    <div className="step-list" id="steps" style={{ flexBasis: width + '%' }}>
      <div className="list-heading"><h3>Steps</h3><small>{steps.length}</small></div>
      <ol ref={list} className="scroll" aria-label="Workflow steps">
        {rows.map(({ item, view }, i) => <li key={view.key} className={over === i ? 'wf-over' : ''}>
          <button draggable aria-current={i === index ? 'step' : undefined} tabIndex={i === index ? 0 : -1}
            onClick={() => select(i)}
            onDragStart={event => {
              dragged.current = i
              event.dataTransfer.effectAllowed = 'move'
              event.dataTransfer.setData('text/plain', String(i))
            }}
            onDragOver={event => {
              if (dragged.current === undefined) return
              event.preventDefault()
              setOver(i)
            }}
            onDrop={event => {
              event.preventDefault()
              if (dragged.current !== undefined) move(dragged.current, i)
              dragged.current = undefined
              setOver(undefined)
            }}
            onDragEnd={() => { dragged.current = undefined; setOver(undefined) }}
            onKeyDown={event => {
              if (!active) return
              const next = moveSelection(event, i, steps.length)
              if (next === undefined) return
              if (event.altKey) {
                move(i, next)
                event.currentTarget.focus()
              } else {
                select(next)
                list.current?.querySelectorAll('button')[next].focus()
              }
            }}>
            <span className="number">{i + 1}</span>
            <StepIcon step={item} />
            <span><strong>{item.ID || 'Unnamed step'}</strong>
              <small>{tool(item)}{item.Disabled && ' · Disabled'}</small>
              {issues[i].map(reason => <small className="Failed" key={reason}>{reason}</small>)}
            </span>
          </button>
        </li>)}
      </ol>
      <select aria-label="Selected step" value={index} onChange={e => select(Number(e.target.value))}>
        {steps.map((item, i) => <option key={i} value={i}>{i + 1}. {item.ID}</option>)}
      </select>
      <div className="wf-add">
        <select aria-label="Add step" value="" onChange={e => insert(newStep(e.target.value as StepType, steps))}>
          <option disabled value="">+ Add step</option>
          <option value="agent">Agent</option><option value="command">Command</option><option value="approval">Approval</option>
        </select>
        <small>Drag to reorder or use ⌥ ↑ / ↓</small>
      </div>
    </div>
    <Divider panel="steps" label="Resize steps" vertical value={width} min={25} max={45} onChange={setWidth} />
    <div className="inspector">
      {first >= 0 && <div className="wf-alert" role="alert">
        <button onClick={() => select(first)}>Step {first + 1}</button>{issues[first][0]}
      </div>}
      <section ref={config} className="configuration scroll" aria-label="Step configuration">
        <Settings definition={definition} update={update} />
        {step ? <div key={view.key}>
          <div className="step-heading">
            <StepIcon step={step} />
            <div><small>Step {index + 1} of {steps.length} · {tool(step)}</small>
              <h3>{step.ID || 'Unnamed step'}</h3></div>
          </div>
          <div className="wf-tools">
            <button aria-label="Move up" disabled={!index} onClick={() => move(index, index - 1)}>↑</button>
            <button aria-label="Move down" disabled={index === steps.length - 1} onClick={() => move(index, index + 1)}>↓</button>
            <button onClick={() => insert({ ...step, ID: uniqueID(step.ID + '_copy', steps.map(s => s.ID)) }, view.file)}>Duplicate step</button>
            <button onClick={() => patch({ Disabled: !step.Disabled })}>{step.Disabled ? 'Enable' : 'Disable'}</button>
            <button onClick={() => replace(rows.filter((_, i) => i !== index), Math.max(0, index - 1))}>Delete step</button>
          </div>
          {view.inactive && <small>Only the selected prompt source is saved. The other draft stays available until you close this workflow.</small>}
          {warnings.filter(warning => warning.consumer === step.ID).map((warning, i) =>
            <p className="wf-warning" key={i}>Step {warning.consumer} · {warning.producer}.{warning.output}: {warning.message}</p>)}
          <Fields definition={definition} index={index} step={step} patch={patch} file={view.file} switchSource={switchSource} active={active} />
        </div> : <p>Add a step to start editing.</p>}
      </section>
      {open && <Divider panel="output-panel" label="Resize output" value={height} min={20} max={55} onChange={setHeight} />}
      <section id="output-panel" aria-label="Step output" className="output" style={{ flexBasis: open ? height + '%' : 'auto' }}>
        <button className="output-toggle" onClick={() => setOpen(!open)} aria-expanded={open}
          aria-controls="output" aria-keyshortcuts="Meta+j Control+j">
          <Icon name="Command" /><strong>Output</strong><small>Pending</small><Icon name={open ? 'down' : 'up'} />
        </button>
        <div id="output" hidden={!open} className="scroll">
          {Object.entries(step?.Outputs ?? {}).map(([name, output]) =>
            <pre key={name}>{name} · {output?.Filename} · {output?.Required ? 'Required' : 'Optional'}</pre>)}
          <small>Saving stores this workflow locally. Output is available after execution.</small>
        </div>
      </section>
    </div>
  </div>
}
