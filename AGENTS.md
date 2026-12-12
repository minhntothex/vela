# Working on Vela

Use English for repository content. Read the [V1 plan](docs/plan.md) and the [step list](docs/steps.md) before implementation.

| Role | Branch | Worktree |
|---|---|---|
| velaX0 · PM and integration | `main` | `vela` |
| velaX1 · implementer | `velax1` | `vela-x1` |
| velaX2 · implementer | `velax2` | `vela-x2` |

## One step at a time

1. Work only on the step assigned to you by velaX0. A listed owner indicates who is expected to do the work. It does not start the step.
2. Confirm the worktree, branch, starting commit, accepted prerequisites, and files you own. Preserve unrelated changes. Coordinate shared files such as manifests, migrations, lockfiles, generated bindings, and CI configuration before editing them.
3. Implement the smallest change that meets the step's acceptance check. Add or update the relevant tests. Record reproducible evidence for experiments. Keep secrets and personal paths out of fixtures.
4. Run the step checks and `git diff --check`. Report any check that could not run, including the platform and reason. Report blockers early without silently expanding scope.
5. Stage only the assigned changes and request review from velaX0. Include the step ID, base commit, changed files, checks, actual results, and remaining risks. If the changes are already committed locally, provide that commit instead.
6. After review passes and velaX0 requests publication, commit the reviewed changes if necessary and push only your assigned branch. Report the remote branch and commit hash. Stop until the PM assigns the next step.

## Integration

- velaX0 assigns at most one active step to each implementer. Parallel assignments require satisfied dependencies and separate write scopes.
- velaX0 reviews the proposed changes against the acceptance check. After the implementer pushes, verify the remote commit matches the reviewed changes before merging it into `main`. Review any intervening changes first. Verify the combined result and reopen the affected step if integration fails.
- Only velaX0 updates the shared step list on `main`. Use the latest accepted base for dependent steps. Do not overwrite another agent's branch or discard work to synchronize it.
- Before opening the next milestone, verify the current milestone's exit check in the plan. Keep missing evidence visible. A cross-compile alone cannot establish native behavior.
- Keep backlog work out of V1 unless the user changes the scope.
