package storage

import (
	"crypto/sha256"
	"database/sql"
	"errors"
	"path/filepath"
	"reflect"
	"slices"
	"testing"

	"github.com/minhntothex/vela/internal/artifacts"
	"github.com/minhntothex/vela/internal/executor"
	"github.com/minhntothex/vela/internal/workflow"
)

func requireOK(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func runFixture(t *testing.T) (*Store, string, executor.AttemptKey, artifacts.Metadata) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "runs.db")
	s := openTestStore(t, path)
	d := workflow.Definition{Version: 1, Name: "test", Steps: []workflow.Step{
		{ID: "produce", Type: workflow.Command, Executable: "printf", Outputs: map[string]workflow.Output{"result": {Filename: "out", Source: workflow.Stdout, Required: true}}},
		{ID: "gate", Type: workflow.Approval, Action: "review", Target: "protected", Evidence: []string{"steps.produce.outputs.result"}},
		{ID: "protected", Type: workflow.Command, Executable: "true"},
	}}
	ctx := t.Context()
	requireOK(t, s.SaveWorkflowVersion(ctx, WorkflowVersion{ID: "v", WorkflowID: "workflow", Definition: d}))
	for _, id := range []string{"run", "other"} {
		_, err := s.CreateRunSnapshot(ctx, id, "v", t.TempDir(), nil)
		requireOK(t, err)
	}
	key := executor.AttemptKey{RunID: "run", StepID: "produce", AttemptID: "a"}
	return s, path, key, artifacts.Metadata{Key: key, Name: "result", Source: workflow.Stdout, Filename: "out", Size: 1, SHA256: sha256.Sum256([]byte("x"))}
}

func TestDurableTransitions(t *testing.T) {
	ctx := t.Context()
	s, path, k, m := runFixture(t)
	for _, id := range []string{"run", "other"} {
		_, err := s.StartRun(ctx, id)
		requireOK(t, err)
	}
	stale := func(err error) {
		t.Helper()
		if !errors.Is(err, ErrStale) {
			t.Fatalf("expected stale transition, got %v", err)
		}
	}
	stale(s.BeginAttempt(ctx, executor.AttemptKey{RunID: "run", StepID: "protected", AttemptID: "b"}))
	stale(s.FinishPending(ctx, "run", "produce", Skipped))
	requireOK(t, s.BeginAttempt(ctx, k))
	stale(s.BeginAttempt(ctx, k))
	stale(s.FinishPending(ctx, "run", "produce", Failed))
	for _, wrong := range []executor.AttemptKey{
		{RunID: "other", StepID: "produce", AttemptID: "a"},
		{RunID: "run", StepID: "gate", AttemptID: "a"},
		{RunID: "run", StepID: "produce", AttemptID: "old"},
	} {
		stale(s.FinishAttempt(ctx, wrong, Failed, nil, nil))
	}
	wrong := m
	wrong.Key.AttemptID = "old"
	for _, bad := range [][]artifacts.Metadata{nil, {wrong}, {m, m}} {
		if err := s.FinishAttempt(ctx, k, Completed, nil, bad); err == nil {
			t.Fatal("accepted invalid metadata")
		}
	}
	// Concurrent duplicate deliveries serialize to one outcome and event.
	done := make(chan error, 4)
	for range cap(done) {
		go func() { done <- s.FinishAttempt(ctx, k, Completed, nil, []artifacts.Metadata{m}) }()
	}
	for range cap(done) {
		requireOK(t, <-done)
	}
	stale(s.FinishPending(ctx, "run", "gate", Skipped))
	stale(s.BeginAttempt(ctx, executor.AttemptKey{RunID: "run", StepID: "gate", AttemptID: "b"}))
	requireOK(t, s.FinishPending(ctx, "run", "gate", AwaitingApproval))
	requireOK(t, s.Close())
	s = openTestStore(t, path)
	requireOK(t, s.FinishAttempt(ctx, k, Completed, nil, []artifacts.Metadata{m}))
	stale(s.FinishAttempt(ctx, k, Failed, nil, nil))
	changed := m
	changed.SHA256[0]++
	stale(s.FinishAttempt(ctx, k, Completed, nil, []artifacts.Metadata{changed}))
	stale(s.BeginAttempt(ctx, executor.AttemptKey{RunID: "run", StepID: "protected", AttemptID: "c"}))
	if _, err := s.StartRun(ctx, "run"); err == nil {
		t.Fatal("restarted existing run")
	}
	c, err := s.LoadCheckpoint(ctx, "run")
	requireOK(t, err)
	want := []StepRun{
		{StepID: "produce", Status: Completed, Attempts: []Attempt{{ID: "a", Status: Completed}}},
		{StepID: "gate", Status: AwaitingApproval},
		{StepID: "protected", Status: Pending},
	}
	if c.Status != AwaitingApproval || c.WorkflowVersionID != "v" || c.NextStep != 1 || c.LastSequence != 5 || !reflect.DeepEqual(c.Steps, want) || !slices.Equal(c.Artifacts, []artifacts.Metadata{m}) {
		t.Fatalf("%+v", c)
	}
	events, err := s.EventsAfter(ctx, "run", 0)
	requireOK(t, err)
	if len(events) != 5 {
		t.Fatal(events)
	}
	for i, status := range []Status{Running, Running, Completed, AwaitingApproval, AwaitingApproval} {
		e := events[i]
		if e.Sequence != int64(i+1) || e.Status != status || e.Key.RunID != "run" || e.RecordedAt == "" {
			t.Fatal(e)
		}
	}
	if events[1].Key != k || events[2].Key != k || events[3].Key.StepID != "gate" {
		t.Fatal(events)
	}
	tail, err := s.EventsAfter(ctx, "run", 3)
	requireOK(t, err)
	if !slices.Equal(tail, events[3:]) {
		t.Fatal(tail)
	}
	other, err := s.EventsAfter(ctx, "other", 0)
	requireOK(t, err)
	if len(other) != 1 || other[0].Sequence != 1 || other[0].Key.RunID != "other" {
		t.Fatal(other)
	}
}

func TestInterruptedWrites(t *testing.T) {
	ctx := t.Context()
	s, path, k, m := runFixture(t)
	// Abort the last event write after earlier changes in each transaction.
	_, err := s.db.Exec(`CREATE TRIGGER stop_write BEFORE INSERT ON run_events
 BEGIN SELECT RAISE(ABORT,'interrupted write'); END`)
	requireOK(t, err)
	if _, err = s.StartRun(ctx, "run"); err == nil {
		t.Fatal("created partial run")
	}
	if _, err = s.LoadCheckpoint(ctx, "run"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
	_, err = s.db.Exec("DROP TRIGGER stop_write")
	requireOK(t, err)
	_, err = s.StartRun(ctx, "run")
	requireOK(t, err)
	requireOK(t, s.BeginAttempt(ctx, k))
	before, err := s.LoadCheckpoint(ctx, "run")
	requireOK(t, err)
	_, err = s.db.Exec(`CREATE TRIGGER stop_write AFTER UPDATE OF next_step ON workflow_runs
 BEGIN SELECT RAISE(ABORT,'interrupted write'); END`)
	requireOK(t, err)
	if err = s.FinishAttempt(ctx, k, Completed, nil, []artifacts.Metadata{m}); err == nil {
		t.Fatal("interrupted outcome committed")
	}
	requireOK(t, s.Close())
	s = openTestStore(t, path)
	after, err := s.LoadCheckpoint(ctx, "run")
	requireOK(t, err)
	if !reflect.DeepEqual(before, after) || after.LastSequence != 2 || after.Steps[0].Attempts[0].Status != Running || len(after.Artifacts) != 0 {
		t.Fatalf("%+v", after)
	}
	events, err := s.EventsAfter(ctx, "run", 2)
	requireOK(t, err)
	if len(events) != 0 {
		t.Fatal(events)
	}
}
