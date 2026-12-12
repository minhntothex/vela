# V1 implementation plan

[Documentation](README.md) · [Product scope](product.md) · [Test criteria](testing.md)

Build a working execution path before expanding the editor. Each milestone ends with a demonstrable result. Follow the [step list](steps.md) for owners, prerequisites, and acceptance checks. The [team workflow](../AGENTS.md) defines dispatch, review, and integration.

| Milestone | Work | Exit check |
|---|---|---|
| M0 · Feasibility | Build a minimal Wails app on macOS and Windows. Probe installed Codex and Claude Code versions. Compare completion signals, permissions, output, interruption, and packaging. | Launch from the desktop on both systems. Capture one successful and one interrupted turn per provider, plus baseline startup and memory measurements. Record protocol decisions and gaps. |
| M1 · Foundation | Set up Go, Wails, React, TypeScript, local migrations, settings, redaction, and CI for both systems. | Open a fresh database, migrate, close, and reopen it. A rollback test preserves existing data. The engine tests run without Wails. |
| M2 · Agent and command execution | Implement process ownership, fake CLIs, real adapters, command execution, timeouts, and structured results. | Distinguish success, failure, interruption, and an accepted prompt. Cancel a child that starts a grandchild. Preserve diagnostics without leaving owned processes running. |
| M3 · Sequential workflows | Parse YAML, validate inputs, snapshot definitions, resolve templates, store artifacts, and schedule steps in order. | Run the sample through review with fake CLIs. Verify the plan reaches implementation and a missing artifact blocks the next step. Stop safely at the approval gate. |
| M4 · Decisions and recovery | Persist attempts, enforce workspace ownership, handle decisions, pause, cancel, retry, rerun, and recover interrupted runs. | Restart at a checkpoint, reject stale evidence, and complete an approved run. An uncertain external action never repeats automatically. |
| M5 · Desktop management | Implement project selection, profiles, workflow editor, prompts, import and export, settings, trust review, and the run dialog. | Create and validate the sample through the UI. Reordering a dependency shows an error. Export and import preserve its meaning. |
| M6 · Execution experience | Add overview, notifications, live monitor, history, decision controls, artifact previews, log search, and export. | Run the sample using the desktop UI, reload while it runs, inspect a failed attempt, and complete a linked rerun. |
| M7 · Release readiness | Profile, fix bottlenecks, exercise fault recovery, test installers, and record results on both systems. | Complete the [acceptance suite](testing.md), review performance results and outstanding gaps, then verify installation and first launch on clean machines. |

## First experiment

Run a controlled task in a disposable workspace. Ask Claude Code for a short plan and feed the captured response to Codex. Save a sanitized event trace for each provider. Repeat with an interrupted request and a missing executable. Confirm that a successful response can be correlated with exactly one attempt.

Record each CLI version, launch method, authentication observation, available permission modes, final event, exit behavior, cancellation behavior, and OS. If a feature cannot be verified, show it as unavailable or unknown.

## Decisions to close before release

| Decision | When | Evidence |
|---|---|---|
| CLI protocols, supported versions, and packaging prerequisites | M0 | Repeatable native probes and sanitized fixtures |
| Workflow storage and import semantics | M3 | Round-trip tests, prompt snapshot tests, and [sample](examples/feature.yaml) |
| Workspace change detection and retry classification | M4 | Recovery tests with dirty files and uncertain side effects |
| Performance budgets and minimum supported OS versions | M7 | Measurements on named machines and installer smoke tests |

Track deferred capabilities in the [backlog](../backlogs/README.md).
