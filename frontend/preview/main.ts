// Opens the case in the query string, then starts the desktop app unchanged.
import { isCase, openCase } from './cases'
import { onNotSimulated, world } from './world'

if (window.self !== window.top) document.documentElement.classList.add('framed')

const params = new URLSearchParams(window.location.search)
const id = params.get('case') ?? ''
const chosen = openCase(isCase(id) ? id : 'approval', params.get('theme') ?? '')

const notice = document.getElementById('preview-notice')!
let hide: number | undefined
onNotSimulated(text => {
  notice.textContent = text
  window.clearTimeout(hide)
  hide = window.setTimeout(() => { notice.textContent = '' }, 6000)
})

await import('../src/main')
// By now the app has read its theme.
window.setTimeout(() => { world.started = true }, 100)

// Screens have no address of their own, so press their button once it is there.
function open() {
  const button = document.querySelector<HTMLButtonElement>(`nav button[aria-label="${chosen.screen}"]`)
  if (button) button.click()
  else window.setTimeout(open, 10)
}
if (chosen.screen) open()
