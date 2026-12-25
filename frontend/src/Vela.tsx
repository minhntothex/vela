import { useCallback, useEffect, useRef, useState } from 'react'
import * as wailsRuntime from '@wailsio/runtime'
import mochi from '../../build/appicon.png'
import version from '../../build/version.txt?raw'
import type { Info } from './bindings/github.com/minhntothex/vela/internal/desktop/models'
import { Icon } from './components/Icon'
import { moveSelection, useFocusNext } from './components/navigation'
import { PageHeader } from './components/PageHeader'
import { Button } from './components/ui/button'
import { stateMarks } from './components/ui/state-mark'
import { Workflows } from './features/workflows/Workflows'
import { LiveMonitor } from './features/monitor/LiveMonitor'
import { ComparePage } from './features/compare/ComparePage'
import { ReviewPage } from './features/review/ReviewPage'
import { Screens, type HistoryPreset } from './features/Screens'
import { useAppearance } from './features/Settings'
import { EXECUTIONS_UPDATED_EVENT, type DesktopNotification } from './features/executions/runFormat'
import { cn } from './lib/utils'
import { go, parseRoute, screens, useRoute, useRouteFocus, type Screen } from './route'

// The version follows the wordmark. A longer one goes without the prefix.
const release = version.trim().length > 5 ? version.trim() : 'v' + version.trim()

function unwrapEventData(event: unknown): unknown {
  const data = (event as { data?: unknown } | null)?.data
  return Array.isArray(data) ? data[0] : data
}

function openRun(runId: string) {
  const id = runId.trim()
  if (id) go('Executions', id)
}

// The title already says the state in words; the sign and color go with it.
const TOASTS: Record<string, string> = { awaiting_approval: 'Awaiting', agent_question: 'Awaiting', loop_limit: 'Paused', usage_limit: 'Paused', failed: 'Failed', completed: 'Completed' }

function Connection({ info }: { info: PromiseLike<Info> }) {
  const [status, setStatus] = useState('Connecting to desktop…')
  useEffect(() => {
    let active = true
    info.then(
      ({ platform, architecture }) => {
        if (active) setStatus(`Desktop connected · ${platform}/${architecture}`)
      },
      () => {
        if (active) setStatus('Desktop unavailable')
      },
    )
    return () => { active = false }
  }, [info])

  return <span role="status" title={status}
    // In the rail only the dot is drawn, so its shape says it too: filled is connected, a ring is not.
    className={cn('px-[9px] text-xs text-muted-foreground before:flex-none rail:justify-center rail:px-0', status.startsWith('Desktop connected')
      ? 'connected before:bg-success' : 'before:border before:border-current before:bg-transparent')}>
    <span className="rail:sr-only">{status}</span>
  </span>
}

export function Vela({ info }: { info: PromiseLike<Info> }) {
  const route = useRoute()
  const { screen } = route
  const runId = screen === 'Executions' ? route.id : undefined
  const prevReviewRef = useRef<string | undefined>(undefined)
  const returnedFromReview = !route.review && runId && prevReviewRef.current === runId ? runId : undefined
  useEffect(() => { prevReviewRef.current = route.review }, [route.review])
  const [historyPreset, setHistoryPreset] = useState<HistoryPreset>({})
  const [notifications, setNotifications] = useState<DesktopNotification[]>([])
  const [theme, choose] = useAppearance()
  const [compact, setCompact] = useState(false)
  const focusNext = useFocusNext()
  useRouteFocus(route)

  // The address of an unsaved workflow, while there is one.
  const unsaved = useRef<string>(undefined)
  const navigate = useCallback((next: Screen) => {
    if (next === 'Executions') setHistoryPreset({})
    // From another screen an unsaved workflow is returned to. From the editor itself the list is
    // meant, which asks first.
    const back = next === 'Workflows' && parseRoute(window.location.hash).screen !== 'Workflows'
    go(next, back ? unsaved.current : undefined)
  }, [])

  const openHistory = useCallback((preset: HistoryPreset = {}) => {
    setHistoryPreset(preset)
    go('Executions')
  }, [])

  const dismissNotification = useCallback((id: string) => {
    setNotifications(prev => prev.filter(item => item.id !== id))
  }, [])

  useEffect(() => {
    function shortcut(event: KeyboardEvent) {
      if (!(event.metaKey || event.ctrlKey) || event.altKey || event.shiftKey) return
      if (event.key.toLowerCase() === 'b') {
        // Ctrl+B in a field moves the cursor back on macOS. Below 1000 px the sidebar cannot change.
        const typing = !event.metaKey && (event.target as Element).closest?.('input, textarea, [contenteditable]')
        if (event.defaultPrevented || typing || window.matchMedia?.('(max-width: 1000px)').matches) return
        event.preventDefault()
        if (!event.repeat) setCompact(value => !value)
      } else if (/^[1-6]$/.test(event.key)) {
        event.preventDefault()
        navigate(screens[Number(event.key) - 1])
      }
    }
    window.addEventListener('keydown', shortcut)
    return () => window.removeEventListener('keydown', shortcut)
  }, [navigate])

  useEffect(() => {
    if (!('Events' in wailsRuntime) || !wailsRuntime.Events?.On) return
    const onEvent = wailsRuntime.Events.On
    let refreshTimer: ReturnType<typeof setTimeout> | undefined
    function scheduleRefresh() {
      if (refreshTimer !== undefined) return
      refreshTimer = setTimeout(() => {
        refreshTimer = undefined
        window.dispatchEvent(new Event(EXECUTIONS_UPDATED_EVENT))
      }, 150)
    }

    const offBatch = onEvent('vela:execution:batch', event => {
      const payload = unwrapEventData(event) as { events?: unknown[]; gap?: boolean } | undefined
      if (!payload) return
      const hasRunEvents = Array.isArray(payload.events) && payload.events.length > 0
      if (hasRunEvents || payload.gap === true) {
        scheduleRefresh()
      }
    })
    const offNotify = onEvent('vela:notification', event => {
      const payload = unwrapEventData(event) as Partial<DesktopNotification> | undefined
      if (!payload || typeof payload.runId !== 'string' || !payload.runId.trim()) return
      const note: DesktopNotification = {
        id: typeof payload.id === 'string' && payload.id ? payload.id : `${payload.runId}:${Date.now()}`,
        runId: payload.runId.trim(),
        stepId: typeof payload.stepId === 'string' ? payload.stepId : undefined,
        kind: typeof payload.kind === 'string' ? payload.kind : 'info',
        title: typeof payload.title === 'string' && payload.title ? payload.title : 'Execution update',
        body: typeof payload.body === 'string' ? payload.body : '',
        sequence: typeof payload.sequence === 'number' ? payload.sequence : 0,
      }
      setNotifications(prev => {
        const deduped = prev.filter(item => item.id !== note.id)
        return [note, ...deduped].slice(0, 4)
      })
      scheduleRefresh()
    })
    const offNavigate = onEvent('vela:navigate:run', event => {
      const payload = unwrapEventData(event) as { runId?: unknown } | string | undefined
      const id = typeof payload === 'string' ? payload : typeof payload?.runId === 'string' ? payload.runId : ''
      if (id) openRun(id)
    })
    return () => {
      if (refreshTimer !== undefined) clearTimeout(refreshTimer)
      offBatch()
      offNotify()
      offNavigate()
    }
  }, [])

  const toggleLabel = compact ? 'Expand sidebar' : 'Collapse sidebar'

  return <main data-theme={theme} className={cn('relative grid h-full grid-cols-[var(--rail)_minmax(0,1fr)] grid-rows-[minmax(0,1fr)_auto] overflow-hidden bg-background text-foreground [--rail:196px] rail:[--rail:52px]', compact && 'compact')}>
    {/* Above the page, and not scrolling, so that the names beside the rail are not cut off. */}
    <aside id="sidebar" className="relative z-20 row-span-2 flex min-h-0 flex-col border-r border-border bg-sidebar px-2 py-3">
      <div className="brand mb-6 flex h-[30px] flex-none items-center gap-1.5 px-1.5 rail:justify-center rail:px-0">
        <img src={mochi} width="28" height="28" alt="" />
        {/* The word stays for readers and tests; the drawing covers it. */}
        <h1 className="relative h-[30px] w-16 text-base leading-[30px] rail:sr-only">
          <span className="opacity-0">Vela</span>
          <svg className="absolute inset-0 m-auto h-[26px] w-16 text-foreground" viewBox="0 0 100 40" fill="none"
            stroke="currentColor" strokeWidth="5.6" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
            <path d="M4 7C6 16 10 27 14 33Q16 36 18 32C21 25 25 12 30 5M30 25C36 26 50 23 46 17C42 11 29 16 30 26C31 35 42 36 49 30M55 25C61 19 68 4 62 4C56 4 51 34 59 34Q62 34 65 31M88 18C83 10 70 16 70 27C70 38 84 35 88 21M89 16C87 27 87 36 95 32" />
          </svg>
        </h1>
        {/* Beside the heading, not in it: the heading reads "Vela" alone. */}
        <span className="min-w-0 truncate text-xs text-muted-foreground rail:hidden">{release}</span>
      </div>
      <nav className="flex flex-col gap-0.5" aria-label="Main navigation">
        {screens.map((name, index) => <button key={name}
          className="relative m-0 h-[34px] w-full justify-start gap-2.5 rounded-md border border-transparent px-2.5 text-[13px] text-muted-foreground hover:bg-foreground/8 hover:text-foreground focus-visible:outline-offset-1 aria-[current=page]:text-foreground aria-[current=page]:border-border aria-[current=page]:bg-card aria-[current=page]:[&_svg]:text-primary rail:justify-center rail:px-0 tip:pointer-events-none tip:absolute tip:left-[calc(100%+6px)] tip:rounded-sm tip:bg-foreground tip:px-2 tip:py-1 tip:text-xs tip:whitespace-nowrap tip:text-background tip:content-[attr(aria-label)]"
          aria-label={name} aria-current={screen === name ? 'page' : undefined} aria-keyshortcuts={'Meta+' + (index + 1)}
          onClick={() => navigate(name)}
          onKeyDown={event => {
            const next = moveSelection(event, index, screens.length)
            if (next === undefined) return
            event.currentTarget.parentElement?.querySelectorAll('button')[next].focus()
            navigate(screens[next])
          }}>
          {/* The native hint sits on the name, which the rail hides: there the drawn name is enough. */}
          <Icon name={name} size={16} /><span className="flex flex-1 items-center self-stretch rail:hidden" title={name + '  ⌘' + (index + 1)}>{name}</span>
        </button>)}
      </nav>
      {/* A footer element: the launch profile waits for `main footer .connected`. */}
      <footer className="mt-auto flex flex-col gap-2 pt-2">
        {/* In the sidebar, so that it never lies over a page title. Below 1000 px the rail is fixed. */}
        <Button variant="ghost" size="icon" className="self-start text-muted-foreground narrow:hidden rail:self-center"
          onClick={() => setCompact(!compact)} aria-label={toggleLabel} title={toggleLabel + ' (⌘B / Ctrl+B)'}
          aria-expanded={!compact} aria-controls="sidebar" aria-keyshortcuts="Meta+B Control+B">
          <Icon name="panel" />
        </Button>
        <Connection info={info} />
      </footer>
    </aside>
    <div className="flex min-h-0 min-w-0 flex-col overflow-hidden">
      {/* Stays mounted, so that an unsaved workflow survives a visit to another screen. */}
      <Workflows active={screen === 'Workflows'} onOpenRun={openRun} unsaved={unsaved} />
      {route.compare ? (
        <ComparePage key={route.compare.join('..')} earlier={route.compare[0]} later={route.compare[1]} />
      ) : route.review ? (
        <ReviewPage key={route.review} runId={route.review} />
      ) : runId ? (
        <LiveMonitor key={runId} runId={runId} initialWorktreeOpen={returnedFromReview === runId} onBack={() => go('Executions')} onOpenRun={openRun} />
      ) : screen !== 'Workflows' && <>
        <PageHeader>
          <h2>{screen}</h2>
          {screen === 'Overview' && <Button onClick={() => navigate('Workflows')}>Open workflow</Button>}
        </PageHeader>
        <section className="page scroll" key={screen} aria-label={screen}>
          <Screens
            screen={screen}
            navigate={navigate}
            openRun={openRun}
            openHistory={openHistory}
            historyPreset={historyPreset}
            theme={theme}
            choose={choose}
          />
        </section>
      </>}
    </div>
    {/* In the layout, not over it: on top of the page it would cover a control on one screen or another. */}
    {notifications.length > 0 && <div role="region" aria-label="Notifications" aria-live="polite"
      className="col-start-2 row-start-2 mx-6 mt-2 mb-3 max-h-[30vh] min-w-0 overflow-auto rounded-xl border border-border bg-card text-[13px] narrow:mx-4">
      {notifications.map(note => {
        const { icon, tone } = stateMarks[TOASTS[note.kind] ?? 'Pending']
        // The padding holds a focus ring, which the panel would clip. Amber marks what waits for the user.
        return <div key={note.id} className={cn('toast flex flex-wrap items-center justify-end gap-x-2 gap-y-1 border-b border-border px-3 py-1.5 last:border-b-0', tone === 'text-warning' && 'bg-warning/9', note.kind)}>
          <span className="flex min-w-0 flex-1 basis-64 items-center gap-2">
            <span className={cn('flex-none', tone)}><Icon name={icon} size={14} /></span>
            <strong className={cn('flex-none', tone)}>{note.title}</strong>
            {note.body && <span className="truncate text-xs text-muted-foreground" title={note.body}>{note.body}</span>}
          </span>
          {/* The edge of other controls is below 3:1 on the amber tint in the dark theme. */}
          <Button variant="outline" className="border-muted-foreground" onClick={() => { dismissNotification(note.id); openRun(note.runId) }}>Open run</Button>
          <Button variant="ghost" aria-label={'Dismiss ' + note.title} onClick={() => {
            focusNext(notifications.length > 1 ? '.toast [aria-label^="Dismiss "]' : 'nav [aria-current="page"]')
            dismissNotification(note.id)
          }}>Dismiss</Button>
        </div>
      })}
    </div>}
  </main>
}
