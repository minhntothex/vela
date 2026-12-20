# UI redesign

[Backlog](README.md)

Rebuild the frontend with Tailwind CSS and shadcn/ui from an approved design. Keep behavior, safe error messages, keyboard access and tests. Work in this order:

1. Approve a design direction and token set from the [mockups](../docs/design/ui-redesign/README.md).
2. Add Tailwind CSS and shadcn/ui and define the tokens as CSS variables.
3. Move one screen at a time: shell, monitor, workflows, executions, overview, management.
4. Repeat the native checks and the [performance profile](../docs/perf.md).

**First question:** Do the added dependencies and the new WebView styling keep the startup, memory, scroll and latency budgets?
