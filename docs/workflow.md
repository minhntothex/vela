# Workflow format

[Documentation](README.md) · [Sample YAML](examples/feature.yaml) · [Execution rules](technical.md)

Schema version 1 identifies the file format.

## Editing saved YAML

Open a saved workflow and choose **YAML** to edit the same text that **Export** produces. Save form changes first. **Validate** checks the draft without saving it. **Save** repeats the import and form checks, creates a new version of the same workflow and returns to the form. Review the new version before running it. Use **Import YAML** to create a separate copy.

Comments and key order are not preserved. If validation fails, the text stays editable. If another save has advanced the workflow, copy your draft before reopening the latest version and reapply your changes. **Form** and **Workflows** ask before discarding unsaved YAML.

Only the selected prompt source appears in YAML. The form keeps an inactive prompt draft across a YAML save if the agent step retains its ID and prompt source. Copy the inactive draft first if you plan to rename or remove the step or change its prompt source.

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

## Conditions

Any step may have a `when` list. The step runs only when every entry holds, and is skipped otherwise. This is skipping, not branching: a workflow still runs top to bottom. `disabled: true` is a static skip and `when` is a dynamic one. A run whose steps are all completed or skipped finishes as completed. See the [conditions sample](examples/conditions.yaml).

```yaml
when:
  - ref: inputs.ticket
    test: present
```

Each entry names a reference and one test. Entries are combined with AND, checked in order, and checking stops at the first false one. A `when` list cannot be empty. There are no expressions, no `or` and no nesting. A step that needs `or` is two steps, or a command that prints one answer.

| Test | Holds when the referenced text | `value` |
|---|---|---|
| `present` | is not empty after trimming | Not allowed |
| `absent` | is empty after trimming | Not allowed |
| `equals` | is exactly `value` | Required |
| `not_equals` | is not exactly `value` | Required |
| `contains` | contains `value` | Required |

The last three compare text as it is, so case, spaces and a trailing newline count.

Write a reference without braces. It may name:

- A declared input, such as `inputs.ticket`. A missing optional input is empty text. A missing required input still fails.
- A project context file, such as `project.context.conventions`. Only its content is compared.
- Text from an earlier enabled step's output, such as `steps.scan.outputs.changes.content`. A `path` or `file` reference cannot be a condition.

A condition that cannot be read fails the run. The recorded decision holds only the reference, test and outcome, not the compared text. Run inputs, outputs and the workflow's own `value` are stored as usual. The monitor shows why a step was skipped.

### Skipped outputs

A step skipped by `when` has no outputs. Later references to the text content of its declared outputs resolve to empty text, and **Validate** shows a warning that does not block saving. Write the consumer so it makes sense with nothing there.

This applies only to a producer skipped by its condition. Evidence, paths, missing artifacts and failed producers keep their usual checks, and a disabled or manually skipped producer does not count as skipped by its condition.

An empty output is not a clean scan. Empty required output fails the step. Empty optional stdout creates no artifact, so a consumer cannot treat it as a verified clean result. Have a scan print a definite word, such as `clean` or `changed`, mark that output required, and keep the approval with `test: not_equals` and `value: "clean"`. Any other nonempty output then keeps the approval.

### Conditions and approvals

- An approval must target a later enabled agent or command. A target may have no approvals, one or several.
- An approval's own condition may use inputs, project context and earlier command outputs. It cannot reference agent output directly. A reviewed command may still consume agent data, so inspect its inputs before trusting it to control an approval.
- Only a verified false result of an approval's own condition exempts that approval for a target that runs. Each remaining approval needs a fresh decision. **If every approval is exempt, the target can run without human approval.**
- An approval is also skipped when its target is provably not going to run. If that depends on a future output, the approval stays. The target's condition is checked again before it starts.
- Linked reruns keep their usual boundaries. A rerun rewinds adjacent approvals and cannot cross earlier ones, including exempt ones. Manual and automatic retry stay unavailable for protected targets.
- A linked rerun from a step re-evaluates conditions from that step onward against the saved outputs of earlier steps. Earlier steps keep their recorded decisions.

The [conditions sample](examples/conditions.yaml) takes an optional ticket. Without one, `intake` is skipped and `checklist` receives empty text. `scan` prints `clean` or `changed` and fails if Git does, and `approve_changes` asks only when the result is not `clean`. It needs a Git repository, `sh` and Claude.

### Before you confirm

The run preview shows what your inputs and project files already decide. A step may read **Condition met**, **May be skipped** or **Will be skipped**, followed by **Depends on** with the references and tests involved. Approval steps are listed too. An enabled step with no such line runs. A step that will be skipped and was not checked reads **Command not checked.** The compared value is not part of these lines.

If an approval can be bypassed, **Warning: approval can be bypassed** names each approval and its target, as in "Approval confirm will not be asked before step check." A line that says "may not be asked" instead depends on a later result. The target can still be skipped by its own condition. **Start run** stays disabled until you select **I understand that these approvals can be bypassed**, and a new preview clears the checkbox. The native confirmation repeats the warning.

Resume, retry, rerun and run again show the same warning before **Confirm**, without a checkbox. They list **Steps that may be skipped** and **Steps skipped by a condition** apart from the steps that will run. When you approve a gate, warnings about later approvals appear only in the native confirmation.

## Repeating steps

A loop runs a block of steps again until the verdict of its last step says to stop, up to a set number of rounds.

Before a run starts, the preview names each loop with its first and last step and its rounds. It gives the most agent turns, the longest time and the steps that edit files without asking. These are upper bounds that leave out pauses and manual retries. If a step has no timeout, the preview says there is no fixed longest time. A loop step is listed once, with a separate row for any rounds that differ.

The run screen groups steps by loop and round. After a round passes, the later rounds are not needed and show as one line.

### Fields

The [loop sample](examples/loops.yaml) repeats implementation, tests and review. Its `loops` block has these fields:

| Field | Meaning |
|---|---|
| `id` | A unique name for the loop |
| `first`, `last` | The first and last step IDs, inclusive |
| `until.output` | A required `final_line` output on the last step |
| `until.equals` | Stop when the verdict equals this value |
| `until.not_equals` | Repeat while the verdict equals this value |
| `max_rounds` | Maximum rounds, from 2 to 10 |

Use exactly one stop rule. Its value must be listed in the output's `values`, which must contain at least two distinct values. The last step cannot be disabled or conditional.

- Every step in the loop needs a positive timeout.
- Loops cannot overlap. An approval cannot be inside a loop or target any of its steps.
- With `equals`, the named value stops the loop and the other values repeat it. With `not_equals`, the named value repeats the loop and the other values stop it.

The sample repeats while the verdict is `CHANGES`; `MINOR` or `PASS` stops it. After `MINOR`, the sample fixes or declines smaller findings and runs tests once more. There is no second review of those edits.

### Verdict line

`final_line` takes the last nonblank line of the agent's final response or command stdout and trims surrounding whitespace. The entire line must exactly match one listed value. `**PASS**` and `Verdict: PASS` are not `PASS`. An unknown or missing line fails the step; you can retry it.

### Reading other steps

Within a loop, `steps.X.outputs.Y.content` reads an earlier step in the current round. `previous.X.outputs.Y.content` reads the preceding round and is empty in round 1. It can name only enabled steps in the same loop, and only their required output content.

After a loop, `steps.X` reads the last round whose verdict step ran. If that round skipped X, its output is empty, not an older result. A condition-skipped step also reads as empty under the existing skipped-output rules.

### Generated IDs and limits

Round 1 keeps each step ID. Later copies reserve IDs such as `test-r2`; the loop also reserves `fix_rounds-limit`. Do not use generated IDs for your own steps. A workflow can have at most 100 expanded steps, including steps outside the loop and its limit record.

- A Codex request is limited to 256 KiB of encoded JSON, including its prompt. A larger request fails and its attempt is uncertain.
- A declared output over 1 MiB is refused.
- A workspace file output whose content did not change since dispatch is refused. Prefer `final_response` or `stdout` for reports that may repeat identical text.

### At the round limit

When the last round ends without a stop verdict, the run pauses and, with notifications on, Vela tells you the loop limit was reached. The run screen shows the last verdict and the report of the last round, with two buttons:

- **Continue with last result** asks for confirmation, then runs the steps after the loop. They read the last round, and their conditions see its verdict.
- **Cancel run** stops the run.

The limit cannot be resumed, skipped, retried or rerun. If you edit files by hand while the run waits, Vela refuses to continue it or to make a linked rerun of it. If the sample continues after `CHANGES`, its conditional polish and final test are skipped.

### Editing without asking

For Claude workspace-write profiles, **Edit without asking** is off by default. When enabled, ordinary workspace edits and writes can proceed without a question. Paths with a dot-prefixed part, `AGENTS.md`, `CLAUDE.md`, `AGENTS.override.md`, `CLAUDE.local.md`, workflow prompt files and project context files still ask. Writes outside the workspace or into `.git` are refused, including through links.

Codex workspace-write already permits edits without asking. **Later command steps run the edited code with your account's access and no sandbox.** Review the workflow and its commands before starting.

### Running the loop sample

Use a disposable Go module with tests, a Git repository with a commit and an index, and both agents. Copy [the review prompt](examples/prompts/review.md) to `prompts/review.md` in the project. A `prompt_file` path is relative to the workspace. Supply a ticket when starting.

Choose a Codex **Workspace write** profile for `implement` and `polish`. Keep `plan` and `review` read-only. The read-only reviewer sees only the text in its prompt, so the sample supplies the plan, test results, diff and previous review.

The sample allows up to five rounds with two agent turns per round, plus the plan and polish turns: at most 12 agent turns. The loop timeouts total at most 280 minutes, and polish and its test add at most 30 minutes. The plan uses the default timeout, which can be unset, so there is no fixed total unless you set one. These figures exclude pauses and manual retries.

The changes command copies the Git index and uses the copy to include new, non-ignored files in the diff without changing your index. It fails outside a Git repository, in a repository with no index yet, or before the first commit. Make a commit and ensure an index exists before running it. Ignored files are not included.

## Running the example

Use a disposable Go module with a test suite, Git, and both agents available. Review commands, project instructions, and CLI permission settings before starting. Keep plan and review on the default read-only policy. In Agents, create a **Workspace write** profile and select it on the implementation step. Check each step's policy in Run preview. Remove environment references from the project and profiles before running.

Read-only disables Claude Code tools and selects the Codex read-only sandbox. With `workspace-write`, Codex can edit inside the sandbox without network access. Vela declines every Codex approval request. Claude Code gets only Read, Edit, Write, Glob and Grep. For Write and Edit, check the relative target in the monitor and choose Allow or Deny. Vela rejects paths outside the workspace, Git metadata and symbolic links without prompting. Write may create a missing file and its missing folders when allowed. Write and Edit refuse a file with more than one hard link. Write runs hold the workspace exclusively. Local commands retain their usual permissions.

The sample uses a read-only `git diff --stat` command after approval so a first trial has no remote side effects. The implementation step can still modify local files. A failed test stops the run. A rejected gate prevents the final command. To fix a failure, start a linked rerun from implementation and review fresh evidence.

The default failure policy is stop. `max_attempts` includes the first attempt. Automatic retries require a verified repeatable operation. See [execution rules](technical.md) for manual retries and recovery.

Codex runs with your own Codex configuration. If it lists MCP servers, a Codex step can call them. They are outside the sandbox and Vela cannot confirm where they connect. Remove servers you do not want a workflow to reach from your Codex configuration before running.
