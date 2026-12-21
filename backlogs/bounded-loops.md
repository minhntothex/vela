# Bounded loops and sub-workflows

[Backlog](README.md)

Bounded review and fix loops, and reusable sub-workflows.

## Review and fix rounds

Repeat an implement step and a review step until the reviewer reports no blocking findings or a limit is reached. The exit condition must come from a validated output field, not from free text. Limits cover rounds, time and cost. Without loops, V1 needs a fixed copy of the steps or a linked rerun. See [Team workflow parity](team-workflow-parity.md).

**First question:** What limits prevent runaway attempts, cost, or recursion?
