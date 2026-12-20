# UI redesign

[Backlog](README.md)

Rebuild the frontend with Tailwind CSS and shadcn/ui from an approved design. Keep behavior, safe error messages, keyboard access and tests. Work in this order:

1. Done: the user approved the Harbor layout, palette A and the Mochi ink wordmark, with a collapsible sidebar, as shown in [harbor-v3.html](../docs/design/ui-redesign/harbor-v3.html). The mockup puts Model on a workflow step; in the app, Model belongs to the agent profile, so follow the app.
2. Add Tailwind CSS and shadcn/ui and define the tokens as CSS variables.
3. Move one screen at a time: shell, monitor, workflows, executions, overview, management.
4. Repeat the native checks and the [performance profile](../docs/perf.md).

**First question:** Do the added dependencies and the new WebView styling keep the startup, memory, scroll and latency budgets?
