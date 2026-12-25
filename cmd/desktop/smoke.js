// Loaded only by the desktop_smoke test. Drive the production React controls.
// The host times each pause: WebKit slows timers in a hidden window to about one a second.
function pause() { return fetch('/__pause', { cache: 'no-store' }) }
function one(selector) { return document.querySelector(selector) }
function all(selector) { return [...document.querySelectorAll(selector)] }
function visible(el) {
  if (!el) return false
  const rect = el.getBoundingClientRect()
  return rect.width > 0 && rect.height > 0 &&
    el.contains(document.elementFromPoint(rect.x + rect.width / 2, rect.y + rect.height / 2))
}
async function wait(label, find) {
  for (let i = 0; i < 400; i++) {
    const el = find()
    if (el) return el
    await pause()
  }
  throw new Error(label)
}
function button(name, scope = '.wf') {
  return all(scope + ' button, ' + scope + ' summary').find(el =>
    el.textContent.trim() === name || el.getAttribute('aria-label') === name)
}
async function press(el, name) {
  el.scrollIntoView({ block: 'nearest' })
  await wait('hidden ' + name, () => visible(el))
  el.click()
  await pause()
}
async function click(name, scope) {
  await press(await wait(name, () => {
    const found = button(name, scope)
    // matches() also sees a disabled fieldset, where button.disabled stays false and the click is dropped.
    return found && !found.matches(':disabled') && found
  }), name)
}
// Run… opens a menu of the projects, which stands outside the screen in the page.
async function openRun() {
  await click('Run…')
  await press(await wait('project', () => all('[data-slot="search-menu"] li button')
    .find(el => el.textContent.startsWith('Synthetic'))), 'project')
}
async function set(el, value) {
  Object.getOwnPropertyDescriptor(Object.getPrototypeOf(el), 'value').set.call(el, value)
  el.dispatchEvent(new Event(el.tagName === 'SELECT' ? 'change' : 'input', { bubbles: true }))
  await pause()
}
async function fill(name, value) {
  const el = await wait(name, () => all('.wf input, .wf textarea, .wf select').find(field =>
    field.getAttribute('aria-label') === name || field.labels?.[0]?.textContent.trim().startsWith(name)))
  el.scrollIntoView({ block: 'nearest' })
  await wait('hidden field ' + name, () => !el.matches(':disabled') && visible(el))
  await set(el, value)
}

function key(el, name, options) {
  el.dispatchEvent(new KeyboardEvent('keydown', { key: name, bubbles: true, cancelable: true, ...options }))
}
// A typed ID reaches the draft on Enter, as on leaving the field.
async function rename(id) {
  await fill('Step ID', id)
  key(one('.wf input[aria-label="Step ID"]'), 'Enter')
  await wait('step ' + id, () => one('.wf [data-step][aria-current="step"] strong')?.textContent === id)
}
// Its menu opens on a key, not on click(), and stands outside the screen in the page.
async function addStep(type) {
  const opener = await wait('Add step', () => button('Add step'))
  opener.scrollIntoView({ block: 'nearest' })
  await wait('hidden Add step', () => visible(opener))
  key(opener, 'Enter')
  await press(await wait(type, () => all('[role="menuitem"]').find(el => el.textContent.trim().toLowerCase() === type)), type)
  await wait(type + ' added', () => !one('[role="menu"]') && one('.wf input[aria-label="Step ID"]') === document.activeElement)
}
// Alt and an arrow move the current row.
async function move(arrow) {
  const row = await wait('current step', () => one('.wf [data-step][aria-current="step"]'))
  row.scrollIntoView({ block: 'nearest' })
  await wait('hidden step row', () => visible(row))
  key(row, arrow, { altKey: true })
  await pause()
}

// A heading squeezed to one letter a line is taller than it is wide.
async function headings(selector) {
  const found = await wait(selector, () => all(selector).length && all(selector))
  for (const legend of found) {
    const r = legend.getBoundingClientRect()
    if (r.height > r.width) throw new Error('heading written down the page: ' + legend.textContent)
  }
}

async function exercise(sample) {
  await click('+ New workflow')
  await click('Workflow settings')
  await fill('Workflow name', sample.Name)
  await click('+ Add input')
  await fill('Input name', 'task')
  await click('Done')
  for (const [i, step] of sample.Steps.entries()) {
    if (i) await addStep(step.Type)
    await rename(step.ID)
    if (step.Agent) {
      await fill('Agent', step.Agent)
      await fill('Prompt', step.Prompt)
    }
    if (step.Executable) {
      await fill('Executable', step.Executable)
      for (const [n, arg] of step.Args.entries()) {
        await click('+ Add argument')
        await fill('Argument ' + (n + 1), arg)
      }
    }
    if (step.Target) {
      await fill('Target step ID', step.Target)
      await fill('Action', step.Action)
      await fill('Reason', step.Reason)
      for (const [n, evidence] of step.Evidence.entries()) {
        await click('+ Add evidence')
        await fill('Evidence ' + (n + 1), evidence)
      }
    }
    if (step.Outputs) {
      await click('Outputs (0)')
      for (const [name, out] of Object.entries(step.Outputs)) {
        await click('+ Add output')
        await fill('Output name', name)
        await fill('Artifact filename', out.Filename)
      }
    }
    if (step.Timeout) {
      await click('Execution settings')
      await fill('Timeout (seconds)', step.Timeout / 1e9)
      await fill('Maximum attempts', step.Retry.MaxAttempts)
    }
  }
  one('.wf ol [data-step]').click()
  await pause()
  await move('ArrowDown')
  await wait('dependency error', () => one('.wf [role=alert]')?.innerText.includes('before') && button('Save').disabled)
  await move('ArrowUp')
  await click('Validate')
  await wait('validation', () => one('.wf header small')?.innerText === 'Valid · Unsaved')
  await click('Save')
  await wait('save', () => one('.wf header small')?.innerText === 'Saved locally')
  await click('Workflows')
  await click('Export')
  const yaml = await wait('export', () => one('.wf textarea')?.value)
  await click('Close')
  await click('Import YAML')
  await fill('Workflow YAML', yaml)
  await click('Import copy')
  await wait('import', () => one('.wf header small')?.innerText.includes('Imported locally'))
  await openRun()
  await wait('review', () => button('Trust this version and preview')?.disabled)
  await fill('task', 'synthetic')
  await click('Trust this version and preview')
  await wait('pending plan', () => one('.wf-run')?.innerText.includes('[Pending output plan.plan]'))
  await click('Start run')
  await wait('approval', () => one('.em-header .state')?.innerText === 'Awaiting approval')
  await wait('decision', () => one('.em-decisions')?.innerText.includes('Approve and continue'))
  const id = one('.em .run-id').innerText.trim()
  // Back returns to the editor the run was started from; the Workflows button goes to the list.
  history.back()
  await wait('editor', () => visible(one('main [aria-label="Step configuration"] .step-heading h3')))
  const title = one('main h1')
  const status = one('main [role=status]')
  const navigation = all('main nav button')
  if (!visible(title) || !visible(status) || navigation.length !== 6 || !navigation.every(visible) ||
      !visible(one('main [aria-current="step"]')) || !visible(one('main [aria-label="Step configuration"] .step-heading h3')) ||
      !visible(one('main button[aria-controls="output"]'))) throw new Error('shell')
  await fetch('/__rendered?' + new URLSearchParams({ id, text: title.innerText + ' | ' + status.innerText }))
}

// A loop workflow at the default width: the editor, the preview, one run that
// passes and one that reaches its limit and is continued.
async function exerciseLoops(yaml) {
  const shown = async (label, selector, text) => wait(label, () => {
    const el = all(selector).find(item => item.innerText.includes(text))
    el?.scrollIntoView({ block: 'nearest' })
    return visible(el) && el
  })
  await click('Import YAML')
  await fill('Workflow YAML', yaml)
  await click('Import copy')
  await wait('import', () => one('.wf header small')?.innerText.includes('Imported locally'))

  await click('Workflow settings')
  const editor = await wait('loop editor', () => one('.wf-repeat fieldset'))
  await headings('.wf-repeat legend')
  for (const field of editor.querySelectorAll('input, select, button')) {
    field.scrollIntoView({ block: 'nearest' })
    await wait('hidden loop field', () => visible(field))
  }
  const values = [...editor.querySelectorAll('input, select')].map(field => field.value).join()
  if (values !== 'rounds,fix,review,verdict,stop,PASS,3') throw new Error('loop editor shows ' + values)
  if (editor.scrollWidth > editor.clientWidth) throw new Error('loop editor overflows')
  await click('Done')

  const start = async (mode, preview) => {
    await openRun()
    await fill('mode', mode)
    await click(preview)
    const summary = await shown('loop preview', '.wf-run [aria-label="Loops"]', 'Loop rounds · fix to review · up to 3 rounds')
    const totals = [...summary.querySelectorAll('dd')].map(item => item.textContent).join(' | ')
    if (totals !== 'At most 3 | At most 2 min 10 s | fix') throw new Error('loop totals ' + totals)
    const rows = all('.wf-run section > strong').map(item => item.textContent).join(' | ')
    if (rows !== 'fix · Round 1 | fix · Rounds 2–3 | review · Rounds 1–3 | after') throw new Error('preview rows ' + rows)
    await click('Start run')
  }
  const finished = async () => {
    await wait('completed', () => one('.em-header .state')?.innerText === 'Completed')
    return one('.em .run-id').innerText.trim()
  }

  await start('once', 'Trust this version and preview')
  const passed = await finished()
  await shown('round heading', '.em-round', 'Loop rounds · Round 2 of 3')
  await shown('collapsed rounds', '.em-round', 'Round 3 was not needed: a round passed.')
  await shown('passed result', '.em-round', 'Passed in round 2')
  await press(await wait('round 2 step', () => all('.em-steps ol button')
    .find(item => item.innerText.includes('review · round 2'))), 'round 2 step')
  await click('Artifacts (2)', '.em')
  await shown('round 2 report', '.em-artifact-preview', 'No findings')

  history.back()
  await start('stuck', 'Preview run')
  await shown('limit panel', '.em-limit', 'Loop rounds used all 3 rounds')
  await shown('last verdict', '.em-limit', 'Last verdict: CHANGES')
  await shown('hand edit warning', '.em-limit', 'that prevents continuing')
  await shown('last report', '.em-artifact-preview', 'Findings remain')
  const limit = one('.em .run-id').innerText.trim()
  const controls = all('.em-controls button').map(item => item.textContent).join()
  if (controls !== 'Continue with last result,Cancel run') throw new Error('limit controls ' + controls)
  await click('Continue with last result', '.em')
  await click('Confirm', '.em-confirm')
  await finished()
  await shown('continued result', '.em-round', 'Continued with the last result')
  if (document.documentElement.scrollWidth > window.innerWidth) throw new Error('monitor overflows')

  await fetch('/__rendered?' + new URLSearchParams({ passed, limit, text: 'loops | ' + window.innerWidth }))
}

// An optional input left empty, in the narrow layout: one step and one approval
// are skipped by their conditions.
async function exerciseConditions(yaml, literal) {
  const expect = async (label, selector, text) =>
    wait(label, () => one(selector)?.innerText.includes(text))
  await click('Import YAML')
  await fill('Workflow YAML', yaml)
  await click('Import copy')
  await wait('import', () => one('.wf header small')?.innerText.includes('Imported locally'))
  await headings('.wf legend')
  await openRun()
  await click('Trust this version and preview')
  await expect('skipped step', '.wf-run', 'Will be skipped · Depends on inputs.ticket (test: present)')
  await expect('unchecked row', '.wf-run', 'Command not checked.')
  await expect('bypass', '.wf-run', 'Approval confirm will not be asked before step check.')
  const box = await wait('acknowledgement', () => one('.wf-run input[type=checkbox]'))
  if (!button('Start run').disabled) throw new Error('start allowed before acknowledgement')
  if (one('.wf-run').innerHTML.includes(literal)) throw new Error('compared value in preview')
  await press(box, 'acknowledgement')
  if (!box.checked || button('Start run').disabled) throw new Error('start blocked after acknowledgement')
  await click('Start run')

  await wait('completed', () => one('.em-header .state')?.innerText === 'Completed')
  const id = one('.em .run-id').innerText.trim()
  const select = await wait('narrow layout', () => {
    const el = one('.em select[aria-label="Selected step"]')
    return visible(el) && el
  })
  const reason = async (step, text) => {
    await set(select, step)
    await wait('reason for ' + step, () => {
      const note = all('.em-inline-note').find(el => el.innerText.includes(text))
      note?.scrollIntoView({ block: 'nearest' })
      return visible(note)
    })
  }
  await reason('intake', 'Its condition was not met. Failed check: inputs.ticket (test: present).')
  await click('Resolved inputs', '.em')
  await expect('resolved inputs', '.em-inputs', 'Skipped by a condition. Its inputs were not resolved.')
  await reason('confirm', 'Failed check: inputs.ticket (test: equals). Its target step check could run without this approval.')
  await click('Run again', '.em')
  await expect('control skips', '.em-confirm', 'Steps skipped by a condition')
  await expect('control bypass', '.em-confirm', 'Approval confirm will not be asked before step check.')
  const confirm = button('Confirm', '.em-confirm')
  confirm.scrollIntoView({ block: 'nearest' })
  await wait('hidden control confirmation', () => visible(confirm))
  if (one('.em').innerHTML.includes(literal)) throw new Error('compared value in monitor')
  await fetch('/__rendered?' + new URLSearchParams({ id, text: 'conditions | ' + window.innerWidth }))
}

// A profile above read-only with a switch: change its model for one run, check
// the preview, then measure the question about a long command before allowing it.
async function exerciseQuestion(yaml) {
  const picture = async name => {
    await pause()
    await fetch('/__picture?name=' + name)
  }
  await click('Agents', 'main nav')
  await click('Runner', '.management')
  await headings('.management .choices legend')
  await picture('profile')
  one('.management fieldset.choices').scrollIntoView({ block: 'start' })
  await picture('profile-levels')

  await click('Workflows', 'main nav')
  await click('Import YAML')
  await fill('Workflow YAML', yaml)
  await click('Import copy')
  await wait('import', () => one('.wf header small')?.innerText.includes('Imported locally'))
  await openRun()
  const summary = await wait('model control', () => one('.wf-run details summary'))
  if (summary.parentElement.open || !summary.textContent.includes('Model: sonnet · Effort: low'))
    throw new Error('closed model control shows ' + summary.textContent)
  await press(summary, 'model control')
  const [model, effort] = summary.parentElement.querySelectorAll('select')
  await set(model, 'opus')
  await set(effort, 'max')
  if (!summary.textContent.includes('Model: opus · Effort: max · Changed for this run'))
    throw new Error('changed model control shows ' + summary.textContent)
  summary.scrollIntoView({ block: 'start' })
  await picture('models')

  const previewed = () => wait('preview row', () => all('.wf-run section')
    .find(section => section.querySelector(':scope > strong')?.textContent === 'build'))
  await click('Trust this version and preview')
  await previewed()
  // Going back discards the preview; the choice stays for the next one.
  await click('Edit inputs and models')
  await wait('discarded preview', () => !button('Start run') && one('.wf-run details summary'))
  await click('Preview run')
  const row = await previewed()
  for (const text of ['Run commands', 'Also loads: Project instructions', 'Model: opus · Effort: max · Chosen for this run']) {
    if (!row.innerText.includes(text)) throw new Error('preview row lacks ' + text + ': ' + row.innerText)
  }
  await picture('preview')
  await click('Start run')
  await wait('question', () => one('.em-question'))

  const rect = el => el.getBoundingClientRect()
  const inside = el => {
    const r = rect(el)
    return r.width > 0 && r.left >= 0 && r.top >= 0 && r.right <= innerWidth && r.bottom <= innerHeight
  }
  // The centre and points near the corners, so a clipped element does not pass.
  const hit = el => {
    const r = rect(el)
    return [[0.5, 0.5], [0, 0], [1, 0], [0, 1], [1, 1]].every(([x, y]) =>
      el.contains(document.elementFromPoint(r.left + 6 + (r.width - 12) * x, r.top + 6 + (r.height - 12) * y)))
  }
  const round = el => [rect(el).left, rect(el).top, rect(el).width, rect(el).height].map(Math.round)
  const resize = async (width, height) => {
    await fetch('/__size?' + new URLSearchParams({ width, height }))
    let last = '', same = 0
    await wait('resize', () => {
      const now = innerWidth + 'x' + innerHeight
      same = now === last ? same + 1 : 0
      last = now
      return same > 10
    })
  }
  const measure = async () => {
    // Nothing is scrolled into view first: this is the panel as it opens.
    one('.em-decisions').scrollTop = 0
    await pause()
    const box = one('.em-question'), panel = one('.em-decisions')
    const note = all('.em-decisions small').find(el => el.innerText.includes('Not all of it is visible'))
    const allow = button('Allow tool', '.em'), deny = button('Deny tool', '.em')
    box.scrollTop = box.scrollHeight
    const scrolled = Math.round(box.scrollTop)
    box.scrollTop = 0
    return {
      window: [innerWidth, innerHeight], allow: round(allow), deny: round(deny), question: round(box),
      questionContent: [box.clientHeight, box.scrollHeight, scrolled], panelContent: [panel.clientHeight, panel.scrollHeight],
      failed: Object.entries({
        allow: inside(allow) && hit(allow),
        deny: inside(deny) && hit(deny),
        ownScroll: box.scrollHeight > box.clientHeight && scrolled > 0,
        note: Boolean(note) && inside(note) && hit(note),
        question: inside(box) && box.clientHeight >= 40,
      }).filter(([, ok]) => !ok).map(([name]) => name),
    }
  }
  const report = value => fetch('/__measured?' + new URLSearchParams({ data: JSON.stringify(value) }))
  const failures = []
  const check = async (width, height, name) => {
    await resize(width, height)
    const result = await measure()
    await report({ size: width + 'x' + height, ...result })
    if (result.failed.length) failures.push(width + 'x' + height + ' ' + result.failed.join())
    if (name) await picture(name)
  }
  await check(1200, 800, 'question')
  // The smallest window the app allows. The host checks that it is the minimum.
  await check(640, 520, 'question-small')
  await fetch('/__minimum')

  // Contrast of the command on its own background, in both themes.
  await resize(1200, 800)
  const canvas = document.createElement('canvas').getContext('2d', { willReadFrequently: true })
  const channels = color => {
    canvas.clearRect(0, 0, 1, 1)
    canvas.fillStyle = color
    canvas.fillRect(0, 0, 1, 1)
    return [...canvas.getImageData(0, 0, 1, 1).data]
  }
  const luminance = color => color.slice(0, 3).map(v => v / 255)
    .map(v => v <= 0.04045 ? v / 12.92 : ((v + 0.055) / 1.055) ** 2.4)
    .reduce((sum, v, i) => sum + v * [0.2126, 0.7152, 0.0722][i], 0)
  for (const theme of ['Light', 'Dark']) {
    // The theme switch is on Settings only; Back returns to the run and its question.
    await click('Settings', 'main nav')
    await click(theme + ' theme', 'main')
    await wait(theme + ' theme', () => one('main').dataset.theme === theme)
    history.back()
    await wait('question', () => one('.em-question'))
    await pause()
    const style = getComputedStyle(one('.em-question'))
    const text = channels(style.color), back = channels(style.backgroundColor)
    const [low, high] = [luminance(text), luminance(back)].sort((a, b) => a - b)
    const ratio = Math.round((high + 0.05) / (low + 0.05) * 100) / 100
    await report({ theme, text, back, ratio })
    if (back[3] !== 255 || ratio < 4.5) failures.push(theme + ' contrast ' + ratio)
    await picture('question-' + theme.toLowerCase())
  }

  if (failures.length) throw new Error('question layout: ' + failures.join('; '))

  await resize(1200, 800)
  await click('Allow tool', '.em')
  await wait('completed', () => one('.em-header .state')?.innerText === 'Completed')
  await picture('completed')
  const id = one('.em .run-id').innerText.trim()
  await fetch('/__rendered?' + new URLSearchParams({ id, text: 'question | ' + one('.em-header .state').innerText }))
}
