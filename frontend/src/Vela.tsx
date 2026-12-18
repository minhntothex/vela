import { useEffect, useState } from 'react'
import type { Info } from './bindings/github.com/minhntothex/vela/internal/desktop/models'
import { Icon } from './components/Icon'
import { moveSelection } from './components/navigation'
import { Editor } from './features/Editor'
import { Appearance, Screens, screens, type Screen } from './features/Screens'
import { ActiveWorkspace, useAppearance } from './features/Management'
import { runs } from './features/sample'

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
  const [screen, setScreen] = useState<Screen>('Workflows')
  const [library, setLibrary] = useState(false)
  const [theme, choose] = useAppearance()
  const [open, setOpen] = useState(true)
  const [compact, setCompact] = useState(false)
  const editing = screen === 'Workflows' && !library

  function navigate(next: Screen) {
    setLibrary(false)
    setScreen(next)
  }

  useEffect(() => {
    function shortcut(event: KeyboardEvent) {
      if (!(event.metaKey || event.ctrlKey) || event.altKey || event.shiftKey) return
      if (/^[1-6]$/.test(event.key)) {
        event.preventDefault()
        navigate(screens[Number(event.key) - 1])
      } else if (editing && event.key.toLowerCase() === 'j') {
        event.preventDefault()
        setOpen(prev => !prev)
      }
    }
    window.addEventListener('keydown', shortcut)
    return () => window.removeEventListener('keydown', shortcut)
  }, [editing])

  return <main data-theme={theme} className={compact ? 'compact' : ''}>
    <aside>
      <div className="brand">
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
      <header>
        {editing && <><button className="crumb" onClick={() => setLibrary(true)}>Workflows</button><Icon name="right" size={16} /></>}
        <h2>{editing ? runs[0].workflow : screen}</h2>
        {editing && <button className="icon" title="Execution history" aria-label="Execution history" onClick={() => navigate('Executions')}><Icon name="history" /></button>}
        {screen === 'Overview' && <button className="action" onClick={() => navigate('Workflows')}>Open workflow</button>}
        {editing && <button className="action" disabled title="Runs are unavailable in the sample editor"><Icon name="play" size={15}/>Run workflow</button>}
      </header>
      <div className="editor-host" hidden={!editing}>
        <Editor open={open} toggle={() => setOpen(!open)} />
      </div>
      {!editing && <section className="page scroll" key={screen} aria-label={screen}>
        <Screens screen={screen} navigate={navigate} theme={theme} choose={choose} />
      </section>}
    </div>
    <footer>
      <Connection info={info} />
      {(screen === 'Overview' || screen === 'Executions') && <span>Sample data · Preview only</span>}
    </footer>
  </main>
}
