package engine

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/minhntothex/vela/internal/artifacts"
	"github.com/minhntothex/vela/internal/executor"
	"github.com/minhntothex/vela/internal/storage"
	"github.com/minhntothex/vela/internal/workflow"
	_ "modernc.org/sqlite"
)

type sessionCall struct {
	step string
	keep bool
	from string
}

func TestEngineSessionContinuityFlows(t *testing.T) {
	ctx := t.Context()
	ws, err := filepath.EvalSymlinks(t.TempDir())
	check(t, err)
	artDir := t.TempDir()
	artStore, err := artifacts.Open(artDir, 1<<20)
	check(t, err)

	// 1. implement -> review -> fix (continues implement), plus restart between steps and linked rerun from fix.
	t.Run("plain_linked_and_restart", func(t *testing.T) {
		dbPath := filepath.Join(t.TempDir(), "vela.db")
		store, err := storage.Open(ctx, dbPath)
		check(t, err)
		defer store.Close()

		def := workflow.Definition{
			Version: 1, Name: "Impl Review Fix",
			Steps: []workflow.Step{
				{ID: "implement", Type: workflow.Agent, Agent: "claude", Prompt: "implement"},
				{ID: "review", Type: workflow.Agent, Agent: "claude", Prompt: "review"},
				{ID: "fix", Type: workflow.Agent, Agent: "claude", Continue: "implement", Prompt: "fix"},
			},
		}
		ver := storage.WorkflowVersion{ID: "v1", WorkflowID: "wf-1", Definition: def}
		check(t, store.SaveWorkflowVersion(ctx, ver))
		_, err = store.CreateRunSnapshot(ctx, "r1", ver.ID, ws, nil)
		check(t, err)

		var calls []sessionCall
		var logs []string
		n := 0
		sched := &Scheduler{
			Snapshots:      store,
			Artifacts:      artStore,
			CheckSurvivors: noSurvivors,
			OnLog: func(_ executor.AttemptKey, entry artifacts.LogEntry) {
				logs = append(logs, entry.Text)
			},
			Adapter: func(string, string) executor.Adapter {
				return scriptedAgent{run: func(_ context.Context, a executor.Attempt, emit func(executor.Event)) error {
					n++
					calls = append(calls, sessionCall{step: a.Key.StepID, keep: a.Session.Keep, from: a.Session.From})
					res := executor.Result{Status: executor.Completed, FinalResponse: "ok"}
					if a.Session.Keep {
						res.Session = fmt.Sprintf("sess-%d", n)
					}
					emit(executor.Event{Key: a.Key, Kind: executor.Terminal, Result: res})
					return nil
				}}
			},
		}
		out, err := sched.Run(ctx, "r1")
		check(t, err)
		if out.Status != Completed || len(calls) != 3 {
			t.Fatalf("status=%s calls=%+v", out.Status, calls)
		}
		if !calls[0].keep || calls[0].from != "" || calls[1].keep || calls[1].from != "" || calls[2].keep || calls[2].from != "sess-1" {
			t.Fatalf("unexpected calls: %+v", calls)
		}
		// Log names the step and not the session ID.
		joinedLogs := strings.Join(logs, "\n")
		if !strings.Contains(joinedLogs, "Continuing the session of implement.") || strings.Contains(joinedLogs, "sess-1") {
			t.Fatalf("unexpected logs: %q", joinedLogs)
		}
		detail, err := store.LoadRunDetail(ctx, "r1")
		check(t, err)
		if detail.Steps[0].Attempts[0].SessionID != "sess-1" || detail.Steps[2].Attempts[0].ContinuedFrom == nil || detail.Steps[2].Attempts[0].ContinuedFrom.StepID != "implement" {
			t.Fatalf("detail = %+v", detail)
		}

		// Linked rerun from fix continues the parent's implement session.
		c, err := store.LoadCheckpoint(ctx, "r1")
		check(t, err)
		calls = nil
		out2, err := sched.Rerun(ctx, storage.RerunRequest{ParentID: "r1", RunID: "r2", StepID: "fix", Sequence: c.LastSequence})
		check(t, err)
		if out2.Status != Completed || len(calls) != 1 || calls[0].from != "sess-1" {
			t.Fatalf("linked rerun: status=%s calls=%+v", out2.Status, calls)
		}

		// Restart between implement and fix: pause after implement, reopen store, resume -> fix continues implement.
		_, err = store.CreateRunSnapshot(ctx, "r3", ver.ID, ws, nil)
		check(t, err)
		calls = nil
		sched.Adapter = func(string, string) executor.Adapter {
			return scriptedAgent{run: func(_ context.Context, a executor.Attempt, emit func(executor.Event)) error {
				n++
				calls = append(calls, sessionCall{step: a.Key.StepID, keep: a.Session.Keep, from: a.Session.From})
				if a.Key.StepID == "implement" {
					_ = sched.Pause(ctx, "r3")
				}
				res := executor.Result{Status: executor.Completed, FinalResponse: "ok"}
				if a.Session.Keep {
					res.Session = fmt.Sprintf("sess-%d", n)
				}
				emit(executor.Event{Key: a.Key, Kind: executor.Terminal, Result: res})
				return nil
			}}
		}
		out3, err := sched.Run(ctx, "r3")
		check(t, err)
		if out3.Status != Paused {
			t.Fatalf("expected paused, got %s", out3.Status)
		}
		implSess := fmt.Sprintf("sess-%d", n)
		check(t, store.Close())

		reopened, err := storage.Open(ctx, dbPath)
		check(t, err)
		defer reopened.Close()
		sched2 := &Scheduler{
			Snapshots:      reopened,
			Artifacts:      artStore,
			CheckSurvivors: noSurvivors,
			Adapter: func(string, string) executor.Adapter {
				return scriptedAgent{run: func(_ context.Context, a executor.Attempt, emit func(executor.Event)) error {
					calls = append(calls, sessionCall{step: a.Key.StepID, keep: a.Session.Keep, from: a.Session.From})
					emit(executor.Event{Key: a.Key, Kind: executor.Terminal, Result: executor.Result{Status: executor.Completed, FinalResponse: "ok"}})
					return nil
				}}
			},
		}
		out3, err = sched2.Resume(ctx, "r3")
		check(t, err)
		if out3.Status != Completed || len(calls) != 3 || calls[2].from != implSess {
			t.Fatalf("after restart: status=%s calls=%+v want %s", out3.Status, calls, implSess)
		}
	})

	// 2. Self-continuing loop for 3 rounds: r1 cold (keep=true), r2 forks r1 (keep=true), r3 forks r2 (keep=false).
	t.Run("loop_three_rounds", func(t *testing.T) {
		store, err := storage.Open(ctx, filepath.Join(t.TempDir(), "vela.db"))
		check(t, err)
		defer store.Close()

		pass := "PASS"
		def := workflow.Definition{
			Version: 1, Name: "Loop 3",
			Steps: []workflow.Step{
				{
					ID: "work", Type: workflow.Agent, Agent: "claude", Continue: "work", Timeout: time.Minute, Prompt: "work",
					Outputs: map[string]workflow.Output{
						"verdict": {Source: workflow.FinalLine, Filename: "v.txt", Required: true, Values: []string{"CHANGES", "PASS"}},
					},
				},
			},
			Loops: []workflow.Loop{{ID: "lp", First: "work", Last: "work", Until: workflow.Until{Output: "verdict", Equals: &pass}, MaxRounds: 3}},
		}
		ver := storage.WorkflowVersion{ID: "v1", WorkflowID: "wf-loop", Definition: def}
		check(t, store.SaveWorkflowVersion(ctx, ver))
		exp, err := workflow.Expand(def)
		check(t, err)
		frozen, err := workflow.Freeze(exp, ws, nil)
		check(t, err)
		dbPath := filepath.Join(t.TempDir(), "loop.db")
		store2, err := storage.Open(ctx, dbPath)
		check(t, err)
		defer store2.Close()
		check(t, store2.SaveWorkflowVersion(ctx, ver))
		saveTestSnapshot(t, dbPath, "loop-1", ver.ID, frozen)

		var calls []sessionCall
		round := 0
		sched := &Scheduler{
			Snapshots:      store2,
			Artifacts:      artStore,
			CheckSurvivors: noSurvivors,
			Adapter: func(string, string) executor.Adapter {
				return scriptedAgent{run: func(_ context.Context, a executor.Attempt, emit func(executor.Event)) error {
					round++
					calls = append(calls, sessionCall{step: a.Key.StepID, keep: a.Session.Keep, from: a.Session.From})
					verdict := "CHANGES"
					if round == 3 {
						verdict = "PASS"
					}
					res := executor.Result{Status: executor.Completed, FinalResponse: verdict}
					if a.Session.Keep {
						res.Session = fmt.Sprintf("loop-sess-%d", round)
					}
					emit(executor.Event{Key: a.Key, Kind: executor.Terminal, Result: res})
					return nil
				}}
			},
		}
		out, err := sched.Run(ctx, "loop-1")
		check(t, err)
		if out.Status != Completed || len(calls) != 3 {
			t.Fatalf("loop: status=%s calls=%+v", out.Status, calls)
		}
		if calls[0] != (sessionCall{"work", true, ""}) ||
			calls[1] != (sessionCall{"work-r2", true, "loop-sess-1"}) ||
			calls[2] != (sessionCall{"work-r3", false, "loop-sess-2"}) {
			t.Fatalf("loop calls = %+v", calls)
		}
	})

	// 3. Skipped source starts cold and logs why.
	t.Run("skipped_source_starts_cold", func(t *testing.T) {
		store, err := storage.Open(ctx, filepath.Join(t.TempDir(), "vela.db"))
		check(t, err)
		defer store.Close()

		def := workflow.Definition{
			Version: 1, Name: "Skipped Source",
			Inputs: map[string]workflow.Input{"run_first": {Type: "string"}},
			Steps: []workflow.Step{
				{ID: "first", Type: workflow.Agent, Agent: "claude", Prompt: "first", When: []workflow.Condition{{Ref: "inputs.run_first", Test: "present"}}},
				{ID: "second", Type: workflow.Agent, Agent: "claude", Continue: "first", Prompt: "second"},
			},
		}
		ver := storage.WorkflowVersion{ID: "v1", WorkflowID: "wf-skip", Definition: def}
		check(t, store.SaveWorkflowVersion(ctx, ver))
		_, err = store.CreateRunSnapshot(ctx, "skip-1", ver.ID, ws, nil)
		check(t, err)

		var calls []sessionCall
		var logs []string
		sched := &Scheduler{
			Snapshots: store, Artifacts: artStore, CheckSurvivors: noSurvivors,
			OnLog: func(_ executor.AttemptKey, entry artifacts.LogEntry) { logs = append(logs, entry.Text) },
			Adapter: func(string, string) executor.Adapter {
				return scriptedAgent{run: func(_ context.Context, a executor.Attempt, emit func(executor.Event)) error {
					calls = append(calls, sessionCall{step: a.Key.StepID, keep: a.Session.Keep, from: a.Session.From})
					emit(executor.Event{Key: a.Key, Kind: executor.Terminal, Result: executor.Result{Status: executor.Completed, FinalResponse: "ok"}})
					return nil
				}}
			},
		}
		out, err := sched.Run(ctx, "skip-1")
		check(t, err)
		if out.Status != Completed || len(calls) != 1 || calls[0].from != "" {
			t.Fatalf("skipped source: status=%s calls=%+v", out.Status, calls)
		}
		if !strings.Contains(strings.Join(logs, "\n"), "step first was skipped") {
			t.Fatalf("missing skip log: %v", logs)
		}
	})

	// 4. Missing session fails before CLI; rerun from source step makes a new session and succeeds.
	// Also tests Retry and Resume after usage limit fork from the same source again.
	t.Run("missing_session_retry_and_limit_resume", func(t *testing.T) {
		dbPath := filepath.Join(t.TempDir(), "vela.db")
		store, err := storage.Open(ctx, dbPath)
		check(t, err)
		defer store.Close()

		def := workflow.Definition{
			Version: 1, Name: "Retry And Limit",
			Steps: []workflow.Step{
				{ID: "implement", Type: workflow.Agent, Agent: "claude", Prompt: "implement"},
				{ID: "fix", Type: workflow.Agent, Agent: "claude", Continue: "implement", Prompt: "fix"},
			},
		}
		ver := storage.WorkflowVersion{ID: "v1", WorkflowID: "wf-rl", Definition: def}
		check(t, store.SaveWorkflowVersion(ctx, ver))
		_, err = store.CreateRunSnapshot(ctx, "r-miss", ver.ID, ws, nil)
		check(t, err)

		// implement completes WITHOUT returning a session (simulating older run / gone session).
		var fixCalls int
		sched := &Scheduler{
			Snapshots: store, Artifacts: artStore, CheckSurvivors: noSurvivors,
			Adapter: func(string, string) executor.Adapter {
				return scriptedAgent{run: func(_ context.Context, a executor.Attempt, emit func(executor.Event)) error {
					if a.Key.StepID == "fix" {
						fixCalls++
					}
					emit(executor.Event{Key: a.Key, Kind: executor.Terminal, Result: executor.Result{Status: executor.Completed, FinalResponse: "ok"}})
					return nil
				}}
			},
		}
		out, err := sched.Run(ctx, "r-miss")
		if err == nil || out.Status != Failed || fixCalls != 0 {
			t.Fatalf("missing session: status=%s fixCalls=%d err=%v", out.Status, fixCalls, err)
		}
		if out.Steps[1].Attempts[0].Reason != executor.SessionUnavailable {
			t.Fatalf("reason = %q, want %q", out.Steps[1].Attempts[0].Reason, executor.SessionUnavailable)
		}

		// Rerun from implement produces a session, then fix fails once (retry), hits usage limit (resume), then succeeds — all forking from the same source!
		var calls []sessionCall
		fixAttempt := 0
		sched.Adapter = func(string, string) executor.Adapter {
			return scriptedAgent{run: func(_ context.Context, a executor.Attempt, emit func(executor.Event)) error {
				calls = append(calls, sessionCall{step: a.Key.StepID, keep: a.Session.Keep, from: a.Session.From})
				if a.Key.StepID == "implement" {
					emit(executor.Event{Key: a.Key, Kind: executor.Terminal, Result: executor.Result{Status: executor.Completed, FinalResponse: "ok", Session: "sess-fresh"}})
					return nil
				}
				fixAttempt++
				switch fixAttempt {
				case 1:
					emit(executor.Event{Key: a.Key, Kind: executor.Terminal, Result: executor.Result{Status: executor.Failed, Reason: "first fail"}})
				case 2:
					emit(executor.Event{Key: a.Key, Kind: executor.Terminal, Result: executor.Result{Status: executor.Failed, Reason: "limit", UsageLimit: executor.UsageLimit{Kind: executor.LimitUsage}}})
				default:
					emit(executor.Event{Key: a.Key, Kind: executor.Terminal, Result: executor.Result{Status: executor.Completed, FinalResponse: "fixed"}})
				}
				return nil
			}}
		}
		cp, err := store.LoadCheckpoint(ctx, "r-miss")
		check(t, err)
		out, err = sched.Rerun(ctx, storage.RerunRequest{ParentID: "r-miss", RunID: "r-fresh", StepID: "implement", Sequence: cp.LastSequence})
		if err == nil || out.Status != Failed {
			t.Fatalf("expected fix attempt 1 to fail: status=%s err=%v", out.Status, err)
		}
		// Manual Retry -> hits usage limit -> pauses.
		cp2, err := store.LoadCheckpoint(ctx, "r-fresh")
		check(t, err)
		out, err = sched.Retry(ctx, "r-fresh", "fix", cp2.LastSequence)
		check(t, err)
		if out.Status != Paused {
			t.Fatalf("expected paused on usage limit, got %s", out.Status)
		}
		// Resume -> succeeds.
		out, err = sched.Resume(ctx, "r-fresh")
		check(t, err)
		if out.Status != Completed {
			t.Fatalf("expected completed on resume, got %s", out.Status)
		}
		// All 3 fix attempts forked from the same sess-fresh.
		if len(calls) != 4 || calls[1].from != "sess-fresh" || calls[2].from != "sess-fresh" || calls[3].from != "sess-fresh" {
			t.Fatalf("retry/resume calls = %+v", calls)
		}
	})

	// 5. Single step test of a step with continue starts cold.
	t.Run("single_step_test_starts_cold", func(t *testing.T) {
		dbPath := filepath.Join(t.TempDir(), "vela.db")
		store, err := storage.Open(ctx, dbPath)
		check(t, err)
		defer store.Close()

		def := workflow.Definition{
			Version: 1, Name: "Test Cold",
			Steps: []workflow.Step{
				{ID: "implement", Type: workflow.Agent, Agent: "claude", Prompt: "implement"},
				{ID: "fix", Type: workflow.Agent, Agent: "claude", Continue: "implement", Prompt: "fix"},
			},
		}
		ver := storage.WorkflowVersion{ID: "v1", WorkflowID: "wf-cold", Definition: def}
		check(t, store.SaveWorkflowVersion(ctx, ver))
		baseFrozen, err := workflow.Freeze(def, ws, nil)
		check(t, err)
		_, testFrozen, err := workflow.FreezeTest(def, baseFrozen, "fix", nil, nil)
		check(t, err)
		saveTestSnapshot(t, dbPath, "t-cold", ver.ID, testFrozen)

		var gotCall sessionCall
		sched := &Scheduler{
			Snapshots: store, Artifacts: artStore, CheckSurvivors: noSurvivors,
			Adapter: func(string, string) executor.Adapter {
				return scriptedAgent{run: func(_ context.Context, a executor.Attempt, emit func(executor.Event)) error {
					gotCall = sessionCall{step: a.Key.StepID, keep: a.Session.Keep, from: a.Session.From}
					emit(executor.Event{Key: a.Key, Kind: executor.Terminal, Result: executor.Result{Status: executor.Completed, FinalResponse: "ok"}})
					return nil
				}}
			},
		}
		out, err := sched.Run(ctx, "t-cold")
		check(t, err)
		if out.Status != Completed || gotCall != (sessionCall{step: "fix", keep: false, from: ""}) {
			t.Fatalf("single step test: status=%s call=%+v", out.Status, gotCall)
		}
		// Ensure sqlite driver import is used if needed.
		_ = sql.ErrNoRows
	})
}
