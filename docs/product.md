# Vela V1 product scope

[Documentation](README.md) · [Example workflow](workflow.md) · [Backlog](../backlogs/README.md)

Vela helps a solo developer run a repeatable coding workflow in a local workspace. The developer chooses the agent for each step and can inspect the exact output that the next step will receive. It runs on macOS only; Windows is deferred. The user installs and authenticates the agent CLIs. Local storage does not imply offline model execution.

## A typical run

1. Open a workflow, choose **Run**, pick a project and enter a task description. No project stays selected: every run belongs to the project it was started for.
2. Claude Code writes a plan. Codex receives that plan and edits the workspace.
3. A command runs the project's tests. A nonzero exit stops this workflow.
4. Claude Code reviews the changes. The developer inspects the review and test evidence.
5. The developer approves the next action or rejects it. To request changes, add feedback and rerun the relevant step. Changes invalidate affected results and approvals.

The example assigns roles for illustration. Either supported agent can run any agent step whose required capabilities it provides.

## Navigation

| Screen | V1 behavior |
|---|---|
| Overview | Show pending decisions, active runs, recent failures and recent projects. A row opens its run or its project. |
| Projects | Add, edit, and remove workspaces. Use a native folder picker. Set context files, working directory, default profile, and commit identity, or see what Git uses in that folder. Show each project's logo, or a briefcase icon. The logo is a `logo`, `icon`, `favicon` or `apple-touch-icon` image (SVG, PNG, ICO, JPEG or WebP, up to 256 KiB) in the project folder or in `public`, `static`, `assets`, `docs`, `src/assets`, `app`, `src/app`, `build` or `.github`; nothing is fetched from the network. Environment references can be stored, but a run that uses them is refused. Removing a project leaves its source files intact. |
| Workflows | Create, edit, duplicate, delete, validate, import, export, and reuse workflows across projects. |
| Executions | Filter paginated history by project, workflow, status, time, and kind (all runs, without tests, or tests only), and search it. The filters and paging stay in place while the table scrolls. Open the live monitor or revisit an earlier attempt and its saved inputs, outputs, logs, artifacts, and decisions. |
| Agents | Detect Codex, Claude Code, and Antigravity (`agy`, v4.0.0), override executable paths, inspect versions, test connectivity, and create named profiles. A profile sets the model, effort, permission level and what the agent may load. Show authentication as unknown when it cannot be verified. |
| Settings | Configure appearance, default workspace, timeout, concurrent runs, retention and notifications. Manage saved commit identities without changing your Git configuration. Show storage usage (including kept Antigravity session folders, which hold the conversation), confirm cleanup, and list the keyboard shortcuts. Shortcuts, data location, retry defaults and trust settings cannot be changed. |

## Workflow editor

Use an ordered step list with drag and drop, a configuration panel, and a collapsible output panel. A **Form** and **YAML** switch shows one workflow both ways, and **Workflow settings** holds its name, description, inputs and loops. Add, edit, duplicate, disable, delete, and reorder steps. Show invalid references next to the affected step immediately after an edit. **Run** asks for the project. The run dialog then collects required inputs, optionally enables automatic resume after a usage limit for read-only steps, and shows the selected workspace and a prompt preview. Mark unresolved outputs as pending until their producing step completes.

| Step | Developer controls |
|---|---|
| Agent | Agent, profile, optional session continuity (`continue`), conditions, inline or Markdown prompt, outputs, timeout and maximum attempts. Model and effort come from the profile and can be changed for one run; the permission level comes from the profile alone. |
| Command | Executable, argument list, accepted exit codes, conditions, outputs, timeout and maximum attempts. There is no shell mode. |
| Approval | Target step, action, reason, evidence and conditions. Rejecting a request prevents the protected action. |

The working directory and context files belong to the project.

## Execution monitor

- Show a run strip with one cell per step in step order, with the step name and the color of its state, and counts such as "2 of 3 steps completed · 1 skipped". The step list gives each state as an icon and a word. Run lists count every step that has ended, skipped ones included, so they show how far a run got.
- Put a waiting approval, question, permission request or loop limit above the steps.
- Show the current step, elapsed time, attempt number, profile, agent, status, and failure reason. Preserve the selected attempt when new events arrive.
- Stream timestamped logs with stdout and stderr labels where available. Support search, auto-scroll, copy, and export. Load older portions on demand.
- Show resolved inputs with secrets removed, final response, exit information, and artifacts. Preview Markdown, JSON, YAML, and text. Allow copying content or paths and exporting.
- Offer pause at a step boundary, resume, cancel, retry, rerun from a selected step, skip when permitted, and run again. Explain which steps will run again before applying the action.
- Distinguish workflow decisions from an agent asking to use a tool or asking a question. Only offer interactive responses when the adapter supports them.
- Notify the developer on completion, failure, or a pending decision. Opening a notification should navigate to the matching run.
- Pause a run when an agent reports a usage or credit limit, show the reset time and changed-file warning, and show or cancel a planned automatic resume. See [Usage limits](workflow.md#usage-limits).
- Run a workflow in its own Git worktree, inspect the branch, folder and base commit from the run page, review the complete change to commit or push it with your approval, and remove the worktree after the run ends. See [Worktrees](workflow.md#worktrees).
- Compare a run with another run of the same workflow, side by side: overview, inputs, and each step with its settings, attempts, prompt or command and outputs. The [workflow guide](workflow.md#compare-two-runs) says how steps match and what the results mean.
- Test one saved agent or command step on its own with sample values entered by hand or copied from an earlier run, without retrying or continuing it. See [Test one step](workflow.md#test-one-step).
- Answer agent questions on the run page (single choice, multiple choice or free text) when a step enables **May ask you questions**, and inspect past questions and answers in the attempt details and logs. See [Agent questions](workflow.md#agent-questions).

## Acceptance scenario

Run the [sample](examples/feature.yaml) against a disposable project. Verify that the plan reaches Codex without manual copying, failed tests block review, and rejection prevents the final command. Rerun after a fix, approve the updated evidence, and reopen the app. The developer can identify the exact attempts, outputs, and decision behind the successful run. See [acceptance tests](testing.md) for failure paths.
