import { useRef } from 'react'

interface DividerProps {
  panel: string
  label: string
  vertical?: boolean
  value: number
  min: number
  max: number
  onChange: (size: number) => void
}

// The list grows to the right. Output grows up from the bottom.
export function Divider({ panel, label, vertical = false, value, min, max, onChange }: DividerProps) {
  const drag = useRef<{ start: number; size: number; extent: number } | null>(null)
  const change = (n: number) => onChange(Math.max(min, Math.min(max, Math.round(n))))
  return <div className="divider" role="separator" tabIndex={0} aria-controls={panel}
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
