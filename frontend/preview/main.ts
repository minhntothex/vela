// Opens the case in the query string, then starts the desktop app unchanged.
import { isCase, openCase } from './cases'
import { onNotSimulated, world } from './world'

if (window.self !== window.top) document.documentElement.classList.add('framed')

const params = new URLSearchParams(window.location.search)
const id = params.get('case') ?? ''
const address = window.location.hash
openCase(isCase(id) ? id : 'approval', params.get('theme') ?? '')
// An address in the link wins over the page of the case.
if (address) window.history.replaceState(null, '', address)

const notice = document.getElementById('preview-notice')!
let hide: number | undefined
onNotSimulated(text => {
  notice.textContent = text
  window.clearTimeout(hide)
  hide = window.setTimeout(() => { notice.textContent = '' }, 6000)
})

await import('../src/main')
// The app reads its theme as soon as it is on screen, so count from then and not from here: a
// busy machine can take longer than that to draw the first page.
function started() {
  if (document.querySelector('nav')) window.setTimeout(() => { world.started = true }, 100)
  else window.setTimeout(started, 10)
}
started()
