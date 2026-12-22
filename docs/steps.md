# V1 implementation steps

[Milestone plan](plan.md) · [Team workflow](../AGENTS.md) · [Acceptance suite](testing.md)

X1 means velaX1 and X2 means velaX2. Owners are proposed assignments. Only the PM dispatches work. Each milestone requires acceptance of the prior milestone. Within a milestone, the **After** column lists all direct dependencies. A dash means there are no additional dependencies.

The PM changes a row from **Planned** to **Active**, **Review**, and **Accepted**. Use **Blocked** with a reason when work cannot proceed. Append the integrated commit or evidence link to accepted rows. The PM verifies the milestone exit check in [the plan](plan.md) before dispatching the next milestone.

Follow the [active platform decision](plan.md#active-platform). M0 is accepted for macOS. Windows-only dependencies are deferred and do not block macOS work. Mark platform-specific results explicitly.

## M0 · Feasibility

| Step | Owner | After | Deliverable and acceptance check | Status |
|---|---|---|---|---|
| M0.1 | X1 (macOS), X2 (Windows) | — | Build an isolated Wails v3 desktop probe under `spikes/desktop/`. Launch it from the desktop and record startup, idle memory, and CLI discovery on macOS and Windows. | Accepted · [Finder](../spikes/desktop/README.md) at `3149d3e` and [automated Explorer launch](plan.md#windows-runner-measurements) at `3e27b98`. |
| M0.2 | X2 | — | Probe Claude Code in a disposable workspace. Store sanitized evidence under `spikes/claude/` for success, interruption, missing executable, permissions, and final response. | Accepted · [macOS evidence](../spikes/claude/README.md) · `101e974` |
| M0.3 | X1 | — | Use a disposable macOS workspace independent of the desktop probe. Compare Codex CLI and App Server under `spikes/codex/`. Record how each correlates results, reports failures, requests permission, and terminates a turn. | Accepted · [macOS comparison](../spikes/codex/README.md) · `3d711c9` |
| M0.4 | X2 (live), X1 (missing executable) | M0.2 | Verify Claude Code behavior on the second OS. Document version differences and which capabilities must be unavailable or unknown. | Deferred · [Missing executable](https://github.com/minhntothex/vela/actions/runs/49069206530) passed at `0c36934`. [Live trials](../spikes/claude/windows.md) require an authenticated Windows session. |
| M0.5 | X1 | M0.2, M0.3 (macOS) · M0.1, M0.4 (Windows) | Pass the captured Claude plan to Codex on both systems. Show one result per attempt, an interrupted turn per provider, and no dispatch after failure. Record the chosen protocols and remaining gaps. | Accepted on macOS · [Live handoff](../spikes/handoff/README.md) at `0ab13bb`. [Windows offline replay](https://github.com/minhntothex/vela/actions/runs/49068576646) passed at `3af2d6f`. [Authenticated Windows trials](../spikes/handoff/windows.md) deferred. |

## M1 · Foundation

| Step | Owner | After | Deliverable and acceptance check | Status |
|---|---|---|---|---|
| M1.1 | X1 | — | Create the production Go module and desktop entry point. Pin shared Go dependencies and verify a headless Go test runs without Wails. | Accepted · macOS · `bc57ef0` |
| M1.2 | X2 | — | Create the React, strict TypeScript, Vite, and pnpm workspace under `frontend/`. Verify a clean install, type check, build, and component smoke test. | Accepted · macOS · `256a28c` |
| M1.3 | X1 | M1.1 | Add SQLite migrations, settings, and secret redaction. Test fresh setup, foreign keys, rollback, reopen, and synthetic secret removal. | Accepted · macOS · `e32c0e6` |
| M1.4 | X2 | M1.1, M1.2 | Bind the desktop shell to the frontend. Display a typed response from Go and verify the native shell opens on both platforms. | Accepted on macOS · [Native WebView smoke test](../cmd/desktop/README.md#native-smoke-test) at `edbb49a` · Windows deferred |
| M1.5 | X1 | M1.3, M1.4 | Configure macOS and Windows CI. Verify the build and test commands work without real CLI credentials. | Accepted on macOS · [CI and native arm64 WebView](https://github.com/minhntothex/vela/actions/runs/49193479999) at `3fd9a64` · Windows deferred |

## M2 · Agent and command execution

| Step | Owner | After | Deliverable and acceptance check | Status |
|---|---|---|---|---|
| M2.1 | X1 | — | Define attempt, adapter, capability, event, and terminal result contracts. Test that acknowledgements, idle events, and stale results cannot complete a step. | Accepted · macOS · `9d62f7c` |
| M2.2 | X2 | — | Build fake CLI fixtures for successful output, malformed events, stderr floods, timeouts, and a hanging grandchild. Verify each scenario independently. | Accepted · macOS · [Fixtures](../testdata/fakecli/README.md) at `dbe9b00` |
| M2.3 | X1 | M2.1, M2.2 | Implement process ownership and command execution. Test separate arguments, accepted exit codes, timeout, and descendant cleanup on both systems. | Accepted on macOS · `7b31641` · Windows deferred |
| M2.4 | X2 | M2.1, M2.2 | Implement the Claude adapter against the agreed interface. Replay traces and verify final response, failed turn, permission request, and interruption behavior. | Accepted · macOS replay at `4824161` · Live integration in M2.6 |
| M2.5 | X1 | M2.3 | Implement the Codex adapter. Test detection, version, supported options, result correlation, and cancellation against recorded fixtures. | Accepted · macOS replay at `ebafe35` · Live integration in M2.6 |
| M2.6 | X2 | M2.4, M2.5 | Integrate both adapters with the executor. Run the shared contract suite and one live smoke test per provider. Record unsupported capabilities. | Accepted on macOS · [Live smoke tests and limitations](../spikes/integration/README.md) · [CI](https://github.com/minhntothex/vela/actions/runs/49239993934) at `0d99b37` |

## M3 · Sequential workflows

| Step | Owner | After | Deliverable and acceptance check | Status |
|---|---|---|---|---|
| M3.1 | X1 | — | Define workflow and run records. Parse the [sample](examples/feature.yaml) and reject duplicate IDs, forward references, unknown agents, and disabled producers. | Accepted · macOS · `4417fb6` |
| M3.2 | X2 | M3.1 | Implement artifact storage and validation. Test required content, path containment, stale files, size limits, hashes, and per-attempt isolation. | Accepted · macOS · `9f41c52` |
| M3.3 | X1 | M3.1 | Implement workflow version storage, frozen inputs and prompts, and YAML round trips. Editing the source must leave an active snapshot unchanged. | Accepted · macOS · `3e18411` |
| M3.4 | X2 | M3.2, M3.3 | Resolve context and output references once. Test literal template text, missing inputs, content limits, and path access. | Accepted · macOS · `94e5cc3` |
| M3.5 | X1 | M3.4 | Connect the sequential scheduler. Execute the sample through review with fake agents, stop on missing evidence, and wait at the approval step. | Accepted · macOS · `cebdadc` |

M3 passed locally on macOS at `cebdadc`. Run `go test -count=1 -v -run '^TestSchedul' ./internal/engine` to check the sample with fake CLIs, exact handoff, missing evidence and the approval boundary. The separate `TestProcessAdapters/claude/success` fixture intermittently exceeded its five-second detection deadline during parallel suite runs. Isolated, serial and default-parallel reruns passed. The cause remains open.

## M4 · Decisions and recovery

| Step | Owner | After | Deliverable and acceptance check | Status |
|---|---|---|---|---|
| M4.1 | X1 | — | Persist run, step, attempt, and ordered event transitions. Verify checkpoint durability, idempotent completion, and restart after an interrupted write. | Accepted · macOS · `da7a9f6` |
| M4.2 | X2 | — | Implement canonical workspace ownership and change detection. Test alias paths, dirty files, and exclusion of a second writer. | Accepted · macOS · `f429bb4` |
| M4.3 | X1 | M4.1 | Implement pause, resume, cancel, and explicit skip policies. Verify pause takes effect at the boundary and a cancelled run never dispatches another step. | Accepted · macOS · `c19b8b4` |
| M4.4 | X2 | M4.1, M4.2 | Implement workflow decisions and separate runtime permission requests. Reject stale evidence, expired requests, and duplicate decisions. | Accepted · macOS · `e1126ff` |
| M4.5 | X1 | M4.2, M4.3, M4.4 | Implement retry, linked rerun, run again, and recovery. Verify preserved attempts, fresh downstream approvals, and no automatic repetition of uncertain side effects. | Accepted · macOS · `dd5e4b5` |
| M4.6 | X2 | M4.5 | Restart the sample at an approval gate. Exercise rejection and a successful rerun. Verify the final command runs exactly once after valid approval. | Accepted · macOS · `1fc9d20` |

M4 passed locally on macOS at `1fc9d20`. Run `GOPROXY=off go test -race -p 1 -count=1 -run '^TestFeatureRecovery$' ./internal/engine` with dependencies cached. The test reopens SQLite, recreates the scheduler and reacquires the workspace lease. It uses fake agent CLIs and real Go and Git commands. A separate process trace confirms zero summary starts after rejection and one after fresh approval. An injected SQLite failure leaves the outcome unknown without repeating the command. This simulates a lost commit and does not exercise an OS crash.

## M5 · Desktop management

| Step | Owner | After | Deliverable and acceptance check | Status |
|---|---|---|---|---|
| M5.1 | X1 | — | Expose typed project, profile, settings, and workflow services. Verify project removal preserves files and imported definitions require trust review. | Accepted · macOS · `8706338` |
| M5.2 | X2 | — | Build the six-screen navigation shell and editor layout with test data. Verify keyboard navigation, theme changes, and panel resizing. | Accepted · macOS · `c69b9e9` |
| M5.3 | X1 | M5.1, M5.2 | Wire project selection, agent profiles, capability display, settings, and storage cleanup. Reopen the app and verify persisted values and safe defaults. | Accepted · macOS · `70020e9` |
| M5.4 | X2 | M5.1, M5.2 | Implement workflow CRUD, import, export, step editing, and drag and drop. Reordering a dependency must produce an actionable validation error. | Accepted · macOS · `7e425e2` |
| M5.5 | X2 | M5.3, M5.4 | Connect prompt preview, context, required inputs, and run dialog. Build the sample in the UI, round-trip it, and start it against fake CLIs. | Accepted · macOS · `c6de3f9` |

The native macOS WebView test created the six-step sample, caught a dependency reorder, and matched the exported YAML before and after import. With fixture CLIs, the plan reached implementation unchanged and test evidence reached review. Execution stopped at approval without dispatching the summary. The test used an injected confirmation callback. Native confirmation dialogs and live providers remain unverified in this flow.

## M6 · Execution experience

| Step | Owner | After | Deliverable and acceptance check | Status |
|---|---|---|---|---|
| M6.1 | X1 | — | Expose snapshots, ordered replay, batched events, paginated history, and bounded log reads. Test a slow consumer and reconnect during a write. | Accepted · macOS · `2e2a59c` |
| M6.2 | X2 | — | Build the execution monitor with fixtures. Verify step progress, attempt selection, errors, and virtualized scrolling across 100,000 log lines. | Accepted · macOS · `22af983` |
| M6.3 | X1 | M6.1 | Connect overview, history filters, notifications, and links to specific runs. Verify paginated search and navigation to a pending decision. | Accepted · macOS · `0ee9821` |
| M6.4 | X2 | M6.1, M6.2 | Wire the live monitor, log search and export, resolved inputs, and safe artifact previews. Reload during execution without duplicate rows or lost selection. | Accepted · macOS · `087fe12` |
| M6.5 | X2 | M6.3, M6.4 | Connect execution controls, approvals, and supported tool interactions. Exercise a failure, feedback, linked rerun, and approval through the desktop UI. | Accepted · macOS · `7bbbbcd` |
| M6.6 | X1 | M6.5 | Fix native-run defects in starting and control: a first run returns once dispatched and opens in the monitor instead of holding a modal dialog; refused starts and controls name the reason, including a changed workspace or a repository without commits; a run that reaches a gate shows the decision without a reload. | Accepted · macOS · `5378590` |
| M6.7 | X2 | M6.5 | Fix native-run defects in the monitor: the window never scrolls as a whole, panels keep their height beside the decision panel, times are local, running rows show elapsed time, and a running attempt carries no uncertainty warning. | Accepted · macOS · `26d8422` |
| M6.8 | X1 | M6.6 | Allow resume, retry, linked rerun, and approval of a quiescent checkpoint after the desktop app restarts. A checkpoint with a running or uncertain attempt stays refused. Test through the app layer with a reopened store. | Accepted · macOS · `b50fb1a` |
| M6.9 | X2 | M6.8 code | Make run controls honest about the active project: when a run belongs to another project, preview and execution both refuse with a message naming that cause instead of asking for a workflow review. The rerun heading names the step the rerun really starts from. | Accepted · macOS · `7b69019` |

The M6 exit check ran on 2026-12-19 in a production build of `af5fb9c` on macOS 14.8.1 x86_64, with the `testdata/scheduler` fixtures as agents and commands and an isolated home. Passed: project and workflow import, native confirmations, inspection of a failed attempt, log export through the save panel, reload during execution without duplicate log rows or lost step and tab selection, linked rerun with feedback, approval after inspecting evidence, and completion with each summary command dispatched once. Real providers, notifications, and artifact export were not exercised.

The run also found defects, fixed in M6.6 and M6.7 and re-verified natively at `5378590`: a first run opens in the monitor, a repository without commits runs, a changed workspace is named, confirmations are titled by action, the window does not scroll, and the approval decision appears without a reload. Hiding Retry for a protected step has test evidence only. The re-run also showed that no earlier run can be resumed, retried, or rerun after the app restarts, tracked as M6.8.

M6.8 and M6.9 were verified natively at `7b69019`: after a restart, an approval continued and a linked rerun ran; a run interrupted by quitting the app stayed refused as uncertain; a run of another project was refused with that cause. Two limits remain and belong to M7.1: a run abandoned by a crash stays Running with Pause and Cancel failing, and the survivor check covers one run, not other runs that share its workspace.

## M7 · Release readiness

| Step | Owner | After | Deliverable and acceptance check | Status |
|---|---|---|---|---|
| M7.1 | PM | — | Run recovery, concurrency, process stress, and soak tests. Record memory, goroutines, descendants, and committed history before and after the run. Recover runs abandoned by a crash at startup so none stays Running, and require a confirmed warning before continuing in a workspace where another run may still have a survivor. | Accepted · `35b450a`, native crash check and 2-hour soak passed |
| M7.2 | X2 | — | Profile release builds on both platforms. Record launch, idle cost, log latency, interaction latency, and scroll frame times against [the budgets](testing.md). macOS only for now; Windows is deferred. | Accepted · cold Finder launch 1.30 s (one sample); idle memory and CPU remain estimates |
| M7.3 | X1 | M7.1, M7.2 | Resolve measured bottlenecks and reliability failures. Rerun affected checks and document before and after results and any remaining misses. | Accepted · `e877561`, both measured failures fixed |
| M7.4 | X2 | M7.3 | Produce installers and verify first launch, paths, permissions, and cleanup on clean macOS and Windows systems. Record supported OS versions. | Accepted · `3237e8a`, unsigned DMG checked on this Mac; clean macOS, quarantined install, uninstall and Apple silicon not verified |
| M7.5 | X1 | M7.4, M7.6, M7.7 | Run the complete acceptance suite with both real agents on both systems. Deliver the evidence and unresolved risks for PM review. | Accepted on macOS · evidence in [m7.5](evidence/m7.5-macos.md), [m7.10](evidence/m7.10-write-path.md) and [m7.12](evidence/m7.12-outside-path.md). Live adapters, Check CLI, model and effort, cancellation, replay, linked rerun, real file writes by both agents and the full sample through approval and summary passed. Open: Windows, native UI, Codex cancellation, Vela's own live outside-path denial, clean-machine install |
| M7.6 | X1 | — | Model and effort on agent profiles for Claude Code and Codex, as docs/product.md requires. The Agents screen edits both, the run passes them to the CLI, unsupported values are refused with a clear message, and empty keeps the CLI default. Tests cover the launch arguments; no real account calls. | Accepted · `1cca96a`, real-CLI check left to M7.5 |
| M7.7 | PM | — | Choose instead of type: the step editor offers the saved agent profiles of the step agent plus the project default, and the Agents screen offers known models for the agent plus the CLI default and a custom ID. A stored value that matches nothing stays visible and is not dropped. | Accepted · `11ec403`, both selects checked in the installed app |
| M7.8 | X2 | — | Wire redaction in the production app. `app.New(db)` receives no secret values and redaction only masks known literals, so a command that prints an ambient credential stores it in logs and exports. Mask the values of ambient environment variables whose names suggest a credential (KEY, TOKEN, SECRET, PASSWORD, with a minimum length) and the credential patterns the app already recognises, before anything is stored, previewed or exported. Test through the production constructor with a synthetic ambient credential in command output and in an agent diagnostic. Do not enable environment references. | Accepted · `ffa3df2`, ambient values of 8 bytes or more are masked in logs, previews, snapshots and exports; a credential that is not in the environment at startup is not masked |
| M7.9 | X2 | M7.8 | Minimal `workspace-write` so an implement step can edit files. Default stays `read-only`. A profile with `workspace-write` is accepted by Run preview. Codex: sandbox `workspace-write` with network off and `on-request` approval; the adapter still declines every approval request and rejects any other sandbox type reported by the thread. Claude Code: `--tools` limited to Read, Edit, Write, Glob and Grep (no Bash, no MCP, no web, no skills, no CLAUDE.md), `--permission-mode manual --permission-prompts host`; each write request appears in the existing decision panel as Allow or Deny, and Vela denies without asking any request whose path resolves outside the workspace or into `.git`. A write step takes an exclusive workspace lease, never a shared one. The preview names the policy for each step (for example "Codex · workspace-write" and "Claude Code · read and edit tools, asks before writing"). Environment references stay refused. Update `docs/workflow.md`, README and the Agents screen copy to match. Tests with fake CLIs cover launch arguments, the denied outside-workspace path, deny and allow replies, lease exclusivity and a read-only profile still rejecting writes. No real account calls. | Accepted · `7ca3a51`, offline fake-CLI checks only; live enforcement and native UI left to M7.10. A write approved in the panel can still race a file change before Claude opens it |
| M7.10 | X1 | M7.9 | Rerun M7.5 checks 4 and 5 with real agents on macOS: the sample workflow through implement, test, review, approval and summary on a disposable Go module, and a real file write by each agent under `workspace-write`, including a denied Claude write. Budget: 12 live agent turns. Use a Codex model the account accepts, and record which. Deliver evidence under `docs/evidence/` and update the M7.5 notes. | Accepted · evidence `50b6665` (9 of 12 turns): Codex write, Claude Allow, Claude Deny and the full sample through approval and summary passed. Claude refused an outside path itself and Vela reported it as an invalid stream, so Vela's own outside-path denial has no live evidence; M7.11 fixes the report. Codex trace included one MCP call with an uncaptured target |
| M7.11 | X2 | M7.10 | Fix the live finding from M7.10. Claude 2.1.353 emits `system` frames with subtype `permission_denied` whose `message` is a string; the decoder in `internal/adapters/claude/stream.go` expects an object and fails the run with "Invalid Claude Code stream". Accept the string form, surface the denial as a permission denial, and keep every other malformed frame a failure. Add a replay test from a redacted copy of the frame. Then check whether the Codex App Server `thread/start` accepts a per-thread config override that disables user-configured MCP servers; if it does and the adapter can confirm it took effect, apply it to both policies and test it; if not, say so in the evidence and document in `docs/workflow.md` that Codex may call MCP servers from the user's own Codex configuration. No real account calls. | Accepted · `645c81a`, finished by the PM after X2 hit its quota; the denial frame is reported as a permission denial. No Codex MCP override exists: `config` is free-form and unverifiable, and `isolatedDynamicTools` also removes the editing tools, so the limit is documented |
| M7.12 | X1 | M7.11 | Live recheck of the outside-path write with Claude only, at most 3 turns, using the models in [Live agent turns](testing.md#live-agent-turns). Confirm the run reports a permission denial instead of an invalid stream, no file is created outside the module, and note whether Claude or Vela refused. Evidence under `docs/evidence/`. | Accepted · `d0c8b8c`, 2 of 3 Claude turns with `claude-haiku-5-5` at medium: Claude refused both outside paths before Vela was asked and the run reported a permission denial, not an invalid stream. Vela's own outside-path denial has no live evidence. The stored attempt reason stays the generic `failed`; the specific text is only in the attempt log |

No process ID is stored, so a survivor cannot be ruled out. The native confirmation shows a warning and records the user's acknowledgement. A 60 second soak ran 258 cycles with goroutines and descendants back to baseline.


Follow-up review added attempt-specific acknowledgement with sequence checks in `523a625`, deferred recovery with shutdown cancellation in `9ac9f04`, and a paced soak with storage guards in `0641572`. A 30-second trial of the revised soak completed 14 cycles with 18 runs, 33 attempts, 163 committed events, and no remaining descendants observed. The two soak trials use different pacing. Neither is evidence of 24-hour stability.

On 2026-12-20 the user lowered the soak target from 24 hours to 2 hours. `TestM71Soak` passed a 2-hour run on `d48ccb6` on macOS: 1158 cycles, 1619 runs, 2892 attempts and 14229 committed events. Heap in use went from 1.72 MiB at the baseline to 2.03 MiB at the end and stayed near 2.07 MiB in the last samples. Goroutines held at 6 while running and ended at 3 (2 before the start). No descendants remained. State on disk reached 23 MiB with the history. The run does not cover M7.6 or later commits, and is not evidence of stability beyond 2 hours.

Independent macOS review on 2026-12-20 extended `TestM71CrossRunWorkspaceSurvivorWarnsOnce` to exit a child process immediately after committing an attempt, leaving the database and lock open. Recovery, decline, and one-time acknowledgement passed three headless runs and two runs with the race detector. This checks the backend with an injected confirmation callback. The isolated VelaE2E build from the source tree of `35b450a` also passed a native crash check. SIGKILL during the test command left two steps complete. After relaunch, history showed Interrupted and outcome unknown. The next start in that workspace warned about possible survivors. After checking the process group and confirming, cancelling the new run and previewing the same launch again produced no repeated warning. No real providers were used.

Found for M7.3 in M7.2 and M7.1: rare substring history search takes p95 185 ms at 10,000 runs; every transaction, reads included, takes the write lock, and `TestM71ConcurrencyHarness` fails with `SQLITE_BUSY` under `-race` while it passes without it. M7.3 fixed both at `e877561`: rare search p95 is 76 ms on a repeat run, and the harness passes three runs under `-race`.

## v1.0.1 · Fixes

Fixes only, from [the roadmap](../backlogs/roadmap.md#v101). Each step keeps its own write scope. Tell the PM before touching a file that another active step owns.

| Step | Owner | After | Deliverable and acceptance check | Status |
|---|---|---|---|---|
| P1.1 | X2 | — | Say what failed. Run preview, workflow Save, Import and profile Save return a distinct, safe message for each cause (missing executable, missing profile, environment reference, missing or invalid input, changed context file, invalid YAML with its first error, unsupported model or effort) instead of one generic error. The profile Save refuses environment references with a clear message. The run dialog and workflow screens show the message. Owns `internal/app/preview_darwin.go`, `workflows_darwin.go`, the profile save in `management_darwin.go`, `RunDialog.tsx`, `Workflows.tsx`, `Editor.tsx` and `workflows/Fields.tsx`. Does not edit `Management.tsx`. Tests cover each cause. No real account calls. | Accepted · `249d7a5`, preview, workflow Save, Import and profile Save name the cause from a fixed list of safe messages; saving a profile with environment references is refused. Checked in tests only, not in the running app |
| P1.2 | X1 | — | Close the live findings. (a) Remove "Default shell" and "Maximum attempts" from Settings in `Management.tsx`, since neither has an effect; keep the stored columns. (b) Keep a bounded, redacted provider error message for a failed Codex or Claude turn (for example the rejected model) and show it as the attempt reason, so `failed` is no longer the stored reason; add a note under the Codex model select that an account may not be able to use every listed model. (c) Version gating: add Claude Code 2.1.353 and Codex 0.179.0 to the versions where Interrupt is Available only if a live check shows interrupt works on each; otherwise leave them Unknown and say so. Live budget: 6 turns in total, models from [Live agent turns](testing.md#live-agent-turns). Owns `Management.tsx`, the adapters, and attempt reason storage. Evidence under `docs/evidence/`. | Accepted · `e8d362a`, 2 of 6 live turns: Interrupt checked live and enabled for Claude Code 2.1.353 and codex-cli 0.179.0; failed turns keep a redacted provider message of up to 300 bytes as the attempt reason. Unknown secrets or partial prompt echoes could pass the literal redaction. One monitor test timed out under parallel load and passes serially |
| P1.3 | PM | — | Remove stale claims from README, `product.md`, `technical.md` and `testing.md` by checking each against the code. | Accepted · README, product, technical and testing documents corrected against the code; not rechecked line by line outside those claims |

## v1.1.0 · Easier authoring

From [the roadmap](../backlogs/roadmap.md#v110). No engine change. Each step keeps its own write scope.

| Step | Owner | After | Deliverable and acceptance check | Status |
|---|---|---|---|---|
| A1.1 | X2 | — | [Insert variable menu](../backlogs/insert-variable-menu.md). Add a small read-only binding that returns the valid references for a step, built from the rules in `internal/workflow/references.go`, so the frontend keeps no copy. The prompt editor gets an Insert menu listing the workflow inputs, the declared outputs of earlier enabled steps (`.content`, and `.path` only where the step type may read paths) and the project context file names. Choosing one inserts the exact syntax at the cursor, in the inline prompt. In prompt-file mode the editor has only a path and no file content, so the menu copies the reference to the clipboard instead. A reference whose producer is later disabled or moved stays in the text and Validate reports it; the menu never offers an invalid one. Owns the new binding, `workflows/Fields.tsx` and the prompt field component. Does not edit `Editor.tsx` or `Management.tsx`. Tests for the binding and the menu. No real account calls. | Accepted · `7a55346`, valid references come from Go; the menu offers `.content` only because desktop prompts have no artifact-path permission. Checked in tests, not in the running app |
| A1.2 | X1 | — | Edit a workflow's YAML in the app. The workflow editor gets a YAML view of the saved definition. Edits are validated with the same checks and messages as Import and Save, and saving creates a new version of the same workflow, not a copy, and requires the usual review. Invalid YAML cannot be saved and keeps the text. Comments and key order are not preserved; say so next to the view. Owns `Editor.tsx`, `workflows_darwin.go` and any new binding it needs. Does not edit `Fields.tsx`. Tests for save, invalid YAML, a stale version and review being required. No real account calls. | Accepted · `d777712`, merged with A1.1 on main after resolving two test-list conflicts; the saved YAML view keeps no comments or key order. Checked in tests, not in the running app |
| A1.3 | X2 | A1.1 | Share Check CLI results. Profiles of the same agent and executable path show one Check CLI result, and one check updates all of them. The Agents screen says when a result is shared. Owns the Agents screen in `Management.tsx` and the detection call it uses. Tests. No real account calls. | Accepted · `0816613`, results are shared by agent and canonical executable path and live in memory until profiles reload. Checked in tests, not in the running app |

## Conditions

[Design](design/conditions.md) · [Delivery plan and regression cases](design/conditions-plan.md)

| Step | Owner | After | Acceptance | Status |
|---|---|---|---|---|
| C1.1a | X1 | Approved design | Parse, validate and evaluate conditions. Preserve legacy YAML and snapshot JSON. | Accepted in `cf91dab` |
| C1.2a | X2 | Approved design | Controlled editor for all five tests with literal multiline values. | Accepted in `a5fd82a` |
| C1.1a-gate | X2 | C1.1a | Reject direct references to agent outputs in an approval condition. | Accepted in `b38a036` |
| C1.1b | X1 | C1.1a | Persist and validate decisions, enforce skips and approvals at dispatch, resume and linked rerun. | Accepted. Storage in `ea26cbc`, engine in `7351588` |
| C1.1c-editor-api | X2 | C1.1a-gate | Reference choices, validation advisories and generated clients. | Accepted in `42c2ee1` |
| C1.1c-history | X2 | C1.1b storage | Run detail exposes each step's recorded condition decision as references, tests and outcomes only. Regenerate the client. | Accepted in `90a511e` |
| C1.1c | X1 | C1.1b, C1.1c-editor-api, C1.1c-history | Preview, review and controls expose conditional behavior without raw compared text. | Accepted in `7c65027` |
| C1.2b-authoring | X2 | C1.2a, C1.1c-editor-api | Edit conditions in the panel and YAML, preserve drafts and surface advisories. | Accepted in `1f50772` |
| C1.2b-monitor | X2 | C1.1c-history | The monitor explains condition skips from recorded decisions. Publish the workflow guide section and a runnable example. | Accepted in `2bb6f33` |
| C1.2b | X2 | C1.2b-authoring, C1.2b-monitor, C1.1c | Show conditional behavior in run and control previews. Verify preview and monitor in WebView. | Accepted in `01b93d4` |
| C1.2c | X2 | C1.2b | Stop the decision panel from clearing typed feedback and make the frontend suite dependable under load. | Accepted in `cdfb92a`. Two suites run at once can still fail; see the [roadmap](../backlogs/roadmap.md#next) |
| C1.3-offline | X1 | C1.1c, C1.2b-monitor | Run the published example through the app layer with fake CLIs. Cover both ticket paths, all-skipped completion, history, export and notifications. | Accepted in `4f166cd` |
| C1.3 | X1 | C1.2b, C1.2c, C1.3-offline | Integrated checks, then the capped live Claude smoke with isolated data. | Accepted · [3 live Claude turns](evidence/v1.2.0-conditions.md) at `4482dc8` |

## Bounded loops

[Design](design/loops.md) · [Delivery plan and cases](design/loops-plan.md)

| Step | Owner | After | Acceptance | Status |
|---|---|---|---|---|
| L1.0 | X1 | Approved design | Output problems after a clean finish are definite failures with a fixed reason. | Accepted in `35c50df` |
| L1.0t | X1 | L1.0 | Make `TestM71ProcessStress10Children` pass on a busy machine without weakening what it proves. | Accepted in `388b68d` |
| L1.1 | X2 | Approved design | Parse, validate and round-trip loops, `final_line` and `previous`. No execution. | Accepted in `50283c0` |
| L1.2 | X1 | L1.0, L1.1 | Capture and check the verdict line. | Planned |
| L1.3 | X2 | L1.1 | Pure expansion and round-aware references. | Planned |
| L1.4 | X1 | L1.2, L1.3 | Store the expansion, one loader, the limit record and the continue action. | Planned |
| L1.5 | X1 | L1.4 | Dispatch, limit pause, resume, approvals and rerun by round. | Planned |
| L1.6 | X1 | L1.5 | Previews, launch, controls, run detail and notification. | Planned |
| L2.1 | X2 | L1.3 | Edit loops in the panel and YAML. | Planned |
| L2.2 | X2 | L1.6, L2.1 | Rounds and the limit decision in the interface. Guide, example and WebView smoke. | Planned |
| L3.1 | X1 | L1.6 | Offline acceptance and a 100-step measurement. | Planned |
| L3.2 | X1 | L2.2, L3.1 | Integrated checks, then a live run authorized by the user. | Planned |
