package engine

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/minhntothex/vela/internal/executor"
	"github.com/minhntothex/vela/internal/storage"
	"github.com/minhntothex/vela/internal/workflow"
	"github.com/minhntothex/vela/internal/workspace"
)

func noSurvivors(context.Context, string, string) error { return nil }

func terminalAgent(result func(executor.Attempt) executor.Status) func(string, string) executor.Adapter {
	return func(string, string) executor.Adapter {
		return scriptedAgent{run: func(_ context.Context, a executor.Attempt, emit func(executor.Event)) error {
			status := result(a)
			emit(executor.Event{Key: a.Key, Kind: executor.Terminal, Result: executor.Result{Status: status, FinalResponse: "result " + a.Key.StepID, Reason: "synthetic failure"}})
			return nil
		}}
	}
}

func reopenRun(t *testing.T, s *Scheduler, path string) {
	t.Helper()
	check(t, s.Snapshots.Close())
	db, err := storage.Open(t.Context(), path)
	check(t, err)
	t.Cleanup(func() { db.Close() })
	s.Snapshots = db
}

func TestRetryBudgetAndPreservedAttempts(t *testing.T) {
	for _, mode := range []string{"default", "no repeatability", "repeatable", "exhausted", "dirty", "unresolved", "cleanup", "interrupted"} {
		t.Run(mode, func(t *testing.T) {
			ctx := t.Context()
			d := feature(t)
			d.Steps = d.Steps[:1]
			if mode != "default" {
				d.Steps[0].Retry = &workflow.Retry{MaxAttempts: 2}
			}
			if mode == "unresolved" || mode == "cleanup" {
				d.Steps[0].Outputs = nil
			}
			s, root, _ := setupRun(t, d)
			s.AllowSkip = func(string, string) bool { return true }
			if mode != "no repeatability" {
				s.Repeatable = func(string, string) bool { return true }
			}
			calls := 0
			s.Adapter = terminalAgent(func(a executor.Attempt) executor.Status {
				calls++
				if mode == "dirty" {
					check(t, os.WriteFile(filepath.Join(root, "change"), []byte("edit"), 0600))
				}
				if mode == "interrupted" {
					return executor.Interrupted
				}
				if calls == 1 || mode == "exhausted" {
					return executor.Failed
				}
				return executor.Completed
			})
			if mode == "unresolved" || mode == "cleanup" {
				s.Adapter = responding(func(context.Context, executor.Attempt) error {
					calls++
					if mode == "cleanup" {
						return executor.ErrCleanup
					}
					return errors.New("disconnected")
				})
			}
			out, err := s.Run(ctx, "run")
			c, readErr := s.Snapshots.LoadCheckpoint(ctx, "run")
			check(t, readErr)
			if !reflect.DeepEqual(out.Run, c.Run) {
				t.Fatal(out, c)
			}
			if mode == "repeatable" || mode == "exhausted" {
				if calls != 2 || (mode == "exhausted") != (err != nil) {
					t.Fatal(calls, out, err)
				}
			} else {
				if calls != 1 || err == nil {
					t.Fatal(calls, out, err)
				}
				switch mode {
				case "cleanup", "unresolved", "interrupted":
					if _, err := s.Retry(ctx, "run", "plan", c.LastSequence); err == nil {
						t.Fatal("unsafe retry")
					}
					if _, err := s.Rerun(ctx, storage.RerunRequest{ParentID: "run", RunID: "child", StepID: "plan", Sequence: c.LastSequence}); err == nil || calls != 1 {
						t.Fatal("unsafe rerun")
					}
					if err := s.Skip(ctx, "run", "plan", c.LastSequence); err == nil {
						t.Fatal("unsafe skip")
					}
					return
				case "dirty":
					return
				}
				out, err = s.Retry(ctx, "run", "plan", c.LastSequence)
				check(t, err)
				if _, err := s.Retry(ctx, "run", "plan", c.LastSequence); !errors.Is(err, storage.ErrStale) {
					t.Fatal(err)
				}
			}
			a := out.Steps[0].Attempts
			if len(a) != 2 || a[0].ID == a[1].ID || a[0].Status != Failed || calls != 2 {
				t.Fatal(a)
			}
			if mode != "exhausted" && (out.Status != Completed || out.Accepted["plan"].AttemptID != a[1].ID) {
				t.Fatal(out)
			}
		})
	}
}

func TestProviderReasonSurvivesRetry(t *testing.T) {
	d := feature(t)
	d.Steps = d.Steps[:1]
	d.Steps[0].Retry = &workflow.Retry{MaxAttempts: 2}
	s, _, _ := setupRun(t, d)
	s.LogSecrets = []string{"private"}
	s.Repeatable = func(string, string) bool { return true }
	s.Adapter = terminalAgent(func(a executor.Attempt) executor.Status {
		a.ProviderError("unsupported model private " + a.Workspace)
		return executor.Failed
	})
	out, err := s.Run(t.Context(), "run")
	if err == nil || strings.Contains(err.Error(), "private") {
		t.Fatal(err)
	}
	detail, e := s.Snapshots.LoadRunDetail(t.Context(), "run")
	check(t, e)
	attempts := detail.Steps[0].Attempts
	if len(attempts) != 2 {
		t.Fatal(attempts)
	}
	for i, a := range attempts {
		if a.Reason != "Agent: unsupported model [REDACTED] [REDACTED]" || a.Reason != out.Steps[0].Attempts[i].Reason {
			t.Fatal(a)
		}
	}
}

func TestRetryBlockedByPolicyTimeEdit(t *testing.T) {
	d := feature(t)
	d.Steps = d.Steps[:1]
	d.Steps[0].Retry = &workflow.Retry{MaxAttempts: 2}
	s, root, _ := setupRun(t, d)
	calls := 0
	s.Adapter = terminalAgent(func(executor.Attempt) executor.Status { calls++; return executor.Failed })
	s.Repeatable = func(string, string) bool {
		check(t, os.WriteFile(filepath.Join(root, "external"), []byte("edit"), 0600))
		return true
	}
	out, err := s.Run(t.Context(), "run")
	c, readErr := s.Snapshots.LoadCheckpoint(t.Context(), "run")
	check(t, readErr)
	if !errors.Is(err, workspace.ErrChanged) || calls != 1 || c.Status != Failed || len(c.Steps[0].Attempts) != 1 || c.Steps[0].Attempts[0].Status != Failed || !reflect.DeepEqual(c.Run, out.Run) {
		t.Fatal(calls, c, err)
	}
}

// Hold only the filesystem walk, never SQLite or the adapter.
type heldScan struct {
	context.Context
	once             sync.Once
	entered, release chan struct{}
}

func (h *heldScan) Err() error {
	var pc [16]uintptr
	n := runtime.Callers(2, pc[:])
	frames := runtime.CallersFrames(pc[:n])
	for {
		frame, more := frames.Next()
		if strings.Contains(frame.Function, "/workspace.scan.") {
			h.once.Do(func() {
				close(h.entered)
				select {
				case <-h.release:
				case <-h.Done():
				}
			})
			break
		}
		if !more {
			break
		}
	}
	return h.Context.Err()
}

func TestCancelWhileAnotherRunScans(t *testing.T) {
	ctx, stop := context.WithTimeout(t.Context(), 10*time.Second)
	defer stop()
	d := feature(t)
	d.Steps = d.Steps[:1]
	s, _, _ := setupRun(t, d)
	_, err := s.Snapshots.CreateRunSnapshot(ctx, "other", "v", t.TempDir(), workflow.NonsecretInputs{"task": "other"})
	check(t, err)
	started, signalled := make(chan struct{}), make(chan struct{})
	s.Adapter = responding(func(ctx context.Context, a executor.Attempt) error {
		if a.Key.RunID == "run" {
			close(started)
			<-ctx.Done()
			close(signalled)
			return ctx.Err()
		}
		return nil
	})
	first, second, cancelled := make(chan error, 1), make(chan error, 1), make(chan error, 1)
	go func() { _, err := s.Run(ctx, "run"); first <- err }()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	hold := &heldScan{Context: ctx, entered: make(chan struct{}), release: make(chan struct{})}
	go func() { _, err := s.Run(hold, "other"); second <- err }()
	select {
	case <-hold.entered:
	case err := <-second:
		t.Fatal("scan not held", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	go func() { cancelled <- s.Cancel(ctx, "run") }()
	timer := time.NewTimer(2 * time.Second)
	defer timer.Stop()
	select {
	case err := <-cancelled:
		if err != nil {
			t.Error(err)
		}
	case <-timer.C:
		t.Error("cancel blocked by unrelated scan")
	}
	select {
	case <-signalled:
	case <-time.After(2 * time.Second):
		t.Error("adapter did not receive cancellation during scan")
	}
	close(hold.release)
	check(t, <-second)
	if err := <-first; !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestScanDeadlineStillCommitsUnknownOutcome(t *testing.T) {
	d := feature(t)
	d.Steps = d.Steps[:1]
	d.Steps[0].Retry = &workflow.Retry{MaxAttempts: 2}
	s, _, _ := setupRun(t, d)
	s.ScanTimeout = time.Nanosecond
	s.Repeatable = func(string, string) bool { return true }
	calls := 0
	s.Adapter = terminalAgent(func(executor.Attempt) executor.Status { calls++; return executor.Completed })
	ctx := t.Context()
	out, err := s.Run(ctx, "run")
	c, readErr := s.Snapshots.LoadCheckpoint(ctx, "run")
	check(t, readErr)
	if !errors.Is(err, context.DeadlineExceeded) || c.Status != Failed || !c.Uncertain || len(c.Artifacts) != 0 || !reflect.DeepEqual(c.Run, out.Run) || len(c.Steps[0].Attempts) != 1 || c.Steps[0].Attempts[0].Reason != "timeout" {
		t.Fatal(out, c, err)
	}
	if _, err = s.Retry(ctx, "run", "plan", c.LastSequence); !errors.Is(err, ErrUnknownOutcome) || calls != 1 {
		t.Fatal(calls, err)
	}
}

func TestRecoveryNeverReplays(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "runs.db")
	s, root, _ := setupRunAt(t, feature(t), path)
	s.Adapter = responding(func(context.Context, executor.Attempt) error { t.Fatal("unexpected replay"); return nil })
	_, err := s.Snapshots.StartRun(ctx, "run")
	check(t, err)
	k := executor.AttemptKey{RunID: "run", StepID: "plan", AttemptID: "abandoned"}
	check(t, s.Snapshots.BeginAttempt(ctx, k))
	reopenRun(t, &s, path)
	if _, err = s.Recover(ctx, "run"); !errors.Is(err, workspace.ErrUnverified) {
		t.Fatal(err)
	}
	s.CheckSurvivors = func(context.Context, string, string) error { return workspace.ErrBusy }
	if _, err = s.Recover(ctx, "run"); !errors.Is(err, workspace.ErrBusy) {
		t.Fatal(err)
	}
	c, err := s.Snapshots.LoadCheckpoint(ctx, "run")
	check(t, err)
	if c.Status != Running || c.LastSequence != 2 {
		t.Fatal(c)
	}
	lease, err := workspace.Acquire(root, "run", feature(t).Steps, nil)
	check(t, err)
	defer lease.Release(true)
	s.RevalidateWorkspace = func(context.Context, string, string) error { return lease.Check() }
	s.CheckSurvivors = noSurvivors
	c, err = s.Recover(ctx, "run")
	if !errors.Is(err, ErrUnknownOutcome) || c.Status != Interrupted || c.Steps[0].Attempts[0].Status != Interrupted || c.LastSequence != 4 {
		t.Fatal(c, err)
	}
	if err = s.Snapshots.FinishAttempt(ctx, k, Failed, nil, nil); !errors.Is(err, storage.ErrStale) {
		t.Fatal("accepted late completion")
	}
	if _, err = s.Resume(ctx, "run"); err == nil {
		t.Fatal("resumed interrupted attempt")
	}
	reopenRun(t, &s, path)
	again, err := s.Recover(ctx, "run")
	if !errors.Is(err, ErrUnknownOutcome) || !reflect.DeepEqual(again, c) {
		t.Fatal(again, err)
	}
}

func TestRecoveryAtPendingBoundary(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "db")
	s, _, _ := setupRunAt(t, feature(t), path)
	pauseFirst(t, &s)
	c, err := s.Snapshots.LoadCheckpoint(ctx, "run")
	check(t, err)
	check(t, s.Snapshots.ResumeRun(ctx, "run", c.LastSequence))
	reopenRun(t, &s, path)
	s.CheckSurvivors = noSurvivors
	restored, err := s.Recover(ctx, "run")
	check(t, err)
	if restored.Status != Paused || restored.NextStep != 1 || !reflect.DeepEqual(c.Run, restored.Run) {
		t.Fatal(restored)
	}
}

func TestRecoveryWorkspaceAndArtifacts(t *testing.T) {
	for _, mode := range []string{"workspace", "artifact", "unchanged"} {
		t.Run(mode, func(t *testing.T) {
			ctx := t.Context()
			path := filepath.Join(t.TempDir(), "db")
			d := feature(t)
			d.Steps = d.Steps[:2]
			s, root, dir := setupRunAt(t, d, path)
			before := pauseFirst(t, &s)
			reopenRun(t, &s, path)
			s.CheckSurvivors = noSurvivors
			if mode == "workspace" {
				check(t, os.WriteFile(filepath.Join(root, "changed"), nil, 0600))
			}
			if mode == "artifact" {
				alterArtifact(t, dir, "plan.md", true)
			}
			recovered, err := s.Recover(ctx, "run")
			if !reflect.DeepEqual(before.Run, recovered.Run) {
				t.Fatal(recovered)
			}
			if mode != "unchanged" {
				if err == nil {
					t.Fatal("invalid evidence")
				}
				if _, err = s.Resume(ctx, "run"); err == nil {
					t.Fatal("resumed invalid checkpoint")
				}
				return
			}
			check(t, err)
			s.Adapter = terminalAgent(func(a executor.Attempt) executor.Status {
				if a.Key.StepID != "implement" {
					t.Fatal("replayed plan")
				}
				return executor.Completed
			})
			out, err := s.Resume(ctx, "run")
			check(t, err)
			if out.Status != Completed {
				t.Fatal(out)
			}
		})
	}
}

func TestRunAgainRequiresReviewedSnapshot(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "runs.db")
	d := feature(t)
	d.Steps = d.Steps[:1]
	s, root, _ := setupRunAt(t, d, path)
	var prompts []string
	s.Adapter = responding(func(_ context.Context, a executor.Attempt) error {
		prompts = append(prompts, a.Prompt)
		return nil
	})
	parent, err := s.Run(ctx, "run")
	check(t, err)
	reviewed, err := s.Snapshots.CreateRunSnapshot(ctx, "again", "v", root, workflow.NonsecretInputs{"task": "reviewed"})
	check(t, err)
	reviewed.Frozen.Inputs["task"] = "changed"
	if _, err = s.RunAgain(ctx, reviewed); !errors.Is(err, storage.ErrStale) {
		t.Fatal(err)
	}
	reviewed.Frozen.Inputs["task"] = "reviewed"
	fresh, err := s.RunAgain(ctx, reviewed)
	check(t, err)
	if fresh.Status != Completed || fresh.Accepted["plan"].AttemptID == parent.Accepted["plan"].AttemptID || len(prompts) != 2 || !strings.HasSuffix(prompts[1], "reviewed\n") {
		t.Fatal(fresh)
	}
	if _, err = s.RunAgain(ctx, reviewed); err == nil || len(prompts) != 2 {
		t.Fatal("duplicate run again")
	}
	reopenRun(t, &s, path)
	s.CheckSurvivors = noSurvivors
	c, err := s.Recover(ctx, "again")
	check(t, err)
	if !reflect.DeepEqual(fresh.Run, c.Run) || len(prompts) != 2 {
		t.Fatal("completed checkpoint changed")
	}
}

func TestRerunUsesOriginalEvidenceAndFreshGate(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "runs.db")
	d := feature(t)
	d.Steps[2].Executable = "/usr/bin/printf"
	d.Steps[2].Args = []string{"test passed"}
	d.Steps[5].Executable = "/usr/bin/touch"
	d.Steps[5].Args = []string{"summary"}
	s, root, dir := setupRunAt(t, d, path)
	const feedback = "revise {{ inputs.task }}"
	var calls []string
	s.Adapter = terminalAgent(func(a executor.Attempt) executor.Status {
		calls = append(calls, a.Key.RunID+"/"+a.Key.StepID)
		if a.Key.RunID == "child" && a.Key.StepID == "implement" && (!strings.Contains(a.Prompt, "result plan") || !strings.HasSuffix(a.Prompt, feedback)) {
			t.Fatal("lost literal feedback or plan")
		}
		return executor.Completed
	})
	parent, err := s.Run(ctx, "run")
	check(t, err)
	decisions := Decisions{Store: s.Snapshots, Artifacts: s.Artifacts}
	gate, err := decisions.OpenGate(ctx, "run", "approve", time.Now().Add(time.Hour))
	check(t, err)
	reopenRun(t, &s, path)
	s.CheckSurvivors = noSurvivors
	decisions.Store = s.Snapshots
	restored, err := s.Recover(ctx, "run")
	check(t, err)
	if !reflect.DeepEqual(parent.Run, restored.Run) {
		t.Fatal(restored)
	}
	check(t, decisions.DecideGate(ctx, gate, storage.Rejected, feedback))
	c, err := s.Snapshots.LoadCheckpoint(ctx, "run")
	check(t, err)
	req := storage.RerunRequest{RunID: "child", ParentID: "run", StepID: "implement", Sequence: c.LastSequence, Feedback: feedback}
	child, err := s.Rerun(ctx, req)
	check(t, err)
	if child.ParentRunID != "run" || child.Status != AwaitingApproval || len(child.Steps[0].Attempts) != 0 || child.Accepted["plan"].AttemptID != parent.Accepted["plan"].AttemptID {
		t.Fatal(child)
	}
	if _, err = s.Rerun(ctx, req); err == nil {
		t.Fatal("duplicate child")
	}
	if strings.Join(calls, " ") != "run/plan run/implement run/review child/implement child/review" {
		t.Fatal(calls)
	}
	fresh, err := decisions.OpenGate(ctx, "child", "approve", time.Now().Add(time.Hour))
	check(t, err)
	if fresh.ID == gate.ID || fresh.Scope.Evidence[0].Key.RunID != "child" || fresh.Scope.Evidence[1].Key.RunID != "child" {
		t.Fatal(fresh)
	}
	if err = decisions.DecideGate(ctx, gate, storage.Approved, ""); !errors.Is(err, storage.ErrStale) {
		t.Fatal("accepted stale decision")
	}
	protected, err := s.Rerun(ctx, storage.RerunRequest{RunID: "protected", ParentID: "run", Sequence: c.LastSequence, StepID: "summary"})
	check(t, err)
	if protected.Status != AwaitingApproval || len(protected.Steps[5].Attempts) != 0 || len(calls) != 5 {
		t.Fatal("protected target bypassed review or replayed prior work")
	}
	review, err := decisions.OpenGate(ctx, "protected", "approve", time.Now().Add(time.Hour))
	check(t, err)
	if review.ID == gate.ID || !reflect.DeepEqual(review.Scope.Evidence, gate.Scope.Evidence) {
		t.Fatal("fresh decision did not bind inherited evidence")
	}
	alterArtifact(t, dir, "plan.md", true)
	req.RunID = "invalid"
	if _, err = s.Rerun(ctx, req); err == nil || len(calls) != 5 {
		t.Fatal("reused missing plan")
	}
	if _, err := os.Stat(filepath.Join(root, "summary")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("summary executed")
	}
}
