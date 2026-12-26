<h1 align="center">
  <img src="build/appicon.png" width="144" height="144" alt=""><br>
  Vela
</h1>

<p align="center">A local desktop app for running Claude Code, Codex and Antigravity in one repeatable workflow.</p>

Want Claude Code to write a plan, Codex to implement it, your test suite to check the result, and Claude Code to review it? Define those steps once. Vela passes each result to the next step, stops when a command fails, and asks you before it continues.

> **Status:** v4.0.x runs on macOS 14 or later. It is not signed with a Developer ID, and Windows is deferred. See the [changelog](CHANGELOG.md) for known limits, the [roadmap](backlogs/roadmap.md) for what comes next, and the [step list](docs/steps.md) for the evidence.

## Features

- **Agent steps.** Profiles default to read-only. In Agents, choose how much more a step may do. Claude Code can read files, edit them, or run commands, and asks before each edit and command unless you turn on **Edit without asking** for edits. Codex can edit inside its workspace sandbox with network access disabled. Antigravity asks before each edit or command and runs commands in its own sandbox. Vela works with one tested version of it.
- **What a profile loads.** A new profile loads the project's instructions, and a new Codex profile also loads skills, so the agent reads both from a folder in the first run. Turn the switches off for a folder you do not trust. MCP servers are off until you turn them on and choose them. Profiles you already have keep their settings. You can also change the model and effort of a step for one run.
- **Command steps.** Run any executable, such as your tests. A nonzero exit stops the workflow.
- **Conditions.** Run or skip a step based on an input or an earlier result. The preview shows what may be skipped and which approvals may not be asked.
- **Loops.** Repeat implementation, tests and review until the review passes, up to a limit you set. At the limit the run pauses for your decision.
- **Usage limits.** When an agent hits a usage or credit limit, the run pauses and keeps its work so you can resume it, or let Vela resume read-only steps after the reset.
- **Approval steps.** Review the evidence, then approve or reject the next action. Rejecting prevents the protected action.
- **Exact handoff.** Each step receives the saved output of the steps before it. You can inspect what the next step will get.
- **Local workspaces.** Add a project folder, set its context files, and reuse workflows across projects. Removing a project never touches your source files.
- **Workflow editor.** Reorder steps, validate references as you edit, and import or export workflows as YAML.

Vela does not bundle the agents. Install Claude Code, Codex or Antigravity yourself and sign in to each. Local storage does not make model execution offline.

## Build from source

Building needs Git, Go 1.26 or later, Node.js, and pnpm 8.15.9.

```sh
git clone https://github.com/minhntothex/vela.git
cd vela
(cd frontend && pnpm install --frozen-lockfile && pnpm build)
go build -mod=readonly -tags production -trimpath -o vela ./cmd/desktop
./vela
```

The build embeds `frontend/dist`, so run the frontend build first. Finder and Explorer may not see the same `PATH` as your terminal. On macOS, a Vela opened from Finder or the Dock therefore runs your login shell once, including your shell startup files, and takes `PATH` and nothing else from it. Vela can find the agents from the **Agents** screen, where you can also set their paths by hand.

## A typical run

1. Open a workflow, choose **Run**, pick a project and describe the task.
2. Claude Code writes a plan. Codex receives it and edits the workspace.
3. A command runs your tests.
4. Claude Code reviews the changes.
5. You read the review and the test evidence, then approve or ask for changes. Changes invalidate the results and approvals that depend on them.

The [sample workflow](docs/examples/feature.yaml) defines these steps. [Workflow format](docs/workflow.md) explains the syntax, and the [loop example](docs/examples/loops.yaml) repeats implementation, tests and review until the review passes. If its rounds run out, the run pauses for you to [continue or cancel](docs/workflow.md#at-the-round-limit).

## Development

Vela uses Go, Wails v3, React, TypeScript, and SQLite. Run the checks for each side from the repository root.

```sh
go vet ./... && go test ./...
cd frontend && pnpm typecheck && pnpm test
```

To work on the interface, run `pnpm dev` in `frontend/`. The [browser preview](docs/design/ui-redesign/plan.md#browser-preview) shows the screens with invented data and no backend.

Work follows one [step](docs/steps.md) at a time. Read the [team workflow](AGENTS.md) before you start.

## Documentation

| Question | Document |
| --- | --- |
| What can a developer do in V1? | [Product scope](docs/product.md) |
| Where does each responsibility belong? | [Architecture](docs/architecture.md) |
| How do execution, approval, and recovery work? | [Technical design](docs/technical.md) |
| How will we measure it? | [Testing and performance](docs/testing.md) |
| What is deferred? | [Backlog](backlogs/README.md) |

The full index is in [docs/README.md](docs/README.md).
