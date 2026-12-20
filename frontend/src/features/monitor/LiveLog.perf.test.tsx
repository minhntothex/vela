import { cleanup, fireEvent, render, screen } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'
import type { LogEntry } from '../../bindings/github.com/minhntothex/vela/internal/artifacts/models'
import { LiveLog } from './LiveLog'

afterEach(cleanup)

function percentileStats(samples: number[]) {
  const sorted = [...samples].sort((a, b) => a - b)
  const n = sorted.length
  const median = n % 2 === 0 ? (sorted[n / 2 - 1] + sorted[n / 2]) / 2 : sorted[Math.floor(n / 2)]
  const p95Idx = Math.min(n - 1, Math.max(0, Math.ceil(0.95 * n) - 1))
  return {
    samples: n,
    min: sorted[0],
    median,
    p95: sorted[p95Idx],
    max: sorted[n - 1],
  }
}

function makeEntries(count: number): LogEntry[] {
  const entries = new Array<LogEntry>(count)
  let offset = 0
  for (let i = 0; i < count; i++) {
    const seq = i + 1
    const text = `line=${String(seq).padStart(6, '0')} level=info component=runner step=build payload=aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa`
    const endOffset = offset + 160
    entries[i] = {
      seq,
      timestamp: '2026-04-01T10:00:00.123Z',
      stream: seq % 20 === 0 ? 'stderr' : 'stdout',
      text,
      offset,
      endOffset,
      truncated: false,
    }
    offset = endOffset
  }
  return entries
}

// Measures jsdom React reconciliation and virtual-window DOM update cost for 100,000 log entries.
// NOTE: jsdom does not run browser layout, paint, or GPU compositing; these numbers are NOT frame times.
test('virtualized LiveLog render and scroll-update cost across 100,000 entries in jsdom (not frame times)', () => {
  const totalLines = 100_000
  const baseEntries = makeEntries(totalLines)
  const noop = vi.fn()
  const onExport = vi.fn().mockResolvedValue(null)

  // 1. Initial mount across 15 samples (verifying bounded virtual DOM window).
  const mountSamples: number[] = []
  let renderedRows = 0
  for (let i = 0; i < 15; i++) {
    const t0 = performance.now()
    const { container, unmount } = render(
      <LiveLog
        entries={baseEntries}
        loading={false}
        loadingOlder={false}
        hasOlder={false}
        query=""
        stream=""
        onQueryChange={noop}
        onStreamChange={noop}
        onLoadOlder={noop}
        onExport={onExport}
        prependedCount={0}
        prependedVersion={0}
      />,
    )
    mountSamples.push(performance.now() - t0)
    renderedRows = container.querySelectorAll('.em-line').length
    expect(renderedRows).toBeGreaterThan(0)
    expect(renderedRows).toBeLessThan(40)
    unmount()
  }

  // 2. Simulated scroll-offset updates across 60 positions spanning 100,000 lines.
  const { container, rerender } = render(
    <LiveLog
      entries={baseEntries}
      loading={false}
      loadingOlder={false}
      hasOlder={false}
      query=""
      stream=""
      onQueryChange={noop}
      onStreamChange={noop}
      onLoadOlder={noop}
      onExport={onExport}
      prependedCount={0}
      prependedVersion={0}
    />,
  )
  const viewport = screen.getByRole('region', { name: 'Attempt logs' })
  const maxScroll = totalLines * 24 - 288
  const scrollSamples: number[] = []
  for (let i = 0; i < 60; i++) {
    const nextTop = Math.floor((maxScroll * i) / 59)
    viewport.scrollTop = nextTop
    const t0 = performance.now()
    fireEvent.scroll(viewport)
    scrollSamples.push(performance.now() - t0)
    expect(container.querySelectorAll('.em-line').length).toBeLessThan(40)
  }

  // 3. Live tail append updates (30 batches of +20 lines on top of 100,000 entries while following tail).
  viewport.scrollTop = maxScroll
  fireEvent.scroll(viewport)
  let current = baseEntries
  const appendSamples: number[] = []
  for (let b = 0; b < 30; b++) {
    const nextBatch: LogEntry[] = []
    const startSeq = current.length + 1
    let offset = current[current.length - 1].endOffset
    for (let j = 0; j < 20; j++) {
      const seq = startSeq + j
      nextBatch.push({
        seq,
        timestamp: '2026-04-01T10:00:01.000Z',
        stream: 'stdout',
        text: `live-tail seq=${seq} status=ok`,
        offset,
        endOffset: offset + 120,
        truncated: false,
      })
      offset += 120
    }
    const updated = current.concat(nextBatch)
    const t0 = performance.now()
    rerender(
      <LiveLog
        entries={updated}
        loading={false}
        loadingOlder={false}
        hasOlder={false}
        query=""
        stream=""
        onQueryChange={noop}
        onStreamChange={noop}
        onLoadOlder={noop}
        onExport={onExport}
        prependedCount={0}
        prependedVersion={0}
      />,
    )
    appendSamples.push(performance.now() - t0)
    current = updated
    expect(container.querySelectorAll('.em-line').length).toBeLessThan(40)
  }

  process.stdout.write(`PERF_JSDOM_LIVELOG ${JSON.stringify({
    lines: totalLines,
    renderedDomRows: renderedRows,
    mountMs: percentileStats(mountSamples),
    scrollUpdateMs: percentileStats(scrollSamples),
    tailAppend20Ms: percentileStats(appendSamples),
  })}\n`)
})
