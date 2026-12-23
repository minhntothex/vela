# Bounded loops (v1.3.0 design note)

[Roadmap](../../backlogs/roadmap.md#v130) · [Backlog item](../../backlogs/bounded-loops.md) · [Conditions](conditions.md) · [Workflow format](../workflow.md)

The user approved this revision on 2026-12-22. It replaces the version approved earlier that day. Implementation is tracked in the [delivery plan](loops-plan.md).

## Goal

Repeat implement, test and review until no serious finding is open or a limit is reached. Then fix the smaller findings once.

## Decisions

1. **When does a loop stop?** When the last line of the last step meets the loop's rule. The example uses three values. `CHANGES` means that a Critical or Required finding is open, and the loop repeats. `MINOR` means that only Consider or Optional findings are open. `PASS` means none of these. Nit and FYI never count. Any other last line stops the run with a clear reason, and a person can retry that step.
2. **What happens to minor findings?** After `MINOR`, one more agent step fixes each finding or declines it with a reason. Tests follow. There is no second review, so the user should read the diff.
3. **What happens at the round limit?** The run pauses, sends a notification, and asks whether to continue with the last result or cancel. If the user continues, the step for minor findings is skipped, because the verdict is still `CHANGES`. If files were edited by hand during the pause, Vela refuses both continue and linked rerun, as it does today.
4. **What approves the loop?** Pressing Run on the reviewed workflow. v1.3.0 refuses an approval step inside a loop or one that targets a loop step. Approvals for other steps work as today.
5. **What is limited?** The number of rounds, from 2 to 10, plus a required timeout on every loop step. The example uses 5 rounds. The preview shows the longest total, excluding pauses and manual retries. A step that times out cannot be resumed, retried or rerun from the middle, because Vela cannot know what it left behind. Cost waits for [usage analytics](../../backlogs/usage-analytics.md).
6. **May Claude edit without asking each time?** Only when a new option in its workspace-write profile is on. It is off by default, and existing profiles keep asking. Vela still asks for files that affect more than this run: any path with a part that starts with a dot, `AGENTS.md`, `CLAUDE.md`, `AGENTS.override.md`, `CLAUDE.local.md`, the workflow's prompt files and the project's context files. Writes outside the workspace and into `.git` stay refused, including through links. Later command steps run the edited code with the user's account access and no sandbox, so the preview and the native confirmation must say that. This is a separate step with its own review.

Tests always follow an agent step that edits files, in the loop and after it. This is a rule of the example and the guide. Vela cannot tell what a command step is for, so it does not check it.

## Workflow format

```yaml
steps:
  - id: plan
    # ...
  - id: implement
    type: agent
    agent: codex
    timeout: 30m
    prompt: |
      Implement this plan. Fix every open Critical and Required finding from the
      previous review, if there is one. Leave smaller findings for later.
      Plan: {{ steps.plan.outputs.plan.content }}
      Previous review: {{ previous.review.outputs.report.content }}
  - id: test
    type: command
    executable: go
    args: [test, ./...]
    timeout: 10m
    accepted_exit_codes: [0, 1] # Let the reviewer see failing tests.
    outputs:
      results: { source: stdout, filename: tests.txt, required: true }
  - id: changes
    type: command
    executable: sh
    args:
      - -c
      - |
        # A copy of the index shows new files without changing yours.
        index=$(mktemp "${TMPDIR:-/tmp}/vela-index.XXXXXX") || exit 1
        cp "$(git rev-parse --git-path index)" "$index" || { rm -f "$index"; exit 1; }
        export GIT_INDEX_FILE="$index"
        git add -N . && echo Changes: && git status --short && git diff HEAD
        result=$?; rm -f "$index"; exit $result
    timeout: 1m
    outputs:
      diff: { source: stdout, filename: changes.diff, required: true }
  - id: review
    type: agent
    agent: claude
    timeout: 15m
    prompt_file: prompts/review.md # Reads the plan, test results, diff and previous review.
    outputs:
      report: { source: final_response, filename: review.md, required: true }
      verdict: { source: final_line, filename: verdict.txt, required: true, values: [CHANGES, MINOR, PASS] }
  - id: polish
    type: agent
    agent: codex
    when: [{ ref: steps.review.outputs.verdict.content, test: equals, value: MINOR }]
    timeout: 15m
    prompt: |
      Fix each Consider and Optional finding, or decline it with a reason.
      {{ steps.review.outputs.report.content }}
    outputs:
      answers: { source: final_response, filename: polish.md, required: true }
  - id: final_test
    type: command
    executable: go
    args: [test, ./...]
    when: [{ ref: steps.review.outputs.verdict.content, test: equals, value: MINOR }]
    timeout: 15m

loops:
  - id: fix_rounds
    first: implement
    last: review
    until: { output: verdict, not_equals: CHANGES }
    max_rounds: 5
```

The review prompt must treat a failing test as Required and end with one line that holds only the verdict. With these timeouts the loop takes at most 280 minutes, and the two steps after it add at most 30.

- `steps` stays a flat list. A file without `loops` keeps its canonical form.
- `max_rounds` is required. An expanded run has at most 100 steps. Loops cannot nest or overlap.
- `final_line` is a new output source for agents and commands: the last nonblank line, trimmed before it is stored. It must equal one of `values`. It is never taken from truncated text.
- `until` names a required `final_line` output of the loop's last step and has exactly one of `equals` or `not_equals`. Its value must be listed in `values`. That step cannot be disabled or have `when`. At least one listed value must end the loop and at least one must repeat it.
- Inside a loop, `steps.X` means this round when X is earlier in the loop. `previous.X` means the round before and is empty in round 1. It is allowed only inside the loop, for the content of that loop's enabled steps, in prompts, arguments and `when`. It is never evidence.
- After the loop, `steps.X` means the last round whose verdict step ran. If X was skipped in that round, the text is empty, never an older round's value.
- References to loop outputs from inside the loop require outputs marked `required`.

## Expansion

Vela expands the loop when the run is created. Three rounds of three steps become nine step records, plus one limit record.

- **Storage.** The frozen run data stores the expansion's format version, the origin of each step, and a digest of the expanded steps. A linked rerun copies them. Loading a run rebuilds the steps from the reviewed definition and compares all three. A difference, also after a later change to the expansion code, makes the run unavailable with a clear reason. One loader serves every reader that needs a run's steps: the run snapshot, the checkpoint and transitions, run detail, and the decision digest. The decision digest binds the expansion. Runs without one keep their old digest.
- **Planning.** Only a new run or **Run again** expands the workflow. Resume, retry, rerun and approval plan from the stored expansion. Today `planFrom` reads the catalog definition, which would give wrong rows and refuse later rounds.
- **Identity.** Round 1 keeps the original IDs. Round N of `test` is `test-rN`, and the limit record of `fix_rounds` is `fix_rounds-limit`. A collision with a user's ID is refused when the workflow is saved. Prompts and policies are looked up by the original ID.
- **Conditions.** A step in round N first tests that every earlier round failed the stop rule, in order, then the user's own `when`. A skipped round reads as empty, which must never start another round. Generated and user conditions are recorded so that the monitor can tell them apart.
- **References** are resolved in `internal/workflow`, so the engine, monitor and preview agree on the round. Evidence and the check that allows a manual skip follow the same rule.

## The limit record

- It is skipped when a round passed. Otherwise the run pauses on it.
- **Continue past limit** is a separate action modeled on `SkipStep`. In one transaction it checks the sequence, the paused state, the cursor, that no attempt is uncertain and that no recorded verdict passed. It completes the record and leaves the run paused, or completed if the loop was last. The normal resume then does the rest.
- Ordinary Resume on the record is refused with a reason. Existing Skip must refuse it, because a skipped record means that a round passed. A rerun cannot start on it.
- Restore, checkpoint loading and linked rerun must accept a completed limit record with no attempts. The record can also be cancelled together with its run. Users cannot declare this type or its markers in YAML.
- Reaching the limit has its own notification and monitor state. Vela sends nothing for a paused run today.

## Fix first

These existing behaviors make loops fragile. They are useful fixes on their own.

- Any output error marks an attempt uncertain, which blocks resume, retry, skip and rerun. After a clean finish, a missing, empty, truncated, unchanged or invalid output should be a definite failure with a fixed reason. Read or write errors, failed cleanup and timeouts stay uncertain.
- A command that declares a `stdout` or `final_line` output keeps up to 1 MiB of it. More is refused, never cut silently. A diff against `HEAD` grows every round, and a retry gives the same result.
- One Codex request holds at most 256 KiB of encoded JSON, so a large diff may not fit a Codex prompt. The attempt is then uncertain and cannot be retried. The example gives the diff to Claude, which has no such limit in Vela. A command argument near 1 MiB is refused by macOS. Since v1.4.3 Vela sends prompts up to 1 MiB, and a refused turn can be retried.
- An output file whose content did not change since dispatch is refused, because Vela cannot tell an identical report from one that was never written. Keep the refusal, make it a definite failure, and recommend `final_response` or `stdout` for reports in a loop.

## Compatibility

- New fields are omitted when empty. Otherwise the upgrade would revoke existing workflow reviews and open approvals.
- The database version goes up, so v1.2.0 stops with a clear error and not on an unknown YAML field.
- Measure a 100-step run before release. Each step reloads the checkpoint and checks each stored decision again.

## Known limits

- A linked rerun cannot cross an earlier approval. This rule does not change.
- Each round starts a new agent session and knows only the text it is given. See [Session continuity](../../backlogs/session-continuity.md).
- Only the previous round's report is offered, because reports can fill the prompt limit.
- Vela checks only the last line. It cannot tell whether the reviewer graded a finding correctly.

## Out of scope

Nested loops, sub-workflows, parallel steps, adding rounds to a running loop, cost limits, and stopping early because two rounds gave the same result.

## Limits of the review step in v1.3.0

- Vela cannot run a skill such as a code review skill in a Claude step. Copy its rules into the prompt file. Skills wait for [agent capability profiles](../../backlogs/agent-capability-profiles.md) in v1.4.0.
- A read-only Claude step has no tools. It sees only the text in its prompt, so the example passes it the diff, including new files that are not ignored.
