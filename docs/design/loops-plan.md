# Bounded loops delivery plan

[Approved behavior](loops.md) · [Team workflow](../../AGENTS.md) · [Testing](../testing.md)

The code base is v1.2.0 at `c7bfd22`. veloC0x plans, reviews and integrates. velaC0 advises. X1 and X2 are headless Codex sessions (gpt-6.1-terra, xhigh) on branches `codex-x1` and `codex-x2`. If Codex reaches its usage limit, velaC1x and velaC2x (Claude Sonnet 5.6, high) stand in on the same branches. Each row needs explicit dispatch and starts from the latest accepted `main`. An implementer has at most one active row.

## Order

| Step | Owner | After | Result |
|---|---|---|---|
| L1.0 | X1 | Approved design | An output problem after a clean finish is a definite failure with a fixed reason. |
| L1.1 | X2 | Approved design | The workflow format accepts, validates and round-trips loops. Such a workflow cannot start yet. |
| L1.1r | X2 | L1.1 | The stop rule accepts `not_equals`. An approval cannot target a loop step. |
| L1.2 | X1 | L1.0, L1.1 | Vela captures and checks a `final_line` output. |
| L1.2c | X1 | L1.2 | Declared command output may use the 1 MiB that the artifact store accepts. |
| L1.3 | X2 | L1.1r | Pure expansion and round-aware references. |
| L1.4 | X1 | L1.2, L1.3 | A run stores its expansion, and every storage reader uses it. |
| L1.5 | X1 | L1.4 | The engine runs rounds, pauses at the limit, continues, resumes and reruns. |
| L1.6 | X1 | L1.5 | App previews, launch, controls, run detail and the limit notification. Loops can start from the app. |
| W1.0 | X2 | L1.3 | A profile option lets Claude edit workspace files without asking. |
| L2.1 | X2 | L1.3, W1.0 | Edit loops in the workflow editor and YAML. |
| L2.2a | X2 | L2.1 | Guide, example workflow and review prompt. |
| L2.2 | X2 | L1.6, L2.2a | Run dialog, monitor and history show rounds and the limit decision. |
| L3.1 | X1 | L1.6 | Offline acceptance of the example through the app layer, and a 100-step measurement. |
| L3.2 | X1 | L2.2, L3.1 | Integrated checks, then a capped live run that the user authorizes separately. |

L1.2 runs beside L1.1r and L1.3. W1.0 and L2.1 run beside L1.4 and L1.5. L3.1 runs beside L2.2. W1.0 does not depend on loops and can be reviewed or dropped alone.

## Rules for every step

- Offline only, with fake CLIs and temporary data. No GUI unless the row says so. No live provider turns before L3.2.
- A file without `loops` keeps its YAML, snapshot JSON, review digest and decision digests byte for byte. Each step that adds a field proves it.
- Never put compared values, verdict text that failed the check, prompts or file contents into errors, logs, events or stored reasons.
- Run the package tests without CGO, a race run on the new tests, vet, gofmt and `git diff --check`. Frontend rows add typecheck, tests and build.
- Commit messages describe the change. They never name a step or an agent.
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

### L1.1r Stop rule and approvals

Files: as in L1.1.

1. `until` has exactly one of `equals` and `not_equals`. The value is listed in `values`, and at least one listed value ends the loop and at least one repeats it. Refuse duplicate values.
2. Refuse every enabled or disabled approval that targets a loop step, including the first. Remove approval copies from the 100-step count.
3. The verdict line may be `CHANGES`, `MINOR` or `PASS`, or any other listed text. Vela gives no value a fixed meaning.

Cases: both forms, neither, both at once, a null, an unlisted value, one listed value only; an approval before the loop for a step after it stays valid; the design's example parses and round-trips.

### L1.2 Verdict capture

Files: `internal/artifacts/store_darwin.go`, `internal/engine/scheduler_darwin.go`, reasons as in L1.0.

1. Read the final response for an agent and stdout for a command. Take the last nonblank line, trim it, and require an exact member of `values`. Store the trimmed value.
2. Refuse truncated text. A missing or unknown line is a definite failure from L1.0 with its own reason, and the rejected line appears nowhere.

Cases: trailing blank lines, CRLF, Unicode spaces, value inside a longer line, different case, code fence as the last line, both step kinds, truncation, retry after a bad verdict.

### L1.2c Capture limit

Files: `internal/executor/command_darwin.go`, its caller in `internal/engine/scheduler_darwin.go`.

1. A command step that declares a `stdout` or `final_line` output keeps up to the artifact store's limit. Other commands and stderr keep 64 KiB.
2. Truncation, redaction at the cut and the separate live log keep their behavior.

Cases: one byte under, at and over each limit; a secret across the cut; several commands at once with bounded memory; a 200 KiB diff reaches a later prompt unchanged.

### L1.3 Expansion

Files: `internal/workflow` only: a new `loops.go`, references and resolution.

1. A pure `Expand` returns the expanded definition with, for each step, its source ID, loop, round and count of generated conditions, plus the limit records. It is deterministic. Round 1 keeps its IDs. Later IDs are legal, and a collision is refused.
2. Each later step tests all earlier verdicts in order, then the user's `when`. The limit record tests all of them. A skipped round reads as empty and must never start another round, for `equals` and for `not_equals`.
3. Rewrite in-loop and `previous` references per round. Resolve references after the loop to the last round whose verdict step ran, from step states passed in by the caller. Prompts, arguments, conditions and evidence share this code.
4. The expanded form validates through its own checked path. The user path still rejects generated markers. Compute empty-output warnings from the source definition.

Cases: 2, 3 and 10 rounds; pass in round 1, 2 and never; round 3 stays skipped when round 1 passed and round 2 was skipped; a step skipped by its own `when` in the final round reads as empty; two loops in sequence with a reference from the second to the first; a loop at the start and at the end; the 100-step edge.

### L1.4 Storage

Files: `internal/storage`, `Freeze` and `Frozen` in `internal/workflow`. X1 owns the migration number.

1. Store the version, origins and digest of the expansion in `Frozen`, omitted when empty. One loader serves `LoadRunSnapshot`, `conditionDefinition`, `LoadRunDetail` and the decision digest. `Freeze` accepts an expanded definition and still refuses one with loops that is not expanded, so the app cannot start a loop before L1.6.
2. Bind the expansion into the digest for runs that have one. Raise the database version so v1.2.0 refuses the database clearly.
3. Accept a limit record that is pending, skipped by its condition, or completed without attempts and backed by a continue event. Refuse every other combination.
4. Add the transactional continue action described in the design. Skip and rerun refuse the record as a target. Linked rerun copies a completed record with its proof.

Cases: reopen after every transition; tampered expansion, digest or record; continue when stale, running, uncertain, or after a passed verdict; two continues at once; continue against cancel; loop at the end; a second linked rerun; a v1.2.0 database with open approvals and trusted reviews.

### L1.5 Engine

Files: `internal/engine`.

1. Dispatch from the stored expansion. Look up prompts and policies by source ID and executables by the row for each generated ID.
2. Pause on the limit record. Ordinary resume there is refused with a typed reason. An error while its conditions are read pauses the run and never marks the record failed, because storage refuses that. The continue action authorizes its caller and checks the workspace fingerprint like skip does, then calls storage. After it, the normal resume path runs.
3. Loops add no approvals. Approvals before and after a loop keep their checks, including evidence from the last round that ran.
4. Every reader that parses references itself uses `Producer`: evidence, the open-target check and the condition reader. Otherwise it reads round 1 after a loop. Manual skip looks up prompts by source ID.
5. Restore, recover, retry and rerun accept rounds and the record. Forecast covers later rounds as undecided.

Cases: attempt counts by marker files for pass in round 1, 2 and never; crash and reopen between any two steps; pause and cancel at each boundary, including just before the record; a hand edit during the limit pause; timeout and definite failure in round 2; a rerun from inside each round; an approval before the loop for a step outside it.

### L1.6 App

Files: `internal/app`, `internal/desktop/notifications.go`, native confirmation text in `cmd/desktop/main.go`, regenerated bindings, typed fixtures.

1. New runs and **Run again** expand the stored version of the workflow, never a definition built in memory. Every other plan uses the stored expansion. A run whose stored rounds do not match gives a fixed reason that the interface can show.
2. The preview reports rounds, the most agent attempts, the longest time and which steps edit files without asking. The native confirmation repeats the last one.
3. Run detail exposes source ID, loop, round and whether a skip came from a passed round. Add the continue action with a preview bound to the sequence.
4. Notify once when a run pauses at the limit. An ordinary pause stays silent.
5. The native confirmation has an 8192-byte limit and refuses a longer text. Show each loop step once with its rounds, not once per round, and keep every command and policy visible.

Cases: preview and dispatch agree for every round; executable changed between rounds; the limit notification after reopen; export and history of a looped run; refused actions give fixed reasons.

### W1.0 Claude edits without asking

The user accepted this risk on 2026-12-22: later command steps run code that nobody has looked at, with the user's account access and no sandbox. Codex workspace-write already works this way.

Files: `internal/adapters/claude`, profile storage, `internal/app` profile validation, preview and confirmation, the Agents screen.

1. A separate profile option, off by default, valid only for Claude Code with workspace-write. A missing field means off. A migration must not update `agent_profiles` rows, because that revokes every workflow review.
2. Vela still receives each request and answers it. With the option on, it allows an Edit or Write that passes the target check, before and after, without a question.
3. It still asks for the files listed in decision 6 of the design, compared without case. The step passes the prompt and context paths to the adapter. Editing those files also blocks resume or linked rerun, because they are part of the review.
4. Two corrections to the target check, with the option on or off. Refuse Edit and Write on a file with more than one hard link. Allow Write to create missing folders when the deepest existing parent is a real folder in the workspace and every remaining name passes the same checks.
5. Record each allowed edit in the attempt log with its tool and relative path. Never log content.
6. The row policy, the preview and the native confirmation say that edits will not be asked and that later command steps run the edited code with the user's account access.

Cases: allowed Edit, Write and Write in a new folder; every file that must still ask, in different case; refused absolute path, `..`, `.git` in any case, symlinked parent and leaf, hard link, a target swapped between checks, an unknown tool; the option off, on a read-only profile and on Codex; cancellation while a request is open; an old database keeps its reviews; changing the option forces a new review and the plan then shows the current option.

### L2.1 Authoring

Files: `frontend/src/features/workflows`, reference choices in `internal/app/references_darwin.go`.

1. A **Repeat steps** section picks the first and last step, the verdict and the rounds. It offers to add a verdict output to the last step.
2. The variable menu offers `previous` references only where they are valid. Reordering or deleting a loop's boundary step keeps the draft and shows what to fix.
3. YAML and panel edits keep each other's work, as conditions do today. Label controls and support the keyboard.

### L2.2a Guide and example

Files: `docs/workflow.md`, `docs/examples/loops.yaml`, `docs/examples/prompts/review.md`, their test.

1. The guide explains repeating steps, `final_line`, `previous`, what a skipped round means, the limit pause, and the known limits. It describes only what the code does.
2. The example is the one in the design. The review prompt has its own severity rules and ends with one verdict line.

Cases: the example parses, expands and freezes with its prompt file; its changes command shows staged, unstaged and new files, leaves the index unchanged and fails outside a repository.

### L2.2 Running and history

Files: `frontend/src/features/workflows/RunDialog.tsx`, `frontend/src/features/monitor`, history, smoke case in `cmd/desktop`.

1. Show steps grouped by round. Say that later rounds were not needed when a round passed.
2. At the limit, show the last verdict's report with **Continue with last result** and **Cancel run**. Warn that hand edits prevent continuing.
3. Verify the preview, a passed loop and a run paused at the limit in the native WebView with temporary data.

### L3.1 and L3.2 Acceptance

1. Run the published example with fake CLIs: `PASS` in round 1, `CHANGES` then `MINOR`, limit then continue, limit then cancel. Check that a file created by implement reaches the review prompt, that the step for minor findings and its test run only after `MINOR`, and that a failing final test stops the run. Check history, export, notifications and a reopen in each.
2. Record time per step boundary and memory for a 100-step run beside a 10-step run. Report the numbers before deciding on any optimization.
3. Repeat the full CI commands on the merged tree. Ask the user for a live budget, then follow the [live policy](../testing.md#live-agent-turns) with isolated data. Record evidence and gaps before a release decision.
