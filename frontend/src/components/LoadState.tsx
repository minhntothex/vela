// One rule for what an area shows: a skeleton on the first load, the failure of that load,
// the empty message, or the content, with the failure of a later refresh above it.
import { useCallback, useEffect, useState, type ReactNode } from 'react'
import { safeBackendReason } from '../features/workflows/safeBackendReason'
import { Notice } from './Notice'
import { Button } from './ui/button'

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
  return <div className="flex flex-wrap items-center gap-x-3 gap-y-1">
    <Notice>Could not load {name}.{reason && ' ' + reason}</Notice>
    <Button type="button" variant="outline" disabled={loading} aria-busy={loading || undefined} onClick={refresh}>Try again</Button>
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
