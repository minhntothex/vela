import { useCallback, useEffect, useState } from 'react'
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
import { Appearance, Screens, screens, type HistoryPreset, type Screen } from './features/Screens'
import { ActiveWorkspace, useActiveWorkspace, useAppearance } from './features/Management'
import { EXECUTIONS_UPDATED_EVENT, type DesktopNotification } from './features/executions/runFormat'
import { cn } from './lib/utils'

function parseRunHash(hash: string): string | null {
  const match = /^#\/runs\/([^/?#]+)$/.exec(hash)
  if (!match) return null
  try {
    const id = decodeURIComponent(match[1]).trim()
    return id || null
  } catch {
    return null
  }
}

function unwrapEventData(event: unknown): unknown {
  const data = (event as { data?: unknown } | null)?.data
  return Array.isArray(data) ? data[0] : data
}

// The title already says the state in words; the sign and color go with it.
const TOASTS: Record<string, string> = { awaiting_approval: 'Awaiting', loop_limit: 'Paused', failed: 'Failed', completed: 'Completed' }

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
    className={cn('px-[9px] text-xs text-muted-foreground before:flex-none rail:justify-center rail:px-0', status.startsWith('Desktop connected') && 'connected before:bg-success')}>
    <span className="rail:sr-only">{status}</span>
  </span>
}

export function Vela({ info }: { info: PromiseLike<Info> }) {
  const initialRun = typeof window !== 'undefined' ? parseRunHash(window.location.hash) : null
  const [screen, setScreen] = useState<Screen>(initialRun ? 'Executions' : 'Workflows')
  const [selectedRunId, setSelectedRunId] = useState<string | null>(initialRun)
  const [historyPreset, setHistoryPreset] = useState<HistoryPreset>({})
  const [notifications, setNotifications] = useState<DesktopNotification[]>([])
  const [theme, choose] = useAppearance()
  const [compact, setCompact] = useState(false)
  const workspace = useActiveWorkspace()
  const focusNext = useFocusNext()

  const clearRunHash = useCallback(() => {
    if (typeof window !== 'undefined' && parseRunHash(window.location.hash)) {
      window.history.replaceState(null, '', window.location.pathname + window.location.search)
    }
  }, [])

  const navigate = useCallback((next: Screen) => {
    setScreen(next)
    setSelectedRunId(null)
    if (next === 'Executions') {
      setHistoryPreset({})
    }
    clearRunHash()
  }, [clearRunHash])

  const openHistory = useCallback((preset: HistoryPreset = {}) => {
    setHistoryPreset(preset)
    setSelectedRunId(null)
    setScreen('Executions')
    clearRunHash()
  }, [clearRunHash])

  const openRun = useCallback((runId: string) => {
    const id = runId.trim()
    if (!id) return
    setSelectedRunId(id)
    setScreen('Executions')
    if (typeof window !== 'undefined') {
      const nextHash = '#/runs/' + encodeURIComponent(id)
      if (window.location.hash !== nextHash) {
        window.history.replaceState(null, '', window.location.pathname + window.location.search + nextHash)
      }
    }
  }, [])

  const closeRun = useCallback(() => {
    setSelectedRunId(null)
    clearRunHash()
  }, [clearRunHash])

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
    function onHashChange() {
      const id = parseRunHash(window.location.hash)
      if (id) openRun(id)
    }
    window.addEventListener('hashchange', onHashChange)
    return () => window.removeEventListener('hashchange', onHashChange)
  }, [openRun])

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
  }, [openRun])

  // Another run replaces what was focused, so focus goes to its way back.
  const openFrom = (id: string, from?: Element | null) => {
    focusNext('[data-back]', from)
    openRun(id)
  }

  const toggleLabel = compact ? 'Expand sidebar' : 'Collapse sidebar'
  // Goes to the header on screen only: the workflow editor stays mounted while it is hidden.
  const project = <button type="button" className="ml-auto max-w-full gap-2 px-2 py-1 text-[13px]" title="View projects"
    onClick={() => navigate('Projects')}>
    <Icon name="Projects" size={16} />
    <ActiveWorkspace {...workspace} />
  </button>

  return <main data-theme={theme} className={cn('relative grid h-full grid-cols-[var(--rail)_minmax(0,1fr)] grid-rows-[minmax(0,1fr)_auto] overflow-hidden bg-background text-foreground [--rail:172px] rail:[--rail:56px]', compact && 'compact')}>
    <Button variant="ghost" size="icon" className="absolute top-2 left-[calc(var(--rail)+12px)] z-10 narrow:hidden"
      onClick={() => setCompact(!compact)} aria-label={toggleLabel} title={toggleLabel + ' (⌘B / Ctrl+B)'}
      aria-expanded={!compact} aria-controls="sidebar" aria-keyshortcuts="Meta+B Control+B">
      <Icon name="panel" />
    </Button>
    {/* Above the page, and not scrolling, so that the names beside the rail are not cut off. */}
    <aside id="sidebar" className="relative z-20 row-span-2 flex min-h-0 flex-col border-r border-border bg-sidebar px-[9px] py-3">
      <div className="brand mb-6 flex h-[30px] flex-none items-center gap-2 px-[9px] rail:justify-center rail:px-0">
        <img src={mochi} width="28" height="28" alt="" />
        {/* The word stays for readers and tests; the drawing covers it. */}
        <h1 className="relative h-[30px] w-16 text-base leading-[30px] rail:sr-only">
          <span className="opacity-0">Vela</span>
          <svg className="absolute inset-0 m-auto h-[26px] w-16 text-foreground" viewBox="0 0 100 40" fill="none"
            stroke="currentColor" strokeWidth="5.6" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
            <path d="M4 7C6 16 10 27 14 33Q16 36 18 32C21 25 25 12 30 5M30 25C36 26 50 23 46 17C42 11 29 16 30 26C31 35 42 36 49 30M55 25C61 19 68 4 62 4C56 4 51 34 59 34Q62 34 65 31M88 18C83 10 70 16 70 27C70 38 84 35 88 21M89 16C87 27 87 36 95 32" />
          </svg>
        </h1>
      </div>
      <nav className="flex flex-col gap-0.5" aria-label="Main navigation">
        {screens.map((name, index) => <button key={name}
          className="relative m-0 h-8 w-full justify-start gap-2.5 rounded-md px-2.5 text-[13px] text-foreground hover:bg-muted focus-visible:outline-offset-1 aria-[current=page]:bg-primary aria-[current=page]:font-[550] aria-[current=page]:text-primary-foreground rail:justify-center rail:px-0 tip:pointer-events-none tip:absolute tip:left-[calc(100%+6px)] tip:rounded-sm tip:bg-foreground tip:px-2 tip:py-1 tip:text-xs tip:whitespace-nowrap tip:text-background tip:content-[attr(aria-label)]"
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
        <Appearance theme={theme} choose={choose} className="rail:flex-col" />
        <Connection info={info} />
        <span className="px-[9px] text-xs text-muted-foreground rail:hidden">v{version.trim()}</span>
      </footer>
    </aside>
    <div className="flex min-h-0 min-w-0 flex-col overflow-hidden">
      {/* A started run closes its dialog, so focus is taken from there. */}
      <Workflows active={screen === 'Workflows'} onOpenRun={id => openFrom(id, document.querySelector('.wf-run'))}
        project={screen === 'Workflows' ? project : undefined} />
      {screen === 'Executions' && selectedRunId ? (
        <LiveMonitor key={selectedRunId} runId={selectedRunId} onBack={closeRun} onOpenRun={openFrom} project={project} />
      ) : screen !== 'Workflows' && <>
        <PageHeader>
          <h2>{screen}</h2>
          {screen === 'Overview' && <Button onClick={() => navigate('Workflows')}>Open workflow</Button>}
          {project}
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
      className="toast-stack col-start-2 row-start-2 max-h-[30vh] min-w-0 overflow-auto border-t border-border bg-muted px-5 text-[13px]">
      {notifications.map(note => {
        const { icon, tone } = stateMarks[TOASTS[note.kind] ?? 'Pending']
        // 5px above and below: a focus ring reaches that far, and the stack clips.
        return <div key={note.id} className={cn('toast flex flex-wrap items-center justify-end gap-x-3 border-b border-border py-[5px] last:border-b-0', note.kind)}>
          <span className="flex min-w-0 flex-1 basis-64 items-center gap-2">
            <span className={cn('flex-none', tone)}><Icon name={icon} size={14} /></span>
            <strong className={cn('flex-none font-[550]', tone)}>{note.title}</strong>
            {note.body && <span className="truncate text-xs text-muted-foreground" title={note.body}>{note.body}</span>}
          </span>
          <Button variant="link" onClick={() => { dismissNotification(note.id); openFrom(note.runId) }}>Open run</Button>
          <Button variant="link" aria-label={'Dismiss ' + note.title} onClick={() => {
            focusNext(notifications.length > 1 ? '.toast [aria-label^="Dismiss "]' : 'nav [aria-current="page"]')
            dismissNotification(note.id)
          }}>Dismiss</Button>
        </div>
      })}
    </div>}
  </main>
}
