import { render, screen } from '@testing-library/react'
import { expect, test } from 'vitest'
import { Vela } from './Vela'

test('renders Vela as the page heading', () => {
  render(<Vela />)

  const heading = screen.getByRole('heading', { level: 1, name: 'Vela' })
  expect(screen.getByRole('main').contains(heading)).toBe(true)
})
