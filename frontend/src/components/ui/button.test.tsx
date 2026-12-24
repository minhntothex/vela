import { cleanup, render, screen } from '@testing-library/react'
import { afterEach, expect, test } from 'vitest'
import { Button } from './button'

afterEach(cleanup)

test('a button keeps its variant and lets the caller override a class', () => {
  render(<Button variant="destructive" className="h-9">Deny</Button>)
  const classes = screen.getByRole('button', { name: 'Deny' }).classList
  expect(classes.contains('text-destructive')).toBe(true)
  expect(classes.contains('h-9')).toBe(true)
  expect(classes.contains('h-7')).toBe(false)
  expect(classes.contains('h-8')).toBe(false)
})
