import { act, cleanup, renderHook } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'
import { useAppearance } from './Management'

vi.mock('../bindings/github.com/minhntothex/vela/internal/app/management', () => ({
  Settings: async () => ({ theme: 'system' }),
}))
vi.mock('../bindings/github.com/minhntothex/vela/internal/app/local', () => ({ SetTheme: async () => {} }))

afterEach(() => { cleanup(); vi.unstubAllGlobals() })

test('the System theme follows the operating system while the app is open', async () => {
  const listeners = new Set<() => void>()
  const system = {
    matches: false,
    addEventListener: (_: string, listener: () => void) => listeners.add(listener),
    removeEventListener: (_: string, listener: () => void) => listeners.delete(listener),
  }
  vi.stubGlobal('matchMedia', () => system)
  const change = (dark: boolean) => act(() => { system.matches = dark; listeners.forEach(listener => listener()) })
  const dark = () => document.documentElement.classList.contains('dark')

  const { result, unmount } = renderHook(() => useAppearance())
  await act(async () => {})
  expect(dark()).toBe(false)
  change(true)
  expect(dark()).toBe(true)

  act(() => result.current[1]('Light'))
  expect(dark()).toBe(false)
  expect(listeners.size).toBe(0)

  act(() => result.current[1]('System'))
  expect(dark()).toBe(true)
  unmount()
  expect(listeners.size).toBe(0)
})
