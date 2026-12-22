import { describe, expect, it } from 'vitest'
import { safeBackendReason } from './safeBackendReason'

describe('safeBackendReason', () => {
  it('shows the condition reasons and nothing else', () => {
    for (const reason of [
      'The prompt is empty if its conditional producer is skipped, and the step would fail.',
      "Another step's condition reads this step's output, so it cannot be skipped.",
      'Steps protected by an approval cannot be retried, even when a condition skipped that approval. Start a linked rerun.',
      'Loop workflows cannot run yet.',
      'Use previous output content from the same loop.',
      'Choose a required final-line verdict and a listed value on the unconditional last step.',
    ]) {
      expect(safeBackendReason(new Error(reason))).toBe(reason)
    }
    expect(safeBackendReason(new Error('value opaque-private-marker did not match'))).toBeNull()
  })
})
