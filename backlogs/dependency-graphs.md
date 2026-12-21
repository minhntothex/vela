# Dependency graphs and parallel steps

[Backlog](README.md)

Dependency graphs, conditions, parallel steps, and transforms.

## Conditions

Run or skip a step based on an input or an earlier output. Two cases from real use: run intake only when a ticket ID is supplied, and ask for approval only when a scan finds unexpected local changes. V1 approvals always appear, and a workflow cannot branch.

**First question:** How should dependencies, failures, and resource ownership affect scheduling?
