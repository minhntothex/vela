import { useCallback, useEffect, useState } from 'react'
import * as wailsRuntime from '@wailsio/runtime'
import mochi from '../../build/appicon.png'
import version from '../../build/version.txt?raw'
import type { Info } from './bindings/github.com/minhntothex/vela/internal/desktop/models'
import { Icon } from './components/Icon'
import { moveSelection } from './components/navigation'
import { Workflows } from './features/workflows/Workflows'
import { LiveMonitor } from './features/monitor/LiveMonitor'
import { Appearance, Screens, screens, type HistoryPreset, type Screen } from './features/Screens'
import { ActiveWorkspace, useAppearance } from './features/Management'
import { EXECUTIONS_UPDATED_EVENT, type DesktopNotification } from './features/executions/runFormat'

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

  return <span role="status" className={status.startsWith('Desktop connected') ? 'connected' : ''}>{status}</span>
}

export function Vela({ info }: { info: PromiseLike<Info> }) {
  const initialRun = typeof window !== 'undefined' ? parseRunHash(window.location.hash) : null
  const [screen, setScreen] = useState<Screen>(initialRun ? 'Executions' : 'Workflows')
  const [selectedRunId, setSelectedRunId] = useState<string | null>(initialRun)
  const [historyPreset, setHistoryPreset] = useState<HistoryPreset>({})
  const [notifications, setNotifications] = useState<DesktopNotification[]>([])
  const [theme, choose] = useAppearance()
  const [compact, setCompact] = useState(false)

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
      if (/^[1-6]$/.test(event.key)) {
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

  return <main data-theme={theme} className={compact ? 'compact' : ''}>
    <aside>
      <div className="brand">
        <img src={mochi} width="32" height="32" alt="" />
        <h1>Vela</h1>
        <button className="icon" onClick={() => setCompact(!compact)} aria-label={compact ? 'Expand sidebar' : 'Collapse sidebar'}>
          <Icon name="panel" />
        </button>
      </div>
      <button className="project" onClick={() => navigate('Projects')} title="View projects">
        <Icon name="Projects" />
        <ActiveWorkspace />
      </button>
      <nav aria-label="Main navigation">
        {screens.map((name, index) => <button key={name} title={name + '  ⌘' + (index + 1)}
          aria-label={name} aria-current={screen === name ? 'page' : undefined} aria-keyshortcuts={'Meta+' + (index + 1)}
          onClick={() => navigate(name)}
          onKeyDown={event => {
            const next = moveSelection(event, index, screens.length)
            if (next === undefined) return
            event.currentTarget.parentElement?.querySelectorAll('button')[next].focus()
            navigate(screens[next])
          }}>
          <Icon name={name} /><span>{name}</span>
        </button>)}
      </nav>
      <Appearance theme={theme} choose={choose} />
    </aside>
    <div className="workspace">
      <Workflows active={screen === 'Workflows'} onOpenRun={openRun} />
      {screen === 'Executions' && selectedRunId ? (
        <LiveMonitor key={selectedRunId} runId={selectedRunId} onBack={closeRun} onOpenRun={openRun} />
      ) : screen !== 'Workflows' && <>
        <header>
          <h2>{screen}</h2>
          {screen === 'Overview' && <button className="action" onClick={() => navigate('Workflows')}>Open workflow</button>}
        </header>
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
    {notifications.length > 0 && <div className="toast-stack" role="region" aria-label="Notifications" aria-live="polite">
      {notifications.map(note => <div key={note.id} className={'toast ' + note.kind}>
        <div className="toast-head">
          <strong>{note.title}</strong>
          <button type="button" className="link" aria-label={'Dismiss ' + note.title}
            onClick={() => dismissNotification(note.id)}>Dismiss</button>
        </div>
        {note.body && <p className="toast-body">{note.body}</p>}
        <div className="toast-actions">
          <button type="button" className="link" onClick={() => { dismissNotification(note.id); openRun(note.runId) }}>
            Open run
          </button>
        </div>
      </div>)}
    </div>}
    <footer>
      <Connection info={info} />
      <span>Vela {version.trim()}</span>
    </footer>
  </main>
}
