# Git worktrees and pull request integrations

[Backlog](README.md)

Git worktrees, diff viewer, issue tracker and pull request integrations.

## Scope notes

- Create or switch a branch, or a worktree, for each run, and show it in the preview. V1 can do this with a command step.
- Notes on exact diff lines, sent back to the agent as feedback for a rerun. V1 has a feedback field on approvals and records feedback on a linked rerun.
- Commit and push only after an approval bound to the exact diff. V1 can place an approval before a command step but cannot bind it to a diff.

**First question:** How can a decision bind to the exact change that will be published?
