import { useLayoutEffect, useRef, useState } from 'react'
import { Icon } from '../../components/Icon'
import { sampleLine, type Attempt, type Stage } from './fixtures'

const rowHeight = 24
const overscan = 6

export function AttemptLog({ step, attempt }: { step: Stage; attempt: Attempt }) {
  const viewport = useRef<HTMLDivElement>(null)
  const [height, setHeight] = useState(288)
  const [top, setTop] = useState(0)
  const [follow, setFollow] = useState(true)
  const count = attempt.lines
  const bottom = Math.max(0, count * rowHeight - height)
  const offset = follow ? bottom : Math.min(top, bottom)
  const first = Math.floor(offset / rowHeight)
  const last = Math.min(count, Math.ceil((offset + height) / rowHeight))
  const start = Math.max(0, first - overscan)
  const end = Math.min(count, last + overscan)

  useLayoutEffect(() => {
    const el = viewport.current!
    function measure() {
      if (el.clientHeight) setHeight(el.clientHeight)
    }
    measure()
    if (typeof ResizeObserver === 'undefined') return
    const observer = new ResizeObserver(measure)
    observer.observe(el)
    return () => observer.disconnect()
  }, [])

  useLayoutEffect(() => {
    const el = viewport.current
    if (!el) return
    if (follow || el.scrollTop > bottom) el.scrollTop = offset
  }, [bottom, follow, offset])

  function move(value: number) {
    const next = Math.max(0, Math.min(bottom, value))
    if (viewport.current) viewport.current.scrollTop = next
    setTop(next)
    setFollow(next >= bottom - 1)
  }

  return <div className="em-log">
    <div className="em-toolbar">
      <strong>Logs</strong>
      <small>
        {count
          ? `${(first + 1).toLocaleString('en-US')}–${last.toLocaleString('en-US')} of ${count.toLocaleString('en-US')}`
          : '0 of 0'}
      </small>
      <button type="button" aria-pressed={follow} onClick={() => {
        if (follow) {
          setTop(offset)
          setFollow(false)
        } else move(bottom)
      }}><Icon name="down" size={14} />Follow tail</button>
    </div>
    <div className="em-viewport" role="region" ref={viewport} tabIndex={0}
      aria-label="Attempt logs" onScroll={event => {
        const value = Math.max(0, Math.min(bottom, event.currentTarget.scrollTop))
        if (value === offset) return
        setTop(value)
        setFollow(value >= bottom - 1)
      }} onKeyDown={event => {
        const keys = new Map([
          ['Home', 0], ['End', bottom], ['PageUp', offset - height], ['PageDown', offset + height],
          ['ArrowUp', offset - rowHeight], ['ArrowDown', offset + rowHeight],
        ])
        const next = keys.get(event.key)
        if (next === undefined || event.shiftKey || event.altKey || event.metaKey || event.ctrlKey) return
        event.preventDefault()
        move(next)
      }}>
      {count ? <div role="list" aria-label="Log lines" style={{ height: count * rowHeight }}>
        <div className="em-slice" style={{ transform: 'translateY(' + start * rowHeight + 'px)' }}>
          {Array.from({ length: end - start }, (_, i) => {
            const index = start + i
            const row = sampleLine(step, attempt, index)
            return <div key={index} className="em-line" role="listitem" style={{ height: rowHeight }}
              aria-posinset={index + 1} aria-setsize={count} data-stream={row.stream}>
              <span>{index + 1}</span><time>{row.time}</time><b>{row.stream}</b>{row.text}
            </div>
          })}
        </div>
      </div> : <p className="em-log-empty">No log lines yet.</p>}
    </div>
  </div>
}
