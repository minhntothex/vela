# Backlog overview

[Backlog](README.md) · [Current scope](../docs/product.md)

The backlog holds work that v1.0.0 did not include. The groups below show how the items relate. They do not set an order. Fully released items are under [Shipped](#shipped).

## Agents and providers

- [OpenCode adapter](opencode-adapter.md): one more CLI behind the same adapter contract.
- [Multi-agent review](multi-agent-review.md): agents that talk to each other and agree on a result.
- [Team workflow parity](team-workflow-parity.md): which of the items above and below a multi-role team chain needs.

## Workflow model

- [Dependency graphs](dependency-graphs.md): non-sequential scheduling. Conditions shipped in v1.2.0.
- [Bounded loops](bounded-loops.md): repeat and reuse with hard limits. Loops shipped in v1.3.0; reusable sub-workflows have not.
- [Prompt library and templates](prompt-library-templates.md): share and version workflow content.
- [Plugins](plugins.md): install packs of workflows, prompts and profiles, pinned to an exact version.

## Editing and desktop experience

- [Workflow canvas](workflow-canvas.md): visual and YAML editing over one validated definition. YAML editing shipped in v1.1.0.
- [Interactive terminal](interactive-terminal.md): a live terminal beyond V1 logs.
- [GPUI native UI](gpui-native-ui.md): dropped, with the reasons.

## Integrations and analytics

- [Git and PR integrations](git-and-pr-integrations.md): bind decisions to the exact change published.
- [Usage analytics](usage-analytics.md): cost, tokens, and performance, where providers supply trustworthy data.

## Automation and reach

- [Standalone runner and API](standalone-runner-and-api.md): run ownership shared by several clients.
- [Vela CLI, phase 1](vela-cli-phase-1.md): start and follow runs from a project folder, through the running app.
- [Vela CLI, phase 2](vela-cli-phase-2.md): the rest of what the app can show and operate, without its approvals.
- [Scheduling and triggers](scheduling-and-triggers.md): unattended runs.
- [Remote execution](remote-execution.md): approve from another device without exposing arbitrary execution.
- [Cloud sync](cloud-sync.md): optional, with clear limits on what leaves the machine.

## Shipped

- [Insert variable menu](insert-variable-menu.md) (v1.1.0): insert valid template references from the prompt editor.
- [Agent capability profiles](agent-capability-profiles.md) (v1.4.0): what each profile's agent may do, from read-only up to editing and running commands.
- [UI redesign](ui-redesign.md) (v2.0.0): the new look, with Tailwind CSS and shadcn/ui.
- [Usage limit handling](usage-limit-handling.md) (v3.0.0): pause at a usage limit and resume after the reset.
- [Run comparison](run-comparison.md) (v3.0.0): two runs side by side, without cost figures.
- [Commit identity](commit-identity.md) (v3.0.0): which name and email a commit by Vela carries, without editing git config.
- [Single step test](single-step-test.md) (v3.0.0): try one prompt or command without running the whole workflow.
- [Session continuity](session-continuity.md) (v3.0.0): a later step continues an earlier session.
- [Agent questions](agent-questions.md) (v3.0.0): answer an agent's question mid-step.
- [AGY adapter](agy-adapter.md) (v4.0.0): Antigravity as a third agent behind the same adapter contract.

## Likely dependencies

- Team workflow parity needed agent capability profiles first. They shipped in v1.4.0.
- Scheduling and remote execution both need the standalone runner.
- Vela CLI phase 2 builds on phase 1. Neither needs the standalone runner.
- Reusable sub-workflows and multi-agent review build on dependency graphs.
- Git and PR integrations build on the V1 workspace ownership checks.
- Commit identity applies to the commits that approved changes in a worktree add. Both shipped in v3.0.0.
- The workflow canvas depends on the editing model from M5.4.
