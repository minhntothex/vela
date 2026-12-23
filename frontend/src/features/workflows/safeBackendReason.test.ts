import { describe, expect, it } from 'vitest'
import { safeBackendReason } from './safeBackendReason'

describe('safeBackendReason', () => {
  it('shows the condition reasons and nothing else', () => {
    for (const reason of [
      'The prompt is empty if its conditional producer is skipped, and the step would fail.',
      "Another step's condition reads this step's output, so it cannot be skipped.",
      'Steps protected by an approval cannot be retried, even when a condition skipped that approval. Start a linked rerun.',
      'The run has too much to show in one confirmation. Shorten arguments or split the workflow.',
      'Loop limit reached. Continue with the last result or cancel the run.',
      'The stored loop rounds do not match. Start a fresh run.',
      'The loop is not waiting at its limit. Refresh the run.',
      'Editing without asking needs Claude Code with workspace-write or run-commands permission.',
      'Choose a permission level that this agent supports.',
      'Skills can be turned on for Codex only.',
      'A Claude step with MCP servers on cannot have a prompt that starts with "/".',
      "A profile's level or switches changed since this run was reviewed. Restore them or use Run again.",
      'A profile this run used was removed. Use Run again.',
      'A model or effort choice must name an enabled agent step.',
      'A model or effort chosen for the earlier run no longer fits its step. Start from the run dialog.',
      'Use previous output content from the same loop.',
      'Choose a required final-line verdict and a listed value on the unconditional last step.',
      'Choose exactly one loop stop comparison.',
      'List at least two final-line values for the loop verdict.',
      'List each final-line value only once.',
      'Choose an approval target outside the loop.',
      'Rename the step whose ID a loop generates, such as one ending in -r2 or -limit.',
    ]) {
      expect(safeBackendReason(new Error(reason))).toBe(reason)
    }
    expect(safeBackendReason(new Error('value opaque-private-marker did not match'))).toBeNull()
  })
})
