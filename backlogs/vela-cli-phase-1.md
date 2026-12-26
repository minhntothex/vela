# Vela CLI, phase 1

[Backlog](README.md) · [Phase 2](vela-cli-phase-2.md)

A `vela` command that starts and follows runs from a project folder in the terminal. It talks to the running app, which alone owns runs. If the app is not running, the command says so and exits with an error.

## Scope

### Finding the project

- Resolve symlinks in the current directory, then walk up to the nearest registered project folder. The nearest one wins. `--project` overrides the search.
- A folder with no registered project is an error that says how to add it in the app. The CLI never adds or trusts a folder silently.
- An unregistered Git worktree is an error that names the worktree. The walk must not go past the top of a linked worktree, or a worktree kept inside a project folder would run in the main checkout. This covers the worktrees Vela makes for its own runs.
- Print the project and the full path the run will use before asking for confirmation. A run uses the project's working directory, which can differ from the current directory.

### Commands

| Command | What it does |
|---|---|
| `vela status` | Active runs and pending decisions of the project |
| `vela workflow list` | Saved workflows. They are shared by all projects |
| `vela run <workflow>` | Ask the app to start a run, with values for its inputs |
| `vela runs show <run>` | Status, steps and attempts of one run |
| `vela logs <run>` | Saved logs of a run |
| `vela cancel <run>` | Cancel a run |

`<workflow>` is a name or an ID. Names do not have to be unique, so a name that matches several workflows is an error that lists their IDs.

`run` only sends a request. The preview, the approval bypass warning and the confirmation stay in the app. A workflow that is not yet trusted for the project must be reviewed there first.

### Output

`--json` and stable exit and error codes from the first version, in the [output format](standalone-runner-and-api.md#output-formats) already described. Scripts depend on them, so later changes only add to them.

## What Vela lacks today

- The app has no channel for another process. It needs a local one that only the same macOS user can reach.
- Nothing stops two copies of the app from running. The CLI needs one clear owner to talk to.
- The app holds one pending run preview at a time. A request from the CLI must not replace the preview a user is reading.
- Errors are messages without codes.

## Not in scope

- Approving workflow approvals, permission requests, or commit and push diffs. An agent with a shell could approve itself.
- Creating or editing profiles and permission levels.
- Trusting a project.
- The form editor.
- Running without the app, which belongs to [Standalone runner and API](standalone-runner-and-api.md).

## Open points

- [KubeVela](https://kubevela.io/docs/installation/kubernetes/) and [go-vela](https://go-vela.github.io/docs/reference/cli/install) also install a command named `vela`. Decide whether to keep the name, and what the installer does when one is already there.
- How long does `run` wait for the confirmation, and what does it return when the user declines or does not answer?
- Cancel has no native confirmation in the app, only a step in the window. Decide whether the CLI cancels at once, since an agent with a shell could cancel a run too.

**First question:** How does the CLI reach the running app, and how does the app check who is asking?
