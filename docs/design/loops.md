# Bounded loops (v1.3.0 design note)

[Roadmap](../../backlogs/roadmap.md#v130) · [Backlog item](../../backlogs/bounded-loops.md) · [Conditions](conditions.md) · [Workflow format](../workflow.md)

Draft. velaC0 has not reviewed it. The decisions below need the user's approval, then a step plan, before any implementation.

## Goal

Repeat implement, test and review until the reviewer passes the work or a limit is reached. Today this needs a hand-made copy of the steps or a linked rerun.

## Proposal

A workflow may list `loops`. Each loop names consecutive steps that already exist in `steps`.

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
    until: { ref: steps.review.outputs.verdict.content, equals: PASS }
    max_rounds: 3
```

- `steps` stays a flat list. A file without `loops` keeps its canonical form.
- `max_rounds` is required, from 2 to 10. An expanded run has at most 100 steps. Loops cannot nest or overlap.
- `final_line` is a new output source for agents and commands: the last nonblank line, trimmed. It must equal one of `values`, or the step fails.
- `until` only supports `equals` on a required `final_line` output inside the loop. Its value must be listed in `values`. The step that produces it cannot be disabled or have `when`.
- Inside a loop, `steps.X` means this round when X is earlier in the loop. `previous.X` means the round before and is empty text in round 1. After the loop, `steps.X` means the last round that ran. If X was skipped in that round, the text is empty, never an older round's value.

## How it runs

Vela expands the loop when the run is created. Three rounds of three steps become nine step records. Each step in a later round carries generated conditions that no earlier round passed, using the mechanism released in v1.2.0.

- **Frozen expansion.** Store the expanded definition in the run snapshot. Both snapshot readers use it, and a linked rerun copies it. A later Vela version must not expand an old run differently.
- **Identity.** Generated IDs must be legal identifiers, because parsing and condition evaluation validate them. Refuse a workflow whose own IDs collide. Look up prompts, reviewed executables and policies by the original ID.
- **Generated conditions** must be distinguishable from the user's own `when`. Compute the empty-output warnings from the source definition.
- **Limit record.** Expansion adds a record after the last round. It is skipped when a round passed. Otherwise the run pauses there. Continuing is a separate atomic action that completes this record, not an ordinary Resume. An ordinary pause just before the record must not count as a decision. Restore and linked rerun must accept a completed record with no attempts. The action must also finish a run whose loop is last.
- **Bad verdict.** A missing or unknown verdict must be recorded as a definite failure. An output error today marks the attempt uncertain, which blocks both retry and linked rerun.

## What the current code does with approvals

Read in `approval_darwin.go`, `recovery_darwin.go` and `scheduler_darwin.go`:

- Protection matches the approval's target ID exactly. An expanded round 2 has another ID, so without new code it would run unprotected, and retry would become available.
- An approval is bound to the workspace as it was when approved. Round 1 edits files, so checking the same approval in round 2 would always refuse it. Approvals also expire.

One approval for all rounds is therefore a new and weaker rule. Later rounds would check that the approval was granted for this loop and definition, and that the workspace still equals the last state Vela recorded. They would not check that a person saw the current files.

## Decisions for the user

1. **When does a loop stop?** Proposed: only on the exact last line above. A wrong last line stops the run with a clear reason, and the step can be retried unless an approval protects it.
2. **What happens at the limit?** Proposed: pause and ask to continue with the last result or cancel. The alternative is to fail the run. Vela refuses to continue a run if files were edited by hand while it was paused.
3. **What does an approval before the loop cover?** Proposed: all rounds, under the weaker rule above. Expiry applies to starting round 1 only. The preview and approval state the number of rounds. The alternative is a new approval each round, which is safer but needs someone present. Approvals inside the loop, or targeting any step but its first, are refused in v1.3.0.
4. **What is limited?** Proposed: rounds, plus a required timeout on every loop step, since the default timeout can be unset. The preview shows the longest possible time. The alternative is a separate total time limit, which needs its own accounting and pause rule. Cost waits for [usage analytics](../../backlogs/usage-analytics.md).

## Known limits

- When an earlier approval is not adjacent to the chosen step, a linked rerun is refused. With an approval before the loop, only round 1 can be rerun.
- Each round starts a new agent session and knows only the text it is given. See [Session continuity](../../backlogs/session-continuity.md).
- Only the previous round's report is offered, because reports can fill the prompt limit.
- History, export, notifications and retention need tests with repeated steps and the limit record.

## Out of scope

Nested loops, sub-workflows, parallel steps, adding rounds to a running loop, cost limits, and stopping early because two rounds gave the same result.
