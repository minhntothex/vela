# Execution and storage design

[Documentation](README.md) · [Workflow format](workflow.md) · [Acceptance tests](testing.md)

This is the proposed implementation contract for V1. M0 must establish what each installed CLI can actually report.

## Start a run

1. Validate the definition, project trust, resolved paths, required variables, enabled agent capabilities, and command availability. Check that the configured concurrency limit allows a new run.
2. Acquire exclusive ownership of the canonical workspace path for a run that may write. Treat commands and agents with unknown permissions as writers. A writer excludes other runs in that workspace.
3. Freeze the workflow version, profile settings, prompt contents, context references and fingerprints, and nonsecret input values. Resolve credentials only when needed.
4. Create the run and ordered step records in a transaction. Record an attempt before dispatching work. Each event carries the run, step, and attempt identifiers.
5. Resolve the step inputs from the frozen definition and accepted outputs. Run, collect results, validate artifacts, and commit the outcome. Advance only after the commit succeeds.

## Adapter and process contract

| Concern | Contract |
|---|---|
| Detection | Return executable path, version, supported features, and verified authentication state or unknown. Fail validation if a required feature is unavailable. |
| Codex | Use App Server over stdio for turn correlation, approvals and interruption. Report unsupported installations explicitly. Do not silently switch to CLI mode after dispatch. |
| Claude Code | Use a fresh noninteractive process per attempt with structured JSON streaming. Keep assistant text and the terminal result separate. |
| Start | Use a fresh session per agent attempt by default. Keep a provider session ID for diagnostics when available. A workflow checkpoint never depends on resuming a live CLI session. |
| Events | Separate diagnostics, activity, text, permission requests, questions, terminal results, and process exits. Ignore duplicate terminal events and late events from older attempts. |
| Completion | Require an explicit successful result for the matching turn and all declared outputs. A one-shot process must also exit successfully. A long-lived server can stay open after a turn. |
| Commands | Pass executable and arguments separately by default. Check the configured exit codes, defaulting to zero. Require explicit shell selection for shell syntax. |

The executor drains stdout and stderr concurrently. Bound parser buffers, report malformed required events, and sanitize diagnostics. A timeout or cancellation stops scheduling, requests graceful shutdown, then terminates remaining owned descendants after a bounded grace period. Test process groups on macOS and Job Objects or equivalent containment on Windows. Surface cleanup failures. Do not release a workspace for another writer while the previous process may still be writing.

## M0 adapter decisions

These decisions use the observed macOS builds. They establish a starting point for implementation, not minimum supported versions. See [platform evidence](plan.md#m0-evidence-by-platform) for Windows gaps.

**Discovery.** Finder missed both installed tools in the [desktop measurements](../spikes/desktop/README.md). Check an explicit user path first and show its validation result. When no path is configured, use the desktop process search path. A Vela started with only system folders on `PATH` first takes `PATH` from the user's interactive login shell, which runs the shell's startup files; lookups and process starts wait for it (see [what Vela runs at start](macos.md#what-vela-runs-at-start)). A failed lookup means the app could not locate the executable. Authentication remains unknown until a separate check succeeds.

**Codex 0.177.3.** The [Codex probe](../spikes/codex/README.md) observed out-of-order start replies. Track each outgoing request by ID, including integer zero. Bind its returned turn ID to the expected thread and local attempt. Retain early notifications within a bounded buffer until correlation is possible. Treat an overflow or lost connection before completion as unresolved. A command approval request is a separate inbound request and needs its own correlation.

**Claude Code 2.1.346.** The [Claude probe](../spikes/claude/README.md) observed a successful exit with a denied Write. Require exactly one successful terminal result and a clean process exit. Surface denials and validate required effects independently. An unanswered permission request cannot authorize a write. Host approval was exercised live on 2.1.353 for a workspace-write profile: Allow wrote the file and Deny left it unchanged ([M7.10](evidence/m7.10-write-path.md)).

| Observation | Required engine behavior |
|---|---|
| Codex final answer arrives before completion | Hold the text until the same thread and turn complete successfully. Ignore commentary as an output source. |
| Interrupt acknowledged, then more text arrives | Keep cancellation pending. Never dispatch from partial text. Correlate the terminal outcome with the outstanding interrupt. |
| Terminal error without an outstanding cancellation | Record a failure with provider diagnostics. Do not infer cancellation from the exit code alone. |
| Required file absent despite success | Fail output validation and record zero downstream sends. |
| Producer and consumer disagree on the plan bytes | Stop before dispatch. Preserve decoded UTF-8 text without adding a BOM, trimming, or converting line endings. |

Use the [handoff replay](../spikes/handoff/README.md#offline-replay) as a regression reference. Its dispatch counts describe a controlled experiment. The executor and scheduler must enforce these rules independently in their own tests.

## State and controls

| Entity | States |
|---|---|
| Run | `pending`, `running`, `awaiting_approval`, `paused`, `completed`, `failed`, `cancelled`, `interrupted` |
| Step | `pending`, `running`, `awaiting_approval`, `completed`, `failed`, `cancelled`, `skipped`, `interrupted` |
| Attempt | `pending`, `running`, `completed`, `failed`, `cancelled`, `interrupted` |

- **Pause** records a request immediately. The current attempt finishes before the run becomes paused. Resume starts the next eligible step after revalidation.
- **Cancel** stops active work and closes pending requests. A cancelled run cannot accept subsequent decisions or start another step.
- **Retry** creates another attempt for the same failed step. Preserve the prior attempt, logs, and outputs. Only retry automatically when explicitly enabled for a repeatable operation. Default to one attempt.
- **Rerun from step** creates a linked run with a new execution history. Reuse upstream artifacts only after verifying their hashes and relevance. Recompute the selected step and everything after it. Collect any new feedback as a recorded input. Never reuse a previous approval.
- **Run again** starts a new run from the beginning. Let the user review the chosen definition and inputs before starting.
- **Skip** requires an explicit policy and cannot bypass a required input or approval. A failed attempt stays visible even if its step is skipped.
- **Complete** only when every required step succeeded and every gate was satisfied. A timeout is a failure with a distinct reason.

## Decisions and recovery

A workflow gate records the action, target, run and step IDs, source attempt IDs, evidence hashes, workspace fingerprint, decision, feedback, and timestamp. Check the target and evidence again immediately before executing the protected action. A changed file, revised artifact, or different target requires fresh evidence and approval. A Git commit alone misses uncommitted changes. If the state cannot be verified, stop and ask for review.

Rejection ends the run as cancelled with a rejection reason. A developer can start a linked rerun with feedback. An agent permission request has a separate lifetime bound to the active attempt and provider request ID. Reject stale responses. A workflow gate cannot constrain actions an earlier agent already has permission to perform. Restrict that agent's permissions accordingly.

On restart, mark abandoned running attempts as interrupted. Preserve completed checkpoints and pending workflow gates. Check for surviving processes and workspace changes before resuming. A crash after a remote action but before its local commit leaves the outcome unknown. Inspect the external result or require a human decision before another attempt. Never automatically repeat an uncertain issue creation, push, or merge.

## Storage and event delivery

| Records | Responsibility |
|---|---|
| `projects`, `agent_profiles`, `commit_identities`, `settings` | Local configuration, saved commit identities, and secret references |
| `workflows`, `workflow_versions` | Editable definition and immutable versions |
| `workflow_runs`, `step_runs`, `step_attempts` | Snapshot references, parent run, execution status, timings, and checkpoints |
| `artifacts`, `approvals`, `run_events` | File metadata and hashes, scoped decisions, ordered durable events |

Use SQLite foreign keys, migrations, and transactions. The proposed editor stores its working definition in SQLite. YAML is an import and export format. Importing creates an editable copy. Later edits to the source file cannot mutate an active run.

```text
<app-data>/
├── vela.db
└── runs/<run-id>/
    ├── workflow.yaml
    ├── inputs.json
    └── steps/<step-id>/<attempt-id>/
        ├── prompt.md
        ├── stdout.log
        ├── stderr.log
        ├── events.jsonl
        └── artifacts/
```

Write an artifact to a temporary file, validate and hash it, then rename it into its attempt directory before committing the reference. On restart, ignore uncommitted files and flag missing or changed committed files. Retention must preserve artifacts referenced by resumable runs.

Assign durable events a monotonic sequence per run. Load the UI snapshot with its last sequence, replay subsequent events, and deduplicate by sequence. Recover gaps from storage. Batch UI notifications and stream log chunks to disk with bounded buffers. A slow UI must not stall the child process or silently lose terminal events.

## Trust and privacy

Review imported commands, prompts, and paths before enabling a project. Validate resolved paths including symlinks. Never execute an agent response as a command. Keep credentials in the OS credential store or external configuration. Redact sensitive values before persistence, display, and export. Render previews without executing embedded HTML or scripts. Expose only permissions the selected CLI can enforce.
