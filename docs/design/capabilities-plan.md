# Agent capability profiles delivery plan

[Behavior](capabilities.md) · [Team workflow](../../AGENTS.md) · [Testing](../testing.md)

The code base is v1.3.0 at `1cd5ff3`. veloC0x plans, reviews and integrates. velaC1x (branch `codex-x1`) and velaC2x (branch `codex-x2`) implement. Each row needs explicit dispatch and starts from the latest accepted `main`. An implementer has at most one active row.

## Order

| Step | Owner | After | Result |
|---|---|---|---|
| K1.1 | C1 | Design | The Codex adapter turns instructions, MCP servers and skills off or on for one thread and checks the result. |
| K1.2 | C2 | Design | The Claude adapter supports the four levels, project instructions and MCP servers, and checks its first frame. |
| K1.3 | C1 | K1.1, K1.2 | Profiles store the choices. Preview, confirmation, launch, snapshot and same-run controls use them. |
| K2.1 | C2 | K1.3 | Profile form, preview text, monitor and guide. |
| K1.4 | C1 | K1.3 | Model and effort for one run, in the backend. |
| K2.2 | C2 | K2.1, K1.4 | Model and effort in the run dialog, with a WebView smoke. |
| K3.1 | C1 | K1.4 | Offline acceptance through the app layer, then a capped live run. |

K1.1 runs beside K1.2, K2.1 beside K1.4, and K3.1 beside K2.2, because it needs only the backend.

## Rules for every step

- Offline only, with fake CLIs, a local stand-in server and temporary data. No live provider turns before K3.1. Never write to the real `~/.codex` or `~/.claude`.
- An unchanged profile, YAML file, snapshot or digest from before keeps its bytes. Each step that adds a field proves it.
- Never put prompts, instruction text, command text, tool arguments or server settings into errors, reasons or fixtures. The question and its log line may show the command or call the user is asked about.
- Every refusal fails closed and is a definite failure, so retry works.
- Run the package tests without CGO, a race run on the new tests, vet, gofmt and `git diff --check`. Frontend rows add typecheck, tests with `--maxWorkers=3` and build.
- Commit messages describe the change. They never name a step or an agent.
- Stage only. Report the base, tree hash, files, results and a map from each case below to its test.

## Steps

### K1.1 Codex adapter

Files: `internal/adapters/codex`, its fake CLIs.

1. Three booleans on the adapter: project instructions, MCP servers, skills. The zero value is all off.
2. Off settings go in the `config` of `thread/start`: `project_doc_max_bytes` 0; `skills.include_instructions` and `skills.bundled.enabled` false; `features` plugins, apps, hooks, computer_use and browser_use false, and `enabled` false for every server named by `config/read` for the workspace. Hooks stay off always.
3. After the thread starts and before `turn/start`: no loaded instruction file lies inside the workspace's repository when instructions are off; with MCP off, `mcpServerStatus/list` for that thread names only servers that Vela turned off, none has tools, and none reported that it started. Read every page. Bound the time and the sizes.
4. A missing method, an error or an unexpected shape is a refusal with a fixed reason. No turn is started.

Cases: each switch alone, all off, all on; no servers configured; a server name with a dot, a space or a quote; an extra server from a plugin; a server that starts late; a second page; a project config that adds a server; cancellation and timeout during each new request; old replies without the new fields.

### K1.2 Claude adapter

Files: `internal/adapters/claude`, its fake CLIs.

1. A level on the adapter in place of `NoTools`, with the tool list for each. Callers in `internal/app` get only the change needed to compile and keep today's behavior.
2. Project instructions: choose `CLAUDE.md`, else `AGENTS.md`, at the workspace root. It must be a regular file inside the workspace, valid UTF-8 and at most 64 KiB. Pass it with `--append-system-prompt-file`. A missing file is not an error; the log says which file was used or that there was none.
3. MCP servers: pass the workspace's `.mcp.json` under the same file rules, without `--safe-mode`. A missing file means no servers.
4. Questions for Bash and `mcp__*` go through `Ask` with the complete command, or the tool name and complete arguments, made safe for display so that control characters and direction marks are visible. Deny above 4 KiB. Edit without asking never applies to them. Add a `permissions.ask` rule for Bash through `--settings`, so that Claude does not run commands that it considers safe without asking.
5. Check the first frame as the design says, before any reply to a permission request. A mismatch stops the process and is a definite failure.
6. A `run-commands` attempt that leaves a process behind keeps today's cleanup result.

Cases: tools per level; a read outside the workspace; Bash allowed, denied, too long, with control characters; Bash with Edit without asking on; an MCP call at `read-only`; an unknown tool; both instruction files, one, none, a link, a folder, too large, not UTF-8; first frame with an extra tool, server or skill, without the lists, and no first frame; arguments of today's levels unchanged except where stated.

### K1.3 Profiles, preview and record

Files: `internal/storage` (profile, snapshot, database version), `internal/workflow/frozen.go`, `internal/app` (management, preview, launch, controls), `cmd/desktop` confirmation text, regenerated bindings.

1. Profile fields for the switches, absent when off. Validate the combinations of the design. The database version goes up, so v1.3.0 refuses the file.
2. Structured data in `StepPreview` for the level, the switches and the notes, so the interface need not parse `Policy`. `Policy` and the native confirmation state them in words, with the notes of the design for commands without a sandbox, Codex MCP calls and personal Codex instructions.
3. The snapshot records each agent step by its source ID: agent, level, switches, model and effort.
4. Same-run controls use the record and refuse a changed level or switch with a fixed reason. New runs use the current profile. Runs without a record work as before.
5. The workspace lock treats `run-commands` as writing.

Cases: every allowed and refused combination; old profiles load with all switches off; old snapshots and digests byte for byte; retry, resume, approve, continue and rerun after a widened, narrowed, renamed and removed profile; two steps with one profile; loops; a changed profile between preview and start.

### K2.1 Profile form, preview and guide

Files: `frontend/src/features/Management.tsx`, the run dialog's preview, monitor panels, `docs/workflow.md`, their tests.

1. Levels and switches with one plain sentence each. Show only what the chosen agent supports. Changing the agent or level clears choices that no longer apply.
2. The preview shows the level, switches and notes for each agent step.
3. The question panel shows a command or MCP call in full, monospaced and wrapped, with line breaks kept (`pre-wrap`), long text scrollable and the buttons in reach. Many blank lines must not hide the rest of a command without a sign that there is more.
4. Guide section on levels and switches, replacing the paragraphs that no longer hold.

Cases: each agent and level; keyboard and screen reader names; a 4 KiB command; light and dark; narrow window.

### K1.4 Model and effort for one run, backend

Files: `internal/app` request, preview, launch and controls; `internal/storage` only if the record needs it; regenerated bindings.

1. `RunRequest` takes a model and effort per source step ID. Refuse an unknown step, a command step and values the profile form would refuse.
2. Two steps that share a profile can differ. The preview marks a value that was changed for this run.
3. The record holds the values used. Run again and rerun start from them; same-run controls keep them.

Cases: one of two steps with one profile; a loop step; a disabled or skipped step; a value equal to the profile's; a removed step on rerun; concurrency of two runs with different values.

Run again and rerun keep the choices of the earlier run and show them in the preview. They cannot be edited there. A new choice is made in the run dialog.

### K2.2 Model and effort in the run dialog

Files: run dialog, the shown choices of rerun and run again, `cmd/desktop` smoke, their tests, guide.

1. In the run dialog, for each agent step, a collapsed control with the profile's model and effort as the start value and the same choices as the profile form. Changing one requires a new preview.
2. A WebView smoke with fake CLIs: a profile with a level above read-only and a switch, a changed model, the preview, a question for a command, the result.

### K3.1 Acceptance and live run

1. Offline through the app layer with fake CLIs: each level and switch, the refusals, and the record after reopening.
2. Live, in a disposable repository, at most 10 turns with the models of [Live agent turns](../testing.md#live-agent-turns), counted in a file before each start, failures included: a Claude reviewer at `read-files` that must open a file; a Claude step at `run-commands` that asks for a harmless command that Claude treats as safe, one allowed and one denied; Claude with a test MCP server and project instructions; Codex with everything off and with project instructions on, one of them writing a file, with `~/.codex/config.toml` unchanged afterwards.
3. Write `docs/evidence/v1.4.0-capabilities.md`. A product bug stops the release.

## Release

veloC0x runs the integrated checks, looks at the new screens and prepares the changelog and version.
