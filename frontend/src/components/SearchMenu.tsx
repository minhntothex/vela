import { Popover } from 'radix-ui'
import { useRef, useState, type KeyboardEvent, type ReactElement, type ReactNode } from 'react'
import { cn } from '../lib/utils'
import { Input } from './ui/input'
import { surface, useDialogContainer } from './ui/popup'

// A menu with a search field above its list. A dropdown menu cannot hold a field: it takes the
// keys for itself. `label` names the popup and its field.
export function SearchMenu({ trigger, label, items, onPick }: {
  trigger: ReactElement
  label: string
  items: { id: string; name: string; icon?: ReactNode }[]
  onPick: (id: string) => void
}) {
  const [open, setOpen] = useState(false)
  const [query, setQuery] = useState('')
  const opener = useRef<HTMLButtonElement>(null)
  const [container, anchor] = useDialogContainer()
  const shown = items.filter(item => item.name.toLowerCase().includes(query.trim().toLowerCase()))

  function change(next: boolean) {
    setOpen(next)
    if (!next) setQuery('')
  }
  function pick(id: string) {
    change(false)
    // Before the action, so that a dialog it opens returns focus here.
    opener.current?.focus()
    onPick(id)
  }
  function move(event: KeyboardEvent<HTMLDivElement>) {
    if (event.key !== 'ArrowDown' && event.key !== 'ArrowUp') return
    event.preventDefault()
    const stops = [...event.currentTarget.querySelectorAll<HTMLElement>('input, li button')]
    const at = stops.indexOf(document.activeElement as HTMLElement)
    stops[(at + (event.key === 'ArrowDown' ? 1 : stops.length - 1)) % stops.length]?.focus()
  }

  return <Popover.Root open={open} onOpenChange={change}>
    <Popover.Trigger asChild ref={opener}>{trigger}</Popover.Trigger>
    <span hidden ref={anchor} />
    <Popover.Portal container={container}>
      <Popover.Content aria-label={label} sideOffset={4} collisionPadding={8} onKeyDown={move}
        className={cn(surface, 'flex max-h-(--radix-popover-content-available-height) w-64 max-w-(--radix-popover-content-available-width) flex-col gap-1 p-1')}>
        <Input type="search" aria-label={'Search ' + label.toLowerCase()} value={query} onChange={event => setQuery(event.target.value)}
          onKeyDown={event => { if (event.key === 'Enter' && shown.length) { event.preventDefault(); pick(shown[0].id) } }} />
        <ul className="scroll">
          {shown.map(item => <li key={item.id}>
            <button type="button" className="m-0 w-full justify-start gap-2 rounded-sm px-2 py-1.5 text-left font-normal text-foreground" onClick={() => pick(item.id)}>
              {item.icon}<span className="min-w-0 truncate" title={item.name}>{item.name}</span>
            </button>
          </li>)}
        </ul>
        {!shown.length && <p className="m-0 px-2 py-1.5 text-muted-foreground">No matches.</p>}
      </Popover.Content>
    </Popover.Portal>
  </Popover.Root>
}
