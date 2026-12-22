# V1 implementation plan

[Documentation](README.md) · [Product scope](product.md) · [Test criteria](testing.md)

Build a working execution path before expanding the editor. Each milestone ends with a demonstrable result. Follow the [step list](steps.md) for owners, prerequisites, and acceptance checks. The [team workflow](../AGENTS.md) defines dispatch, review, and integration.

| Milestone | Work | Exit check |
|---|---|---|
| M0 · Feasibility | Build a minimal Wails app on macOS and Windows. Probe installed Codex and Claude Code versions. Compare completion signals, permissions, output, interruption, and packaging. | Launch from the desktop on both systems. Capture one successful and one interrupted turn per provider, plus baseline startup and memory measurements. Record protocol decisions and gaps. |
| M1 · Foundation | Set up Go, Wails, React, TypeScript, local migrations, settings, redaction, and CI for both systems. | Open a fresh database, migrate, close, and reopen it. A rollback test preserves existing data. The engine tests run without Wails. |
| M2 · Agent and command execution | Implement process ownership, fake CLIs, real adapters, command execution, timeouts, and structured results. | Distinguish success, failure, interruption, and an accepted prompt. Cancel a child that starts a grandchild. Preserve diagnostics without leaving owned processes running. |
| M3 · Sequential workflows | Parse YAML, validate inputs, snapshot definitions, resolve templates, store artifacts, and schedule steps in order. | Run the sample through review with fake CLIs. Verify the plan reaches implementation and a missing artifact blocks the next step. Stop safely at the approval gate. |
| M4 · Decisions and recovery | Persist attempts, enforce workspace ownership, handle decisions, pause, cancel, retry, rerun, and recover interrupted runs. | Restart at a checkpoint, reject stale evidence, and complete an approved run. An uncertain external action never repeats automatically. |
| M5 · Desktop management | Implement project selection, profiles, workflow editor, prompts, import and export, settings, trust review, and the run dialog. | Create and validate the sample through the UI. Reordering a dependency shows an error. Export and import preserve its meaning. |
| M6 · Execution experience | Add overview, notifications, live monitor, history, decision controls, artifact previews, log search, and export. | Run the sample using the desktop UI, reload while it runs, inspect a failed attempt, and complete a linked rerun. |
| M7 · Release readiness | Profile, fix bottlenecks, exercise fault recovery, test installers, and record results on both systems. | Complete the [acceptance suite](testing.md), review performance results and outstanding gaps, then verify installation and first launch on clean machines. |

## Active platform

Develop and validate V1 on macOS first. Apply the milestone checks above to macOS and shared behavior. Keep Windows in V1 scope, with Windows development, CI and native acceptance deferred until the project owner confirms an environment is available. Record skipped Windows checks on the corresponding steps. Resume with M0.4 and the Windows part of M0.5, then verify the deferred steps in dependency order before claiming Windows support.

The PM accepted M0 for macOS based on the Finder launch and memory measurements, successful and interrupted Claude and Codex turns, and the live handoff below. M1 can proceed on macOS. The slow first launch and Finder CLI discovery gap remain open for performance and settings work.

## M0 evidence by platform

| Check | macOS | Windows |
|---|---|---|
| Desktop launch, idle memory, CLI lookup | [Finder measurements](../spikes/desktop/README.md) at `4d4532a`. First launch of this build took 3420 ms. Warm median was 774 ms. Finder missed both installed CLIs. | [Explorer launch](#windows-runner-measurements) at `5f1a434` took 542 ms. Neither CLI resolved. Discovery with installed CLIs remains unverified. |
| Claude Code | [CLI capture](../spikes/claude/macos.json) at `8e9836d`. A denied write can return exit zero. | [Procedure](../spikes/claude/windows.md) at `c75046b`. Requires an authenticated native installation. No Windows trace yet. |
| Codex | [CLI and App Server comparison](../spikes/codex/README.md) at `b295bf8`. Prefer stdio for matching request IDs and distinguishing interruption. | Requires an authenticated native installation. |
| Claude to Codex | [Live handoff](../spikes/handoff/README.md) and offline replay at `01f0268`. The 230-byte plan matched the outgoing prefix. One successful dispatch and zero sends in each failure case. | [Windows replay](https://github.com/minhntothex/vela/actions/runs/49068576646) of the macOS fixture passed both controls, rejected 19 mutations including CRLF conversion and reproduced both matching SHA-256 digests. [Live Windows trials](../spikes/handoff/windows.md) remain pending. |

The [offline checker](../spikes/claude/check.jq) compares an event sequence with the observed macOS behavior. It cannot establish Windows support. The desktop probe requires no account credentials. Use only synthetic input and an authorized, signed-in environment for live provider work.

## Windows runner measurements

[Run 49069387536](https://github.com/minhntothex/vela/actions/runs/49069387536) at `5f1a434` verified the existing Explorer desktop as the direct parent of the probe in the same active session. The ready report matched the child PID and recorded 542 ms. Neither Codex nor Claude resolved. This automated launch followed six PowerShell launches, so it cannot establish cold start or physical click latency. The PowerShell series recorded a warm median of 578 ms, p95 of 665 ms and median combined working set of 303.77 MiB.

PowerShell 7.4.13 on macOS reproduced a failure in the attribution test when it tried to bind a parameter named after the read-only variable `$ShellId`. After renaming it, [run 49068798456](https://github.com/minhntothex/vela/actions/runs/49068798456) at `80bd379` passed the Windows self-tests and reached the parent check. The probe exited successfully, but that run could not confirm the original Explorer parent or session. The separate PowerShell series recorded a warm median of 486 ms, p95 of 516 ms and median combined working set of 306.34 MiB.

[Run 49043419787](https://github.com/minhntothex/vela/actions/runs/49043419787) at `0290ade` completed the PowerShell measurements with a warm median of 459 ms, p95 of 623 ms and median combined working set of 310.34 MiB. The subsequent Explorer check failed with a generic error. The log establishes neither the cause nor whether an interactive shell was available.

[Actions run 49042723006](https://github.com/minhntothex/vela/actions/runs/49042723006/job/150852734546) passed native Go tests, vet, GUI build, report parsing, process attribution, and all launch checks at revision `a8e27bc`. Windows Server 2025 runner, build 10.0.26100.0, x64, Go 1.26.0. PowerShell launched the production probe. Neither CLI resolved on the runner PATH. This does not establish how Explorer discovers installed tools.

| Launch | Ready ms | Codex | Claude |
|---|---:|---|---|
| first | 2753 | missing | missing |
| warm 1 | 634 | missing | missing |
| warm 2 | 540 | missing | missing |
| warm 3 | 514 | missing | missing |
| warm 4 | 528 | missing | missing |
| warm 5 | 549 | missing | missing |

Warm median 540 ms, nearest-rank p95 634 ms. The first launch exceeded the proposed 1500 ms target. The timer starts at Go main and ends at the second-frame callback. A reboot-cold, click-to-screen measurement remains outstanding.

The sixth launch stayed open. After ten seconds of settling, the probe sampled working sets in KiB for one minute.

| Elapsed s | Probe | Six WebView2 descendants | Sum |
|---:|---:|---|---:|
| 0 | 30140 | 112856, 9452, 37972, 35316, 19584, 56504 | 301824 |
| 10.02 | 30156 | 113112, 9516, 38004, 35444, 19708, 56472 | 302412 |
| 20 | 30156 | 113964, 18448, 37492, 34980, 19248, 57352 | 311640 |
| 30 | 30156 | 113772, 18424, 37536, 34980, 19248, 57480 | 311596 |
| 40 | 30156 | 113772, 18832, 37536, 34980, 19248, 57480 | 312004 |
| 50 | 30108 | 113596, 18820, 37544, 34828, 19244, 57476 | 311616 |
| 60 | 30112 | 114552, 18824, 37404, 34852, 19244, 58264 | 313252 |

All seven row sums match. The median total was 311616 KiB (304.31 MiB), above the proposed 150 MB idle budget. Shared pages can count more than once. Measure private and shared memory on a representative Windows desktop before attributing the excess to the application. CPU and WebView2 version were not captured.

## First experiment

Run a controlled task in a disposable workspace. Ask Claude Code for a short plan and feed the captured response to Codex. Save a sanitized event trace for each provider. Repeat with an interrupted request and a missing executable. Confirm that a successful response can be correlated with exactly one attempt.

Record each CLI version, launch method, authentication observation, available permission modes, final event, exit behavior, cancellation behavior, and OS. If a feature cannot be verified, show it as unavailable or unknown.

### Handoff acceptance checks

Use a fresh scratch directory per case. Run each case on each target platform. Keep provider session IDs local and use stable aliases in the report.

| Case | Required evidence |
|---|---|
| Successful handoff | Preserve the exact UTF-8 bytes of the synthetic plan. Compare the SHA-256 of the extracted final response with the plan portion handed to Codex before adding instructions. Record one dispatch and the final Codex response. Verify the sorted words and the check requested by the plan. |
| Interrupted producer | Record the interruption request, acknowledgement if supported, and terminal event or process exit. Show zero Codex dispatches even if partial assistant output arrived. |
| Unavailable producer | Use a missing executable path. Distinguish a failed lookup from a failed child process and show zero downstream dispatches. |
| Missing required output | Require a marker file and deny the write. Verify the marker is absent and downstream dispatch count is zero even when the producer exits successfully. |

Identify live trials and fixture replays separately. A matching digest proves transfer of the plan, not that the consumer executed it correctly. Include the independent output check and report failures without replacing the result with a successful retry.

## Decisions to close before release

| Decision | When | Evidence |
|---|---|---|
| CLI protocols, supported versions, and packaging prerequisites | M0 | Repeatable native probes and sanitized fixtures |
| Workflow storage and import semantics | M3 | Round-trip tests, prompt snapshot tests, and [sample](examples/feature.yaml) |
| Workspace change detection and retry classification | M4 | Recovery tests with dirty files and uncertain side effects |
| Performance budgets and minimum supported OS versions | M7 | Measurements on named machines and installer smoke tests |

Track deferred capabilities in the [backlog](../backlogs/README.md).
