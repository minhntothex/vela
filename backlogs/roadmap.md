# Roadmap

[Backlog](README.md)

This file is the only place that assigns work to a version. Item files do not repeat it.

## v1.0.0

The V1 scope in the [product document](../docs/product.md). Progress is tracked in the [step list](../docs/steps.md).

## v1.1.0

- Antigravity (`agy`) adapter, from [agent adapters](agent-adapters.md).

## v2.0.0

- [UI redesign](ui-redesign.md).

## Next

Not assigned to a version.

- The remaining adapters in [agent adapters](agent-adapters.md): Gemini CLI, Qoder, OpenCode and custom adapters.
- [Bounded loops](bounded-loops.md)
- [Cloud sync](cloud-sync.md)
- [Dependency graphs](dependency-graphs.md)
- [Git and PR integrations](git-and-pr-integrations.md)
- [GPUI native UI](gpui-native-ui.md)
- [Interactive terminal](interactive-terminal.md)
- [Multi-agent review](multi-agent-review.md)
- [Prompt library and templates](prompt-library-templates.md)
- [Remote execution](remote-execution.md)
- [Scheduling and triggers](scheduling-and-triggers.md)
- [Standalone runner and API](standalone-runner-and-api.md)
- [Usage analytics](usage-analytics.md)
- [Workflow canvas](workflow-canvas.md)

## Releasing

Versions are `v<major>.<minor>.<patch>`. A patch release holds fixes only. When a version meets its acceptance checks, move its entry in the [changelog](../CHANGELOG.md) from unreleased to the release date, create the annotated tag on that commit and push it.
