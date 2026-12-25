import { useRef } from 'react'
import { cn } from '@/lib/utils'

interface DividerProps {
  panel: string
  label: string
  vertical?: boolean
  value: number
  min: number
  max: number
  onChange: (size: number) => void
}

// A hairline with a grip that shows on hover and focus. `before` is the pointer target,
// 11px across the line; `after` is the grip.
const line = 'divider relative z-1 flex-none touch-none select-none bg-border before:absolute '
  + 'after:pointer-events-none after:absolute after:top-1/2 after:left-1/2 after:-translate-1/2 after:rounded-full after:bg-muted-foreground after:opacity-0 '
  + 'hover:after:opacity-100 focus-visible:bg-ring focus-visible:outline-1 focus-visible:outline-offset-0 focus-visible:outline-ring focus-visible:after:bg-ring focus-visible:after:opacity-100'

// The list grows to the right. Output grows up from the bottom.
export function Divider({ panel, label, vertical = false, value, min, max, onChange }: DividerProps) {
  const drag = useRef<{ start: number; size: number; extent: number } | null>(null)
  const change = (n: number) => onChange(Math.max(min, Math.min(max, Math.round(n))))
  return <div role="separator" tabIndex={0} aria-controls={panel}
    className={cn(line, vertical
      // In a narrow window the list is a select, with nothing beside it to resize.
      ? 'w-px cursor-col-resize before:inset-y-0 before:-inset-x-[5px] after:h-7 after:w-[5px] max-[701px]:hidden'
      : 'h-px cursor-row-resize before:inset-x-0 before:-inset-y-[5px] after:h-[5px] after:w-7')}
    aria-label={label} aria-orientation={vertical ? 'vertical' : 'horizontal'}
    aria-valuenow={value} aria-valuemin={min} aria-valuemax={max} aria-valuetext={value + '%'}
    onKeyDown={event => {
      const grow = vertical ? 'ArrowRight' : 'ArrowUp'
      const shrink = vertical ? 'ArrowLeft' : 'ArrowDown'
      if (![grow, shrink, 'Home', 'End'].includes(event.key)) return
      event.preventDefault()
      if (event.key === 'Home') change(min)
      else if (event.key === 'End') change(max)
      else change(value + (event.key === grow ? 2 : -2))
    }}
    onPointerDown={event => {
      const el = event.currentTarget
      if (event.button !== 0 || !el.parentElement) return
      const { width, height } = el.parentElement.getBoundingClientRect()
      el.setPointerCapture(event.pointerId)
      drag.current = { start: vertical ? event.clientX : event.clientY, size: value, extent: vertical ? width : height }
    }}
    onPointerMove={event => {
      const state = drag.current
      if (!state || !event.currentTarget.hasPointerCapture(event.pointerId)) return
      const delta = vertical ? event.clientX - state.start : state.start - event.clientY
      change(state.size + 100 * delta / state.extent)
    }}
    onLostPointerCapture={() => { drag.current = null }}
  />
}
