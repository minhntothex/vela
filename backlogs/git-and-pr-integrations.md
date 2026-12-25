# Git worktrees and pull request integrations

[Backlog](README.md)

Git worktrees, diff viewer, issue tracker and pull request integrations.

## Worktrees and approved commits

- Create a worktree for each run, and show it in the preview. V1 can do this with a command step.
- Commit and push only after an approval bound to the exact diff. V1 can place an approval before a command step but cannot bind it to a diff.
- The approval shows that diff and the [commit identity](commit-identity.md).

**Design:** [Worktrees and approved commits](../docs/design/worktrees.md) binds the decision to a Git tree.

## Other scope notes

- Create or switch a branch for a run without a worktree, and show it in the preview. V1 can do this with a command step.
- Notes on exact diff lines, sent back to the agent as feedback for a rerun. V1 has a feedback field on approvals and records feedback on a linked rerun.
- Issue tracker and pull request integration.
