package storage

import (
	"database/sql"
	"errors"
	"reflect"
	"testing"

	"github.com/minhntothex/vela/internal/artifacts"
)

func TestRetryRollbackAndDuplicateClaim(t *testing.T) {
	ctx := t.Context()
	s, _, k, _ := runFixture(t)
	_, err := s.StartRun(ctx, k.RunID)
	requireOK(t, err)
	requireOK(t, s.BeginAttempt(ctx, k))
	requireOK(t, s.FinishAttempt(ctx, k, Failed, nil, nil))
	before, err := s.LoadCheckpoint(ctx, k.RunID)
	requireOK(t, err)
	_, err = s.db.Exec(`CREATE TRIGGER stop_retry BEFORE INSERT ON run_events WHEN NEW.status='paused'
 BEGIN SELECT RAISE(ABORT,'interrupted retry'); END`)
	requireOK(t, err)
	retry := func() error { return s.PrepareRetry(ctx, k.RunID, k.StepID, before.LastSequence) }
	if retry() == nil {
		t.Fatal("partial retry committed")
	}
	after, err := s.LoadCheckpoint(ctx, k.RunID)
	requireOK(t, err)
	if !reflect.DeepEqual(before, after) {
		t.Fatal(after)
	}
	_, err = s.db.Exec("DROP TRIGGER stop_retry")
	requireOK(t, err)
	results := make(chan error, 2)
	for range 2 {
		go func() { results <- retry() }()
	}
	a, b := <-results, <-results
	if a == nil {
		a, b = b, a
	}
	if !errors.Is(a, ErrStale) || b != nil {
		t.Fatal(a, b)
	}
	c, err := s.LoadCheckpoint(ctx, k.RunID)
	requireOK(t, err)
	if c.Status != Paused || c.Steps[0].Status != Pending || !reflect.DeepEqual(c.Steps[0].Attempts, before.Steps[0].Attempts) {
		t.Fatal(c)
	}
}

func TestLinkedRunRollback(t *testing.T) {
	ctx := t.Context()
	s, path, k, m := runFixture(t)
	_, err := s.StartRun(ctx, k.RunID)
	requireOK(t, err)
	requireOK(t, s.BeginAttempt(ctx, k))
	requireOK(t, s.FinishAttempt(ctx, k, Completed, nil, []artifacts.Metadata{m}))
	requireOK(t, s.FinishPending(ctx, k.RunID, "gate", AwaitingApproval))
	requireOK(t, s.RequestControl(ctx, k.RunID, CancelRequested, false))
	parent, err := s.LoadCheckpoint(ctx, k.RunID)
	requireOK(t, err)
	_, err = s.db.Exec(`CREATE TRIGGER stop_link AFTER INSERT ON reused_steps
 BEGIN SELECT RAISE(ABORT,'interrupted link'); END`)
	requireOK(t, err)
	req := RerunRequest{ParentID: k.RunID, RunID: "child", StepID: "protected", Sequence: parent.LastSequence}
	if err := s.LinkRun(ctx, req); err == nil {
		t.Fatal("partial link committed")
	}
	requireOK(t, s.Close())
	s = openTestStore(t, path)
	if _, err := s.LoadRunSnapshot(ctx, "child"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
	if _, err := s.LoadCheckpoint(ctx, "child"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
	after, err := s.LoadCheckpoint(ctx, k.RunID)
	requireOK(t, err)
	if !reflect.DeepEqual(parent, after) {
		t.Fatal(after)
	}
	_, err = s.db.Exec("DROP TRIGGER stop_link")
	requireOK(t, err)
	requireOK(t, s.LinkRun(ctx, req))
	child, err := s.LoadCheckpoint(ctx, "child")
	requireOK(t, err)
	if child.NextStep != 1 || child.Steps[1].Status != Pending || child.Reused[k.StepID] != k || child.ParentRunID != k.RunID {
		t.Fatal(child)
	}
}

func TestInterruptRollback(t *testing.T) {
	ctx := t.Context()
	s, path, k, _ := runFixture(t)
	_, err := s.StartRun(ctx, k.RunID)
	requireOK(t, err)
	requireOK(t, s.BeginAttempt(ctx, k))
	before, err := s.LoadCheckpoint(ctx, k.RunID)
	requireOK(t, err)
	requireOK(t, s.Close())
	s = openTestStore(t, path)
	_, err = s.db.Exec(`CREATE TRIGGER stop_recovery BEFORE INSERT ON run_events WHEN NEW.status='interrupted' AND NEW.step_id IS NULL
 BEGIN SELECT RAISE(ABORT,'interrupted recovery'); END`)
	requireOK(t, err)
	if err = s.InterruptAbandoned(ctx, k.RunID, before.LastSequence); err == nil {
		t.Fatal("partial recovery")
	}
	after, err := s.LoadCheckpoint(ctx, k.RunID)
	requireOK(t, err)
	if !reflect.DeepEqual(before, after) {
		t.Fatal(after)
	}
}
