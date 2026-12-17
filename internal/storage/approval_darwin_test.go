package storage

import (
	"errors"
	"testing"
	"time"

	"github.com/minhntothex/vela/internal/artifacts"
	"github.com/minhntothex/vela/internal/executor"
	"github.com/minhntothex/vela/internal/workspace"
)

func waitingGate(t *testing.T) (*Store, GateScope, Checkpoint) {
	t.Helper()
	ctx := t.Context()
	s, _, key, meta := runFixture(t)
	snap, err := s.StartRun(ctx, key.RunID)
	requireOK(t, err)
	requireOK(t, s.BeginAttempt(ctx, key))
	requireOK(t, s.FinishAttempt(ctx, key, Completed, nil, []artifacts.Metadata{meta}))
	requireOK(t, s.FinishPending(ctx, key.RunID, "gate", AwaitingApproval))
	cp, err := s.LoadCheckpoint(ctx, key.RunID)
	requireOK(t, err)
	fp, err := workspace.Capture(ctx, snap.Frozen.Workspace)
	requireOK(t, err)
	scope := GateScope{RunID: key.RunID, StepID: "gate", Action: "review", Target: "protected", VersionID: "v", Workspace: fp, Evidence: []artifacts.Metadata{meta}}
	return s, scope, cp
}

// Exercise the existing event schema without depending on control APIs.
func controlEvent(t *testing.T, s *Store, status string) {
	t.Helper()
	ctx := t.Context()
	tx, err := s.db.BeginTx(ctx, nil)
	requireOK(t, err)
	defer tx.Rollback()
	requireOK(t, appendEvent(ctx, tx, executor.AttemptKey{RunID: "run"}, Status(status)))
	requireOK(t, tx.Commit())
}

func TestGateCancellation(t *testing.T) {
	for _, mode := range []string{"immediate", "requested"} {
		t.Run(mode, func(t *testing.T) {
			ctx := t.Context()
			s, scope, cp := waitingGate(t)
			until := time.Now().Add(time.Hour)
			g, err := s.CreateGate(ctx, scope, cp.LastSequence, until)
			requireOK(t, err)
			if mode == "immediate" {
				tx, err := s.db.BeginTx(ctx, nil)
				requireOK(t, err)
				defer tx.Rollback()
				_, err = tx.Exec("UPDATE step_runs SET status='cancelled' WHERE run_id='run' AND step_id='gate'")
				requireOK(t, err)
				_, err = tx.Exec("UPDATE workflow_runs SET status='cancelled' WHERE run_id='run'")
				requireOK(t, err)
				var state string
				requireOK(t, tx.QueryRow("SELECT decision FROM approvals WHERE id=?", g.ID).Scan(&state))
				if state != "cancelled" {
					t.Fatal("gate remained open during cancellation")
				}
				requireOK(t, tx.Commit())
			} else {
				controlEvent(t, s, "cancel_requested")
			}
			record, err := s.LatestGate(ctx, "run", "gate")
			requireOK(t, err)
			if record.Decision != "cancelled" || record.DecidedMS == 0 {
				t.Fatal("missing cancellation")
			}
			now, err := s.LoadCheckpoint(ctx, "run")
			requireOK(t, err)
			if _, err = s.CreateGate(ctx, scope, now.LastSequence, until); !errors.Is(err, ErrStale) {
				t.Fatal("reopened cancelled gate")
			}
			for _, choice := range []string{Approved, Rejected} {
				if err = s.RecordGateDecision(ctx, g, now.LastSequence, choice, ""); !errors.Is(err, ErrStale) {
					t.Fatal("answered cancelled gate")
				}
			}
		})
	}
}

func TestGateTransaction(t *testing.T) {
	ctx := t.Context()
	s, scope, cp := waitingGate(t)
	key := scope.Evidence[0].Key
	until := time.Now().Add(time.Hour)
	if _, err := s.CreateGate(ctx, scope, cp.LastSequence-1, until); !errors.Is(err, ErrStale) {
		t.Fatal("stale sequence")
	}
	g, err := s.CreateGate(ctx, scope, cp.LastSequence, until)
	requireOK(t, err)
	_, err = s.db.Exec("UPDATE approvals SET expires_ms=0")
	requireOK(t, err)
	if _, err := s.LatestGate(ctx, "run", "gate"); !errors.Is(err, ErrStale) {
		t.Fatal("read expired gate as pending")
	}
	if err := s.RecordGateDecision(ctx, g, cp.LastSequence, Approved, ""); !errors.Is(err, ErrStale) {
		t.Fatal("accepted expired gate")
	}
	fresh, err := s.CreateGate(ctx, scope, cp.LastSequence, until)
	requireOK(t, err)
	if g.ID == fresh.ID {
		t.Fatal("reused expired ID")
	}
	_, err = s.db.Exec(`CREATE TRIGGER abort_gate BEFORE INSERT ON run_events BEGIN SELECT RAISE(ABORT,'stop'); END`)
	requireOK(t, err)
	if s.RecordGateDecision(ctx, fresh, cp.LastSequence, Approved, "") == nil {
		t.Fatal("failed event did not roll back")
	}
	saved, err := s.LatestGate(ctx, key.RunID, "gate")
	requireOK(t, err)
	after, err := s.LoadCheckpoint(ctx, key.RunID)
	requireOK(t, err)
	if saved.Decision != "pending" || after.Status != AwaitingApproval || after.LastSequence != cp.LastSequence || after.Steps[1].Status != AwaitingApproval {
		t.Fatal("partial gate decision")
	}
	_, err = s.db.Exec("DROP TRIGGER abort_gate")
	requireOK(t, err)
	requireOK(t, s.RecordGateDecision(ctx, fresh, cp.LastSequence, Rejected, "reason"))
	events, err := s.EventsAfter(ctx, key.RunID, cp.LastSequence)
	requireOK(t, err)
	if len(events) != 2 || events[0].Key.StepID != "gate" || events[0].Status != Cancelled || events[1].Key.StepID != "" || events[1].Status != Cancelled {
		t.Fatalf("wrong cancellation events: %+v", events)
	}
	if s.BeginAttempt(ctx, executor.AttemptKey{RunID: key.RunID, StepID: "protected", AttemptID: "blocked"}) == nil {
		t.Fatal("rejected target started")
	}
}
