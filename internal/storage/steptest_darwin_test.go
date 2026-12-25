package storage

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/minhntothex/vela/internal/executor"
	"github.com/minhntothex/vela/internal/workflow"
)

func insertTestSnapshot(t *testing.T, s *Store, runID, versionID string, frozen workflow.Frozen) {
	t.Helper()
	data, err := json.Marshal(frozen)
	requireOK(t, err)
	_, err = s.db.ExecContext(t.Context(),
		"INSERT INTO run_snapshots (run_id, workflow_version_id, frozen_json) VALUES (?, ?, ?)",
		runID, versionID, data)
	requireOK(t, err)
}

func TestHistoryFilterTestsAndSearch(t *testing.T) {
	ctx := t.Context()
	s := openTestStore(t, filepath.Join(t.TempDir(), "test.db"))
	ws := t.TempDir()
	ws, err := filepath.EvalSymlinks(ws)
	requireOK(t, err)

	pass := "PASS"
	def := workflow.Definition{
		Version: 1,
		Name:    "Build Flow",
		Steps: []workflow.Step{
			{ID: "build", Type: workflow.Command, Executable: "/usr/bin/true", Timeout: time.Minute,
				Outputs: map[string]workflow.Output{"verdict": {Source: workflow.FinalLine, Filename: "v.txt", Required: true, Values: []string{"CHANGES", "PASS"}}}},
			{ID: "verify_step", Type: workflow.Command, Executable: "/usr/bin/true", Args: []string{"{{ steps.build.outputs.verdict.content }}"}},
		},
		Loops: []workflow.Loop{{ID: "lp", First: "build", Last: "build", Until: workflow.Until{Output: "verdict", Equals: &pass}, MaxRounds: 2}},
	}
	ver := WorkflowVersion{ID: "v1", WorkflowID: "wf-1", Definition: def}
	requireOK(t, s.SaveWorkflowVersion(ctx, ver))

	expanded, err := workflow.Expand(def)
	requireOK(t, err)
	baseFrozen, err := workflow.Freeze(expanded, ws, nil)
	requireOK(t, err)

	_, testFrozenA, err := workflow.FreezeTest(def, baseFrozen, "build", nil, nil)
	requireOK(t, err)
	_, testFrozenB, err := workflow.FreezeTest(def, baseFrozen, "verify_step", nil, map[string]string{
		"steps.build.outputs.verdict.content": "PASS",
	})
	requireOK(t, err)

	// Insert alternating real runs and test runs: r1 (real), t1 (test build), r2 (real), t2 (test verify_step).
	insertTestSnapshot(t, s, "r1", ver.ID, baseFrozen)
	_, err = s.StartRun(ctx, "r1")
	requireOK(t, err)

	insertTestSnapshot(t, s, "t1", ver.ID, testFrozenA)
	_, err = s.StartRun(ctx, "t1")
	requireOK(t, err)

	insertTestSnapshot(t, s, "r2", ver.ID, baseFrozen)
	_, err = s.StartRun(ctx, "r2")
	requireOK(t, err)

	insertTestSnapshot(t, s, "t2", ver.ID, testFrozenB)
	_, err = s.StartRun(ctx, "t2")
	requireOK(t, err)

	// Invalid filter value returns ErrInvalidFilter.
	if _, err := s.ListRuns(ctx, HistoryFilter{Tests: "bogus"}); !errors.Is(err, ErrInvalidFilter) {
		t.Fatalf("invalid Tests filter: %v", err)
	}

	// All runs (empty Tests).
	all, err := s.ListRuns(ctx, HistoryFilter{})
	requireOK(t, err)
	if len(all.Items) != 4 {
		t.Fatalf("all count = %d", len(all.Items))
	}
	// Test of a step inside a loop must NOT get round formatting in CurrentStepName.
	for _, item := range all.Items {
		if item.RunID == "t1" {
			if item.TestStep != "build" || item.CurrentStepName != "" {
				t.Fatalf("t1 summary = %+v", item)
			}
		}
		if item.RunID == "r1" || item.RunID == "r2" {
			if item.TestStep != "" {
				t.Fatalf("real run has TestStep: %+v", item)
			}
			raw, _ := json.Marshal(item)
			if strings.Contains(string(raw), "testStep") {
				t.Fatalf("real run JSON includes testStep: %s", raw)
			}
		}
	}

	// Filter "only" with Limit=1 + cursor pagination.
	p1, err := s.ListRuns(ctx, HistoryFilter{Tests: "only", Limit: 1})
	requireOK(t, err)
	if len(p1.Items) != 1 || p1.Items[0].RunID != "t2" || p1.Items[0].TestStep != "verify_step" || !p1.HasMore {
		t.Fatalf("only page 1 = %+v", p1)
	}
	p2, err := s.ListRuns(ctx, HistoryFilter{Tests: "only", Limit: 1, Cursor: p1.NextCursor})
	requireOK(t, err)
	if len(p2.Items) != 1 || p2.Items[0].RunID != "t1" || p2.HasMore {
		t.Fatalf("only page 2 = %+v", p2)
	}

	// Filter "exclude" with Limit=1 + cursor pagination.
	e1, err := s.ListRuns(ctx, HistoryFilter{Tests: "exclude", Limit: 1})
	requireOK(t, err)
	if len(e1.Items) != 1 || e1.Items[0].RunID != "r2" || !e1.HasMore {
		t.Fatalf("exclude page 1 = %+v", e1)
	}
	e2, err := s.ListRuns(ctx, HistoryFilter{Tests: "exclude", Limit: 1, Cursor: e1.NextCursor})
	requireOK(t, err)
	if len(e2.Items) != 1 || e2.Items[0].RunID != "r1" || e2.HasMore {
		t.Fatalf("exclude page 2 = %+v", e2)
	}

	// Search matches TestStep, combined with Tests filter.
	found, err := s.ListRuns(ctx, HistoryFilter{Tests: "only", Query: "verify_step"})
	requireOK(t, err)
	if len(found.Items) != 1 || found.Items[0].RunID != "t2" {
		t.Fatalf("search testStep = %+v", found)
	}
	none, err := s.ListRuns(ctx, HistoryFilter{Tests: "exclude", Query: "verify_step"})
	requireOK(t, err)
	if len(none.Items) != 0 {
		t.Fatalf("exclude + search = %+v", none)
	}

	// LoadRunDetail sets TestStep for test and omits it for real run.
	detail, err := s.LoadRunDetail(ctx, "t2")
	requireOK(t, err)
	if detail.TestStep != "verify_step" || len(detail.Steps) != 1 || detail.Steps[0].StepID != "verify_step" {
		t.Fatalf("test detail = %+v", detail)
	}
	realDetail, err := s.LoadRunDetail(ctx, "r1")
	requireOK(t, err)
	rawDetail, _ := json.Marshal(realDetail)
	if realDetail.TestStep != "" || strings.Contains(string(rawDetail), "testStep") {
		t.Fatalf("real detail has testStep: %s", rawDetail)
	}
}

func TestStorageRefusesContinuingStepTest(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "test.db")
	s := openTestStore(t, path)
	ws, err := filepath.EvalSymlinks(t.TempDir())
	requireOK(t, err)

	def := workflow.Definition{
		Version: 1,
		Name:    "Refusals",
		Steps: []workflow.Step{
			{ID: "step_a", Type: workflow.Command, Executable: "/usr/bin/true"},
		},
	}
	ver := WorkflowVersion{ID: "v1", WorkflowID: "wf-1", Definition: def}
	requireOK(t, s.SaveWorkflowVersion(ctx, ver))
	baseFrozen, err := workflow.Freeze(def, ws, nil)
	requireOK(t, err)
	_, testFrozen, err := workflow.FreezeTest(def, baseFrozen, "step_a", nil, nil)
	requireOK(t, err)

	// 1. Paused test: ResumeRun, SkipStep, ContinuePastLimit, UseAutoResume all return ErrStale; Cancel succeeds.
	insertTestSnapshot(t, s, "test-paused", ver.ID, testFrozen)
	_, err = s.StartRun(ctx, "test-paused")
	requireOK(t, err)
	requireOK(t, s.FinishPending(ctx, "test-paused", "step_a", Paused))
	c, err := s.LoadCheckpoint(ctx, "test-paused")
	requireOK(t, err)
	for name, err := range map[string]error{
		"ResumeRun":         s.ResumeRun(ctx, "test-paused", c.LastSequence),
		"SkipStep":          s.SkipStep(ctx, "test-paused", "step_a", c.LastSequence, func(string, string) bool { return true }),
		"ContinuePastLimit": s.ContinuePastLimit(ctx, "test-paused", "step_a", c.LastSequence),
		"UseAutoResume":     s.UseAutoResume(ctx, "test-paused", c.LastSequence, 3),
	} {
		if !errors.Is(err, ErrStale) {
			t.Errorf("%s on paused test = %v, want ErrStale", name, err)
		}
	}
	// Cancel after pause works.
	requireOK(t, s.RequestControl(ctx, "test-paused", CancelRequested, false))
	c, err = s.LoadCheckpoint(ctx, "test-paused")
	requireOK(t, err)
	if c.Status != Cancelled {
		t.Fatalf("cancelled test status = %s", c.Status)
	}

	// 2. Failed test: PrepareRetry, SkipStep, LinkRun, RerunStart all return ErrStale.
	insertTestSnapshot(t, s, "test-failed", ver.ID, testFrozen)
	_, err = s.StartRun(ctx, "test-failed")
	requireOK(t, err)
	key := executor.AttemptKey{RunID: "test-failed", StepID: "step_a", AttemptID: "a1"}
	requireOK(t, s.BeginAttempt(ctx, key))
	// CommitOutcome with AutoRetry or PauseAtLimit also refuses via resetFailed.
	if _, err := s.CommitOutcome(ctx, key, Failed, errors.New("boom"), nil, OutcomeOptions{AutoRetry: true}); !errors.Is(err, ErrStale) {
		t.Fatalf("CommitOutcome AutoRetry on test = %v, want ErrStale", err)
	}
	if _, err := s.CommitOutcome(ctx, key, Failed, UsageLimitError{Limit: executor.UsageLimit{Kind: executor.LimitUsage}}, nil, OutcomeOptions{PauseAtLimit: true}); !errors.Is(err, ErrStale) {
		t.Fatalf("CommitOutcome PauseAtLimit on test = %v, want ErrStale", err)
	}
	// Normal fail commits cleanly.
	status, err := s.CommitOutcome(ctx, key, Failed, errors.New("boom"), nil, OutcomeOptions{})
	requireOK(t, err)
	if status != Failed {
		t.Fatalf("status = %s", status)
	}
	c, err = s.LoadCheckpoint(ctx, "test-failed")
	requireOK(t, err)
	snap, err := s.LoadRunSnapshot(ctx, "test-failed")
	requireOK(t, err)
	req := RerunRequest{ParentID: "test-failed", RunID: "child", StepID: "step_a", Sequence: c.LastSequence}
	if _, err := RerunStart(snap, req); !errors.Is(err, ErrStale) {
		t.Fatalf("RerunStart on test = %v, want ErrStale", err)
	}
	for name, err := range map[string]error{
		"PrepareRetry": s.PrepareRetry(ctx, "test-failed", "step_a", c.LastSequence),
		"SkipStep":     s.SkipStep(ctx, "test-failed", "step_a", c.LastSequence, func(string, string) bool { return true }),
		"LinkRun":      s.LinkRun(ctx, req),
	} {
		if !errors.Is(err, ErrStale) {
			t.Errorf("%s on failed test = %v, want ErrStale", name, err)
		}
	}

	// 3. Recovery on reopen: InterruptAbandoned works on a running test.
	insertTestSnapshot(t, s, "test-abandoned", ver.ID, testFrozen)
	_, err = s.StartRun(ctx, "test-abandoned")
	requireOK(t, err)
	c, err = s.LoadCheckpoint(ctx, "test-abandoned")
	requireOK(t, err)
	requireOK(t, s.Close())

	reopened := openTestStore(t, path)
	abandoned, err := reopened.ListAbandonedRunningRuns(context.Background())
	requireOK(t, err)
	if !slices.Contains(abandoned, "test-abandoned") {
		t.Fatalf("abandoned = %v", abandoned)
	}
	requireOK(t, reopened.InterruptAbandoned(ctx, "test-abandoned", c.LastSequence))
	c, err = reopened.LoadCheckpoint(ctx, "test-abandoned")
	requireOK(t, err)
	if c.Status != Paused {
		t.Fatalf("reconciled pending test = %s, want paused", c.Status)
	}
	if err := reopened.ResumeRun(ctx, "test-abandoned", c.LastSequence); !errors.Is(err, ErrStale) {
		t.Fatalf("ResumeRun after recovery = %v", err)
	}
	requireOK(t, reopened.RequestControl(ctx, "test-abandoned", CancelRequested, false))
}
