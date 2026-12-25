// The preview's own start: the query string, the screen button and the theme.
// No Testing Library here: it would turn on act for the real root.
import { expect, test, vi } from 'vitest'
import { reset } from './world'

vi.mock('@wailsio/runtime', () => import('./fixtures/runtime'))
vi.mock('../src/bindings/github.com/minhntothex/vela/internal/app/executions', () => import('./fixtures/executions'))
vi.mock('../src/bindings/github.com/minhntothex/vela/internal/app/management', () => import('./fixtures/management'))
vi.mock('../src/bindings/github.com/minhntothex/vela/internal/app/runs', () => import('./fixtures/runs'))
vi.mock('../src/bindings/github.com/minhntothex/vela/internal/app/local', () => import('./fixtures/local'))
vi.mock('../src/bindings/github.com/minhntothex/vela/internal/desktop/service', () => import('./fixtures/service'))

test('a link opens its screen in its theme, even when the backend is slow', async () => {
  document.body.innerHTML = '<div id="root"></div><span id="preview-notice"></span>'
  window.history.replaceState(null, '', '/?case=slow&theme=dark')
  await import('./main')
  await vi.waitFor(() => {
    expect(document.querySelector('main')?.dataset.theme).toBe('Dark')
    // Overview's first section, still in its skeleton.
    expect(document.body.textContent).toMatch(/Pending decisionsView pending\s*Loading/)
  }, { timeout: 10_000 })
  reset()
})
