# Run comparison

[Backlog item](../../backlogs/run-comparison.md) · [Steps](../steps.md#run-comparison)

For v3.0.0. A read-only page that shows two runs of one workflow side by side.

## Opening it

The run page gets a **Compare** button. It opens a list of the other runs of the same workflow, newest first, with the parent of a linked rerun at the top. Choosing one opens `#/compare/<earlier>..<later>`. The run that started first is always on the left. Comparing a run with itself, or runs of different workflows, is refused by the backend.

## Matching steps

Steps match when their loop, source ID, round and kind are all equal. Loop results match by loop.

- Vela never guesses that a step was renamed. A step with a new ID, or with the same ID and another kind, appears as **Only in the earlier run** or **Only in the later run**.
- The list follows the order of the earlier run. A step found only in the later run comes after the step it follows there.
- When the matched steps are in a different order, the page says so once.

## Equality

The backend decides it, never the page. The prepared text of the monitor cannot be compared: it is cut at 256 KiB, redacted, and holds placeholders for missing content.

| Result | Meaning |
|---|---|
| `same` | The complete original content is equal. |
| `different` | It differs, and the shown text differs too. |
| `hidden` | It differs, but only in removed secrets or past the shown part. |
| `unknown` | One side cannot be compared, with a reason for that side. |

Reasons are: never started, skipped, no such output, stored file unavailable, prompt cannot be rebuilt, or not recorded by an earlier version. `unknown` is never shown as equal.

- **Outputs** compare size and SHA-256. The file must still verify, otherwise it is unavailable. Binary files compare by hash without showing their content.
- **Prompts** are rebuilt from the frozen data with full output text, then compared before redaction and shortening. A reviewer's feedback is part of the prompt. An output path holds the run and attempt ID and would differ every time, so both sides use the label `[path of step.output]`.
- **Commands** compare the executable and each argument in the same way.

## Content

**Overview.** Status, start, elapsed time, workflow version and run inputs. Elapsed time runs from start to the last event and includes waiting, and its label says so.

**Step.** Status, final attempt duration, number of attempts, profile, model and effort. Those come from the run's agent record. No record reads **Not recorded**, and an empty model or effort reads **CLI default**. The last attempt is shown first, and each side can choose another. A reused step names the run that its result came from, without attempts or a duration of its own. Its prompt and agent record come from that run too: feedback given there would otherwise be missing, and two different prompts would read as the same.

**Differences** carry a word as well as a color: Same, Different, Added, Removed.

**Lines.** The backend compares the redacted, shortened text of both sides line by line, without a new dependency. It drops the common start and end first. When more than 4 million line pairs remain, it returns the rest as one removed and one added block and says that the comparison is coarse. The page folds long unchanged parts and keeps three lines around each change.

## Interface

- `Executions.CompareRuns(earlier, later)` returns the overview and the matched steps, without file content.
- `Executions.CompareStep(request)` returns one matched step with prompt and outputs for the chosen attempts. Its content is loaded when the step is opened.

Both only read. They share the prompt resolver with the monitor's resolved inputs, whose answers must not change.

## Not included

Token figures, more than two runs, a verdict on which run is better, and workspace changes.
