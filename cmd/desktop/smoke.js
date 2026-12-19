// Loaded only by the desktop_smoke test. Drive the production React controls.
async function exercise(sample) {
  const pause = () => new Promise(resolve => setTimeout(resolve, 30))
  const one = selector => document.querySelector(selector)
  const all = selector => [...document.querySelectorAll(selector)]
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
  function button(name) {
    return all('.wf button, .wf summary').find(el =>
      el.textContent.trim() === name || el.getAttribute('aria-label') === name)
  }
  async function click(name) {
    const el = await wait(name, () => {
      const found = button(name)
      return found && !found.disabled && found
    })
    el.scrollIntoView({ block: 'nearest' })
    await wait('hidden ' + name, () => visible(el))
    el.click()
    await pause()
  }
  async function fill(name, value) {
    const el = await wait(name, () => all('.wf input, .wf textarea, .wf select').find(field =>
      field.getAttribute('aria-label') === name || field.labels?.[0]?.textContent.trim().startsWith(name)))
    el.scrollIntoView({ block: 'nearest' })
    await wait('hidden field ' + name, () => !el.disabled && visible(el))
    Object.getOwnPropertyDescriptor(Object.getPrototypeOf(el), 'value').set.call(el, value)
    el.dispatchEvent(new Event(el.tagName === 'SELECT' ? 'change' : 'input', { bubbles: true }))
    await pause()
  }

  await click('+ New workflow')
  await click('Workflow settings')
  await fill('Workflow name', sample.Name)
  await click('+ Add input')
  await fill('Input name', 'task')
  await click('Workflow settings')
  for (const [i, step] of sample.Steps.entries()) {
    if (i) await fill('Add step', step.Type)
    await fill('Step ID', step.ID)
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
  one('.wf ol button').click()
  await pause()
  await click('Move down')
  await wait('dependency error', () => one('.wf [role=alert]')?.innerText.includes('before') && button('Save').disabled)
  await click('Move up')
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
  await click('Run…')
  await wait('review', () => button('Trust this version and preview')?.disabled)
  await fill('task', 'synthetic')
  await click('Trust this version and preview')
  await wait('pending plan', () => one('.wf-run')?.innerText.includes('[Pending output plan.plan]'))
  await click('Start run')
  await wait('approval', () => one('.em-header .state')?.innerText === 'Awaiting approval')
  await wait('decision', () => one('.em-decisions')?.innerText.includes('Approve and continue'))
  const id = one('.em .run-id').innerText.trim()
  all('main nav button').find(el => el.textContent.trim() === 'Workflows').click()
  await wait('editor', () => visible(one('main [aria-label="Step configuration"] h3')))
  const title = one('main h1')
  const status = one('main [role=status]')
  const navigation = all('main nav button')
  if (!visible(title) || !visible(status) || navigation.length !== 6 || !navigation.every(visible) ||
      !visible(one('main [aria-current="step"]')) || !visible(one('main [aria-label="Step configuration"] h3')) ||
      !visible(one('main button[aria-controls="output"]'))) throw new Error('shell')
  await fetch('/__rendered?' + new URLSearchParams({ id, text: title.innerText + ' | ' + status.innerText }))
}
