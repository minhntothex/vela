import { cleanup, fireEvent, render, screen, within } from '@testing-library/react'
import { afterEach, expect, test } from 'vitest'
import { Vela } from './Vela'

afterEach(cleanup)

async function openShell() {
  render(<Vela info={Promise.resolve({ platform: 'darwin', architecture: 'arm64' })} />)
  await screen.findByText('Desktop connected · darwin/arm64')
}

test('keyboard navigation moves focus and keeps the theme across screens', async () => {
  await openShell()
  const nav = within(screen.getByRole('navigation'))
  const buttons = nav.getAllByRole('button')
  const titles = ['Overview', 'Projects', 'Feature delivery', 'Executions', 'Agents', 'Settings']
  expect(buttons).toHaveLength(titles.length)
  fireEvent.keyDown(buttons[2], { key: 'Home' })
  titles.forEach((name, index) => {
    if (index) fireEvent.keyDown(buttons[index - 1], { key: 'ArrowDown' })
    expect(document.activeElement).toBe(buttons[index])
    expect(nav.getByRole('button', { current: 'page' })).toBe(buttons[index])
    screen.getByRole('heading', { level: 2, name })
    screen.getByText('Desktop connected · darwin/arm64')
    const preview = screen.queryByText('Sample data · Preview only')
    if (name === 'Overview' || name === 'Executions') {
      expect(preview).not.toBeNull()
    } else {
      expect(preview).toBeNull()
    }
  })
  const settings = within(screen.getByRole('region', { name: 'Settings' }))
  for (const mode of ['Dark', 'Light', 'System']) {
    fireEvent.click(settings.getByRole('button', { name: mode + ' theme' }))
    expect(screen.getByRole('main').dataset.theme).toBe(mode)
    expect(screen.getAllByRole('button', { pressed: true, name: mode + ' theme' })).toHaveLength(2)
  }
  fireEvent.click(screen.getByRole('button', { name: 'Collapse sidebar' }))
  fireEvent.keyDown(window, { key: '3', metaKey: true })
  screen.getByRole('button', { name: 'Expand sidebar' })
  screen.getByRole('button', { pressed: true, name: 'System theme' })
  expect(nav.getByRole('button', { current: 'page' })).toBe(buttons[2])
})

test('editor shows the selected sample and preserves selection through the library', async () => {
  await openShell()
  expect(screen.getByRole('button', { name: 'Run workflow' }).hasAttribute('disabled')).toBe(true)
  const list = within(screen.getByRole('list', { name: 'Workflow steps' }))
  const selected = () => list.getByRole('button', { current: 'step' })
  fireEvent.keyDown(selected(), { key: 'End' })
  expect(document.activeElement).toBe(selected())
  screen.getByRole('heading', { name: 'Show diff summary' })
  screen.getByText('Pending')
  fireEvent.keyDown(selected(), { key: 'ArrowUp' })
  screen.getByRole('heading', { name: 'Approve summary' })
  screen.getByText('Awaiting approval')
  fireEvent.change(screen.getByLabelText('Selected step'), { target: { value: '2' } })
  fireEvent.click(screen.getByText('Workflows', { selector: 'button' }))
  screen.getByText('Workflow library')
  fireEvent.click(screen.getByRole('button', { name: /Feature delivery/ }))
  screen.getByRole('heading', { name: 'Run tests' })
  screen.getByText(/PASS: TestPagination/)
})

test('both dividers clamp sizes and output restores its size after collapse', async () => {
  await openShell()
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
  await openShell()
  for (const [name, clientX, clientY, expected] of [
    ['Resize steps', 100, 0, '41'],
    ['Resize output', 0, -100, '40'],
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

test('execution history filters sample runs by both text and status', async () => {
  await openShell()
  fireEvent.click(screen.getByRole('button', { name: 'Execution history' }))
  fireEvent.change(screen.getByRole('searchbox'), { target: { value: 'ATLAS-API' } })
  fireEvent.change(screen.getByLabelText('Filter by status'), { target: { value: 'Completed' } })
  expect(screen.getAllByRole('listitem')).toHaveLength(2)
  fireEvent.change(screen.getByRole('searchbox'), { target: { value: '#125' } })
  screen.getByText('No matching executions.')
})
