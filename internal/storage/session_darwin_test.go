package storage

import (
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/minhntothex/vela/internal/executor"
	"github.com/minhntothex/vela/internal/workflow"
)

func TestSessionUpgradeFromV14KeepsAttempts(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "v14.db")
	db, err := sql.Open("sqlite", path)
	requireOK(t, err)
	requireOK(t, migrate(ctx, db, migrations[:14]))
	_, err = db.Exec(`INSERT INTO workflow_versions(id,workflow_id,definition_yaml) VALUES('v','w',x'00');
		INSERT INTO run_snapshots(run_id,workflow_version_id,frozen_json) VALUES('r','v',x'7b7d');
		INSERT INTO workflow_runs(run_id,status) VALUES('r','completed');
		INSERT INTO step_runs(run_id,step_id,position,kind,disabled,outputs,status) VALUES('r','s',0,'agent',0,x'7b7d','completed');
		INSERT INTO step_attempts(run_id,step_id,attempt_id,status,reason) VALUES('r','s','a','completed','')`)
	requireOK(t, err)
	requireOK(t, db.Close())

	s := openTestStore(t, path)
	sid, key, err := s.StepSession(ctx, "r", "s")
	requireOK(t, err)
	if sid != "" || key != (executor.AttemptKey{RunID: "r", StepID: "s", AttemptID: "a"}) {
		t.Fatalf("upgraded StepSession = (%q, %+v)", sid, key)
	}
}

func TestStorageSessionSaveReadDetailAndLinkedRerun(t *testing.T) {
	ctx := t.Context()
	s := openTestStore(t, filepath.Join(t.TempDir(), "test.db"))
	ws, err := filepath.EvalSymlinks(t.TempDir())
	requireOK(t, err)

	def := workflow.Definition{
		Version: 1,
		Name:    "Session Storage",
		Steps: []workflow.Step{
			{ID: "impl", Type: workflow.Agent, Agent: "claude", Prompt: "impl"},
			{ID: "fix", Type: workflow.Agent, Agent: "claude", Continue: "impl", Prompt: "fix"},
		},
	}
	ver := WorkflowVersion{ID: "v1", WorkflowID: "wf-1", Definition: def}
	requireOK(t, s.SaveWorkflowVersion(ctx, ver))
	_, err = s.CreateRunSnapshot(ctx, "r1", ver.ID, ws, nil)
	requireOK(t, err)
	_, err = s.StartRun(ctx, "r1")
	requireOK(t, err)

	// Invalid session ID rejected on CommitOutcome.
	k1 := executor.AttemptKey{RunID: "r1", StepID: "impl", AttemptID: "a1"}
	requireOK(t, s.BeginAttempt(ctx, k1))
	if _, err := s.CommitOutcome(ctx, k1, Completed, nil, nil, OutcomeOptions{Session: "-bad"}); !errors.Is(err, ErrStale) {
		t.Fatalf("invalid session on commit = %v, want ErrStale", err)
	}
	// Session is saved on Completed.
	_, err = s.CommitOutcome(ctx, k1, Completed, nil, nil, OutcomeOptions{Session: "sess-impl-1"})
	requireOK(t, err)

	sid, srcKey, err := s.StepSession(ctx, "r1", "impl")
	requireOK(t, err)
	if sid != "sess-impl-1" || srcKey != k1 {
		t.Fatalf("StepSession = (%q, %+v)", sid, srcKey)
	}

	// Second step continues k1; failed attempt must not store session_id.
	k2 := executor.AttemptKey{RunID: "r1", StepID: "fix", AttemptID: "a2"}
	requireOK(t, s.BeginAttemptWithOptions(ctx, k2, BeginAttemptOptions{Continued: &k1}))
	_, err = s.CommitOutcome(ctx, k2, Failed, errors.New("boom"), nil, OutcomeOptions{Session: "sess-ignored"})
	requireOK(t, err)

	detail, err := s.LoadRunDetail(ctx, "r1")
	requireOK(t, err)
	if detail.Steps[0].Attempts[0].SessionID != "sess-impl-1" || detail.Steps[0].Attempts[0].ContinuedFrom != nil {
		t.Fatalf("step 0 detail = %+v", detail.Steps[0].Attempts[0])
	}
	a2 := detail.Steps[1].Attempts[0]
	if a2.SessionID != "" || a2.ContinuedFrom == nil || *a2.ContinuedFrom != (ReusedAttemptRef{RunID: "r1", StepID: "impl", AttemptID: "a1"}) {
		t.Fatalf("step 1 detail = %+v", a2)
	}
	// Lists and events do not expose session fields.
	page, err := s.ListRuns(ctx, HistoryFilter{})
	requireOK(t, err)
	rawSummary, _ := json.Marshal(page.Items[0])
	if strings.Contains(string(rawSummary), "sess-impl-1") || strings.Contains(string(rawSummary), "sessionId") {
		t.Fatalf("summary leaked session: %s", rawSummary)
	}

	// Linked rerun from fix reuses impl -> StepSession follows reused_steps to r1.
	c, err := s.LoadCheckpoint(ctx, "r1")
	requireOK(t, err)
	requireOK(t, s.LinkRun(ctx, RerunRequest{ParentID: "r1", RunID: "r2", StepID: "fix", Sequence: c.LastSequence}))
	sid2, srcKey2, err := s.StepSession(ctx, "r2", "impl")
	requireOK(t, err)
	if sid2 != "sess-impl-1" || srcKey2 != k1 {
		t.Fatalf("linked StepSession = (%q, %+v)", sid2, srcKey2)
	}

	// Corrupt session_id in DB is refused when read back.
	_, err = s.db.ExecContext(ctx, "UPDATE step_attempts SET session_id='bad id' WHERE run_id='r1' AND attempt_id='a1'")
	requireOK(t, err)
	sidBad, srcBad, err := s.StepSession(ctx, "r1", "impl")
	requireOK(t, err)
	if sidBad != "" || srcBad != k1 {
		t.Fatalf("corrupt StepSession = (%q, %+v)", sidBad, srcBad)
	}
}
