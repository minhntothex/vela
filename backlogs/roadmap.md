# Roadmap

[Backlog](README.md)

This file is the only place that assigns work to a version. Item files do not repeat it.

## v1.0.0

The V1 scope in the [product document](../docs/product.md). Progress is tracked in the [step list](../docs/steps.md).

## v1.0.1

Fixes only, from the X2 audit and the M7.5 and M7.10 evidence.

- Say which cause blocked a run preview, a save or an import, instead of one generic message.
- Refuse environment references and `workspace-write` at save time when the run cannot honour them, and hide or remove the Settings "Default shell" and "Maximum attempts" until they take effect.
- Show only Codex models the account can use, or report the provider's rejection in the run log.
- Accept newer patch versions of Claude Code and Codex for Interrupt, with a check against the live CLI.
- Fix stale claims in the README, product, technical and testing documents.
- Show a visible status when deferred recovery keeps retrying, and an error when profiles fail to load.

## v1.1.0

Versions v1.1.0 to v1.4.0 serve one goal: run the workflows you want. Everything else waits. Each is small enough to review and release alone, in this order.

Easier authoring. No engine change.

- [Insert variable menu](insert-variable-menu.md)
- Edit a workflow's YAML in the app.
- Share Check CLI results between profiles that use the same agent and executable.

## v1.2.0

- [Conditions](dependency-graphs.md#conditions), without the rest of dependency graphs. A design note comes first because skipped steps change what later steps may reference.

## v1.3.0

- [Bounded loops](bounded-loops.md), for implement, review and fix rounds. It builds on conditions and needs its own design note for checkpoints, replay and rerun. [Design](../docs/design/loops.md).

## v1.4.0

- [Agent capability profiles](agent-capability-profiles.md). [Design](../docs/design/capabilities.md).

## v1.4.3

Fixes only. See the [steps](../docs/steps.md#long-codex-messages-and-steady-interface-tests).

- Codex prompts and messages over 256 KiB.
- Interface tests that fail on a busy machine.

## v2.0.0

- [UI redesign](ui-redesign.md) with Tailwind CSS and shadcn/ui on the existing React app. [Plan](../docs/design/ui-redesign/plan.md).

## v3.0.0

One release, not split into minor versions, in this order. Each feature gets its own analysis and plan before it is built.

- [Usage limit handling](usage-limit-handling.md). [Design](../docs/design/usage-limits.md).
- [Run comparison](run-comparison.md). [Design](../docs/design/run-comparison.md).
- [Worktrees and approved commits](git-and-pr-integrations.md#worktrees-and-approved-commits): a worktree per run, and commit and push only after an approval bound to the exact diff. The rest of Git and PR integrations stays in Next.
- [Commit identity](commit-identity.md). [Design](../docs/design/worktrees.md) for both.
- [Single step test](single-step-test.md), after worktrees, so that a step that writes can be tried outside the real workspace.
- [Session continuity](session-continuity.md) and [agent questions](agent-questions.md). [Trials](../docs/evidence/v3.0.0-sessions-and-questions.md) with the real CLIs came first.

## v4.0.0

- [AGY adapter](agy-adapter.md). The trials say it can be built, over ACP only. [Design](../docs/design/agy-adapter.md), [plan](../docs/design/agy-adapter-plan.md).

## v5.0.0

One release, in this order. Both parts need the app to be running.

- [Vela CLI, phase 1](vela-cli-phase-1.md)
- [Vela CLI, phase 2](vela-cli-phase-2.md)

## Next

Not assigned to a version.

- [OpenCode adapter](opencode-adapter.md)
- [Team workflow parity](team-workflow-parity.md)
- [Cloud sync](cloud-sync.md)
- [Dependency graphs](dependency-graphs.md), except its Conditions section, which is in v1.2.0
- [Git and PR integrations](git-and-pr-integrations.md), except its Worktrees and approved commits section, which is in v3.0.0
- [Interactive terminal](interactive-terminal.md)
- [Multi-agent review](multi-agent-review.md)
- [Plugins](plugins.md)
- [Prompt library and templates](prompt-library-templates.md)
- [Remote execution](remote-execution.md)
- [Scheduling and triggers](scheduling-and-triggers.md)
- [Standalone runner and API](standalone-runner-and-api.md)
- [Usage analytics](usage-analytics.md)
- VoiceOver check of every screen, by a person at the Mac: names, order, announcements and dialogs
- [Workflow canvas](workflow-canvas.md)

## Dropped

Considered and set aside.

- [GPUI native UI](gpui-native-ui.md): stopped on 2026-12-23 after a short spike. The current app meets its budgets, and a rewrite would cost more than it gains.

## Releasing

Versions are `v<major>.<minor>.<patch>`. A patch release holds fixes only. When a version meets its acceptance checks, move its entry in the [changelog](../CHANGELOG.md) from unreleased to the release date, create the annotated tag on that commit and push it.
