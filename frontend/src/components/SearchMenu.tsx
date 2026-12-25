import { Popover } from 'radix-ui'
import { useRef, useState, type KeyboardEvent, type ReactElement, type ReactNode } from 'react'
import { cn } from '../lib/utils'
import { LoadState, useLoad } from './LoadState'
import { Skeleton } from './Skeleton'
import { Input } from './ui/input'
import { surface, useDialogContainer } from './ui/popup'

export interface Choice {
  id: string
  name: string
  // A second line that tells apart two with the same name.
  detail?: string
  icon?: ReactNode
}

interface Choices<T> {
  label: string
  // Read each time the menu opens. It must keep its identity between renders.
  load: () => Promise<T[]>
  // What the menu says when there is nothing to pick.
  empty: ReactNode
}

function List<T extends Choice>({ label, load, empty, pick }: Choices<T> & { pick: (item: T) => void }) {
  const items = useLoad(load)
  const [query, setQuery] = useState('')
  const has = (text?: string) => !!text?.toLowerCase().includes(query.trim().toLowerCase())
  // The second line is searched only when no name matches, so that Enter keeps picking by name.
  const named = items.data?.filter(item => has(item.name)) ?? []
  const shown = named.length ? named : items.data?.filter(item => has(item.detail)) ?? []
  return <>
    <Input type="search" className="focus-visible:-outline-offset-1" aria-label={'Search ' + label.toLowerCase()} value={query} onChange={event => setQuery(event.target.value)}
      onKeyDown={event => { if (event.key === 'Enter' && shown.length) { event.preventDefault(); pick(shown[0]) } }} />
    <div className="scroll">
      <LoadState query={items} name={label.toLowerCase()} skeleton={<Skeleton />} empty={data => !data.length && empty}>
        {() => shown.length ? <ul>
          {shown.map(item => <li key={item.id}>
            <button type="button" className="m-0 w-full justify-start gap-2 rounded-md px-2 py-1.5 text-left font-normal text-foreground" onClick={() => pick(item)}>
              {item.icon}<span className="min-w-0 flex-1">
                <span className="block truncate" title={item.name}>{item.name}</span>
                {item.detail && <small className="block wrap-anywhere">{item.detail}</small>}
              </span>
            </button>
          </li>)}
        </ul> : <p className="m-0 px-2 py-1.5 text-muted-foreground">No matches.</p>}
      </LoadState>
    </div>
  </>
}

// A menu with a search field above its list. A dropdown menu cannot hold a field: it takes the
// keys for itself. `label` names the popup and its field.
export function SearchMenu<T extends Choice>({ trigger, onPick, ...choices }: Choices<T> & {
  trigger: ReactElement
  onPick: (item: T) => void
}) {
  const [open, setOpen] = useState(false)
  const opener = useRef<HTMLButtonElement>(null)
  const [container, anchor] = useDialogContainer()

  function pick(item: T) {
    setOpen(false)
    // Before the action, so that a dialog it opens returns focus here.
    opener.current?.focus()
    onPick(item)
  }
  function move(event: KeyboardEvent<HTMLDivElement>) {
    if (event.key !== 'ArrowDown' && event.key !== 'ArrowUp') return
    event.preventDefault()
    const stops = [...event.currentTarget.querySelectorAll<HTMLElement>('input, li button')]
    const at = stops.indexOf(document.activeElement as HTMLElement)
    stops[(at + (event.key === 'ArrowDown' ? 1 : stops.length - 1)) % stops.length]?.focus()
  }

  return <Popover.Root open={open} onOpenChange={setOpen}>
    <Popover.Trigger asChild ref={opener}>{trigger}</Popover.Trigger>
    <span hidden ref={anchor} />
    <Popover.Portal container={container}>
      <Popover.Content data-slot="search-menu" aria-label={choices.label} sideOffset={4} collisionPadding={8} onKeyDown={move}
        className={cn(surface, 'flex max-h-(--radix-popover-content-available-height) w-64 max-w-(--radix-popover-content-available-width) flex-col gap-1 p-1')}>
        <List {...choices} pick={pick} />
      </Popover.Content>
    </Popover.Portal>
  </Popover.Root>
}
