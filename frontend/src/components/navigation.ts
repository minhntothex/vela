import { useCallback, useLayoutEffect, useRef, type KeyboardEvent } from 'react'

// The control that was used is often gone when its work is done, and focus falls to the page.
// This names where it goes then. The target may appear, or be enabled, a few renders later. A
// mouse click in WebKit focuses nothing, so there is nothing to move.
export function useFocusNext() {
  const pending = useRef<{ from: Element; target: string }>(undefined)
  // A layout effect: focus moves with the change that removes the control, not after it has been drawn.
  useLayoutEffect(() => {
    const next = pending.current
    if (!next || next.from.isConnected) return
    if (document.activeElement === document.body) {
      const target = document.querySelector<HTMLElement>(next.target)
      if (!target || target.matches(':disabled')) return
      target.focus()
    }
    pending.current = undefined
  })
  return useCallback((target: string, from: Element | null = document.activeElement) => {
    if (from && from !== document.body) pending.current = { from, target }
  }, [])
}

// A button that is disabled while its work runs loses the focus. Call the result with the button
// before the work starts, and it takes the focus again when the work is done and it is still there.
export function useFocusBack(busy: boolean) {
  const button = useRef<Element>(null)
  useLayoutEffect(() => {
    if (busy) return
    if (document.activeElement === document.body && button.current?.isConnected) (button.current as HTMLElement).focus()
    button.current = null
  }, [busy])
  return useCallback((from: Element | null) => { button.current = from }, [])
}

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
