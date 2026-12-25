package storage

import (
	"database/sql"
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/minhntothex/vela/internal/executor"
	"github.com/minhntothex/vela/internal/workflow"
)

func TestQuestionsUpgradeFromV15(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "v15.db")
	db, err := sql.Open("sqlite", path)
	requireOK(t, err)
	requireOK(t, migrate(ctx, db, migrations[:15]))
	_, err = db.Exec(`INSERT INTO workflow_versions(id,workflow_id,definition_yaml) VALUES('v','w',x'00');
		INSERT INTO run_snapshots(run_id,workflow_version_id,frozen_json) VALUES('r','v',x'7b7d');
		INSERT INTO workflow_runs(run_id,status) VALUES('r','completed');
		INSERT INTO step_runs(run_id,step_id,position,kind,disabled,outputs,status) VALUES('r','s',0,'agent',0,x'7b7d','completed');
		INSERT INTO step_attempts(run_id,step_id,attempt_id,status,reason) VALUES('r','s','a','completed','')`)
	requireOK(t, err)
	requireOK(t, db.Close())

	s := openTestStore(t, path)
	var count int
	requireOK(t, s.db.QueryRowContext(ctx, "SELECT count(*) FROM agent_questions").Scan(&count))
	if count != 0 {
		t.Fatalf("count = %d", count)
	}
}

func TestStorageQuestionsRacesDetailFilterAndRecovery(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "test.db")
	s := openTestStore(t, path)
	ws, err := filepath.EvalSymlinks(t.TempDir())
	requireOK(t, err)

	def := workflow.Definition{
		Version: 1, Name: "Ask Flow",
		Steps: []workflow.Step{
			{ID: "ask", Type: workflow.Agent, Agent: "claude", Questions: true, Prompt: "ask"},
		},
	}
	ver := WorkflowVersion{ID: "v1", WorkflowID: "wf-1", Definition: def}
	requireOK(t, s.SaveWorkflowVersion(ctx, ver))

	startRun := func(runID string) executor.AttemptKey {
		_, err := s.CreateRunSnapshot(ctx, runID, ver.ID, ws, nil)
		requireOK(t, err)
		_, err = s.StartRun(ctx, runID)
		requireOK(t, err)
		k := executor.AttemptKey{RunID: runID, StepID: "ask", AttemptID: "a1"}
		requireOK(t, s.BeginAttempt(ctx, k))
		return k
	}

	qs := []executor.Question{{Question: "Pick one?"}}

	// 1. Open, PendingDecisionOnly filter, RunSummary.PendingQuestionCount, LoadRunDetail, Answer.
	k1 := startRun("r-ok")
	q1, err := s.OpenQuestion(ctx, k1, "claude", "req-1", qs, time.Now().Add(30*time.Minute))
	requireOK(t, err)

	page, err := s.ListRuns(ctx, HistoryFilter{PendingDecisionOnly: true})
	requireOK(t, err)
	if len(page.Items) != 1 || page.Items[0].RunID != "r-ok" || page.Items[0].PendingQuestionCount != 1 {
		t.Fatalf("pending list = %+v", page.Items)
	}
	detail, err := s.LoadRunDetail(ctx, "r-ok")
	requireOK(t, err)
	if len(detail.PendingQuestions) != 1 || detail.PendingQuestions[0].ID != q1.ID || len(detail.Steps[0].Attempts[0].Questions) != 1 {
		t.Fatalf("detail pending = %+v", detail)
	}
	requireOK(t, s.AnswerQuestion(ctx, q1, []string{"yes"}))
	if err := s.AnswerQuestion(ctx, q1, []string{"no"}); !errors.Is(err, ErrStale) {
		t.Fatalf("duplicate answer = %v, want ErrStale", err)
	}
	detail, err = s.LoadRunDetail(ctx, "r-ok")
	requireOK(t, err)
	if len(detail.PendingQuestions) != 0 || detail.Steps[0].Attempts[0].Questions[0].State != "answered" || detail.Steps[0].Attempts[0].Questions[0].Answers[0] != "yes" {
		t.Fatalf("answered detail = %+v", detail)
	}

	// 2. Race: AnswerQuestion vs ExpireQuestion -> exactly one wins.
	k2 := startRun("r-race-exp")
	q2, err := s.OpenQuestion(ctx, k2, "claude", "req-2", qs, time.Now().Add(30*time.Minute))
	requireOK(t, err)
	var wg sync.WaitGroup
	var ansErr, expErr error
	wg.Add(2)
	go func() { defer wg.Done(); ansErr = s.AnswerQuestion(ctx, q2, []string{"yes"}) }()
	go func() { defer wg.Done(); expErr = s.ExpireQuestion(ctx, q2) }()
	wg.Wait()
	if (ansErr == nil) == (expErr == nil) {
		t.Fatalf("answer vs expire race: ansErr=%v expErr=%v", ansErr, expErr)
	}

	// 3. Race: AnswerQuestion vs RequestControl(CancelRequested) -> exactly one wins.
	k3 := startRun("r-race-cancel")
	q3, err := s.OpenQuestion(ctx, k3, "claude", "req-3", qs, time.Now().Add(30*time.Minute))
	requireOK(t, err)
	var cancelErr error
	wg.Add(2)
	go func() { defer wg.Done(); ansErr = s.AnswerQuestion(ctx, q3, []string{"yes"}) }()
	go func() { defer wg.Done(); cancelErr = s.RequestControl(ctx, "r-race-cancel", CancelRequested, true) }()
	wg.Wait()
	if cancelErr != nil {
		t.Fatalf("cancel failed: %v", cancelErr)
	}
	// If cancel won before answer, answer got ErrStale; if answer won first, cancel still recorded cancel_requested.
	d3, err := s.LoadRunDetail(ctx, "r-race-cancel")
	requireOK(t, err)
	if len(d3.PendingQuestions) != 0 {
		t.Fatalf("pending question remained after cancel race: %+v", d3.PendingQuestions)
	}

	// 4. Crash recovery: InterruptAbandoned cancels pending questions of the interrupted attempt.
	k4 := startRun("r-crash")
	_, err = s.OpenQuestion(ctx, k4, "claude", "req-4", qs, time.Now().Add(30*time.Minute))
	requireOK(t, err)
	c4, err := s.LoadCheckpoint(ctx, "r-crash")
	requireOK(t, err)
	requireOK(t, s.Close())

	reopened := openTestStore(t, path)
	requireOK(t, reopened.InterruptAbandoned(ctx, "r-crash", c4.LastSequence))
	d4, err := reopened.LoadRunDetail(ctx, "r-crash")
	requireOK(t, err)
	if len(d4.PendingQuestions) != 0 || d4.Steps[0].Attempts[0].Questions[0].State != "cancelled" {
		t.Fatalf("after recovery: pending=%+v qs=%+v", d4.PendingQuestions, d4.Steps[0].Attempts[0].Questions)
	}
}
