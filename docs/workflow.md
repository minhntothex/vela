# Workflow format

[Documentation](README.md) · [Sample YAML](examples/feature.yaml) · [Execution rules](technical.md)

Schema version 1 identifies the file format.

## The workflow page

The header holds the name, the description, the **Form** and **YAML** switch, **Workflow settings**, **Validate**, **Save** and **Run**.

- **Workflow settings** opens the name, the description, the inputs and the [loops](#repeating-steps).
- The step list has **Edit steps** and **Add step**, which offers **Agent**, **Command** and **Approval**. Drag steps while **Edit steps** is on; ⌥ ↑ and ⌥ ↓ move the selected step at any time. The menu of each step duplicates, disables or enables, and deletes it.
- The step ID is the title of the step's form and is changed there. Press Enter or leave the field to apply it, or Escape to keep the old ID. References in the workflow follow the new ID. Prompt files are never changed, so the page warns you to update references in them by hand.
- **Run** opens a menu of your projects with a search field. Choosing one opens the review and preview; nothing starts from the menu. Save your changes first.

## Editing saved YAML

Open a saved workflow and choose **YAML** to edit the same text that **Export** produces. Save form changes first. **Validate** checks the draft without saving it. **Save** repeats the import and form checks, creates a new version of the same workflow and returns to the form. Review the new version before running it. Use **Import YAML** to create a separate copy.

Comments and key order are not preserved. If validation fails, the text stays editable. If another save has advanced the workflow, copy your draft before reopening the latest version and reapply your changes. **Form** and **Workflows** ask before discarding unsaved YAML.

Only the selected prompt source appears in YAML. The form keeps an inactive prompt draft across a YAML save if the agent step retains its ID and prompt source. Copy the inactive draft first if you plan to rename or remove the step or change its prompt source.

## Definition

- `name` identifies the workflow for display. `inputs` declares named values and required flags. The run dialog supplies those values.
- `description` is optional text of at most 500 characters, shown in the workflow list and header. Vela v1.4.3 and earlier refuse a YAML file that has it.
- `steps` is an ordered list. IDs must be unique and usable as references. Reject references to later, missing, or disabled steps and unknown output names.
- `type` is `agent`, `command`, or `approval`. An agent step selects `codex`, `claude`, or `agy` (Antigravity, v4.0.0), may override a project profile, may set `continue` to continue an earlier agent step's session, and may set `questions: true` (**May ask you questions**, off by default) to let the agent ask during the attempt. A command declares an executable and separate arguments. An approval identifies the next protected step.
- A prompt uses either inline text or a Markdown file. Resolve file references relative to the approved project root. Capture the exact text for each run.
- A missing required output fails the step. Do not substitute an empty string, the previous attempt's file, or raw diagnostic logs.

## Variables and outputs

Choose **Insert variable** to insert a workflow input, an earlier enabled step’s output or a project context name at the cursor. The context names are those of the project this workflow last ran in; a workflow that has not run offers none. Use the arrow keys to choose, Enter to insert and Escape to close. For a Markdown prompt, **Copy variable** copies the reference to paste into your file. Desktop prompts currently support output content only. Moving or disabling a producer leaves existing references in place for validation.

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

Resume, retry, rerun and run again show the same warning before **Confirm**, without a checkbox. They list **Steps that may be skipped** and **Steps skipped by a condition** apart from the steps that will run. When you approve a gate, warnings about later approvals appear only in the native confirmation. See [Usage limits](#usage-limits) for runs paused by an agent's subscription limit.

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

- A resolved prompt is at most 1 MiB, and Vela sends all of it to Codex. Codex 0.180.0 accepts at most 1,048,576 characters. If Codex refuses a turn, the step fails with its message and can be retried. A single message from Codex over 8 MiB ends the attempt as uncertain.
- A declared output over 1 MiB is refused.
- A workspace file output whose content did not change since dispatch is refused. Prefer `final_response` or `stdout` for reports that may repeat identical text.

### At the round limit

When the last round ends without a stop verdict, the run pauses and, with notifications on, Vela tells you the loop limit was reached. The run screen shows the last verdict and the report of the last round, with two buttons:

- **Continue with last result** asks for confirmation, then runs the steps after the loop. They read the last round, and their conditions see its verdict.
- **Cancel run** stops the run.

The limit cannot be resumed, skipped, retried or rerun. If you edit files by hand while the run waits, Vela refuses to continue it or to make a linked rerun of it. If the sample continues after `CHANGES`, its conditional polish and final test are skipped.

### Running the loop sample

Use a disposable Go module with tests, a Git repository with a commit and an index, and both agents. Copy [the review prompt](examples/prompts/review.md) to `prompts/review.md` in the project. A `prompt_file` path is relative to the workspace. Supply a ticket when starting.

Choose a Codex **Workspace write** profile for `implement` and `polish`. Keep `plan` and `review` at **Read-only**. `review` runs Claude Code, which has no built-in tools at that level and sees only the text in its prompt, so the sample supplies the plan, test results, diff and previous review.

The sample allows up to five rounds with two agent turns per round, plus the plan and polish turns: at most 12 agent turns. The loop timeouts total at most 280 minutes, and polish and its test add at most 30 minutes. The plan uses the default timeout, which can be unset, so there is no fixed total unless you set one. These figures exclude pauses and manual retries.

The changes command copies the Git index and uses the copy to include new, non-ignored files in the diff without changing your index. It fails outside a Git repository, in a repository with no index yet, or before the first commit. Make a commit and ensure an index exists before running it. Ignored files are not included.

## Permission levels and switches

In **Agents**, each profile has a permission level and a few switches. The run preview shows them for each agent step, and the confirmation before a start lists them again. A new profile is **Read-only** with **Project instructions** on, **Skills** on for Codex, and **MCP servers** off. A step that uses no profile, because neither the step nor its project names one, is **Read-only** and loads nothing. These settings are for agent steps only. Command steps always run with your account's access.

### Levels

| Level | Claude Code | Codex | Antigravity (v4.0.0) |
|---|---|---|---|
| **Read-only** | No built-in tools. Claude cannot open, change or run anything on its own. | Reads files and runs commands that change nothing, inside its read-only sandbox. | Reads files in the workspace. Vela gives it the list of file names, because it has no search tool. Cannot edit files or run commands. |
| **Read files** | Reads and searches files in the workspace without asking. | Not offered. | Not offered. |
| **Workspace write** | Also edits and writes files in the workspace, and asks before each one. | Also edits files in the workspace, inside its sandbox, without network access and without asking. | Reads files in the workspace without asking. Edits and writes files in the workspace, asking before each one. Cannot run commands. |
| **Run commands** | Also runs commands. **They have no sandbox and use your account's access.** Vela asks before every command. | Not offered. Codex already runs commands inside its sandbox. | Also runs commands inside Antigravity's sandbox, without network access or your home folder. Vela asks before every command and refuses one that asks to leave the sandbox. **At this level its file tools change files in the workspace without asking.** |

A command that you allow Claude to run starts in a shell that first loads your own shell setup. An alias or function defined there can change what the command does.

### Switches

A new profile starts with every switch on except **MCP servers**, at any level. A profile that you saved earlier keeps its switches. With the defaults, the agent therefore reads the instructions of a folder, and Codex also its skills, from the first run, so that folder can steer the agent. Turn the switches off before you run in a folder you do not trust.

| Switch | Claude Code | Codex | Antigravity (v4.0.0) |
|---|---|---|---|
| **Project instructions** | Claude is given `CLAUDE.md` from the workspace, or `AGENTS.md` if there is none. | Codex loads the project's `AGENTS.md` files. | Vela adds the `AGENTS.md` at the top of the workspace to the prompt; other instruction files do not load. |
| **MCP servers** | The servers in the project's `.mcp.json`. Vela asks before every call. | The servers, plugins and apps of your Codex configuration. **Calls do not ask and run outside the sandbox.** | Not offered. |
| **Skills** | Not offered. | Your own skills and the project's skills. | Not offered. |

- An Antigravity step needs a profile with a chosen model and effort. Antigravity runs with a private configuration, so your own Antigravity rules, hooks, servers and skills do not load. At **Read-only** and **Workspace write**, Vela sends the names of the project files, up to 2,000, without files that Git ignores. Vela refuses an Antigravity prompt that starts with `/`.

- A profile can name its MCP servers, and a step then uses only those. Claude Code takes them from the project's `.mcp.json`. Codex takes them from the `mcp_servers` table of your configuration, with plugins, apps, computer use and browser use off, so their servers cannot be named one by one. A named server that is not there is left out, and Vela says so. A profile with no list uses every server.
- Your personal `~/.codex/AGENTS.md` always applies to Codex, with **Project instructions** on or off.
- For Claude Code, the instruction file and `.mcp.json` must each be a regular file inside the workspace of at most 64 KiB, and the instruction file must be UTF-8 text. Files that the instructions import are not included.
- Claude Code's servers start from `.mcp.json` as the file is when the step starts, even if an earlier step changed it.
- With **MCP servers** on, Vela refuses a Claude prompt that starts with `/`, because it would run a server's command without asking. This includes a prompt that starts with a path, such as `/tmp/report.md`, and one with blank lines or spaces before the `/`. Put a word first. A profile that names its servers is not refused in a project that has none of them.
- Codex does not load the servers of a project's `.codex/config.toml` unless Codex trusts that project.

### What Claude Code asks you

Codex never asks: Vela declines every Codex approval request. Claude Code's requests appear in the run monitor, with **Allow tool** and **Deny tool**.

- **Writes and edits.** Check the relative target. Write may create a missing file and its missing folders. Write and Edit refuse a file with more than one hard link.
- **Commands and MCP calls.** The monitor shows the whole command or call, with line breaks as they are. It says how many lines there are and when some are out of view. Read to the end before you answer. Control characters and text direction marks appear as `⟨U+XXXX⟩`.

A write outside the workspace, into Git metadata or through a symbolic link is refused without asking, and so is a read outside the workspace. Vela also refuses a command or call that is longer than 4 KiB, holds a secret that Vela knows or cannot be read. These limits apply to Claude's requests. They do not restrict what an allowed command does.

**A denial fails that attempt**, whether you chose **Deny tool** or it was refused without asking. That includes a read outside the workspace.

### Editing without asking

For Claude Code at **Workspace write** or **Run commands**, **Edit without asking** is off by default. When it is on, ordinary edits and writes in the workspace go ahead without a question. Paths with a dot-prefixed part, `AGENTS.md`, `CLAUDE.md`, `AGENTS.override.md`, `CLAUDE.local.md`, workflow prompt files and project context files still ask. Writes outside the workspace or into `.git` are refused, including through links. Commands and MCP calls still ask.

A run keeps the **Edit without asking** it was reviewed with, so changing it stops resume, retry, approve and continue as a level change does, and a run from v1.4.0, which did not record it, needs **Run again** if its profile has it on.

Codex at **Workspace write** already edits without asking. **Later command steps run the edited code with your account's access and no sandbox.** Review the workflow and its commands before starting.

### After an upgrade from v1.3.0 or earlier

**Project instructions**, **MCP servers** and **Skills** are off in your existing profiles. A Codex profile that relied on your MCP servers, skills or project `AGENTS.md` needs those switches turned on. **Edit without asking** stays as you had it.

v1.3.0 and earlier could also make Codex record a project as trusted when a Codex step ran with a **Workspace write** profile, whether or not it changed anything. Codex then loads that project's own Codex settings and MCP servers, also outside Vela. Vela does not change your Codex configuration. To find such a project, look in `~/.codex/config.toml` for an entry like this:

```toml
[projects."/path/to/your/project"]
trust_level = "trusted"
```

The path is the top folder of the project's Git repository. For a Git worktree it is the main checkout, not the worktree's folder. Outside Git it is the project folder. Codex writes the same entry when you trust a project yourself, and the two look alike. Remove the entry if you do not want that project trusted.

## Model and effort for one run

The run dialog can use another model or effort for one run, without changing a profile. It has one closed line for each enabled agent step, with a loop step listed once. The line shows the values of the profile in effect: the step's profile, or the project's default. Open it to choose from the same models and efforts as in the profile form. **Use the profile's values** takes the choice back.

The run preview marks each step that has a choice with **Chosen for this run**, and the confirmation says the same. A change needs a new preview before you can start. A loop step uses its choice in every round.

**Run again** and rerun keep the choices of the earlier run and list them before you confirm. Steps without a choice use their profile as it is then. You cannot change a choice there: to choose again, start the workflow from the run dialog.

## Session continuity

An agent step can set `continue: STEP` (or choose **Session** in the editor) to continue the session of an earlier agent step in the same run, so a follow-up step such as fixing review findings remembers what it read and tried before. Without `continue`, a step starts a new session.

- **Which steps can be named.** `STEP` must be an enabled earlier agent step using the same agent (`claude`, `codex` or `agy`). Inside a loop, a step may name itself: round 1 starts a new session, and each later round continues its own session from the round before.
- **Settings and permissions.** The continuing step keeps its own profile, permission level, model, effort, prompt and outputs. Its tools and sandbox follow its own profile, but it knows everything the earlier session has read, whatever its own permissions are.
- **Forks and retries.** Every continuation forks the accepted attempt's session, leaving the earlier session untouched so a retry starts from the same point again. A linked rerun can continue a session from its parent run; **Run again** starts fresh.
- **Skipped steps and missing sessions.** If the named step was skipped, there is no session and the step starts a new session instead. If the CLI can no longer open a saved session, the attempt fails before starting a turn with **The session to continue is no longer available**. Use **Rerun from STEP** to make a new session.
- **Storage.** Only sessions that a later step continues are kept; the run preview and confirmation list which steps are kept. For Claude Code and Codex, the transcript stays in the CLI's own storage under its own cleanup rules, and Vela stores only the session ID and which attempt it continued. For Antigravity, Vela keeps the session folder (which holds the conversation) in its own storage. Settings counts these folders under **Local storage**, and its cleanup removes those of finished runs older than the retention time. With a retention of 0 days they stay.

## Usage limits

When Claude Code or Codex reports that a usage or credit limit was reached, Vela pauses the run at that step instead of failing it, keeping completed steps and earlier attempts intact. The run page shows the agent's message and the reset date in local time. That date comes from the agent and can be unknown.

- **Resume** tries the limited step again, either after the reset or earlier. If the limited attempt changed files in the workspace, those changes stay and **Resume** continues with them; both the run page and the confirmation say so. For a credit limit, waiting may not lift the limit.
- **Protected steps.** If the limited step sits behind an approval gate, the run fails instead of pausing. Use **Rerun from** to go through the approval again.
- **Automatic resume.** In the Run dialog, you can choose **Resume by itself after a usage limit** (off by default, never remembered, and kept by **Run again** and linked reruns). When a usage limit with a known reset time stops a step whose recorded level is **Read-only** or **Read files** without MCP servers, and the attempt changed no files, Vela plans a resume one minute after the reset, at most 3 times per run. Vela must stay open; after a restart it does not resume by itself until you confirm a manual **Resume**.
- **Stopping or cancelling.** Use **Cancel automatic resume** on the run page to drop a planned resume; you can still resume by hand. At the due time, Vela checks that the workflow version, review, agent records, executables and workspace still match what you confirmed and that no other run has a possible survivor process. If anything changed, Vela drops the plan, says why on the run page, and notifies you once. If all run slots or the workspace are busy, Vela waits and checks again.

## Worktrees

A run can use its own Git worktree so changes stay on a new branch in a separate folder and your project folder is not touched.

- **Switching it on.** Turn on **Start runs in their own Git worktree** in a project's settings to make it the default for that project, or toggle **Run in its own Git worktree** in the Run dialog for one run. It requires a non-bare Git repository with at least one commit and no merge, rebase or sparse checkout in progress.
- **What is not in it.** A worktree starts from the current commit (`HEAD`). Uncommitted changes, ignored files and folders (such as `node_modules` or `.env`), and submodules are not copied into it, so a build or test step may need to install dependencies first. Run preview lists what the project folder has that will not be in the worktree. Context files and `.mcp.json` must match the current commit before starting.
- **Where it lives.** Vela creates each worktree under `~/Library/Application Support/Vela/worktrees/<run id>`. Settings → **Local storage** shows how many worktrees exist, how much space they use, and opens the folder in Finder.
- **Removing it.** Open the branch disclosure on the run page to see the folder and base commit, open it in Finder, or choose **Remove worktree** once the run has ended (completed, failed or cancelled). Vela asks for confirmation before removing it and tells you whether the branch was kept or removed because it had no commits of its own.
- **Reviewing, committing and pushing.** Once a run has ended (completed, failed or cancelled) with no uncertain attempt, choose **Review changes** in the worktree panel to open the review page (`#/review/<run id>`). Vela writes the change to a Git tree and shows the branch, base commit, anything Vela already published for this run, commits made by steps with their authors, and each changed file (open a file to load its difference; binary files show their sizes).
  - **Identity.** Vela commits with the project's chosen commit identity, or with what Git configures for that worktree, or lets you pick another saved identity from Settings. Commits already made by agent or command steps keep their own authors.
  - **Hooks and Git LFS.** Repository hooks (such as `pre-commit` and `pre-push`) do not run, so an approved tree cannot be altered after review; the review names any active hooks. A change with files stored by Git LFS cannot be pushed from Vela because LFS uploads depend on the `pre-push` hook — push that branch from a terminal instead.
  - **Pushing and earlier commits.** Nothing is pushed unless you choose a remote. If the remote does not yet have earlier commits before the base commit, the review lists them and warns that Vela did not check them. Interactive sign-in prompts are disabled, so a push that needs a password fails with Git's redacted message. The commit stays on the branch, and you can repeat the push from the refreshed review (or push existing commits without making a new commit). A push whose result is not known may have arrived on the remote; pushing again is safe.
  - **After a commit.** The workspace no longer matches the run's checkpoint, so this run can no longer be rerun from a step; use **Run again** to start a new run.
- **Reruns and Run again.** A linked rerun stays in the same worktree so earlier changes remain in place. **Run again** starts a fresh run in a new worktree.

## Compare two runs

Open a run, choose **Compare**, and pick another run of the same workflow. A rerun's parent is at the top of the list, which holds the 200 newest runs. The run that started first is on the left.

The page shows each run's status, start, elapsed time and workflow version, the run inputs, and one row for each step. Elapsed time runs from the start to the run's last event, so it includes waiting. Steps match by ID and kind, and a loop step by its round too. A step that only one run has says so. Open a row to see its status, attempts and duration, the profile, model and effort that the run recorded, and its prompt or command and outputs. The last attempt is shown, and each side can choose another. A reused step names the run that produced its result.

A compared value reads one of four ways:

- **Same**: the two values are equal.
- **Different**: the changed lines are shown.
- **Different, but only in removed secrets or beyond the shown part**: what Vela can show looks equal, but the stored values are not.
- **Cannot be compared**: at least one value is not available, and the page says why. A step may never have started, or been skipped, or made no such output. A context file that was edited after the run makes its prompt impossible to rebuild, because Vela stores only the file's hash.

A value that only one run has reads **Added** or **Removed**. The page is a snapshot: while a run is not finished, **Refresh** reads it again.

## Test one step

Open a saved workflow, select an agent or command step, and choose **Test…** to run that step on its own with sample values in place of earlier step outputs. Pick a project from the menu to review the workflow and open the test dialog. Save edits before testing.

- **Real effects.** A test is a real run of one step: an agent turn uses quota, and a command or writing agent changes files. Turn on **Run in its own Git worktree** when testing a step that writes so changes stay on a separate branch and your project folder is not touched.
- **Samples and copying.** Once the workflow version is trusted for the project, the dialog asks only for the run inputs and earlier outputs that the step refers to (`steps.STEP.outputs.NAME.content` and `previous.STEP.outputs.NAME.content`). A `final_line` sample chooses from its listed values or **Empty**; other samples take text and may be left empty, matching a skipped step or the first round of a loop. Choose **Copy from a run…** to load accepted outputs from an earlier real run of the same workflow, then edit them as needed.
- **What is not evaluated.** The step's `when` conditions are not evaluated, a step in a loop runs once without rounds, earlier approvals in the workflow are not asked, and a step that continues a session starts a new one. The preview and native confirmation list every notice that applies.
- **Steps that cannot be tested.** Approval steps have no **Test…** button. Disabled steps must be enabled and saved first. Steps targeted by any approval cannot be tested, whatever the approval's conditions are.
- **No retry or continuation.** A test has one attempt, never retries and offers no automatic resume. A failure or usage limit ends it as failed. On the run page and in lists, a test is labelled with its step; **Cancel** stays available while it is active, and **Open workflow** replaces the continuation controls once it ends. Tests are never offered for comparison, and Executions can filter them with **All runs**, **Without tests** or **Tests only**.

## Agent questions

Turn on **May ask you questions** (`questions: true`) on an agent step to let the agent pause for your answer in the middle of an attempt. Off by default.

- **What counts as a question.** Only what the CLI marks as a question: Claude Code's `AskUserQuestion` request, or a Codex message with a list of questions. Plain text that reads like a question is ordinary output.
- **How to answer.** Waiting questions appear on the run page with their choices (single or multiple choice) and a text field for your own answer. Every question in one request is answered together with **Send answer**. Each answer is plain text up to 4 KiB and passes the credential check.
- **Waiting time and timeout.** A question waits up to 30 minutes for your answer, and the step's timeout keeps running meanwhile. If no one answers in time, the attempt fails with **No one answered** and can be retried as usual.
- **Approves nothing.** An answer is sent to the provider and stored with the run (redacted as in logs). It never approves a tool permission or a workflow approval gate.
- **When it is off.** Claude Code does not receive the question tool. Codex has no switch to disable it; if Codex asks anyway, Vela leaves the question out of the step's response and, if no other response follows, fails the attempt with a message naming the setting. When it is on, a Codex step can use more than one turn.

## Running the example

Use a disposable Go module with a test suite, Git, and both agents available. Review commands and project instructions before starting. Keep plan and review on the default read-only level. In Agents, create a **Workspace write** profile and select it on the implementation step. Check each agent step's level and switches in Run preview. Remove environment references from the project and profiles before running.

The sample uses a read-only `git diff --stat` command after approval so a first trial has no remote side effects. The implementation step can still modify local files. A failed test stops the run. A rejected gate prevents the final command. To fix a failure, start a linked rerun from implementation and review fresh evidence.

The default failure policy is stop. `max_attempts` includes the first attempt. Automatic retries require a verified repeatable operation. See [execution rules](technical.md) for manual retries and recovery.
