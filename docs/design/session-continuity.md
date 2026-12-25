# Session continuity

For v3.0.0. It follows the [backlog note](../../backlogs/session-continuity.md) and the [trials](../evidence/v3.0.0-sessions-and-questions.md).

An agent step can continue the session of an earlier agent step in the same run. A step that fixes review findings then remembers the work it did before.

## In the workflow

`continue: STEP` on an agent step. Without it a step starts cold, as today.

- STEP is an enabled earlier agent step that uses the same agent. The rules for references to outputs also decide which steps can be named, across loops too.
- In a loop a step may name itself. Each round then continues its own session of the round before, and the first round starts cold.
- The continuing step keeps its own profile, permission level, model, prompt and outputs. Nothing is taken from the settings of the earlier step.

## How it runs

- Every continuation is a fork. The earlier session stays as it was, so a retry starts from the same point again.
- The session continued is the one of the accepted attempt of STEP.
- Only a session that a later step continues is kept by the CLI. All others stay without persistence, as today.
- If STEP was skipped there is no session. The step starts cold, and the attempt says so.
- If the CLI cannot open the session, the attempt fails before a turn and says that the session is gone. Vela never starts cold instead without being told: **Rerun from STEP** makes a new session.
- A linked rerun can continue a session of its parent run, in the same way as it reuses outputs. **Run again** starts with nothing.
- A single step test starts cold, with a notice.

## What is stored

- With the attempt: the session ID, and the session ID it was forked from. They are shown on the run page, not in lists or notifications.
- The transcript stays in the storage of the CLI, under its own rules for cleaning up. Vela does not copy, read or delete it. The preview says that a session is kept, and by which CLI.

## What the review says

The preview and the confirmation name the continued step: **Continues the session of implement**. The earlier session holds everything its step has read, so a continued step knows it too, whatever its own permissions are. The guide says this.

The prompt that Vela records is still complete for the attempt. The history before it is identified by the source attempt, whose log Vela keeps.

## Permissions

The continued session gets the tools and the sandbox of its own step. In the trials a read-only continuation of a session that had written files could not write, with both agents. For Codex this rests on the sandbox that the fork reports, which the adapter checks as it does for a new thread.
