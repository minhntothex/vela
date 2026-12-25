# Usage limit handling

[Backlog](README.md)

Pause a run when an agent step reaches a quota or rate limit, show when the limit resets, and let the user resume. Today such a step fails like any other: the monitor may show the CLI's message, but Vela does not recognize the limit or read the reset time. The user can already retry a failed step by hand, unless an approval protects it.

## Scope

- **Pause.** Recognize a limit from what the CLI reports, pause the run, notify the user and name the agent and step. Keep the attempt, its log and earlier results. An ordinary automatic retry must not spend its attempts on a limit.
- **Reset time.** Show it in local time when the CLI states it. Otherwise say that it is unknown. Never guess it or find it by retrying.
- **Resume.** The user resumes from the limited step, with the checks that a retry has today. A step protected by an approval still needs a linked rerun, and Vela says so.
- **Auto-resume.** A choice for each run, off by default. The monitor shows the planned time and a way to cancel it.

## When auto-resume may run

All of these must hold. Otherwise the run stays paused and says which one failed.

- The CLI stated the reset time.
- Vela is open and the Mac is awake. If the time passes while it sleeps, Vela checks again on waking. Resuming with the app closed needs the [standalone runner](standalone-runner-and-api.md).
- The step is safe to repeat. A read-only step may resume. The level alone does not prove that: with **MCP servers** on, tools can act outside the workspace, so that step waits too. A step that may have half-written the workspace waits for the user.
- The profile, its permissions and the workspace are unchanged since the user approved the run.
- The run is below a small maximum number of automatic resumes. The preview shows that number when the choice is on.

Auto-resume never answers for the user. Workflow approvals and agent permission requests still ask.

## Known facts

Checked on 2026-12-25 in the documentation and code, without reaching a real limit.

- Claude's [`rate_limit_event`](https://code.claude.com/docs/en/agent-sdk/typescript) has a `rate_limit_info` with a `status` of `allowed`, `allowed_warning` or `rejected`. `resetsAt` is an optional number with no documented unit. Only `rejected` is a limit that stops work.
- The same event can carry the error code `credits_required`: the session cannot continue until the user buys credits. Waiting may not help, so this case never resumes automatically.
- Vela's Claude adapter ignores the event. Its [tests](../internal/adapters/claude/stream_test.go) cover it only as trailing metadata after a result.
- What Codex reports has not been checked.
- The engine can retry a failed step automatically only if told that the step is repeatable. The app never says so today, so every retry is manual.

## Not in scope

Reading a CLI's login token, calling undocumented usage endpoints, switching to another account, agent or model, and buying credits. Usage totals belong to [usage analytics](usage-analytics.md).

**First question:** What does each CLI send when a real limit stops a turn, and in which unit is the reset time? Without a captured example from both, only the manual pause is safe to build.
