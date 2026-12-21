# Workflow format

[Documentation](README.md) · [Sample YAML](examples/feature.yaml) · [Execution rules](technical.md)

The sample describes a proposed V1 schema. It is a design fixture until the parser and adapters exist. Schema version 1 identifies the file format.

## Definition

- `name` identifies the workflow for display. `inputs` declares named values and required flags. The run dialog supplies those values.
- `steps` is an ordered list. IDs must be unique and usable as references. Reject references to later, missing, or disabled steps and unknown output names.
- `type` is `agent`, `command`, or `approval`. An agent step selects `codex` or `claude` and may override a project profile. A command declares an executable and separate arguments. An approval identifies the next protected step.
- A prompt uses either inline text or a Markdown file. Resolve file references relative to the approved project root. Capture the exact text for each run.
- A missing required output fails the step. Do not substitute an empty string, the previous attempt's file, or raw diagnostic logs.

## Variables and outputs

Choose **Insert variable** to insert a workflow input, an earlier enabled step’s output or an active project context name at the cursor. Use the arrow keys to choose, Enter to insert and Escape to close. For a Markdown prompt, **Copy variable** copies the reference to paste into your file. Desktop prompts currently support output content only. Moving or disabling a producer leaves existing references in place for validation.

| Expression | Meaning |
|---|---|
| `{{ inputs.task }}` | The supplied task description |
| `{{ project.context.conventions }}` | A configured project context file |
| `{{ steps.plan.outputs.plan.content }}` | The validated text from the accepted planning attempt |
| `{{ steps.plan.outputs.plan.path }}` | A path to the validated artifact, subject to the consuming CLI's access permissions |

Resolve templates once. Inserted text is data and cannot introduce another template or a shell expression. Reject oversized inline content with a clear error and offer a path reference if supported.

An output declares a source and an artifact filename. `final_response` captures the agent's final answer, `stdout` captures a command stream, and `file` copies an explicitly declared workspace file after validating its location and freshness. Filenames are relative to the attempt's artifact directory. Validate required content before publishing it.

## Running the example

Use a disposable Go module with a test suite, Git, and both agents available. Review commands, project instructions, and CLI permission settings before starting. Keep plan and review on the default read-only policy. In Agents, create a **Workspace write** profile and select it on the implementation step. Check each step's policy in Run preview. Remove environment references from the project and profiles before running.

Read-only disables Claude Code tools and selects the Codex read-only sandbox. With `workspace-write`, Codex can edit inside the sandbox without network access. Vela declines every Codex approval request. Claude Code gets only Read, Edit, Write, Glob and Grep. For Write and Edit, check the relative target in the monitor and choose Allow or Deny. Vela rejects paths outside the workspace, Git metadata, symbolic links and unresolved parents without prompting. Only Write can create a missing file. Write runs hold the workspace exclusively. Local commands retain their usual permissions.

The sample uses a read-only `git diff --stat` command after approval so a first trial has no remote side effects. The implementation step can still modify local files. A failed test stops the run. A rejected gate prevents the final command. To fix a failure, start a linked rerun from implementation and review fresh evidence.

The default failure policy is stop. `max_attempts` includes the first attempt. Automatic retries require a verified repeatable operation. See [execution rules](technical.md) for manual retries and recovery.

Codex runs with your own Codex configuration. If it lists MCP servers, a Codex step can call them. They are outside the sandbox and Vela cannot confirm where they connect. Remove servers you do not want a workflow to reach from your Codex configuration before running.
