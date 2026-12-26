# Vela CLI, phase 2

[Backlog](README.md) · [Phase 1](vela-cli-phase-1.md)

The rest of what the app's windows can show and operate, except the decisions listed under [Not in scope](#not-in-scope). It builds on phase 1 and keeps its project search, output format and error codes.

## Scope

- **Projects.** List, show and add. Adding is confirmed in the app and does not trust the project.
- **Workflows.** Show, validate, export, import and duplicate. Test one step, with the same limits as [in the app](../docs/workflow.md#test-one-step).
- **Reading runs.** List and compare runs, list and read artifacts, and follow logs with `logs -f`. Comparison needs two runs of the same workflow and leaves out tests, as in the app.
- **Waiting.** `run --wait` returns when the run ends. It also says when the run needs the user: an approval, a question, a permission request, a loop limit or a usage limit.
- **Controlling runs.** Pause, resume, retry, rerun from a step and skip, under the app's rules. Pause takes effect at the next step boundary, and only steps that Vela allows can be skipped.
- **Questions.** Show and answer a waiting [agent question](../docs/workflow.md#agent-questions). An answer approves nothing.
- **Agents.** List agents and profiles, and check an installed CLI.
- **Settings.** Show storage usage and list commit identities. Both are read-only.
- **Worktrees.** Run in a Git worktree the user created, with the settings of the project it belongs to.

Resume, retry, rerun, step tests and CLI checks ask for a native confirmation today. They keep it when the request comes from the CLI.

## What Vela lacks today

- A run uses the project folder or a new worktree that Vela makes. It cannot use an existing worktree. Vela must never remove a worktree or branch the user made.
- A worktree can hold different context files and prompt files from the project folder. The review has to cover the files the run will read, so trust in the project folder is not enough by itself.
- Adding a project has no confirmation of its own, because the user picks the folder in the window.

## Not in scope

- Approving workflow approvals, permission requests, or commit and push diffs. An agent with a shell could approve itself.
- Creating or editing profiles and permission levels.
- Trusting a project.
- The form editor.
- Running without the app, which belongs to [Standalone runner and API](standalone-runner-and-api.md).

## Open points

- Pause and skip have no native confirmation, only a step in the window. An agent with a shell could skip a check that failed. Decide whether skip needs a confirmation in the app when the CLI asks for it.
- An agent with a shell could answer its own question. Decide whether that is acceptable, since the run would record it as the user's answer.
- Can changes in a user's worktree go through **Review changes**, which today covers only worktrees that Vela made?

**First question:** What must Vela review again before it runs a trusted workflow in a worktree the user created?
