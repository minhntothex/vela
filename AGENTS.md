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
5. Commit the step on your own branch. Hand it to velaX0 with the step ID, commit hash, changed files, checks and actual results, and remaining risks. Stop until the PM requests a correction or assigns the next step.

## Integration

- velaX0 assigns at most one active step to each implementer. Parallel assignments require satisfied dependencies and separate write scopes.
- velaX0 reviews the reported commit against the acceptance check, integrates accepted changes into `main`, and verifies the combined result. If integration fails, reopen the affected step.
- Only velaX0 updates the shared step list on `main`. Use the latest accepted base for dependent steps. Do not overwrite another agent's branch or discard work to synchronize it.
- Before opening the next milestone, verify the current milestone's exit check in the plan. Keep missing evidence visible. A cross-compile alone cannot establish native behavior.
- Keep backlog work out of V1 unless the user changes the scope.
