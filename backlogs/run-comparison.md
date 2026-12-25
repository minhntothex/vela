# Run comparison

[Backlog](README.md)

Compare two runs of a workflow side by side, to see what a changed prompt, input or model did. Vela already keeps the resolved prompts, outputs, status and timings of each run, and links a rerun to its parent. It shows one run at a time.

## Scope

- **Choose.** Pick two runs of the same workflow from the run history, or compare a linked rerun with its parent. They may use different workflow versions.
- **Overview.** Status, start time, duration, workflow version and run inputs of both, with the differences marked in words as well as color.
- **Steps.** Match steps by ID, and loop steps also by round. Show a step that exists in only one run, and tell apart skipped, failed and never started.
- **Content.** Resolved prompts and text outputs with changed lines marked, plus status, duration, attempts, profile, model and effort. Use the final attempt and let the user choose another.
- **Reused steps.** A linked rerun reuses earlier results. Mark them as reused, so that equal output is not taken as a second success.
- **Missing content.** Say when a prompt or output was removed by cleanup, truncated, not text, or not recorded by an earlier Vela version. Never show it as equal.

The comparison is read-only. It changes neither run, starts nothing and approves nothing. It uses the stored content with the same redaction and safe previews as the monitor.

## Not in scope

- Token and cost figures, which belong to [usage analytics](usage-analytics.md).
- More than two runs, runs of different workflows, and a verdict on which run is better.
- Workspace changes between runs. The diff viewer belongs to [Git and PR integrations](git-and-pr-integrations.md).

**First question:** How should steps be matched when their IDs, order or loop rounds differ between two workflow versions?
