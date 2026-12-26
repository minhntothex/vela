# Vela backlog

[Documentation](../docs/README.md) · [Current scope](../docs/product.md) · [Overview](overview.md) · [Roadmap](roadmap.md)

These ideas were outside v1.0.0. The candidates are not fully released, and [Shipped](#shipped) lists the items that are. The [roadmap](roadmap.md) assigns some of them to a version. Promote an item only after defining its scope, dependencies, and acceptance checks. Each item file states the first question to resolve. The [overview](overview.md) groups the items by theme.

| Candidate | Summary |
|---|---|
| [OpenCode adapter](opencode-adapter.md) | OpenCode agent adapter |
| [Team workflow parity](team-workflow-parity.md) | Map from a multi-role team chain to the items that make it runnable |
| [Dependency graphs](dependency-graphs.md) | Dependency graphs, conditions, parallel steps, and transforms. Conditions shipped in v1.2.0 |
| [Bounded loops](bounded-loops.md) | Bounded review and fix loops, reusable sub-workflows. Loops shipped in v1.3.0 |
| [Workflow canvas](workflow-canvas.md) | Visual workflow canvas, YAML editing mode, undo and redo. YAML editing shipped in v1.1.0 |
| [Prompt library and templates](prompt-library-templates.md) | Prompt library, workflow templates, version browsing, and cross-run artifact reuse |
| [Plugins](plugins.md) | Installable data-only packs of workflows, prompts and agent profiles |
| [Git and PR integrations](git-and-pr-integrations.md) | Git worktrees, diff viewer, issue tracker and pull request integrations. Worktrees and approved commits shipped in v3.0.0 |
| [Multi-agent review](multi-agent-review.md) | Agent messaging, multi-agent review, and consensus |
| [Usage analytics](usage-analytics.md) | Cost, token usage, and performance analytics |
| [Interactive terminal](interactive-terminal.md) | Interactive terminal and PTY support |
| [Standalone runner and API](standalone-runner-and-api.md) | Standalone CLI, persistent background runner, and local API |
| [Vela CLI, phase 1](vela-cli-phase-1.md) | `vela` command that starts and follows runs through the running app |
| [Vela CLI, phase 2](vela-cli-phase-2.md) | The rest of what the app can show and operate, from the terminal |
| [Scheduling and triggers](scheduling-and-triggers.md) | Scheduling and external triggers |
| [Remote execution](remote-execution.md) | Authenticated remote execution, mobile controller, and push notifications |
| [Cloud sync](cloud-sync.md) | Optional cloud synchronization |
| [GPUI native UI](gpui-native-ui.md) | Dropped. Native Rust UI in place of the WebView and React frontend |

V1 still supports ordinary local commands, manual reruns, workflow snapshots, and per-run artifact previews. Dedicated integrations and automation remain here.

## Shipped

Fully released items. The [changelog](../CHANGELOG.md) describes each release.

| Item | Version | Summary |
|---|---|---|
| [Insert variable menu](insert-variable-menu.md) | v1.1.0 | Prompt editor menu that inserts valid template references |
| [Agent capability profiles](agent-capability-profiles.md) | v1.4.0 | Per-profile permission levels, skills, project instructions, MCP and shell access |
| [UI redesign](ui-redesign.md) | v2.0.0 | New design with Tailwind CSS and shadcn/ui on the existing React app |
| [Usage limit handling](usage-limit-handling.md) | v3.0.0 | Pause at a usage limit, show the reset time, and resume |
| [Run comparison](run-comparison.md) | v3.0.0 | Compare two runs of a workflow side by side |
| [Commit identity](commit-identity.md) | v3.0.0 | Name and email for the commits Vela makes, with a choice per project |
| [Single step test](single-step-test.md) | v3.0.0 | Run one step alone with sample values |
| [Session continuity](session-continuity.md) | v3.0.0 | Resume an earlier agent session in a later step |
| [Agent questions](agent-questions.md) | v3.0.0 | Let an agent ask the user a question mid-step |
| [AGY adapter](agy-adapter.md) | v4.0.0 | Antigravity (`agy`) as a third agent, over ACP |
