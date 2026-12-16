package engine

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/minhntothex/vela/internal/executor"
	"github.com/minhntothex/vela/internal/storage"
)

func TestDispatchRequiresCommit(t *testing.T) {
	for _, tc := range []struct {
		name, condition string
		calls           int
		sequence        int64
	}{
		{"attempt", "NEW.status='running'", 0, 1},
		{"outcome", "NEW.status='completed'", 1, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			path := filepath.Join(t.TempDir(), "vela.db")
			s, _, _ := setupRunAt(t, feature(t), path)
			db, err := sql.Open("sqlite", path)
			check(t, err)
			defer db.Close()
			_, err = db.Exec(`CREATE TRIGGER interrupt BEFORE INSERT ON run_events
     WHEN NEW.attempt_id IS NOT NULL AND ` + tc.condition + `
     BEGIN SELECT RAISE(ABORT,'test interruption'); END`)
			check(t, err)
			calls := 0
			s.Adapter = func(agent, profile string) executor.Adapter {
				return scriptedAgent{run: func(ctx context.Context, a executor.Attempt, emit func(executor.Event)) error {
					calls++
					checkpoint, err := s.Snapshots.LoadCheckpoint(ctx, "run")
					check(t, err)
					if a.Key.StepID != "plan" || checkpoint.Status != Running || checkpoint.NextStep != 0 ||
						len(checkpoint.Steps) != 6 || checkpoint.Steps[0].Status != Running ||
						!reflect.DeepEqual(checkpoint.Steps[0].Attempts, []Attempt{{ID: a.Key.AttemptID, Status: Running}}) {
						t.Fatalf("attempt not committed before dispatch: %+v", checkpoint)
					}
					emit(executor.Event{Kind: executor.Terminal, Key: a.Key, Result: executor.Result{Status: executor.Completed, FinalResponse: "plan"}})
					return nil
				}}
			}
			out, err := s.Run(ctx, "run")
			if err == nil || calls != tc.calls || len(out.Accepted) != 0 || out.Steps[1].Status != Pending {
				t.Fatalf("calls %d, %+v, %v", calls, out, err)
			}
			check(t, db.Close())
			check(t, s.Snapshots.Close())
			s.Snapshots, err = storage.Open(ctx, path)
			check(t, err)
			defer s.Snapshots.Close()
			c, err := s.Snapshots.LoadCheckpoint(ctx, "run")
			check(t, err)
			if !reflect.DeepEqual(c.Run, out.Run) || c.LastSequence != tc.sequence || c.NextStep != 0 || len(c.Artifacts) != 0 {
				t.Fatalf("partial outcome %+v", c)
			}
			if _, err = s.Run(ctx, "run"); err == nil || calls != tc.calls {
				t.Fatal("replayed interrupted run")
			}
		})
	}
}

func TestAttemptReasonsMatchCheckpoint(t *testing.T) {
	const detail = "synthetic private detail"
	for _, tc := range []struct {
		reason string
		status Status
		cause  error
	}{
		{"failed", Failed, errors.New("agent failed")},
		{"timeout", Failed, context.DeadlineExceeded},
		{"cancelled", Cancelled, context.Canceled},
		{"cleanup failed", Failed, executor.ErrCleanup},
	} {
		t.Run(tc.reason, func(t *testing.T) {
			s, _, _ := setupRun(t, feature(t))
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			s.Adapter = func(agent, profile string) executor.Adapter {
				return scriptedAgent{run: func(context.Context, executor.Attempt, func(executor.Event)) error {
					if tc.status == Cancelled {
						cancel()
					}
					return errors.Join(tc.cause, errors.New(detail))
				}}
			}
			out, err := s.Run(ctx, "run")
			if !errors.Is(err, tc.cause) || out.Status != tc.status {
				t.Fatal("lost cause or incorrect run status")
			}
			c, err := s.Snapshots.LoadCheckpoint(t.Context(), "run")
			check(t, err)
			for _, run := range []Run{out.Run, c.Run} {
				reason := run.Steps[0].Attempts[0].Reason
				if strings.Contains(reason, detail) {
					t.Fatal("private diagnostic in attempt record")
				}
				if reason != tc.reason {
					t.Fatalf("expected reason %q", tc.reason)
				}
			}
			if !reflect.DeepEqual(out.Run, c.Run) || c.NextStep != 0 || c.LastSequence != 4 {
				t.Fatal("returned run differs from committed checkpoint")
			}
		})
	}
}
