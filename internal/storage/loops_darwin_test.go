package storage

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/minhntothex/vela/internal/artifacts"
	"github.com/minhntothex/vela/internal/executor"
	"github.com/minhntothex/vela/internal/workflow"
)

const limitStep = "fix-limit"

// loopSteps is a loop of work and check, with done after it unless the loop is
// last. Its rounds expand to work, check, work-r2, check-r2 and fix-limit.
func loopSteps(last bool) workflow.Definition {
	command := func(id string) workflow.Step {
		return workflow.Step{ID: id, Type: workflow.Command, Executable: "true", Timeout: time.Second}
	}
	check := command("check")
	check.Outputs = map[string]workflow.Output{"verdict": {Source: workflow.FinalLine, Filename: "verdict.txt", Required: true, Values: []string{"PASS", "CHANGES"}}}
	pass := "PASS"
	d := workflow.Definition{Version: 1, Name: "loop", Steps: []workflow.Step{command("work"), check, command("done")},
		Loops: []workflow.Loop{{ID: "fix", First: "work", Last: "check", Until: workflow.Until{Output: "verdict", Equals: &pass}, MaxRounds: 2}}}
	if last {
		d.Steps = d.Steps[:2]
	}
	return d
}

type loopRun struct {
	t    *testing.T
	s    *Store
	path string
	id   string
}

// newLoopRun starts a run the way the app will: it freezes the expanded steps.
func newLoopRun(t *testing.T, d workflow.Definition) *loopRun {
	t.Helper()
	path := filepath.Join(t.TempDir(), "loops.db")
	r := &loopRun{t: t, s: openTestStore(t, path), path: path, id: "run"}
	requireOK(t, r.s.SaveWorkflowVersion(t.Context(), WorkflowVersion{ID: "v", WorkflowID: "wf", Definition: d}))
	r.start("run")
	return r
}

func (r *loopRun) start(id string) {
	t := r.t
	t.Helper()
	version, err := r.s.LoadWorkflowVersion(t.Context(), "v")
	requireOK(t, err)
	out, err := workflow.Expand(version.Definition)
	requireOK(t, err)
	frozen, err := workflow.Freeze(out, t.TempDir(), nil)
	requireOK(t, err)
	data, err := json.Marshal(frozen)
	requireOK(t, err)
	_, err = r.s.db.Exec(`INSERT INTO run_snapshots(run_id,workflow_version_id,frozen_json) VALUES(?,'v',?)`, id, data)
	requireOK(t, err)
	_, err = r.s.StartRun(t.Context(), id)
	requireOK(t, err)
}

// reopen proves that the state just written loads in a new process.
func (r *loopRun) reopen() (Checkpoint, RunDetail) {
	t := r.t
	t.Helper()
	requireOK(t, r.s.Close())
	r.s = openTestStore(t, r.path)
	c, err := r.s.LoadCheckpoint(t.Context(), r.id)
	requireOK(t, err)
	detail, err := r.s.LoadRunDetail(t.Context(), r.id)
	requireOK(t, err)
	_, err = r.s.LoadRunSnapshot(t.Context(), r.id)
	requireOK(t, err)
	return c, detail
}

func (r *loopRun) cursor() (Checkpoint, workflow.Step) {
	t := r.t
	t.Helper()
	c, err := r.s.LoadCheckpoint(t.Context(), r.id)
	requireOK(t, err)
	snap, err := r.s.LoadRunSnapshot(t.Context(), r.id)
	requireOK(t, err)
	return c, snap.Version.Definition.Steps[c.NextStep]
}

// decide gives the decision of a step whose conditions all match, or whose
// first condition fails.
func decide(step workflow.Step, match bool) ConditionDecision {
	d := ConditionDecision{Outcome: ConditionRun}
	for _, condition := range step.When {
		d.Results = append(d.Results, workflow.ConditionResult{Ref: condition.Ref, Test: condition.Test, Match: match})
		if !match {
			d.Outcome = ConditionOwnFalse
			break
		}
	}
	return d
}

func verdictFile(key executor.AttemptKey, value string) artifacts.Metadata {
	return artifacts.Metadata{Key: key, Name: "verdict", Source: workflow.FinalLine, Filename: "verdict.txt", Size: int64(len(value)), SHA256: sha256.Sum256([]byte(value))}
}

// run completes the step at the cursor. verdict is used by a step that has one.
func (r *loopRun) run(verdict string) {
	t := r.t
	t.Helper()
	c, step := r.cursor()
	key := executor.AttemptKey{RunID: r.id, StepID: step.ID, AttemptID: step.ID + "-a"}
	if len(step.When) > 0 {
		requireOK(t, r.s.BeginConditionalAttempt(t.Context(), key, c.LastSequence, decide(step, true)))
	} else {
		requireOK(t, r.s.BeginAttempt(t.Context(), key))
	}
	r.reopen()
	var outputs []artifacts.Metadata
	if len(step.Outputs) > 0 {
		outputs = []artifacts.Metadata{verdictFile(key, verdict)}
	}
	requireOK(t, r.s.FinishAttempt(t.Context(), key, Completed, nil, outputs))
}

func (r *loopRun) skip() {
	t := r.t
	t.Helper()
	c, step := r.cursor()
	requireOK(t, r.s.FinishConditionalPending(t.Context(), r.id, step.ID, Skipped, c.LastSequence, decide(step, false)))
}

// atLimit runs both rounds with the given verdicts and pauses on the record,
// reopening after every transition.
func (r *loopRun) atLimit(first, second string) Checkpoint {
	t := r.t
	t.Helper()
	for _, verdict := range []string{"", first, "", second} {
		r.run(verdict)
		r.reopen()
	}
	requireOK(t, r.s.FinishPending(t.Context(), r.id, limitStep, Paused))
	c, _ := r.reopen()
	if c.Status != Paused || c.Steps[c.NextStep].StepID != limitStep {
		t.Fatalf("not paused at the limit: %+v", c)
	}
	return c
}

func stale(t *testing.T, name string, err error) {
	t.Helper()
	if !errors.Is(err, ErrStale) {
		t.Errorf("%s: %v", name, err)
	}
}

func allowSkip(string, string) bool { return true }

func (r *loopRun) link(parent, child, from string) {
	t := r.t
	t.Helper()
	c, err := r.s.LoadCheckpoint(t.Context(), parent)
	requireOK(t, err)
	requireOK(t, r.s.LinkRun(t.Context(), RerunRequest{ParentID: parent, RunID: child, StepID: from, Sequence: c.LastSequence}))
	r.id = child
}

func (r *loopRun) resume() {
	t := r.t
	t.Helper()
	c, err := r.s.LoadCheckpoint(t.Context(), r.id)
	requireOK(t, err)
	requireOK(t, r.s.ResumeRun(t.Context(), r.id, c.LastSequence))
}

func TestLimitRecordRefusesOtherWrites(t *testing.T) {
	ctx := t.Context()
	r := newLoopRun(t, loopSteps(false))
	for _, verdict := range []string{"", "CHANGES", "", "CHANGES"} {
		r.run(verdict)
	}
	c, step := r.cursor()
	key := executor.AttemptKey{RunID: "run", StepID: limitStep, AttemptID: "a"}
	stale(t, "attempt", r.s.BeginAttempt(ctx, key))
	stale(t, "conditional attempt", r.s.BeginConditionalAttempt(ctx, key, c.LastSequence, decide(step, true)))
	stale(t, "failure", r.s.FinishPending(ctx, "run", limitStep, Failed))
	stale(t, "skip without decision", r.s.FinishPending(ctx, "run", limitStep, Skipped))
	stale(t, "approval", r.s.FinishPending(ctx, "run", limitStep, AwaitingApproval))
	stale(t, "continue while running", r.s.ContinuePastLimit(ctx, "run", limitStep, c.LastSequence))
	after, _ := r.reopen()
	if !reflect.DeepEqual(after, c) {
		t.Fatalf("refused writes changed the run: %+v", after)
	}

	requireOK(t, r.s.FinishPending(ctx, "run", limitStep, Paused))
	c, _ = r.reopen()
	stale(t, "manual skip", r.s.SkipStep(ctx, "run", limitStep, c.LastSequence, allowSkip))
	snap, err := r.s.LoadRunSnapshot(ctx, "run")
	requireOK(t, err)
	_, err = RerunStart(snap, RerunRequest{ParentID: "run", RunID: "child", StepID: limitStep})
	stale(t, "rerun target", err)
}

func TestContinuePastLimit(t *testing.T) {
	ctx := t.Context()
	r := newLoopRun(t, loopSteps(false))
	c := r.atLimit("CHANGES", "CHANGES")
	stale(t, "old sequence", r.s.ContinuePastLimit(ctx, "run", limitStep, c.LastSequence-1))
	stale(t, "other step", r.s.ContinuePastLimit(ctx, "run", "done", c.LastSequence))
	stale(t, "other run", r.s.ContinuePastLimit(ctx, "absent", limitStep, c.LastSequence))
	requireOK(t, r.s.ContinuePastLimit(ctx, "run", limitStep, c.LastSequence))
	after, detail := r.reopen()
	record := after.Steps[4]
	if after.Status != Paused || after.NextStep != 5 || record.Status != Completed || len(record.Attempts) != 0 ||
		after.Conditions[limitStep].Outcome != ConditionRun || detail.Steps[4].ConditionDecision == nil {
		t.Fatalf("continued: %+v", after)
	}
	events, err := r.s.EventsAfter(ctx, "run", c.LastSequence)
	requireOK(t, err)
	if len(events) != 2 || events[0].Key.StepID != limitStep || events[0].Status != Completed || events[1].Status != Paused {
		t.Fatalf("events: %+v", events)
	}
	stale(t, "second continue", r.s.ContinuePastLimit(ctx, "run", limitStep, after.LastSequence))
	r.resume()
	r.reopen()
	r.run("")
	done, _ := r.reopen()
	if done.Status != Completed {
		t.Fatalf("status: %s", done.Status)
	}

	// The record and its proof survive one linked rerun and then another.
	r.link("run", "child", "done")
	child, _ := r.reopen()
	r.resume()
	r.run("")
	r.reopen()
	r.link("child", "grandchild", "done")
	grandchild, detail := r.reopen()
	for _, linked := range []Checkpoint{child, grandchild} {
		if linked.Steps[4].Status != Completed || !reflect.DeepEqual(linked.Conditions, done.Conditions) {
			t.Fatalf("linked: %+v", linked)
		}
	}
	if detail.Steps[4].ConditionDecision == nil || detail.Steps[3].ReusedFrom == nil {
		t.Fatalf("linked detail: %+v", detail.Steps)
	}

	// A rerun from inside a round copies the earlier rounds.
	r.link("run", "middle", "work-r2")
	middle, _ := r.reopen()
	if middle.NextStep != 2 || middle.Steps[4].Status != Pending {
		t.Fatalf("middle: %+v", middle)
	}
}

func TestContinueRefusals(t *testing.T) {
	for _, tc := range []struct{ name, first, second, change string }{
		{name: "last round passed", first: "CHANGES", second: "PASS"},
		{name: "earlier round passed", first: "PASS", second: "CHANGES"},
		{name: "stored verdict passed", first: "CHANGES", second: "CHANGES",
			change: `UPDATE artifacts SET size=4,sha256=X'` + hexSum("PASS") + `' WHERE step_id='check-r2'`},
		{name: "unlisted verdict", first: "CHANGES", second: "CHANGES",
			change: `UPDATE artifacts SET size=5,sha256=X'` + hexSum("OTHER") + `' WHERE step_id='check'`},
		{name: "missing verdict", first: "CHANGES", second: "CHANGES", change: `DELETE FROM artifacts WHERE step_id='check'`},
		{name: "uncertain", first: "CHANGES", second: "CHANGES", change: `UPDATE step_attempts SET uncertain=1 WHERE step_id='work'`},
		{name: "running attempt", first: "CHANGES", second: "CHANGES", change: `UPDATE step_attempts SET status='running' WHERE step_id='work'`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			r := newLoopRun(t, loopSteps(false))
			c := r.atLimit(tc.first, tc.second)
			if tc.change != "" {
				_, err := r.s.db.Exec(tc.change)
				requireOK(t, err)
			}
			stale(t, "continue", r.s.ContinuePastLimit(ctx, "run", limitStep, c.LastSequence))
			events, err := r.s.EventsAfter(ctx, "run", c.LastSequence)
			requireOK(t, err)
			if len(events) != 0 {
				t.Fatalf("events: %+v", events)
			}
		})
	}
}

func TestContinueRaces(t *testing.T) {
	ctx := t.Context()
	both := func(r *loopRun, a, b func() error) (error, error) {
		first, second := make(chan error, 1), make(chan error, 1)
		start := make(chan struct{})
		go func() { <-start; first <- a() }()
		go func() { <-start; second <- b() }()
		close(start)
		return <-first, <-second
	}
	t.Run("two continues", func(t *testing.T) {
		r := newLoopRun(t, loopSteps(false))
		c := r.atLimit("CHANGES", "CHANGES")
		next := func() error { return r.s.ContinuePastLimit(ctx, "run", limitStep, c.LastSequence) }
		a, b := both(r, next, next)
		if !(a == nil && errors.Is(b, ErrStale) || b == nil && errors.Is(a, ErrStale)) {
			t.Fatalf("results: %v %v", a, b)
		}
		r.reopen()
	})
	for _, last := range []bool{true, false} {
		t.Run(map[bool]string{true: "cancel, loop last", false: "cancel, loop in the middle"}[last], func(t *testing.T) {
			r := newLoopRun(t, loopSteps(last))
			for i := range 20 {
				c := r.atLimit("CHANGES", "CHANGES")
				a, b := both(r,
					func() error { return r.s.ContinuePastLimit(ctx, r.id, limitStep, c.LastSequence) },
					func() error { return r.s.RequestControl(ctx, r.id, CancelRequested, false) })
				after, _ := r.reopen()
				record := after.Steps[4].Status
				switch {
				case errors.Is(a, ErrStale) && b == nil: // Cancel came first.
					if after.Status != Cancelled || record != Cancelled {
						t.Fatalf("cancelled: %s %s", after.Status, record)
					}
				case a == nil && last && errors.Is(b, ErrStale):
					if after.Status != Completed || record != Completed {
						t.Fatalf("completed: %s %s", after.Status, record)
					}
				case a == nil && !last && b == nil: // Continued, then cancelled at the next step.
					if after.Status != Cancelled || record != Completed || after.Steps[5].Status != Cancelled {
						t.Fatalf("both: %s %s", after.Status, record)
					}
				default:
					t.Fatalf("results: %v %v", a, b)
				}
				r.id = "run-" + strings.Repeat("x", i+1)
				r.start(r.id)
			}
		})
	}
}

func TestLoopLast(t *testing.T) {
	ctx := t.Context()
	r := newLoopRun(t, loopSteps(true))
	c := r.atLimit("CHANGES", "CHANGES")
	requireOK(t, r.s.ContinuePastLimit(ctx, "run", limitStep, c.LastSequence))
	done, _ := r.reopen()
	if done.Status != Completed || done.NextStep != 5 {
		t.Fatalf("completed: %+v", done)
	}
	r.link("run", "child", "check-r2")
	r.reopen()
}

func TestReopenAfterFailureRetryAndInterrupt(t *testing.T) {
	ctx := t.Context()
	r := newLoopRun(t, loopSteps(false))
	r.run("")
	r.run("CHANGES")
	c, step := r.cursor()
	key := executor.AttemptKey{RunID: "run", StepID: step.ID, AttemptID: "failed"}
	requireOK(t, r.s.BeginConditionalAttempt(ctx, key, c.LastSequence, decide(step, true)))
	requireOK(t, r.s.FinishAttempt(ctx, key, Failed, errors.New("boom"), nil))
	c, _ = r.reopen()
	requireOK(t, r.s.PrepareRetry(ctx, "run", step.ID, c.LastSequence))
	r.reopen()
	r.resume()
	r.run("")
	c, step = r.cursor()
	key = executor.AttemptKey{RunID: "run", StepID: step.ID, AttemptID: "lost"}
	requireOK(t, r.s.BeginConditionalAttempt(ctx, key, c.LastSequence, decide(step, true)))
	c, _ = r.reopen()
	requireOK(t, r.s.InterruptAbandoned(ctx, "run", c.LastSequence))
	after, _ := r.reopen()
	if after.Status != Interrupted || after.Steps[4].Status != Pending {
		t.Fatalf("interrupted: %+v", after)
	}
}

// A linked run can reach the limit with an earlier round's verdict reused from
// its parent.
func TestContinueWithReusedVerdict(t *testing.T) {
	ctx := t.Context()
	r := newLoopRun(t, loopSteps(false))
	r.atLimit("CHANGES", "CHANGES")
	requireOK(t, r.s.RequestControl(ctx, "run", CancelRequested, false))
	r.link("run", "child", "work-r2")
	r.resume()
	r.run("")
	r.run("CHANGES")
	requireOK(t, r.s.FinishPending(ctx, "child", limitStep, Paused))
	c, _ := r.reopen()
	if _, reused := c.Reused["check"]; !reused {
		t.Fatalf("round 1 ran again: %+v", c)
	}
	requireOK(t, r.s.ContinuePastLimit(ctx, "child", limitStep, c.LastSequence))
	after, _ := r.reopen()
	if after.Steps[4].Status != Completed || after.Status != Paused {
		t.Fatalf("continued: %+v", after)
	}
}

// The two ways to leave the record must not be mixed up: a skip means that a
// round passed.
func TestLimitReachedAtBoundary(t *testing.T) {
	for _, tc := range []struct {
		verdict string
		want    bool
	}{{"PASS", false}, {"CHANGES", true}} {
		t.Run(tc.verdict, func(t *testing.T) {
			r := newLoopRun(t, loopSteps(false))
			c := r.atLimit("CHANGES", tc.verdict)
			_, detail := r.reopen()
			if c.LimitReached != tc.want || detail.LimitReached != tc.want {
				t.Fatalf("checkpoint=%v detail=%v", c.LimitReached, detail.LimitReached)
			}
		})
	}
}

func TestPassedRoundSkipsLimit(t *testing.T) {
	r := newLoopRun(t, loopSteps(false))
	r.run("")
	r.run("PASS")
	for range 3 { // work-r2, check-r2 and the record.
		r.skip()
		r.reopen()
	}
	r.run("")
	done, detail := r.reopen()
	if done.Status != Completed || done.Steps[4].Status != Skipped || detail.Steps[4].SkipReason != "loop_passed" {
		t.Fatalf("passed: %+v", done)
	}
	step := detail.Steps[2]
	if step.SourceID != "work" || step.Loop != "fix" || step.Round != 2 || step.Generated != 2 || step.SkipReason != "loop_passed" || len(step.GeneratedResults) != 1 || step.ConditionDecision != nil {
		t.Fatalf("round detail: %+v", step)
	}
	if !detail.Steps[4].Limit || detail.Steps[4].SkipReason != "loop_passed" {
		t.Fatalf("limit detail: %+v", detail.Steps[4])
	}
	r.link("run", "child", "done")
	child, _ := r.reopen()
	if child.Steps[4].Status != Skipped {
		t.Fatalf("linked: %+v", child)
	}
}

func TestRoundConditionDetail(t *testing.T) {
	d := loopSteps(false)
	d.Inputs = map[string]workflow.Input{"x": {Type: "string"}}
	d.Steps[0].When = []workflow.Condition{{Ref: "inputs.x", Test: "present"}}
	r := newLoopRun(t, d)
	r.skip()
	r.run("CHANGES")

	c, step := r.cursor()
	decision := ConditionDecision{Outcome: ConditionOwnFalse}
	for i, condition := range step.When {
		decision.Results = append(decision.Results, workflow.ConditionResult{
			Ref: condition.Ref, Test: condition.Test, Match: i < 2,
		})
	}
	requireOK(t, r.s.FinishConditionalPending(t.Context(), r.id, step.ID, Skipped, c.LastSequence, decision))
	_, detail := r.reopen()
	got := detail.Steps[c.NextStep]
	if got.SkipReason != "condition" || got.Generated != 2 || len(got.GeneratedResults) != 2 ||
		len(got.ConditionDecision.Results) != 1 || got.ConditionDecision.Results[0].Match {
		t.Fatalf("condition detail: %+v", got)
	}
}

func TestCancelAtLimit(t *testing.T) {
	ctx := t.Context()
	t.Run("paused", func(t *testing.T) {
		r := newLoopRun(t, loopSteps(false))
		c := r.atLimit("CHANGES", "CHANGES")
		requireOK(t, r.s.RequestControl(ctx, "run", CancelRequested, false))
		after, _ := r.reopen()
		if after.Status != Cancelled || after.Steps[4].Status != Cancelled {
			t.Fatalf("cancelled: %+v", after)
		}
		stale(t, "continue", r.s.ContinuePastLimit(ctx, "run", limitStep, c.LastSequence))
		r.link("run", "child", "work-r2")
		r.reopen()
	})
	t.Run("requested before the record", func(t *testing.T) {
		r := newLoopRun(t, loopSteps(false))
		for _, verdict := range []string{"", "CHANGES", "", "CHANGES"} {
			r.run(verdict)
		}
		requireOK(t, r.s.RequestControl(ctx, "run", CancelRequested, true))
		if err := r.s.FinishPending(ctx, "run", limitStep, Paused); !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
		r.reopen()
	})
}

func hexSum(value string) string {
	sum := sha256.Sum256([]byte(value))
	const digits = "0123456789ABCDEF"
	var out strings.Builder
	for _, b := range sum {
		out.WriteByte(digits[b>>4])
		out.WriteByte(digits[b&15])
	}
	return out.String()
}

// unloadable requires every reader of a run's steps to fail with want.
func unloadable(t *testing.T, s *Store, id string, want error) {
	t.Helper()
	ctx := t.Context()
	if _, err := s.LoadCheckpoint(ctx, id); !errors.Is(err, want) {
		t.Errorf("checkpoint: %v", err)
	}
	if _, err := s.LoadRunDetail(ctx, id); !errors.Is(err, want) {
		t.Errorf("detail: %v", err)
	}
}

func TestTamperedExpansion(t *testing.T) {
	for name, change := range map[string]string{
		"version":   `json_set(frozen_json,'$.Expansion.Version',2)`,
		"origin":    `json_set(frozen_json,'$.Expansion.Origins[2].Round',7)`,
		"digest":    `json_set(frozen_json,'$.Expansion.Digest[0]',(json_extract(frozen_json,'$.Expansion.Digest[0]')+1)%256)`,
		"no record": `json_remove(frozen_json,'$.Expansion')`,
	} {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			r := newLoopRun(t, loopSteps(false))
			c := r.atLimit("CHANGES", "CHANGES")
			r.start("other")
			// json_set returns text; the column holds a blob.
			_, err := r.s.db.Exec(`UPDATE run_snapshots SET frozen_json=CAST(` + change + ` AS BLOB) WHERE run_id='run'`)
			requireOK(t, err)

			want := workflow.ErrExpansionMismatch
			unloadable(t, r.s, "run", want)
			if _, err := r.s.LoadRunSnapshot(ctx, "run"); !errors.Is(err, want) {
				t.Errorf("snapshot: %v", err)
			}
			if err := r.s.ContinuePastLimit(ctx, "run", limitStep, c.LastSequence); !errors.Is(err, want) {
				t.Errorf("continue: %v", err)
			}
			if err := r.s.SkipStep(ctx, "run", limitStep, c.LastSequence, allowSkip); !errors.Is(err, want) {
				t.Errorf("skip: %v", err)
			}
			if err := r.s.LinkRun(ctx, RerunRequest{ParentID: "run", RunID: "child", StepID: "work", Sequence: c.LastSequence}); !errors.Is(err, want) {
				t.Errorf("linked rerun: %v", err)
			}
			// The history list and the other run still work.
			page, err := r.s.ListRuns(ctx, HistoryFilter{})
			requireOK(t, err)
			if len(page.Items) != 2 {
				t.Fatalf("history: %+v", page.Items)
			}
			_, err = r.s.LoadCheckpoint(ctx, "other")
			requireOK(t, err)
			_, err = r.s.WorkspaceSurvivorRuns(ctx, t.TempDir())
			requireOK(t, err)
		})
	}
}

func TestTamperedLimitRecord(t *testing.T) {
	const record = ` WHERE run_id='run' AND step_id='fix-limit'`
	paused := []string{
		`UPDATE step_runs SET status='completed'` + record,
		`UPDATE step_runs SET status='completed'` + record + `; UPDATE workflow_runs SET next_step=5`,
		`UPDATE step_runs SET status='skipped'` + record + `; UPDATE workflow_runs SET next_step=5`,
		`UPDATE step_runs SET status='running'` + record,
		`UPDATE step_runs SET status='failed'` + record,
		`UPDATE step_runs SET status='cancelled'` + record,
		`UPDATE workflow_runs SET next_step=5`,
		`INSERT INTO step_attempts(run_id,step_id,attempt_id,status) VALUES('run','fix-limit','a','completed')`,
		`INSERT INTO run_events(run_id,sequence,step_id,status) VALUES('run',1000,'fix-limit','skipped')`,
	}
	continued := []string{
		`DELETE FROM condition_decisions` + record,
		`UPDATE condition_decisions SET outcome='own_false'` + record,
		`UPDATE condition_decisions SET digest=zeroblob(32)` + record,
		`UPDATE run_events SET status='skipped'` + record,
		`UPDATE step_runs SET status='skipped'` + record,
		`UPDATE step_runs SET status='pending'` + record,
		`UPDATE workflow_runs SET next_step=4`,
		`INSERT INTO run_events(run_id,sequence,step_id,status) VALUES('run',1000,'fix-limit','completed')`,
		`INSERT INTO step_attempts(run_id,step_id,attempt_id,status) VALUES('run','fix-limit','a','completed')`,
	}
	for _, group := range []struct {
		continued bool
		changes   []string
	}{{false, paused}, {true, continued}} {
		for _, change := range group.changes {
			t.Run(change, func(t *testing.T) {
				r := newLoopRun(t, loopSteps(false))
				c := r.atLimit("CHANGES", "CHANGES")
				if group.continued {
					requireOK(t, r.s.ContinuePastLimit(t.Context(), "run", limitStep, c.LastSequence))
				}
				_, err := r.s.db.Exec(change)
				requireOK(t, err)
				unloadable(t, r.s, "run", ErrStale)
			})
		}
	}
}

func TestExpansionBindsDecisions(t *testing.T) {
	ctx := t.Context()
	r := newLoopRun(t, loopSteps(false))
	version, err := r.s.LoadWorkflowVersion(ctx, "v")
	requireOK(t, err)
	var yaml []byte
	requireOK(t, r.s.db.QueryRow(`SELECT definition_yaml FROM workflow_versions WHERE id=?`, version.ID).Scan(&yaml))
	run, err := loadRunSteps(ctx, r.s.db, "run")
	requireOK(t, err)
	if run.digest == sha256.Sum256(yaml) {
		t.Fatal("expansion is not bound")
	}
}

// A round step is skipped like any other; its prompt is found by source ID.
func TestManualSkipOfAgentRound(t *testing.T) {
	d := loopSteps(false)
	d.Steps[0] = workflow.Step{ID: "work", Type: workflow.Agent, Agent: "claude", Prompt: "{{ previous.check.outputs.verdict.content }}", Timeout: time.Second}
	r := newLoopRun(t, d)
	r.run("")
	r.run("CHANGES")
	requireOK(t, r.s.RequestControl(t.Context(), "run", PauseRequested, true))
	c, step := r.cursor()
	if err := r.s.BeginConditionalAttempt(t.Context(), executor.AttemptKey{RunID: "run", StepID: step.ID, AttemptID: "a"}, c.LastSequence, decide(step, true)); !errors.Is(err, ErrPaused) {
		t.Fatal(err)
	}
	c, _ = r.reopen()
	requireOK(t, r.s.SkipStep(t.Context(), "run", "work-r2", c.LastSequence, allowSkip))
	r.reopen()
}

// A database of the previous version has the same tables. Its reviews and open
// approvals must survive, and the previous version must refuse it afterwards.
func TestUpgradeKeepsReviewsAndApprovals(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "upgrade.db")
	s := openTestStore(t, path)
	d := workflow.Definition{Version: 1, Name: "gate", Steps: []workflow.Step{
		{ID: "gate", Type: workflow.Approval, Action: "review", Target: "protected"},
		{ID: "protected", Type: workflow.Command, Executable: "true"},
	}}
	project, err := s.PutProject(ctx, Project{Name: "p", Root: t.TempDir()})
	requireOK(t, err)
	version, err := s.PutWorkflow(ctx, "", "", d)
	requireOK(t, err)
	generation, err := s.Generation(ctx)
	requireOK(t, err)
	review := ReviewKey{ProjectID: project.ID, WorkflowID: version.WorkflowID, VersionID: version.ID, Digest: "d", Generation: generation}
	requireOK(t, s.RecordReview(ctx, review))
	frozen, err := workflow.Freeze(version.Definition, project.Root, nil)
	requireOK(t, err)
	requireOK(t, s.SaveReviewedSnapshot(ctx, review, "run", frozen))
	_, err = s.StartRun(ctx, "run")
	requireOK(t, err)
	requireOK(t, s.FinishPending(ctx, "run", "gate", AwaitingApproval))
	c, err := s.LoadCheckpoint(ctx, "run")
	requireOK(t, err)
	gate, err := s.CreateGate(ctx, GateScope{RunID: "run", StepID: "gate", Action: "review", Target: "protected", VersionID: version.ID, Workspace: c.Workspace}, c.LastSequence, time.Now().Add(time.Hour))
	requireOK(t, err)
	requireOK(t, s.Close())

	db, err := sql.Open("sqlite", path)
	requireOK(t, err)
	_, err = db.Exec(dropLimitColumns + `PRAGMA user_version=9`)
	requireOK(t, err)
	requireOK(t, db.Close())
	s = openTestStore(t, path)
	trusted, err := s.Reviewed(ctx, review)
	requireOK(t, err)
	if !trusted {
		t.Fatal("review was revoked")
	}
	saved, err := s.LatestGate(ctx, "run", "gate")
	requireOK(t, err)
	if saved.ID != gate.ID || saved.Decision != "pending" {
		t.Fatalf("approval: %+v", saved)
	}
	requireOK(t, s.RecordGateDecision(ctx, saved, c.LastSequence, Approved, ""))
	requireOK(t, s.Close())

	db, err = sql.Open("sqlite", path)
	requireOK(t, err)
	defer db.Close()
	// v1.2.0 has 9 migrations, v1.3.0 has 10, v1.4 has 11 and v2.0 has 12. None may open the file.
	wantUnsupported := fmt.Sprintf("unsupported schema version %d", len(migrations))
	for _, older := range []int{9, 10, 11, 12, 13, 14, 15, 16} {
		if err := migrate(ctx, db, migrations[:older]); err == nil || err.Error() != wantUnsupported {
			t.Fatalf("previous version %d: %v", older, err)
		}
	}
}
