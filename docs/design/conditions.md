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
      value: "clean"
```

The example assumes a reviewed scan command whose required stdout is exactly `clean` or `changed` without a newline. Any other nonempty output keeps the approval. Empty required output fails the scan. Empty optional stdout creates no artifact, so consumers cannot treat it as a verified clean scan.

Tests: `present`, `absent`, `equals`, `not_equals`, `contains`. `present` means non-empty after trimming. There are no expressions, no `or` and no nesting. A step that needs `or` is two steps or a `scan` step that prints one answer.

References use the same syntax and validation as templates today, so the Insert variable menu can offer them. An entry may only refer to run inputs, project context names (content only) or outputs of an earlier enabled step. A `file` reference cannot be a condition.

## What the engine does

- Evaluate conditions before prompt resolution or evidence checks, including on resume. Record the reference, operator and outcome with a short reason. Never persist compared text in decisions, diagnostic logs or monitor messages.
- Disabled steps stay as they are. `disabled: true` is a static skip. `when` is a dynamic one.
- A step skipped by `when` has no outputs. Later references to its declared text content resolve to empty text. Validation warns the consumer.
- An approval must target a later enabled agent or command. A target may have zero or more gates. Skip a gate because of its target only when the target is provably ineligible at that point. Keep the gate if the answer needs a future output. Check the target again at dispatch.
- A gate's own condition may use inputs, project context and earlier command outputs. Direct agent output references are excluded from gate conditions. A reviewed command may still consume agent data. Inspect its inputs before trusting it to control a gate.
- Only a verified false result for the gate's own condition can exempt that gate for a running target. Each remaining gate needs fresh approval. Run preview lists all potential exemptions before confirmation. If all gates are exempt, the target can run without human approval. The monitor explains why.
- Keep existing rerun boundaries. Rewind adjacent gates and refuse to cross earlier approvals, including exempt ones. Manual retry and automatic retry stay unavailable for statically protected targets.
- Replay, checkpoints and linked rerun: the decision is stored with the step. A linked rerun from step N re-evaluates the conditions of steps from N onward against the saved outputs of earlier steps, and records the new decision. Steps before N keep theirs.
- A condition that cannot be read (a producer failed or was cancelled) cannot happen in normal order because the run has already stopped. If it does, the run fails with a clear reason instead of guessing.

## Approved decisions

1. Text references to an output skipped by a condition resolve to empty text. Validate shows a nonblocking warning. Evidence, paths, missing artifacts and failed producers retain their existing checks.
2. Support both the step panel and the YAML view.
3. Runs with only completed and skipped steps finish as completed. Preserve each step's actual status and reason.

## Out of scope

Branching to different paths, `or` and `not` logic, comparisons of numbers, conditions on a step's failure, parallel steps, loops.
