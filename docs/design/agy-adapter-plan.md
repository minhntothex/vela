# Antigravity adapter: steps

For v4.0.0. [Design](agy-adapter.md) · [Research](../research/agy-adapter.md)..

The estimate is the time of an implementer run, without review and waiting. It rests on two earlier single-turn runs, which took 22 and 19 minutes. Live turns use Gemini Hydrogen at low effort. Of the 24 agreed turns 20 are used: A1 took 10, and the trials of A4, A5 and A7 took 5, 3 and 2. The remaining 4 are for the mixed workflow of A7.

| Step | After | Acceptance | Estimate | AGY turns |
|---|---|---|---|---|
| A1 | Design | The open safety points have an answer with evidence. No production code. | Done, see [research](../research/agy-adapter.md#a1-tools-sandbox-and-exit-codes) | 10 used |
| A2 | A1, v3.0.0 | The process runner takes its grace time as an option and reports descendants of the child that outlive it, also in other groups. Claude, Codex and command steps behave as before. Tested with a child whose command leads its own group, for a normal end, SIGTERM and SIGKILL. A Claude process that is killed hard while its command runs, and the same for Codex, are tried with the real adapters under the turn rules of `docs/testing.md`, and their result is recorded. | 30 min | 0 |
| A3 | A1, v3.0.0 | An offline AGY fixture in `testdata/agentcli` speaks ACP: success with narration, denial, `end_turn` after a denial, late and foreign replies, a wrong model in the reply, an unknown command or tool, a request with `BypassSandbox`, a question, missing sign-in, cancel, a crash and an oversized line. | 20 min | 0 |
| A4 | A2, A3 | The adapter detects 1.6.4, isolates, limits the tools, sets model and effort, runs a prompt and ends as designed at `read-only` and `workspace-write`. All cases of A3 pass. A planted hook, server and `AGENTS.md` have no effect, and web search and subagents are not available. It is recorded whether the agent can search files. | 40 min | 4 |
| A5 | A4 | Questions and usage limits with the reset time work with the fixture and end to end in the engine. Then `run-commands`: every command asks, a request to leave the sandbox is refused, and a leftover command makes the attempt uncertain and keeps the workspace locked. A build of a real project is tried in the sandbox. | 40 min | 4 |
| A6 | A4 | Profiles, validation, preview, confirmation, notifications and the run page know AGY in every place that the research lists. `Editor.tsx` shows the right name and `DecisionPanel.tsx` looks for requests during an AGY step. Existing profiles, digests and snapshots do not change. Checked by keyboard, in both themes and at 640×520. | 40 min | 0 |
| A7 | A5, A6 | Session continuity forks as designed with the limited agent, the kept folder goes with the run, folders left by a crash are removed at start, and Settings counts the kept ones. A documented check shows how a new AGY version is accepted. A real workflow with AGY, Claude and Codex steps passes in the built app, and the guides and the changelog match. | 40 min | 6 |

A2 and A3 can run at the same time, and so can A5 and A6 if `capabilities_darwin.go` and `preview_darwin.go` belong to A6 alone. The longest chain is A2, A4, A5 or A6, A7: about 2 h 30 min of implementer time. All open steps together are about 3 h 30 min and 14 AGY turns.

A2 is useful without AGY. If it cannot find leftover commands reliably, A5 drops `run-commands`.
