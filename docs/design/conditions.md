# Conditions (v1.2.0 design note)

[Roadmap](../../backlogs/roadmap.md#v120) · [Backlog item](../../backlogs/dependency-graphs.md#conditions) · [Workflow format](../workflow.md)

The user approved the three product decisions on 2026-12-22. Implementation is tracked in the [delivery plan](conditions-plan.md).

## Goal

Run or skip a step based on a run input or an earlier output. Two cases from real use:

- Run `intake` only when a ticket ID was supplied.
- Ask for approval only when the `scan` step found local changes.

This is skipping, not branching. A workflow still runs top to bottom. Loops are a separate note (v1.3.0).

## Proposal

A step may have a `when` list. The step runs only when every entry holds. Each entry names a reference and one test.

```yaml
- id: intake
  type: agent
  when:
    - ref: inputs.ticket
      test: present
- id: approve_changes
  type: approval
  target: branch
  when:
    - ref: steps.scan.outputs.changes.content
      test: not_equals
      value: ""
```

Tests: `present`, `absent`, `equals`, `not_equals`, `contains`. `present` means non-empty after trimming. There are no expressions, no `or` and no nesting. A step that needs `or` is two steps or a `scan` step that prints one answer.

References use the same syntax and validation as templates today, so the Insert variable menu can offer them. An entry may only refer to run inputs, project context names (content only) or outputs of an earlier enabled step. A `file` reference cannot be a condition.

## What the engine does

- The scheduler evaluates `when` just before it would start the step, on the frozen inputs and the saved outputs. A false result records the existing `skipped` status with a short reason, for example `inputs.ticket is empty`. The reason and the values compared (redacted, 200 bytes at most) are stored on the step record and shown in the monitor.
- Disabled steps stay as they are. `disabled: true` is a static skip. `when` is a dynamic one.
- A step skipped by `when` has no outputs. Later references to its declared text content resolve to empty text. Validation warns the consumer.
- An approval whose target was skipped is skipped too, since there is nothing to protect. An approval may also have its own `when`. When it is false the approval is skipped and its target runs without a gate. That weakens a protection on purpose, so Run preview must list each approval that can be skipped this way, and the monitor shows the skip reason. Validation keeps today's rule that an enabled target needs an approval step.
- Replay, checkpoints and linked rerun: the decision is stored with the step. A linked rerun from step N re-evaluates the conditions of steps from N onward against the saved outputs of earlier steps, and records the new decision. Steps before N keep theirs.
- A condition that cannot be read (a producer failed or was cancelled) cannot happen in normal order because the run has already stopped. If it does, the run fails with a clear reason instead of guessing.

## Approved decisions

1. Text references to an output skipped by a condition resolve to empty text. Validate shows a nonblocking warning. Evidence, paths, missing artifacts and failed producers retain their existing checks.
2. Support both the step panel and the YAML view.
3. Runs with only completed and skipped steps finish as completed. Preserve each step's actual status and reason.

## Out of scope

Branching to different paths, `or` and `not` logic, comparisons of numbers, conditions on a step's failure, parallel steps, loops.
