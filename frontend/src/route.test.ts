import { expect, test } from 'vitest'
import { at, go, goCompare, goReview, parseRoute } from './route'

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
  ['#/review/run-1', { screen: 'Executions', review: 'run-1' }],
  ['#/review/a%20b%2Fc', { screen: 'Executions', review: 'a b/c' }],
  ['#/review', { screen: 'Overview' }],
  ['#/review/', { screen: 'Overview' }],
  ['#/review/%20', { screen: 'Overview' }],
  ['#/review/%', { screen: 'Overview' }],
  ['#/review/a/b', { screen: 'Overview' }],
])('the address "%s" names its page', (hash, route) => {
  expect(parseRoute(hash)).toEqual(route)
})

test('the address of a comparison keeps each run ID whole, and Executions leaves the page', () => {
  goCompare('a..b', 'c/d.')
  expect(parseRoute(window.location.hash)).toEqual({ screen: 'Executions', compare: ['a..b', 'c/d.'] })
  go('Executions')
  expect(window.location.hash).toBe('#/executions')
})

test('the address of a review belongs to Executions and leaves cleanly', () => {
  goReview('run/1 a')
  expect(parseRoute(window.location.hash)).toEqual({ screen: 'Executions', review: 'run/1 a' })
  expect(at('Executions')).toBe(false)
  go('Executions', 'run/1 a')
  expect(parseRoute(window.location.hash)).toEqual({ screen: 'Executions', id: 'run/1 a' })
})
