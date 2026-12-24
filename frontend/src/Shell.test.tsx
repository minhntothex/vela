import { cleanup, fireEvent, render, screen, within } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'
import { Vela } from './Vela'
import version from '../../build/version.txt?raw'

vi.mock('./bindings/github.com/minhntothex/vela/internal/app/management', () => ({
  ListWorkflows: async () => [],
  ListProjects: async () => [],
  ActiveProject: async () => '',
  ListProfiles: async () => [],
  Settings: async () => ({ theme: 'system', defaultWorkspace: '', retentionDays: 0 }),
}))
vi.mock('./bindings/github.com/minhntothex/vela/internal/app/local', () => ({
  SetTheme: async () => {},
  StorageUsage: async () => ({ databaseBytes: 0, artifactBytes: 0, artifactCount: 0 }),
}))
vi.mock('./bindings/github.com/minhntothex/vela/internal/app/executions', () => ({
  ListRuns: async () => ({ items: [], nextCursor: '', hasMore: false }),
}))

afterEach(() => {
  cleanup()
  window.history.replaceState(null, '', '/')
})

async function openShell() {
  render(<Vela info={Promise.resolve({ platform: 'darwin', architecture: 'arm64' })} />)
  await screen.findByText('Desktop connected · darwin/arm64')
  await screen.findByText(/Create a workflow or import/)
}

test('keyboard navigation moves focus and keeps the theme across screens', async () => {
  await openShell()
  const nav = within(screen.getByRole('navigation'))
  const buttons = nav.getAllByRole('button')
  const titles = ['Overview', 'Projects', 'Workflows', 'Executions', 'Agents', 'Settings']
  expect(buttons).toHaveLength(titles.length)
  fireEvent.keyDown(buttons[2], { key: 'Home' })
  titles.forEach((name, index) => {
    if (index) fireEvent.keyDown(buttons[index - 1], { key: 'ArrowDown' })
    expect(document.activeElement).toBe(buttons[index])
    expect(nav.getByRole('button', { current: 'page' })).toBe(buttons[index])
    screen.getByRole('heading', { level: 2, name })
    screen.getByText('Desktop connected · darwin/arm64')
    expect(screen.queryByText('Sample data · Preview only')).toBeNull()
  })
  const settings = within(screen.getByRole('region', { name: 'Settings' }))
  for (const mode of ['Dark', 'Light', 'System']) {
    fireEvent.click(settings.getByRole('button', { name: mode + ' theme' }))
    expect(screen.getByRole('main').dataset.theme).toBe(mode)
    // Settings holds the only theme switch.
    expect(screen.getAllByRole('button', { pressed: true, name: mode + ' theme' })).toHaveLength(1)
  }
  fireEvent.click(screen.getByRole('button', { name: 'Collapse sidebar' }))
  expect(document.querySelector('.compact .brand img')?.getAttribute('src')).toBeTruthy()
  // Beside the wordmark, outside the heading that reads "Vela".
  expect(document.querySelector('.brand h1')?.textContent).toBe('Vela')
  expect(screen.getByText('v' + version.trim()).parentElement).toBe(document.querySelector('.brand'))
  fireEvent.keyDown(window, { key: '3', metaKey: true })
  screen.getByRole('button', { name: 'Expand sidebar' })
  expect(screen.queryByRole('button', { name: /theme$/ })).toBeNull()
  expect(screen.getByRole('main').dataset.theme).toBe('System')
  expect(nav.getByRole('button', { current: 'page' })).toBe(buttons[2])
})

async function openEditor() {
  await openShell()
  fireEvent.click(screen.getByRole('button', { name: /New workflow/ }))
}

test('hidden workflow drafts release focus and ignore editor shortcuts on Overview', async () => {
  await openEditor()
  const prompt = screen.getByLabelText('Prompt')
  prompt.focus()
  fireEvent.change(prompt, { target: { value: 'Keep this draft' } })
  fireEvent.keyDown(prompt, { key: '1', metaKey: true })
  screen.getByRole('heading', { level: 2, name: 'Overview' })
  expect(document.activeElement).not.toBe(prompt)
  expect(screen.queryByRole('textbox', { name: 'Prompt' })).toBeNull()
  expect(fireEvent.keyDown(window, { key: 'j', metaKey: true })).toBe(true)
  fireEvent.keyDown(window, { key: '3', metaKey: true })
  expect(window.location.hash).toBe('#/workflows/new')
  screen.getByDisplayValue('Keep this draft')
  screen.getByText('Unsaved')
  const toggle = screen.getByRole('button', { name: /^Output/ })
  expect(toggle.getAttribute('aria-expanded')).toBe('true')
  fireEvent.keyDown(window, { key: 'j', metaKey: true })
  expect(toggle.getAttribute('aria-expanded')).toBe('false')
  // From the editor itself ⌘3 means the list, which an unsaved draft only leaves after a question.
  fireEvent.keyDown(window, { key: '3', metaKey: true })
  screen.getByText('Discard unsaved edits?')
})

test('both dividers clamp sizes and output restores its size after collapse', async () => {
  await openEditor()
  for (const [name, key, min, max] of [
    ['Resize steps', 'ArrowRight', 25, 45],
    ['Resize output', 'ArrowUp', 20, 55],
  ] as const) {
    const divider = screen.getByRole('separator', { name })
    for (const [press, expected] of [['Home', min], [key, min + 2], ['End', max], [key, max]] as const) {
      fireEvent.keyDown(divider, { key: press })
      expect(divider.getAttribute('aria-valuenow')).toBe(String(expected))
      expect(document.getElementById(divider.getAttribute('aria-controls')!)?.style.flexBasis).toBe(expected + '%')
    }
  }
  const toggle = screen.getByRole('button', { name: /^Output/ })
  fireEvent.click(toggle)
  expect(toggle.getAttribute('aria-expanded')).toBe('false')
  expect(document.getElementById('output')?.hidden).toBe(true)
  expect(screen.queryByRole('separator', { name: 'Resize output' })).toBeNull()
  fireEvent.keyDown(window, { key: 'j', ctrlKey: true })
  expect(toggle.getAttribute('aria-expanded')).toBe('true')
  expect(screen.getByRole('separator', { name: 'Resize output' }).getAttribute('aria-valuenow')).toBe('55')
})

test('dragging right or up increases the corresponding panel size', async () => {
  await openEditor()
  for (const [name, clientX, clientY, expected] of [
    ['Resize steps', 100, 0, '41'],
    ['Resize output', 0, -100, '35'],
  ] as const) {
    const divider = screen.getByRole('separator', { name })
    // jsdom has no layout or native pointer capture.
    Object.assign(divider.parentElement!, { getBoundingClientRect: () => ({ width: 1000, height: 1000 }) })
    Object.assign(divider, { setPointerCapture: () => {}, hasPointerCapture: () => true })
    fireEvent.pointerDown(divider, { button: 0, clientX: 0, clientY: 0 })
    fireEvent.pointerMove(divider, { clientX, clientY })
    expect(divider.getAttribute('aria-valuenow')).toBe(expected)
    fireEvent.lostPointerCapture(divider)
    fireEvent.pointerMove(divider, { clientX: 0, clientY: 0 })
    expect(divider.getAttribute('aria-valuenow')).toBe(expected)
  }
})

test('execution history shows empty state when no runs match', async () => {
  await openShell()
  fireEvent.click(screen.getByRole('button', { name: 'Executions' }))
  await screen.findByText('No matching executions.')
})
