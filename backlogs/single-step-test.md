# Single step test

[Backlog](README.md)

Run one step alone with sample inputs, to try a prompt or command without running the whole workflow. Today a new run starts at the first step. A linked rerun can start at a later step, but it needs an earlier run and continues to the end. The closest option is a separate workflow with one step.

## Scope

- **Start.** Choose **Test step** on an agent or command step of a saved workflow. An approval step has nothing to test.
- **Sample inputs.** Enter a value for each workflow input and earlier output that the step refers to, or copy an output from an earlier run. Vela checks the values as it does in a run, and marks them as samples.
- **Same limits.** The step keeps its profile's permissions, working directory and timeout, and has the same preview and native confirmation as a run. The preview shows the resolved prompt or the complete command.
- **Real effects.** A test is not a simulation. An agent turn uses quota, and a command or an agent that can write changes the real workspace. The preview says so, and Vela allows no other run in that workspace meanwhile.
- **Skipped context.** Say when the step normally has a condition, belongs to a loop or follows an approval. A test must not become a way around an approval: a step that an approval protects cannot be tested alone.
- **Result.** Show the log, final response and declared outputs, with the same output checks as a run.

## Kept apart from real runs

A test is recorded as a test, with the workflow version, step and sample inputs, and is labeled so in the run history. It never satisfies an approval, serves as evidence or feeds a real run. It cannot be resumed or used as the start of a linked rerun.

## Not in scope

Simulated agents, a temporary copy of the workspace, testing several steps together, and automatic scoring of a prompt.

**First question:** Should a step that can write be testable in the real workspace, or wait for the worktrees in [Git and PR integrations](git-and-pr-integrations.md)?
