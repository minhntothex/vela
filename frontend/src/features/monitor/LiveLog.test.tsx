import { act, cleanup, fireEvent, render, screen, within } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'
import type { LogEntry } from '../../bindings/github.com/minhntothex/vela/internal/artifacts/models'
import { LiveLog } from './LiveLog'

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

function log(count: number) {
  const entries: LogEntry[] = Array.from({ length: count }, (_, i) => ({
    seq: i + 1, timestamp: '2026-01-01T10:00:00.000Z', stream: i % 2 ? 'stderr' : 'stdout', text: 'line ' + (i + 1),
    offset: i * 10, endOffset: i * 10 + 10, truncated: false,
  }))
  return <LiveLog entries={entries} loading={false} loadingOlder={false} hasOlder={false} query="" stream=""
    onQueryChange={vi.fn()} onStreamChange={vi.fn()} onLoadOlder={vi.fn()} onExport={async () => null}
    prependedCount={0} prependedVersion={0} />
}

test('follows the tail until the user scrolls up, and scrolls by keyboard', () => {
  const { rerender } = render(log(1000))
  const viewport = screen.getByRole('region', { name: 'Attempt logs' })
  const follow = screen.getByRole('button', { name: 'Follow tail' })
  screen.getByText('989–1,000 of 1,000')

  rerender(log(1008))
  screen.getByText('997–1,008 of 1,008')
  const last = within(screen.getByRole('list', { name: 'Log lines' })).getAllByRole('listitem').at(-1)!
  expect([last.getAttribute('aria-posinset'), last.getAttribute('aria-setsize'), last.dataset.stream])
    .toEqual(['1008', '1008', 'stderr'])

  viewport.scrollTop = 0
  fireEvent.scroll(viewport)
  expect(follow.getAttribute('aria-pressed')).toBe('false')
  rerender(log(1020))
  screen.getByText('1–12 of 1,020')
  expect(viewport.scrollTop).toBe(0)

  fireEvent.keyDown(viewport, { key: 'PageDown' })
  screen.getByText('13–24 of 1,020')
  fireEvent.keyDown(viewport, { key: 'Home' })
  fireEvent.keyDown(viewport, { key: 'ArrowDown' })
  screen.getByText('2–13 of 1,020')

  // The drawn rows are moved to where they belong in the full height.
  viewport.scrollTop = 500 * 24
  fireEvent.scroll(viewport)
  screen.getByText('501–512 of 1,020')
  const slice = screen.getByRole('list', { name: 'Log lines' }).firstElementChild as HTMLElement
  expect(slice.style.transform).toBe('translateY(' + 494 * 24 + 'px)')

  fireEvent.click(follow)
  expect(follow.getAttribute('aria-pressed')).toBe('true')
  screen.getByText('1,009–1,020 of 1,020')
})

test('keeps following when the log grows taller and the browser scrolls before it is measured', () => {
  render(log(1000))
  const viewport = screen.getByRole('region', { name: 'Attempt logs' })
  Object.defineProperty(viewport, 'clientHeight', { value: 480 })
  viewport.scrollTop = 1000 * 24 - 480
  fireEvent.scroll(viewport)
  expect(screen.getByRole('button', { name: 'Follow tail' }).getAttribute('aria-pressed')).toBe('true')
  viewport.scrollTop -= 24
  fireEvent.scroll(viewport)
  expect(screen.getByRole('button', { name: 'Follow tail' }).getAttribute('aria-pressed')).toBe('false')
})

test('draws more rows when the log grows taller', () => {
  let resize = () => {}
  vi.stubGlobal('ResizeObserver', class {
    constructor(callback: () => void) { resize = callback }
    observe() {}
    disconnect() {}
  })
  render(log(1000))
  Object.defineProperty(screen.getByRole('region', { name: 'Attempt logs' }), 'clientHeight', { value: 480 })
  act(() => resize())
  screen.getByText('981–1,000 of 1,000')
})

test('says when an attempt has no log lines', () => {
  render(log(0))
  screen.getByText('0 of 0')
  screen.getByText('No log lines yet.')
})

test('a dismissed export message gives focus back to Export', async () => {
  render(<LiveLog entries={[]} loading={false} loadingOlder={false} hasOlder={false} query="" stream=""
    onQueryChange={vi.fn()} onStreamChange={vi.fn()} onLoadOlder={vi.fn()} onExport={async () => ({ cancelled: true }) as never}
    prependedCount={0} prependedVersion={0} />)
  fireEvent.click(screen.getByRole('button', { name: 'Export' }))
  const dismiss = await screen.findByRole('button', { name: 'Dismiss' })
  dismiss.focus()
  fireEvent.click(dismiss)
  expect(document.activeElement).toBe(screen.getByRole('button', { name: 'Export' }))
})
