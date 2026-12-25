# Agent questions

For v3.0.0. It follows the [backlog note](../../backlogs/agent-questions.md) and the [trials](../evidence/v3.0.0-sessions-and-questions.md).

An agent can ask the person a question in the middle of a step and go on with the answer.

## In the workflow

`questions: true` on an agent step, off by default. It belongs to the step and not to a profile, because it decides whether the run may wait for a person. The review covers it, and the preview says **May ask you questions**.

## What counts as a question

Only what the CLI marks as one: the `AskUserQuestion` request of Claude Code, and a Codex message with a list of questions. Text that reads like a question is text.

With `questions` off, Claude Code does not get the tool. Codex has no switch for it. A Codex question is then left out of the response of the step, and if no other response follows, the attempt fails with a sentence that names the setting.

## Answering

- The run page shows the question where permission requests are shown, with its options, a free text answer and the time left. A notification says that the run waits, without the text of the question.
- Lists show the run as waiting for a person, as for a permission request.
- An answer is text, at most 4 KiB, and passes the credential check of run inputs.
- Several questions in one request are answered together. Vela shows at most 10 of them with 10 options each. An attempt that asks more fails and says so.
- A question waits 30 minutes, and the step timeout goes on meanwhile. A permission request waits only five, because an old permission is a risk and an old question is not. Without an answer the attempt fails with **No one answered**. Vela does not let the agent guess, because the author asked to be involved. Retry works as usual.
- Pause, cancel and closing Vela end a waiting question as they end a waiting permission request.
- An answer never approves anything. Permission requests and approvals stay separate, and an answer cannot be given from a notification.

## With Codex

The question does not hold the turn. If the turn is still active, Vela answers with `turn/steer`. If it has ended, or ends in between, Vela starts another turn on the same thread with the question and the answer. The step ends when a turn ends and no question is open. Its response is the one of the last turn. The usage and the limit on turns count every turn, and the preview says that a step with questions can use more than one.

## What is stored

Each question with its options, the answer or the reason why there is none, and both times, with the attempt. The run page and the exported log show them. Values that look like credentials are redacted as in logs.

## Not in scope

Answering from a notification or a phone, questions from command steps, remembered answers, and permission by answer.
