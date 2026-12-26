# Changelog

One section per version. See the [roadmap](backlogs/roadmap.md) for planned work.

## v4.0.0 (2026-12-26)

- Vela runs Antigravity (`agy`) next to Claude Code and Codex. Create a profile for it in Agents and choose a model and an effort. A step then uses it like the other agents, with limits, retries, conditions, loops and the live monitor.
- An Antigravity profile has three levels. **Read-only** reads files in the project. **Workspace write** also edits files and asks before each change. **Run commands** also runs commands and asks before each one. They run in Antigravity's own sandbox, which has no network and cannot read your home folder. At that level its file tools change files in the project without asking.
- Antigravity runs with a private configuration. Your own Antigravity rules, hooks, servers and skills do not load, and neither do those of the project. The project's `AGENTS.md` is read if **Project instructions** is on.
- At **Read-only** and **Workspace write** Antigravity has no tool to search files, so Vela sends it the names of the project files, up to 2,000. The run preview says so.
- An Antigravity step can ask you a question, pause at a usage limit with the reset time, and continue the session of an earlier Antigravity step.
- Settings shows the size of the kept Antigravity sessions. **Cleanup** removes those of finished runs older than the retention time.

The database stays at number 17. v3.0.0 does not know Antigravity and refuses its profiles and workflows.

Known limits:

- Vela works with Antigravity 1.6.4 and refuses every other version, because the protection of a step depends on details that Google does not document. After `agy` updates itself, its steps fail and name both versions until a new Vela accepts the update.
- Opening a session can take more than 30 seconds.
- A step goes on while a command that Antigravity started in the background still runs. Stop the step, or set a time limit.
- One denied request fails an Antigravity step.
- MCP servers, skills and **Edit without asking** are not offered for Antigravity.
- Kept sessions hold the conversation. With a retention of 0 days, the default, they stay until you change it.
- Pausing at an Antigravity limit was checked with recorded messages, not with a real limit.
- A run with all three agents was checked with the real CLIs, but not through the windows of the app.

## v3.0.0 (2026-12-26)

- A usage or credit limit of Claude Code or Codex pauses the run at its step instead of failing it. The run page and the notification name the limit and, when the agent reports it, the reset time. A limit does not use up a retry. A step that an approval protects still fails.
- **Resume by itself after a usage limit** is a new choice in the Run dialog, off by default. Vela then resumes a run after the reset, at most 3 times, if the limited step only reads, uses no MCP servers and changed no files. Vela has to stay open.
- **Compare** on a run page shows two runs of one workflow side by side: status, settings, prompts, commands and outputs. What cannot be compared is never shown as the same.
- A run can work in its own Git worktree on a new branch, so several runs of one project can write at the same time. It is a choice for each run, and a project can turn it on by default.
- **Review changes** on a finished run with a worktree shows everything it changed. After your approval, Vela commits exactly that and, if you choose a remote, pushes it. Vela never force-pushes, and a change after the review refuses the approval.
- Settings keeps name and email pairs for these commits, and a project can choose one. Vela does not edit your Git configuration.
- **Remove worktree** names what would be lost before it removes anything. Settings shows how many worktrees there are and their size.
- **Test…** in the step editor runs one step of a workflow with sample values, which you type or copy from an earlier run. A test is a real run: an agent uses quota, and a step that can write changes files. Tests are labelled, and Executions can show only tests or only real runs.
- An agent step can continue the session of an earlier step with `continue`, so a step that fixes findings remembers the work before it. In a loop a step can continue its own session of the round before.
- An agent step can ask you a question while it runs, with `questions: true`. The question and your answer are on the run page. A question waits 30 minutes. Steps without the setting get no question.
- The confirmation before a run shows `<`, `>` and `&` in a command as they are, not as codes such as `\u003e`.

The local database is updated to number 17, and v2.0.0 and earlier refuse to open it. Before you update, quit Vela and copy `~/Library/Application Support/Vela`. A workflow YAML with `continue` or `questions` is also refused by v2.0.0 and earlier.

Known limits:

- Files that Git ignores, such as installed dependencies or `.env`, are not in a new worktree. The preview counts them.
- Repository hooks such as `pre-commit` and `pre-push` do not run for a commit or push by Vela.
- Vela does not push a change with files stored in Git LFS. Push that branch from a terminal.
- A push that needs a password fails. The commit stays and you can push again.
- After Vela commits, a rerun from a step of that run is refused.
- A continued step knows everything the earlier session has read, whatever its own permissions are.
- The CLI keeps the transcript of a session that a later step continues, under its own cleanup rules. If it is gone, the step fails and says so.
- A Codex step with questions can use more than one turn.
- **Review changes** can take several seconds to open, also for a small change.
- Pausing at a limit was checked with recorded messages, not with a real limit in the app.
- Continuing a session that uses MCP servers was not checked.

## v2.0.0 (2026-12-25)

- Vela has a new look, in light and dark. Amber marks what waits for you and blue marks what is running, and lists name each state with an icon and a word. The fonts ship with the app, and paths, commands, logs and times are set in a fixed-width type.
- The run page shows a strip with a named cell for each step, and counts of completed, failed and skipped steps. A waiting approval, question, permission request or loop limit appears above the steps.
- Lists have lined-up columns. In Executions the filters and paging stay in place while the table scrolls. Overview and Executions no longer show run IDs; the run page does.
- You no longer select a project first. Choose **Run** on a workflow and pick the project there. Each run belongs to the project it was started in, so you can control runs of several projects without switching. The Git branch is no longer shown.
- The workflow page is rebuilt around its steps, with a **Form** and **YAML** switch and **Workflow settings**. Changing a step ID updates the references to it. Prompt files are not changed; Vela warns you to update them.
- To reorder steps, press **Edit steps** and drag, or use ⌥ ↑ and ⌥ ↓. The Move up and Move down buttons are gone.
- Import, Duplicate, Export and Delete open dialogs over the workflow list.
- A workflow can have a description of up to 500 characters.
- While a page loads, it shows the shape of its content. A failed load says what could not load and offers **Try again**.
- Projects show their own logo when the folder has one. Nothing is fetched from the network.
- MCP servers are chosen one by one, for Codex and Claude Code, and the run preview names them. A profile you saved with MCP servers on still loads every server.
- A new profile loads the project's instructions, and a new Codex profile also loads skills. The agent reads them from the folder in the first run, so turn the switches off for a folder you do not trust. Profiles you already have keep their settings.
- The confirmation before a run names the project.
- ⌘B collapses the sidebar. The sidebar shows the version, and the theme is chosen in Settings.
- Keyboard focus stays on a control after dialogs, menus, deletions and retries, and control borders are stronger.
- A failed export now says whether the file could not be written or no location was given.

The local database is updated to number 12, and v1.4.3 and earlier refuse to open it. Before you update, quit Vela and copy `~/Library/Application Support/Vela`. A workflow YAML with a description is also refused by v1.4.3 and earlier.

Known limits:

- Commands that Claude Code runs have no sandbox. They use your account's access and your shell setup.
- One denied request fails the step, even if Claude Code finishes its answer.
- Your personal `~/.codex/AGENTS.md` always applies to Codex.
- An earlier step can change `.mcp.json`, and a later Claude step with **MCP servers** on starts what it then says for the servers the profile uses.
- When a Claude step is given at least one MCP server, Vela refuses a prompt that starts with `/`, including a path.
- With **Every server**, Codex may start servers that are not in your `mcp_servers` table, such as the one for its apps. Their calls do not ask.
- Servers of Codex plugins and apps cannot be chosen one by one.
- Choosing MCP servers one by one was checked with stand-in CLIs, not in a real turn.
- A prompt of 1 MiB costs about 275,000 input tokens.
- A single message over 8 MiB from Codex, or over 1 MiB from Claude Code, still ends the attempt as uncertain.
- If your shell takes longer than 10 seconds or fails, Vela keeps the short `PATH`. Open Vela from a terminal instead.
- After you install a tool into a new folder, quit Vela and open it again.
- A logo you change inside a project folder shows after Vela is opened again.
- The new interface has not been checked with VoiceOver.

## v1.4.3 (2026-12-23)

- Fixed: a Codex step with a long prompt failed before anything was sent, and its attempt was left uncertain, so it could not be retried. Vela now sends every prompt it can resolve, up to 1 MiB. Codex 0.180.0 was tried with real turns of 300 KiB and 1 MiB. See the [checks](docs/evidence/v1.4.0-capabilities.md#prompt-size-with-codex-01800).
- Fixed: one long message from Codex, such as a command with a lot of output, could end a running step. Vela now accepts messages up to 8 MiB.
- When Codex refuses to start a turn, the step now fails with Codex's own message and can be retried. If the step has automatic retries, they apply.

The local database does not change. The known limits of v1.4.2 still apply. Also:

- A prompt of 1 MiB costs about 275,000 input tokens.
- A single message over 8 MiB from Codex, or over 1 MiB from Claude Code, still ends the attempt as uncertain.

## v1.4.2 (2026-12-23)

- Fixed: Vela opened from Finder or the Dock could not run Codex installed with npm, or commands that need `node` or `pnpm`, because macOS gives such an app a short `PATH`. Vela now runs your login shell once at start and takes `PATH`, and nothing else, from it. Your shell startup files run. A start from a terminal is unchanged. See [what Vela runs at start](docs/macos.md#what-vela-runs-at-start).
- Codex 0.180.0: writing a file and cancelling were tried with a real agent, and the profile check now shows **Interrupt** as **Available**. See the [checks](docs/evidence/v1.4.0-capabilities.md#writing-and-cancelling-with-codex-01800).

The local database does not change. The known limits of v1.4.1 still apply, except the one about Codex 0.180.0. Also:

- If your shell takes longer than 10 seconds or fails, Vela keeps the short `PATH`. Open Vela from a terminal instead.
- After you install a tool into a new folder, quit Vela and open it again.

## v1.4.1 (2026-12-23)

- Fixed: turning **Edit without asking** on or off in a profile did not stop an earlier run from being resumed, retried, approved or continued. A run reviewed as asking before each edit could go on without asking. Runs now record this option, like the level and the switches.
- An unfinished run from v1.4.0 whose profile has **Edit without asking** on is refused, because v1.4.0 did not record the option. Use **Run again**, or turn the option off to continue with questions.
- v1.4.0 was tried with real agents: Codex with **Skills** and **MCP servers**, and Claude Code writing files with and without asking. See the [trial](docs/evidence/v1.4.0-capabilities.md#trial-of-the-released-build).

The local database does not change. The known limits of v1.4.0 still apply, except the one about Codex's MCP servers and skills. Also:

- With **MCP servers** on, Codex may start servers that are not in your `mcp_servers` table, such as the one for its apps. Their calls do not ask.
- With Codex 0.180.0, only a read-only step was tried. Writing files and cancelling were not.

## v1.4.0 (2026-12-23)

Agent permissions. Each profile says what its agent may do and load, and Vela checks it when the agent starts.

- Claude Code has two new levels. **Read files** lets it read and search the workspace. **Run commands** also lets it run commands, and Vela asks before each one. See [permission levels](docs/workflow.md#permission-levels-and-switches).
- New switches, all off by default: **Project instructions**, **MCP servers** and, for Codex, **Skills**.
- The preview and the native confirmation show the level, the switches and what they mean for each agent step. Vela stops a step whose agent starts with more than its profile allows.
- Change the model and effort of a step for one run in the run dialog. The profile stays as it is. See [model and effort for one run](docs/workflow.md#model-and-effort-for-one-run).
- Each run records the permissions it was reviewed with. If a profile's permissions change, an earlier run cannot be resumed, retried, approved or continued until you restore them. **Run again** uses the profile as it is now.
- A question from Claude Code shows the whole command with its line breaks and says when part of it is out of view.
- Claude steps ignore five variables that a terminal may pass to Vela and that would load a plugin or change a command, a request or the effort: `CLAUDE_CODE_PLUGIN_DIRS`, `CLAUDE_ENV_FILE`, `CLAUDE_CODE_SHELL_PREFIX`, `CLAUDE_CODE_EXTRA_BODY` and `CLAUDE_CODE_EFFORT_LEVEL`.
- Fixed: Claude Code 2.1.357 made every Claude step fail.
- Fixed: a rerun failed after any change to a profile or a setting.
- Fixed: a Codex step with **Workspace write** made Codex mark the project as trusted.

**Your Codex profiles change.** Codex steps no longer load your MCP servers, plugins, apps, skills or the project's `AGENTS.md` until you turn those switches on. Projects that an earlier version marked as trusted stay marked. See [after an upgrade](docs/workflow.md#after-an-upgrade-from-v130-or-earlier).

Upgrading updates the local database, and v1.3.0 cannot open it afterwards. Back up `~/Library/Application Support/Vela` first if you may want to return to v1.3.0.

Known limits:

- Commands that Claude Code runs have no sandbox. They use your account's access and your shell setup.
- One denied request fails the step, even if Claude Code finishes its answer.
- Your personal `~/.codex/AGENTS.md` always applies to Codex.
- An earlier step can change `.mcp.json`, and a later Claude step with **MCP servers** on starts what it then says.
- With **MCP servers** on, Vela refuses a Claude prompt that starts with `/`, including a path.
- Codex's MCP servers and skills were checked with stand-in CLIs, not in a real turn. See the [live run](docs/evidence/v1.4.0-capabilities.md).

## v1.3.0 (2026-12-23)

Bounded loops. A group of steps can repeat until a review passes, up to a limit you set.

- Add a loop under **Workflow settings** or with `loops` in YAML. The last step gives a verdict in its final line, and the loop stops when the verdict meets your rule. See the [guide](docs/workflow.md#repeating-steps) and the [example](docs/examples/loops.yaml).
- A step can read what the previous round produced, such as the last review.
- When the rounds are used up, the run pauses and notifies you. Read the last report, then continue with that result or cancel.
- The preview shows the most agent turns and the longest time a run can take. The monitor groups steps by round.
- A Claude profile with **Workspace write** has a new **Edit without asking** option, off by default. Vela still asks for dot files, `AGENTS.md`, `CLAUDE.md`, prompt files and context files. Later command steps run the edited code with your account's access. See [editing without asking](docs/workflow.md#editing-without-asking).
- Declared command output can be up to 1 MiB.

Upgrading updates the local database, and v1.2.0 cannot open it afterwards. Back up `~/Library/Application Support/Vela` first if you may want to return to v1.2.0.

Known limits:

- Loops cannot be nested.
- Editing workspace files by hand while a run waits at the round limit prevents continuing.
- A Codex request over 256 KiB fails with an uncertain attempt. macOS refuses a command argument close to 1 MiB.
- Run search does not match names such as "round 2".
- In the example, `implement` receives the plan but not the ticket, and nothing reviews the changes that `polish` makes. Check them yourself. See the [live run](docs/evidence/v1.3.0-loops.md).

## v1.2.0 (2026-12-22)

Conditions. A step can run or be skipped based on a run input or an earlier result.

- Add **Run only when** to any step in the editor or `when` in YAML. The tests are present, absent, equals, not equals and contains, and all of them must hold. See the [guide](docs/workflow.md#conditions) and the [example](docs/examples/conditions.yaml).
- A step skipped by its condition leaves empty text for later steps. **Validate** warns about steps that may receive it.
- An approval can have a condition too. If it is not met, the protected step runs without asking. The preview names each approval that may be bypassed, and **Start run** waits until you acknowledge it. The native confirmation repeats the warning.
- The monitor shows why a step was skipped. It names the reference and test, not the compared value.
- Fixed: feedback typed as an approval appeared could be lost, and feedback for one approval could be sent with the next.

Upgrading updates the local database. Back up `~/Library/Application Support/Vela` first if you may want to return to v1.1.0.

Known limits:

- When a skipped step leaves an agent prompt empty, that step fails and the history does not say why. The preview warns about it, and the step's resolved inputs explain it.
- There is no `or`, nesting, number comparison or condition on a failed step.
- Approving a gate shows bypass warnings for later approvals only in the native confirmation.

## v1.1.0 (2026-12-21)

Easier authoring. The engine did not change.

- An **Insert** menu in the step prompt lists the workflow inputs, outputs of earlier enabled steps and project context files, and inserts the template reference at the cursor. With a prompt file it copies the reference instead. It offers `.content` only, because desktop prompts cannot read artifact paths.
- A **YAML** view in the workflow editor edits the saved definition. Saving creates a new version of the same workflow and still needs review. Comments and key order are not kept.
- Profiles of one agent that resolve to the same executable share one Check CLI result.
- Test runs from `frontend/` work again. They had passed only because of a cache.

## v1.0.1 (2026-12-21)

Fixes from the v1.0.0 audit and live checks.

- Run preview, workflow Save, Import and profile Save say what failed instead of one generic message. Saving a profile with environment references is refused.
- A failed Codex or Claude turn keeps a short provider message as its reason, for example a model the account cannot use. The message is redacted and limited to 300 bytes.
- Interrupt is now reported as available for Claude Code 2.1.353 and codex-cli 0.179.0, after a live check of each.
- "Default shell" and "Maximum attempts" are removed from Settings because they had no effect.
- The Agents screen notes that an account may not be able to use every listed Codex model.
- README, product, technical and testing documents no longer describe features that are not in v1.0.x.

## v1.0.0 (2026-12-21)

First release for macOS 14 and later. The [disk image](docs/macos.md) includes
Vela.app and an Applications shortcut. Vela uses the Mochi icon in Finder and
the sidebar and shows its version in the status bar. This build is signed
ad hoc, without Developer ID or notarization.

### What is in it

- Projects with a workspace, context files and a default agent profile.
- Workflows in YAML with agent, command and approval steps, typed inputs and
  template references to earlier outputs. Import, duplicate and validate in the app.
- Claude Code and Codex agents. Profiles set the executable, model and effort.
  Check CLI reports the version and which capabilities the CLI gives.
- Execution history, a live monitor with logs, cancel, approvals, replay and
  linked reruns from a checkpoint.
- Read-only by default. A **Workspace write** profile lets an implement step edit
  files. Codex edits inside its sandbox with the network off. Claude Code gets
  Read, Edit, Write, Glob and Grep, and each Write or Edit asks for Allow or Deny.
  Vela refuses paths outside the workspace and anything in `.git`.
- Secrets that are in Vela's environment at startup are masked in logs, previews
  and exports.

### Known limits

- macOS only. Windows is not verified.
- Not signed with a Developer ID. Not checked on Apple silicon or a clean macOS install.
- Codex steps can call MCP servers from your own Codex configuration. The sandbox
  does not cover them.
- A write approved in Allow or Deny can race a file change before Claude opens it.
- Interrupt is reported only for Claude Code 2.1.346 and Codex 0.177.3. Other
  versions show Unknown, and cancel still works.
- Environment references on profiles are refused. "Default shell" and "Maximum
  attempts" in Settings have no effect yet.
- The Agents screen lists Codex models that some accounts cannot use. The run
  then fails with a generic turn error.
