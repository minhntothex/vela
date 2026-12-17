package storage

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/minhntothex/vela/internal/artifacts"
	"github.com/minhntothex/vela/internal/executor"
	"github.com/minhntothex/vela/internal/workflow"
)

func TestControlBeforeAttempt(t *testing.T) {
	s, path, key, _ := runFixture(t)
	ctx := t.Context()
	_, err := s.StartRun(ctx, key.RunID)
	requireOK(t, err)
	requireOK(t, s.RequestControl(ctx, key.RunID, PauseRequested, true))
	requireOK(t, s.Close())
	s = openTestStore(t, path)
	if err := s.BeginAttempt(ctx, key); !errors.Is(err, ErrPaused) {
		t.Fatal(err)
	}
	c, err := s.LoadCheckpoint(ctx, key.RunID)
	requireOK(t, err)
	if c.Status != Paused || c.NextStep != 0 || c.LastSequence != 3 || len(c.Steps[0].Attempts) != 0 {
		t.Fatal(c)
	}
	if err := s.ResumeRun(ctx, key.RunID, 2); !errors.Is(err, ErrStale) {
		t.Fatal(err)
	}
	requireOK(t, s.ResumeRun(ctx, key.RunID, 3))
	requireOK(t, s.RequestControl(ctx, key.RunID, CancelRequested, true))
	if err := s.RequestControl(ctx, key.RunID, PauseRequested, true); !errors.Is(err, ErrStale) {
		t.Fatal(err)
	}
	if err := s.BeginAttempt(ctx, key); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	c, err = s.LoadCheckpoint(ctx, key.RunID)
	requireOK(t, err)
	if c.Status != Cancelled || c.Steps[0].Status != Cancelled || len(c.Steps[0].Attempts) != 0 {
		t.Fatal(c)
	}
}

func TestControlOutcomeRace(t *testing.T) {
	for _, tc := range []struct {
		name                  string
		request, status, want Status
		cause                 error
	}{
		{"pause", PauseRequested, Completed, Paused, nil},
		{"failure", PauseRequested, Failed, Failed, errors.New("failed")},
		{"cancel", CancelRequested, Completed, Cancelled, nil},
		{"cleanup", CancelRequested, Failed, Failed, executor.ErrCleanup},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, _, k, m := runFixture(t)
			ctx := t.Context()
			_, err := s.StartRun(ctx, k.RunID)
			requireOK(t, err)
			requireOK(t, s.BeginAttempt(ctx, k))
			requireOK(t, s.RequestControl(ctx, k.RunID, tc.request, true))
			var outputs []artifacts.Metadata
			if tc.status == Completed {
				outputs = []artifacts.Metadata{m}
			}
			status, err := s.CommitAttempt(ctx, k, tc.status, tc.cause, outputs)
			requireOK(t, err)
			c, err := s.LoadCheckpoint(ctx, k.RunID)
			requireOK(t, err)
			if c.Status != tc.want || status != tc.want || c.LastSequence != 5 {
				t.Fatal(c)
			}
			if tc.want == Paused {
				if c.NextStep != 1 || len(c.Artifacts) != 1 || c.Steps[0].Attempts[0].Status != Completed {
					t.Fatal(c)
				}
			} else if c.NextStep != 0 || len(c.Artifacts) != 0 || c.Steps[0].Attempts[0].Status != tc.want {
				t.Fatal(c)
			}
		})
	}
}

func TestGateCancellationAtomic(t *testing.T) {
	s, path, k, m := runFixture(t)
	ctx := t.Context()
	_, err := s.StartRun(ctx, k.RunID)
	requireOK(t, err)
	requireOK(t, s.BeginAttempt(ctx, k))
	requireOK(t, s.FinishAttempt(ctx, k, Completed, nil, []artifacts.Metadata{m}))
	requireOK(t, s.FinishPending(ctx, k.RunID, "gate", AwaitingApproval))
	before, err := s.LoadCheckpoint(ctx, k.RunID)
	requireOK(t, err)
	_, err = s.db.Exec(`CREATE TRIGGER reject_cancel BEFORE INSERT ON run_events
  WHEN NEW.status='cancelled' AND NEW.step_id IS NULL
  BEGIN SELECT RAISE(ABORT,'blocked'); END`)
	requireOK(t, err)
	if err = s.RequestControl(ctx, k.RunID, CancelRequested, false); err == nil {
		t.Fatal("partial cancellation accepted")
	}
	after, err := s.LoadCheckpoint(ctx, k.RunID)
	requireOK(t, err)
	if !reflect.DeepEqual(before, after) {
		t.Fatal(after)
	}
	_, err = s.db.Exec("DROP TRIGGER reject_cancel")
	requireOK(t, err)
	requireOK(t, s.RequestControl(ctx, k.RunID, CancelRequested, false))
	requireOK(t, s.Close())
	s = openTestStore(t, path)
	after, err = s.LoadCheckpoint(ctx, k.RunID)
	requireOK(t, err)
	events, err := s.EventsAfter(ctx, k.RunID, before.LastSequence)
	requireOK(t, err)
	if after.Status != Cancelled || after.Steps[1].Status != Cancelled || after.Steps[2].Status != Pending || after.LastSequence != before.LastSequence+2 ||
		len(events) != 2 || events[0].Status != Cancelled || events[0].Key != (executor.AttemptKey{RunID: k.RunID, StepID: "gate"}) ||
		events[1].Status != Cancelled || events[1].Key != (executor.AttemptKey{RunID: k.RunID}) {
		t.Fatal(after, events)
	}
}

func TestSkipProtectedTargetAndMissingInput(t *testing.T) {
	s, _, _, _ := runFixture(t)
	snap, err := s.LoadRunSnapshot(t.Context(), "run")
	requireOK(t, err)
	if canSkip(snap, 2, "protected") {
		t.Fatal("protected target was skippable")
	}
	snap.Version.Definition.Steps = snap.Version.Definition.Steps[2:]
	snap.Version.Definition.Inputs = map[string]workflow.Input{"task": {Type: "string", Required: true}}
	if canSkip(snap, 0, "protected") {
		t.Fatal("missing required input was bypassed")
	}
	snap.Frozen.Inputs = workflow.NonsecretInputs{"task": "present"}
	if !canSkip(snap, 0, "protected") {
		t.Fatal("independent step not skippable")
	}
}

func TestExplicitSkipPolicy(t *testing.T) {
	for _, mode := range []string{"independent", "required output", "argument", "frozen prompt", "evidence", "approval", "cleanup failure"} {
		t.Run(mode, func(t *testing.T) {
			ctx := t.Context()
			root := t.TempDir()
			s := openTestStore(t, filepath.Join(t.TempDir(), "skip.db"))
			producer := workflow.Step{ID: "first", Type: workflow.Command, Executable: "true", Outputs: map[string]workflow.Output{
				"value": {Source: workflow.Stdout, Filename: "out", Required: mode == "required output"},
			}}
			consumer := workflow.Step{ID: "last", Type: workflow.Command, Executable: "true"}
			gate := workflow.Step{ID: "gate", Type: workflow.Approval, Target: "last", Action: "approve"}
			const ref = "{{ steps.first.outputs.value.content }}"
			switch mode {
			case "argument":
				consumer.Args = []string{ref}
			case "frozen prompt":
				requireOK(t, os.WriteFile(filepath.Join(root, "prompt.md"), []byte(ref), 0600))
				consumer = workflow.Step{ID: "last", Type: workflow.Agent, Agent: "claude", PromptFile: "prompt.md"}
			case "evidence":
				gate.Evidence = []string{"steps.first.outputs.value"}
			}
			d := workflow.Definition{Version: 1, Name: "controls", Steps: []workflow.Step{producer, gate, consumer}}
			if mode == "approval" {
				d.Steps = d.Steps[1:]
			}
			requireOK(t, s.SaveWorkflowVersion(ctx, WorkflowVersion{ID: "v", WorkflowID: "w", Definition: d}))
			_, err := s.CreateRunSnapshot(ctx, "run", "v", root, nil)
			requireOK(t, err)
			_, err = s.StartRun(ctx, "run")
			requireOK(t, err)
			key := executor.AttemptKey{RunID: "run", StepID: d.Steps[0].ID, AttemptID: "one"}
			if mode == "cleanup failure" {
				requireOK(t, s.BeginAttempt(ctx, key))
				requireOK(t, s.FinishAttempt(ctx, key, Failed, executor.ErrCleanup, nil))
			} else {
				requireOK(t, s.RequestControl(ctx, "run", PauseRequested, true))
				if err := s.BeginAttempt(ctx, key); !errors.Is(err, ErrPaused) {
					t.Fatal(err)
				}
			}
			before, err := s.LoadCheckpoint(ctx, "run")
			requireOK(t, err)
			skipErr := s.SkipStep(ctx, "run", key.StepID, before.LastSequence, func(string, string) bool { return true })
			after, err := s.LoadCheckpoint(ctx, "run")
			requireOK(t, err)
			if mode == "independent" {
				requireOK(t, skipErr)
				if after.NextStep != 1 || after.Status != Paused || after.Steps[0].Status != Skipped {
					t.Fatal(after)
				}
			} else if !errors.Is(skipErr, ErrStale) || !reflect.DeepEqual(before, after) {
				t.Fatal(skipErr, after)
			}
		})
	}
}
