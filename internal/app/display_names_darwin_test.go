package app

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/minhntothex/vela/internal/storage"
)

func TestDisplayNames(t *testing.T) {
	steps := []storage.StepDetail{
		{StepID: "a-r2", SourceID: "a", Loop: "l", Round: 2},
		{StepID: "l-limit", Loop: "l", Limit: true},
		{StepID: "b-r2", SourceID: "b-r2"},
	}
	for id, want := range map[string]string{"a-r2": "a · round 2", "l-limit": "l result", "b-r2": "b-r2", "missing": "missing"} {
		if got := storage.StepName(steps, id); got != want {
			t.Errorf("%q: got %q, want %q", id, got, want)
		}
	}
	for _, tc := range []struct {
		action ConfirmAction
		want   string
	}{
		{ConfirmAction{Kind: "retry", StepID: "a-r2", DisplayStep: "a · round 2"}, "Retry step a · round 2?"},
		{ConfirmAction{Kind: "rerun", StepID: "a-r2", DisplayStep: "a · round 2"}, "Rerun from step a · round 2?"},
		{ConfirmAction{Kind: "retry", StepID: "b-r2"}, "Retry step b-r2?"},
	} {
		if title, _ := ConfirmDialogCopy(tc.action, true); title != tc.want {
			t.Errorf("got %q, want %q", title, tc.want)
		}
	}
}

// work fails the second time it runs, which is round 2 of the loop. The test
// without loops makes it fail at once.
const namedSource = `version: 1
name: names
inputs:
  task: {type: string}
steps:
  - id: work
    type: command
    executable: /bin/sh
    args: [-c, 'if [ -f once ]; then exit 1; fi; touch once']
    timeout: 5s
  - id: note
    type: command
    executable: /bin/echo
    args: [hi]
    timeout: 5s
    outputs:
      n: {source: stdout, filename: n.txt, required: true}
  - id: check
    type: command
    executable: /bin/sh
    args: [-c, 'echo CHANGES', _, '{{ steps.note.outputs.n.content }}']
    timeout: 5s
    outputs:
      verdict: {source: final_line, filename: verdict.txt, required: true, values: [PASS, CHANGES]}
  - id: after
    type: command
    executable: /bin/echo
    args: ['{{ steps.check.outputs.verdict.content }}']
loops:
  - id: l
    first: work
    last: check
    until: {output: verdict, equals: PASS}
    max_rounds: 2
`

func TestLoopTextsNameRounds(t *testing.T) {
	r, req := runFixture(t, namedSource, storage.Project{})
	preview, err := r.PreviewRun(t.Context(), req)
	check(t, err)
	// The run dialog folds rounds by this form of a pending output.
	pending := map[string][]string{}
	for _, step := range preview.Steps {
		pending[step.ID] = step.Pending
	}
	if !slices.Equal(pending["check-r2"], []string{"note · round 2.n"}) || !slices.Equal(pending["after"], []string{"check.verdict"}) {
		t.Fatalf("preview pending: %q", pending)
	}

	result, c := startPreviewed(t, t.Context(), r, req)
	if c.Status != storage.Failed || c.Steps[c.NextStep].StepID != "work-r2" {
		t.Fatalf("checkpoint: %+v", c)
	}
	for _, tc := range []struct{ action, step, want string }{
		{"retry", "", "Retry failed step work · round 2 in place, keeping previous attempt history and logs."},
		{"retry", "work", "Only the failed step (work · round 2) can be retried in place; use Rerun from step for earlier steps."},
		{"skip", "", "Mark step work · round 2 as skipped and leave the run paused at note · round 2."},
		{"skip", "work", "Only the current stopped step (work · round 2) can be skipped."},
		{"rerun", "work-r2", "Create a linked rerun starting from work · round 2. Completed upstream steps are reused; downstream steps and approvals run fresh."},
	} {
		got, err := r.PreviewControl(t.Context(), ControlPreviewRequest{RunID: result.ID, Action: tc.action, StepID: tc.step})
		check(t, err)
		if got.Summary+got.Reason != tc.want {
			t.Errorf("%s %q: %+v", tc.action, tc.step, got)
		}
	}

	executions := NewExecutions(r.m, r.store, nil)
	for step, want := range map[string]string{
		"check-r2": "note · round 2.n",
		// The loop has not finished, so no round can be named yet.
		"after": "check.verdict",
	} {
		got, err := executions.GetResolvedStepInputs(t.Context(), result.ID, step)
		check(t, err)
		if !slices.Equal(got.Pending, []string{want}) || !strings.Contains(strings.Join(got.Args, " "), "[Pending output "+want+"]") {
			t.Errorf("%s: %+v", step, got)
		}
	}
	page, err := executions.ListRuns(t.Context(), storage.HistoryFilter{})
	check(t, err)
	if len(page.Items) != 1 || page.Items[0].CurrentStepName != "work · round 2" {
		t.Errorf("list: %+v", page.Items)
	}

	var title string
	r.confirm = func(ctx context.Context, _ Review, _ RunPreview, _ bool) bool {
		title, _ = ConfirmDialogCopy(ConfirmActionFromContext(ctx), true)
		return false
	}
	_, err = r.RetryStep(t.Context(), StepControlRequest{RunID: result.ID, StepID: "work-r2", Sequence: c.LastSequence})
	if err == nil || title != "Retry step work · round 2?" {
		t.Errorf("confirmation: %q %v", title, err)
	}
	expectResume(t, r, result.ID, "work-r2", "Resume from step note · round 2 without repeating completed earlier steps.")
}

// expectResume skips the failed step, which leaves the run paused at the next.
func expectResume(t *testing.T, r *Runs, runID, failed, want string) {
	t.Helper()
	c := waitCheckpointSettled(t, t.Context(), r, runID)
	check(t, r.SkipStep(t.Context(), StepControlRequest{RunID: runID, StepID: failed, Sequence: c.LastSequence}))
	got, err := r.PreviewControl(t.Context(), ControlPreviewRequest{RunID: runID, Action: "resume"})
	check(t, err)
	if got.Summary != want {
		t.Errorf("resume: %+v", got)
	}
}

func TestTextsWithoutLoopsKeepIDs(t *testing.T) {
	// A step ID that looks like a round is the user's own.
	source := strings.Split(strings.ReplaceAll(namedSource, "work", "work-r2"), "loops:")[0]
	source = strings.Replace(source, "if [ -f once ]; then exit 1; fi; touch once", "exit 1", 1)
	r, req := runFixture(t, source, storage.Project{})
	result, c := startPreviewed(t, t.Context(), r, req)
	for action, want := range map[string]string{
		"retry": "Retry failed step work-r2 in place, keeping previous attempt history and logs.",
		"skip":  "Mark step work-r2 as skipped and leave the run paused at note.",
		"rerun": "Create a linked rerun starting from work-r2. Completed upstream steps are reused; downstream steps and approvals run fresh.",
	} {
		got, err := r.PreviewControl(t.Context(), ControlPreviewRequest{RunID: result.ID, Action: action, StepID: c.Steps[c.NextStep].StepID})
		check(t, err)
		if got.Summary != want {
			t.Errorf("%s: %+v", action, got)
		}
	}
	executions := NewExecutions(r.m, r.store, nil)
	got, err := executions.GetResolvedStepInputs(t.Context(), result.ID, "check")
	check(t, err)
	if !slices.Equal(got.Pending, []string{"note.n"}) {
		t.Errorf("pending: %+v", got)
	}
	page, err := executions.ListRuns(t.Context(), storage.HistoryFilter{})
	check(t, err)
	if len(page.Items) != 1 || page.Items[0].CurrentStepID != "work-r2" || page.Items[0].CurrentStepName != "" {
		t.Errorf("list: %+v", page.Items)
	}
	for action, want := range map[string]string{
		"retry": "Only the failed step (work-r2) can be retried in place; use Rerun from step for earlier steps.",
		"skip":  "Only the current stopped step (work-r2) can be skipped.",
	} {
		got, err := r.PreviewControl(t.Context(), ControlPreviewRequest{RunID: result.ID, Action: action, StepID: "note"})
		check(t, err)
		if got.Reason != want {
			t.Errorf("%s: %+v", action, got)
		}
	}
	expectResume(t, r, result.ID, "work-r2", "Resume from step note without repeating completed earlier steps.")
}
