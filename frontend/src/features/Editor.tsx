import { useEffect, useRef, useState, type ReactNode } from 'react'
import { flushSync } from 'react-dom'
import { Divider } from '../components/Divider'
import { Icon } from '../components/Icon'
import { moveSelection } from '../components/navigation'
import { SearchMenu, type Choice } from '../components/SearchMenu'
import { Button } from '../components/ui/button'
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuTrigger } from '../components/ui/dropdown-menu'
import { Select } from '../components/ui/select'
import { cn } from '../lib/utils'
import { AGENTS } from './capabilities'
import { Fields } from './workflows/Fields'
import { StepID } from './workflows/StepID'
import { StepType, newStep, renameStep, uniqueID, type Definition, type Step } from './workflows/definition'
import type { WorkflowWarning } from '../bindings/github.com/minhntothex/vela/internal/app/models'

const types = [[StepType.Agent, 'Agent'], [StepType.Command, 'Command'], [StepType.Approval, 'Approval']] as const

function tool(step: Step) {
  if (step.Type === StepType.Command) return 'Command'
  if (step.Type === StepType.Approval) return 'Approval'
  return AGENTS[step.Agent] ?? step.Agent
}

interface Props {
  hidden: boolean
  active: boolean
  screenActive: boolean
  // The saved workflow's ID, empty for a new one.
  workflowID: string
  definition: Definition
  changed: boolean
  invalid: boolean
  loadProjects: () => Promise<Choice[]>
  emptyProjects: ReactNode
  onTestStep: (project: { id: string; name: string }, stepId: string) => void
  issues: string[][]
  warnings: WorkflowWarning[]
  update: (definition: Definition) => void
  onTyping: (state?: 'typed' | 'refused') => void
}

export function Editor({
  hidden, active, screenActive, workflowID, definition, changed, invalid,
  loadProjects, emptyProjects, onTestStep, issues, warnings, update, onTyping,
}: Props) {
  const [index, select] = useState(0)
  const [width, setWidth] = useState(31)
  const [height, setHeight] = useState(25)
  const [open, setOpen] = useState(true)
  // Edit mode shows the drag handles, and the list itself where there is no room for it.
  const [arranging, setArranging] = useState(false)
  // The open menu: a step's view key, or the one that adds a step.
  const [menu, setMenu] = useState<number | 'add'>()
  const [moved, setMoved] = useState('')
  const [renamed, setRenamed] = useState(false)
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
  const picker = useRef<HTMLSelectElement>(null)
  const adder = useRef<HTMLButtonElement>(null)
  const idField = useRef<HTMLInputElement>(null)
  // Where focus goes once a menu has closed.
  const afterMenu = useRef<() => void>(undefined)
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

  // A menu that is closed from outside must not come back with the page.
  if (!active && menu !== undefined) setMenu(undefined)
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
  function rename(id: string) {
    const next = renameStep(definition, index, id, views.map(v => v.file ? v.inactive : ''))
    setViews(views.map((v, i) => v.file ? { ...v, inactive: next.drafts[i] } : v))
    update(next.definition)
    // Only the files that exist now can hold the old ID.
    setRenamed(!!next.definition.Steps?.some(s => s.PromptFile))
  }

  // A row that is not on the page, outside edit mode on a narrow window, leaves focus to the picker.
  function focusRow(i: number) {
    const row = list.current?.querySelectorAll<HTMLElement>('[data-step]')[i]
    row?.focus()
    if (!row) adder.current?.focus()
    else if (document.activeElement !== row) picker.current?.focus()
  }
  // Each action returns where focus goes once the change is on the page.
  function insert(item: Step, at: number, file = !!item.PromptFile) {
    const copy = rows.slice()
    copy.splice(at, 0, { item, view: { key: nextKey.current--, file, inactive: '' } })
    replace(copy, at)
  }
  function add(type: StepType) {
    insert(newStep(type, steps), Math.min(index + 1, steps.length))
    return () => { idField.current?.focus(); idField.current?.select() }
  }
  function duplicate(i: number) {
    insert({ ...steps[i], ID: uniqueID(steps[i].ID + '_copy', steps.map(s => s.ID)) }, i + 1, views[i].file)
    return () => focusRow(i + 1)
  }
  function toggle(i: number) {
    const copy = rows.slice()
    copy[i] = { item: { ...steps[i], Disabled: !steps[i].Disabled }, view: views[i] }
    replace(copy, index)
  }
  function remove(i: number) {
    replace(rows.filter((_, n) => n !== i), i <= index ? Math.max(0, index - 1) : index)
    return () => focusRow(Math.max(0, i - 1))
  }
  function now(action: () => () => void) {
    let focus = () => {}
    flushSync(() => { focus = action() })
    focus()
  }
  function move(from: number, to: number) {
    if (to < 0 || to >= steps.length || from === to) return
    const copy = rows.slice()
    copy.splice(to, 0, ...copy.splice(from, 1))
    replace(copy, to)
    setMoved(`${steps[from].ID || 'Unnamed step'} moved to ${to + 1} of ${steps.length}`)
  }
  const menuProps = {
    // A menu's keys are its own.
    onKeyDown: (event: { stopPropagation: () => void }) => event.stopPropagation(),
    onCloseAutoFocus: (event: Event) => {
      if (!afterMenu.current) return
      event.preventDefault()
      afterMenu.current()
      afterMenu.current = undefined
    },
  }

  const first = issues.findIndex(row => row.length > 0)
  const testableKind = step && (step.Type === StepType.Agent || step.Type === StepType.Command)
  const protectedByApproval = Boolean(step && steps.some(s => s.Type === StepType.Approval && s.Target === step.ID))
  const testReason = !testableKind ? ''
    : step.Disabled ? 'Enable the step and save first'
    : protectedByApproval ? 'Steps protected by an approval cannot be tested'
    : changed || !workflowID ? 'Save changes before testing'
    : ''
  const testDisabled = !active || invalid || Boolean(testReason)
  // Up to 700 px the step list becomes one row above the form, and its divider is hidden. Edit mode
  // puts the list under that row.
  return <div className="flex min-h-0 flex-1 overflow-hidden rounded-xl border border-border bg-card max-[701px]:flex-col" hidden={hidden}>
    <div id="steps" style={{ flexBasis: width + '%' }}
      className="flex min-h-0 min-w-[222px] flex-none flex-col text-[13px] max-[701px]:min-w-0 max-[701px]:basis-auto! max-[701px]:border-b max-[701px]:border-border">
      <div className="flex flex-none items-center gap-1 py-2 pr-2 pl-4 max-[701px]:pl-3.5">
        <div className="min-w-0 flex-1 max-[701px]:hidden">
          <h3 className="text-[13px]">Steps · {steps.length}</h3>
          <small className="block">{arranging ? 'Drag to reorder or use ⌥ ↑ / ↓' : 'Edit to drag, or use ⌥ ↑ / ↓'}</small>
        </div>
        <Select ref={picker} aria-label="Selected step" className="hidden min-w-0 flex-1 max-[701px]:block" value={index}
          onChange={e => select(Number(e.target.value))}>
          {steps.map((item, i) => <option key={i} value={i}>{i + 1}. {item.ID}</option>)}
        </Select>
        <Button variant="ghost" size="icon" className="flex-none aria-pressed:bg-accent aria-pressed:text-accent-foreground"
          aria-label="Edit steps" title="Edit steps" aria-pressed={arranging} onClick={() => setArranging(!arranging)}>
          <Icon name="pencil" size={15} />
        </Button>
        <DropdownMenu open={menu === 'add'} onOpenChange={next => setMenu(next ? 'add' : undefined)}>
          <DropdownMenuTrigger asChild>
            <Button ref={adder} variant="ghost" size="icon" className="flex-none" aria-label="Add step" title="Add step">
              <Icon name="plus" size={16} />
            </Button>
          </DropdownMenuTrigger>
          <DropdownMenuContent align="end" {...menuProps}>
            {types.map(([type, label]) => <DropdownMenuItem key={type} onSelect={() => { afterMenu.current = add(type) }}>{label}</DropdownMenuItem>)}
          </DropdownMenuContent>
        </DropdownMenu>
      </div>
      <ol ref={list} aria-label="Workflow steps"
        className={cn('scroll flex-1 border-t border-border', arranging ? 'max-[701px]:max-h-[160px] max-[701px]:flex-none' : 'max-[701px]:hidden')}>
        {rows.map(({ item, view }, i) => <li key={view.key}
          className={cn('flex items-center border-b border-border pr-2 max-[701px]:last:border-b-0', i === index ? 'bg-muted' : 'hover:bg-foreground/4')}>
          <button data-step draggable={arranging} aria-current={i === index ? 'step' : undefined} tabIndex={i === index ? 0 : -1}
            className={cn('group m-0 min-h-[50px] min-w-0 flex-1 justify-start gap-2 rounded-none px-3 py-1.5 text-left font-normal text-foreground hover:enabled:bg-transparent',
              arranging && 'cursor-grab [-webkit-user-drag:element]', over === i && 'outline-2 -outline-offset-2 outline-primary outline-dashed')}
            onClick={() => select(i)}
            onDragStart={event => {
              if (!arranging) return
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
                const row = event.currentTarget
                flushSync(() => move(i, next))
                row.focus()
              } else {
                select(next)
                list.current?.querySelectorAll<HTMLElement>('[data-step]')[next].focus()
              }
            }}>
            <span className="w-[18px] flex-none text-center font-mono text-xs text-muted-foreground group-aria-[current=step]:text-primary">{i + 1}</span>
            <span className="min-w-0 flex-1">
              <strong className="block truncate text-[13px]" title={item.ID}>{item.ID || 'Unnamed step'}</strong>
              <small className="block group-aria-[current=step]:text-accent-foreground">{tool(item)}{item.Disabled && ' · Disabled'}</small>
              {issues[i].map(reason => <small className="block text-destructive" key={reason}>{reason}</small>)}
            </span>
            {arranging && <span aria-hidden="true" className="flex-none text-muted-foreground">⠿</span>}
          </button>
          <DropdownMenu open={menu === view.key} onOpenChange={next => setMenu(next ? view.key : undefined)}>
            <DropdownMenuTrigger asChild>
              <Button variant="ghost" size="icon" className="size-6 flex-none text-muted-foreground" tabIndex={i === index ? 0 : -1}
                aria-label={'Actions for ' + (item.ID || 'step ' + (i + 1))} title={'Actions for ' + (item.ID || 'step ' + (i + 1))}>
                <Icon name="more" size={15} />
              </Button>
            </DropdownMenuTrigger>
            <DropdownMenuContent align="end" {...menuProps}>
              <DropdownMenuItem onSelect={() => { afterMenu.current = duplicate(i) }}>Duplicate</DropdownMenuItem>
              <DropdownMenuItem onSelect={() => toggle(i)}>{item.Disabled ? 'Enable' : 'Disable'}</DropdownMenuItem>
              <DropdownMenuItem variant="destructive" onSelect={() => { afterMenu.current = remove(i) }}>Delete</DropdownMenuItem>
            </DropdownMenuContent>
          </DropdownMenu>
        </li>)}
      </ol>
      <span className="sr-only" aria-live="polite">{moved}</span>
    </div>
    <Divider panel="steps" label="Resize steps" vertical value={width} min={25} max={45} onChange={setWidth} />
    <div className="flex min-h-0 min-w-0 flex-1 flex-col">
      {first >= 0 && <div role="alert"
        className="flex max-h-[24%] flex-none flex-wrap items-center gap-2 overflow-auto border-b border-border bg-destructive/10 px-5 py-2 text-[13px] text-destructive">
        {/* The edge of other controls is below 3:1 on this tint in the dark theme. */}
        <Button variant="outline" className="border-muted-foreground" onClick={() => select(first)}>Step {first + 1}</Button>{issues[first][0]}
      </div>}
      <section ref={config} className="scroll flex-1 px-5 pb-6 text-[13px]" aria-label="Step configuration">
        {step ? <div key={view.key} className="flex flex-col gap-4">
          <div className="flex flex-wrap items-center gap-2 border-b border-border py-2">
            <div className="step-heading min-w-0 flex-1 basis-40">
              <small className="block">Step {index + 1} of {steps.length} · {tool(step)}</small>
              <StepID id={step.ID} ids={steps.filter((_, i) => i !== index).map(s => s.ID)} field={idField} commit={rename} onTyping={onTyping} />
            </div>
            <div className="flex flex-wrap gap-1.5">
              {testableKind && screenActive && !hidden && (
                <SearchMenu label="Projects" load={loadProjects} empty={emptyProjects}
                  onPick={project => onTestStep({ id: project.id, name: project.name }, step.ID)}
                  trigger={<Button variant="outline" data-test-step disabled={testDisabled}
                    title={testReason || 'Review and test this step'}
                    aria-describedby={testReason ? 'step-test-reason' : undefined}>Test…</Button>} />
              )}
              <Button variant="outline" onClick={() => now(() => duplicate(index))}>Duplicate</Button>
              <Button variant="outline" onClick={() => toggle(index)}>{step.Disabled ? 'Enable' : 'Disable'}</Button>
              <Button variant="destructive" onClick={() => now(() => remove(index))}>Delete</Button>
            </div>
            {testReason && <small id="step-test-reason" className="basis-full text-muted-foreground">{testReason}</small>}
          </div>
          {view.inactive && <small>Only the selected prompt source is saved. The other draft stays available until you close this workflow.</small>}
          {warnings.filter(warning => warning.consumer === step.ID).map((warning, i) =>
            <p className="m-0 rounded-md bg-warning/10 px-3 py-2 text-warning" key={i}>Step {warning.consumer} · {warning.producer}.{warning.output}: {warning.message}</p>)}
          <Fields definition={definition} index={index} step={step} patch={patch} file={view.file} switchSource={switchSource}
            active={active} workflowID={workflowID} />
        </div> : <p>Add a step to start editing.</p>}
      </section>
      {/* A prompt file is read from the project, so a rename cannot reach into it. */}
      <div aria-live="polite">{renamed &&
        <p className="m-0 border-t border-border bg-warning/10 px-5 py-1.5 text-[13px] text-warning">References in prompt files are not changed. Update them by hand.</p>}</div>
      {open && <Divider panel="output-panel" label="Resize output" value={height} min={20} max={55} onChange={setHeight} />}
      <section id="output-panel" aria-label="Step output" style={{ flexBasis: open ? height + '%' : 'auto' }}
        className={cn('flex min-h-0 flex-none flex-col text-[13px]', open ? 'min-h-[90px]' : 'border-t border-border')}>
        <button className="m-0 min-h-[42px] w-full flex-none justify-start gap-2 rounded-none px-5 text-foreground hover:enabled:bg-foreground/4"
          onClick={() => setOpen(!open)} aria-expanded={open} aria-controls="output" aria-keyshortcuts="Meta+j Control+j">
          <Icon name="Command" size={15} />
          <span className="mr-auto flex items-baseline gap-2"><strong>Output</strong><small>Pending</small></span>
          <Icon name={open ? 'down' : 'up'} size={15} />
        </button>
        <div id="output" hidden={!open} className="scroll px-5 pb-4">
          {Object.entries(step?.Outputs ?? {}).map(([name, output]) =>
            <pre className="py-1 text-xs" key={name}>{name} · {output?.Filename} · {output?.Required ? 'Required' : 'Optional'}</pre>)}
          <small>Saving stores this workflow locally. Output is available after execution.</small>
        </div>
      </section>
    </div>
  </div>
}
