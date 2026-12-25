# Backlog overview

[Backlog](README.md) · [Current scope](../docs/product.md)

The backlog holds work that v1.0.0 did not include. The groups below show how the items relate. They do not set an order. Fully released items are under [Shipped](#shipped).

## Agents and providers

- [AGY adapter](agy-adapter.md) and [OpenCode adapter](opencode-adapter.md): more CLIs behind the same adapter contract.
- [Multi-agent review](multi-agent-review.md): agents that talk to each other and agree on a result.
- [Session continuity](session-continuity.md): a later step continues an earlier session.
- [Agent questions](agent-questions.md): answer an agent's question mid-step.
- [Usage limit handling](usage-limit-handling.md): pause at a quota or rate limit and resume after the reset.
- [Team workflow parity](team-workflow-parity.md): which of the items above and below a multi-role team chain needs.

## Workflow model

- [Dependency graphs](dependency-graphs.md): non-sequential scheduling. Conditions shipped in v1.2.0.
- [Bounded loops](bounded-loops.md): repeat and reuse with hard limits. Loops shipped in v1.3.0; reusable sub-workflows have not.
- [Prompt library and templates](prompt-library-templates.md): share and version workflow content.
- [Plugins](plugins.md): install packs of workflows, prompts and profiles, pinned to an exact version.

## Editing and desktop experience

- [Workflow canvas](workflow-canvas.md): visual and YAML editing over one validated definition. YAML editing shipped in v1.1.0.
- [Single step test](single-step-test.md): try one prompt or command without running the whole workflow.
- [Interactive terminal](interactive-terminal.md): a live terminal beyond V1 logs.
- [GPUI native UI](gpui-native-ui.md): dropped, with the reasons.

## Integrations and analytics

- [Git and PR integrations](git-and-pr-integrations.md): bind decisions to the exact change published.
- [Commit identity](commit-identity.md): which name and email a commit carries, without editing git config.
- [Usage analytics](usage-analytics.md): cost, tokens, and performance, where providers supply trustworthy data.
- [Run comparison](run-comparison.md): two runs side by side, without cost figures.

## Automation and reach

- [Standalone runner and API](standalone-runner-and-api.md): run ownership shared by several clients.
- [Scheduling and triggers](scheduling-and-triggers.md): unattended runs.
- [Remote execution](remote-execution.md): approve from another device without exposing arbitrary execution.
- [Cloud sync](cloud-sync.md): optional, with clear limits on what leaves the machine.

## Shipped

- [Insert variable menu](insert-variable-menu.md) (v1.1.0): insert valid template references from the prompt editor.
- [Agent capability profiles](agent-capability-profiles.md) (v1.4.0): what each profile's agent may do, from read-only up to editing and running commands.
- [UI redesign](ui-redesign.md) (v2.0.0): the new look, with Tailwind CSS and shadcn/ui.

## Likely dependencies

- Team workflow parity needed agent capability profiles first. They shipped in v1.4.0.
- Scheduling and remote execution both need the standalone runner.
- Reusable sub-workflows and multi-agent review build on dependency graphs.
- Git and PR integrations build on the V1 workspace ownership checks.
- Commit identity applies to the commits that Git and PR integrations add.
- The workflow canvas depends on the editing model from M5.4.
