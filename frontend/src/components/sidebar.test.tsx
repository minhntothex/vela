import { cleanup, fireEvent, render, screen } from '@testing-library/react'
import { afterEach, expect, test } from 'vitest'
import { Vela } from '../Vela'

afterEach(cleanup)

test('Cmd+B and Ctrl+B toggle the sidebar and announce its state', async () => {
  render(<Vela info={Promise.resolve({ platform: 'darwin', architecture: 'arm64' })} />)
  await screen.findByText('Desktop connected · darwin/arm64')
  const toggle = screen.getByRole('button', { name: 'Collapse sidebar' })
  const state = () => [toggle.getAttribute('aria-label'), toggle.getAttribute('aria-expanded')]

  fireEvent.keyDown(window, { key: 'b', metaKey: true })
  expect(state()).toEqual(['Expand sidebar', 'false'])
  fireEvent.keyDown(window, { key: 'b', ctrlKey: true })
  expect(state()).toEqual(['Collapse sidebar', 'true'])

  for (const ignored of [{ repeat: true }, { altKey: true }, { shiftKey: true }]) {
    fireEvent.keyDown(window, { key: 'b', metaKey: true, ...ignored })
  }
  // On macOS Ctrl+B in a text field moves the cursor, so the field keeps it.
  const field = document.body.appendChild(document.createElement('textarea'))
  expect(fireEvent.keyDown(field, { key: 'b', ctrlKey: true })).toBe(true)
  expect(state()).toEqual(['Collapse sidebar', 'true'])
  field.remove()
})
