import type { Screen } from '../route'
import { Profiles } from './Agents'
import { History } from './executions/History'
import { Overview } from './overview/Overview'
import { Projects } from './Projects'
import { Settings, type Theme } from './Settings'

export interface HistoryPreset {
  pendingOnly?: boolean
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
    case 'Settings': return <Settings theme={theme} choose={choose} />
  }
}
