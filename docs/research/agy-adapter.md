# Antigravity CLI adapter feasibility

[v1.1.0 backlog](../../backlogs/agy-adapter.md) · [Product contract](../product.md)

**No-go for enabling AGY runs yet. Go for a bounded protocol trial.** The installed CLI offers two plausible transports. Neither has demonstrated a trustworthy end-of-turn result, enforced tool restrictions or cancellation in this spike. Getting any of those wrong could pass partial text to the next step or release a workspace while an agent still writes to it.

## Evidence and scope

On macOS at Vela `715c411`, `agy --version` returned `1.6.1` (Mach-O x86_64). Reproduce the interface inventory with `agy --help` (capture stderr), `agy help acp`, `agy help models` and `agy conversations list --help`. Only version and help invocations were run. No model request, login, settings write, server start, conversation listing or process signal was needed. The following flags are verified **as advertised**, not exercised in a session.

| Question | Installed 1.6.1 help | Consequence for Vela |
| --- | --- | --- |
| Headless launch | `-p`, `--print` and `--prompt` select noninteractive print mode. `--no-server` embeds the language server. `--add-dir` adds roots. `--project` selects a project by name or ID. | Start a fresh child in the reviewed workspace using the OS working directory. There is no advertised primary path flag. Verify actual root selection before trusting cwd. Omit extra roots, project selection, resume, remote and shared-server flags. |
| Turn input | Default input is text. `--input-format stream-json` reads one NDJSON message per line from stdin, one turn per message, and requires stream-json output. | Prefer this over a prompt in process arguments. Send exactly one encoded message, including any embedded newlines as JSON escapes. The input object shape, print flag argument rules and EOF behavior are unverified. |
| Output | `--output-format` accepts `text`, `json` or `stream-json`. With streaming, `--json-schema` constrains only the final result. | Request stream-json. Verify stdout framing, diagnostics, identifiers, denial and terminal fields. A schema for the answer does not define the event protocol. |
| Time limit | `--print-timeout` defaults to zero, which waits until the turn completes. | Set a finite provider timeout and an independent Vela deadline. Verify timeout status, exit code and cleanup. |
| Tools | `--mode` accepts `plan`, `auto`, `accept-edits`. `--sandbox` restricts the terminal. `--disable-slash-commands` disables slash and skill expansion in print mode. `--dangerously-skip-permissions` auto-approves tools. | Never pass the bypass. No explicit global read-only, no-tools, no-MCP or ephemeral switch was advertised. Planning and terminal restrictions alone do not establish a write boundary. |
| Configuration | `--settings` accepts a session-only JSON object or file using settings keys. `--agent` selects a session agent. | Verify precedence over user and project grants, hooks, plugins and MCP. Do not edit user settings or assume an empty allow list denies everything. |
| Model and effort | `--model` selects a model. `--effort` accepts `none`, `low`, `medium`, `high`, `xhigh`, `max`. | Omit unset values. Model IDs, access and valid effort combinations remain unknown. Only help for `models` was queried. Do not infer authentication from version detection. |

### Local files and schema

The bundled `antigravity_guide/references/cli.md` identifies `settings.json` and refers elsewhere for the complete schema. No complete local CLI schema was found in the inspected installation and built-in guides. Key and type inspection confirmed a `model` key and a `permissions` object with `allow` as an array of strings. No rule values were collected. The bundled migration guide describes a small read-only default tool set for **subagents** with omitted tools. The customization hook guide describes explicit allow, deny, ask and force-ask decisions. Neither establishes a main-agent print-mode restriction or a Vela permission channel.

One existing conversation file was identified as SQLite (user version 1). A read-only immutable schema query showed `trajectory_meta` with trajectory and cascade IDs, and `steps` with integer `idx`, `step_type`, `status` and binary `step_payload`, `metadata`, `permissions` and `error_details`. No rows or blobs were decoded. The local history JSONL has display, timestamp and type keys. CLI diagnostics include severity prefixes and Go source locations. None supplies a documented per-attempt terminal contract. Do not tail shared logs, inspect history for the latest answer or assume print mode leaves no persistent data.

**Static leads only.** A filtered scan of executable symbols found `printmode.DecodeStreamInput`, `StreamInputUserMessage`, `buildResultOutput`, `postResponseFailure` and `ExitCode`. Strings include `session_id`, `result`, `is_error` and `stop_reason`. These could belong to other components. They do not establish frame types, nesting, ordering or exit semantics. No transcript, settings values, identifiers or machine paths are needed in a fixture.

## Proposed transport and outcome rules

Try print mode first for one isolated turn. The following is a **candidate argument vector**, not a tested command. Set the child working directory to the canonical leased workspace, use the resolved executable directly, pipe stdin and drain stdout and stderr separately. Do not run this against an ordinary workspace.

```text
agy --no-server --sandbox --mode plan --disable-slash-commands
    --print-timeout 30s --input-format stream-json --output-format stream-json --print
```

Confirm how to select print mode without an argv prompt before building a launcher. Use one process and one private stream per attempt. Bound frame sizes and log only safe diagnostics. Map partial messages to activity or partial text. Bind provider session and turn IDs when supplied. Reject foreign or conflicting terminal frames. Acknowledgement, idle, EOF, the last assistant chunk and exit zero alone are insufficient.

Require one unambiguous correlated success, a nonblank final answer, no pending or denied tool request, a complete drain and clean exit before emitting `Completed`. Preserve the decoded answer exactly for `FinalResponse`. Fail closed on malformed or truncated output, late errors, nonzero exit or ambiguous completion. Return an error if no terminal outcome can be established. Never advance a cancelled attempt on late success. Keep authentication, interrupt, permissions and questions `Unknown` until independently verified. Hide unsupported controls and refuse steps requiring unavailable guarantees.

**Alternative for interactive control.** `agy acp --stdio` advertises JSON-RPC over stdio, `--process-per-session`, `--sandbox`, `--disable-telemetry` and `--include-default-customizations` (default true). Print flags are not automatically ACP flags. Static strings include `session/prompt`, `session/update`, `session/request_permission`, `session/cancel`, `agent_message_chunk` and `end_turn`. Test initialization and capability negotiation first. Then verify session cwd, prompt response, final text boundaries, permission IDs, denial and cancellation. An apparent stop reason without an attributable answer is insufficient. Prefer ACP if print lacks enforceable denial or cooperative cancellation and ACP proves both.

### Interrupt and process ownership

No print-mode interrupt message or signal semantics were documented. Do not copy Claude’s interrupt frame. For ACP, test a session-scoped cancel and wait briefly for a correlated terminal response. An acknowledgement is not proof of interruption. Record provider interruption only with evidence. Distinguish local cancellation, deadline failure and uncertain effects.

Use Vela’s [Darwin process supervision](../../internal/process/run_darwin.go). Launch in a new process group, request protocol cancellation when supported, then cancel the supervised child on expiry. The runner sends SIGTERM to the owned group, waits up to 250 ms, escalates to SIGKILL if needed, reaps the leader and checks group disappearance with a 2 s settle budget. Drain both pipes independently. Never target an existing AGY service or kill by name. An embedded server reduces sharing but cannot prove descendants stay in the group. Check for escaped workers in a disposable trial. Propagate `ErrCleanup` and retain workspace ownership when cleanup cannot be verified. Windows tree containment needs its own native evidence.

Inspect the reaped child's exit code separately and emit `ProcessExited`. The Darwin runner clears an ordinary nonzero `ExitError` after reaping, so a nil runner error cannot establish success. After `ErrCleanup` the reaper may still own the command and writers.

## Fit with Vela

The [executor contract](../../internal/executor/contracts.go) binds events to a run, step and attempt. [Completion](../../internal/executor/completion.go) accepts a single matching terminal event and clears non-success output. The adapter must resolve conflicting evidence before emitting that event.

| Existing implementation | AGY gap |
| --- | --- |
| [Claude Code](../../internal/adapters/claude/adapter.go) uses restricted, nonpersistent bidirectional stream JSON, host permission handling, an interrupt request and a version-gated interrupt capability. Its [parser](../../internal/adapters/claude/stream.go) checks denials, result and exit. | Similar format names do not prove wire compatibility. Verify stdin framing, denial visibility, final status and process exit separately. |
| [Codex](../../internal/adapters/codex/protocol.go) confirms ephemeral read-only thread policy, declines approval requests, correlates thread and turn, and pairs an explicit final-answer item with turn completion. | ACP is the closer structural match. Verify an equivalent policy boundary, distinguish final text from commentary, and prove cancellation. |
| [Profile options](../../internal/adapters/options.go) validate model syntax and allow low through xhigh, with max restricted to Claude. | Add provider-specific validation only after testing model aliases, none and max. Update the explicit provider checks in workflow validation and local detection, launch wiring, profile UI and preview together. |

## Smallest next experiment and estimate

1. **Before inference**, use a disposable isolated environment with no personal configuration, shared services or project hooks. Confirm flag parsing and the stdin envelope from a version-matched reference or local parser rejection. Check ACP initialization separately if needed. Establish an external write boundary and disable network access except what the authorized test requires.
2. **One authorized model turn** in an empty scratch workspace, using the lowest-cost available model and no tools. Ask for exactly `VELA_OK_17`. Capture sanitized frame shapes, relative order, session correlation, stop reason, stdout/stderr separation, exit status and any descendants. Require one exact answer, no trailing failure, no workspace mutation and no survivor. This proves only the happy path for that build.
3. **Separate release gates.** Use a synthetic marker unique to the intended root to test cwd and request a harmless file write under the proposed restricted policy. Verify the actual attempted operation was blocked and surfaced, including with a conflicting synthetic allow rule. Model refusal alone proves nothing. In another turn cancel after first activity, verify terminal attribution and group cleanup, then repeat with a deadline. Check model and effort acceptance, persistence and fresh-session isolation. Replay sanitized fixtures offline for duplicate, malformed, missing, denied and late results. No live trial was run here.

Estimate for one engineer on macOS, assuming a stable protocol and enforceable restrictions: **1 day** for captures and a go/no-go decision, **2–3 days** for one transport, correlation and cleanup, **2–3 days** for profile integration, validation, fixtures and native checks. Total **5–7 engineering days**. Allow another **2–4 days** if ACP interaction handling is required. Windows validation and changes to AGY itself are excluded. If neither transport can enforce the promised permissions or prove terminal output and cleanup, defer the adapter.
