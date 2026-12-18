import { useState } from 'react'
import { Icon } from '../components/Icon'
import { agents, projects, runs } from './sample'

export const screens = ['Overview', 'Projects', 'Workflows', 'Executions', 'Agents', 'Settings'] as const
export type Screen = typeof screens[number]
export const themes = ['Light', 'Dark', 'System'] as const
export type Theme = typeof themes[number]

export function Appearance({ theme, choose }: { theme: Theme; choose: (theme: Theme) => void }) {
  const icons = { Light: 'sun', Dark: 'moon', System: 'monitor' } as const
  return <div className="appearance" role="group" aria-label="Appearance">
    {themes.map(mode => <button key={mode} aria-pressed={mode === theme} aria-label={mode + ' theme'}
      title={mode + ' theme'} onClick={() => choose(mode)}><Icon name={icons[mode]} size={16} /></button>)}
  </div>
}

function RunList({ items }: { items: typeof runs }) {
  return <ul className="rows" aria-label="Runs">
    {items.map(run => <li key={run.id}>
      <span className="run-id">#{run.id}</span>
      <div><strong>{run.workflow}</strong><small>{run.project} · {run.when}</small></div>
      <small>{run.duration}</small><span className={'state ' + run.status.split(' ')[0]}>{run.status}</span>
    </li>)}
    {!items.length && <li>No matching executions.</li>}
  </ul>
}

function Executions() {
  const [query, setQuery] = useState('')
  const [status, setStatus] = useState('')
  return <>
    <div className="filters">
      <label><Icon name="search" /><input aria-label="Search executions" type="search"
        placeholder="Search project or workflow" value={query} onChange={e => setQuery(e.target.value)} /></label>
      <select aria-label="Filter by status" value={status} onChange={e => setStatus(e.target.value)}>
        <option value="">All statuses</option>
        {Array.from(new Set(runs.map(run => run.status))).map(name => <option key={name}>{name}</option>)}
      </select>
    </div>
    <RunList items={runs.filter(run => (!status || run.status === status) &&
      [run.project, run.workflow, '#' + run.id].some(field => field.toLowerCase().includes(query.trim().toLowerCase())))} />
  </>
}

interface ScreensProps {
  screen: Screen
  navigate: (screen: Screen) => void
  theme: Theme
  choose: (theme: Theme) => void
}

export function Screens({ screen, navigate, theme, choose }: ScreensProps) {
  switch (screen) {
    case 'Overview':
      return <>
        <div className="label-line"><h3>Active runs</h3><button className="link" onClick={() => navigate('Executions')}>All executions <Icon name="right" size={14}/></button></div>
        <RunList items={runs.filter(run => ['Running', 'Awaiting approval'].includes(run.status))} />
        <h3>Recent failures</h3><RunList items={runs.filter(run => run.status === 'Failed')} />
        <h3>Recent projects</h3>
        {projects.slice(0, 2).map(p => <button key={p.name} className="row" onClick={() => navigate('Projects')}>
          <Icon name="Projects"/><strong>{p.name}</strong><small>{p.branch}</small><Icon name="right" />
        </button>)}
      </>
    case 'Projects':
      return <><h3>Local workspaces</h3>{projects.map(p => <details key={p.name} open={p === projects[0]}>
        <summary>{p.name}</summary>
        <dl><dt>Branch</dt><dd>{p.branch}</dd><dt>Language</dt><dd>{p.language}</dd>
          <dt>Default profile</dt><dd>{p.profile}</dd><dt>Working directory</dt><dd>Project root</dd></dl>
      </details>)}</>
    case 'Workflows':
      return <><h3>Workflow library</h3>
        <button className="row" onClick={() => navigate('Workflows')}><Icon name="Workflows" />
          <strong>{runs[0].workflow}</strong><small>6 steps</small><Icon name="right" /></button>
        <h3>Recent runs</h3><RunList items={runs.filter(run => run.workflow === runs[0].workflow)} /></>
    case 'Executions': return <Executions />
    case 'Agents':
      return <><h3>Agent profiles</h3>{agents.map(a => <section className="agent" key={a.name}>
        <div className="agent-name"><span className={'step-icon ' + a.name}><Icon name={a.name} /></span><strong>{a.title}</strong></div>
        <dl><dt>Sample version</dt><dd>{a.version}</dd><dt>Profile</dt><dd>{a.profile}</dd>
          <dt>Authentication</dt><dd>Unknown</dd></dl>
      </section>)}</>
    case 'Settings':
      return <>
        <h3>Appearance</h3>
        <div className="row"><strong>Theme</strong><Appearance theme={theme} choose={choose} /></div>
        <h3>Keyboard shortcuts</h3>
        <dl><dt>Switch screen</dt><dd>⌘ 1–6</dd><dt>Select step</dt><dd>↑ or ↓ in the step list</dd>
          <dt>Toggle output</dt><dd>⌘ J</dd><dt>Resize panel</dt><dd>Arrow keys on a divider</dd></dl>
        <h3>Run defaults</h3><dl><dt>Concurrent runs</dt><dd>1</dd><dt>Retries</dt><dd>Off</dd><dt>Imported workflows</dt><dd>Review before running</dd></dl>
      </>
  }
}
