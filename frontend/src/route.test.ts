import { expect, test } from 'vitest'
import { parseRoute } from './route'

test.each([
  ['', { screen: 'Workflows' }],
  ['#/executions', { screen: 'Executions' }],
  ['#/agents/new', { screen: 'Agents', id: 'new' }],
  ['#/workflows/a%20b%2Fc', { screen: 'Workflows', id: 'a b/c' }],
  // Notifications use this form.
  ['#/runs/x', { screen: 'Executions', id: 'x' }],
  ['#/runs', { screen: 'Overview' }],
  ['#/nowhere', { screen: 'Overview' }],
  ['#/settings/x', { screen: 'Overview' }],
  ['#/projects/a/b', { screen: 'Overview' }],
  ['#/projects/%', { screen: 'Overview' }],
])('the address "%s" names its page', (hash, route) => {
  expect(parseRoute(hash)).toEqual(route)
})
