# Usage limits

[Backlog item](../../backlogs/usage-limit-handling.md) · [Steps](../steps.md#usage-limits)

For v3.0.0. A step that stops at a subscription limit pauses its run instead of failing it. The user resumes it, or lets Vela do so once the limit has reset.

## What each CLI reports

Measured on 2026-12-25 with Claude Code 2.1.358 and codex-cli 0.180.0.

| | Claude Code (`stream-json`) | Codex (App Server) |
|---|---|---|
| Limit | The `result` frame has `is_error: true`, `api_error_status: 429` and `api_error: "usage_limit_reached"`. Its `subtype` is still `success`. Seen in 13 real limits, with `--output-format json`. | `turn/completed` with status `failed` and `turn.error.codexErrorInfo: "usageLimitExceeded"`. From the generated schema, not yet seen live. |
| Reset time | `rate_limit_event.rate_limit_info.resetsAt`, sent before `result`. Unix seconds: `1798207200` matched "resets Dec 25 at 9pm" in the message for the same window. Seen with `allowed_warning`, not yet with `rejected`. | `account/rateLimits/read` gives `primary` and `secondary` windows with `usedPercent` and `resetsAt`, also Unix seconds. The error itself has no time. |
| Credits | The documented `credits_required` code. Not seen. | The spend limit codes (`apiKeySpendLimitExceeded`, `projectSpendLimitExceeded`, `organizationSpendLimitExceeded`, `gatewaySpendLimitExceeded`), or `rateLimitReachedType` ending in `credits_depleted`. |

Text such as "resets 10pm (Asia/Saigon)" is shown as it is and never parsed. Whatever is missing or malformed means that the time is unknown. A temporary `rateLimitExceeded`, an overloaded server or a 429 with another code is an ordinary failure.

## Result of a limited step

`executor.Result` gains a `UsageLimit` value with a kind, `usage` or `credits`, and an optional reset time. Only a definite `failed` result carries one. Reading it must never turn a valid stream into an invalid one, so the new fields are decoded separately from the frame.

- **Claude.** Keep the reset time of the last `rejected` event. Use it only if the result reports a limit.
- **Codex.** After a turn failed with `usageLimitExceeded`, send one `account/rateLimits/read`, limited to 5 seconds. Take the windows with `usedPercent` of 100 or more, and the later reset if there are two. `account/rateLimits/updated` stays ignored: it has no thread, and Vela rejects a tracked event without one.
- A reset time in the past, or more than 31 days ahead, is unknown.

## Stored state

A limited attempt is `failed`, its step `pending` and its run `paused`, all in one transaction. A reviewed retry leaves the same state behind, so **Resume** already accepts it, with the same checks. Nothing else in the run changes.

| Case | Outcome |
|---|---|
| Limit | Paused at the step. It does not count toward `retry.max_attempts`, and no automatic retry starts. |
| Limit on a step that an approval protects | Failed, as today, with the limit recorded. A retry in place is refused for such a step, so a resume must be too. The page says to rerun through the approval. |
| Limit after a cancel request | Cancelled. |
| Limit after a pause request | Paused. |
| Uncertain attempt, for example after a failed cleanup | Failed and uncertain, as today. |

Migration 13 adds to `step_attempts`: `limit_kind`, `limit_resets_ms` (0 for unknown) and `limit_changed_workspace`. The last one compares the workspace before and after the attempt. It has to be stored, because the run keeps only the newest fingerprint.

`RunDetail.usageLimit` is present when the run is paused or failed and the last attempt of the current step has a limit. It holds the step, agent, kind, reset time and whether files changed. The existing `limitReached` means a loop limit and keeps that meaning.

## What the user sees

- **Run page.** A panel above the steps names the agent and step, shows the CLI's message and the reset time in local time with the date, or "The reset time is unknown". **Resume** stays the primary button, and resuming early is allowed. When the attempt changed files, the panel and the confirmation say so. For credits it says that waiting may not help.
- **Protected step.** The panel says that the step needs its approval again, through **Rerun from**.
- **Notification.** "Usage limit reached", with the workflow, project, agent and reset time. It is deduplicated by event, not by step, because one step can reach a limit twice.
- **Lists.** The status reads **Paused**, with "Usage limit" under it.

## Automatic resume

A choice in the Run dialog, off by default. When it is on, the preview and the native confirmation both say: "If a usage limit stops a read-only step, Vela resumes the run by itself after the reset, at most 3 times." The choice and the maximum are stored with the run's frozen data.

When a run pauses at a limit, Vela plans a resume one minute after the reset if all of these hold. Otherwise the page names the first one that does not.

1. The kind is `usage` and the reset time is known.
2. The step's recorded level is `read-only` or `read-files`, without MCP servers, and the attempt changed no files.
3. Fewer than 3 automatic resumes were used.
4. Vela has not been restarted since the user confirmed the run. What was confirmed, including which executables, is kept only in memory.

Vela compares the wall clock with the plan every 30 seconds. A single long timer would stop while the Mac sleeps. When the time has come it checks again that the run is still paused at the same event, and that the reviewed version, the review digest, the agent records and the executables of the remaining steps are what the user confirmed. It also needs the workspace lease, no survivor warning and a workspace that matches its fingerprint.

- All free slots in use, or another run in the workspace: try again at the next check.
- Anything else: drop the plan, say why on the page and notify.

This path never opens the native confirmation and never answers for it. It is separate from the one that does. Approvals and permission questions later in the run still ask. The user can cancel the plan, resume earlier or cancel the run. Quitting Vela drops the plan.

## Not included

Guessing a reset time, testing whether the limit is over by starting a turn, resuming with Vela closed, and switching account, agent or model.
