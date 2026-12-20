// Injected only into the desktop_profile WebView.
async function profileDesktop() {
  const one = selector => document.querySelector(selector)
  const frame = () => new Promise(resolve => requestAnimationFrame(resolve))
  function visible(el) {
    if (!el) return false
    const r = el.getBoundingClientRect()
    return r.width && r.height && el.contains(document.elementFromPoint(
      r.left + Math.min(80, r.width / 2), r.top + r.height / 2))
  }
  async function wait(label, ready) {
    const start = performance.now()
    while (!ready()) {
      if (performance.now() - start > 10000) throw Error(label)
      await frame()
    }
  }
  function stats(values) {
    const s = values.slice().sort((a, b) => a - b)
    const n = s.length
    if (!n || s[0] < 0 || !Number.isFinite(s[n - 1])) throw Error('invalid samples')
    return { n, min: s[0], median: (s[Math.floor((n - 1) / 2)] + s[Math.floor(n / 2)]) / 2,
      p95: s[Math.ceil(n * .95) - 1], max: s[n - 1] }
  }
  await wait('connection', () => visible(one('main footer .connected')) &&
    one('main footer .connected').textContent.startsWith('Desktop connected') && visible(one('main nav button')))
  await frame()
  const connected = Date.now()
  const start = Number(await (await fetch('/__seed')).text())
  if (!(start > 0 && connected >= start)) throw Error('launch clock')
  const result = { launchMs: connected - start }

  const clicks = []
  async function click(button, selected) {
    button.scrollIntoView({ block: 'nearest' })
    await wait('control', () => visible(button) && !button.disabled && !button.matches(selected))
    const before = performance.now()
    button.click()
    await wait('selection', () => button.matches(selected) && visible(button))
    await frame()
    clicks.push(performance.now() - before)
  }
  for (let i = 0; i < 5; i++) {
    for (const name of ['Overview', 'Projects', 'Executions', 'Workflows']) {
      await click(one('main nav button[aria-label="' + name + '"]'), '[aria-current="page"]')
    }
  }
  location.hash = '/runs/profile'
  const count = () => Number(one('.em-line')?.getAttribute('aria-setsize'))
  await wait('initial tail', () => count() === 200)
  for (let i = 0; i < 5; i++) {
    await click(one('.em-tabs button:last-child'), '[aria-selected="true"]')
    await click(one('.em-tabs button:first-child'), '[aria-selected="true"]')
  }
  result.interactionMs = stats(clicks)
  const view = one('.em-viewport')
  view.scrollIntoView({ block: 'nearest' })
  await wait('visible tail', () => visible(one('.em-line:last-child')))
  while (count() < 99800) {
    const before = count()
    const older = () => [...document.querySelectorAll('.em-log-controls button')]
      .find(el => el.textContent.trim() === 'Load older' && !el.disabled)
    await wait('older button at ' + before, older)
    older().click()
    await wait('pagination at ' + before, () => count() > before)
  }
  if (count() !== 99800) throw Error('seed size')

  const received = new Map()
  const stream = fetch('/__stream')
  const deadline = performance.now() + 30000
  while (received.size < 200 && performance.now() < deadline) {
    await frame()
    for (const row of view.querySelectorAll('.em-line')) {
      const match = /T_EMIT=(\d+) seq=(\d+)/.exec(row.textContent)
      if (match && !received.has(match[2]) && visible(row)) {
        received.set(match[2], Date.now() - Number(match[1]))
      }
    }
  }
  if (!(await stream).ok || count() !== 100000 || received.size !== 200) {
    throw Error('rows=' + count() + ' visible samples=' + received.size)
  }
  result.logMs = stats([...received.values()])

  const deltas = []
  const bottom = view.scrollHeight - view.clientHeight
  const first = await frame()
  let last = first
  let reachedTop = false
  do {
    view.scrollTop = bottom * Math.abs(1 - (last - first) / 5000)
    const now = await frame()
    deltas.push(now - last)
    last = now
    if (view.scrollTop < bottom * .05 && Number(one('.em-line').getAttribute('aria-posinset')) < 5000) {
      reachedTop = true
    }
  } while (last - first < 10000)
  if (!reachedTop || view.scrollTop < bottom * .95) throw Error('scroll range')
  result.frameMs = stats(deltas)
  result.fps = deltas.length * 1000 / (last - first)
  result.over16_67 = deltas.filter(ms => ms > 16.67).length
  result.pctWithin16_67 = 100 * (1 - result.over16_67 / deltas.length)
  return result
}

profileDesktop()
  .then(result => 'complete ' + JSON.stringify(result), error => 'failed ' + error.message)
  .then(report => fetch('/__result?report=' + encodeURIComponent(report)))
