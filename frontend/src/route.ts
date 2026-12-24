// The hash names the page: `#/<screen>` or `#/<screen>/<id>`, where the ID `new` is a new record.
import { useEffect, useMemo, useRef, useState } from 'react'

export const screens = ['Overview', 'Projects', 'Workflows', 'Executions', 'Agents', 'Settings'] as const
export type Screen = typeof screens[number]
export interface Route {
  screen: Screen
  id?: string
}

const unknown: Route = { screen: 'Overview' }
// The event of a move made by the app, which `pushState` does not announce.
const moved = 'vela-route'

export function parseRoute(hash: string): Route {
  // The app opens on Workflows.
  if (!hash) return { screen: 'Workflows' }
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
  return here.screen === screen && here.id === id
}

export function go(screen: Screen, id?: string, { replace = false } = {}) {
  if (at(screen, id)) return
  const next = '#/' + screen.toLowerCase() + (id ? '/' + encodeURIComponent(id) : '')
  window.history[replace ? 'replaceState' : 'pushState'](null, '', next)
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
export function useRouteFocus({ screen, id }: Route) {
  const previous = useRef<Route>(undefined)
  useEffect(() => {
    const from = previous.current
    previous.current = { screen, id }
    if (!from || (from.screen === screen && from.id === id)) return
    // Overview lists runs too.
    const back = !id && from.id && (screen === from.screen || (screen === 'Overview' && from.screen === 'Executions'))
    const row = back ? from.screen.toLowerCase() + '/' + from.id : undefined
    if (!row && !id) return
    function take() {
      // What has focus may still be the control that led here, about to be removed.
      if (document.activeElement !== document.body) return false
      const target = [...document.querySelectorAll<HTMLElement>(row ? '[data-row]' : '[data-page-start], [data-back]')]
        .find(el => (!row || el.dataset.row === row) && !el.closest('[hidden]') && !el.matches(':disabled'))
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
  }, [screen, id])
}
