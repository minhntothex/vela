# Single step test

For v3.0.0. It follows the [backlog note](../../backlogs/single-step-test.md) and decides what that note left open.

A test runs one agent or command step of a saved, reviewed workflow with sample values in place of earlier results. It is a real run with one step. The engine, adapters, permissions, output checks, log, workspace lease and native confirmation are those of any run.

## Decisions

- **Writing steps can be tested.** A test has the effects of the step: an agent turn uses quota, and a command or an agent that can write changes files. The preview says so. The run can use its own worktree, exactly as another run can, so the choice is the person's.
- **An approval's target cannot be tested.** This holds for every approval that names the step, whatever its conditions are. A step that only comes after an approval can be tested, with a notice.
- **A disabled step cannot be tested.** Enable it and save first.
- **A test never retries and is never continued.** It has one attempt. A failure or a usage limit ends it as failed. After a pause or a restart of Vela it can only be cancelled. Test again from the workflow page.
- **A step in a loop is tested once**, as in the reviewed workflow, without rounds.
- **A step that continues a session starts a new one in a test.** The preview says so. No session of a real run is touched.
- **A test cannot be paused.** It has no next step to pause before.

## What is stored

`Frozen.Test` holds the step ID and the samples. The run keeps the ID of the reviewed workflow version. The steps of the run are derived from that version when it is read, in the one place that also restores loop rounds. No table changes.

The derived workflow has the version, name and inputs of the source and the one step, without its conditions and retry. It has no loops. It keeps the source workflow in an unexported field, so no document can supply it. References in the step keep their text, also in a prompt file, and are checked against the source workflow.

## Samples

A step can refer to three kinds of values:

| Reference | Value in a test |
|---|---|
| `inputs.NAME` | A run input, entered as for a run. Only the inputs that the step uses are asked for. A required one cannot be blank. |
| `steps.STEP.outputs.NAME.content` and `previous.STEP.outputs.NAME.content` | A sample, stored under this expression. |
| `project.context.NAME` | The reviewed file, as in a run. |

- Every sample that the step refers to must be given. It may be empty, because a skipped step and the first round of a loop read as empty too.
- A nonempty sample for a `final_line` output must be one of its listed values.
- A sample that the step does not refer to is refused.
- Samples are UTF-8 text without NUL, and pass the same credential check as inputs. The size limit of a resolved prompt or of arguments holds as in a run.
- `.path` stays refused, as in every run from the interface.
- A resolved prompt that is blank is refused at the preview.

A sample can be copied from an earlier real run of the same workflow. The content comes from the accepted attempt, after its stored hash is verified. The copy is shown and can be edited. A test is not offered as a source.

## Trust and confirmation

The review covers the whole workflow, as for a run: version, project, prompt files and context files. The test is previewed, confirmed natively and planned again before the start. A change between preview and start refuses it.

The preview and the native confirmation say **Test of step NAME**, and:

- what the step can change, in the words of its policy
- the conditions that are not evaluated, if it has any
- that it belongs to a loop and runs once
- which approvals come before it in the workflow and are not asked for

## Kept apart from real runs

- Lists, the run page and notifications label a test with its step. History can show all runs, only real runs or only tests.
- Pause, Resume, Retry, Skip, Rerun from a step, Run again and automatic resume are refused in the backend and not offered. Cancel works.
- A test has no approvals, and nothing links to it as a parent. It is never offered for run comparison.

## Not in scope

Simulated agents, tests of several steps together, saved sets of samples, and scoring of a prompt.
