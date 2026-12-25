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

  it('allows worktree reasons and relative commit paths only', () => {
    for (const reason of [
      'Worktrees are not configured for this Vela instance.',
      "The run's worktree is gone, so this run cannot continue.",
      "Could not verify the run's worktree.",
      'Could not read the Git repository for a worktree.',
      'Could not create a Git worktree for this run.',
      'Could not compare context files with the current commit.',
      'Could not compare .mcp.json with the current commit.',
      'This project is not in a Git repository, so it cannot run in a worktree.',
      'This Git repository has no commit yet. Make a commit first, or run without a worktree.',
      'This repository is in the middle of a merge, rebase or similar Git operation. Finish it first, or run without a worktree.',
      'Bare Git repositories cannot run in a worktree.',
      'Repositories with sparse checkout enabled cannot run in a worktree.',
      "The project's working directory does not exist in the current commit. Commit it first, or run without a worktree.",
      "The project's working directory was not created in the worktree.",
      'This run does not have a Git worktree.',
      'A run that uses this worktree has not ended.',
      'This worktree is already being removed.',
      'The worktree is already gone.',
      'Vela cannot check what would be lost in this folder. Remove it in Finder instead.',
      'What would be lost has changed. Look again. Nothing was removed.',
      'The worktree could not be removed.',
      'Worktree removal confirmation is not available.',
      'Opening folders in Finder is not available.',
      'The folder does not exist.',
      'Commit .mcp.json first, or run without a worktree. It differs from the commit the worktree starts from.',
      'Commit docs/rules.md first, or run without a worktree. It differs from the commit the worktree starts from.',
    ]) {
      expect(safeBackendReason(new Error(reason))).toBe(reason)
    }
    for (const rejected of [
      'Commit /etc/passwd first, or run without a worktree. It differs from the commit the worktree starts from.',
      'Commit ../secret.md first, or run without a worktree. It differs from the commit the worktree starts from.',
      'Commit docs/../secret.md first, or run without a worktree. It differs from the commit the worktree starts from.',
      'Commit docs/rules.md\ninjected first, or run without a worktree. It differs from the commit the worktree starts from.',
    ]) {
      expect(safeBackendReason(new Error(rejected))).toBeNull()
    }
  })

  it('allows single-step test reasons and exact sample expressions only', () => {
    for (const reason of [
      'This is a test of one step. Test it again from the workflow page.',
      'A test of one step cannot be compared.',
      'Remove credentials from the samples.',
      'Samples must be UTF-8 text without NUL characters.',
      'Automatic resume is not available for a step test.',
      'That step is not in this workflow.',
      'Enable the step and save the workflow before testing it.',
      'Approval steps cannot be tested.',
      'Steps protected by an approval cannot be tested.',
      'Remove inputs that this step does not use.',
      'Supply every required sample.',
      'Remove samples that this step does not use.',
      'Choose a listed value for the sample.',
      'Choose a real run of this workflow.',
      'Supply a sample for steps.plan.outputs.plan.content.',
      'Supply a sample for previous.review_1.outputs.verdict-line.content.',
      'Remove the unused sample steps.plan.outputs.plan.content.',
      'Remove the unused sample previous.review.outputs.report.content.',
      'Choose a listed value or leave steps.review.outputs.verdict.content empty.',
      'Choose a listed value or leave previous.review.outputs.verdict.content empty.',
    ]) {
      expect(safeBackendReason(new Error(reason))).toBe(reason)
    }
    for (const rejected of [
      'Supply a sample for inputs.task.',
      'Supply a sample for steps.plan.outputs.plan.path.',
      'Supply a sample for steps.-bad.outputs.plan.content.',
      'Remove the unused sample steps.plan.outputs.plan.content with extra.',
      'Choose a listed value or leave steps.review.outputs.verdict.content\ninjected empty.',
    ]) {
      expect(safeBackendReason(new Error(rejected))).toBeNull()
    }
  })
})
