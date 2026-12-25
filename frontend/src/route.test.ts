import { expect, test } from 'vitest'
import { go, goCompare, parseRoute } from './route'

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
  ['#/compare/a..b%20c', { screen: 'Executions', compare: ['a', 'b c'] }],
  ['#/compare', { screen: 'Overview' }],
  ['#/compare/a', { screen: 'Overview' }],
  ['#/compare/a..', { screen: 'Overview' }],
  ['#/compare/a..%20', { screen: 'Overview' }],
  ['#/compare/a..b..c', { screen: 'Overview' }],
  ['#/compare/a..%', { screen: 'Overview' }],
  ['#/compare/a/b..c', { screen: 'Overview' }],
])('the address "%s" names its page', (hash, route) => {
  expect(parseRoute(hash)).toEqual(route)
})

test('the address of a comparison keeps each run ID whole, and Executions leaves the page', () => {
  goCompare('a..b', 'c/d.')
  expect(parseRoute(window.location.hash)).toEqual({ screen: 'Executions', compare: ['a..b', 'c/d.'] })
  go('Executions')
  expect(window.location.hash).toBe('#/executions')
})
