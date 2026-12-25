import { expect, test } from 'vitest'

test('a frame link gives its case a window of the asked size, and only a listed one', async () => {
  document.body.innerHTML = '<nav></nav><iframe></iframe>'
  window.history.replaceState(null, '', '/frame.html?case=history&theme=dark&size=9x9')
  await import('./frame')
  const frame = document.querySelector('iframe')!
  expect([frame.width, frame.height]).toEqual(['640', '520'])
  expect(frame.getAttribute('src')).toBe('app.html?case=history&theme=dark')
  expect(document.querySelector('a[href*="1200x800"]')?.getAttribute('href'))
    .toBe('frame.html?case=history&theme=dark&size=1200x800')
})
