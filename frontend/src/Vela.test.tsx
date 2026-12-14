import { cleanup, render, screen } from '@testing-library/react'
import { afterEach, expect, test } from 'vitest'
import { Vela } from './Vela'

afterEach(cleanup)

test('renders the desktop response under the Vela heading', async () => {
  const info = Promise.resolve({ platform: 'darwin', architecture: 'arm64' })
  render(<Vela info={info} />)

  const heading = screen.getByRole('heading', { level: 1, name: 'Vela' })
  expect(screen.getByRole('main').contains(heading)).toBe(true)
  expect(screen.getByRole('status').textContent).toBe('Connecting to desktop…')
  await screen.findByText('Desktop connected · darwin/arm64')
})

test('shows a safe status if the binding fails', async () => {
  render(<Vela info={Promise.reject(new Error('internal details'))} />)

  await screen.findByText('Desktop unavailable')
  expect(screen.queryByText(/internal details/)).toBeNull()
})
