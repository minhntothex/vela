# Changelog

One section per version. See the [roadmap](backlogs/roadmap.md) for planned work.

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
