// The hash names the page: `#/<screen>` or `#/<screen>/<id>`, where the ID `new` is a new record.
import { useEffect, useMemo, useRef, useState } from 'react'

export const screens = ['Overview', 'Projects', 'Workflows', 'Executions', 'Agents', 'Settings'] as const
export type Screen = typeof screens[number]
export interface Route {
  screen: Screen
  id?: string
  // The two runs that the comparison page reads. The page belongs to Executions.
  compare?: [string, string]
  // The run whose worktree change is under review. The page belongs to Executions.
  review?: string
}

const unknown: Route = { screen: 'Overview' }
// The event of a move made by the app, which `pushState` does not announce.
const moved = 'vela-route'

export function parseRoute(hash: string): Route {
  // The app opens on Workflows.
  if (!hash) return { screen: 'Workflows' }
  const [, runs] = /^#\/compare\/([^/?#]+)$/.exec(hash) ?? []
  if (runs) {
    try {
      // Each ID is encoded on its own, with its dots, so `..` only separates them.
      const [earlier, later, ...rest] = runs.split('..').map(part => decodeURIComponent(part).trim())
      return earlier && later && !rest.length ? { screen: 'Executions', compare: [earlier, later] } : unknown
    } catch {
      return unknown
    }
  }
  const [, reviewRaw] = /^#\/review\/([^/?#]+)$/.exec(hash) ?? []
  if (reviewRaw) {
    try {
      const review = decodeURIComponent(reviewRaw).trim()
      return review ? { screen: 'Executions', review } : unknown
    } catch {
      return unknown
    }
  }
  const [, name, raw] = /^#\/([a-z]+)(?:\/([^/?#]+))?$/.exec(hash) ?? []
  // Notifications use `#/runs/:id`.
  const screen = name === 'runs' && raw ? 'Executions' : screens.find(item => item.toLowerCase() === name)
  if (!screen || (raw && (screen === 'Overview' || screen === 'Settings'))) return unknown
  try {
    const id = raw && decodeURIComponent(raw).trim()
    return id ? { screen, id } : { screen }
  } catch {
    return unknown
  }
}

export function at(screen: Screen, id?: string) {
  const here = parseRoute(window.location.hash)
  return here.screen === screen && here.id === id && !here.compare && !here.review
}

export function go(screen: Screen, id?: string, { replace = false } = {}) {
  if (at(screen, id)) return
  move('#/' + screen.toLowerCase() + (id ? '/' + encodeURIComponent(id) : ''), replace)
}

export function goCompare(earlier: string, later: string) {
  const part = (id: string) => encodeURIComponent(id).replaceAll('.', '%2E')
  const next = '#/compare/' + part(earlier) + '..' + part(later)
  if (window.location.hash !== next) move(next)
}

export function goReview(runId: string) {
  const next = '#/review/' + encodeURIComponent(runId)
  if (window.location.hash !== next) move(next)
}

function move(hash: string, replace = false) {
  window.history[replace ? 'replaceState' : 'pushState'](null, '', hash)
  window.dispatchEvent(new Event(moved))
}

export function useRoute(): Route {
  const [hash, set] = useState(() => window.location.hash)
  useEffect(() => {
    const read = () => set(window.location.hash)
    // Back, Forward and an edited address come as the browser's own events.
    const events = [moved, 'hashchange', 'popstate']
    events.forEach(name => window.addEventListener(name, read))
    read()
    return () => events.forEach(name => window.removeEventListener(name, read))
  }, [])
  return useMemo(() => parseRoute(hash), [hash])
}

// After a change of page, focus that fell to the body goes to the row just left, or to the start of
// the new page. Both may appear only when their data does.
export function useRouteFocus({ screen, id, compare, review }: Route) {
  const previous = useRef<Route>(undefined)
  useEffect(() => {
    const from = previous.current
    previous.current = { screen, id, compare, review }
    if (!from || (from.screen === screen && from.id === id && from.compare?.join('..') === compare?.join('..') && from.review === review)) return
    // The rows or controls that stand for what was just left. Without them the new page's start does.
    let rows: string[] | undefined
    // A comparison leaves a run page by its Compare button, and a list by the row of either run.
    // A reused result's run, outside the pair, is a new page.
    if (from.compare && !compare) rows = !id ? from.compare.map(run => 'executions/' + run) : from.compare.includes(id) ? ['compare/' + id] : undefined
    // Coming back from the change review focuses Review changes on that run, or its row in Executions.
    else if (from.review && !review) rows = !id ? ['executions/' + from.review] : id === from.review ? ['review/' + id] : undefined
    // Overview lists runs too.
    else if (!id && !compare && !review && from.id && (screen === from.screen || (screen === 'Overview' && from.screen === 'Executions'))) {
      rows = [from.screen.toLowerCase() + '/' + from.id]
    } else if (!id && !compare && !review) return
    function take() {
      // What has focus may still be the control that led here, about to be removed.
      if (document.activeElement !== document.body) return false
      const shown = [...document.querySelectorAll<HTMLElement>(rows ? '[data-row]' : '[data-page-start], [data-back]')]
        .filter(el => !el.closest('[hidden]') && !el.matches(':disabled'))
      let target = rows ? shown.find(el => rows.includes(el.dataset.row!)) : shown[0]
      // Neither compared run is in the list that loaded, so its first run takes focus.
      if (!target && (from?.compare || from?.review) && !id) target = shown.find(el => el.dataset.row!.startsWith('executions/'))
      target?.focus()
      return !!target
    }
    if (take()) return
    const observer = new MutationObserver(() => { if (take()) stop() })
    function stop() {
      observer.disconnect()
      window.removeEventListener('pointerdown', stop, true)
      window.removeEventListener('keydown', stop, true)
    }
    observer.observe(document.body, { subtree: true, childList: true, attributes: true })
    window.addEventListener('pointerdown', stop, true)
    window.addEventListener('keydown', stop, true)
    return stop
  }, [screen, id, compare, review])
}
