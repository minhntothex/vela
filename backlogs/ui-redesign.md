# UI redesign

[Backlog](README.md)

Rebuild the UI with [GPUI](gpui-native-ui.md) from the approved design. The user chose GPUI on 2026-12-20; this replaces the earlier Tailwind CSS and shadcn/ui plan. Keep behavior, safe error messages, keyboard access and tests. Work in this order:

1. Done: the user approved the Harbor layout, palette A and the Mochi ink wordmark, with a collapsible sidebar, as shown in [harbor-v3.html](../docs/design/ui-redesign/harbor-v3.html). [harbor-v4.html](../docs/design/ui-redesign/harbor-v4.html) draws the remaining screens in the same system and is awaiting the user's review. It also fixes the earlier mock: Model belongs to the agent profile, not to a workflow step.
2. Run the [GPUI spike](gpui-native-ui.md).
3. Move one screen at a time: shell, monitor, workflows, executions, overview, management.
4. Repeat the native checks and the [performance profile](../docs/perf.md).

## Insert variable menu

The prompt editor needs a menu that inserts template references, so authors stop typing `{{ steps.plan.outputs.plan.content }}` by hand. List the workflow inputs, the declared outputs of earlier steps (as `.content` or `.path`) and the project context files. Insert the exact syntax from the [workflow format](../docs/workflow.md), and offer only references that validation accepts. Show the same references when a prompt file is chosen. The first question to resolve is how to treat a reference whose step is later reordered or disabled.
