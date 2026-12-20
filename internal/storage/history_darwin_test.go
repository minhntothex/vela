package storage

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/minhntothex/vela/internal/artifacts"
	"github.com/minhntothex/vela/internal/executor"
	"github.com/minhntothex/vela/internal/workflow"
	"github.com/minhntothex/vela/internal/workspace"
)

func TestHistoryReadsDuringWrite(t *testing.T) {
	ctx := t.Context()
	s, _, key, _ := runFixture(t)
	_, err := s.StartRun(ctx, key.RunID)
	requireOK(t, err)
	writer, err := s.db.BeginTx(ctx, nil)
	requireOK(t, err)
	defer writer.Rollback()
	_, err = writer.ExecContext(ctx, "UPDATE workflow_runs SET status='failed' WHERE run_id=?", key.RunID)
	requireOK(t, err)

	page, err := s.ListRuns(ctx, HistoryFilter{Query: "produce"})
	requireOK(t, err)
	if len(page.Items) != 1 || page.Items[0].Status != Running {
		t.Fatalf("expected the committed run, got %+v", page)
	}
	_, err = s.LoadCheckpoint(ctx, key.RunID)
	requireOK(t, err)
	_, err = s.LoadRunDetail(ctx, key.RunID)
	requireOK(t, err)
	_, _, _, err = s.EventsAfterLimit(ctx, key.RunID, 0, 10)
	requireOK(t, err)
	_, err = s.Cleanup(ctx, nil)
	requireOK(t, err)
}

func TestPostCommitEventHookAndBoundedReplay(t *testing.T) {
	ctx := t.Context()
	store, err := Open(ctx, filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	var mu sync.Mutex
	var hooked []RunEvent
	store.SetEventHook(func(ev []RunEvent) {
		mu.Lock()
		hooked = append(hooked, ev...)
		mu.Unlock()
	})

	ws := t.TempDir()
	def := workflow.Definition{
		Version: 1,
		Name:    "Replay Test",
		Steps: []workflow.Step{
			{ID: "first", Type: workflow.Command, Executable: "/usr/bin/true"},
			{ID: "second", Type: workflow.Command, Executable: "/usr/bin/true"},
		},
	}
	ver := WorkflowVersion{ID: "v1", WorkflowID: "wf-1", Definition: def}
	if err := store.SaveWorkflowVersion(ctx, ver); err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateRunSnapshot(ctx, "run-1", ver.ID, ws, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := store.StartRun(ctx, "run-1"); err != nil {
		t.Fatal(err)
	}
	k1 := executor.AttemptKey{RunID: "run-1", StepID: "first", AttemptID: "a1"}
	if err := store.BeginAttempt(ctx, k1); err != nil {
		t.Fatal(err)
	}
	// Stale transition must fail and emit zero events to the hook.
	if err := store.BeginAttempt(ctx, executor.AttemptKey{RunID: "run-1", StepID: "second", AttemptID: "bad"}); !errors.Is(err, ErrStale) {
		t.Fatalf("expected ErrStale, got %v", err)
	}
	if err := store.FinishAttempt(ctx, k1, Completed, nil, nil); err != nil {
		t.Fatal(err)
	}
	k2 := executor.AttemptKey{RunID: "run-1", StepID: "second", AttemptID: "a2"}
	if err := store.BeginAttempt(ctx, k2); err != nil {
		t.Fatal(err)
	}
	if err := store.FinishAttempt(ctx, k2, Completed, nil, nil); err != nil {
		t.Fatal(err)
	}

	allPersisted, err := store.EventsAfter(ctx, "run-1", 0)
	if err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	gotHooked := slices.Clone(hooked)
	mu.Unlock()

	if len(gotHooked) != len(allPersisted) {
		t.Fatalf("hooked=%d persisted=%d", len(gotHooked), len(allPersisted))
	}
	for i := range allPersisted {
		if gotHooked[i] != allPersisted[i] {
			t.Fatalf("event %d mismatch: hooked=%+v persisted=%+v", i, gotHooked[i], allPersisted[i])
		}
	}

	// Bounded replay 2 events per page must reproduce exact sequence order.
	var replayed []RunEvent
	var after int64
	for {
		page, hasMore, lastSeq, err := store.EventsAfterLimit(ctx, "run-1", after, 2)
		if err != nil {
			t.Fatal(err)
		}
		if lastSeq != allPersisted[len(allPersisted)-1].Sequence {
			t.Fatalf("lastSeq=%d want %d", lastSeq, allPersisted[len(allPersisted)-1].Sequence)
		}
		replayed = append(replayed, page...)
		if !hasMore {
			break
		}
		after = page[len(page)-1].Sequence
	}
	if !slices.Equal(replayed, allPersisted) {
		t.Fatalf("replayed=%+v persisted=%+v", replayed, allPersisted)
	}
}

func TestPaginatedHistoryFiltersAndScale(t *testing.T) {
	ctx := t.Context()
	store, err := Open(ctx, filepath.Join(t.TempDir(), "history.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	ws1, ws2 := t.TempDir(), t.TempDir()
	projA, err := store.PutProject(ctx, Project{Name: "Alpha Project", Root: ws1, WorkingDirectory: "."})
	if err != nil {
		t.Fatal(err)
	}
	projB, err := store.PutProject(ctx, Project{Name: "Beta DỰ ÁN", Root: ws2, WorkingDirectory: "."})
	if err != nil {
		t.Fatal(err)
	}

	defA := workflow.Definition{
		Version: 1,
		Name:    "Deploy Pipeline",
		Steps: []workflow.Step{
			{ID: "build", Type: workflow.Command, Executable: "/usr/bin/true"},
			{ID: "approve", Type: workflow.Approval, Action: "ship", Target: "release"},
			{ID: "release", Type: workflow.Command, Executable: "/usr/bin/true"},
		},
	}
	defB := workflow.Definition{
		Version: 1,
		Name:    "Nightly Audit",
		Steps: []workflow.Step{
			{ID: "scan", Type: workflow.Command, Executable: "/usr/bin/true"},
		},
	}
	verA := WorkflowVersion{ID: "ver-a", WorkflowID: "wf-a", Definition: defA}
	if err := store.SaveWorkflowVersion(ctx, verA); err != nil {
		t.Fatal(err)
	}
	verB := WorkflowVersion{ID: "ver-b", WorkflowID: "wf-b", Definition: defB}
	if err := store.SaveWorkflowVersion(ctx, verB); err != nil {
		t.Fatal(err)
	}

	createRun := func(runID, projID string, ver WorkflowVersion, ws string, finish Status, openGate bool) {
		t.Helper()
		if _, err := store.CreateRunSnapshot(ctx, runID, ver.ID, ws, nil); err != nil {
			t.Fatal(err)
		}
		if projID != "" {
			if _, err := store.db.ExecContext(ctx, "UPDATE run_snapshots SET project_id=? WHERE run_id=?", projID, runID); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := store.StartRun(ctx, runID); err != nil {
			t.Fatal(err)
		}
		stepID := ver.Definition.Steps[0].ID
		k := executor.AttemptKey{RunID: runID, StepID: stepID, AttemptID: runID + "-a1"}
		if err := store.BeginAttempt(ctx, k); err != nil {
			t.Fatal(err)
		}
		switch finish {
		case Completed:
			if err := store.FinishAttempt(ctx, k, Completed, nil, nil); err != nil {
				t.Fatal(err)
			}
			if openGate {
				if err := store.FinishPending(ctx, runID, "approve", AwaitingApproval); err != nil {
					t.Fatal(err)
				}
				cp, err := store.LoadCheckpoint(ctx, runID)
				if err != nil {
					t.Fatal(err)
				}
				fp, err := workspace.Capture(ctx, ws)
				if err != nil {
					t.Fatal(err)
				}
				scope := GateScope{
					RunID: runID, StepID: "approve", Action: "ship", Target: "release",
					VersionID: ver.ID, Workspace: fp,
				}
				if _, err := store.CreateGate(ctx, scope, cp.LastSequence, time.Now().Add(time.Hour)); err != nil {
					t.Fatal(err)
				}
			}
		case Failed:
			if err := store.FinishAttempt(ctx, k, Failed, errors.New("boom"), nil); err != nil {
				t.Fatal(err)
			}
		}
	}

	// Create 35 runs across projects, workflows, and statuses.
	for i := 1; i <= 30; i++ {
		st := Completed
		if i%5 == 0 {
			st = Failed
		}
		createRun(fmt.Sprintf("run-b-%02d", i), projB.ID, verB, ws2, st, false)
	}
	createRun("run-a-gate", projA.ID, verA, ws1, Completed, true)
	createRun("run-a-fail", projA.ID, verA, ws1, Failed, false)
	createRun("run-a-live", projA.ID, verA, ws1, Running, false)

	// Paginate all 33 runs 10 at a time and verify newest-first stability.
	var allIDs []string
	cursor := ""
	for {
		page, err := store.ListRuns(ctx, HistoryFilter{Limit: 10, Cursor: cursor})
		if err != nil {
			t.Fatal(err)
		}
		for _, item := range page.Items {
			allIDs = append(allIDs, item.RunID)
		}
		if !page.HasMore {
			break
		}
		cursor = page.NextCursor
	}
	if len(allIDs) != 33 {
		t.Fatalf("total paginated runs=%d want 33", len(allIDs))
	}
	if allIDs[0] != "run-a-live" || allIDs[1] != "run-a-fail" || allIDs[2] != "run-a-gate" {
		t.Fatalf("unexpected newest order: %v", allIDs[:5])
	}

	// Filter by project + workflow + status.
	page, err := store.ListRuns(ctx, HistoryFilter{
		ProjectID:  projB.ID,
		WorkflowID: "wf-b",
		Statuses:   []Status{Failed},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 6 || page.HasMore {
		t.Fatalf("failed beta runs=%d hasMore=%v want 6", len(page.Items), page.HasMore)
	}
	// Compare every summary field and cursor against the same pages without search.
	for _, query := range []string{"  ự án ", "NIGHTLY", "wf-B", "RUN-b", "scAN", "FAILed"} {
		filter := HistoryFilter{WorkflowID: "wf-b", Statuses: []Status{Failed}, Limit: 2}
		for offset := 0; offset < len(page.Items); offset += filter.Limit {
			want, err := store.ListRuns(ctx, filter)
			requireOK(t, err)
			search := filter
			search.Query = query
			if query == "FAILed" {
				search.Statuses = nil
			} else {
				search.WorkflowID = ""
			}
			got, err := store.ListRuns(ctx, search)
			requireOK(t, err)
			if !slices.Equal(got.Items, want.Items) || got.NextCursor != want.NextCursor || got.HasMore != want.HasMore {
				t.Fatalf("query %q at %d: got %+v, want %+v", query, offset, got, want)
			}
			filter.Cursor = got.NextCursor
		}
	}

	// Filter by pending decisions.
	pendingPage, err := store.ListRuns(ctx, HistoryFilter{PendingDecisionOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(pendingPage.Items) != 1 || pendingPage.Items[0].RunID != "run-a-gate" || pendingPage.Items[0].PendingApprovalID == "" {
		t.Fatalf("unexpected pending decision filter result: %+v", pendingPage.Items)
	}

	// Search by query (workflow name / project name).
	queryPage, err := store.ListRuns(ctx, HistoryFilter{Query: "deploy", Limit: 2})
	if err != nil {
		t.Fatal(err)
	}
	if len(queryPage.Items) != 2 || !queryPage.HasMore {
		t.Fatalf("unexpected query page: len=%d hasMore=%v", len(queryPage.Items), queryPage.HasMore)
	}
	queryPage2, err := store.ListRuns(ctx, HistoryFilter{Query: "deploy", Limit: 2, Cursor: queryPage.NextCursor})
	if err != nil {
		t.Fatal(err)
	}
	if len(queryPage2.Items) != 1 || queryPage2.HasMore {
		t.Fatalf("unexpected query page 2: len=%d hasMore=%v", len(queryPage2.Items), queryPage2.HasMore)
	}

	// Invalid cursor and filter values must be rejected.
	if _, err := store.ListRuns(ctx, HistoryFilter{Cursor: "bad-cursor"}); !errors.Is(err, ErrInvalidCursor) {
		t.Fatalf("expected ErrInvalidCursor, got %v", err)
	}
	if _, err := store.ListRuns(ctx, HistoryFilter{After: "not-a-time"}); !errors.Is(err, ErrInvalidFilter) {
		t.Fatalf("expected ErrInvalidFilter, got %v", err)
	}

	// Verify consistent RunDetail snapshot on the gated run.
	detail, err := store.LoadRunDetail(ctx, "run-a-gate")
	if err != nil {
		t.Fatal(err)
	}
	if detail.RunID != "run-a-gate" || detail.ProjectName != "Alpha Project" || detail.WorkflowName != "Deploy Pipeline" ||
		detail.Status != AwaitingApproval || detail.PendingApproval == nil || detail.PendingApproval.Action != "ship" ||
		len(detail.Steps) != 3 || len(detail.Steps[0].Attempts) != 1 || detail.Steps[0].Attempts[0].StartedAt == "" ||
		detail.Steps[0].Attempts[0].FinishedAt == "" {
		t.Fatalf("unexpected run detail snapshot: %+v", detail)
	}
}

func TestLoadRunDetailArtifactsAndPermissions(t *testing.T) {
	ctx := t.Context()
	store, err := Open(ctx, filepath.Join(t.TempDir(), "detail.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	ws := t.TempDir()
	def := workflow.Definition{
		Version: 1,
		Name:    "Agent Flow",
		Inputs:  map[string]workflow.Input{"task": {Type: "string", Required: true}},
		Steps: []workflow.Step{
			{
				ID: "plan", Type: workflow.Agent, Agent: "claude", Prompt: "{{ inputs.task }}",
				Outputs: map[string]workflow.Output{
					"plan": {Source: workflow.FinalResponse, Filename: "plan.md", Required: true},
				},
			},
			{ID: "implement", Type: workflow.Agent, Agent: "codex", Prompt: "do work"},
		},
	}
	ver := WorkflowVersion{ID: "v-agent", WorkflowID: "wf-agent", Definition: def}
	if err := store.SaveWorkflowVersion(ctx, ver); err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateRunSnapshot(ctx, "run-agent", ver.ID, ws, workflow.NonsecretInputs{"task": "hello"}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.StartRun(ctx, "run-agent"); err != nil {
		t.Fatal(err)
	}

	k1 := executor.AttemptKey{RunID: "run-agent", StepID: "plan", AttemptID: "p1"}
	if err := store.BeginAttempt(ctx, k1); err != nil {
		t.Fatal(err)
	}
	meta := artifacts.Metadata{
		Key: k1, Name: "plan", Source: workflow.FinalResponse, Filename: "plan.md",
		Size: 12, SHA256: sha256.Sum256([]byte("plan content")),
	}
	if err := store.FinishAttempt(ctx, k1, Completed, nil, []artifacts.Metadata{meta}); err != nil {
		t.Fatal(err)
	}
	k2 := executor.AttemptKey{RunID: "run-agent", StepID: "implement", AttemptID: "i1"}
	if err := store.BeginAttempt(ctx, k2); err != nil {
		t.Fatal(err)
	}
	if _, err := store.OpenPermission(ctx, k2, "codex", "42", time.Now().Add(time.Minute)); err != nil {
		t.Fatal(err)
	}

	detail, err := store.LoadRunDetail(ctx, "run-agent")
	if err != nil {
		t.Fatal(err)
	}
	if detail.Inputs["task"] != "hello" || len(detail.Steps[0].Attempts[0].Artifacts) != 1 ||
		detail.Steps[0].Attempts[0].Artifacts[0].Filename != "plan.md" ||
		len(detail.PendingPermissions) != 1 || detail.PendingPermissions[0].RequestID != "42" {
		t.Fatalf("unexpected detail: %+v", detail)
	}
	exists, err := store.AttemptExists(ctx, k2)
	if err != nil || !exists {
		t.Fatalf("AttemptExists=%v err=%v", exists, err)
	}
	missing, err := store.AttemptExists(ctx, executor.AttemptKey{RunID: "run-agent", StepID: "implement", AttemptID: "nope"})
	if err != nil || missing {
		t.Fatalf("expected missing attempt false, got %v err=%v", missing, err)
	}
}

func TestPaginatedHistoryTenThousandRuns(t *testing.T) {
	ctx := t.Context()
	store, err := Open(ctx, filepath.Join(t.TempDir(), "scale.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	def := workflow.Definition{
		Version: 1,
		Name:    "Scale Workflow",
		Steps:   []workflow.Step{{ID: "s1", Type: workflow.Command, Executable: "/usr/bin/true"}},
	}
	ver := WorkflowVersion{ID: "ver-scale", WorkflowID: "wf-scale", Definition: def}
	if err := store.SaveWorkflowVersion(ctx, ver); err != nil {
		t.Fatal(err)
	}

	tx, err := store.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	const total = 10000
	fp := make([]byte, 32)
	insSnap, err := tx.PrepareContext(ctx, "INSERT INTO run_snapshots(run_id,workflow_version_id,frozen_json) VALUES(?,?,?)")
	if err != nil {
		tx.Rollback()
		t.Fatal(err)
	}
	insRun, err := tx.PrepareContext(ctx, "INSERT INTO workflow_runs(run_id,status,next_step,last_sequence,workspace_hash,session) VALUES(?,?,1,1,?,?)")
	if err != nil {
		tx.Rollback()
		t.Fatal(err)
	}
	insStep, err := tx.PrepareContext(ctx, "INSERT INTO step_runs(run_id,step_id,position,kind,disabled,outputs,status) VALUES(?,?,?,?,0,?,?)")
	if err != nil {
		tx.Rollback()
		t.Fatal(err)
	}
	insEvt, err := tx.PrepareContext(ctx, "INSERT INTO run_events(run_id,sequence,status) VALUES(?,1,?)")
	if err != nil {
		tx.Rollback()
		t.Fatal(err)
	}
	frozenBytes := []byte(`{"workspace":"/tmp"}`)
	outputsBytes := []byte("{}")
	for i := 1; i <= total; i++ {
		id := fmt.Sprintf("run-%05d", i)
		status := Completed
		if i%100 == 0 {
			status = Failed
		}
		if _, err := insSnap.ExecContext(ctx, id, ver.ID, frozenBytes); err != nil {
			tx.Rollback()
			t.Fatal(err)
		}
		if _, err := insRun.ExecContext(ctx, id, status, fp, store.session); err != nil {
			tx.Rollback()
			t.Fatal(err)
		}
		if _, err := insStep.ExecContext(ctx, id, "s1", 0, "command", outputsBytes, status); err != nil {
			tx.Rollback()
			t.Fatal(err)
		}
		if _, err := insEvt.ExecContext(ctx, id, status); err != nil {
			tx.Rollback()
			t.Fatal(err)
		}
	}
	insSnap.Close()
	insRun.Close()
	insStep.Close()
	insEvt.Close()
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}

	// Verify keyset pagination across 10,000 runs and filtered failed query.
	qStart := time.Now()
	p1, err := store.ListRuns(ctx, HistoryFilter{Limit: 50})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("ListRuns page 1 of 10k: %v", time.Since(qStart))
	if len(p1.Items) != 50 || !p1.HasMore || p1.Items[0].RunID != "run-10000" || p1.Items[49].RunID != "run-09951" {
		t.Fatalf("unexpected first page: len=%d hasMore=%v first=%q last=%q", len(p1.Items), p1.HasMore, p1.Items[0].RunID, p1.Items[len(p1.Items)-1].RunID)
	}
	p2Start := time.Now()
	p2, err := store.ListRuns(ctx, HistoryFilter{Limit: 50, Cursor: p1.NextCursor})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("ListRuns page 2 of 10k: %v", time.Since(p2Start))
	if len(p2.Items) != 50 || !p2.HasMore || p2.Items[0].RunID != "run-09950" {
		t.Fatalf("unexpected second page: len=%d first=%q", len(p2.Items), p2.Items[0].RunID)
	}

	// Count all 100 failed runs across pages.
	fStart := time.Now()
	failedCount := 0
	cursor := ""
	for {
		fpPage, err := store.ListRuns(ctx, HistoryFilter{Statuses: []Status{Failed}, Limit: 30, Cursor: cursor})
		if err != nil {
			t.Fatal(err)
		}
		failedCount += len(fpPage.Items)
		if !fpPage.HasMore {
			break
		}
		cursor = fpPage.NextCursor
	}
	t.Logf("ListRuns all 100 failed across 10k (4 pages): %v", time.Since(fStart))
	if failedCount != 100 {
		t.Fatalf("failedCount=%d want 100", failedCount)
	}
}
