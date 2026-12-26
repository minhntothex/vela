# Antigravity adapter: feasibility

[Design](../design/agy-adapter.md) · [Plan](../design/agy-adapter-plan.md) · [Backlog item](../../backlogs/agy-adapter.md)

For v4.0.0. It replaces an earlier study with 1.6.1, which ended in a no-go and is in the history of this file. Checked on 2026-12-25 with `agy` 1.6.4 on macOS 14, against Vela `42f5045`.

**Verdict: go, over ACP only, with a private configuration folder, a neutral working directory and an agent definition that limits the tools.** Print mode is a no-go. Step A1 of [the plan](../design/agy-adapter-plan.md) is done and has closed the open points that matter for safety. Its results are in [A1](#a1-tools-sandbox-and-exit-codes).

Marks: **[tested]** seen in a trial or in an existing run, **[documented]** in the public documentation or `--help`, **[assumed]** neither.

14 of 15 turns were used for the study and 10 of 10 for A1, all with Gemini Hydrogen at low effort, confirmed in the reply before each ACP prompt. In two A1 turns AGY also started a subagent, whose model Vela did not choose and the trial did not record. One of them asked an image model for a picture and got "no capacity". No quota or sign-in error occurred. All prompts were synthetic and ran in new temporary folders.

## Findings that decide the design

1. **A repository can run code through AGY without a question. [tested]** With a private configuration folder and default permissions, the workspace's `.agents/hooks.json` ran two shell hooks and `.agents/mcp_config.json` started a server at the first prompt. Nothing asked for trust. `AGENTS.md` was loaded too.
2. **A neutral working directory prevents that. [tested]** With the session in an empty folder and the project reachable only through permission rules, no hook, server or `AGENTS.md` of the project loaded. Reading, writing and commands in the project still worked.
3. **`agy acp --gemini-dir=DIR` isolates the user's configuration. [tested]** Sign-in still worked and nothing was copied. The user's skills disappeared, and the folder had its own settings, hooks and servers. The flag is in `agy acp --help` but not in the public flag table. Print mode rejects it.
4. **Deny rules are enforced. [tested]** See below.
5. **Commands leave AGY's process group. [tested]** Each command leads its own group. After SIGKILL of AGY the command went on with parent 1. After SIGTERM or `session/cancel` it was gone.
6. **`end_turn` does not prove success. [tested]** It was also returned after SIGTERM during a command, and after a rejected permission request that ended the turn without an answer.

## 1. Success over stdin

**Print mode [tested].** One `init`, then `step_update` records, then one `result`, all on stdout. Stderr was empty in the trial, exit code 0.

- `result` has `conversation_id`, `status`, `response`, `duration_seconds`, `num_turns` and `usage`. The status was `SUCCESS`.
- The conversation ID is the same in `init`, every `step_update` and `result`, in the trial and in nine existing runs.
- Documented statuses: `SUCCESS`, `ERROR`, `CANCELED`, `INTERRUPTED`, `INVALID`, `WAITING`, `RUNNING`. **[documented]**
- `response` contains progress sentences before the answer. In the three existing runs whose start was read, it starts with a sentence such as "Running the tests; waiting". **[tested]**
- A turn whose only tool call was denied still ended with `SUCCESS` and exit 0. **[tested]**

**ACP [tested].** JSON-RPC 2.0, one message per line, on stdout. Stderr was empty.

- The reply to `session/prompt` has `stopReason` (`end_turn` or `cancelled` seen) and `usage`. It correlates by request ID, updates by `sessionId`.
- The answer arrives as `agent_message_chunk` updates with a `messageId` for each step. The text of the last `messageId` is the final answer without the narration before it.
- With a background command, `end_turn` came only after the command had finished and the agent had reported on it.

## 2. Permissions

| Trial | Result |
|---|---|
| ACP, deny rules for writing and commands, with allow rules for the same targets | Both tools were called. Both updates have status `failed` and "Matches user-configured deny rule". No file. **[tested]** |
| Print mode with the same deny rule in `--settings`, over the user's real configuration | `write_file` was called and failed with the same message. No file. **[tested]** |
| ACP, default mode, write | `session/request_permission` with the full path and content, options `allow` and `deny`. Denied: no file. Allowed: file written. **[tested]** |
| ACP, default mode, command | The request holds the complete `CommandLine`. **[tested]** |
| Read outside the allowed folder | A request of kind `read`. Denied: the turn ended. **[tested]** |
| Command that writes in the project | Refused by the sandbox in two sessions whose project was the working directory without a write rule. Worked with `write_file(PROJECT)` allowed. **[tested]** |

What this means for the levels of Vela:

| Level | Enforceable | How |
|---|---|---|
| Read-only, may read files | Yes | Allow `read_file(PROJECT)`, deny writing, commands, MCP and web pages |
| Workspace write | Yes | No allow rule for writing. Vela answers each request, as for Claude |
| Run commands | Yes, with a question for every command | The sandbox applies. A request to leave it carries `BypassSandbox: true`, so Vela can refuse it **[tested]** |

**What loads anyway.** In print mode: the user's hooks, MCP servers, skills and personal instructions, and `--settings` can switch off none of them. Hooks and servers are documented; the personal style was visible in the trial's answer. In ACP with a private folder: only the built-in skills and the built-in `swarm` plugin. **[tested]** `--include-default-customizations=false` alone still listed the user's skills. **[tested]**

### A1: tools, sandbox and exit codes

| Question | Answer |
|---|---|
| Do web search, scheduling and subagents ask? | **No.** With only the deny rules of read-only, `search_web`, `schedule` and `invoke_subagent` ran without a request. **[tested]** |
| Does a subagent follow the deny rules? | **Yes.** Its write and its command were refused by rule. It started another agent for an image, though. **[tested]** |
| Does a schedule outlive the turn? | In the trial `end_turn` came after the timer had fired. **[tested]** |
| Can these tools be turned off? | **Yes, by an agent definition.** With `--agent`, `excludeDefaultComponents: true` and a `tools` list, the agent reported no web search, image, schedule, subagent or command tool, and called only `read_file`. A second definition with commands reported no web search or subagent. **[tested]** The list in `init` of print mode does not change and proves nothing. |
| Is there a second way? | A `PreToolUse` hook in the private folder refused `search_web`, `schedule`, `invoke_subagent` and `run_command` by name. **[tested]** It lets the tool through when the hook itself fails **[documented]**. |
| Does a link inside the project lead a write outside? | No. A write through a link asked for permission, although writing in the project was allowed. The arguments and the difference in the request name the path with the link; the title and the locations name the target. **[tested]** |
| What can a command in the sandbox reach? | It wrote in the project and in the system's temporary folders. It could not write or read in the home folder and had no network. **[tested]** |
| Can a command outside the sandbox be recognized? | Yes, by `BypassSandbox: true` in the request. **[tested]** |
| Exit code of ACP | 0 after a cancelled turn and a closed stdin, and also 0 after SIGTERM during a command. It proves nothing. **[tested]** |
| Expired sign-in | ACP requests fail with code `-32000`, "Authentication required". **[documented]** Not tested, because that would need a sign-out. |

**Open:**
- A restricted agent gets no tool to list or search files. `list_dir`, `grep_search` and `find_by_name` are known names, but the model does not receive them. See [the adapter trial](#adapter-trial).
- A wrong name in the `tools` list fails every prompt, see below.
- `ask_question` was listed for a restricted agent but not tried.
- The restricted agent was not tried with a question or a fork.
- All trial projects were in temporary folders. Whether builds of a real project work inside the sandbox is not known.

### Adapter trial

The adapter ran on 2026-12-26 with AGY 1.6.4 and Gemini Hydrogen at low effort: five turns with a model, so 15 of the 24 agreed ones are used. Three more prompts ended before a model was asked. All results are **[tested]**.

- **AGY allows its temporary folder by itself.** With the project in the system's temporary folder it wrote and edited files and read a neighbouring folder without a request, against the rules in the private settings. With `TMPDIR` set to an empty private folder the same project asked for the write, and the neighbouring folder was refused. The A1 trials, which used temporary folders too, are read with this in mind.
- `read_file(PROJECT)` does not match a folder beside it whose name starts the same.
- **An unknown tool name makes every prompt fail, and the reply still says `end_turn`.** The error is the text of the answer, and the reply has no `usage`. So an answer without usage is a failure.
- Known names: `read_file`, `view_file` (the same tool), `list_dir`, `grep_search`, `find_by_name`, `write_file`, `write_to_file`, `edit_file`, `replace_file_content`, `multi_replace_file_content`, `run_command`, `manage_task`, `ask_question`. The model received `read_file` and `manage_task`, which AGY adds by itself, but no tool that lists or searches.
- `write_file` sends `Path`, `Content` and `Overwrite`. `edit_file` sends `Path`, `Target` and `Replacement`.
- A planted hook, server and `AGENTS.md` in the project had no effect. The hook had the documented form.
- `agy usage --json` took between 5 and 37 seconds.

## 3. Cancel and timeout

| Action during a running command | Last reply | Command afterwards |
|---|---|---|
| `session/cancel` | `stopReason: cancelled`, about one second later | Gone **[tested]** |
| SIGTERM to AGY | `stopReason: end_turn` | Gone within two seconds **[tested]** |
| SIGKILL to AGY | None | **Still running, parent 1, own group [tested]** |
| Normal close of stdin, with a daemon left from the turn | n/a | Gone. AGY needed up to ten seconds to exit **[tested]** |

- The signals went to the AGY process, not to its group. Commands are in other groups, so a group signal would not reach them either.
- `internal/process/run_darwin.go` waits 250 ms between SIGTERM and SIGKILL and then checks only the group of the leader. With AGY it could leave a command running and report a clean end.
- Claude Code and Codex behave the same way. On 2026-12-26 each was killed with SIGKILL while its command ran, through the real adapters (Claude `claude-haiku-5-5`, Codex `gpt-6-luna`, both medium, one turn each). Both commands led their own group and went on with parent 1. The adapters failed the attempts with "transport failed" and "disconnected before terminal result", without saying that something was left. `TestLiveKillClaudeLogsCommand` and `TestLiveKillCodexLogsCommand` repeat this.
- The runner can now track descendants, but only AGY steps will ask for it. For the other two it would also report build daemons that a finished step left on purpose, and so lock workspaces that are usable today.
- The signals, last event and exit code of print mode were not tested, because it is not the chosen base.
- A turn deadline was not tested separately. Vela would cancel in the same way.

## 4. Print mode or ACP

**ACP.** Print mode has no way to ask, rejects the private folder, narrates in its answer and reports success after a denial. ACP has permission requests, cancel, questions, fork and a separate final message. Its costs:

- Model and effort must be set after every `session/new` and `session/fork`. Both start with another model at high effort, and a `model` key in the private settings did not change that. The reply confirms the values. **[tested]**
- `--gemini-dir` may change without notice, so the adapter needs a list of tested versions and a check at start.


## Trial of the adapter: questions, commands and sessions

Checked on 2026-12-26 with the adapter itself, AGY 1.6.4 and Gemini Hydrogen at low effort: turns 5 to 9 of `TestLiveAGY`. The private folder had the long path with a space that the app uses.

- **Commands. [tested]** In a small Go module without dependencies the agent ran `pwd`, `go test ./...` and a command that wrote a file. Vela was asked for each of the three. The build worked in the sandbox and the file was in the project. The agent did not set another build cache, and where Go kept its cache was not recorded. The agent wrote `cd PROJECT &&` before each command, as the prompt says. No request had a field for a folder.
- **Questions. [tested]** A question with two options reached Vela, and the second option came back in the answer. The agent also named a file that only the list in the prompt could tell it.
- **A command that goes on. [tested]** The agent started `sleep` for 300 seconds with `WaitMsBeforeAsync` 500 and was told not to wait. AGY kept the prompt open as long as the command ran. The step therefore goes on until such a command ends, the time limit of the step passes or the user stops it. After the stop no process was left.
- **Slow start. [tested]** Opening a session once took 33 seconds, and the first limit of 15 seconds stopped an attempt before its prompt. The limit is now 90 seconds for each start request, and for `agy usage`.
- **A continued session. [tested]** Turns 8 and 9: a step at `workspace-write` got a code word and its folder was kept. A read-only step then forked the session from a copy of that folder and answered with the code word. The forked session sent no older messages after its prompt. The kept folder held 1.4 MB: AGY's own built-in files, the conversation, and a log. It had no sign-in data.
- **A workflow with three agents. [tested]** `TestLiveMixedWorkflow` in `internal/app` starts a run as the app does: review, preview, start, and answers to requests. A read-only AGY step read a code word, Claude Code changed it, Codex wrote it to a file, a command showed the file, and a second AGY step at `workspace-write` continued the first session. It asked before it wrote and wrote both words correctly. The run took 28 seconds. One session folder was kept, 1.6 MB. The windows of the app were not part of this test.

## 5. Features of v3

| Feature | Answer | Evidence |
|---|---|---|
| Usage limit | **Unknown** on ACP | No limit was hit. The error of ACP is not known. |
| Reset time | **Yes** | `agy usage --json` gives `remaining_fraction` and `reset_time` for each model group and window, without a turn **[tested]**. One group was at 0 with its reset time. |
| Model and effort | **Yes** | Session options, confirmed in the reply **[tested]**. The effort levels depend on the model. |
| Fork | **Yes** | `session/fork` from a new process with the same private folder. New ID, and the agent knew the earlier answers **[tested]**. |
| Questions | **Yes** | `elicitation/create` with a form, if the client declares it. The turn waits, and the chosen option reached the agent **[tested]**. Without the declaration a question is ordinary text **[documented]**. |
| Log activity | **Yes** | `tool_call` and `tool_call_update` with name, arguments, status and output **[tested]** |
| Token usage | **Yes** | In the reply to each prompt **[tested]** |

## 6. Places in Vela that name Claude and Codex

Production code at `42f5045`. No SQL constraint names an agent.

| Place | What it decides |
|---|---|
| `internal/workflow/validate.go:155` | Agents allowed in a workflow |
| `internal/adapters/options.go:27-32` | Effort levels by agent |
| `internal/app/management_darwin.go:219` | Agents allowed in a profile |
| `internal/app/local_darwin.go:157-262` | Server names and detection |
| `internal/app/preview_darwin.go:87-214, 368-533` | Building the adapter, the preview |
| `internal/app/capabilities_darwin.go:22-181, 276-302` | Levels, switches, notes, review text |
| `internal/app/controls_darwin.go:1455` | `askClaude`, which passes the provider as fixed text |
| `internal/app/workflows_darwin.go:81` | Error text |
| `internal/desktop/notifications.go:261-264` | Agent name |
| `cmd/desktop/main.go:72-77` | Native question for reading server names |
| `internal/storage/catalog_darwin.go:35` | Comment only |
| `frontend/src/features/Agents.tsx:24-49, 81-126, 151, 186-225, 338` | Profile form |
| `frontend/src/features/ModelFields.tsx:6-39` | Models and efforts |
| `frontend/src/features/capabilities.ts:2` | Agent names |
| `frontend/src/features/Editor.tsx:20` | Everything that is not Codex reads "Claude" |
| `frontend/src/features/workflows/Fields.tsx:155`, `definition.ts:15`, `RunDialog.tsx:90` | Agent choice, default, tools line |
| `frontend/src/features/workflows/safeBackendReason.ts:55-61, 87, 140` | Allowed error texts |
| `frontend/src/features/monitor/DecisionPanel.tsx:187-228` | Looks for new requests only while a Claude step runs |
| `testdata/agentcli/main.go` | Offline fixture |

`Editor.tsx:20` and `DecisionPanel.tsx:187` would fail without an error: the first shows the wrong name, the second would show AGY requests late.

## Sources

`agy --help`, `agy acp --help`, `agy changelog`, and these pages of antigravity.google/docs: `cli/headless`, `cli/reference`, `cli/modes`, `permissions`, `sandbox`, `ide/extensions/acp`, `customization-discovery`, `subagents`, `hooks`.
