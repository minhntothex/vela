package engine

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/minhntothex/vela/internal/executor"
	"github.com/minhntothex/vela/internal/storage"
	"github.com/minhntothex/vela/internal/workflow"
)

func controlFixture(t *testing.T) (*Scheduler, string, string) {
	t.Helper()
	d := feature(t)
	d.Steps = d.Steps[:2]
	path := filepath.Join(t.TempDir(), "vela.db")
	s, workspace, dir := setupRunAt(t, d, path)
	return &s, workspace, dir
}

func responding(fn func(context.Context, executor.Attempt) error) func(string, string) executor.Adapter {
	return func(string, string) executor.Adapter {
		return scriptedAgent{run: func(ctx context.Context, a executor.Attempt, emit func(executor.Event)) error {
			if err := fn(ctx, a); err != nil {
				return err
			}
			emit(executor.Event{Key: a.Key, Kind: executor.Terminal, Result: executor.Result{Status: executor.Completed, FinalResponse: "plan bytes\r\n"}})
			return nil
		}}
	}
}

func pauseFirst(t *testing.T, s *Scheduler) Execution {
	t.Helper()
	s.Adapter = responding(func(ctx context.Context, a executor.Attempt) error {
		if a.Key.StepID != "plan" {
			t.Fatal("advanced before resume")
		}
		check(t, s.Pause(ctx, "run"))
		c, err := s.Snapshots.LoadCheckpoint(ctx, "run")
		check(t, err)
		events, err := s.Snapshots.EventsAfter(ctx, "run", 2)
		check(t, err)
		if c.Status != Running || c.Steps[0].Status != Running || c.LastSequence != 3 || len(events) != 1 || events[0].Status != storage.PauseRequested {
			t.Fatal(c, events)
		}
		return nil
	})
	out, err := s.Run(t.Context(), "run")
	check(t, err)
	c, err := s.Snapshots.LoadCheckpoint(t.Context(), "run")
	check(t, err)
	if c.Status != Paused || c.NextStep != 1 || c.LastSequence != 5 || !reflect.DeepEqual(out.Run, c.Run) || c.Steps[1].Status != Pending {
		t.Fatal(c)
	}
	return out
}

func TestResumeOnceAfterReopen(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	d := feature(t)
	d.Steps = d.Steps[:2]
	path := filepath.Join(t.TempDir(), "vela.db")
	s, _, _ := setupRunAt(t, d, path)
	before := pauseFirst(t, &s)
	check(t, s.Snapshots.Close())
	db, err := storage.Open(ctx, path)
	check(t, err)
	defer db.Close()
	var calls atomic.Int32
	adapter := responding(func(ctx context.Context, a executor.Attempt) error {
		calls.Add(1)
		if a.Key.StepID != "implement" || !strings.HasSuffix(a.Prompt, "\nplan bytes\r\n\n") {
			return errors.New("wrong resumed step or prompt")
		}
		return nil
	})
	ready, goAhead := make(chan struct{}, 2), make(chan struct{})
	results := make(chan error, 2)
	for range 2 {
		go func() {
			runner := Scheduler{Snapshots: db, Artifacts: s.Artifacts, Adapter: adapter, CheckSurvivors: noSurvivors, RevalidateWorkspace: func(ctx context.Context, id, path string) error {
				ready <- struct{}{}
				select {
				case <-goAhead:
					return nil
				case <-ctx.Done():
					return ctx.Err()
				}
			}}
			out, err := runner.Resume(ctx, "run")
			if err == nil && (out.Status != Completed || !reflect.DeepEqual(before.Steps[0], out.Steps[0])) {
				err = errors.New("history changed")
			}
			results <- err
		}()
	}
	for range 2 {
		select {
		case <-ready:
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	close(goAhead)
	first, second := <-results, <-results
	if first == nil {
		first, second = second, first
	}
	if !errors.Is(first, storage.ErrStale) || second != nil || calls.Load() != 1 {
		t.Fatal(first, second, calls.Load())
	}
	c, err := db.LoadCheckpoint(ctx, "run")
	check(t, err)
	if c.Status != Completed || c.NextStep != 2 || c.LastSequence != 9 || len(c.Steps[1].Attempts) != 1 {
		t.Fatal(c)
	}
}

func TestResumeRejectsInvalidState(t *testing.T) {
	for _, name := range []string{"artifact", "workspace", "policy", "cancel during validation"} {
		t.Run(name, func(t *testing.T) {
			s, workspace, dir := controlFixture(t)
			pauseFirst(t, s)
			want := Paused
			switch name {
			case "artifact":
				alterArtifact(t, dir, "plan.md", true)
			case "workspace":
				check(t, os.Remove(workspace))
			case "policy":
				s.RevalidateWorkspace = func(context.Context, string, string) error { return errors.New("lease lost") }
			case "cancel during validation":
				want = Cancelled
				s.RevalidateWorkspace = func(ctx context.Context, id, path string) error { return s.Cancel(ctx, id) }
			}
			s.Adapter = responding(func(context.Context, executor.Attempt) error { t.Fatal("unexpected dispatch"); return nil })
			if _, err := s.Resume(t.Context(), "run"); err == nil {
				t.Fatal("invalid resume")
			}
			c, err := s.Snapshots.LoadCheckpoint(t.Context(), "run")
			check(t, err)
			if c.Status != want || c.NextStep != 1 || len(c.Steps[1].Attempts) != 0 {
				t.Fatal(c)
			}
		})
	}
}

func TestCancelBeatsPauseAndLateSuccess(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	s, _, _ := controlFixture(t)
	started := make(chan struct{})
	var calls atomic.Int32
	s.Adapter = responding(func(ctx context.Context, a executor.Attempt) error {
		if calls.Add(1) != 1 {
			return errors.New("extra dispatch")
		}
		close(started)
		<-ctx.Done()
		return nil
	})
	done := make(chan error, 1)
	go func() {
		out, err := s.Run(ctx, "run")
		if out.Status != Cancelled || len(out.Accepted) != 0 {
			err = errors.New("accepted late success")
		}
		done <- err
	}()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	check(t, s.Pause(ctx, "run"))
	check(t, s.Cancel(ctx, "run"))
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	c, err := s.Snapshots.LoadCheckpoint(ctx, "run")
	check(t, err)
	if c.Status != Cancelled || c.Steps[0].Attempts[0].Status != Cancelled || len(c.Artifacts) != 0 || len(c.Steps[1].Attempts) != 0 {
		t.Fatal(c)
	}
	if _, err = s.Resume(ctx, "run"); !errors.Is(err, storage.ErrStale) || calls.Load() != 1 {
		t.Fatal(err)
	}
}

func TestCancelBeforeDispatch(t *testing.T) {
	for _, resume := range []bool{false, true} {
		name := "start"
		if resume {
			name = "resume"
		}
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			s, _, _ := controlFixture(t)
			index := 0
			if resume {
				pauseFirst(t, s)
				index = 1
			}
			// Stop after the attempt commit, before the executor receives the adapter.
			s.Adapter = func(agent, profile string) executor.Adapter {
				check(t, s.Cancel(ctx, "run"))
				return responding(func(context.Context, executor.Attempt) error { t.Fatal("dispatched after cancel"); return nil })(agent, profile)
			}
			run := s.Run
			if resume {
				run = s.Resume
			}
			out, err := run(ctx, "run")
			if !errors.Is(err, context.Canceled) {
				t.Fatal(err)
			}
			c, err := s.Snapshots.LoadCheckpoint(ctx, "run")
			check(t, err)
			if c.Status != Cancelled || c.NextStep != index || c.Steps[index].Attempts[0].Status != Cancelled || !reflect.DeepEqual(out.Run, c.Run) {
				t.Fatal(c)
			}
		})
	}
}

func TestCancelRequestCommittedBeforeSignal(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	path := filepath.Join(t.TempDir(), "vela.db")
	s, _, _ := setupRunAt(t, feature(t), path)
	db, err := sql.Open("sqlite", path)
	check(t, err)
	defer db.Close()
	_, err = db.Exec(`CREATE TRIGGER reject_request BEFORE INSERT ON run_events
  WHEN NEW.status='cancel_requested' BEGIN SELECT RAISE(ABORT,'blocked'); END`)
	check(t, err)
	s.Adapter = responding(func(active context.Context, a executor.Attempt) error {
		if a.Key.StepID != "plan" {
			t.Fatal("next step dispatched")
		}
		if err := s.Cancel(ctx, "run"); err == nil || active.Err() != nil {
			t.Fatal("failed request signalled worker")
		}
		_, err := db.Exec("DROP TRIGGER reject_request")
		check(t, err)
		check(t, s.Cancel(ctx, "run"))
		if !errors.Is(active.Err(), context.Canceled) {
			t.Fatal("worker still active")
		}
		// The separate connection must see a run-level request while cleanup
		// is in progress. The attempt and run have not yet reached a terminal.
		var count int
		err = db.QueryRowContext(ctx, `SELECT count(*) FROM workflow_runs r JOIN run_events e USING(run_id)
   JOIN step_attempts a USING(run_id) WHERE r.run_id='run' AND r.status='running'
   AND a.status='running' AND e.sequence=r.last_sequence AND e.sequence=3
   AND e.status='cancel_requested' AND e.step_id IS NULL AND e.attempt_id IS NULL`).Scan(&count)
		check(t, err)
		if count != 1 {
			t.Fatal("missing committed cancellation request")
		}
		return errors.Join(context.Canceled, executor.ErrCleanup)
	})
	out, err := s.Run(ctx, "run")
	if !errors.Is(err, executor.ErrCleanup) || out.Status != Failed {
		t.Fatal(out, err)
	}
	c, err := s.Snapshots.LoadCheckpoint(ctx, "run")
	check(t, err)
	if !reflect.DeepEqual(out.Run, c.Run) || c.Steps[0].Attempts[0].Reason != "cleanup failed" || c.Steps[1].Status != Pending {
		t.Fatal(c)
	}
}

func TestCancelActiveCommand(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	d := feature(t)
	d.Steps = []workflow.Step{
		{ID: "active", Type: workflow.Command, Executable: "/bin/sh", Args: []string{"-c", "touch started && exec /bin/sleep 20"}},
		{ID: "later", Type: workflow.Command, Executable: "/usr/bin/touch", Args: []string{"later"}},
	}
	s, root, _ := setupRun(t, d)
	done := make(chan error, 1)
	go func() { _, err := s.Run(ctx, "run"); done <- err }()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		if _, err := os.Stat(filepath.Join(root, "started")); err == nil {
			break
		}
		select {
		case <-ticker.C:
		case err := <-done:
			t.Fatalf("command ended before cancel: %v", err)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	check(t, s.Cancel(ctx, "run"))
	if err := <-done; !errors.Is(err, context.Canceled) || errors.Is(err, executor.ErrCleanup) {
		t.Fatal(err)
	}
	c, err := s.Snapshots.LoadCheckpoint(ctx, "run")
	check(t, err)
	if c.Status != Cancelled || c.Steps[0].Attempts[0].Status != Cancelled || len(c.Steps[1].Attempts) != 0 {
		t.Fatal(c)
	}
	if _, err := os.Stat(filepath.Join(root, "later")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("later command executed")
	}
}

func TestSkipFailedAttemptPreservesHistory(t *testing.T) {
	d := feature(t)
	d.Steps = d.Steps[:2]
	d.Steps[0].Outputs = nil
	d.Steps[1].Prompt = "independent"
	s, _, _ := setupRun(t, d)
	ctx := t.Context()
	s.Adapter = terminalAgent(func(a executor.Attempt) executor.Status {
		if a.Key.StepID == "plan" {
			return executor.Failed
		}
		return executor.Completed
	})
	failed, err := s.Run(ctx, "run")
	if err == nil || failed.Status != Failed {
		t.Fatal(failed)
	}
	if err = s.Skip(ctx, "run", "plan", 4); !errors.Is(err, storage.ErrStale) {
		t.Fatal("missing policy accepted")
	}
	s.AllowSkip = func(id, step string) bool { return id == "run" && step == "plan" }
	if err = s.Skip(ctx, "run", "plan", 3); !errors.Is(err, storage.ErrStale) {
		t.Fatal("stale skip")
	}
	check(t, s.Skip(ctx, "run", "plan", 4))
	out, err := s.Resume(ctx, "run")
	check(t, err)
	if out.Status != Completed || out.Steps[0].Status != Skipped || !reflect.DeepEqual(out.Steps[0].Attempts, failed.Steps[0].Attempts) {
		t.Fatal(out)
	}
}

// Model only the committed cursor supplied by the decision service. No
// decision tables or provider calls are involved in these scheduler tests.
func gateCursor(t *testing.T, intervening ...workflow.Step) (*Scheduler, string) {
	t.Helper()
	d := feature(t)
	d.Steps = d.Steps[4:]
	d.Steps[0].Evidence = nil
	d.Steps[1].Executable = "/usr/bin/touch"
	d.Steps[1].Args = []string{"{{ project.context.marker }}"}
	d.Steps = append(append(d.Steps[:1:1], intervening...), d.Steps[1])
	path := filepath.Join(t.TempDir(), "vela.db")
	s, root, _ := setupRunAt(t, d, path)
	s.ContextFiles = map[string]string{"marker": "name"}
	check(t, os.WriteFile(filepath.Join(root, "name"), []byte("summary"), 0600))
	ctx := t.Context()
	out, err := s.Run(ctx, "run")
	check(t, err)
	if out.Status != AwaitingApproval {
		t.Fatal(out)
	}
	if _, err = s.ContinueAfterGate(ctx, "run"); !errors.Is(err, storage.ErrStale) {
		t.Fatal("continued before approval")
	}
	db, err := sql.Open("sqlite", path)
	check(t, err)
	defer db.Close()
	_, err = db.Exec(`BEGIN;
 UPDATE step_runs SET status='completed' WHERE step_id='approve';
 UPDATE workflow_runs SET status='running',next_step=1,last_sequence=5 WHERE run_id='run';
 INSERT INTO run_events(run_id,sequence,step_id,status) VALUES ('run',4,'approve','completed'),('run',5,NULL,'running');
 COMMIT;`)
	check(t, err)
	return &s, root
}

func TestDirectDispatchRequiresReview(t *testing.T) {
	ctx := t.Context()
	s, root := gateCursor(t)
	snap, err := s.Snapshots.LoadRunSnapshot(ctx, "run")
	check(t, err)
	c, err := s.Snapshots.LoadCheckpoint(ctx, "run")
	check(t, err)
	out, err := s.restore(ctx, snap, c)
	check(t, err)
	stopped, err := s.dispatch(ctx, snap, out, c.NextStep, nil)
	if !errors.Is(err, ErrReviewRequired) || stopped.Status != Paused {
		t.Fatal(stopped, err)
	}
	after, err := s.Snapshots.LoadCheckpoint(ctx, "run")
	check(t, err)
	if !reflect.DeepEqual(stopped.Run, after.Run) || after.Steps[1].Status != Pending || len(after.Steps[1].Attempts) != 0 {
		t.Fatal(after)
	}
	if _, err := os.Stat(filepath.Join(root, "summary")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("protected command executed without a hook")
	}
}

func TestContinueAfterGateKeepsInterveningStep(t *testing.T) {
	s, root := gateCursor(t, workflow.Step{ID: "middle", Type: workflow.Command, Executable: "/usr/bin/touch", Args: []string{"middle"}})
	calls := 0
	s.Revalidate = func(ctx context.Context, id, target string) error {
		calls++
		if target != "summary" {
			t.Fatal(target)
		}
		_, err := os.Stat(filepath.Join(root, "middle"))
		return err
	}
	out, err := s.ContinueAfterGate(t.Context(), "run")
	check(t, err)
	if calls != 1 || out.Status != Completed || len(out.Steps[1].Attempts) != 1 || len(out.Steps[2].Attempts) != 1 {
		t.Fatal(out)
	}
}

func TestCancelApprovedBoundary(t *testing.T) {
	for _, phase := range []string{"before continuation", "during preparation", "other active attempt"} {
		t.Run(phase, func(t *testing.T) {
			ctx := t.Context()
			s, root := gateCursor(t)
			checks := 0
			s.Revalidate = func(context.Context, string, string) error { checks++; return nil }
			before, err := s.Snapshots.LoadCheckpoint(ctx, "run")
			check(t, err)
			switch phase {
			case "before continuation":
				check(t, s.Cancel(ctx, "run"))
			case "during preparation":
				s.RevalidateWorkspace = func(ctx context.Context, id, path string) error {
					check(t, s.Cancel(ctx, id))
					return nil
				}
			case "other active attempt":
				key := executor.AttemptKey{RunID: "run", StepID: "summary", AttemptID: "owned"}
				check(t, s.Snapshots.BeginAttempt(ctx, key))
				if err := s.Cancel(ctx, "run"); !errors.Is(err, storage.ErrStale) {
					t.Fatal("cancelled another worker", err)
				}
				active, err := s.Snapshots.LoadCheckpoint(ctx, "run")
				check(t, err)
				if active.Status != Running || active.Steps[1].Status != Running || active.LastSequence != before.LastSequence+1 {
					t.Fatal(active)
				}
				return
			}
			if _, err := s.ContinueAfterGate(ctx, "run"); !errors.Is(err, storage.ErrStale) || checks != 0 {
				t.Fatal("continued after cancellation", err, checks)
			}
			after, err := s.Snapshots.LoadCheckpoint(ctx, "run")
			check(t, err)
			if after.Status != Cancelled || after.NextStep != 1 || !reflect.DeepEqual(before.Steps[0], after.Steps[0]) ||
				after.Steps[1].Status != Cancelled || len(after.Steps[1].Attempts) != 0 || after.LastSequence != before.LastSequence+2 {
				t.Fatal(after)
			}
			if _, err := os.Stat(filepath.Join(root, "summary")); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("protected command ran")
			}
		})
	}
}

func TestConcurrentGateContinuation(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	s, root := gateCursor(t)
	verified := make(chan struct{}, 2)
	release := make(chan struct{})
	results := make(chan error, 2)
	// Make both schedulers validate the same pending target before either
	// reaches BeginAttempt. Only the database transaction can choose a winner.
	for range 2 {
		go func() {
			runner := Scheduler{Snapshots: s.Snapshots, Artifacts: s.Artifacts, ContextFiles: s.ContextFiles,
				Revalidate: func(ctx context.Context, id, target string) error {
					verified <- struct{}{}
					select {
					case <-release:
						return nil
					case <-ctx.Done():
						return ctx.Err()
					}
				},
			}
			_, err := runner.ContinueAfterGate(ctx, "run")
			results <- err
		}()
	}
	for range 2 {
		select {
		case <-verified:
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	close(release)
	first, second := <-results, <-results
	if first == nil {
		first, second = second, first
	}
	if !errors.Is(first, storage.ErrStale) || second != nil {
		t.Fatal(first, second)
	}
	c, err := s.Snapshots.LoadCheckpoint(ctx, "run")
	check(t, err)
	if c.Status != Completed || c.NextStep != 2 || len(c.Steps[1].Attempts) != 1 || c.LastSequence != 8 {
		t.Fatal(c)
	}
	_, err = os.Stat(filepath.Join(root, "summary"))
	check(t, err)
}

func TestProtectedDispatch(t *testing.T) {
	for _, mode := range []string{"missing", "stale", "pause", "cancel", "cancel event", "valid"} {
		t.Run(mode, func(t *testing.T) {
			ctx := t.Context()
			s, root := gateCursor(t)
			stale := errors.New("stale evidence")
			calls := 0
			if mode != "missing" {
				s.Revalidate = func(ctx context.Context, id, target string) error {
					calls++
					if id != "run" || target != "summary" {
						t.Fatal(id, target)
					}
					c, err := s.Snapshots.LoadCheckpoint(ctx, id)
					check(t, err)
					if c.Status != Running || c.NextStep != 1 || len(c.Steps[1].Attempts) != 0 {
						t.Fatal(c)
					}
					switch mode {
					case "stale":
						return stale
					case "pause":
						return s.Pause(ctx, id)
					case "cancel":
						return s.Cancel(ctx, id)
					case "cancel event":
						// Deliberately omit the process signal. The write transaction
						// must still see the request and refuse to start the attempt.
						return s.Snapshots.RequestControl(ctx, id, storage.CancelRequested, true)
					case "valid":
						// Removing the context file proves resolution preceded the hook.
						return os.Remove(filepath.Join(root, "name"))
					}
					return nil
				}
			}
			out, err := s.ContinueAfterGate(ctx, "run")
			if mode != "missing" && calls != 1 {
				t.Fatal(calls)
			}
			c, loadErr := s.Snapshots.LoadCheckpoint(ctx, "run")
			check(t, loadErr)
			if !reflect.DeepEqual(c.Run, out.Run) {
				t.Fatal(c, out, err)
			}
			_, markerErr := os.Stat(filepath.Join(root, "summary"))
			if mode == "valid" {
				check(t, err)
				check(t, markerErr)
				if c.Status != Completed || len(c.Steps[1].Attempts) != 1 {
					t.Fatal(c)
				}
				if _, err := s.ContinueAfterGate(ctx, "run"); !errors.Is(err, storage.ErrStale) {
					t.Fatal("duplicate dispatch")
				}
				return
			}
			if !errors.Is(markerErr, os.ErrNotExist) || len(c.Steps[1].Attempts) != 0 {
				t.Fatal("unverified dispatch")
			}
			if strings.HasPrefix(mode, "cancel") {
				if c.Status != Cancelled || !errors.Is(err, context.Canceled) {
					t.Fatal(c, err)
				}
				return
			}
			if c.Status != Paused || c.Steps[1].Status != Pending {
				t.Fatal(c, err)
			}
			if mode == "pause" {
				check(t, err)
			} else if !errors.Is(err, ErrReviewRequired) || mode == "stale" && !errors.Is(err, stale) {
				t.Fatal(err)
			}
			s.Revalidate = func(context.Context, string, string) error { return stale }
			if _, err = s.Resume(ctx, "run"); !errors.Is(err, stale) {
				t.Fatal("resume bypassed review", err)
			}
			s.Revalidate = func(context.Context, string, string) error { return nil }
			resumed, err := s.Resume(ctx, "run")
			check(t, err)
			if resumed.Status != Completed || len(resumed.Steps[1].Attempts) != 1 {
				t.Fatal(resumed)
			}
		})
	}
}

func TestCancelApprovalAndDenySkip(t *testing.T) {
	d := feature(t)
	d.Steps = []workflow.Step{d.Steps[0], d.Steps[4], d.Steps[5]}
	d.Steps[1].Evidence = nil
	s, _, _ := setupRun(t, d)
	pauseFirst(t, &s)
	s.AllowSkip = func(string, string) bool { return true }
	ctx := t.Context()
	if err := s.Skip(ctx, "run", "approve", 5); !errors.Is(err, storage.ErrStale) {
		t.Fatal(err)
	}
	out, err := s.Resume(ctx, "run")
	check(t, err)
	if out.Status != AwaitingApproval {
		t.Fatal(out)
	}
	check(t, s.Cancel(ctx, "run"))
	c, err := s.Snapshots.LoadCheckpoint(ctx, "run")
	check(t, err)
	if c.Status != Cancelled || c.Steps[1].Status != Cancelled || c.Steps[2].Status != Pending {
		t.Fatal(c)
	}
	if err := s.Snapshots.BeginAttempt(ctx, executor.AttemptKey{RunID: "run", StepID: "summary", AttemptID: "bad"}); !errors.Is(err, storage.ErrStale) {
		t.Fatal(err)
	}
}
