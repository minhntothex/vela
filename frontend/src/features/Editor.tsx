import { useEffect, useRef, useState } from 'react'
import { Divider } from '../components/Divider'
import { Icon } from '../components/Icon'
import { moveSelection } from '../components/navigation'
import { Button } from '../components/ui/button'
import { Select } from '../components/ui/select'
import { cn } from '../lib/utils'
import { Fields, Settings } from './workflows/Fields'
import { StepType, newStep, uniqueID, type Definition, type Step } from './workflows/definition'
import type { WorkflowWarning } from '../bindings/github.com/minhntothex/vela/internal/app/models'

function tool(step: Step) {
  if (step.Type === StepType.Command) return 'Command'
  if (step.Type === StepType.Approval) return 'Approval'
  return step.Agent === 'codex' ? 'Codex' : 'Claude'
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
  // Up to 700 px the step list becomes one row above the form. 701 matches the old divider rule.
  return <div className="flex h-full max-[701px]:flex-col" hidden={hidden}>
    <div id="steps" style={{ flexBasis: width + '%' }}
      className="flex min-h-0 min-w-[222px] flex-none flex-col text-[13px] max-[701px]:min-w-0 max-[701px]:basis-auto! max-[701px]:flex-row max-[701px]:items-center max-[701px]:gap-2.5 max-[701px]:border-b max-[701px]:border-border max-[701px]:px-3.5 max-[701px]:py-2">
      <div className="flex min-h-[42px] flex-none items-center justify-between gap-2 px-4 max-[701px]:hidden">
        <h3 className="text-[13px]">Steps</h3><small>{steps.length}</small>
      </div>
      <ol ref={list} className="scroll m-0 flex-1 px-2 pt-0 pb-4 max-[701px]:hidden" aria-label="Workflow steps">
        {rows.map(({ item, view }, i) => <li key={view.key} className="m-0 after:hidden">
          <button draggable aria-current={i === index ? 'step' : undefined} tabIndex={i === index ? 0 : -1}
            className={cn('group m-0 min-h-[49px] w-full cursor-grab justify-start gap-2 rounded-sm border-0 px-2 py-1.5 text-left font-normal text-foreground [-webkit-user-drag:element] hover:enabled:bg-muted aria-[current=step]:bg-accent aria-[current=step]:text-accent-foreground aria-[current=step]:hover:enabled:bg-accent aria-[current=step]:hover:enabled:text-accent-foreground',
              over === i && 'outline-2 outline-primary outline-dashed')}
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
            <span className="w-[18px] flex-none text-center font-mono text-xs text-muted-foreground group-aria-[current=step]:text-accent-foreground">{i + 1}</span>
            <span className="min-w-0 flex-1">
              <strong className="block truncate text-[13px] font-[550] text-inherit" title={item.ID}>{item.ID || 'Unnamed step'}</strong>
              <small className="m-0 block group-aria-[current=step]:text-accent-foreground">{tool(item)}{item.Disabled && ' · Disabled'}</small>
              {issues[i].map(reason => <small className="m-0 block text-destructive" key={reason}>{reason}</small>)}
            </span>
            <span aria-hidden="true" className="flex-none text-muted-foreground">⠿</span>
          </button>
        </li>)}
      </ol>
      <Select aria-label="Selected step" className="hidden max-[701px]:block max-[701px]:flex-1" value={index}
        onChange={e => select(Number(e.target.value))}>
        {steps.map((item, i) => <option key={i} value={i}>{i + 1}. {item.ID}</option>)}
      </Select>
      <div className="flex flex-none flex-col gap-1.5 border-t border-border px-4 py-3 max-[701px]:border-0 max-[701px]:p-0">
        <Select aria-label="Add step" className="text-primary max-[701px]:w-auto" value=""
          onChange={e => insert(newStep(e.target.value as StepType, steps))}>
          <option disabled value="">+ Add step</option>
          <option value="agent">Agent</option><option value="command">Command</option><option value="approval">Approval</option>
        </Select>
        <small className="max-[701px]:hidden">Drag to reorder or use ⌥ ↑ / ↓</small>
      </div>
    </div>
    <Divider panel="steps" label="Resize steps" vertical value={width} min={25} max={45} onChange={setWidth} />
    <div className="flex min-h-0 min-w-0 flex-1 flex-col">
      {first >= 0 && <div role="alert"
        className="flex max-h-[24%] flex-none flex-wrap items-center gap-2 overflow-auto border-b border-border bg-warning/10 px-5 py-2 text-[13px] text-warning">
        <Button variant="outline" onClick={() => select(first)}>Step {first + 1}</Button>{issues[first][0]}
      </div>}
      <section ref={config} className="scroll flex-1 px-5 pb-6 text-[13px]" aria-label="Step configuration">
        <Settings definition={definition} update={update} />
        {step ? <div key={view.key} className="flex flex-col gap-4">
          <div className="flex flex-wrap items-center gap-2 border-b border-border py-2">
            <div className="step-heading m-0 block min-w-0 flex-1 basis-40">
              <small className="block">Step {index + 1} of {steps.length} · {tool(step)}</small>
              <h3 className="truncate text-[15px] tracking-normal" title={step.ID}>{step.ID || 'Unnamed step'}</h3>
            </div>
            <div className="flex flex-wrap gap-1.5">
              <Button variant="outline" aria-label="Move up" disabled={!index} onClick={() => move(index, index - 1)}>↑</Button>
              <Button variant="outline" aria-label="Move down" disabled={index === steps.length - 1} onClick={() => move(index, index + 1)}>↓</Button>
              <Button variant="outline" onClick={() => insert({ ...step, ID: uniqueID(step.ID + '_copy', steps.map(s => s.ID)) }, view.file)}>Duplicate step</Button>
              <Button variant="outline" onClick={() => patch({ Disabled: !step.Disabled })}>{step.Disabled ? 'Enable' : 'Disable'}</Button>
              <Button variant="outline" onClick={() => replace(rows.filter((_, i) => i !== index), Math.max(0, index - 1))}>Delete step</Button>
            </div>
          </div>
          {view.inactive && <small>Only the selected prompt source is saved. The other draft stays available until you close this workflow.</small>}
          {warnings.filter(warning => warning.consumer === step.ID).map((warning, i) =>
            <p className="m-0 text-warning" key={i}>Step {warning.consumer} · {warning.producer}.{warning.output}: {warning.message}</p>)}
          <Fields definition={definition} index={index} step={step} patch={patch} file={view.file} switchSource={switchSource} active={active} />
        </div> : <p>Add a step to start editing.</p>}
      </section>
      {open && <Divider panel="output-panel" label="Resize output" value={height} min={20} max={55} onChange={setHeight} />}
      <section id="output-panel" aria-label="Step output" style={{ flexBasis: open ? height + '%' : 'auto' }}
        className={cn('flex min-h-0 flex-none flex-col bg-muted text-[13px]', open ? 'min-h-[90px]' : 'border-t border-border')}>
        <button className="m-0 min-h-[42px] w-full flex-none justify-start gap-2 rounded-none px-5 font-semibold text-foreground hover:enabled:bg-border"
          onClick={() => setOpen(!open)} aria-expanded={open} aria-controls="output" aria-keyshortcuts="Meta+j Control+j">
          <Icon name="Command" size={15} /><strong>Output</strong><small className="mr-auto">Pending</small><Icon name={open ? 'down' : 'up'} size={15} />
        </button>
        <div id="output" hidden={!open} className="scroll px-5 pt-0 pb-4">
          {Object.entries(step?.Outputs ?? {}).map(([name, output]) =>
            <pre className="m-0 py-1 font-mono text-xs" key={name}>{name} · {output?.Filename} · {output?.Required ? 'Required' : 'Optional'}</pre>)}
          <small>Saving stores this workflow locally. Output is available after execution.</small>
        </div>
      </section>
    </div>
  </div>
}
