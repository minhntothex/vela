# Vela V1 product scope

[Documentation](README.md) · [Example workflow](workflow.md) · [Backlog](../backlogs/README.md)

Vela helps a solo developer run a repeatable coding workflow in a local workspace. The developer chooses the agent for each step and can inspect the exact output that the next step will receive. v1.0.0 runs on macOS only; Windows is deferred. The user installs and authenticates the agent CLIs. Local storage does not imply offline model execution.

## A typical run

1. Select a project and enter a task description.
2. Claude Code writes a plan. Codex receives that plan and edits the workspace.
3. A command runs the project's tests. A nonzero exit stops this workflow.
4. Claude Code reviews the changes. The developer inspects the review and test evidence.
5. The developer approves the next action or rejects it. To request changes, add feedback and rerun the relevant step. Changes invalidate affected results and approvals.

The example assigns roles for illustration. Either supported agent can run any agent step whose required capabilities it provides.

## Navigation

| Screen | V1 behavior |
|---|---|
| Overview | Show active runs, pending decisions, recent failures, recent projects, and quick run actions. |
| Projects | Add, edit, remove, and switch workspaces. Use a native folder picker. Show the current Git branch when available. Set context files, working directory, and default profile. Environment references can be stored but a run that uses them is refused in v1.0.x. Removing a project leaves its source files intact. |
| Workflows | Create, edit, duplicate, delete, validate, import, export, and reuse workflows across projects. Show recent runs for each workflow. |
| Executions | Filter and search paginated history by project, workflow, status, and time. Open the live monitor or revisit an earlier attempt and its saved inputs, outputs, logs, artifacts, and decisions. |
| Agents | Detect Codex and Claude Code, override executable paths, inspect versions, test connectivity, and create named profiles. Show authentication as unknown when it cannot be verified. |
| Settings | Configure appearance, default workspace, timeouts, concurrency, retention, storage usage, and confirmed cleanup. Shortcuts, notification settings, data location, retry defaults and trust settings are not configurable in v1.0.x. |

## Workflow editor

Use an ordered step list with drag and drop, a configuration panel, and a collapsible output panel. Add, edit, duplicate, disable, delete, and reorder steps. Show invalid references next to the affected step immediately after an edit. The run dialog collects required inputs and shows the selected workspace and a prompt preview. Mark unresolved outputs as pending until their producing step completes.

| Step | Developer controls |
|---|---|
| Agent | Profile, model, effort, permission mode, inline or Markdown prompt, context, inputs, required outputs, working directory, environment, timeout, and retry policy. Hide unsupported options. |
| Command | Executable, argument list, working directory, environment, timeout, accepted exit codes, and optional explicit shell mode. |
| Approval | Action, target, reason, and evidence to inspect before continuing. Rejecting a request prevents the protected action. |

## Execution monitor

- Show progress, current step, elapsed time, attempt number, profile, model, status, and failure reason. Preserve the selected attempt when new events arrive.
- Stream timestamped logs with stdout and stderr labels where available. Support search, auto-scroll, copy, and export. Load older portions on demand.
- Show resolved inputs with secrets removed, final response, exit information, and artifacts. Preview Markdown, JSON, YAML, and text. Allow copying content or paths, exporting, opening in an editor, and revealing files in Finder or Explorer.
- Offer pause at a step boundary, resume, cancel, retry, rerun from a selected step, skip when permitted, and run again. Explain which steps will run again before applying the action.
- Distinguish workflow decisions from an agent asking to use a tool or asking a question. Only offer interactive responses when the adapter supports them.
- Notify the developer on completion, failure, or a pending decision. Opening a notification should navigate to the matching run.

## Acceptance scenario

Run the [sample](examples/feature.yaml) against a disposable project. Verify that the plan reaches Codex without manual copying, failed tests block review, and rejection prevents the final command. Rerun after a fix, approve the updated evidence, and reopen the app. The developer can identify the exact attempts, outputs, and decision behind the successful run. See [acceptance tests](testing.md) for failure paths.
