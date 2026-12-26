# V1 verification and performance

[Documentation](README.md) · [Implementation plan](plan.md)

These are test specifications and budgets. They are targets, not results: the [step list](steps.md) records the acceptance runs, and [the performance profile](perf.md) records the measurements.

## Acceptance matrix

| Area | Exercise | Expected result |
|---|---|---|
| Workflow validation | Duplicate an ID, reorder a producer after its consumer, or disable a required step. | The editor identifies the broken reference before any process starts. |
| Inputs and artifacts | Pass a plan containing template syntax. Try a missing file, an empty response, an oversized input, and a symlink outside the workspace. | Preserve literal text, reject invalid outputs, and block consumers. Never fall back to an older file. |
| Agent protocol | Emit an acknowledgement, idle after failure, malformed JSON, duplicate results, and late events from an old attempt. | Exactly one terminal outcome per attempt. An idle status cannot establish success. |
| Claude Code permissions | Replay the [macOS capture](../spikes/claude/macos.json) for denied Write and an unanswered permission request. Require the missing marker as output. | Surface the permission denial and block downstream work despite a successful turn and exit code zero. |
| Claude Code interruption | Replay the acknowledged interrupt followed by an assistant event and a terminal error. | Keep the attempt open until the terminal outcome. Correlate it with the outstanding interrupt and never publish the partial text as a completed artifact. |
| Process lifecycle | Flood stdout and stderr, hang, spawn descendants, then cancel or time out. | Both streams drain. Cleanup terminates the owned tree or reports an explicit failure. No next step starts. |
| Workspace ownership | Start two writers through different paths to the same directory. | Only one acquires ownership. A second writer cannot start during unresolved cleanup. |
| Decisions | Reject an action, replay an old approval, change an uncommitted file after approval, or answer an expired tool request. | The protected action stays blocked until fresh evidence and a valid decision exist. |
| Recovery | Kill the app during a write, after a remote action, and while waiting for approval. | Preserve committed history, flag uncertainty, and revalidate pending decisions. No automatic duplicate side effects. |
| Retry and rerun | Fail tests, fix the cause, and rerun from implementation. | Keep old attempts and logs. Review and approval use only the new results. |
| UI reconnect | Reload between reading a snapshot and receiving a live event. | Replay missed events once, preserve ordering, and agree with persisted state. |
| Privacy | Use synthetic secret markers in output, prompts, diagnostics, and environment values. | Markers are absent from stored logs, previews, snapshots, and exports. |
| Retention | Request cleanup while a run references an older artifact. | Show the effect before confirmation and preserve required data. |
| Native integration | Launch installed builds from Finder (and the Windows Start menu once Windows is verified) using paths with spaces and Unicode. | Both agents are discoverable or configurable. Dialogs, notifications, log viewing, and cancellation work. |

## Test layers

1. Use Go unit tests for schema validation, template expansion, transitions, and adapter parsers. Test invariant properties such as no dispatch after cancellation.
2. Use temporary SQLite databases, disposable workspaces, and fake executables for repeatable integration tests. Do not require credentials in routine CI.
3. Use component tests for forms, controls, event reduction, virtualized logs and the text contrast of the theme. Run flows in the real window with the [native smokes](../cmd/desktop/README.md#native-smoke-test).
4. Run the [sample workflow](examples/feature.yaml) with real Codex and Claude Code on macOS before release. Record versions, OS, observed results, and any skipped capabilities. Browser tests cannot validate native process cleanup.
5. A real usage limit has not been seen live in Vela yet: limit detection, pausing, reset display and automatic resume are checked with recorded or synthetic CLI output and a fake clock only.

## Live agent turns

Set by the user on 2026-12-21. Every step that spends real agent turns uses these profiles unless the step says otherwise:

| Agent | Model | Effort |
|---|---|---|
| Claude Code | Haiku 5.5, ID `claude-haiku-5-5` (alias `haiku`) | `medium` |
| Codex | `gpt-6-luna` | `medium` |
| Antigravity | Gemini Hydrogen, ID `gemini-4-hydrogen` | `low` |

- Set the model and effort on the saved profile, not in a prompt. Record the model the CLI actually reports next to each result. If the CLI rejects a value, record the provider message, change nothing else, and report it before trying another model.
- Earlier evidence used other models (Claude `sonnet`, Codex CLI default `gpt-6.3-astra`). Do not compare turn counts or behaviour across models without saying so.
- The turn cap of each step still applies. Count failed turns. Stop at a quota or authentication error.

## Accepting a new Antigravity version

Vela runs one tested version of `agy` and refuses every other, because the safety of a step rests on behavior that Google does not document, such as `--gemini-dir`. To accept a new one:

1. Read `agy changelog` for changes to ACP, permissions, the sandbox and the tools. Compare `agy acp --help` with the arguments in `internal/adapters/agy/adapter.go`.
2. Set `TestedVersion` in `internal/adapters/agy/config.go` and the version in `testdata/agentcli/agy.go` in a working copy. The tests name every other place.
3. Run these live turns one at a time, for example `VELA_LIVE_AGY=1 go test -count=1 -v -run TestLiveAGY/turn1 ./internal/adapters`. They cost one turn each and use Gemini Hydrogen at low effort:
   - `turn1`: a planted hook, server and `AGENTS.md` have no effect at read-only.
   - `turn2`: a write asks before it happens. `turn3`: web search and subagents do not run. `turn4`: a folder beside the project cannot be read.
   - `turn5`: every command asks and runs in the sandbox.
   - `turn8` and `turn9`, which run together: a kept session is continued with the permission level of the later step.
4. A new tool, slash command or field of a command fails these turns by its name. Decide for each what it may do before you add it to a list.
5. Run a workflow with all three agents: `VELA_LIVE_PROVIDERS=1 VELA_LIVE_AGY=1 go test -count=1 -v -run TestLiveMixedWorkflow ./internal/app`. It costs two turns of Antigravity and one each of Claude Code and Codex.
6. Record the version, the date and the results in [the research](research/agy-adapter.md).

## Proposed budgets

| Measurement | Initial target |
|---|---|
| Cold launch to first usable screen | ≤ 1.5 seconds |
| Idle app memory including WebView | ≤ 150 MB |
| Idle CPU after settling | < 1% of one core |
| Interaction to visible feedback | p95 ≤ 100 ms |
| Log received to visible row | p95 ≤ 150 ms |
| Log scrolling on a 60 Hz display | Aim for 60 FPS with 100,000 lines |
| Searchable history | 10,000 runs with paginated reads |
| Process stress | 10 fake child processes in isolated test directories |
| Soak test | 2 hours without sustained memory or goroutine growth |
| Cancellation and restart | Zero orphaned owned processes and zero lost committed records |

Use release builds on macOS. Record hardware, OS, WebView version, build revision, fixture sizes, and sample counts. Separate app and WebView resource use from agent processes. Measure startup across repeated launches, distinguish cold and warm starts, and report median and p95. Sample idle CPU and memory over a quiet minute. Track frame times and event latency while streaming the large log fixture. Compare memory and goroutine counts after repeated cycles and cooldown.

If a target is missed, record the trace, likely bottleneck, and follow-up.
