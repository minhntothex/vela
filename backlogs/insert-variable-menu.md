# Insert variable menu

[Backlog](README.md)

Add a menu to the step prompt editor that inserts template references, so authors stop typing `{{ steps.plan.outputs.plan.content }}` by hand. It works on the current React editor and does not wait for the [UI redesign](ui-redesign.md).

## Scope

- List the workflow inputs, the declared outputs of earlier enabled steps (as `.content` or `.path`) and the project context file names.
- Insert the exact syntax from the [workflow format](../docs/workflow.md) at the cursor, for inline prompts and for the file view.
- Offer only references that validation accepts: a producer must precede its consumer and must not be disabled.

## Backend

The menu can be built in the frontend alone. The editor already holds the definition, and the project's context files come from the existing project list. The rules live in Go (`internal/workflow/references.go`), so a frontend copy can drift from them. The alternative is a small read-only binding that returns the valid references for a step, which keeps one source of truth. Choose between them when promoting the item.

## First question

What should happen to a reference whose step is later reordered or disabled? Validation already rejects it. Decide whether the editor warns on the prompt or leaves it to Validate.
