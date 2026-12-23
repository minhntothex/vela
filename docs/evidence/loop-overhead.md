# Overhead of a run with loops

A run of 100 steps reached through loops works, and **the pause between its steps grows** from about 8 ms to 31 ms in the last round.

Preview of that run took about 1 second at first. Planning now validates the workflow once, and preview takes 17 ms. See [Preview and start](#preview-and-start).

## Method

`TestLoopRunOverhead` in `internal/perf` runs command steps that do nothing through the app layer, without the window. It ran five times on 2026-12-22 on top of `ca6713a`:

```sh
VELA_PERF=1 CGO_ENABLED=0 GOPROXY=off go test -v -count=5 -run 'TestLoopRunOverhead$' ./internal/perf
```

MacBook Pro 16,1, Intel i9-9880H, 16 GB, macOS 14.8.1, Go 1.27.2 darwin/amd64. The machine was in ordinary desktop use, not idle (load average 2.0–2.4 before and after).

| Run | Loop | Records | Commands | Recorded decisions |
|---|---|---:|---:|---:|
| 10 steps | 2 steps × 4 rounds, then 1 step | 10 | 9 | 6 |
| 100 steps, loops | 9 steps × 10 rounds, then 9 steps | 100 | 99 | 81 |
| 100 steps, no loop | none | 100 | 100 | 0 |

The workspace is a Git repository with 20 small files. Every command is `/usr/bin/true`, except the last step of each round, a `/bin/sh` script that prints the verdict. All rounds run.

## Results

Each cell is the median of five repetitions with the lowest and highest in brackets. For gaps, checkpoint loads and run detail, each repetition contributes its own median. A gap is the time from the commit that ends a step to the commit that starts the next.

| Milliseconds unless noted | 10 steps | 100 steps, loops | 100 steps, no loop |
|---|---:|---:|---:|
| Gap, all steps | 5.8 (5.7–6.2) | 21.9 (20.8–22.9) | 8.3 (8.3–8.4) |
| Gap, first 10 (4 in the small run) | 4.8 (4.5–5.3) | 8.2 (7.7–10.5) | 8.2 (8.0–10.1) |
| Gap, last loop round | 7.0 (6.5–7.2) | 31.3 (30.5–35.5) | – |
| Gap, after the loop (no conditions) | 11.1 (10.3–11.8) | 24.4 (24.3–25.9) | 8.0 (7.6–8.6), last 10 |
| Inside one attempt | 98 (97–100) | 92 (92–100) | 94 (92–96) |
| Per step, without start | 103 (102–105) | 117 (114–128) | 106 (102–109) |
| One checkpoint load | 1.2 (1.1–1.2) | 9.3 (9.2–9.5) | 1.9 (1.9–2.1) |
| Open run detail (20 reads) | 1.7 (1.6–1.7) | 10.2 (9.9–10.3) | 3.0 (2.9–3.2) |
| Peak Go heap objects, MiB | 2.4 (2.3–2.8) | 3.7 (3.7–3.8) | 3.2 (3.1–3.2) |
| Database and WAL, KiB | 184 | 356 | 264 |

The p95 gap within a repetition ranged over the five from 10 to 12 ms (10 steps), 31 to 39 ms (100 steps with loops) and 9 to 16 ms (no loop). With loops it was 32 to 42 ms in the last round and 46 to 115 ms after the loop. That last group has 9 gaps, so its p95 is its maximum.

Starting `/usr/bin/true` without Vela takes 2.2 ms (2.2–2.6). Per step is the wall time after the first step began, divided by the commands run. Most of it is inside the attempt, which stays flat as the run grows. It was not broken down. The "after the loop" gap of the 10-step run is a single step.

## Preview and start

Start plans the run again, so both paid for planning. `engine.Forecast` → `StepResolver.test` tested each condition of each step on its own, and every test called `workflow.Definition.EvaluateConditions`, which first ran `Definition.Validate` on the whole expanded workflow. The looped run has more than 400 generated conditions. `Validate` was about 98% of the CPU samples under planning.

`Forecast` now validates once and tests the conditions with `workflow.ForecastConditions`. Decisions during a run still go through `EvaluateConditions`, which validates before it acts. A definition that does not validate is forecast as before.

Before is the measurement described under [Method](#method). After used the same command and machine on 2026-12-23, on `7a53d6d` with this change. The machine was busier then (load average 3.7–4.6, with system scans and other tests running).

| Milliseconds | Before | After |
|---|---:|---:|
| Preview, 10 steps | 4.0 (3.5–5.4) | 2.7 (2.3–3.0) |
| Preview, 100 steps, loops | 986 (965–1005) | 17 (16–18) |
| Preview, 100 steps, no loop | 11.5 (11.0–12.3) | 12.7 (11.6–14.0) |
| Start to first step, 10 steps | 100 (96–108) | 107 (104–108) |
| Start to first step, 100 steps, loops | 1113 (1082–1216) | 128 (122–179) |
| Start to first step, 100 steps, no loop | 117 (109–137) | 122 (120–130) |

A profile of the looped run after the change has no `Validate` samples under planning, so no other caller was changed.

The same run recorded the other figures, and the work between steps did not change. Per step was 126 ms (124–131) with loops and 114 ms (110–132) without, against 117 and 106 before. The gap over all steps was 22.6 ms with loops and 8.8 ms without, against 21.9 and 8.3, and 33.9 ms in the last loop round against 31.3. Both shapes rose on the busier machine, so the table above keeps the first measurement.

## Where the growth comes from

The calls come from CPU profiles of separate runs of the two 100-step shapes, three repetitions each (`-cpuprofile`, then `go tool pprof -peek`). The sizes come from the timings above.

**Between steps, all steps.** `storage.Store.LoadCheckpoint` reads and checks every stored decision (`loadConditions` → `readDecision`). The scheduler calls it twice per step: in `dispatch`, and in `checkProtection` even when no approval guards the step. With 81 decisions, one load takes 7.3 ms longer than in the run without loops. Two loads give 14.7 ms of the 16.4 ms added to the steps after the loop. The other 1.7 ms is not explained.

**Between steps, steps with conditions.** The last round costs about 7 ms more than the steps after the loop. There, `engine.decide` → `workflow.ResolveConditions` evaluates nine conditions. In the profile of all rounds, about 70% of its samples read and verify the earlier verdict files (`artifacts.Store.Read`), and most of the rest is `Definition.Validate`.

## Not covered

- Agent turns, the window, the event stream to it, and resident memory of the whole app.
- Large workspaces and large verdict or log files. The workspace scan runs for every step.
- Runs with more than one loop, retries or a pause at the limit.
- Apple silicon, Windows and Linux.

The [proposed budgets](../testing.md#proposed-budgets) have no entry for preview. Preview itself now takes 17 ms in a looped run; the time until the window shows it was not measured.
