# Vela

Vela is a local desktop app for developers. It runs on macOS; Windows is deferred. A developer can pass work between Codex and Claude Code, run a command such as a test suite, inspect the results, and decide whether to continue.

**Status** · Released, see the [changelog](../CHANGELOG.md). The stack is Go, Wails v3, React, TypeScript, and SQLite.

## Reading guide

| Question | Document |
|---|---|
| What can a developer do in V1? | [Product scope and screens](product.md) |
| How do I install or remove Vela on macOS? | [macOS packaging and first launch](macos.md) |
| Where does each responsibility belong? | [Architecture and source layout](architecture.md) |
| How do execution, approval, and recovery work? | [Technical design](technical.md) |
| How do steps exchange results? | [Workflow format](workflow.md), [sample YAML](examples/feature.yaml), and [loop example](examples/loops.yaml) |
| What should we build first? | [V1 implementation plan](plan.md) and [step list](steps.md) |
| How do implementers coordinate? | [Team workflow](../AGENTS.md) |
| How will we measure responsiveness and reliability? | [Testing and performance](testing.md) |
| What is deferred? | [Backlog](../backlogs/README.md) |

## Decisions

- V1 and the backlog are the only scope categories. M0 through M7 are milestones within V1.
- V1 supports Codex and Claude Code. A command step runs an executable and has no agent profile.
- The [product scope](product.md) governs V1. Module boundaries, storage details, YAML syntax, adapter protocols, and performance targets are proposals to validate.
- Use English for all repository content, including documentation, code comments, examples, and interface copy.

When scope changes, update the product scope, plan, acceptance tests, and backlog together.
