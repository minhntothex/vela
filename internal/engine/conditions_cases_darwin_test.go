package engine

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/minhntothex/vela/internal/storage"
	"github.com/minhntothex/vela/internal/workflow"
)

// setupRun supplies inputs.task="synthetic".
func trueCondition() []workflow.Condition {
	return []workflow.Condition{{Ref: "inputs.task", Test: "present"}}
}

func touchStep(id string, when []workflow.Condition) workflow.Step {
	return workflow.Step{ID: id, Type: workflow.Command, Executable: "/usr/bin/touch", Args: []string{id + ".marker"}, When: when}
}

func printStep(id, text string, when []workflow.Condition) workflow.Step {
	return workflow.Step{ID: id, Type: workflow.Command, Executable: "/usr/bin/printf", Args: []string{text}, When: when,
		Outputs: map[string]workflow.Output{"out": {Source: workflow.Stdout, Filename: id + ".out"}}}
}

func gateStep(id, target string, when []workflow.Condition, evidence ...string) workflow.Step {
	return workflow.Step{ID: id, Type: workflow.Approval, Action: "review", Target: target, When: when, Evidence: evidence}
}

func ran(t *testing.T, root, id string) bool {
	t.Helper()
	_, err := os.Stat(filepath.Join(root, id+".marker"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	return err == nil
}

func checkpoint(t *testing.T, s *Scheduler) storage.Checkpoint {
	t.Helper()
	c, err := s.Snapshots.LoadCheckpoint(t.Context(), "run")
	check(t, err)
	return c
}

func approve(t *testing.T, d Decisions, step string) storage.Gate {
	t.Helper()
	gate, err := d.OpenGate(t.Context(), "run", step, time.Now().Add(time.Hour))
	check(t, err)
	check(t, d.DecideGate(t.Context(), gate, storage.Approved, ""))
	return gate
}

// onStep runs fn once, just after the named step commits status.
func onStep(s *Scheduler, id string, status Status, fn func()) {
	done := false
	s.Snapshots.SetEventHook(func(events []storage.RunEvent) {
		for _, e := range events {
			if !done && e.Key.StepID == id && e.Status == status {
				done = true
				fn()
			}
		}
	})
}

// A resume that cannot prepare a step whose condition holds is refused, as it
// is for an unconditional step. The run stays paused.
func TestConditionResumeRefusedWhenPreparationFails(t *testing.T) {
	path := touchStep("next", trueCondition())
	path.Args = []string{"{{ steps.made.outputs.out.path }}"}
	for _, tc := range []struct {
		name string
		next []workflow.Step
	}{
		{"template", []workflow.Step{path}},
		{"gate evidence", []workflow.Step{gateStep("next", "target", trueCondition(), "steps.skipped.outputs.out"), touchStep("target", nil)}},
		{"gate for conditional target", []workflow.Step{gateStep("next", "target", nil, "steps.skipped.outputs.out"), touchStep("target", trueCondition())}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			steps := append([]workflow.Step{printStep("skipped", "x", falseCondition()), printStep("made", "x", nil)}, tc.next...)
			s, _, _ := setupRun(t, conditionWorkflow(steps...))
			onStep(&s, "made", Running, func() { check(t, s.Pause(t.Context(), "run")) })
			out, err := s.Run(t.Context(), "run")
			check(t, err)
			if out.Status != Paused {
				t.Fatal(out.Status)
			}
			before := checkpoint(t, &s)
			if _, err := s.Resume(t.Context(), "run"); err == nil {
				t.Fatal("resumed an unprepared step")
			}
			after := checkpoint(t, &s)
			if after.Status != Paused || after.LastSequence != before.LastSequence || len(after.Steps[2].Attempts) != 0 {
				t.Fatalf("checkpoint changed: %+v", after)
			}
		})
	}
}

// Case 14: a gate with a false condition skips without reading its evidence.
func TestConditionResumeSkipsGateWithUnreadableEvidence(t *testing.T) {
	s, root, _ := setupRun(t, conditionWorkflow(
		printStep("skipped", "x", falseCondition()), printStep("made", "x", nil),
		gateStep("gate", "target", falseCondition(), "steps.skipped.outputs.out"), touchStep("target", nil)))
	onStep(&s, "made", Running, func() { check(t, s.Pause(t.Context(), "run")) })
	out, err := s.Run(t.Context(), "run")
	check(t, err)
	if out.Status != Paused {
		t.Fatal(out.Status)
	}
	out, err = s.Resume(t.Context(), "run")
	check(t, err)
	if out.Status != Completed || !ran(t, root, "target") || checkpoint(t, &s).Conditions["gate"].Outcome != storage.ConditionOwnFalse {
		t.Fatalf("resume: %+v", out)
	}
}

// cancelledAfterFirstCheck passes dispatch's own check, then reads as cancelled.
type cancelledAfterFirstCheck struct {
	context.Context
	calls *atomic.Int32
}

func (c cancelledAfterFirstCheck) Err() error {
	if c.calls.Add(1) == 1 {
		return nil
	}
	return context.Canceled
}

func (c cancelledAfterFirstCheck) Done() <-chan struct{} {
	done := make(chan struct{})
	close(done)
	return done
}

func TestConditionCancelAtCheckpointLoad(t *testing.T) {
	t.Run("before decision", func(t *testing.T) {
		s, root, _ := setupRun(t, conditionWorkflow(touchStep("only", trueCondition())))
		snap, err := s.Snapshots.StartRun(t.Context(), "run")
		check(t, err)
		out := Execution{Run: Run{ID: "run", WorkflowVersionID: "v", Status: Running, Steps: []StepRun{{StepID: "only", Status: Pending}}}, Accepted: map[string]AcceptedOutputs{}}
		out, err = s.dispatch(cancelledAfterFirstCheck{t.Context(), new(atomic.Int32)}, snap, out, 0, nil)
		c := checkpoint(t, &s)
		if !errors.Is(err, context.Canceled) || out.Status != Cancelled || c.Status != Cancelled || ran(t, root, "only") {
			t.Fatalf("err=%v out=%v checkpoint=%+v", err, out.Status, c)
		}
	})
	for _, mode := range []string{"context", "control"} {
		t.Run("after skip, "+mode, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			s, root, _ := setupRun(t, conditionWorkflow(touchStep("first", falseCondition()), touchStep("next", nil)))
			onStep(&s, "first", storage.Skipped, func() {
				if mode == "context" {
					cancel()
				} else {
					check(t, s.Cancel(t.Context(), "run"))
				}
			})
			out, err := s.Run(ctx, "run")
			c := checkpoint(t, &s)
			if !errors.Is(err, context.Canceled) || out.Status != Cancelled || c.Status != Cancelled || c.NextStep != 1 || c.Steps[0].Status != storage.Skipped || ran(t, root, "next") {
				t.Fatalf("err=%v out=%v checkpoint=%+v", err, out.Status, c)
			}
		})
	}
}

// An unreadable target condition cannot prove the target will be skipped, so
// the gate stays. The target then fails at its own check.
func TestConditionGateKeptWhenTargetUnreadable(t *testing.T) {
	ctx := t.Context()
	s, root, _ := setupRun(t, conditionWorkflow(
		printStep("scan", "", nil), gateStep("gate", "target", nil),
		touchStep("target", []workflow.Condition{{Ref: "steps.scan.outputs.out.content", Test: "present"}})))
	decisions := Decisions{Store: s.Snapshots, Artifacts: s.Artifacts}
	s.Revalidate = decisions.Revalidate
	out, err := s.Run(ctx, "run")
	check(t, err)
	if out.Status != AwaitingApproval {
		t.Fatal(out.Status)
	}
	approve(t, decisions, "gate")
	out, err = s.ContinueAfterGate(ctx, "run")
	if err == nil || out.Status != Failed || ran(t, root, "target") {
		t.Fatalf("unreadable condition: %v %v", err, out.Status)
	}
}

func openDB(t *testing.T, path string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	check(t, err)
	t.Cleanup(func() { db.Close() })
	return db
}

func count(t *testing.T, db *sql.DB, query string, args ...any) (n int) {
	t.Helper()
	check(t, db.QueryRowContext(t.Context(), query, args...).Scan(&n))
	return n
}

const (
	decisionRows = `SELECT count(*) FROM condition_decisions WHERE run_id=? AND step_id=?`
	stepEvents   = `SELECT count(*) FROM run_events WHERE run_id=? AND step_id=? AND status=?`
)

func catStep(id, file string) workflow.Step {
	s := printStep(id, "", nil)
	s.Executable, s.Args = "/bin/cat", []string{file}
	return s
}

func contentCondition(producer, test string, value ...string) []workflow.Condition {
	c := workflow.Condition{Ref: "steps." + producer + ".outputs.out.content", Test: test}
	if len(value) != 0 {
		c.Value = &value[0]
	}
	return []workflow.Condition{c}
}

func stored(t *testing.T, s *Scheduler, out Execution, step string) string {
	t.Helper()
	data, err := s.Artifacts.Read(out.Accepted[step].Outputs["out"])
	check(t, err)
	return string(data)
}

// Cases 3 and 23: every gate exempt leaves the target without approval, while
// its static protection still refuses both kinds of retry.
func TestConditionAllGatesExemptKeepsRetryRefused(t *testing.T) {
	fail := workflow.Step{ID: "target", Type: workflow.Command, Executable: "/usr/bin/false", Retry: &workflow.Retry{MaxAttempts: 3}}
	// Control: without gates the same failure uses the whole retry budget.
	// Its condition also shows that retries reuse the saved decision.
	retried := fail
	retried.When = trueCondition()
	open, _, _ := setupRun(t, conditionWorkflow(retried))
	open.Repeatable = func(string, string) bool { return true }
	if _, err := open.Run(t.Context(), "run"); err == nil || len(checkpoint(t, &open).Steps[0].Attempts) != 3 {
		t.Fatalf("control did not retry: %v", err)
	}
	if _, err := open.Retry(t.Context(), "run", "target", checkpoint(t, &open).LastSequence); err == nil || len(checkpoint(t, &open).Steps[0].Attempts) != 4 {
		t.Fatalf("manual retry: %v", err)
	}
	s, _, _ := setupRun(t, conditionWorkflow(gateStep("g1", "target", falseCondition()), gateStep("g2", "target", falseCondition()), fail))
	reviews := 0
	s.Revalidate = func(context.Context, string, string) error { reviews++; return nil }
	s.Repeatable = func(string, string) bool { return true }
	out, err := s.Run(t.Context(), "run")
	c := checkpoint(t, &s)
	if err == nil || out.Status != Failed || reviews != 0 || len(c.Steps[2].Attempts) != 1 {
		t.Fatalf("err=%v out=%v reviews=%d checkpoint=%+v", err, out.Status, reviews, c)
	}
	for _, gate := range []string{"g1", "g2"} {
		if _, err := s.Snapshots.LatestGate(t.Context(), "run", gate); !errors.Is(err, sql.ErrNoRows) {
			t.Fatalf("%s has an approval request: %v", gate, err)
		}
	}
	if _, err := s.Retry(t.Context(), "run", "target", c.LastSequence); !errors.Is(err, ErrReviewRequired) {
		t.Fatalf("retry: %v", err)
	}
}

// Cases 4, 5 and 26: a gate that runs behaves like an unconditional one, and an
// exempt neighbour changes nothing. Its scope does not include decisions.
func TestConditionApprovalStillGoesStale(t *testing.T) {
	for _, gates := range [][]workflow.Step{
		{gateStep("gate", "target", trueCondition())},
		{gateStep("exempt", "target", falseCondition()), gateStep("gate", "target", nil)},
	} {
		for _, mode := range []string{"fresh", "workspace", "expired"} {
			t.Run(gates[0].ID+" "+mode, func(t *testing.T) {
				ctx := t.Context()
				s, root, _ := setupRun(t, conditionWorkflow(append(append([]workflow.Step{}, gates...), touchStep("target", nil))...))
				decisions := Decisions{Store: s.Snapshots, Artifacts: s.Artifacts}
				s.Revalidate = decisions.Revalidate
				snap, err := s.Snapshots.LoadRunSnapshot(ctx, "run")
				check(t, err)
				data, err := json.Marshal(snap)
				check(t, err)
				out, err := s.Run(ctx, "run")
				check(t, err)
				if out.Status != AwaitingApproval {
					t.Fatal(out.Status)
				}
				expires := time.Now().Add(time.Hour)
				if mode == "expired" {
					expires = time.Now().Add(500 * time.Millisecond)
				}
				gate, err := decisions.OpenGate(ctx, "run", "gate", expires)
				check(t, err)
				if gate.Scope.SnapshotSHA256 != sha256.Sum256(data) {
					t.Fatal("a decision changed the gate scope")
				}
				check(t, decisions.DecideGate(ctx, gate, storage.Approved, ""))
				switch mode {
				case "workspace":
					check(t, os.WriteFile(filepath.Join(root, "dirty"), []byte("changed"), 0600))
				case "expired":
					time.Sleep(time.Until(expires) + 50*time.Millisecond)
				}
				if err := decisions.Revalidate(ctx, "run", "target"); (err == nil) != (mode == "fresh") {
					t.Fatalf("revalidate: %v", err)
				}
				out, err = s.ContinueAfterGate(ctx, "run")
				if mode == "fresh" {
					if err != nil || out.Status != Completed || !ran(t, root, "target") {
						t.Fatalf("%v %v", err, out.Status)
					}
				} else if mode == "expired" {
					if !errors.Is(err, ErrReviewRequired) || out.Status != Paused || ran(t, root, "target") {
						t.Fatalf("%v %v", err, out.Status)
					}
				} else if err == nil || ran(t, root, "target") {
					// A dirty workspace is refused before the claim.
					t.Fatalf("%v %v", err, out.Status)
				}
			})
		}
	}
}

// Cases 6 and 7: a skipped gate without its own verified record protects its
// target.
func TestConditionForgedGateProofNeverDispatches(t *testing.T) {
	for _, tc := range []struct{ name, query string }{
		{"missing", `DELETE FROM condition_decisions WHERE run_id='run'`},
		{"other run", `UPDATE condition_decisions SET digest=(SELECT digest FROM condition_decisions WHERE run_id='other') WHERE run_id='run'`},
		{"other step", `UPDATE condition_decisions SET step_id='target' WHERE run_id='run'`},
		{"other digest", `UPDATE condition_decisions SET digest=zeroblob(32) WHERE run_id='run'`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			path := filepath.Join(t.TempDir(), "db")
			s, root, _ := setupRunAt(t, conditionWorkflow(gateStep("gate", "target", falseCondition()), touchStep("target", nil)), path)
			_, err := s.Snapshots.CreateRunSnapshot(ctx, "other", "v", root, workflow.NonsecretInputs{"task": "synthetic"})
			check(t, err)
			for _, id := range []string{"other", "run"} {
				onStep(&s, "gate", storage.Skipped, func() { check(t, s.Pause(ctx, id)) })
				out, err := s.Run(ctx, id)
				check(t, err)
				if out.Status != Paused {
					t.Fatal(out.Status)
				}
			}
			good := checkpoint(t, &s)
			snap, err := s.Snapshots.LoadRunSnapshot(ctx, "run")
			check(t, err)
			delete(good.Conditions, "gate")
			if _, err := s.restore(ctx, snap, good); !errors.Is(err, storage.ErrStale) {
				t.Fatalf("restore accepted an unproved gate: %v", err)
			}
			_, err = openDB(t, path).ExecContext(ctx, tc.query)
			check(t, err)
			if _, err := s.Resume(ctx, "run"); !errors.Is(err, storage.ErrStale) {
				t.Fatalf("resume: %v", err)
			}
			if ran(t, root, "target") {
				t.Fatal("target ran")
			}
		})
	}
}

// Case 9: a skipped producer is never acceptable evidence.
func TestConditionEvidenceFromSkippedProducer(t *testing.T) {
	for _, when := range [][]workflow.Condition{nil, falseCondition()} {
		s, root, _ := setupRun(t, conditionWorkflow(printStep("skipped", "x", falseCondition()),
			gateStep("gate", "target", when, "steps.skipped.outputs.out"), touchStep("target", nil)))
		out, err := s.Run(t.Context(), "run")
		if when == nil {
			if err == nil || !strings.Contains(err.Error(), "cannot verify evidence") || out.Status != Failed || ran(t, root, "target") {
				t.Fatalf("evidence accepted: %v %v", err, out.Status)
			}
		} else if err != nil || out.Status != Completed || !ran(t, root, "target") {
			t.Fatalf("skipped gate read evidence: %v %v", err, out.Status)
		}
	}
}

// Cases 10 and 11: a target that waits on a later producer keeps its gate.
func TestConditionInterveningProducer(t *testing.T) {
	for _, edits := range []bool{false, true} {
		ctx := t.Context()
		script, want := "printf go", "stop"
		if edits {
			script, want = "touch edited && printf go", "go"
		}
		producer := printStep("produce", "", nil)
		producer.Executable, producer.Args = "/bin/sh", []string{"-c", script}
		s, root, _ := setupRun(t, conditionWorkflow(gateStep("gate", "target", nil), producer,
			touchStep("target", contentCondition("produce", "equals", want))))
		decisions := Decisions{Store: s.Snapshots, Artifacts: s.Artifacts}
		s.Revalidate = decisions.Revalidate
		out, err := s.Run(ctx, "run")
		check(t, err)
		if out.Status != AwaitingApproval {
			t.Fatal(out.Status)
		}
		approve(t, decisions, "gate")
		out, err = s.ContinueAfterGate(ctx, "run")
		c := checkpoint(t, &s)
		if ran(t, root, "target") || c.Steps[0].Status != Completed {
			t.Fatalf("checkpoint: %+v", c)
		}
		if edits {
			if !errors.Is(err, ErrReviewRequired) || out.Status != Paused {
				t.Fatalf("stale approval accepted: %v %v", err, out.Status)
			}
		} else if err != nil || out.Status != Completed || c.Steps[2].Status != storage.Skipped {
			t.Fatalf("%v %+v", err, c)
		}
	}
}

// Live context may change before the target runs, so it cannot omit a gate.
func TestConditionLiveContextKeepsGate(t *testing.T) {
	ctx := t.Context()
	value := "go"
	s, root, _ := setupRun(t, conditionWorkflow(gateStep("gate", "target", nil),
		touchStep("target", []workflow.Condition{{Ref: "project.context.notes", Test: "equals", Value: &value}})))
	check(t, os.WriteFile(filepath.Join(root, "notes"), []byte("stop"), 0600))
	s.ContextFiles = map[string]string{"notes": "notes"}
	out, err := s.Run(ctx, "run")
	check(t, err)
	if out.Status != AwaitingApproval {
		t.Fatal(out.Status)
	}
	// The target reads the same context and skips once it is its turn.
	approve(t, Decisions{Store: s.Snapshots, Artifacts: s.Artifacts}, "gate")
	out, err = s.ContinueAfterGate(ctx, "run")
	check(t, err)
	if out.Status != Completed || checkpoint(t, &s).Conditions["target"].Outcome != storage.ConditionOwnFalse || ran(t, root, "target") {
		t.Fatalf("%+v", out)
	}
}

// A gate's own condition must not read unreviewed files: an earlier step could
// write one to exempt the gate.
func TestConditionLiveContextCannotExemptGate(t *testing.T) {
	value := "go"
	s, root, _ := setupRun(t, conditionWorkflow(
		gateStep("gate", "target", []workflow.Condition{{Ref: "project.context.notes", Test: "equals", Value: &value}}),
		touchStep("target", nil)))
	check(t, os.WriteFile(filepath.Join(root, "notes"), []byte("stop"), 0600))
	s.ContextFiles = map[string]string{"notes": "notes"}
	out, err := s.Run(t.Context(), "run")
	c := checkpoint(t, &s)
	if err == nil || out.Status != Failed || len(c.Conditions) != 0 || ran(t, root, "target") {
		t.Fatalf("live context decided a gate: %v %+v", err, c)
	}
}

// A target that is already known to be false omits the gate: from a producer
// its own condition skipped, from an earlier entry that fails first, or past a
// gate condition that holds.
func TestConditionGateSkippedWhenTargetProvablyFalse(t *testing.T) {
	later := append(falseCondition(), contentCondition("later", "present")...)
	for name, steps := range map[string][]workflow.Step{
		"skipped producer": {printStep("skipped", "x", falseCondition()), gateStep("gate", "target", nil), touchStep("target", contentCondition("skipped", "present"))},
		"short circuit":    {gateStep("gate", "target", nil), printStep("later", "x", nil), touchStep("target", later)},
		"true gate":        {gateStep("gate", "target", trueCondition()), touchStep("target", falseCondition())},
	} {
		t.Run(name, func(t *testing.T) {
			s, root, _ := setupRun(t, conditionWorkflow(steps...))
			out, err := s.Run(t.Context(), "run")
			check(t, err)
			if out.Status != Completed || checkpoint(t, &s).Conditions["gate"].Outcome != storage.ConditionTargetFalse || ran(t, root, "target") {
				t.Fatalf("%+v", out)
			}
		})
	}
}

// Case 15: a commit lost after evaluation leaves nothing behind, and recovery
// evaluates again.
func TestConditionCrashBeforeCommit(t *testing.T) {
	for _, tc := range []struct {
		when     []workflow.Condition
		status   Status
		attempts int
	}{{falseCondition(), storage.Skipped, 0}, {trueCondition(), Completed, 1}} {
		ctx := t.Context()
		path := filepath.Join(t.TempDir(), "db")
		s, _, _ := setupRunAt(t, conditionWorkflow(touchStep("maybe", tc.when)), path)
		raw := openDB(t, path)
		_, err := raw.ExecContext(ctx, `CREATE TRIGGER crash BEFORE INSERT ON condition_decisions BEGIN SELECT RAISE(ABORT,'crash'); END`)
		check(t, err)
		if _, err := s.Run(ctx, "run"); err == nil {
			t.Fatal("commit succeeded")
		}
		c := checkpoint(t, &s)
		if c.Status != Running || c.Steps[0].Status != Pending || len(c.Steps[0].Attempts) != 0 || len(c.Conditions) != 0 {
			t.Fatalf("partial commit: %+v", c)
		}
		_, err = raw.ExecContext(ctx, `DROP TRIGGER crash`)
		check(t, err)
		reopenRun(t, &s, path)
		s.CheckSurvivors = noSurvivors
		c, err = s.Recover(ctx, "run")
		check(t, err)
		if c.Status != Paused {
			t.Fatal(c.Status)
		}
		out, err := s.Resume(ctx, "run")
		check(t, err)
		if out.Status != Completed || out.Steps[0].Status != tc.status || len(out.Steps[0].Attempts) != tc.attempts ||
			count(t, raw, decisionRows, "run", "maybe") != 1 || count(t, raw, stepEvents, "run", "maybe", tc.status) != 1 {
			t.Fatalf("resume: %+v", out)
		}
	}
}

// Case 16: competing continuations commit one decision and one event.
func TestConditionConcurrentContinuations(t *testing.T) {
	for _, afterGate := range []bool{false, true} {
		t.Run(map[bool]string{false: "resume", true: "after gate"}[afterGate], func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			first := printStep("first", "x", nil)
			if afterGate {
				first = gateStep("first", "last", nil)
			}
			path := filepath.Join(t.TempDir(), "db")
			s, root, _ := setupRunAt(t, conditionWorkflow(first, touchStep("maybe", falseCondition()), touchStep("last", nil)), path)
			decisions := Decisions{Store: s.Snapshots, Artifacts: s.Artifacts}
			if !afterGate {
				onStep(&s, "first", Running, func() { check(t, s.Pause(ctx, "run")) })
			}
			_, err := s.Run(ctx, "run")
			check(t, err)
			if afterGate {
				approve(t, decisions, "first")
			}
			ready, goAhead, results := make(chan struct{}, 2), make(chan struct{}), make(chan error, 2)
			for range 2 {
				go func() {
					runner := Scheduler{Snapshots: s.Snapshots, Artifacts: s.Artifacts, Revalidate: decisions.Revalidate,
						RevalidateWorkspace: func(ctx context.Context, _, _ string) error {
							ready <- struct{}{}
							select {
							case <-goAhead:
								return nil
							case <-ctx.Done():
								return ctx.Err()
							}
						}}
					run := runner.Resume
					if afterGate {
						run = runner.ContinueAfterGate
					}
					_, err := run(ctx, "run")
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
			a, b := <-results, <-results
			if a == nil {
				a, b = b, a
			}
			raw := openDB(t, path)
			c := checkpoint(t, &s)
			if !errors.Is(a, storage.ErrStale) || b != nil || c.Status != Completed || !ran(t, root, "last") || len(c.Steps[2].Attempts) != 1 ||
				count(t, raw, decisionRows, "run", "maybe") != 1 || count(t, raw, stepEvents, "run", "maybe", storage.Skipped) != 1 {
				t.Fatalf("errors %v %v checkpoint %+v", a, b, c)
			}
		})
	}
}

// Case 17: a request between evaluation and the attempt claim wins.
func TestConditionRequestBeforeAttemptClaim(t *testing.T) {
	for _, request := range []Status{storage.PauseRequested, storage.CancelRequested} {
		t.Run(string(request), func(t *testing.T) {
			ctx := t.Context()
			use := touchStep("use", trueCondition())
			use.Args = []string{"use.marker", "{{ steps.made.outputs.out.path }}"}
			path := filepath.Join(t.TempDir(), "db")
			s, root, _ := setupRunAt(t, conditionWorkflow(printStep("made", "x", nil), use), path)
			sent := false
			s.AllowPath = func(string, string) bool {
				if !sent {
					sent = true
					if request == storage.PauseRequested {
						check(t, s.Pause(ctx, "run"))
					} else {
						check(t, s.Cancel(ctx, "run"))
					}
				}
				return true
			}
			// touch also receives the artifact path; it only updates its times.
			out, err := s.Run(ctx, "run")
			c := checkpoint(t, &s)
			if len(c.Steps[1].Attempts) != 0 || len(c.Conditions) != 0 || ran(t, root, "use") {
				t.Fatalf("claimed: %+v", c)
			}
			if request == storage.CancelRequested {
				if !errors.Is(err, context.Canceled) || out.Status != Cancelled || c.Status != Cancelled {
					t.Fatal(err, out.Status)
				}
				return
			}
			check(t, err)
			if c.Status != Paused {
				t.Fatal(c.Status)
			}
			out, err = s.Resume(ctx, "run")
			check(t, err)
			if out.Status != Completed || len(out.Steps[1].Attempts) != 1 || count(t, openDB(t, path), decisionRows, "run", "use") != 1 {
				t.Fatalf("%+v", out)
			}
		})
	}
}

// Cases 18 and 19: linked runs carry their own proof of a skipped producer.
func TestConditionLinkedRerunKeepsEmptyText(t *testing.T) {
	ctx := t.Context()
	use := printStep("use", "", nil)
	use.Args = []string{"[%s][%s]", "{{ steps.skipped.outputs.out.content }}", "{{ steps.made.outputs.out.content }}"}
	path := filepath.Join(t.TempDir(), "db")
	s, _, _ := setupRunAt(t, conditionWorkflow(printStep("skipped", "no", falseCondition()), printStep("made", "x", nil), use), path)
	_, err := s.Run(ctx, "run")
	check(t, err)
	link := func(parent, id string) storage.RerunRequest {
		c, err := s.Snapshots.LoadCheckpoint(ctx, parent)
		check(t, err)
		return storage.RerunRequest{ParentID: parent, RunID: id, StepID: "use", Sequence: c.LastSequence}
	}
	child, err := s.Rerun(ctx, link("run", "child"))
	check(t, err)
	raw := openDB(t, path)
	if child.Status != Completed || stored(t, &s, child, "use") != "[][x]" || count(t, raw, decisionRows, "child", "skipped") != 1 {
		t.Fatalf("child: %+v", child)
	}
	check(t, s.Snapshots.LinkRun(ctx, link("child", "grandchild")))
	_, err = raw.ExecContext(ctx, `DELETE FROM condition_decisions WHERE run_id IN ('run','child')`)
	check(t, err)
	grandchild, err := s.Resume(ctx, "grandchild")
	check(t, err)
	if grandchild.Status != Completed || stored(t, &s, grandchild, "use") != "[][x]" {
		t.Fatalf("grandchild: %+v", grandchild)
	}
}

// Case 20: only a producer skipped by its own condition reads as empty, and
// only its content.
func TestConditionEmptyTextNeedsOwnFalse(t *testing.T) {
	ref := workflow.OutputReference{StepID: "p", Name: "out"}
	for _, tc := range []struct {
		status  Status
		outcome storage.ConditionOutcome
		path    bool
		empty   bool
	}{
		{storage.Skipped, storage.ConditionOwnFalse, false, true},
		{storage.Skipped, storage.ConditionOwnFalse, true, false},
		{storage.Skipped, "", false, false}, // manual or disabled
		{storage.Skipped, storage.ConditionTargetFalse, false, false},
		{storage.Skipped, storage.ConditionRun, false, false}, // skipped after a failure
		{Completed, storage.ConditionOwnFalse, false, false},
		{Failed, storage.ConditionRun, false, false},
	} {
		r := StepResolver{steps: map[string]Status{"p": tc.status}, conditions: map[string]storage.ConditionDecision{"p": {Outcome: tc.outcome}}}
		ref.Path = tc.path
		if value, err := r.readTextOutput(ref); (err == nil) != tc.empty || value != "" {
			t.Fatalf("%+v: %q %v", tc, value, err)
		}
	}
}

// Case 20 and point 3: manual and disabled prefix skips keep their rerun
// behaviour, and a producer a target condition reads cannot be skipped by hand.
func TestConditionManualAndDisabledSkips(t *testing.T) {
	ctx := t.Context()
	rerun := func(s *Scheduler) error {
		_, err := s.Rerun(ctx, storage.RerunRequest{ParentID: "run", RunID: "child", StepID: "last", Sequence: checkpoint(t, s).LastSequence})
		return err
	}
	disabled := touchStep("off", nil)
	disabled.Disabled = true
	s, _, _ := setupRun(t, conditionWorkflow(disabled, touchStep("last", trueCondition())))
	_, err := s.Run(ctx, "run")
	check(t, err)
	check(t, rerun(&s))

	optional := printStep("optional", "x", nil)
	optional.Outputs = nil
	s, _, _ = setupRun(t, conditionWorkflow(printStep("made", "x", nil), optional, touchStep("last", trueCondition())))
	s.AllowSkip = func(string, string) bool { return true }
	onStep(&s, "made", Running, func() { check(t, s.Pause(ctx, "run")) })
	_, err = s.Run(ctx, "run")
	check(t, err)
	check(t, s.Skip(ctx, "run", "optional", checkpoint(t, &s).LastSequence))
	out, err := s.Resume(ctx, "run")
	check(t, err)
	if out.Status != Completed {
		t.Fatal(out.Status)
	}
	if err := rerun(&s); !errors.Is(err, storage.ErrStale) {
		t.Fatalf("rerun over a manual skip: %v", err)
	}

	for _, tc := range []struct {
		when    []workflow.Condition
		refused bool
	}{{contentCondition("scan", "present"), true}, {trueCondition(), false}} {
		s, _, _ = setupRun(t, conditionWorkflow(printStep("made", "x", nil), printStep("scan", "x", nil),
			gateStep("gate", "target", nil), touchStep("target", tc.when)))
		s.AllowSkip = func(string, string) bool { return true }
		onStep(&s, "made", Running, func() { check(t, s.Pause(ctx, "run")) })
		_, err = s.Run(ctx, "run")
		check(t, err)
		if err := s.Skip(ctx, "run", "scan", checkpoint(t, &s).LastSequence); errors.Is(err, storage.ErrStale) != tc.refused {
			t.Fatalf("skip with refused=%v: %v", tc.refused, err)
		}
	}
}

// Case 21: a rerun from before a gate records its own decision.
func TestConditionRerunCanFlipGate(t *testing.T) {
	ctx := t.Context()
	state := filepath.Join(t.TempDir(), "state")
	check(t, os.WriteFile(state, []byte("clean"), 0600))
	s, _, _ := setupRun(t, conditionWorkflow(catStep("scan", state),
		gateStep("gate", "target", contentCondition("scan", "not_equals", "clean")), touchStep("target", nil)))
	_, err := s.Run(ctx, "run")
	check(t, err)
	parent := checkpoint(t, &s)
	check(t, os.WriteFile(state, []byte("changed"), 0600))
	child, err := s.Rerun(ctx, storage.RerunRequest{ParentID: "run", RunID: "child", StepID: "scan", Sequence: parent.LastSequence})
	check(t, err)
	c, err := s.Snapshots.LoadCheckpoint(ctx, "child")
	check(t, err)
	if child.Status != AwaitingApproval || c.Conditions["gate"].Outcome != storage.ConditionRun {
		t.Fatalf("child: %+v", c)
	}
	if got := checkpoint(t, &s).Conditions["gate"]; got.Outcome != storage.ConditionOwnFalse {
		t.Fatalf("parent changed: %+v", got)
	}
}

// Case 22: conditions do not move the rerun boundaries.
func TestConditionRerunBoundaries(t *testing.T) {
	off := touchStep("off", nil)
	off.Disabled = true
	d := conditionWorkflow(printStep("first", "x", nil), gateStep("g1", "target", falseCondition()),
		gateStep("g2", "target", falseCondition()), touchStep("target", nil), touchStep("later", nil), off)
	for _, tc := range []struct {
		step, feedback string
		start          int
		ok             bool
	}{
		{step: "target", start: 1, ok: true},
		{step: "g2", start: 1, ok: true},
		{step: "later"},
		{step: "off"},
		{step: "target", feedback: "again"},
	} {
		start, err := storage.RerunStart(storage.RunSnapshot{RunID: "run", Version: storage.WorkflowVersion{Definition: d}},
			storage.RerunRequest{ParentID: "run", RunID: "child", StepID: tc.step, Feedback: tc.feedback})
		if (err == nil) != tc.ok || start != tc.start {
			t.Fatalf("%+v: %d %v", tc, start, err)
		}
	}
}

// Case 24: an approval left pending before the upgrade is decided afterwards
// and its target runs.
func TestConditionPendingApprovalSurvivesUpgrade(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "db")
	s, root, _ := setupRunAt(t, conditionWorkflow(gateStep("gate", "target", nil), touchStep("target", nil)), path)
	out, err := s.Run(ctx, "run")
	check(t, err)
	if out.Status != AwaitingApproval {
		t.Fatal(out.Status)
	}
	gate, err := (Decisions{s.Snapshots, s.Artifacts}).OpenGate(ctx, "run", "gate", time.Now().Add(time.Hour))
	check(t, err)
	check(t, s.Snapshots.Close())
	raw := openDB(t, path)
	_, err = raw.ExecContext(ctx, `DROP TABLE condition_decisions;
		DROP TRIGGER close_attempt_questions;
		DROP TRIGGER close_run_questions;
		DROP TRIGGER close_requested_questions;
		DROP TABLE agent_questions;
		DROP TABLE run_pushes;
		DROP TABLE run_commits;
		ALTER TABLE step_attempts DROP COLUMN session_id;
		ALTER TABLE step_attempts DROP COLUMN continued_run_id;
		ALTER TABLE step_attempts DROP COLUMN continued_step_id;
		ALTER TABLE step_attempts DROP COLUMN continued_attempt_id;
		ALTER TABLE projects DROP COLUMN identity_id;
		DROP TABLE commit_identities;
		ALTER TABLE step_attempts DROP COLUMN limit_kind;
		ALTER TABLE step_attempts DROP COLUMN limit_resets_ms;
		ALTER TABLE step_attempts DROP COLUMN limit_changed_workspace;
		ALTER TABLE workflow_runs DROP COLUMN auto_resumes;
		PRAGMA user_version=8`)
	check(t, err)
	check(t, raw.Close())
	reopenRun(t, &s, path)
	s.CheckSurvivors = noSurvivors
	_, err = s.Recover(ctx, "run")
	check(t, err)
	decisions := Decisions{s.Snapshots, s.Artifacts}
	s.Revalidate = decisions.Revalidate
	check(t, decisions.DecideGate(ctx, gate, storage.Approved, ""))
	out, err = s.ContinueAfterGate(ctx, "run")
	check(t, err)
	if out.Status != Completed || !ran(t, root, "target") {
		t.Fatalf("%+v", out)
	}
}

// Case 24: the gate scope hashes the snapshot JSON. These are the bytes for a
// definition without conditions, whose types differ from v1.1.0 only by When
// with omitempty. A conditional definition changes them.
func TestConditionLegacySnapshotBytes(t *testing.T) {
	d, err := workflow.Parse(strings.NewReader("version: 1\nname: legacy\ninputs:\n  task: {type: string}\nsteps:\n  - {id: gate, type: approval, action: review, target: run}\n  - {id: run, type: command, executable: /usr/bin/true, args: [a]}\n"))
	check(t, err)
	snap := storage.RunSnapshot{RunID: "run", Version: storage.WorkflowVersion{ID: "v", WorkflowID: "w", Definition: d},
		Frozen: workflow.Frozen{Workspace: "/w", Inputs: workflow.NonsecretInputs{"task": "x"}}}
	const want = `{"RunID":"run","Version":{"ID":"v","WorkflowID":"w","Definition":{"Version":1,"Name":"legacy","Inputs":{"task":{"Type":"string","Required":false}},"Steps":[{"ID":"gate","Type":"approval","Disabled":false,"Timeout":0,"Retry":null,"Outputs":null,"Agent":"","Profile":"","Prompt":"","PromptFile":"","Executable":"","Args":null,"AcceptedExitCodes":null,"Action":"review","Target":"run","Reason":"","Evidence":null},{"ID":"run","Type":"command","Disabled":false,"Timeout":0,"Retry":null,"Outputs":null,"Agent":"","Profile":"","Prompt":"","PromptFile":"","Executable":"/usr/bin/true","Args":["a"],"AcceptedExitCodes":null,"Action":"","Target":"","Reason":"","Evidence":null}]}},"Frozen":{"Workspace":"/w","Inputs":{"task":"x"},"Prompts":null}}`
	data, err := json.Marshal(snap)
	check(t, err)
	if string(data) != want {
		t.Fatalf("legacy snapshot changed:\n%s", data)
	}
	snap.Version.Definition.Steps[1].When = trueCondition()
	data, err = json.Marshal(snap)
	check(t, err)
	if string(data) == want {
		t.Fatal("conditions are outside the gate scope")
	}
}

// Cases 27 and 28: the scan idiom compares exact bytes, and a missing or empty
// result is never "clean".
func TestConditionScanResults(t *testing.T) {
	for _, tc := range []struct {
		name, content string
		required      bool
		want          Status
		gate          storage.ConditionOutcome
	}{
		{name: "clean", content: "clean", want: Completed, gate: storage.ConditionOwnFalse},
		{name: "changed", content: "changed", want: AwaitingApproval, gate: storage.ConditionRun},
		{name: "newline", content: "clean\n", want: AwaitingApproval, gate: storage.ConditionRun},
		{name: "empty optional", want: Failed},
		{name: "empty required", required: true, want: Failed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state := filepath.Join(t.TempDir(), "state")
			check(t, os.WriteFile(state, []byte(tc.content), 0600))
			scan := catStep("scan", state)
			out := scan.Outputs["out"]
			out.Required = tc.required
			scan.Outputs["out"] = out
			s, root, _ := setupRun(t, conditionWorkflow(scan,
				gateStep("gate", "target", contentCondition("scan", "not_equals", "clean")), touchStep("target", nil)))
			got, err := s.Run(t.Context(), "run")
			c := checkpoint(t, &s)
			if got.Status != tc.want || (err != nil) != (tc.want == Failed) || c.Conditions["gate"].Outcome != tc.gate ||
				ran(t, root, "target") != (tc.want == Completed) {
				t.Fatalf("err=%v out=%v checkpoint=%+v", err, got.Status, c)
			}
		})
	}
}

// Case 29: neither output, context nor compared text reaches the database or
// an error.
func TestConditionDiagnosticsOmitValues(t *testing.T) {
	const output, contextText, literal = "OUTPUT-MARKER-7f3a", "CONTEXT-MARKER-91bc", "LITERAL-MARKER-55de"
	ctx := t.Context()
	state := filepath.Join(t.TempDir(), "state")
	check(t, os.WriteFile(state, []byte(output), 0600))
	want := literal
	use := touchStep("use", append(contentCondition("scan", "contains", "OUTPUT"),
		workflow.Condition{Ref: "project.context.notes", Test: "equals", Value: &want}))
	broken := touchStep("broken", []workflow.Condition{{Ref: "project.context.missing", Test: "equals", Value: &want}})
	path := filepath.Join(t.TempDir(), "db")
	s, root, _ := setupRunAt(t, conditionWorkflow(catStep("scan", state), use, broken), path)
	check(t, os.WriteFile(filepath.Join(root, "notes"), []byte(contextText), 0600))
	s.ContextFiles = map[string]string{"notes": "notes"}
	_, err := s.Run(ctx, "run")
	if err == nil {
		t.Fatal("unreadable context accepted")
	}
	for _, secret := range []string{output, contextText, literal} {
		if strings.Contains(err.Error(), secret) {
			t.Fatalf("error leaks %s: %v", secret, err)
		}
	}
	if checkpoint(t, &s).Conditions["use"].Outcome != storage.ConditionOwnFalse {
		t.Fatal("missing decision")
	}
	var results []byte
	check(t, openDB(t, path).QueryRowContext(ctx, `SELECT results FROM condition_decisions WHERE step_id='use'`).Scan(&results))
	if strings.Contains(string(results), literal) {
		t.Fatalf("decision holds the literal: %s", results)
	}
	files, err := filepath.Glob(path + "*")
	check(t, err)
	for _, file := range files {
		data, err := os.ReadFile(file)
		check(t, err)
		// The stored definition legitimately holds the literal.
		if bytes.Contains(data, []byte(output)) || bytes.Contains(data, []byte(contextText)) {
			t.Fatalf("%s holds a resolved value", filepath.Base(file))
		}
	}
}

// Case 30: an all-skipped run can be rerun from any step.
func TestConditionRerunAllSkipped(t *testing.T) {
	ctx := t.Context()
	s, _, _ := setupRun(t, conditionWorkflow(touchStep("first", falseCondition()), touchStep("last", falseCondition())))
	_, err := s.Run(ctx, "run")
	check(t, err)
	sequence := checkpoint(t, &s).LastSequence
	for _, step := range []string{"first", "last"} {
		out, err := s.Rerun(ctx, storage.RerunRequest{ParentID: "run", RunID: "from-" + step, StepID: step, Sequence: sequence})
		check(t, err)
		if out.Status != Completed || len(out.Steps[0].Attempts)+len(out.Steps[1].Attempts) != 0 {
			t.Fatalf("%+v", out)
		}
	}
}

// Point 4: a request that lands before a gate commit wins, with or without a
// recorded decision.
func TestConditionGateCommitArbitration(t *testing.T) {
	for _, when := range [][]workflow.Condition{nil, trueCondition()} {
		for _, tc := range []struct {
			request, want Status
		}{{storage.PauseRequested, Paused}, {storage.CancelRequested, Cancelled}} {
			name := "unconditional "
			if when != nil {
				name = "conditional "
			}
			t.Run(name+string(tc.request), func(t *testing.T) {
				s, root, _ := setupRun(t, conditionWorkflow(touchStep("first", falseCondition()), gateStep("gate", "target", when), touchStep("target", nil)))
				onStep(&s, "first", storage.Skipped, func() {
					check(t, s.Snapshots.RequestControl(t.Context(), "run", tc.request, true))
				})
				out, err := s.Run(t.Context(), "run")
				if tc.want == Paused {
					check(t, err)
				} else if !errors.Is(err, context.Canceled) {
					t.Fatal(err)
				}
				c := checkpoint(t, &s)
				if out.Status != tc.want || c.Status != tc.want || c.NextStep != 1 || len(c.Conditions) != 1 || len(out.Evidence) != 0 || ran(t, root, "target") {
					t.Fatalf("out=%v checkpoint=%+v", out.Status, c)
				}
			})
		}
	}
}
