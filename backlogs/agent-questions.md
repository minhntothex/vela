# Agent questions

[Backlog](README.md)

Let an agent ask the user a question in the middle of a step. V1 handles permission requests and workflow approvals, but the adapters report the "Questions" capability as unknown, so a question has nowhere to go.

## Scope

- Show the question in the live monitor, let the user answer it, and record the question and the answer with the attempt.
- Support it only for adapters that can verify the capability. Never treat agent text as a question unless the CLI marks it as one.
- Define a timeout and what happens when nobody answers, so an unattended run cannot wait forever.
- Keep it distinct from approvals. An answer never approves a protected action.

**First question:** Which CLI exposes a question in a form Vela can answer and verify, and what should an unanswered question do to the step?
