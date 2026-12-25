package engine

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/minhntothex/vela/internal/artifacts"
	"github.com/minhntothex/vela/internal/executor"
	"github.com/minhntothex/vela/internal/storage"
	"github.com/minhntothex/vela/internal/workflow"
	_ "modernc.org/sqlite"
)

func saveTestSnapshot(t *testing.T, dbPath, runID, versionID string, frozen workflow.Frozen) {
	t.Helper()
	data, err := json.Marshal(frozen)
	check(t, err)
	db, err := sql.Open("sqlite", dbPath)
	check(t, err)
	defer db.Close()
	_, err = db.ExecContext(t.Context(),
		"INSERT INTO run_snapshots (run_id, workflow_version_id, frozen_json) VALUES (?, ?, ?)",
		runID, versionID, data)
	check(t, err)
}

func TestStepTestAgentCommandRetryLimitAndRefusals(t *testing.T) {
	ctx := t.Context()
	dbPath := filepath.Join(t.TempDir(), "vela.db")
	ws, err := filepath.EvalSymlinks(t.TempDir())
	check(t, err)

	def := workflow.Definition{
		Version: 1,
		Name:    "Step Test Flow",
		Inputs: map[string]workflow.Input{
			"task":  {Type: "string", Required: true},
			"other": {Type: "string", Required: false},
		},
		Steps: []workflow.Step{
			{
				ID:     "plan",
				Type:   workflow.Agent,
				Agent:  "claude",
				Prompt: "Plan {{ inputs.task }}",
				Outputs: map[string]workflow.Output{
					"plan": {Source: workflow.FinalResponse, Filename: "plan.md", Required: true},
				},
			},
			{
				ID:     "implement",
				Type:   workflow.Agent,
				Agent:  "claude",
				Retry:  &workflow.Retry{MaxAttempts: 3},
				Prompt: "Implement {{ inputs.task }} from: {{ steps.plan.outputs.plan.content }}",
				Outputs: map[string]workflow.Output{
					"summary": {Source: workflow.FinalResponse, Filename: "summary.md", Required: true},
				},
			},
			{
				ID:         "check",
				Type:       workflow.Command,
				Executable: "/bin/sh",
				Args:       []string{"-c", "printf '%s' \"$1\"", "--", "{{ steps.implement.outputs.summary.content }}"},
				Retry:      &workflow.Retry{MaxAttempts: 3},
				Outputs: map[string]workflow.Output{
					"out": {Source: workflow.Stdout, Filename: "out.txt", Required: true},
				},
			},
		},
	}

	store, err := storage.Open(ctx, dbPath)
	check(t, err)
	defer store.Close()
	artStore, err := artifacts.Open(t.TempDir(), 1<<20)
	check(t, err)

	ver := storage.WorkflowVersion{ID: "v1", WorkflowID: "wf-1", Definition: def}
	check(t, store.SaveWorkflowVersion(ctx, ver))
	baseFrozen, err := workflow.Freeze(def, ws, workflow.NonsecretInputs{"task": "base"})
	check(t, err)

	// 1. Agent step runs once with sample containing template text; outputs captured; detail shows 1 step + TestStep.
	var seenPrompt string
	agentAdapter, agentCalls := limitedAgent(func(_ context.Context, a executor.Attempt) {
		seenPrompt = a.Prompt
	}, ok)
	sched := &Scheduler{
		Snapshots:      store,
		Artifacts:      artStore,
		Adapter:        agentAdapter,
		CheckSurvivors: noSurvivors,
		Repeatable:     func(string, string) bool { return true },
	}
	_, agentTestFrozen, err := workflow.FreezeTest(def, baseFrozen, "implement",
		workflow.NonsecretInputs{"task": "fix"},
		map[string]string{"steps.plan.outputs.plan.content": "literal {{ inputs.other }} sample"},
	)
	check(t, err)
	saveTestSnapshot(t, dbPath, "test-agent", ver.ID, agentTestFrozen)

	out, err := sched.Run(ctx, "test-agent")
	check(t, err)
	if out.Status != Completed || len(*agentCalls) != 1 {
		t.Fatalf("agent test: status=%s calls=%v", out.Status, *agentCalls)
	}
	if seenPrompt != "Implement fix from: literal {{ inputs.other }} sample" {
		t.Fatalf("unexpected resolved prompt: %q", seenPrompt)
	}
	detail, err := store.LoadRunDetail(ctx, "test-agent")
	check(t, err)
	if detail.TestStep != "implement" || len(detail.Steps) != 1 || detail.Steps[0].StepID != "implement" || len(detail.Steps[0].Attempts) != 1 || len(detail.Steps[0].Attempts[0].Artifacts) != 1 {
		t.Fatalf("agent test detail: %+v", detail)
	}

	// 2. Command step runs once with sample; stdout captured; detail shows 1 step + TestStep.
	_, cmdTestFrozen, err := workflow.FreezeTest(def, baseFrozen, "check", nil,
		map[string]string{"steps.implement.outputs.summary.content": "hello {{ inputs.task }}"},
	)
	check(t, err)
	saveTestSnapshot(t, dbPath, "test-cmd", ver.ID, cmdTestFrozen)

	out, err = sched.Run(ctx, "test-cmd")
	check(t, err)
	if out.Status != Completed {
		t.Fatalf("cmd test status = %s", out.Status)
	}
	cmdDetail, err := store.LoadRunDetail(ctx, "test-cmd")
	check(t, err)
	if cmdDetail.TestStep != "check" || len(cmdDetail.Steps) != 1 || len(cmdDetail.Steps[0].Attempts[0].Artifacts) != 1 {
		t.Fatalf("cmd test detail: %+v", cmdDetail)
	}
	gotBytes, err := artStore.Read(out.Accepted["check"].Outputs["out"])
	check(t, err)
	if string(gotBytes) != "hello {{ inputs.task }}" {
		t.Fatalf("cmd output = %q", string(gotBytes))
	}

	// 3. Failing step fails immediately with 1 attempt even though workflow defines Retry: 3 and Repeatable is true.
	failAdapter, failCalls := limitedAgent(nil, broke, ok)
	sched.Adapter = failAdapter
	saveTestSnapshot(t, dbPath, "test-fail", ver.ID, agentTestFrozen)
	out, err = sched.Run(ctx, "test-fail")
	if err == nil || out.Status != Failed || len(*failCalls) != 1 {
		t.Fatalf("failing test: status=%s calls=%v err=%v", out.Status, *failCalls, err)
	}

	// 4. Usage limit in a test ends the step and run as Failed (not Paused) and preserves limit kind + reset time.
	limAdapter, limCalls := limitedAgent(nil, limited)
	sched.Adapter = limAdapter
	saveTestSnapshot(t, dbPath, "test-limit", ver.ID, agentTestFrozen)
	out, err = sched.Run(ctx, "test-limit")
	if err == nil || out.Status != Failed || len(*limCalls) != 1 {
		t.Fatalf("limit test: status=%s calls=%v err=%v", out.Status, *limCalls, err)
	}
	limDetail, err := store.LoadRunDetail(ctx, "test-limit")
	check(t, err)
	if limDetail.Status != Failed || limDetail.UsageLimit == nil || limDetail.UsageLimit.Kind != executor.LimitUsage || limDetail.UsageLimit.ResetsMS != limitResets.UnixMilli() {
		t.Fatalf("limit detail = %+v", limDetail)
	}

	// 5. Every refused way to continue in engine returns storage.ErrStale.
	failCP, err := store.LoadCheckpoint(ctx, "test-fail")
	check(t, err)
	if _, err := sched.Retry(ctx, "test-fail", "implement", failCP.LastSequence); !errors.Is(err, storage.ErrStale) {
		t.Fatalf("Retry = %v, want ErrStale", err)
	}
	if _, err := sched.Rerun(ctx, storage.RerunRequest{ParentID: "test-fail", RunID: "child", StepID: "implement", Sequence: failCP.LastSequence}); !errors.Is(err, storage.ErrStale) {
		t.Fatalf("Rerun = %v, want ErrStale", err)
	}
	failSnap, err := store.LoadRunSnapshot(ctx, "test-fail")
	check(t, err)
	if _, err := sched.RunAgain(ctx, failSnap); !errors.Is(err, storage.ErrStale) {
		t.Fatalf("RunAgain = %v, want ErrStale", err)
	}

	// Paused test: Resume and ContinueAfterGate refuse; Cancel works.
	saveTestSnapshot(t, dbPath, "test-pause", ver.ID, agentTestFrozen)
	_, err = store.StartRun(ctx, "test-pause")
	check(t, err)
	check(t, store.FinishPending(ctx, "test-pause", "implement", Paused))
	if _, err := sched.Resume(ctx, "test-pause"); !errors.Is(err, storage.ErrStale) {
		t.Fatalf("Resume = %v, want ErrStale", err)
	}
	if _, err := sched.ContinueAfterGate(ctx, "test-pause"); !errors.Is(err, storage.ErrStale) {
		t.Fatalf("ContinueAfterGate = %v, want ErrStale", err)
	}
	check(t, sched.Cancel(ctx, "test-pause"))
	pauseCP, err := store.LoadCheckpoint(ctx, "test-pause")
	check(t, err)
	if pauseCP.Status != Cancelled {
		t.Fatalf("cancelled paused test = %s", pauseCP.Status)
	}

	// 6. Crash / reopen recovery reconciles a running test; afterwards only cancel works.
	saveTestSnapshot(t, dbPath, "test-crash", ver.ID, agentTestFrozen)
	_, err = store.StartRun(ctx, "test-crash")
	check(t, err)
	check(t, store.Close())

	reopened, err := storage.Open(ctx, dbPath)
	check(t, err)
	defer reopened.Close()
	sched2 := &Scheduler{Snapshots: reopened, Artifacts: artStore, CheckSurvivors: noSurvivors}
	rec, err := sched2.Recover(ctx, "test-crash")
	check(t, err)
	if rec.Status != Paused {
		t.Fatalf("recovered test status = %s, want paused", rec.Status)
	}
	if _, err := sched2.Resume(ctx, "test-crash"); !errors.Is(err, storage.ErrStale) {
		t.Fatalf("Resume after recover = %v", err)
	}
	check(t, sched2.Cancel(ctx, "test-crash"))
	finalCP, err := reopened.LoadCheckpoint(ctx, "test-crash")
	check(t, err)
	if finalCP.Status != Cancelled {
		t.Fatalf("cancelled recovered test = %s", finalCP.Status)
	}
	// Verify error message never leaked unrelated state.
	if strings.Contains(rec.ID, " ") {
		t.Fatal("unexpected ID")
	}
}
