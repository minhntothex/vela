// One rule for what an area shows: a skeleton on the first load, the failure of that load,
// the empty message, or the content, with the failure of a later refresh above it.
import { useCallback, useEffect, useLayoutEffect, useRef, useState, type ReactNode } from 'react'
import { safeBackendReason } from '../features/workflows/safeBackendReason'
import { Notice } from './Notice'
import { Button } from './ui/button'

const focusable = 'button:not(:disabled), a[href], input:not(:disabled), select:not(:disabled), textarea:not(:disabled), summary, [tabindex="0"]'

export interface Load<T> {
  data?: T
  error?: unknown
  loading?: boolean
  refresh: () => void
}

// `read` must keep its identity between renders. `reloadOn` names a window event.
export function useLoad<T>(read: () => Promise<T>, reloadOn?: string): Load<T> {
  const [state, set] = useState<{ data?: T; error?: unknown; loading: boolean }>({ loading: true })
  const [revision, reload] = useState(0)
  const refresh = useCallback(() => reload(n => n + 1), [])
  useEffect(() => {
    let current = true
    if (reloadOn) window.addEventListener(reloadOn, refresh)
    set(previous => ({ ...previous, loading: true }))
    read().then(data => { if (current) set({ data, loading: false }) },
      // What was shown stays.
      (error: unknown) => { if (current) set(previous => ({ data: previous.data, error: error ?? true, loading: false })) })
    return () => {
      current = false
      if (reloadOn) window.removeEventListener(reloadOn, refresh)
    }
  }, [read, revision, reloadOn, refresh])
  return { ...state, refresh }
}

// `name` completes "Could not load". `back` leads out of a page whose record may be gone.
export function LoadFailed({ name, error, loading, refresh, back }: Omit<Load<unknown>, 'data'> & { name: string; back?: ReactNode }) {
  const reason = safeBackendReason(error)
  const box = useRef<HTMLDivElement>(null)
  // The retry button had focus when it was pressed, so focus is owed somewhere when it is done.
  const held = useRef(false)
  const busy = useRef(false)
  useLayoutEffect(() => {
    if (loading) busy.current = true
    else if (busy.current) {
      busy.current = false
      // It failed again. The button may have lost focus while it was disabled.
      if (held.current && document.activeElement === document.body) box.current!.querySelector('button')!.focus()
      held.current = false
    }
  }, [loading])
  // It worked: the button goes, and focus moves to the control nearest to where it was.
  useLayoutEffect(() => () => {
    // The user may have moved on while it was busy.
    const at = document.activeElement
    if (!held.current || (at !== document.body && at !== box.current!.querySelector('button'))) return
    const areas: HTMLElement[] = []
    for (let area = box.current!.parentElement; area; area = area.parentElement) areas.push(area)
    // After the change is drawn, and after a caller that names its own target.
    queueMicrotask(() => {
      if (document.activeElement !== document.body) return
      for (const area of areas.filter(area => area.isConnected)) {
        for (const next of area.querySelectorAll<HTMLElement>(focusable)) {
          // A control that is not displayed takes no focus, so the next one is tried.
          next.focus()
          if (document.activeElement === next) return
        }
      }
    })
  }, [])
  return <div ref={box} className="flex flex-wrap items-center gap-x-3 gap-y-1">
    <Notice>Could not load {name}.{reason && ' ' + reason}</Notice>
    <Button type="button" variant="outline" disabled={loading} aria-busy={loading || undefined} onClick={event => {
      held.current = document.activeElement === event.currentTarget
      refresh()
    }}>Try again</Button>
    {back}
  </div>
}

export function LoadState<T>({ query, name, skeleton, empty, back, children }: {
  query: Load<T>
  name: string
  skeleton: ReactNode
  // The message for loaded data with nothing in it, or false.
  empty?: (data: T) => ReactNode
  back?: ReactNode
  children: (data: T) => ReactNode
}) {
  const { data, error } = query
  const failed = error !== undefined && <LoadFailed {...query} name={name} back={back} />
  if (data === undefined) return failed || skeleton
  const nothing = empty?.(data)
  return <>
    {failed}
    {nothing ? <p className="m-0 border-b border-border px-1 py-3.5 text-muted-foreground">{nothing}</p> : children(data)}
  </>
}
