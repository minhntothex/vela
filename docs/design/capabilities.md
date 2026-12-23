# Agent capability profiles (v1.4.0 design note)

[Delivery plan](capabilities-plan.md) · [Backlog item](../../backlogs/agent-capability-profiles.md)

A profile says what its agent may do. The run preview shows it for each step, Vela checks it when the agent starts, and the run records it.

## What happens today

Measured on 2026-12-23 with Claude Code 2.1.357 and Codex CLI 0.179.0, macOS 14, without a model turn. A local server stood in for the model API and saved what each CLI would have sent.

- **Claude** starts with nothing from the user or the project. At read-only it has no tools at all, so it cannot open a file.
- **Codex** is not isolated. A read-only step loads the user's and the project's `AGENTS.md`, the user's skills, plugins and apps, and every enabled MCP server. The preview only says "Codex · read-only". MCP servers run outside the sandbox.

The backlog item says all of these are off. That is true for Claude only. v1.4.0 makes it true for Codex where Codex allows it.

## Levels

| Stored value | Agents | What the agent gets |
|---|---|---|
| `read-only` (default) | Both | Claude: no tools. Codex: its read-only sandbox, which can read files and run commands that change nothing. |
| `read-files` | Claude | Read, Glob and Grep inside the workspace, without a question. |
| `workspace-write` | Both | As today. Claude: also Edit and Write, asking unless **Edit without asking** is on. Codex: its workspace sandbox, no network. |
| `run-commands` | Claude | `workspace-write` and Bash. Vela asks before **every** command, also with **Edit without asking** on. |

Codex has no `run-commands`, because it already runs commands inside its sandbox. Claude's commands have no sandbox: an allowed command has the account's access. The profile form, the preview and the native confirmation say so.

A question shows the complete command. Vela denies a command it cannot show completely.

## Switches

All are off by default and independent of the level.

| Switch | Claude | Codex |
|---|---|---|
| **Project instructions** | Vela passes `CLAUDE.md` from the working directory, or `AGENTS.md` if there is none. Imports are not expanded. | Codex loads the project's `AGENTS.md` files as usual. |
| **MCP servers** | The servers in the project's `.mcp.json`. Vela asks before every call. | The servers, plugins and apps in the user's Codex configuration. Calls do not ask and run outside the sandbox. |
| **Skills** | Not offered | The user's and the project's skills. |

- **Claude skills are left out.** The option that loads a project skill also turns on 18 skills built into Claude Code, so the switch would enable more than it says.
- **The personal `~/.codex/AGENTS.md` always applies.** Codex 0.179.0 has no setting that turns it off for one thread. Vela does not copy credentials into a second Codex home to get around that. The preview says it.
- **Existing Codex profiles change.** They have the switches off after the upgrade, so a workflow that relied on an MCP server or a skill must turn it on. The changelog says so.

Vela never edits the configuration of either CLI.

Codex starts every thread read-only, and Vela applies the write sandbox to the turn. A thread started with `workspace-write` made Codex record the project as trusted in `~/.codex/config.toml` and then start the project's own MCP servers. v1.3.0 and earlier did that. Projects that they marked stay marked until the user removes the entry. In a project that is not trusted, Codex does not load the servers of the project's `.codex/config.toml`, even with **MCP servers** on.

## Checked at start

A mismatch ends the attempt as a definite failure with a fixed reason, before the agent can use a tool.

- **Codex**, before the turn starts, so nothing was sent to the model. Vela reads the effective configuration, turns off each configured server by name, starts the thread, then checks the loaded instruction files and the servers of that thread. An empty `mcp_servers` table turns nothing off, so naming each one is required. A Codex version that cannot answer these questions is refused, not trusted.
- **Claude**, from its first frame, which lists tools, MCP servers and skills. The prompt has been sent by then. Built-in tools must be the expected set, MCP servers only those of `.mcp.json`, and skills none.

`--restricted` and `--strict-mcp-config` stay on at every level. `--safe-mode` ignores an MCP file, so Vela drops it only when **MCP servers** is on. Without it, `--restricted` still kept out the project's and the user's instructions, skills, plugins and servers.

Those flags do not cover every inherited variable, so Vela starts Claude Code without `CLAUDE_CODE_PLUGIN_DIRS`, `CLAUDE_ENV_FILE`, `CLAUDE_CODE_SHELL_PREFIX`, `CLAUDE_CODE_EXTRA_BODY` and `CLAUDE_CODE_EFFORT_LEVEL`, and passes on the rest, including the login, proxy and API address. Claude Code's own plugins and an organization's managed ones load regardless, so a listed plugin does not end a start.

A denied request fails the attempt also when the model goes on and finishes, and the preview says so.

A message that starts with `/` runs an MCP server's prompt without a question, even with slash commands disabled. With **MCP servers** on, Vela refuses such a prompt before the start. This also refuses a prompt that opens with an absolute path.

Claude Code adds new `system` lines between versions; 2.1.357 prints one before the first frame. Vela reads only the type of a system line it does not need, so a new one does not end a run.

## Model and effort for one run

The run dialog can change the model and effort of each agent step. The profile does not change. A step in a loop uses the same choice in every round. Run again and rerun keep the choices of the earlier run, and the preview shows them. A step without a choice uses the profile as it is now.

## Recorded with the run

The run snapshot stores the level, switches, whether **Edit without asking** applies, model and effort of each agent step. Snapshots and digests of earlier runs do not change.

- **Resume, retry, approve and continue** stay in the same run. They use the recorded model and effort. If the profile's level, a switch or **Edit without asking** differs from the record, Vela refuses and says that the profile changed. Restore it or run again.
- **Run again and rerun** make a new run with the profile as it is now, shown in the preview.
- A run from before v1.4.0 has no record and behaves as today, with the switches of the current profile.

## Confirmation

Starting a run already needs the native confirmation. It lists the level and every switch that is on for each step, so it is the explicit confirmation for anything above read-only. The profile form explains each choice and does not add another dialog.

## Not in v1.4.0

Allow-lists for commands, a sandbox for Claude's commands, Claude skills, editing CLI configuration from Vela, MCP servers defined in Vela, and a level inferred from prompt text.
