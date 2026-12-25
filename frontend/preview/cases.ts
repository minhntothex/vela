import type { Screen } from '../src/route'
import { seedWorld } from './seed'
import { reset, startTicker, world, type Mode } from './world'

interface Case {
  title: string
  run?: string
  screen?: Screen
  // A page that neither a run nor a screen names.
  hash?: string
  mode?: Mode
  empty?: boolean
}

export const cases = {
  approval: { title: 'Approval waiting, with evidence and artifacts', run: 'a1f4c09e2b' },
  question: { title: 'Agent question with a 4 KiB command', run: '9c21be77d4' },
  'agent-question': { title: 'Agent question with choices', run: 'q1a2b3c4d5' },
  'agent-question-text': { title: 'Agent question, text only', run: 'q2e3f4a5b6' },
  failed: { title: 'Failed run with a retry', run: 'e5607d18aa' },
  'loop-limit': { title: 'Loop at its limit', run: '5b8e0a7c31' },
  'usage-limit': { title: 'Paused at a usage limit, with changed files', run: 'b7e21f04a5' },
  'usage-limit-unknown': { title: 'Out of credits, reset time unknown', run: 'd04c6a9e13' },
  'usage-limit-protected': { title: 'Usage limit behind an approval', run: 'e9a3507bc2' },
  'long-log': { title: 'Log of 100,000 lines, still growing', run: '7bd20c4e11' },
  completed: { title: 'Completed run with a skipped step', run: 'c93e51a7d0' },
  'step-test': { title: 'Completed single-step test', run: 't1e5c0ffee' },
  worktree: { title: 'Completed run in a Git worktree', run: 'a7c4e91f20' },
  review: { title: 'Change review for a worktree run', hash: '#/review/a7c4e91f20' },
  'review-empty': { title: 'Change review with nothing to commit', hash: '#/review/c1e2a3b4d5' },
  'review-push-failed': { title: 'Change review after a failed push', hash: '#/review/f2a9c8d7e6' },
  session: { title: 'Session continuity and missing session failure', run: 's35510n9a1' },
  compare: { title: 'Two runs of a workflow side by side', hash: '#/compare/e5607d18aa..04ab9f3c65' },
  overview: { title: 'Overview', screen: 'Overview' },
  library: { title: 'Workflow library and editor', screen: 'Workflows' },
  history: { title: 'Execution history, two pages', screen: 'Executions' },
  projects: { title: 'Projects', screen: 'Projects' },
  agents: { title: 'Agent profiles', screen: 'Agents' },
  settings: { title: 'Settings', screen: 'Settings' },
  empty: { title: 'Empty app', screen: 'Overview', empty: true },
  errors: { title: 'Backend calls that fail', screen: 'Workflows', mode: 'errors' },
  slow: { title: 'Slow backend calls', screen: 'Overview', mode: 'slow' },
  loading: { title: 'First loads that never finish', screen: 'Projects', mode: 'loading' },
} satisfies Record<string, Case>

export type CaseID = keyof typeof cases

export const isCase = (id: string): id is CaseID => Object.hasOwn(cases, id)

// Puts the state of a case in place. Call it before the app is rendered.
export function openCase(id: CaseID, theme: string, { lines = 100_000, delay = 2000, stepTime = 2500, tick = 700 } = {}) {
  const chosen: Case = cases[id]
  reset()
  if (!chosen.empty) seedWorld(lines)
  Object.assign(world, { mode: chosen.mode ?? 'ok', delay, stepTime })
  world.settings.theme = theme === 'dark' || theme === 'light' ? theme : 'system'
  startTicker(tick)

  // The monitor remembers its step, tab and log search for each run.
  for (const key of Object.keys(window.sessionStorage)) {
    if (key.startsWith('vela:')) window.sessionStorage.removeItem(key)
  }
  // The app shows the page that the hash names.
  window.history.replaceState(null, '', chosen.hash ?? (chosen.run ? '#/runs/' + chosen.run : '#/' + chosen.screen!.toLowerCase()))
  return chosen
}
