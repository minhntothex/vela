# Vela backlog

[Documentation](../docs/README.md) · [Current scope](../docs/product.md)

These ideas are outside V1. IDs are stable references, not priorities or release promises. Promote an item only after defining its scope, dependencies, and acceptance checks.

| ID | Candidate | First question to resolve |
|---|---|---|
| B01 | Antigravity (AGY), Gemini CLI, Qoder, OpenCode, and custom agent adapters | Can each provider reliably identify completion, interruption, permissions, and final output? |
| B02 | Dependency graphs, conditions, parallel steps, and transforms | How should dependencies, failures, and resource ownership affect scheduling? |
| B03 | Bounded review and fix loops, reusable sub-workflows | What limits prevent runaway attempts, cost, or recursion? |
| B04 | Visual workflow canvas, YAML editing mode, undo and redo | Can all editing modes preserve the same validated definition? |
| B05 | Prompt library, workflow templates, version browsing, and cross-run artifact reuse | How should projects share content while keeping sensitive inputs private? |
| B06 | Git worktrees, diff viewer, issue tracker and pull request integrations | How can a decision bind to the exact change that will be published? |
| B07 | Agent messaging, multi-agent review, and consensus | Which evidence establishes delivery, review, and agreement? |
| B08 | Cost, token usage, and performance analytics | Which providers supply comparable, trustworthy usage data? |
| B09 | Interactive terminal and PTY support | Which workflows require a live terminal beyond V1 logs and supported prompts? |
| B10 | Standalone CLI, persistent background runner, and local API | How should independent clients share run ownership and reconnect? |
| B11 | Scheduling and external triggers | How should missed runs, duplicate triggers, and unattended permissions work? |
| B12 | Authenticated remote execution, mobile controller, and push notifications | How can a remote user approve the exact action without exposing arbitrary execution? |
| B13 | Optional cloud synchronization | Which data may leave the machine and how will conflicts be resolved? |

V1 still supports ordinary local commands, manual reruns, workflow snapshots, and per-run artifact previews. Dedicated integrations and automation remain here.
