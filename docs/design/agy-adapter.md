# Antigravity adapter

[Research](../research/agy-adapter.md) · [Plan](agy-adapter-plan.md) · [Backlog item](../../backlogs/agy-adapter.md)

For v4.0.0. An agent step can use Antigravity (`agy`) next to Claude Code and Codex.

## Decisions

1. **ACP, not print mode.** Vela starts `agy acp --stdio` for each attempt and speaks JSON-RPC with it.
2. **A private configuration folder** for each attempt, given with `--gemini-dir`. The user's rules, hooks, servers, skills and instructions do not load, and Vela never edits them. No credentials are copied: AGY finds its own sign-in.
3. **A neutral working directory.** The session runs in an empty folder that Vela made. The project is reachable only through permission rules. Otherwise a repository could run hooks and servers without a question.
4. **An agent definition limits the tools.** Vela writes it into the private folder and selects it with `--agent`. Web search, image generation, scheduling and subagents have no permission rule and run without a request, so leaving them out is the only safe way.
5. **Only tested versions run.** The first is 1.6.4. Another version is refused, with a sentence that says so, because the isolation rests on a flag that the public documentation does not list. If the flag disappears, AGY steps stop working. They never fall back to the user's own configuration.

The user confirmed on 2026-12-26: relying on the unlisted flag, `run-commands` as the last level, kept transcripts, and at most 24 live turns, of which A1 used 10.

## Starting

`agy acp --stdio --sandbox --disable-telemetry --gemini-dir=DIR --agent vela`, with `AGY_CLI_DISABLE_AUTO_UPDATE=1`, because Vela confirms executables.

1. Vela writes `DIR/antigravity-cli/settings.json`, readable only by the user: default mode, no access outside the workspace, no AI credits (`useG1Credits: false`), and the rules of the level. It also writes `DIR/config/agents/vela.md` with `excludeDefaultComponents: true` and the tools of the level.
2. `initialize` declares form questions, also when questions are off for the step. The version in its reply must be the tested one too, because the executable may have changed since the check.
3. `session/new` in the neutral folder, or `session/fork`.
4. Model, then effort. The reply must show exactly the chosen values. Both are required for an AGY profile, because an empty choice would mean AGY's own default at high effort.
5. The advertised commands must not contain anything beyond the known built-in ones. An unknown one ends the attempt before the prompt.
6. `session/prompt`. The prompt names the project folder, since the session does not run in it. The preview shows that sentence.

A prompt that starts with `/` is refused, because ACP would run it as a command.

## Levels

| Level | Tools | Rules | Requests |
|---|---|---|---|
| `read-only` | `read_file` | Allow reading the project. Deny writing, commands, MCP and web pages | Refused, for example reading outside the project |
| `workspace-write` | Also `write_file`, `edit_file` | Allow reading the project. Deny commands, MCP and web pages | Vela asks for each write, with the checks it has for Claude: inside the project, no `.git`, no links that lead out. It resolves links itself: the arguments and the difference in the request name the path with the link, and only the title and the locations name the target |
| `run-commands` | Also `run_command` | As above without the rule against commands, and allow writing in the project, because the sandbox refuses it to commands otherwise | Vela asks before every command and shows it completely |

`ask_question` is in the list only when questions are on for the step.

- **AGY gives a restricted agent no tool to list or search files.** At `read-only` and `workspace-write` Vela therefore adds a list of the project files to the prompt: the tracked and the new files that Git does not ignore, or without Git all files outside `.git`, in order and up to 2,000 names or 64 KiB, with a sentence that says so if it is cut. The preview says that the names are sent. At `run-commands` the agent can use commands.
- **AGY allows its temporary folder without a request.** Vela sets `TMPDIR` to an empty folder in the private folder. It also checks what AGY did: a write that Vela did not allow, or a read outside the project and the private folder, fails the attempt.

- At `run-commands`, AGY's own file tool then also writes in the project without a question. The review says so.
- A request with `BypassSandbox` is refused and fails the attempt. An allowed command can write in the project and in temporary folders. It cannot read the home folder and has no network. The review says this, and names it as a protection by AGY, not by Vela.
- `run-commands` is built last. If A2 cannot find leftover commands reliably, v4.0.0 ships without it.
- Opening web pages stays denied by rule at every level.
- **Edit without asking** is not offered at first.
- **Project instructions**: Vela adds the text of `AGENTS.md` to the prompt, as it does for Claude. **MCP servers** and **Skills** are not offered.
- A denied request or a failed tool call with a permission error fails the attempt, also when the agent goes on.
- A tool that Vela does not know fails the attempt. This is noticed when the tool is called, not before.

## End of an attempt

The attempt is completed only if all of this holds:

- the reply to this prompt says `end_turn` and has a usage, and Vela did not cancel. Without a usage no model was asked;
- no tool call is still running, and nothing was denied;
- there is text after the last tool call. The text of the last `messageId` is the response;
- AGY exits by itself after Vela closes stdin, before Vela has to signal it. Its exit code is 0 even after SIGTERM, so 0 proves nothing, and any other code fails.

`cancelled` is a cancelled attempt. Everything else fails.

**Stopping.** `session/cancel`, wait up to 5 seconds for the reply, close stdin, wait up to 15 seconds for the exit, then SIGTERM, wait 5 seconds, then SIGKILL. The process runner needs these times as options. Its present 250 ms stay the default for all others.

**Leftover commands.** AGY keeps a prompt open while a command that it started still runs, so such a step goes on until the command ends, its time limit passes or the user stops it. Commands lead their own process groups, so the check of the runner does not see them. While the attempt runs, Vela records the descendants of AGY with their start times. After the end none of them may be alive. If one is, or if AGY was killed or crashed while a command ran, the attempt is uncertain and the workspace stays locked, as after any failed cleanup. Vela does not signal a recorded process, because its ID may have been reused.

## Features

- **Questions.** `elicitation/create` maps to an inquiry. A form that Vela cannot show fails the attempt. With `questions` off, Vela declines and fails the attempt with the existing sentence.
- **Session continuity.** `session/fork` in a new process with the folder of the earlier attempt. That folder is kept only if a later step continues the session. The level is a file in the folder, so Vela copies the folder for the continuing attempt and writes its own rules into the copy. The session ID that Vela stores is the ID of the earlier attempt, which names its folder. AGY's own session ID stays in that folder.
- **Usage limits.** When a prompt fails, Vela runs `agy usage --json` once, limited to 90 seconds, because it took up to 37 in trials. If a window of the model's group has nothing left, the failure is a usage limit with the latest `reset_time` of the empty windows. The text of the error is shown and never parsed. Automatic resume follows the existing rules.
- **Log and tokens.** Tool calls become activity. The usage in the reply is logged like that of the other agents.

## Storage

- The private folder is in Vela's data folder, `agy/<attempt id>`, readable only by the user, and is deleted after the attempt. After an uncertain attempt it stays until the user has resolved that.
- At start Vela removes folders that a crash left behind, except those of uncertain attempts and of steps that can still be continued.
- A kept folder holds the transcript. For Claude and Codex the CLI keeps it, so this is new: Vela must delete it with the run, and Settings counts it.
- No migration is needed for the agent name. No constraint names one.

## Risks

- `--gemini-dir` or ACP can change with any release. The version list turns that into a clear refusal, but each new version needs the check in A7 before users can update.
- The limit on tools rests on the agent definition. If a new version ignored it, web search and subagents would run without a request. So the check of a new version tries them, and a call to an unlisted tool fails the attempt.
- Builds that need the network or files in the home folder may fail in the sandbox.
- A repository that asks the agent to open its own hook files can still influence the agent through text, as with every agent.

## Not included

Print mode, MCP servers, AGY skills, edit without asking, the shared AGY server, remote agents, Windows, and models of other providers offered by AGY.
