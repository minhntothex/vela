# Bounded loops delivery plan

[Approved behavior](loops.md) · [Team workflow](../../AGENTS.md) · [Testing](../testing.md)

The code base is v1.2.0 at `f65e71c`. veloC0x plans, reviews and integrates. velaC0 advises. X1 and X2 are headless Codex sessions (gpt-6.1-terra, xhigh) on branches `codex-x1` and `codex-x2`. If Codex reaches its usage limit, velaC1x and velaC2x (Claude Sonnet 5.6, high) stand in on the same branches. Each row needs explicit dispatch and starts from the latest accepted `main`. An implementer has at most one active row.

## Order

| Step | Owner | After | Result |
|---|---|---|---|
| L1.0 | X1 | Approved design | An output problem after a clean finish is a definite failure with a fixed reason. |
| L1.1 | X2 | Approved design | The workflow format accepts, validates and round-trips loops. Such a workflow cannot start yet. |
| L1.2 | X1 | L1.0, L1.1 | Vela captures and checks a `final_line` output. |
| L1.3 | X2 | L1.1 | Pure expansion and round-aware references. |
| L1.4 | X1 | L1.2, L1.3 | A run stores its expansion, and every storage reader uses it. |
| L1.5 | X1 | L1.4 | The engine runs rounds, pauses at the limit, continues, resumes and reruns. |
| L1.6 | X1 | L1.5 | App previews, launch, controls, run detail and the limit notification. Loops can start from the app. |
| L2.1 | X2 | L1.3 | Edit loops in the workflow editor and YAML. |
| L2.2 | X2 | L1.6, L2.1 | Run dialog, monitor and history show rounds and the limit decision. Guide and example. |
| L3.1 | X1 | L1.6 | Offline acceptance of the example through the app layer, and a 100-step measurement. |
| L3.2 | X1 | L2.2, L3.1 | Integrated checks, then a capped live run that the user authorizes separately. |

L1.0 and L1.1 run in parallel. L1.2 and L1.3 can overlap once L1.1 is accepted. L2.1 runs beside L1.4 and L1.5. L3.1 runs beside L2.2.

## Rules for every step

- Offline only, with fake CLIs and temporary data. No GUI unless the row says so. No live provider turns before L3.2.
- A file without `loops` keeps its YAML, snapshot JSON, review digest and decision digests byte for byte. Each step that adds a field proves it.
- Never put compared values, verdict text that failed the check, prompts or file contents into errors, logs, events or stored reasons.
- Run the package tests without CGO, a race run on the new tests, vet, gofmt and `git diff --check`. Frontend rows add typecheck, tests and build.
- Stage only. Report the base, tree hash, files, results and a map from each case below to its test.

## Steps

### L1.0 Output failures

Files: `internal/artifacts/store_darwin.go`, `internal/engine/scheduler_darwin.go`, `AttemptReason` in `internal/storage/runs_darwin.go`, their tests.

1. A typed error for an output that is missing, empty, truncated, too large or unchanged. Read, write, rename and root errors are not of this type.
2. The engine treats this type as definite only when the attempt ended cleanly. Failed cleanup, a log failure, a failed workspace scan, a timeout and a cancellation keep their current result.
3. Store one short fixed reason for each kind. No path, output text or filename.

Cases: each kind; each uncertain exception; retry and linked rerun work after a definite output failure; no artifact is published for it; the workspace fingerprint is the one after the attempt; old runs load unchanged.

### L1.1 Format and validation

Files: `internal/workflow` (`definition.go`, `validate.go`, `references.go`, `conditions.go`, `yaml_types.go`, freeze), the advice list in `internal/app/workflows_darwin.go`, `safeBackendReason.ts`, regenerated bindings only if exported types change them.

1. Add `loops`, the output source `final_line` with `values`, and the `previous.X.outputs.Y.content` reference.
2. Enforce every rule in the design: consecutive existing steps, 2 to 10 rounds, at most 100 expanded steps, no overlap, a required timeout, the verdict on the last step, allowed approvals, required outputs for references inside the loop, unique loop IDs.
3. Reject generated types and markers in user YAML and in structured definitions.
4. `Freeze` refuses a definition with loops until L1.4 replaces that refusal, so an intermediate `main` cannot start one.

Cases: each rule has a passing and a failing example; aliases, nulls, duplicate and unknown keys; `previous` outside a loop, for a step of another loop, as `path` and as evidence; disabled first, middle and last steps; a gate on the first step and on another step; canonical output of existing samples unchanged.

### L1.2 Verdict capture

Files: `internal/artifacts/store_darwin.go`, `internal/engine/scheduler_darwin.go`, reasons as in L1.0.

1. Read the final response for an agent and stdout for a command. Take the last nonblank line, trim it, and require an exact member of `values`. Store the trimmed value.
2. Refuse truncated text. A missing or unknown line is a definite failure from L1.0 with its own reason, and the rejected line appears nowhere.

Cases: trailing blank lines, CRLF, Unicode spaces, value inside a longer line, different case, code fence as the last line, both step kinds, truncation, retry after a bad verdict.

### L1.3 Expansion

Files: `internal/workflow` only: a new `loops.go`, references and resolution.

1. A pure `Expand` returns the expanded definition with, for each step, its source ID, loop, round and count of generated conditions, plus the limit records. It is deterministic. Round 1 keeps its IDs. Later IDs are legal, and a collision is refused.
2. Each later step tests all earlier verdicts in order, then the user's `when`. The limit record tests all of them. Copy the approvals that target the first step.
3. Rewrite in-loop and `previous` references per round. Resolve references after the loop to the last round whose verdict step ran, from step states passed in by the caller. Prompts, arguments, conditions and evidence share this code.
4. The expanded form validates through its own checked path. The user path still rejects generated markers. Compute empty-output warnings from the source definition.

Cases: 2, 3 and 10 rounds; pass in round 1, 2 and never; round 3 stays skipped when round 1 passed and round 2 was skipped; a step skipped by its own `when` in the final round reads as empty; two loops in sequence with a reference from the second to the first; a loop at the start and at the end; the 100-step edge.

### L1.4 Storage

Files: `internal/storage`, `Freeze` and `Frozen` in `internal/workflow`. X1 owns the migration number.

1. Store the expansion in `Frozen`, omitted when empty. One loader serves `LoadRunSnapshot`, `conditionDefinition`, `LoadRunDetail` and the decision digest. Remove the refusal from L1.1.
2. Bind the expansion into the digest for runs that have one. Raise the database version so v1.2.0 refuses the database clearly.
3. Accept a limit record that is pending, skipped by its condition, or completed without attempts and backed by a continue event. Refuse every other combination.
4. Add the transactional continue action described in the design. Skip and rerun refuse the record as a target. Linked rerun copies a completed record with its proof.

Cases: reopen after every transition; tampered expansion, digest or record; continue when stale, running, uncertain, or after a passed verdict; two continues at once; continue against cancel; loop at the end; a second linked rerun; a v1.2.0 database with open approvals and trusted reviews.

### L1.5 Engine

Files: `internal/engine`.

1. Dispatch from the stored expansion. Look up prompts and policies by source ID and executables by the row for each generated ID.
2. Pause on the limit record. Ordinary resume there is refused with a typed reason. After continue, the normal resume path runs.
3. Each approval copy is opened, checked and expires on its own. Retry stays unavailable for protected steps in every round.
4. Restore, recover, retry and rerun accept rounds and the record. Forecast covers later rounds as undecided.

Cases: attempt counts by marker files for pass in round 1, 2 and never; crash and reopen between any two steps; pause and cancel at each boundary, including just before the record; an approval rejected, expired or made stale in round 2; a hand edit during the limit pause; timeout and definite failure in round 2; a rerun from inside each round with and without an approval before the loop.

### L1.6 App

Files: `internal/app`, `internal/desktop/notifications.go`, native confirmation text in `cmd/desktop/main.go`, regenerated bindings, typed fixtures.

1. New runs and **Run again** expand. Every other plan uses the stored expansion.
2. The preview reports rounds, the most agent attempts, the longest time, the approval in each round, and loop steps left unprotected. The native confirmation repeats the last two.
3. Run detail exposes source ID, loop, round and whether a skip came from a passed round. Add the continue action with a preview bound to the sequence.
4. Notify once when a run pauses at the limit. An ordinary pause stays silent.

Cases: preview and dispatch agree for every round; executable changed between rounds; the limit notification after reopen; export and history of a looped run; refused actions give fixed reasons.

### L2.1 Authoring

Files: `frontend/src/features/workflows`, reference choices in `internal/app/references_darwin.go`.

1. A **Repeat steps** section picks the first and last step, the verdict and the rounds. It offers to add a verdict output to the last step.
2. The variable menu offers `previous` references only where they are valid. Reordering or deleting a loop's boundary step keeps the draft and shows what to fix.
3. YAML and panel edits keep each other's work, as conditions do today. Label controls and support the keyboard.

### L2.2 Running and history

Files: `frontend/src/features/workflows/RunDialog.tsx`, `frontend/src/features/monitor`, history, `docs/workflow.md`, `docs/examples/loops.yaml`, smoke case in `cmd/desktop`.

1. Show steps grouped by round. Say that later rounds were not needed when a round passed.
2. At the limit, show the last verdict's report with **Continue with last result** and **Cancel run**. Warn that hand edits prevent continuing.
3. Verify the preview, a passed loop and a run paused at the limit in the native WebView with temporary data.

### L3.1 and L3.2 Acceptance

1. Run the published example with fake CLIs: pass in round 1, pass in round 2, limit then continue, limit then cancel. Check history, export, notifications and a reopen in each.
2. Record time per step boundary and memory for a 100-step run beside a 10-step run. Report the numbers before deciding on any optimization.
3. Repeat the full CI commands on the merged tree. Ask the user for a live budget, then follow the [live policy](../testing.md#live-agent-turns) with isolated data. Record evidence and gaps before a release decision.
