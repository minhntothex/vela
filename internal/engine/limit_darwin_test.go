package engine

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/minhntothex/vela/internal/artifacts"
	"github.com/minhntothex/vela/internal/executor"
	"github.com/minhntothex/vela/internal/storage"
	"github.com/minhntothex/vela/internal/workflow"
)

var limitResets = time.Unix(1798207200, 0)

const limitMessage = "You've hit your weekly limit"

// The outcomes an agent of these tests can end an attempt with.
const (
	ok      = "ok"
	limited = "limit"
	broke   = "failure"
)

// limitedAgent ends each attempt with the next of outcomes, then with success.
// before runs ahead of the outcome.
func limitedAgent(before func(context.Context, executor.Attempt), outcomes ...string) (func(string, string) executor.Adapter, *[]string) {
	calls := &[]string{}
	return func(string, string) executor.Adapter {
		return scriptedAgent{run: func(ctx context.Context, a executor.Attempt, emit func(executor.Event)) error {
			outcome := ok
			if len(*calls) < len(outcomes) {
				outcome = outcomes[len(*calls)]
			}
			*calls = append(*calls, a.Key.StepID)
			emit(executor.Event{Key: a.Key, Kind: executor.Activity, Text: "working"})
			if before != nil {
				before(ctx, a)
			}
			result := executor.Result{Status: executor.Completed, FinalResponse: "done"}
			switch outcome {
			case limited:
				a.ProviderError(limitMessage)
				result = executor.Result{Status: executor.Failed, Reason: "synthetic failure",
					UsageLimit: executor.UsageLimit{Kind: executor.LimitUsage, ResetsAt: limitResets}}
			case broke:
				result = executor.Result{Status: executor.Failed, Reason: "synthetic failure"}
			}
			emit(executor.Event{Key: a.Key, Kind: executor.Terminal, Result: result})
			return nil
		}}
	}, calls
}

func agentSteps(ids ...string) workflow.Definition {
	// The shared fixture supplies the input "task".
	d := workflow.Definition{Version: 1, Name: "limit", Inputs: map[string]workflow.Input{"task": {Type: "string"}}}
	for _, id := range ids {
		d.Steps = append(d.Steps, workflow.Step{ID: id, Type: workflow.Agent, Agent: "claude", Prompt: "Work on " + id + "."})
	}
	return d
}

type limitRun struct {
	s    *Scheduler
	root string
	path string
}

func setupLimit(t *testing.T, d workflow.Definition) limitRun {
	t.Helper()
	path := filepath.Join(t.TempDir(), "vela.db")
	s, root, _ := setupRunAt(t, d, path)
	s.CheckSurvivors = noSurvivors
	return limitRun{&s, root, path}
}

func (r limitRun) load(t *testing.T) (storage.Checkpoint, storage.RunDetail, storage.RunSummary) {
	t.Helper()
	c, err := r.s.Snapshots.LoadCheckpoint(t.Context(), "run")
	check(t, err)
	detail, err := r.s.Snapshots.LoadRunDetail(t.Context(), "run")
	check(t, err)
	page, err := r.s.Snapshots.ListRuns(t.Context(), storage.HistoryFilter{})
	check(t, err)
	// A text filter reads the summary another way.
	filtered, err := r.s.Snapshots.ListRuns(t.Context(), storage.HistoryFilter{Query: "run"})
	check(t, err)
	if len(page.Items) != 1 || len(filtered.Items) != 1 || page.Items[0].UsageLimit != filtered.Items[0].UsageLimit {
		t.Fatalf("list: %+v, filtered: %+v", page.Items, filtered.Items)
	}
	return c, detail, page.Items[0]
}

// wantPaused checks the state a usage limit leaves at the given step.
func (r limitRun) wantPaused(t *testing.T, position int, changed bool) storage.Checkpoint {
	t.Helper()
	c, detail, summary := r.load(t)
	step := c.Steps[position]
	latest := step.Attempts[len(step.Attempts)-1]
	want := storage.Attempt{ID: latest.ID, Status: Failed, Reason: "Agent: " + limitMessage, UsageLimit: executor.LimitUsage}
	if c.Status != Paused || c.Uncertain || c.NextStep != position || step.Status != Pending || latest != want {
		t.Fatalf("checkpoint: %+v", c)
	}
	limit := storage.UsageLimit{StepID: step.StepID, Agent: "claude", Kind: executor.LimitUsage,
		ResetsMS: limitResets.UnixMilli(), ChangedWorkspace: changed}
	if detail.UsageLimit == nil || *detail.UsageLimit != limit || detail.LimitReached || !summary.UsageLimit {
		t.Fatalf("limit = %+v, summary = %+v", detail.UsageLimit, summary)
	}
	// The notification tells a limit pause by the step going back to pending
	// right before the run pauses.
	events, err := r.s.Snapshots.EventsAfter(t.Context(), "run", c.LastSequence-2)
	check(t, err)
	if len(events) != 2 || events[0].Key.StepID != step.StepID || events[0].Status != Pending || events[1].Status != Paused {
		t.Fatalf("events: %+v", events)
	}
	return c
}

func (r limitRun) wantNoLimit(t *testing.T, status Status) storage.Checkpoint {
	t.Helper()
	c, detail, summary := r.load(t)
	if c.Status != status || detail.UsageLimit != nil || summary.UsageLimit {
		t.Fatalf("status = %s, limit = %+v, summary = %t", c.Status, detail.UsageLimit, summary.UsageLimit)
	}
	return c
}

// run expects the run to stop at a limit, which is not an error.
func (r limitRun) run(t *testing.T) Execution {
	t.Helper()
	out, err := r.s.Run(t.Context(), "run")
	check(t, err)
	if out.Status != Paused {
		t.Fatalf("out = %+v", out)
	}
	return out
}

func TestUsageLimitPausesAndResumes(t *testing.T) {
	for _, tc := range []struct {
		name           string
		position       int
		reopen, writes bool
	}{
		{name: "first step"},
		{name: "middle step after a reopen", position: 1, reopen: true},
		{name: "last step", position: 2},
		{name: "changed files", position: 1, writes: true},
		{name: "changed files after a reopen", writes: true, reopen: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := setupLimit(t, agentSteps("one", "two", "three"))
			outcomes := []string{ok, ok, ok}
			outcomes[tc.position] = limited
			wrote := 0
			var calls *[]string
			r.s.Adapter, calls = limitedAgent(func(_ context.Context, a executor.Attempt) {
				if tc.writes {
					wrote++
					check(t, os.WriteFile(filepath.Join(r.root, "change"), []byte(strconv.Itoa(wrote)), 0600))
				}
			}, outcomes[:tc.position+1]...)
			out := r.run(t)
			c := r.wantPaused(t, tc.position, tc.writes)
			if !reflect.DeepEqual(out.Run, c.Run) || len(*calls) != tc.position+1 {
				t.Fatalf("returned %+v, stored %+v", out.Run, c.Run)
			}
			key := executor.AttemptKey{RunID: "run", StepID: c.Steps[tc.position].StepID, AttemptID: c.Steps[tc.position].Attempts[0].ID}
			if tc.reopen {
				reopenRun(t, r.s, r.path)
			}
			done, err := r.s.Resume(t.Context(), "run")
			check(t, err)
			if done.Status != Completed || len(*calls) != 4 {
				t.Fatalf("resumed: %+v, calls %v", done, *calls)
			}
			c = r.wantNoLimit(t, Completed)
			if len(c.Steps[tc.position].Attempts) != 2 {
				t.Fatalf("attempts: %+v", c.Steps[tc.position])
			}
			logs, err := r.s.Artifacts.ReadLogs(key, artifacts.LogReadOptions{})
			check(t, err)
			if len(logs.Entries) == 0 || !strings.Contains(logs.Entries[0].Text, "working") {
				t.Fatalf("log of the limited attempt: %+v", logs)
			}
		})
	}
}

func TestUsageLimitTwiceOnOneStep(t *testing.T) {
	r := setupLimit(t, agentSteps("one", "two"))
	r.s.Adapter, _ = limitedAgent(nil, limited, limited)
	r.run(t)
	first := r.wantPaused(t, 0, false)
	out, err := r.s.Resume(t.Context(), "run")
	check(t, err)
	second := r.wantPaused(t, 0, false)
	if out.Status != Paused || second.LastSequence <= first.LastSequence || len(second.Steps[0].Attempts) != 2 {
		t.Fatalf("second limit: %+v", second)
	}
	if out, err = r.s.Resume(t.Context(), "run"); err != nil || out.Status != Completed {
		t.Fatal(out, err)
	}
}

func TestUsageLimitUsesNoConfiguredAttempt(t *testing.T) {
	for _, tc := range []struct {
		name   string
		reopen bool
		after  []string
		status Status
		calls  int
	}{
		{"a failure is retried", false, []string{broke, ok}, Completed, 3},
		{"a failure is retried after a reopen", true, []string{broke, ok}, Completed, 3},
		{"the configured attempts still end", false, []string{broke, broke, ok}, Failed, 3},
		{"a limit is not retried", false, []string{limited}, Paused, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := agentSteps("one")
			d.Steps[0].Retry = &workflow.Retry{MaxAttempts: 2}
			r := setupLimit(t, d)
			r.s.Repeatable = func(string, string) bool { return true }
			var calls *[]string
			r.s.Adapter, calls = limitedAgent(nil, append([]string{limited}, tc.after...)...)
			r.run(t)
			if len(*calls) != 1 {
				t.Fatal("a limit started an automatic retry", *calls)
			}
			if tc.reopen {
				reopenRun(t, r.s, r.path)
			}
			out, _ := r.s.Resume(t.Context(), "run")
			if out.Status != tc.status || len(*calls) != tc.calls {
				t.Fatalf("status %s after %d calls", out.Status, len(*calls))
			}
		})
	}
}

func TestUsageLimitInLoopRound(t *testing.T) {
	d := workflow.Definition{Version: 1, Name: "loop",
		Steps: []workflow.Step{
			{ID: "work", Type: workflow.Agent, Agent: "claude", Prompt: "Work.", Timeout: time.Minute},
			{ID: "check", Type: workflow.Agent, Agent: "claude", Prompt: "Check.", Timeout: time.Minute, Outputs: map[string]workflow.Output{
				"verdict": {Source: workflow.FinalLine, Filename: "verdict.txt", Required: true, Values: []string{"PASS", "AGAIN"}}}},
		},
		Loops: []workflow.Loop{{ID: "l", First: "work", Last: "check", MaxRounds: 2,
			Until: workflow.Until{Output: "verdict", Equals: new("PASS")}}},
	}
	s, _, path := startLoop(t, d)
	r := limitRun{s: &s, path: path}
	calls := 0
	s.Adapter = func(string, string) executor.Adapter {
		return scriptedAgent{run: func(_ context.Context, a executor.Attempt, emit func(executor.Event)) error {
			calls++
			// work, check says AGAIN, work of round 2 meets the limit.
			result := executor.Result{Status: executor.Completed, FinalResponse: "AGAIN"}
			if calls >= 4 {
				result.FinalResponse = "PASS"
			}
			if calls == 3 {
				a.ProviderError(limitMessage)
				result = executor.Result{Status: executor.Failed,
					UsageLimit: executor.UsageLimit{Kind: executor.LimitUsage, ResetsAt: limitResets}}
			}
			emit(executor.Event{Key: a.Key, Kind: executor.Terminal, Result: result})
			return nil
		}}
	}
	r.run(t)
	c := r.wantPaused(t, 2, false)
	if c.Steps[2].StepID != "work-r2" {
		t.Fatalf("paused at %s", c.Steps[2].StepID)
	}
	out, err := s.Resume(t.Context(), "run")
	check(t, err)
	if out.Status != Completed || calls != 5 {
		t.Fatal(out.Status, calls)
	}
	r.wantNoLimit(t, Completed)
}

func TestUsageLimitOnProtectedStep(t *testing.T) {
	d := agentSteps("work")
	d.Steps = append([]workflow.Step{{ID: "gate", Type: workflow.Approval, Action: "review", Target: "work"}}, d.Steps...)
	r := setupLimit(t, d)
	r.s.Revalidate = func(context.Context, string, string) error { return nil }
	r.s.Repeatable = func(string, string) bool { return true }
	var calls *[]string
	r.s.Adapter, calls = limitedAgent(nil, limited)
	if out, err := r.s.Run(t.Context(), "run"); err != nil || out.Status != AwaitingApproval {
		t.Fatal(out, err)
	}
	decisions := Decisions{r.s.Snapshots, r.s.Artifacts}
	gate, err := decisions.OpenGate(t.Context(), "run", "gate", time.Now().Add(time.Hour))
	check(t, err)
	check(t, decisions.DecideGate(t.Context(), gate, storage.Approved, ""))
	out, err := r.s.ContinueAfterGate(t.Context(), "run")
	var limit storage.UsageLimitError
	if !errors.As(err, &limit) || out.Status != Failed {
		t.Fatal(out.Status, err)
	}
	c, detail, summary := r.load(t)
	latest := c.Steps[1].Attempts[0]
	if c.Status != Failed || c.Uncertain || c.Steps[1].Status != Failed || latest.UsageLimit != executor.LimitUsage ||
		latest.Reason != "Agent: "+limitMessage || detail.UsageLimit == nil || detail.UsageLimit.StepID != "work" || !summary.UsageLimit {
		t.Fatalf("checkpoint: %+v, limit: %+v", c, detail.UsageLimit)
	}
	if _, err := r.s.Retry(t.Context(), "run", "work", c.LastSequence); !errors.Is(err, ErrReviewRequired) {
		t.Fatal("retried a protected step", err)
	}
	if _, err := r.s.Resume(t.Context(), "run"); !errors.Is(err, storage.ErrStale) {
		t.Fatal("resumed a protected step", err)
	}
	if len(*calls) != 1 {
		t.Fatal(*calls)
	}
}

func TestUsageLimitAfterControlRequest(t *testing.T) {
	for _, tc := range []struct {
		name    string
		control func(*Scheduler, context.Context, string) error
		status  Status
	}{
		{"cancel", (*Scheduler).Cancel, Cancelled},
		{"pause", (*Scheduler).Pause, Paused},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := setupLimit(t, agentSteps("one", "two"))
			r.s.Adapter, _ = limitedAgent(func(context.Context, executor.Attempt) {
				check(t, tc.control(r.s, t.Context(), "run"))
			}, limited)
			out, _ := r.s.Run(t.Context(), "run")
			if out.Status != tc.status {
				t.Fatal(out.Status)
			}
			if tc.status == Paused {
				r.wantPaused(t, 0, false)
				return
			}
			if c := r.wantNoLimit(t, Cancelled); c.Steps[0].Attempts[0].UsageLimit != "" {
				t.Fatalf("cancelled attempt kept the limit: %+v", c.Steps[0])
			}
		})
	}
}

// A deadline that passes after the provider reported the limit changes nothing.
// A cancel does.
func TestUsageLimitBeforeDeadline(t *testing.T) {
	for _, cancel := range []bool{false, true} {
		t.Run(strconv.FormatBool(cancel), func(t *testing.T) {
			d := agentSteps("one")
			d.Steps[0].Timeout = 500 * time.Millisecond
			r := setupLimit(t, d)
			r.s.Adapter, _ = limitedAgent(func(ctx context.Context, _ executor.Attempt) {
				<-ctx.Done()
				if cancel {
					check(t, r.s.Cancel(t.Context(), "run"))
				}
			}, limited)
			out, _ := r.s.Run(t.Context(), "run")
			if cancel {
				if out.Status != Cancelled {
					t.Fatal(out.Status)
				}
				r.wantNoLimit(t, Cancelled)
				return
			}
			r.wantPaused(t, 0, false)
		})
	}
}

// Doubt about the outcome leaves the attempt failed and uncertain.
func TestUsageLimitWithUncertainCleanup(t *testing.T) {
	r := setupLimit(t, agentSteps("one"))
	r.s.Adapter = func(string, string) executor.Adapter {
		return scriptedAgent{run: func(_ context.Context, a executor.Attempt, emit func(executor.Event)) error {
			emit(executor.Event{Key: a.Key, Kind: executor.Terminal, Result: executor.Result{Status: executor.Failed,
				UsageLimit: executor.UsageLimit{Kind: executor.LimitUsage, ResetsAt: limitResets}}})
			return executor.ErrCleanup
		}}
	}
	if _, err := r.s.Run(t.Context(), "run"); !errors.Is(err, executor.ErrCleanup) {
		t.Fatal(err)
	}
	c := r.wantNoLimit(t, Failed)
	if !c.Uncertain || c.Steps[0].Attempts[0].UsageLimit != "" {
		t.Fatalf("checkpoint: %+v", c)
	}
}

func TestUsageLimitWithoutMessage(t *testing.T) {
	r := setupLimit(t, agentSteps("one"))
	r.s.Adapter = func(string, string) executor.Adapter {
		return scriptedAgent{run: func(_ context.Context, a executor.Attempt, emit func(executor.Event)) error {
			emit(executor.Event{Key: a.Key, Kind: executor.Terminal, Result: executor.Result{Status: executor.Failed,
				Reason: "Codex turn failed", UsageLimit: executor.UsageLimit{Kind: executor.LimitCredits}}})
			return nil
		}}
	}
	r.run(t)
	c, detail, _ := r.load(t)
	if c.Steps[0].Attempts[0].Reason != "Usage limit reached" || detail.UsageLimit == nil ||
		detail.UsageLimit.Kind != executor.LimitCredits || detail.UsageLimit.ResetsMS != 0 {
		t.Fatalf("attempt: %+v, limit: %+v", c.Steps[0].Attempts, detail.UsageLimit)
	}
}

func TestCancelAndSkipAtUsageLimit(t *testing.T) {
	for _, reopen := range []bool{false, true} {
		for _, action := range []string{"cancel", "skip"} {
			t.Run(action+" "+strconv.FormatBool(reopen), func(t *testing.T) {
				r := setupLimit(t, agentSteps("one", "two"))
				r.s.AllowSkip = func(string, string) bool { return true }
				r.s.Adapter, _ = limitedAgent(nil, limited)
				r.run(t)
				if reopen {
					reopenRun(t, r.s, r.path)
				}
				c := r.wantPaused(t, 0, false)
				if action == "cancel" {
					check(t, r.s.Cancel(t.Context(), "run"))
					r.wantNoLimit(t, Cancelled)
					return
				}
				check(t, r.s.Skip(t.Context(), "run", "one", c.LastSequence))
				r.wantNoLimit(t, Paused)
				out, err := r.s.Resume(t.Context(), "run")
				check(t, err)
				if out.Status != Completed {
					t.Fatal(out.Status)
				}
			})
		}
	}
}
