import type { KeyboardEvent } from 'react'

export function moveSelection(event: KeyboardEvent, index: number, count: number) {
  const destinations: Record<string, number> = {
    ArrowDown: (index + 1) % count,
    ArrowUp: (index + count - 1) % count,
    Home: 0,
    End: count - 1,
  }
  if (!Object.hasOwn(destinations, event.key)) return
  event.preventDefault()
  return destinations[event.key]
}
