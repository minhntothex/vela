package engine

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/minhntothex/vela/internal/artifacts"
	"github.com/minhntothex/vela/internal/executor"
	"github.com/minhntothex/vela/internal/storage"
	"github.com/minhntothex/vela/internal/workflow"
)

// The expanded loopWorkflow is work, check, work-r2, check-r2, work-r3,
// check-r3, l-limit and done, so the limit record is at this position.
const limitPosition = 6

// mark is a command that records each real start in a file outside the
// workspace, then runs script.
func mark(id, marks, script string, args ...string) workflow.Step {
	return workflow.Step{ID: id, Type: workflow.Command, Executable: "/bin/sh", Timeout: 10 * time.Second,
		Args: append([]string{"-c", `echo "$2" >> "$1/` + id + `"; n=$(($(wc -l < "$1/` + id + `"))); ` + script, "sh", marks}, args...)}
}

// loopWorkflow repeats work and check until the passAt-th start of check, for
// at most three rounds. done records the verdict that it read.
func loopWorkflow(marks string, passAt int, unequal bool) workflow.Definition {
	check := mark("check", marks, fmt.Sprintf(`if [ "$n" -ge %d ]; then printf PASS; else printf AGAIN; fi`, passAt))
	check.Outputs = map[string]workflow.Output{"verdict": {Source: workflow.FinalLine, Filename: "verdict.txt", Required: true, Values: []string{"PASS", "AGAIN"}}}
	pass, again := "PASS", "AGAIN"
	until := workflow.Until{Output: "verdict", Equals: &pass}
	if unequal {
		until = workflow.Until{Output: "verdict", NotEquals: &again}
	}
	return workflow.Definition{Version: 1, Name: "loop",
		Steps: []workflow.Step{mark("work", marks, ":"), check, mark("done", marks, ":", "{{steps.check.outputs.verdict.content}}")},
		Loops: []workflow.Loop{{ID: "l", First: "work", Last: "check", Until: until, MaxRounds: 3}}}
}

// startLoop stores the expanded steps the way a reviewed start does.
func startLoop(t *testing.T, d workflow.Definition) (Scheduler, string, string) {
	t.Helper()
	root, data := t.TempDir(), t.TempDir()
	path := filepath.Join(data, "vela.db")
	db, err := storage.Open(t.Context(), path)
	check(t, err)
	store, err := artifacts.Open(data, 1<<20)
	check(t, err)
	t.Cleanup(func() { store.Close() })
	check(t, db.SaveWorkflowVersion(t.Context(), storage.WorkflowVersion{ID: "v", WorkflowID: "w", Definition: d}))
	expanded, err := workflow.Expand(d)
	check(t, err)
	frozen, err := workflow.Freeze(expanded, root, nil)
	check(t, err)
	raw, err := json.Marshal(frozen)
	check(t, err)
	conn, err := sql.Open("sqlite", path)
	check(t, err)
	_, err = conn.Exec(`INSERT INTO run_snapshots(run_id,workflow_version_id,frozen_json) VALUES('run','v',?)`, raw)
	check(t, err)
	check(t, conn.Close())
	t.Cleanup(func() { db.Close() })
	return Scheduler{Snapshots: db, Artifacts: store, AllowSkip: func(string, string) bool { return true }}, root, path
}

// starts returns how often work, check and done really started.
func starts(marks string) [3]int {
	var n [3]int
	for i, name := range []string{"work", "check", "done"} {
		data, _ := os.ReadFile(filepath.Join(marks, name))
		n[i] = strings.Count(string(data), "\n")
	}
	return n
}

func wantStarts(t *testing.T, marks string, want [3]int) {
	t.Helper()
	if got := starts(marks); got != want {
		t.Fatalf("work, check, done starts = %v, want %v", got, want)
	}
}

func loopCheckpoint(t *testing.T, s *Scheduler, id string) storage.Checkpoint {
	t.Helper()
	c, err := s.Snapshots.LoadCheckpoint(t.Context(), id)
	check(t, err)
	return c
}

func wantLimit(t *testing.T, s *Scheduler, id string) storage.Checkpoint {
	t.Helper()
	before := loopCheckpoint(t, s, id)
	record := before.Steps[before.NextStep]
	if before.Status != Paused || record.StepID != "l-limit" || record.Status != Pending || len(record.Attempts) != 0 {
		t.Fatalf("not paused at the limit: %+v", before)
	}
	_, err := s.Resume(t.Context(), id)
	var limit LimitReachedError
	if !errors.As(err, &limit) {
		t.Fatalf("resume at the limit: %v", err)
	}
	if after := loopCheckpoint(t, s, id); after.LastSequence != before.LastSequence {
		t.Fatalf("refused resume changed the run: %+v", after)
	}
	return before
}

func continueLimit(t *testing.T, s *Scheduler, id string) {
	t.Helper()
	c := wantLimit(t, s, id)
	check(t, s.ContinuePastLimit(t.Context(), id, "l-limit", c.LastSequence))
}

// atBoundary calls do right after the n-th step ends and before the next one.
func atBoundary(s *Scheduler, n int, do func()) {
	seen := 0
	s.Snapshots.SetEventHook(func(events []storage.RunEvent) {
		for _, e := range events {
			if e.Key.StepID != "" && (e.Status == Completed || e.Status == Skipped) {
				if seen++; seen == n {
					do()
				}
			}
		}
	})
}

func TestLoopRounds(t *testing.T) {
	for _, unequal := range []bool{false, true} {
		for _, passAt := range []int{1, 2, 9} {
			for _, last := range []bool{false, true} {
				t.Run(fmt.Sprintf("notEquals=%t/passAt=%d/last=%t", unequal, passAt, last), func(t *testing.T) {
					t.Parallel()
					marks := t.TempDir()
					d := loopWorkflow(marks, passAt, unequal)
					done := 1
					if last {
						d.Steps, done = d.Steps[:2], 0
					}
					s, _, _ := startLoop(t, d)
					out, err := s.Run(t.Context(), "run")
					check(t, err)
					rounds, verdict := min(passAt, 3), "PASS\n"
					if passAt > 3 {
						verdict = "AGAIN\n"
						wantStarts(t, marks, [3]int{3, 3, 0})
						continueLimit(t, &s, "run")
						wantStarts(t, marks, [3]int{3, 3, 0})
						if !last {
							out, err = s.Resume(t.Context(), "run")
							check(t, err)
						}
					}
					c := loopCheckpoint(t, &s, "run")
					if c.Status != Completed || !(last && passAt > 3) && out.Status != Completed {
						t.Fatalf("status %s, %s", c.Status, out.Status)
					}
					wantStarts(t, marks, [3]int{rounds, rounds, done})
					want := Skipped
					if passAt > 3 {
						want = Completed
					}
					if got := c.Steps[limitPosition].Status; got != want {
						t.Fatalf("limit record %s, want %s", got, want)
					}
					if data, _ := os.ReadFile(filepath.Join(marks, "done")); !last && string(data) != verdict {
						t.Fatalf("done read %q, want %q", data, verdict)
					}
				})
			}
		}
	}
}

func TestLoopStopsBetweenAnyTwoSteps(t *testing.T) {
	for _, tc := range []struct {
		passAt  int
		unequal bool
	}{{2, false}, {2, true}, {9, false}} {
		passAt := tc.passAt
		// Which counter each step that ends adds to; -1 is a skipped step.
		order := []int{0, 1, 0, 1, -1, -1, -1, 2}
		if passAt == 9 {
			order = []int{0, 1, 0, 1, 0, 1, 2}
		}
		for boundary := 1; boundary < len(order); boundary++ {
			for _, how := range []string{"pause", "crash", "cancel"} {
				t.Run(fmt.Sprintf("notEquals=%t/passAt=%d/%s/%d", tc.unequal, passAt, how, boundary), func(t *testing.T) {
					t.Parallel()
					var ran [3]int
					for _, i := range order[:boundary] {
						if i >= 0 {
							ran[i]++
						}
					}
					marks := t.TempDir()
					s, _, path := startLoop(t, loopWorkflow(marks, passAt, tc.unequal))
					atBoundary(&s, boundary, func() {
						if how == "cancel" {
							check(t, s.Cancel(t.Context(), "run"))
						} else {
							check(t, s.Pause(t.Context(), "run"))
						}
					})
					out, err := s.Run(t.Context(), "run")
					s.Snapshots.SetEventHook(nil)
					wantStarts(t, marks, ran)
					if how == "cancel" {
						if !errors.Is(err, context.Canceled) || out.Status != Cancelled {
							t.Fatalf("cancel: %+v %v", out, err)
						}
						reopenRun(t, &s, path)
						s.CheckSurvivors = noSurvivors
						if c := loopCheckpoint(t, &s, "run"); c.Status != Cancelled {
							t.Fatal(c.Status)
						}
						if _, err := s.Resume(t.Context(), "run"); !errors.Is(err, storage.ErrStale) {
							t.Fatalf("resume after cancel: %v", err)
						}
						wantStarts(t, marks, ran)
						return
					}
					check(t, err)
					c := loopCheckpoint(t, &s, "run")
					if out.Status != Paused || c.NextStep != boundary {
						t.Fatalf("pause: %+v", c)
					}
					if how == "crash" {
						// Claim the run and lose the process before its next step.
						check(t, s.Snapshots.ResumeRun(t.Context(), "run", c.LastSequence))
					}
					reopenRun(t, &s, path)
					s.CheckSurvivors = noSurvivors
					if how == "crash" {
						_, err = s.Recover(t.Context(), "run")
						check(t, err)
					}
					if passAt == 9 && boundary == limitPosition {
						wantLimit(t, &s, "run")
					} else {
						out, err = s.Resume(t.Context(), "run")
						check(t, err)
					}
					if passAt == 9 {
						wantStarts(t, marks, [3]int{3, 3, 0})
						continueLimit(t, &s, "run")
						out, err = s.Resume(t.Context(), "run")
						check(t, err)
						ran = [3]int{3, 3, 1}
					} else {
						ran = [3]int{2, 2, 1}
					}
					if out.Status != Completed {
						t.Fatal(out.Status)
					}
					wantStarts(t, marks, ran)
				})
			}
		}
	}
}

func TestLoopRerun(t *testing.T) {
	for _, tc := range []struct {
		passAt int
		from   string
		added  [3]int
		limit  bool
		read   string
	}{
		{passAt: 1, from: "work-r2", added: [3]int{0, 0, 1}, read: "PASS"},
		{passAt: 1, from: "check-r3", added: [3]int{0, 0, 1}, read: "PASS"},
		{passAt: 2, from: "work", added: [3]int{1, 1, 1}, read: "PASS"},
		{passAt: 2, from: "check", added: [3]int{0, 1, 1}, read: "PASS"},
		{passAt: 2, from: "work-r2", added: [3]int{1, 1, 1}, read: "PASS"},
		{passAt: 2, from: "check-r2", added: [3]int{0, 1, 1}, read: "PASS"},
		{passAt: 2, from: "done", added: [3]int{0, 0, 1}, read: "PASS"},
		// These sources reached the limit and were continued past it.
		{passAt: 9, from: "work", added: [3]int{3, 3, 0}, limit: true},
		{passAt: 9, from: "check-r2", added: [3]int{1, 2, 0}, limit: true},
		{passAt: 9, from: "work-r3", added: [3]int{1, 1, 0}, limit: true},
		{passAt: 9, from: "done", added: [3]int{0, 0, 1}, read: "AGAIN"},
	} {
		for _, unequal := range []bool{false, true} {
			if unequal && tc.passAt == 9 {
				continue
			}
			t.Run(fmt.Sprintf("notEquals=%t/passAt=%d/%s", unequal, tc.passAt, tc.from), func(t *testing.T) {
				t.Parallel()
				marks := t.TempDir()
				s, _, _ := startLoop(t, loopWorkflow(marks, tc.passAt, unequal))
				_, err := s.Run(t.Context(), "run")
				check(t, err)
				if tc.passAt == 9 {
					continueLimit(t, &s, "run")
					_, err = s.Resume(t.Context(), "run")
					check(t, err)
				}
				before := starts(marks)
				out, err := s.Rerun(t.Context(), storage.RerunRequest{ParentID: "run", RunID: "child", StepID: tc.from, Sequence: loopCheckpoint(t, &s, "run").LastSequence})
				check(t, err)
				want := before
				for i, n := range tc.added {
					want[i] += n
				}
				wantStarts(t, marks, want)
				if tc.limit {
					wantLimit(t, &s, "child")
					return
				}
				if out.Status != Completed {
					t.Fatal(out.Status)
				}
				data, err := os.ReadFile(filepath.Join(marks, "done"))
				check(t, err)
				if lines := strings.Fields(string(data)); lines[len(lines)-1] != tc.read {
					t.Fatalf("done read %q, want %s", data, tc.read)
				}
			})
		}
	}
}

func TestLoopFailureAndRetry(t *testing.T) {
	for _, mode := range []string{"definite in round 2", "timeout in round 2", "after the loop", "after the notEquals loop"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			marks := t.TempDir()
			passAt := 3
			if strings.HasPrefix(mode, "after") {
				passAt = 2
			}
			d := loopWorkflow(marks, passAt, mode == "after the notEquals loop")
			switch mode {
			case "definite in round 2":
				d.Steps[1].Args[1] = strings.Replace(d.Steps[1].Args[1], "if ", `[ "$n" -ne 2 ] || exit 1; if `, 1)
			case "timeout in round 2":
				// Opening a pipe that nothing writes to blocks until the deadline.
				check(t, syscall.Mkfifo(filepath.Join(marks, "hang"), 0600))
				d.Steps[1].Args[1] = strings.Replace(d.Steps[1].Args[1], "if ", `[ "$n" -ne 2 ] || read x < "$1/hang"; if `, 1)
				d.Steps[1].Timeout = time.Second
			default:
				d.Steps[2] = mark("done", marks, `[ "$n" -ne 1 ]`)
			}
			s, _, _ := startLoop(t, d)
			_, err := s.Run(t.Context(), "run")
			if err == nil {
				t.Fatal("failure not reported")
			}
			c := loopCheckpoint(t, &s, "run")
			if c.Status != Failed || c.Uncertain != (mode == "timeout in round 2") {
				t.Fatalf("checkpoint: %+v", c)
			}
			out, err := s.Retry(t.Context(), "run", c.Steps[c.NextStep].StepID, c.LastSequence)
			switch mode {
			case "definite in round 2":
				check(t, err)
				wantStarts(t, marks, [3]int{2, 3, 1})
			case "timeout in round 2":
				if !errors.Is(err, ErrUnknownOutcome) {
					t.Fatalf("unsafe retry: %v", err)
				}
				wantStarts(t, marks, [3]int{2, 2, 0})
				return
			default:
				check(t, err)
				wantStarts(t, marks, [3]int{2, 2, 2})
			}
			if out.Status != Completed {
				t.Fatal(out.Status)
			}
		})
	}
}

func TestLoopContinueRefused(t *testing.T) {
	marks := t.TempDir()
	s, root, _ := startLoop(t, loopWorkflow(marks, 9, false))
	s.AllowSkip = nil
	_, err := s.Run(t.Context(), "run")
	check(t, err)
	c := wantLimit(t, &s, "run")
	allow := func(id, step string) bool { return id == "run" && step == "l-limit" }
	for name, tc := range map[string]struct {
		allow    func(string, string) bool
		step     string
		sequence int64
	}{
		"no policy":      {nil, "l-limit", c.LastSequence},
		"denied":         {func(string, string) bool { return false }, "l-limit", c.LastSequence},
		"old sequence":   {allow, "l-limit", c.LastSequence - 1},
		"other step":     {func(string, string) bool { return true }, "check-r3", c.LastSequence},
		"missing run":    {func(string, string) bool { return true }, "l-limit", c.LastSequence},
		"edited by hand": {allow, "l-limit", c.LastSequence},
	} {
		s.AllowSkip = tc.allow
		id := "run"
		if name == "missing run" {
			id = "other"
		}
		if name == "edited by hand" {
			check(t, os.WriteFile(filepath.Join(root, "edit"), []byte("x"), 0600))
		}
		if err := s.ContinuePastLimit(t.Context(), id, tc.step, tc.sequence); err == nil {
			t.Fatalf("%s: accepted", name)
		}
		if name == "edited by hand" {
			check(t, os.Remove(filepath.Join(root, "edit")))
		}
		if after := loopCheckpoint(t, &s, "run"); after.LastSequence != c.LastSequence {
			t.Fatalf("%s changed the run", name)
		}
	}
	s.AllowSkip = allow
	check(t, s.ContinuePastLimit(t.Context(), "run", "l-limit", c.LastSequence))
	wantStarts(t, marks, [3]int{3, 3, 0})
}

func TestLoopCancelAtLimit(t *testing.T) {
	marks := t.TempDir()
	s, _, path := startLoop(t, loopWorkflow(marks, 9, false))
	_, err := s.Run(t.Context(), "run")
	check(t, err)
	wantLimit(t, &s, "run")
	check(t, s.Cancel(t.Context(), "run"))
	reopenRun(t, &s, path)
	s.CheckSurvivors = noSurvivors
	c := loopCheckpoint(t, &s, "run")
	if c.Status != Cancelled || c.Steps[limitPosition].Status != Cancelled {
		t.Fatalf("checkpoint: %+v", c)
	}
	if err := s.ContinuePastLimit(t.Context(), "run", "l-limit", c.LastSequence); !errors.Is(err, storage.ErrStale) {
		t.Fatalf("continue after cancel: %v", err)
	}
	if _, err := s.Resume(t.Context(), "run"); !errors.Is(err, storage.ErrStale) {
		t.Fatalf("resume after cancel: %v", err)
	}
	wantStarts(t, marks, [3]int{3, 3, 0})
}

// A condition on the verdict is read from the last round that ran, both by the
// step and by a gate before it.
func TestLoopConditionAfterLoop(t *testing.T) {
	for _, passAt := range []int{2, 9} {
		for _, gated := range []bool{false, true} {
			t.Run(fmt.Sprintf("passAt=%d/gated=%t", passAt, gated), func(t *testing.T) {
				marks, pass := t.TempDir(), "PASS"
				d := loopWorkflow(marks, passAt, false)
				d.Steps[2].When = []workflow.Condition{{Ref: "steps.check.outputs.verdict.content", Test: "equals", Value: &pass}}
				if gated {
					d.Steps = slices.Insert(d.Steps, 2, workflow.Step{ID: "gate", Type: workflow.Approval, Action: "check", Target: "done"})
				}
				s, _, _ := startLoop(t, d)
				out, err := s.Run(t.Context(), "run")
				check(t, err)
				if passAt == 9 {
					continueLimit(t, &s, "run")
					out, err = s.Resume(t.Context(), "run")
					check(t, err)
				} else if gated {
					if out.Status != AwaitingApproval {
						t.Fatal(out.Status)
					}
					approveLoopGate(t, &s, "gate")
					out, err = s.ContinueAfterGate(t.Context(), "run")
					check(t, err)
				}
				if out.Status != Completed {
					t.Fatal(out.Status)
				}
				want := [3]int{2, 2, 1}
				if passAt == 9 {
					want = [3]int{3, 3, 0}
				}
				wantStarts(t, marks, want)
			})
		}
	}
}

// expiring is a context whose deadline passes exactly when expire is called.
type expiring struct {
	context.Context
	done  chan struct{}
	after []func()
}

func (e *expiring) Done() <-chan struct{} { return e.done }

func (e *expiring) Err() error {
	select {
	case <-e.done:
		return context.DeadlineExceeded
	default:
		return nil
	}
}

// AfterFunc lets derived contexts expire at once, not from another goroutine.
func (e *expiring) AfterFunc(f func()) func() bool {
	i := len(e.after)
	e.after = append(e.after, f)
	return func() bool { e.after[i] = func() {}; return true }
}

func (e *expiring) expire() {
	close(e.done)
	for _, f := range e.after {
		f()
	}
}

func TestLoopLimitNeverFails(t *testing.T) {
	// The fault happens after check-r3 or the skipped check-r3, so the limit
	// record is what the scheduler reads next.
	t.Run("deadline", func(t *testing.T) {
		marks := t.TempDir()
		s, _, path := startLoop(t, loopWorkflow(marks, 2, false))
		ctx := &expiring{Context: context.Background(), done: make(chan struct{})}
		atBoundary(&s, limitPosition, ctx.expire)
		out, err := s.Run(ctx, "run")
		s.Snapshots.SetEventHook(nil)
		if !errors.Is(err, context.DeadlineExceeded) || out.Status != Paused {
			t.Fatalf("deadline: %+v %v", out, err)
		}
		reopenRun(t, &s, path)
		s.CheckSurvivors = noSurvivors
		if c := loopCheckpoint(t, &s, "run"); c.Status != Paused || c.NextStep != limitPosition || c.Steps[limitPosition].Status != Pending {
			t.Fatalf("checkpoint: %+v", c)
		}
		out, err = s.Resume(t.Context(), "run")
		check(t, err)
		if out.Status != Completed {
			t.Fatal(out.Status)
		}
		wantStarts(t, marks, [3]int{2, 2, 1})
	})
	t.Run("unreadable verdict", func(t *testing.T) {
		marks := t.TempDir()
		s, _, _ := startLoop(t, loopWorkflow(marks, 9, false))
		atBoundary(&s, limitPosition, func() {
			path, err := s.Artifacts.Path(loopCheckpoint(t, &s, "run").Artifacts[0])
			check(t, err)
			check(t, os.Chmod(path, 0600))
			check(t, os.WriteFile(path, []byte("changed"), 0600))
		})
		out, err := s.Run(t.Context(), "run")
		s.Snapshots.SetEventHook(nil)
		if err == nil || out.Status != Paused {
			t.Fatalf("read error: %+v %v", out, err)
		}
		c := loopCheckpoint(t, &s, "run")
		if c.Status != Paused || c.Steps[limitPosition].Status != Pending {
			t.Fatalf("checkpoint: %+v", c)
		}
		if _, err := s.Resume(t.Context(), "run"); err == nil {
			t.Fatal("resumed over an unreadable verdict")
		}
		if err := s.ContinuePastLimit(t.Context(), "run", "l-limit", c.LastSequence); err == nil {
			t.Fatal("continued over an unreadable verdict")
		}
		wantStarts(t, marks, [3]int{3, 3, 0})
	})
}

func approveLoopGate(t *testing.T, s *Scheduler, gate string) storage.Gate {
	t.Helper()
	decisions := Decisions{Store: s.Snapshots, Artifacts: s.Artifacts}
	s.Revalidate = decisions.Revalidate
	opened, err := decisions.OpenGate(t.Context(), "run", gate, time.Now().Add(time.Hour))
	check(t, err)
	check(t, decisions.DecideGate(t.Context(), opened, storage.Approved, ""))
	return opened
}

// The last case has no loop: an edit after the approval stops that run the
// same way, so a loop adds no rule of its own.
func TestLoopApprovalBeforeLoop(t *testing.T) {
	for _, tc := range []struct{ loops, edits bool }{{true, false}, {true, true}, {false, true}} {
		t.Run(fmt.Sprintf("loops=%t/editsWorkspace=%t", tc.loops, tc.edits), func(t *testing.T) {
			marks := t.TempDir()
			d := loopWorkflow(marks, 2, false)
			if tc.edits {
				d.Steps[0] = mark("work", marks, `echo edit >> edited`)
			}
			if !tc.loops {
				d.Loops = nil
			}
			d.Steps = append([]workflow.Step{{ID: "gate", Type: workflow.Approval, Action: "check", Target: "done"}}, d.Steps...)
			s, _, _ := startLoop(t, d)
			out, err := s.Run(t.Context(), "run")
			check(t, err)
			if out.Status != AwaitingApproval {
				t.Fatal(out.Status)
			}
			approveLoopGate(t, &s, "gate")
			out, err = s.ContinueAfterGate(t.Context(), "run")
			if tc.edits {
				if !errors.Is(err, ErrReviewRequired) || out.Status != Paused {
					t.Fatalf("stale approval accepted: %+v %v", out, err)
				}
				rounds := 2
				if !tc.loops {
					rounds = 1
				}
				wantStarts(t, marks, [3]int{rounds, rounds, 0})
				return
			}
			check(t, err)
			if out.Status != Completed {
				t.Fatal(out.Status)
			}
			wantStarts(t, marks, [3]int{2, 2, 1})
		})
	}
}

func TestLoopApprovalAfterLoop(t *testing.T) {
	for passAt, evidence := range map[int]string{1: "check", 2: "check-r2", 9: "check-r3"} {
		t.Run(strconv.Itoa(passAt), func(t *testing.T) {
			marks := t.TempDir()
			d := loopWorkflow(marks, passAt, false)
			d.Steps = slices.Insert(d.Steps, 2, workflow.Step{ID: "gate", Type: workflow.Approval, Action: "check", Target: "done", Evidence: []string{"steps.check.outputs.verdict"}})
			s, _, _ := startLoop(t, d)
			out, err := s.Run(t.Context(), "run")
			check(t, err)
			if passAt == 9 {
				continueLimit(t, &s, "run")
				out, err = s.Resume(t.Context(), "run")
				check(t, err)
			}
			if out.Status != AwaitingApproval {
				t.Fatal(out.Status)
			}
			gate := approveLoopGate(t, &s, "gate")
			if len(gate.Scope.Evidence) != 1 || gate.Scope.Evidence[0].Key.StepID != evidence {
				t.Fatalf("evidence %+v, want %s", gate.Scope.Evidence, evidence)
			}
			out, err = s.ContinueAfterGate(t.Context(), "run")
			check(t, err)
			if out.Status != Completed {
				t.Fatal(out.Status)
			}
			wantStarts(t, marks, [3]int{min(passAt, 3), min(passAt, 3), 1})
		})
	}
}

func TestLoopAgentUsesSourceAndRowIDs(t *testing.T) {
	pass := "PASS"
	d := workflow.Definition{Version: 1, Name: "loop",
		Steps: []workflow.Step{{ID: "fix", Type: workflow.Agent, Agent: "codex", Profile: "default", Timeout: time.Minute,
			Prompt:  "Last: {{previous.fix.outputs.verdict.content}}",
			Retry:   &workflow.Retry{MaxAttempts: 2},
			Outputs: map[string]workflow.Output{"verdict": {Source: workflow.FinalLine, Filename: "verdict.txt", Required: true, Values: []string{"PASS", "AGAIN"}}}}},
		Loops: []workflow.Loop{{ID: "l", First: "fix", Last: "fix", Until: workflow.Until{Output: "verdict", Equals: &pass}, MaxRounds: 3}}}
	// Only a reviewed desktop start asks for the executable of each step.
	data := t.TempDir()
	db, err := storage.Open(t.Context(), filepath.Join(data, "vela.db"))
	check(t, err)
	t.Cleanup(func() { db.Close() })
	store, err := artifacts.Open(data, 1<<20)
	check(t, err)
	t.Cleanup(func() { store.Close() })
	project, err := db.PutProject(t.Context(), storage.Project{Name: "p", Root: t.TempDir()})
	check(t, err)
	check(t, db.SelectProject(t.Context(), project.ID))
	version, err := db.PutWorkflow(t.Context(), "", "", d)
	check(t, err)
	generation, err := db.Generation(t.Context())
	check(t, err)
	review := storage.ReviewKey{ProjectID: project.ID, WorkflowID: version.WorkflowID, VersionID: version.ID, Digest: "d", Generation: generation}
	check(t, db.RecordReview(t.Context(), review))
	expanded, err := workflow.Expand(version.Definition)
	check(t, err)
	frozen, err := workflow.Freeze(expanded, project.Root, nil)
	check(t, err)
	frozen.Managed, frozen.UIStart = true, true
	check(t, db.SaveReviewedSnapshot(t.Context(), review, "run", frozen))
	s := Scheduler{Snapshots: db, Artifacts: store}
	var prompts, rows, policies []string
	s.RevalidateWorkspace = func(context.Context, string, string) error { return nil }
	s.ReviewedExecutable = func(id string) (string, error) { rows = append(rows, id); return "/usr/bin/true", nil }
	s.Repeatable = func(_, id string) bool { policies = append(policies, id); return true }
	s.Adapter = func(string, string) executor.Adapter {
		return scriptedAgent{run: func(_ context.Context, a executor.Attempt, emit func(executor.Event)) error {
			prompts = append(prompts, a.Prompt)
			result := executor.Result{Status: executor.Completed, FinalResponse: "AGAIN"}
			switch len(prompts) {
			case 2:
				result = executor.Result{Status: executor.Failed, Reason: "synthetic failure"}
			case 3:
				result.FinalResponse = "PASS"
			}
			emit(executor.Event{Key: a.Key, Kind: executor.Terminal, Result: result})
			return nil
		}}
	}
	out, err := s.Run(t.Context(), "run")
	check(t, err)
	if out.Status != Completed {
		t.Fatal(out.Status)
	}
	for name, got := range map[string][2][]string{
		"prompts":  {prompts, {"Last: ", "Last: AGAIN", "Last: AGAIN"}},
		"rows":     {rows, {"fix", "fix-r2", "fix-r2"}},
		"policies": {policies, {"fix"}},
	} {
		if !slices.Equal(got[0], got[1]) {
			t.Errorf("%s = %q, want %q", name, got[0], got[1])
		}
	}
}

func TestLoopForecast(t *testing.T) {
	pass, on := "PASS", "on"
	output := func(name string) map[string]workflow.Output {
		return map[string]workflow.Output{name: {Source: workflow.FinalLine, Filename: name, Required: true, Values: []string{"PASS", "AGAIN"}}}
	}
	d := workflow.Definition{Version: 1, Name: "loop", Inputs: map[string]workflow.Input{"note": {Type: "string"}},
		Steps: []workflow.Step{
			{ID: "gate", Type: workflow.Approval, Action: "check", Target: "report"},
			{ID: "note", Type: workflow.Command, Executable: "true", Timeout: time.Second, Outputs: output("text"), When: []workflow.Condition{{Ref: "inputs.note", Test: "equals", Value: &on}}},
			{ID: "check", Type: workflow.Command, Executable: "true", Timeout: time.Second, Outputs: output("verdict")},
			{ID: "report", Type: workflow.Command, Executable: "true", When: []workflow.Condition{{Ref: "steps.note.outputs.text.content", Test: "present"}}},
		},
		Loops: []workflow.Loop{{ID: "l", First: "note", Last: "check", Until: workflow.Until{Output: "verdict", Equals: &pass}, MaxRounds: 2}}}
	expanded, err := workflow.Expand(d)
	check(t, err)
	frozen := workflow.Frozen{Inputs: map[string]string{"note": "off"}}

	// gate, note, check, note-r2, check-r2, l-limit, report
	got, _ := compareForecast(t, expanded, frozen, nil, 0)
	want := []Outlook{WillRun, WillSkip, WillRun, WillSkip, MaySkip, MaySkip, MaySkip}
	if !slices.Equal(got, want) {
		t.Fatalf("new run = %v, want %v", got, want)
	}

	// Once the loop has finished, report reads note from the last round that
	// ran, which reads as empty only where that round skipped it.
	run := storage.ConditionDecision{Outcome: storage.ConditionRun}
	skip := storage.ConditionDecision{Outcome: storage.ConditionOwnFalse}
	for _, tc := range []struct {
		saved map[string]storage.ConditionDecision
		want  Outlook
	}{
		{map[string]storage.ConditionDecision{"note": run, "check-r2": run, "note-r2": skip, "l-limit": run}, WillSkip},
		{map[string]storage.ConditionDecision{"note": run, "check-r2": skip, "note-r2": skip, "l-limit": skip}, MaySkip},
	} {
		if got, _ = compareForecast(t, expanded, frozen, tc.saved, 6); got[6] != tc.want {
			t.Fatalf("after the loop = %v, want %s", got, tc.want)
		}
	}

	// A second loop that has not started leaves the first one settled for the
	// steps between them, here report and not for the last step.
	last := d.Steps[3]
	last.ID = "last"
	d.Steps = append(d.Steps, workflow.Step{ID: "again", Type: workflow.Command, Executable: "true", Timeout: time.Second, Outputs: output("verdict")}, last)
	d.Loops = append(d.Loops, workflow.Loop{ID: "m", First: "again", Last: "again", Until: workflow.Until{Output: "verdict", Equals: &pass}, MaxRounds: 2})
	expanded, err = workflow.Expand(d)
	check(t, err)
	// gate, note, check, note-r2, check-r2, l-limit, report, again, again-r2,
	// m-limit, last
	got, _ = compareForecast(t, expanded, frozen, map[string]storage.ConditionDecision{"note": run, "check-r2": run, "note-r2": skip, "l-limit": run}, 6)
	if got[6] != WillSkip || got[10] != MaySkip {
		t.Fatalf("between and after two loops = %v", got)
	}
}
