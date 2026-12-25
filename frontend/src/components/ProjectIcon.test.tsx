import { cleanup, fireEvent, render, waitFor } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'
import { PROJECTS_CHANGED } from '../features/shared'
import { ProjectIcon } from './ProjectIcon'

const ProjectLogo = vi.hoisted(() => vi.fn<(id: string) => Promise<string>>())
vi.mock('../bindings/github.com/minhntothex/vela/internal/app/management', () => ({ ProjectLogo }))

afterEach(() => { cleanup(); ProjectLogo.mockReset() })

const logo = 'data:image/png;base64,AAAA'

test('keeps its size on the briefcase, then shows the logo and asks once', async () => {
  ProjectLogo.mockResolvedValue(logo)
  const { container, rerender } = render(<><ProjectIcon projectID="once" size={24} /><ProjectIcon projectID="once" /></>)
  expect(container.querySelector('svg')?.getAttribute('width')).toBe('24')
  await waitFor(() => expect(container.querySelectorAll('img')).toHaveLength(2))
  const image = container.querySelector('img')!
  expect(image.getAttribute('src')).toBe(logo)
  expect(image.getAttribute('alt')).toBe('')
  expect(image.style.width).toBe('24px')
  rerender(<ProjectIcon projectID="once" />)
  expect(ProjectLogo).toHaveBeenCalledTimes(1)
})

test('asks again after the projects changed', async () => {
  ProjectLogo.mockResolvedValue('')
  render(<ProjectIcon projectID="moved" />)
  await waitFor(() => expect(ProjectLogo).toHaveBeenCalledTimes(1))
  cleanup()
  window.dispatchEvent(new Event(PROJECTS_CHANGED))
  ProjectLogo.mockResolvedValue(logo)
  const { container } = render(<ProjectIcon projectID="moved" />)
  await waitFor(() => expect(container.querySelector('img')).not.toBeNull())
})

test.each([
  ['none', () => Promise.resolve('')],
  ['failed', () => Promise.reject(new Error('unavailable'))],
])('shows the briefcase for a %s logo', async (id, answer) => {
  ProjectLogo.mockImplementation(answer)
  const { container } = render(<ProjectIcon projectID={id} />)
  await waitFor(() => expect(ProjectLogo).toHaveBeenCalledWith(id))
  await Promise.resolve()
  expect(container.querySelector('svg')?.getAttribute('aria-hidden')).toBe('true')
  expect(container.querySelector('img')).toBeNull()
})

test('falls back when the image does not decode and never shows another project\'s logo', async () => {
  ProjectLogo.mockImplementation(id => id === 'first' ? Promise.resolve(logo) : new Promise(() => {}))
  const { container, rerender } = render(<ProjectIcon projectID="first" />)
  await waitFor(() => expect(container.querySelector('img')).not.toBeNull())
  rerender(<ProjectIcon projectID="second" />)
  expect(container.querySelector('img')).toBeNull()
  rerender(<ProjectIcon projectID="first" />)
  await waitFor(() => expect(container.querySelector('img')).not.toBeNull())
  fireEvent.error(container.querySelector('img')!)
  expect(container.querySelector('img')).toBeNull()
  expect(container.querySelector('svg')).not.toBeNull()
})
