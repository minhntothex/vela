# Changelog

One section per version. See the [roadmap](backlogs/roadmap.md) for planned work.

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
