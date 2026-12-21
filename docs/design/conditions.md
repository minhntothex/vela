# Conditions (v1.2.0 design note)

[Roadmap](../../backlogs/roadmap.md#v120) · [Backlog item](../../backlogs/dependency-graphs.md#conditions) · [Workflow format](../workflow.md)

Status: proposal for review. Nothing here is built.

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
- A step skipped by `when` has no outputs. See the open questions for how later steps may refer to them.
- An approval whose target was skipped is skipped too, since there is nothing to protect. An approval may also have its own `when`. When it is false the approval is skipped and its target runs without a gate. That weakens a protection on purpose, so Run preview must list each approval that can be skipped this way, and the monitor shows the skip reason. Validation keeps today's rule that an enabled target needs an approval step.
- Replay, checkpoints and linked rerun: the decision is stored with the step. A linked rerun from step N re-evaluates the conditions of steps from N onward against the saved outputs of earlier steps, and records the new decision. Steps before N keep theirs.
- A condition that cannot be read (a producer failed or was cancelled) cannot happen in normal order because the run has already stopped. If it does, the run fails with a clear reason instead of guessing.

## Open questions for the user

1. **Later steps that use a skipped step's output.** Option A: the reference resolves to empty text and Validate shows a note that it may be empty. Option B: Validate rejects the reference unless the consumer has a `when` that makes it safe. A is simpler and matches how people write prompts; B is stricter. Recommendation: A.
2. **Where do you set it?** A "Run only when" section in the step panel with a reference picker (from the Insert variable menu), a test and a value. YAML edit works from v1.1.0. Recommendation: both, since the YAML view already exists.
3. **Should a skipped step count as "completed" for the run's final status?** Recommendation: yes, a run with only skipped and completed steps is completed.

## Proposed steps once approved

| Step | Owner | Work |
|---|---|---|
| C1.1 | X1 | Definition, parser, Validate (references, tests, approval rules), scheduler evaluation, stored decision, replay and rerun behaviour, tests. |
| C1.2 | X2 | Step panel section, monitor display of the skip reason, workflow doc and example update, tests. After C1.1. |
| C1.3 | X1 | One live run with a Claude profile on `claude-haiku-5-5`: `intake` skipped without a ticket and run with one, at most 3 turns. After C1.2. |

## Out of scope

Branching to different paths, `or` and `not` logic, comparisons of numbers, conditions on a step's failure, parallel steps, loops.
