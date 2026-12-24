import { useEffect, useLayoutEffect, useRef, useState } from 'react'
import type { FileSaveResult } from '../../bindings/github.com/minhntothex/vela/internal/app/models'
import type { LogEntry } from '../../bindings/github.com/minhntothex/vela/internal/artifacts/models'
import { Icon } from '../../components/Icon'
import { LoadFailed } from '../../components/LoadState'
import { saveReason } from '../workflows/safeBackendReason'
import { useFocusNext } from '../../components/navigation'
import { Notice } from '../../components/Notice'
import { Skeleton } from '../../components/Skeleton'
import { Button } from '../../components/ui/button'
import { Select } from '../../components/ui/select'
import { formatBytes, formatTimestamp } from './liveState'

const rowHeight = 24
const overscan = 6

export interface LiveLogProps {
  entries: LogEntry[]
  loading: boolean
  loadingOlder: boolean
  hasOlder: boolean
  truncated?: boolean
  // The last read that failed; `loading` marks a retry under way.
  failure?: { name: string; error: unknown; loading?: boolean; refresh: () => void }
  query: string
  stream: string
  onQueryChange: (value: string) => void
  onStreamChange: (value: string) => void
  onLoadOlder: () => void
  onExport: (format: 'text' | 'jsonl') => Promise<FileSaveResult | null>
  prependedCount: number
  prependedVersion: number
}

async function copyText(text: string): Promise<boolean> {
  try {
    if (navigator.clipboard?.writeText) {
      await navigator.clipboard.writeText(text)
      return true
    }
  } catch {
    // Silent: the caller says that the clipboard is unavailable.
  }
  return false
}

export function LiveLog({
  entries,
  loading,
  loadingOlder,
  hasOlder,
  truncated,
  failure,
  query,
  stream,
  onQueryChange,
  onStreamChange,
  onLoadOlder,
  onExport,
  prependedCount,
  prependedVersion,
}: LiveLogProps) {
  const viewport = useRef<HTMLDivElement>(null)
  const [height, setHeight] = useState(288)
  const [top, setTop] = useState(0)
  const [follow, setFollow] = useState(true)
  const [copied, setCopied] = useState(false)
  const [exporting, setExporting] = useState(false)
  const [savedExport, setSavedExport] = useState<FileSaveResult | null>(null)
  const [exportError, setExportError] = useState('')
  const focusNext = useFocusNext()
  const lastPrependedVersion = useRef(prependedVersion)

  useEffect(() => {
    setSavedExport(null)
    setExportError('')
  }, [query, stream])

  const count = entries.length
  const bottom = Math.max(0, count * rowHeight - height)
  const offset = follow ? bottom : Math.min(top, bottom)
  const first = Math.floor(offset / rowHeight)
  const last = Math.min(count, Math.ceil((offset + height) / rowHeight))
  const start = Math.max(0, first - overscan)
  const end = Math.min(count, last + overscan)

  useLayoutEffect(() => {
    const el = viewport.current
    if (!el) return
    function measure() {
      if (el && el.clientHeight) setHeight(el.clientHeight)
    }
    measure()
    if (typeof ResizeObserver === 'undefined') return
    const observer = new ResizeObserver(measure)
    observer.observe(el)
    return () => observer.disconnect()
  }, [])

  // Preserve viewport position when older lines are prepended above the current scroll offset.
  useLayoutEffect(() => {
    if (prependedVersion === lastPrependedVersion.current) return
    lastPrependedVersion.current = prependedVersion
    if (prependedCount <= 0 || follow) return
    const shifted = Math.min(bottom, top + prependedCount * rowHeight)
    if (viewport.current) viewport.current.scrollTop = shifted
    setTop(shifted)
  }, [bottom, follow, prependedCount, prependedVersion, top])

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

  async function handleCopy() {
    const text = entries.map(item => `${formatTimestamp(item.timestamp)} [${item.stream}] ${item.text}`).join('\n')
    const ok = await copyText(text)
    setExportError(ok ? '' : 'Clipboard unavailable.')
    if (ok) {
      setCopied(true)
      window.setTimeout(() => setCopied(false), 1800)
    }
  }

  async function handleExport(format: 'text' | 'jsonl') {
    setExporting(true)
    setExportError('')
    setSavedExport(null)
    try {
      const result = await onExport(format)
      if (!result) return
      if (result.cancelled) {
        setSavedExport(result)
      } else if (result.saved) {
        setSavedExport(result)
      }
    } catch (err) {
      setExportError(['Unable to save exported logs.', saveReason(err)].filter(Boolean).join(' '))
    } finally {
      setExporting(false)
    }
  }

  // Dark in both themes: `dark` gives every token inside its dark value.
  return <div className="em-log dark flex min-h-[192px] flex-[1_0_192px] flex-col overflow-hidden rounded-md bg-muted text-foreground">
    {/* Narrow, the toolbar has 4px of padding: a ring further out would be cut off. */}
    <div className="em-toolbar em-log-controls max-[701px]:[&_button]:px-2 max-[701px]:[&_button:focus-visible]:outline-offset-1">
      <label className="flex h-8 min-w-[140px] flex-[1_1_180px] items-center gap-1.5 rounded-md border border-input bg-card px-2 text-muted-foreground focus-within:outline-2 focus-within:outline-ring max-[701px]:min-w-16 max-[701px]:flex-[1_1_64px]">
        <Icon name="search" size={14} />
        <input
          type="search"
          className="min-w-0 flex-1 text-xs text-foreground focus-visible:outline-none"
          aria-label="Search logs"
          placeholder="Search log lines"
          value={query}
          onChange={e => onQueryChange(e.target.value)}
        />
      </label>
      <Select
        className="h-8 min-h-0 w-auto rounded-md py-0 text-xs"
        aria-label="Filter stream"
        value={stream}
        onChange={e => onStreamChange(e.target.value)}
      >
        <option value="">All streams</option>
        <option value="stdout">stdout</option>
        <option value="stderr">stderr</option>
        <option value="system">system</option>
      </Select>
      {/* Narrow, the controls keep one row, so that six log lines stay in view. */}
      <small className="max-[701px]:sr-only">
        {count
          ? `${(first + 1).toLocaleString('en-US')}–${last.toLocaleString('en-US')} of ${count.toLocaleString('en-US')}`
          : loading || failure ? '' : '0 of 0'}
      </small>
      {hasOlder && <Button type="button" variant="outline" disabled={loadingOlder} aria-busy={loadingOlder || undefined}
        onClick={() => { focusNext('.em-log .em-viewport'); onLoadOlder() }}>
        Load older
      </Button>}
      <Button type="button" variant="outline" disabled={!count} onClick={handleCopy}>
        {copied ? 'Copied' : 'Copy'}
      </Button>
      <Button type="button" variant="outline" data-export disabled={exporting} aria-busy={exporting || undefined} onClick={() => handleExport('text')}>
        Export
      </Button>
      <Button type="button" variant="outline" aria-pressed={follow}
        className="gap-1 aria-pressed:border-primary aria-pressed:bg-muted aria-pressed:hover:enabled:bg-muted"
        onClick={() => {
          if (follow) {
            setTop(offset)
            setFollow(false)
          } else move(bottom)
        }}><Icon name="down" size={14} />Follow tail</Button>
    </div>

    {failure && <div className="flex-none px-3 py-1"><LoadFailed {...failure} /></div>}
    {exportError && <Notice className="flex-none px-3">{exportError}</Notice>}
    {truncated && <div className="em-inline-note" role="status">
      Scan limit reached for this page. Use Load older to search earlier log records.
    </div>}

    {savedExport && <div className="em-export-bar" role="status">
      <span>
        {savedExport.cancelled
          ? 'Log export cancelled.'
          : `Saved ${savedExport.filename} (${(savedExport.lineCount ?? 0).toLocaleString('en-US')} lines · ${formatBytes(savedExport.bytes)}${savedExport.truncated ? ' · truncated to size limit' : ''})`}
      </span>
      {savedExport.saved && savedExport.path && <small className="font-mono">{savedExport.path}</small>}
      <Button type="button" variant="outline" onClick={() => { focusNext('.em-log [data-export]'); setSavedExport(null) }}>Dismiss</Button>
    </div>}

    <div className="em-viewport" role="region" ref={viewport} tabIndex={0}
      aria-label="Attempt logs" onScroll={event => {
        // A viewport that just grew scrolls before its new height is measured. That is not the reader.
        const end = Math.max(0, count * rowHeight - (event.currentTarget.clientHeight || height))
        const value = Math.max(0, Math.min(end, event.currentTarget.scrollTop))
        if (value === offset) return
        setTop(value)
        setFollow(value >= end - 1)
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
            const row = entries[index]
            return <div key={row.offset} className="em-line" role="listitem" style={{ height: rowHeight }}
              aria-posinset={index + 1} aria-setsize={count} data-stream={row.stream}>
              <span>{row.seq || index + 1}</span>
              <time>{formatTimestamp(row.timestamp)}</time>
              <b>{row.stream}</b>
              {row.text}
            </div>
          })}
        </div>
      </div> : failure ? null : loading ? <div className="px-3 py-3"><Skeleton shape="lines" count={6} /></div>
        : <p className="m-0 px-3 py-4 text-muted-foreground">
          {query.trim() || stream ? 'No matching log lines.' : 'No log lines yet.'}
        </p>}
    </div>
  </div>
}
