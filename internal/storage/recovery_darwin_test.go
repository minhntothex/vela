package storage

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"syscall"
	"testing"

	"github.com/minhntothex/vela/internal/artifacts"
	"github.com/minhntothex/vela/internal/executor"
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

func TestStoreExclusiveRetriesInterruptedLock(t *testing.T) {
	calls := 0
	err := retryInterrupted(func() error {
		calls++
		if calls <= 2 {
			return syscall.EINTR
		}
		if calls > 3 {
			t.Fatal("retried a non-interruption error")
		}
		return syscall.EWOULDBLOCK
	})
	if err != syscall.EWOULDBLOCK {
		t.Fatal(err)
	}
}

func TestStoreExclusiveLockRestoreError(t *testing.T) {
	f, err := acquireStoreLock(filepath.Join(t.TempDir(), "restore.db"))
	requireOK(t, err)
	s := &Store{lock: f}
	err = s.WithExclusiveStore(func() error {
		requireOK(t, f.Close())
		return context.Canceled
	})
	if !errors.Is(err, syscall.EBADF) || !errors.Is(err, context.Canceled) {
		t.Fatalf("expected both callback and restoration errors, got %v", err)
	}
}

func TestStoreExclusiveRestoreFailureIsNotContention(t *testing.T) {
	f, err := acquireStoreLock(filepath.Join(t.TempDir(), "restore.db"))
	requireOK(t, err)
	s := &Store{lock: f}
	err = s.WithExclusiveStore(func() error {
		requireOK(t, f.Close())
		return ErrStoreShared
	})
	if errors.Is(err, ErrStoreShared) || !errors.Is(err, syscall.EBADF) {
		t.Fatalf("expected restoration failure, got %v", err)
	}
}

func TestStoreExclusiveLockSharedInstance(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "shared.db")
	s1, err := Open(ctx, path)
	requireOK(t, err)
	defer s1.Close()

	ran := false
	requireOK(t, s1.WithExclusiveStore(func() error {
		ran = true
		return nil
	}))
	if !ran {
		t.Fatal("exclusive callback did not run for sole instance")
	}

	s2, err := Open(ctx, path)
	requireOK(t, err)
	defer s2.Close()

	if err := s2.WithExclusiveStore(func() error {
		t.Fatal("exclusive callback ran while first instance was open")
		return nil
	}); !errors.Is(err, ErrStoreShared) {
		t.Fatalf("expected ErrStoreShared for second instance, got %v", err)
	}

	// Verify failed upgrade on s2 restored its LOCK_SH so s1 also sees ErrStoreShared.
	if err := s1.WithExclusiveStore(func() error {
		t.Fatal("exclusive callback ran while second instance was open")
		return nil
	}); !errors.Is(err, ErrStoreShared) {
		t.Fatalf("expected ErrStoreShared for first instance after s2 probe, got %v", err)
	}

	// After s1 closes, s2 is sole owner and acquires exclusive lock cleanly.
	requireOK(t, s1.Close())
	ran = false
	requireOK(t, s2.WithExclusiveStore(func() error {
		ran = true
		return nil
	}))
	if !ran {
		t.Fatal("exclusive callback did not run after first instance closed")
	}
}

func TestListAbandonedAndWorkspaceSurvivorRuns(t *testing.T) {
	ctx := t.Context()
	s, path, k, _ := runFixture(t)
	snap, err := s.LoadRunSnapshot(ctx, k.RunID)
	requireOK(t, err)
	ws := snap.Frozen.Workspace

	// Create a symlink alias to ws to verify alias detection.
	alias := filepath.Join(t.TempDir(), "ws-alias")
	requireOK(t, os.Symlink(ws, alias))

	// Create another workspace ws2.
	ws2 := t.TempDir()
	_, err = s.CreateRunSnapshot(ctx, "run-other-ws", snap.Version.ID, ws2, nil)
	requireOK(t, err)
	_, err = s.StartRun(ctx, "run-other-ws")
	requireOK(t, err)
	requireOK(t, s.BeginAttempt(ctx, executor.AttemptKey{RunID: "run-other-ws", StepID: k.StepID, AttemptID: "a-other"}))

	// Create a clean timeout run in ws (process group confirmed gone; uncertain=1, reason='timeout').
	_, err = s.CreateRunSnapshot(ctx, "run-timeout", snap.Version.ID, ws, nil)
	requireOK(t, err)
	_, err = s.StartRun(ctx, "run-timeout")
	requireOK(t, err)
	kt := executor.AttemptKey{RunID: "run-timeout", StepID: k.StepID, AttemptID: "a-timeout"}
	requireOK(t, s.BeginAttempt(ctx, kt))
	_, err = s.CommitOutcome(ctx, kt, Failed, errors.Join(os.ErrDeadlineExceeded, context.DeadlineExceeded), nil, OutcomeOptions{Uncertain: true})
	requireOK(t, err)

	// Workspace ws has no survivor risks yet (timeout confirmed cleanup; run-other-ws is in ws2).
	risks, err := s.WorkspaceSurvivorRuns(ctx, alias)
	requireOK(t, err)
	if len(risks) != 0 {
		t.Fatalf("expected no workspace survivor risks in ws, got %+v", risks)
	}

	// Start k.RunID with a running attempt in ws.
	_, err = s.StartRun(ctx, k.RunID)
	requireOK(t, err)
	requireOK(t, s.BeginAttempt(ctx, k))

	risks, err = s.WorkspaceSurvivorRuns(ctx, alias)
	requireOK(t, err)
	if len(risks) != 1 || risks[0].RunID != k.RunID || !risks[0].AttemptSurvivor {
		t.Fatalf("expected running attempt risk via symlink alias, got %+v", risks)
	}

	// Reopen store: ListAbandonedRunningRuns sees both running runs; InterruptAbandoned marks k.RunID interrupted.
	requireOK(t, s.Close())
	s2 := openTestStore(t, path)
	abandoned, err := s2.ListAbandonedRunningRuns(ctx)
	requireOK(t, err)
	if len(abandoned) != 2 {
		t.Fatalf("expected 2 abandoned running runs, got %+v", abandoned)
	}
	cp, err := s2.LoadCheckpoint(ctx, k.RunID)
	requireOK(t, err)
	requireOK(t, s2.InterruptAbandoned(ctx, k.RunID, cp.LastSequence))

	// Interrupted attempt still blocks workspace ws because process exit was never confirmed.
	risks, err = s2.WorkspaceSurvivorRuns(ctx, ws)
	requireOK(t, err)
	if len(risks) != 1 || risks[0].RunID != k.RunID || risks[0].RunStatus != Interrupted || !risks[0].AttemptSurvivor {
		t.Fatalf("expected interrupted survivor risk in ws, got %+v", risks)
	}

	// Cleanup-failed attempt in a third workspace also reports survivor risk.
	ws3 := t.TempDir()
	_, err = s2.CreateRunSnapshot(ctx, "run-cleanup", snap.Version.ID, ws3, nil)
	requireOK(t, err)
	_, err = s2.StartRun(ctx, "run-cleanup")
	requireOK(t, err)
	kc := executor.AttemptKey{RunID: "run-cleanup", StepID: k.StepID, AttemptID: "a-cleanup"}
	requireOK(t, s2.BeginAttempt(ctx, kc))
	_, err = s2.CommitOutcome(ctx, kc, Failed, executor.ErrCleanup, nil, OutcomeOptions{Uncertain: true})
	requireOK(t, err)

	risks3, err := s2.WorkspaceSurvivorRuns(ctx, ws3)
	requireOK(t, err)
	if len(risks3) != 1 || risks3[0].RunID != "run-cleanup" || !risks3[0].AttemptSurvivor {
		t.Fatalf("expected cleanup-failed survivor risk in ws3, got %+v", risks3)
	}

	// A confirmed check clears interrupted and cleanup-failed attempts, never a running one.
	for _, field := range []string{"sequence", "attempt"} {
		stale := risks3[0]
		if field == "sequence" {
			stale.Sequence--
		} else {
			stale.AttemptID = "previous"
		}
		if err := s2.ClearSurvivorRisks(ctx, []WorkspaceRisk{risks[0], stale}); err == nil {
			t.Fatalf("accepted stale %s", field)
		}
		if left, err := s2.WorkspaceSurvivorRuns(ctx, ws); err != nil || !reflect.DeepEqual(left, risks) {
			t.Fatalf("partial acknowledgement after stale %s", field)
		}
	}
	requireOK(t, s2.ClearSurvivorRisks(ctx, []WorkspaceRisk{risks[0], risks3[0]}))
	for _, dir := range []string{ws, ws3} {
		if left, err := s2.WorkspaceSurvivorRuns(ctx, dir); err != nil || len(left) != 0 {
			t.Fatalf("expected cleared workspace, got %+v %v", left, err)
		}
	}
	_, err = s2.CreateRunSnapshot(ctx, "run-live", snap.Version.ID, ws3, nil)
	requireOK(t, err)
	_, err = s2.StartRun(ctx, "run-live")
	requireOK(t, err)
	requireOK(t, s2.BeginAttempt(ctx, executor.AttemptKey{RunID: "run-live", StepID: k.StepID, AttemptID: "a-live"}))
	live, err := s2.WorkspaceSurvivorRuns(ctx, ws3)
	requireOK(t, err)
	requireOK(t, s2.ClearSurvivorRisks(ctx, live))
	if left, err := s2.WorkspaceSurvivorRuns(ctx, ws3); err != nil || len(left) != 1 {
		t.Fatalf("expected running attempt to stay a risk, got %+v %v", left, err)
	}
}
