# Bounded loops (v1.3.0 design note)

[Roadmap](../../backlogs/roadmap.md#v130) · [Backlog item](../../backlogs/bounded-loops.md) · [Conditions](conditions.md) · [Workflow format](../workflow.md)

The user approved the four proposed decisions on 2026-12-22, after velaC0's review. Implementation is tracked in the [delivery plan](loops-plan.md).

## Goal

Repeat implement, test and review until the reviewer passes the work or a limit is reached. Today this needs a hand-made copy of the steps or a linked rerun.

## Approved decisions

1. **When does a loop stop?** only when the last line of the last step is exactly the agreed value, such as `PASS`. An unknown last line stops the run with a clear reason, and a person can retry that step. The alternative is to treat an unknown line as "not passed" and start another round, which needs less attention but can keep editing finished work.
2. **What happens at the round limit?** pause, send a notification, and ask whether to continue with the last result or cancel. The alternative is to fail the run. If files are edited by hand during the pause, Vela refuses both continue and linked rerun, as it does today.
3. **What does an approval before the loop cover?** one round. Vela asks again before each later round, with the same workspace, evidence and expiry checks as today. Someone who wants to approve once can point the approval at a small command step before the loop. The loop steps are then unprotected, and the preview must say so. The alternative is one approval for every round, which is a new and weaker rule: nobody has seen the files that later rounds act on.
4. **What is limited?** the number of rounds, plus a required timeout on every loop step, since the default timeout can be unset. The preview shows the longest total, excluding approval waits, pauses and manual retries. A step that times out cannot be resumed, retried or rerun from the middle, because Vela cannot know what it left behind. The alternative is a separate limit on total time. Cost waits for [usage analytics](../../backlogs/usage-analytics.md).

## Workflow format

```yaml
steps:
  - id: plan
    # ...
  - id: implement
    type: agent
    agent: claude
    timeout: 30m
    prompt: |
      Implement this plan. Fix every finding from the previous review, if there is one.
      Plan: {{ steps.plan.outputs.plan.content }}
      Previous review: {{ previous.review.outputs.report.content }}
  - id: test
    type: command
    executable: go
    args: [test, ./...]
    timeout: 10m
    accepted_exit_codes: [0, 1] # Let the reviewer see failing tests.
    # ...
  - id: review
    type: agent
    agent: claude
    timeout: 15m
    prompt: |
      Review the changes and test results. End with one line that says only PASS or CHANGES.
    outputs:
      report: { source: final_response, filename: review.md, required: true }
      verdict: { source: final_line, filename: verdict.txt, required: true, values: [PASS, CHANGES] }

loops:
  - id: fix_rounds
    first: implement
    last: review
    until: { output: verdict, equals: PASS }
    max_rounds: 3
```

- `steps` stays a flat list. A file without `loops` keeps its canonical form.
- `max_rounds` is required, from 2 to 10. An expanded run has at most 100 steps. Loops cannot nest or overlap.
- `final_line` is a new output source for agents and commands: the last nonblank line, trimmed before it is stored. It must equal one of `values`. It is never taken from truncated text.
- `until` names a required `final_line` output of the loop's last step, so nothing edits files after the verdict. That step cannot be disabled or have `when`. The value must be listed in `values`.
- Inside a loop, `steps.X` means this round when X is earlier in the loop. `previous.X` means the round before and is empty in round 1. It is allowed only inside the loop, for the content of that loop's steps, in prompts, arguments and `when`. It is never evidence.
- After the loop, `steps.X` means the last round whose verdict step ran. If X was skipped in that round, the text is empty, never an older round's value.
- References to loop outputs from inside the loop require outputs marked `required`. A missing optional output fails before an attempt starts, and such a failure cannot be retried.
- An approval may stand before the loop and target its first step. Other approvals inside a loop, or targeting another loop step, are refused in v1.3.0.

## Expansion

Vela expands the loop when the run is created. Three rounds of three steps become nine step records, plus one limit record and one copy of the approval for each later round.

- **Storage.** The expansion lives in the frozen run data, so a linked rerun copies it. One loader serves every reader that needs a run's steps: the run snapshot, the checkpoint and transitions, run detail, and the decision digest. The digest binds the expansion. Runs without one keep their old digest.
- **Planning.** Only a new run or **Run again** expands the workflow. Resume, retry, rerun and approval plan from the stored expansion. Today `planFrom` reads the catalog definition, which would give wrong rows and refuse later rounds.
- **Identity.** Round 1 keeps the original IDs. Later rounds get legal generated identifiers. A collision with a user's ID is refused. Prompts and policies are looked up by the original ID.
- **Conditions.** A step in round N first tests the verdict of every earlier round, in order, then the user's own `when`. Testing only the round before is wrong, because a skipped round reads as empty. Generated and user conditions are recorded so that the monitor can tell them apart.
- **Approval copies** need no condition of their own. The engine already skips an approval whose target cannot run.
- **References** are resolved in `internal/workflow`, so the engine, monitor and preview agree on the round. Evidence and the check that allows a manual skip follow the same rule.

## The limit record

- It is skipped when a round passed. Otherwise the run pauses on it.
- **Continue past limit** is a separate action modeled on `SkipStep`. In one transaction it checks the sequence, the paused state, the cursor, that no attempt is uncertain and that no recorded verdict passed. It completes the record and leaves the run paused, or completed if the loop was last. The normal resume then does the rest.
- Ordinary Resume on the record is refused with a reason. Existing Skip must refuse it, because a skipped record means that a round passed. A rerun cannot start on it.
- Restore, checkpoint loading and linked rerun must accept a completed limit record with no attempts. Users cannot declare this type or its markers in YAML.
- Reaching the limit has its own notification and monitor state. Vela sends nothing for a paused run today.

## Fix first

These existing behaviors make loops fragile. They are useful fixes on their own.

- Any output error marks an attempt uncertain, which blocks resume, retry, skip and rerun. After a clean finish, a missing, empty, truncated, unchanged or invalid output should be a definite failure with a fixed reason. Read or write errors, failed cleanup and timeouts stay uncertain.
- Command output over 64 KiB is refused as an artifact. Failing test suites can exceed it, so the guide must recommend a short test report.
- An output file whose content did not change since dispatch is refused, because Vela cannot tell an identical report from one that was never written. Keep the refusal, make it a definite failure, and recommend `final_response` or `stdout` for reports in a loop.

## Compatibility

- New fields are omitted when empty. Otherwise the upgrade would revoke existing workflow reviews and open approvals.
- The database version goes up, so v1.2.0 stops with a clear error and not on an unknown YAML field.
- Measure a 100-step run before release. Each step reloads the checkpoint and checks each stored decision again.

## Known limits

- A linked rerun cannot cross an earlier approval, so with an approval before the loop only its first step in round 1 can be a starting point.
- Each round starts a new agent session and knows only the text it is given. See [Session continuity](../../backlogs/session-continuity.md).
- Only the previous round's report is offered, because reports can fill the prompt limit.
- A reviewer can still say `PASS` wrongly. A command as the last step is stricter.

## Out of scope

Nested loops, sub-workflows, parallel steps, adding rounds to a running loop, cost limits, and stopping early because two rounds gave the same result.
