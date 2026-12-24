// Shows a case in a window of a fixed size, for a browser that cannot be made that small.
export const sizes = ['640x520', '1200x800']

const params = new URLSearchParams(window.location.search)
const chosen = { case: params.get('case') ?? '', theme: params.get('theme') ?? 'light', size: params.get('size') ?? '' }
if (!sizes.includes(chosen.size)) chosen.size = sizes[0]

const frame = document.querySelector('iframe')!
;[frame.width, frame.height] = chosen.size.split('x')
frame.src = 'app.html?' + new URLSearchParams({ case: chosen.case, theme: chosen.theme }) + window.location.hash

document.querySelector('nav')!.append(...[
  ...sizes.map(size => ({ text: size, change: { size }, current: size === chosen.size })),
  ...['light', 'dark'].map(theme => ({ text: theme, change: { theme }, current: theme === chosen.theme })),
  { text: 'All cases', change: undefined, current: false },
].map(({ text, change, current }) => {
  const link = document.createElement('a')
  link.href = change ? 'frame.html?' + new URLSearchParams({ ...chosen, ...change }) + window.location.hash : './'
  link.textContent = text
  if (current) link.setAttribute('aria-current', 'true')
  return link
}))
