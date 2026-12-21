# Team workflow parity

[Backlog](README.md)

Run a multi-role team chain in Vela: intake, analyze, plan, implement and review, with review and fix rounds and human confirmation before commits. A real project already runs this chain with live agents that message each other. This page maps each need to the item that owns it. It adds no scope of its own.

## What each need depends on

- Steps that edit code, run tests, load skills or read a tracker: [Agent capability profiles](agent-capability-profiles.md). Nothing else in this list works without it.
- Repeat implement and review until the reviewer has no blocking findings: [Bounded loops](bounded-loops.md).
- Skip intake without a ticket, or ask for approval only when unexpected local changes exist: [Dependency graphs](dependency-graphs.md).
- Implementer and reviewer settle disagreements: [Multi-agent review](multi-agent-review.md).
- The implementer remembers its work between rounds: [Session continuity](session-continuity.md).
- An agent asks the user a question mid-step: [Agent questions](agent-questions.md).
- A branch or worktree per run, and a commit or push only after an approval bound to the exact diff: [Git and PR integrations](git-and-pr-integrations.md).
- Prompt authoring for long chains: [Insert variable menu](insert-variable-menu.md).

## Already possible

A scan command, an approval with evidence, a branch command, role-specific profiles, artifact hand-off between steps, and a linked rerun from any step.

## Out of scope

A coordinator agent that chooses the order, a chief role that messages other agents, and agent addresses. Vela keeps a fixed, auditable workflow and treats the user as the chief.

## Reference

[Orca](https://github.com/stablyai/orca) runs a live fleet with an agent coordinator. Its permission levels, line notes on diffs, triggers and CLI output formats informed the items above. Its full-access default is the behavior to avoid.

**First question:** Which of these needs would make a real team chain usable first? The capability profiles come before the others.
