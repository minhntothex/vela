import { Icon } from '../components/Icon'
import { Button } from '../components/ui/button'
import { cn } from '../lib/utils'
import { facts, line, Section, Projects, Profiles, Preferences } from './Management'
import { Overview } from './overview/Overview'
import { History } from './executions/History'

export const screens = ['Overview', 'Projects', 'Workflows', 'Executions', 'Agents', 'Settings'] as const
export type Screen = typeof screens[number]
export const themes = ['Light', 'Dark', 'System'] as const
export type Theme = typeof themes[number]

export interface HistoryPreset {
  pendingOnly?: boolean
}

export function Appearance({ theme, choose, className }: { theme: Theme; choose: (theme: Theme) => void; className?: string }) {
  const icons = { Light: 'sun', Dark: 'moon', System: 'monitor' } as const
  return <div className={cn('inline-flex gap-0.5 rounded-[7px] border border-border p-0.5', className)} role="group" aria-label="Appearance">
    {themes.map(mode => <Button key={mode} variant="ghost" size="icon" aria-pressed={mode === theme} aria-label={mode + ' theme'}
      className="h-[26px] w-auto min-w-[30px] flex-1 rail:flex-none rounded-[5px] text-muted-foreground aria-pressed:bg-background aria-pressed:text-foreground aria-pressed:ring-1 aria-pressed:ring-border"
      title={mode + ' theme'} onClick={() => choose(mode)}><Icon name={icons[mode]} size={16} /></Button>)}
  </div>
}

interface ScreensProps {
  screen: Screen
  navigate: (screen: Screen) => void
  openRun: (runId: string) => void
  openHistory: (preset?: HistoryPreset) => void
  historyPreset?: HistoryPreset
  theme: Theme
  choose: (theme: Theme) => void
}

export function Screens({ screen, navigate, openRun, openHistory, historyPreset, theme, choose }: ScreensProps) {
  switch (screen) {
    case 'Overview':
      return <Overview
        openRun={openRun}
        openExecutions={openHistory}
        openProjects={() => navigate('Projects')}
      />
    case 'Projects': return <Projects />
    case 'Workflows': return null
    case 'Executions':
      return <History openRun={openRun} initialPendingOnly={Boolean(historyPreset?.pendingOnly)} />
    case 'Agents': return <Profiles />
    case 'Settings':
      return <div className="max-w-[760px] text-[13px]">
        <Section title="Appearance" />
        <div className={line}><strong className="flex-1 font-[550]">Theme</strong><Appearance theme={theme} choose={choose} /></div>
        <Preferences theme={theme} />
        <Section title="Keyboard shortcuts" />
        <dl className={facts}><dt>Switch screen</dt><dd>⌘ 1–6</dd><dt>Toggle sidebar</dt><dd>⌘ B</dd><dt>Select step</dt><dd>↑ or ↓ in the step list</dd>
          <dt>Toggle output</dt><dd>⌘ J</dd><dt>Resize panel</dt><dd>Arrow keys on a divider</dd></dl>
      </div>
  }
}
