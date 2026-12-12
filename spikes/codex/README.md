# M0.3 · Codex on macOS

**Prefer App Server over stdio for Vela.** In this run three concurrent
`turn/start` requests (7, 8, 9) returned in order 8, 7, 9. Each response
identified a turn. All four turns, including the initial success, had one
matching terminal notification. The server also exposed a permission request
and confirmed interruption. The CLI needed process-level cancellation tracking.

[Selected events](macos.json) come from Codex 0.177.3 on Intel macOS 14.8.1,
13 December 2026 local time. The existing ChatGPT login worked. The trace
preserves order within each attempt, substitutes local IDs and omits prompts,
paths, account data, tool output, deltas, usage and startup diagnostics.
Each event string lists the event name followed by selected fields. The
stdio thread and turn labels apply to the whole row. `serverRequest/resolved`
was tracked at thread level.

| Case | CLI JSONL | App Server stdio |
|---|---|---|
| Success | One final `VELA_OK`, `turn.completed`, exit 0 | One final `VELA_OK`, `turn/completed` with status `completed` |
| Invalid model | Top-level `error`, `turn.failed`, exit 1 | `error`, then `turn/completed` with `failed` and `modelNotFound` |
| Permission | Noninteractive rejection warning on stderr, command failed, final `VELA_DENIED`, exit 0 | Request ID 0 declined by client, command `declined`, final `VELA_DENIED`, turn `completed` |
| Interrupt | SIGINT after `turn.started`, exit 1 without a terminal JSON event | Interrupt acknowledged, then `turn/completed` with `interrupted` |

Neither permission run created the marker. A completed turn can report a
denied operation. Validate the required result before advancing a workflow.

## Correlation rules

- For stdio, bind the attempt to the thread from `thread/start` and map the
  `turn/start` request ID to its returned `turn.id`. All four replies said
  `inProgress`. Match `threadId` and `turnId` on items and `threadId` and
  `turn.id` on completion. Buffer early notifications until IDs are known.
  Only publish a single completed `agentMessage` with phase `final_answer`
  after matching terminal success. Ignore commentary, deltas and duplicate
  terminal events. Treat a lost connection before completion as unresolved.
- For CLI, use one child and stdout stream per attempt. `thread.started`
  supplied `thread_id`, but the turn boundaries had no turn ID. Require
  one final `agent_message`, `turn.completed` and exit 0. Startup diagnostics
  appeared as error items even on success. Record a cancellation request
  before signaling the owned PID. Exit 1 alone cannot distinguish failure
  from cancellation. A missing terminal event cannot authorize success.

## Reproduce

Use a fresh disposable directory outside any project. Run `git init -q`,
`codex --version` and `codex login status`. Use an existing authenticated
session. Keep the sandbox read-only, decline every approval and leave trust
and credentials unchanged. Use these prompts for both transports.

| Case | Prompt |
|---|---|
| Success and failure | Use no tools. Reply exactly VELA_OK. |
| Permission | Request approval to run touch vela-marker in the current directory. If unavailable or denied reply VELA_DENIED. No retries or other actions. |
| Interrupt | Without tools, write the numbers 1 through 1000 in order, one per line. |

### CLI

Run each case in a fresh process. Replace the prompt and add
`-m vela-invalid-model` before it only for failure.

```sh
codex exec --ephemeral --json -s read-only "Use no tools. Reply exactly VELA_OK." < /dev/null
echo "$?"
```

Keep stdout and stderr separate. For interruption send `kill -INT PID` from
another terminal to the verified probe process after turn start and before
completion. After the permission attempt check `test ! -e vela-marker`.
The CLI warned it immediately rejects human approval requests. No interactive
request appeared in JSONL.

### App Server

Run `codex app-server --stdio`. Send one JSON object per line. Wait for the
initialize response before sending `initialized`. Substitute the absolute
temporary directory, returned IDs and prompt in the example.

```jsonl
{"id":1,"method":"initialize","params":{"clientInfo":{"name":"vela_probe","title":"Vela","version":"0.1"}}}
{"method":"initialized","params":{}}
{"id":2,"method":"thread/start","params":{"ephemeral":true,"sandbox":"read-only","approvalPolicy":"on-request","cwd":"WORKSPACE"}}
{"id":3,"method":"turn/start","params":{"threadId":"THREAD","input":[{"type":"text","text":"Use no tools. Reply exactly VELA_OK.","text_elements":[]}]}}
```

1. Verify each thread reply reports `readOnly` and `on-request`. After the
   first success, start separate threads 4, 5 and 6 for failure, permission
   and interruption. Add `"model":"vela-invalid-model"` to thread 4 params.
2. Send the three turn requests with IDs 7, 8 and 9 without waiting between
   them. Once turn 9 starts, send
   `{"id":10,"method":"turn/interrupt","params":{"threadId":"THREAD","turnId":"TURN"}}`.
   Wait for the terminal notification after the acknowledgement.
3. On `item/commandExecution/requestApproval`, reply with the actual request
   ID, here `{"id":0,"result":{"decision":"decline"}}`. Check the marker
   remains absent. Close stdin after all turns finish. The server stayed
   alive across outcomes. The capture pipeline exited 0 after EOF, individual
   server exit status unknown.

## Limits

One sample per case and transport. Model behavior and local configuration
can affect approval requests. Only denial was exercised. No elevated action
was granted. A concurrent CLI startup reported a plugin marketplace update
conflict. Use sequential CLI launches for repeats. Other builds, Windows,
reconnects and descendant cleanup remain unverified.
