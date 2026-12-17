package storage

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/minhntothex/vela/internal/executor"
	"github.com/minhntothex/vela/internal/workflow"
)

func runningAgent(t *testing.T) (*Store, string, executor.AttemptKey) {
	t.Helper()
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "permission.db")
	s := openTestStore(t, path)
	def := workflow.Definition{Version: 1, Name: "request", Steps: []workflow.Step{{ID: "step", Type: workflow.Agent, Agent: "codex", Prompt: "test"}}}
	requireOK(t, s.SaveWorkflowVersion(ctx, WorkflowVersion{ID: "v", WorkflowID: "w", Definition: def}))
	_, err := s.CreateRunSnapshot(ctx, "run", "v", t.TempDir(), nil)
	requireOK(t, err)
	_, err = s.StartRun(ctx, "run")
	requireOK(t, err)
	key := executor.AttemptKey{RunID: "run", StepID: "step", AttemptID: "a"}
	requireOK(t, s.BeginAttempt(ctx, key))
	return s, path, key
}

func TestPermissionRacingReplies(t *testing.T) {
	ctx := t.Context()
	s, path, key := runningAgent(t)
	other := openTestStore(t, path)
	until := time.Now().Add(time.Hour)
	p, err := s.OpenPermission(ctx, key, "codex", "0", until)
	requireOK(t, err)
	start := make(chan struct{})
	results := make(chan error, 2)
	for _, db := range []*Store{s, other} {
		go func() {
			<-start
			results <- db.AnswerPermission(ctx, p, db == s)
		}()
	}
	close(start)
	a, b := <-results, <-results
	if !((a == nil && b == ErrStale) || (a == ErrStale && b == nil)) {
		t.Fatalf("expected one winner and one stale reply: %v %v", a, b)
	}
	if _, err := other.OpenPermission(ctx, key, "codex", "0", until); err != ErrStale {
		t.Fatalf("reopened settled request: %v", err)
	}
}

func TestPermissionCancellationRace(t *testing.T) {
	ctx := t.Context()
	s, path, key := runningAgent(t)
	other := openTestStore(t, path)
	until := time.Now().Add(time.Hour)
	p, err := s.OpenPermission(ctx, key, "codex", "existing", until)
	requireOK(t, err)

	// Reserve the writer before the competing statements so cancellation
	// wins the race even when both connections still see a running attempt.
	tx, err := s.db.BeginTx(ctx, nil)
	requireOK(t, err)
	defer tx.Rollback()
	requireOK(t, appendEvent(ctx, tx, executor.AttemptKey{RunID: key.RunID}, "cancel_requested"))
	var decision string
	requireOK(t, tx.QueryRow("SELECT decision FROM permission_requests WHERE id=?", p.ID).Scan(&decision))
	if decision != "cancelled" {
		t.Fatal("cancellation did not close the request in the event transaction")
	}
	started := make(chan struct{})
	results := make(chan error, 2)
	go func() {
		started <- struct{}{}
		results <- other.AnswerPermission(ctx, p, true)
	}()
	go func() {
		started <- struct{}{}
		_, err := other.OpenPermission(ctx, key, "codex", "late", until)
		results <- err
	}()
	<-started
	<-started
	requireOK(t, tx.Commit())
	for range 2 {
		if err := <-results; err != ErrStale {
			t.Fatalf("expected stale after cancellation, got %v", err)
		}
	}
	cp, err := s.LoadCheckpoint(ctx, key.RunID)
	requireOK(t, err)
	if cp.Status != Running || cp.Steps[0].Attempts[0].Status != Running {
		t.Fatal("test did not exercise active cancellation")
	}
}

func TestPermissionControlEvents(t *testing.T) {
	for _, mode := range []string{"cancel_requested", "attempt end"} {
		t.Run(mode, func(t *testing.T) {
			ctx := t.Context()
			s, _, key := runningAgent(t)
			until := time.Now().Add(time.Hour)
			open := func(id string) Permission {
				p, err := s.OpenPermission(ctx, key, "codex", id, until)
				requireOK(t, err)
				return p
			}
			settled := open("first")
			controlEvent(t, s, "pause_requested")
			requireOK(t, s.AnswerPermission(ctx, settled, true))
			if s.AnswerPermission(ctx, settled, false) == nil {
				t.Fatal("duplicate reply")
			}
			waiting := open("second")
			pending, err := s.PermissionPending(ctx, waiting)
			requireOK(t, err)
			if !pending {
				t.Fatal("pause closed a live request")
			}
			if mode == "cancel_requested" {
				controlEvent(t, s, mode)
				controlEvent(t, s, "pause_requested")
			} else {
				requireOK(t, s.FinishAttempt(ctx, key, Completed, nil, nil))
			}
			pending, err = s.PermissionPending(ctx, waiting)
			requireOK(t, err)
			if pending || s.AnswerPermission(ctx, waiting, true) == nil || s.AnswerPermission(ctx, waiting, false) == nil {
				t.Fatal("late permission answer")
			}
			if _, err := s.OpenPermission(ctx, key, "codex", "late", until); err == nil {
				t.Fatal("late request opened")
			}
			for id, want := range map[string]string{settled.ID: "allowed", waiting.ID: "cancelled"} {
				var state string
				requireOK(t, s.db.QueryRow("SELECT decision FROM permission_requests WHERE id=?", id).Scan(&state))
				if state != want {
					t.Fatalf("got %s, want %s", state, want)
				}
			}
		})
	}
}

func TestPermissionExpiryAndCancellation(t *testing.T) {
	ctx := t.Context()
	s, path, key := runningAgent(t)
	open := func(id string) Permission {
		t.Helper()
		p, err := s.OpenPermission(ctx, key, "codex", id, time.Now().Add(time.Hour))
		requireOK(t, err)
		return p
	}
	late := open("0")
	_, err := s.db.Exec("UPDATE permission_requests SET expires_ms=0 WHERE id=?", late.ID)
	requireOK(t, err)
	late.ExpiresMS = 0
	pending, err := s.PermissionPending(ctx, late)
	requireOK(t, err)
	if pending {
		t.Fatal("expired permission still pending")
	}
	if s.AnswerPermission(ctx, late, true) == nil {
		t.Fatal("answered expired request")
	}
	answer := open("1")
	requireOK(t, s.AnswerPermission(ctx, answer, false))
	cancel := open("2")
	// Simulate an external cancellation before the process has exited.
	_, err = s.db.Exec("UPDATE workflow_runs SET status='cancelled' WHERE run_id='run'")
	requireOK(t, err)
	if s.AnswerPermission(ctx, cancel, true) == nil {
		t.Fatal("answered after cancellation")
	}
	requireOK(t, s.Close())
	s = openTestStore(t, path)
	for id, want := range map[string]string{late.ID: "cancelled", answer.ID: "denied", cancel.ID: "cancelled"} {
		var status string
		requireOK(t, s.db.QueryRow("SELECT decision FROM permission_requests WHERE id=?", id).Scan(&status))
		if status != want {
			t.Fatalf("decision %q, want %q", status, want)
		}
	}
}
