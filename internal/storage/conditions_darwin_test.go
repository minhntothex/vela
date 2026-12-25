package storage

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/minhntothex/vela/internal/executor"
	"github.com/minhntothex/vela/internal/workflow"
)

func conditionFixture(t *testing.T, steps []workflow.Step) (*Store, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "conditions.db")
	s := openTestStore(t, path)
	d := workflow.Definition{Version: 1, Name: "condition", Inputs: map[string]workflow.Input{"x": {Type: "string"}}, Steps: steps}
	requireOK(t, s.SaveWorkflowVersion(t.Context(), WorkflowVersion{ID: "v", WorkflowID: "wf", Definition: d}))
	_, err := s.CreateRunSnapshot(t.Context(), "run", "v", t.TempDir(), nil)
	requireOK(t, err)
	_, err = s.StartRun(t.Context(), "run")
	requireOK(t, err)
	return s, path
}

func conditionDecision(outcome ConditionOutcome, match bool) ConditionDecision {
	return ConditionDecision{Outcome: outcome, Results: []workflow.ConditionResult{{Ref: "inputs.x", Test: "present", Match: match}}}
}

func TestConditionClaimsRollbackReopenAndRace(t *testing.T) {
	ctx := t.Context()
	steps := []workflow.Step{{ID: "first", Type: workflow.Command, Executable: "true", When: []workflow.Condition{{Ref: "inputs.x", Test: "present"}}}, {ID: "last", Type: workflow.Command, Executable: "true"}}
	s, path := conditionFixture(t, steps)
	key := executor.AttemptKey{RunID: "run", StepID: "first", AttemptID: "a"}
	before, err := s.LoadCheckpoint(ctx, "run")
	requireOK(t, err)
	if !errors.Is(s.BeginAttempt(ctx, key), ErrStale) || !errors.Is(s.FinishPending(ctx, "run", "first", Skipped), ErrStale) {
		t.Fatal("legacy claim bypassed condition")
	}
	_, err = s.db.Exec(`CREATE TRIGGER stop_condition BEFORE INSERT ON run_events WHEN NEW.step_id='first' BEGIN SELECT RAISE(ABORT,'rollback'); END`)
	requireOK(t, err)
	if s.BeginConditionalAttempt(ctx, key, before.LastSequence, conditionDecision(ConditionRun, true)) == nil {
		t.Fatal("claim survived rollback")
	}
	after, err := s.LoadCheckpoint(ctx, "run")
	requireOK(t, err)
	if !reflect.DeepEqual(before, after) {
		t.Fatalf("partial claim: %+v", after)
	}
	_, err = s.db.Exec("DROP TRIGGER stop_condition")
	requireOK(t, err)
	if !errors.Is(s.BeginConditionalAttempt(ctx, key, before.LastSequence+1, conditionDecision(ConditionRun, true)), ErrStale) {
		t.Fatal("accepted stale sequence")
	}
	done := make(chan error, 2)
	for range 2 {
		go func() {
			done <- s.BeginConditionalAttempt(ctx, key, before.LastSequence, conditionDecision(ConditionRun, true))
		}()
	}
	first, second := <-done, <-done
	if !((first == nil && errors.Is(second, ErrStale)) || (second == nil && errors.Is(first, ErrStale))) {
		t.Fatalf("concurrent claims: %v %v", first, second)
	}
	requireOK(t, s.Close())
	s = openTestStore(t, path)
	after, err = s.LoadCheckpoint(ctx, "run")
	requireOK(t, err)
	if after.Steps[0].Status != Running || !reflect.DeepEqual(after.Conditions["first"], conditionDecision(ConditionRun, true)) {
		t.Fatalf("missing durable decision: %+v", after)
	}
}

func TestConditionSkipLinkedPrefix(t *testing.T) {
	ctx := t.Context()
	s, path := conditionFixture(t, []workflow.Step{{ID: "first", Type: workflow.Command, Executable: "true", When: []workflow.Condition{{Ref: "inputs.x", Test: "present"}}}, {ID: "last", Type: workflow.Command, Executable: "true"}})
	c, err := s.LoadCheckpoint(ctx, "run")
	requireOK(t, err)
	bad := conditionDecision(ConditionOwnFalse, true)
	if !errors.Is(s.FinishConditionalPending(ctx, "run", "first", Skipped, c.LastSequence, bad), ErrStale) {
		t.Fatal("accepted true skip")
	}
	requireOK(t, s.FinishConditionalPending(ctx, "run", "first", Skipped, c.LastSequence, conditionDecision(ConditionOwnFalse, false)))
	key := executor.AttemptKey{RunID: "run", StepID: "last", AttemptID: "a"}
	requireOK(t, s.BeginAttempt(ctx, key))
	requireOK(t, s.FinishAttempt(ctx, key, Completed, nil, nil))
	c, err = s.LoadCheckpoint(ctx, "run")
	requireOK(t, err)
	_, err = s.db.Exec(`CREATE TRIGGER stop_link_decision BEFORE INSERT ON condition_decisions WHEN NEW.run_id='child' BEGIN SELECT RAISE(ABORT,'rollback'); END`)
	requireOK(t, err)
	if s.LinkRun(ctx, RerunRequest{ParentID: "run", RunID: "child", StepID: "last", Sequence: c.LastSequence}) == nil {
		t.Fatal("partial linked run committed")
	}
	if _, err := s.LoadCheckpoint(ctx, "child"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("linked rollback: %v", err)
	}
	_, err = s.db.Exec("DROP TRIGGER stop_link_decision")
	requireOK(t, err)
	requireOK(t, s.LinkRun(ctx, RerunRequest{ParentID: "run", RunID: "child", StepID: "last", Sequence: c.LastSequence}))
	requireOK(t, s.Close())
	s = openTestStore(t, path)
	child, err := s.LoadCheckpoint(ctx, "child")
	requireOK(t, err)
	if child.NextStep != 1 || child.Steps[0].Status != Skipped || !reflect.DeepEqual(child.Conditions["first"], conditionDecision(ConditionOwnFalse, false)) {
		t.Fatalf("bad linked proof: %+v", child)
	}
}

func TestConditionGateTargetFalse(t *testing.T) {
	ctx := t.Context()
	s, _ := conditionFixture(t, []workflow.Step{{ID: "gate", Type: workflow.Approval, Action: "review", Target: "target"}, {ID: "target", Type: workflow.Command, Executable: "true", When: []workflow.Condition{{Ref: "inputs.x", Test: "present"}}}})
	c, err := s.LoadCheckpoint(ctx, "run")
	requireOK(t, err)
	requireOK(t, s.FinishConditionalPending(ctx, "run", "gate", Skipped, c.LastSequence, conditionDecision(ConditionTargetFalse, false)))
	c, err = s.LoadCheckpoint(ctx, "run")
	requireOK(t, err)
	if c.Conditions["gate"].Outcome != ConditionTargetFalse || c.NextStep != 1 {
		t.Fatal(c)
	}
	if !errors.Is(s.BeginAttempt(ctx, executor.AttemptKey{RunID: "run", StepID: "target", AttemptID: "a"}), ErrStale) {
		t.Fatal("unproved target accepted")
	}
}

func TestConditionPauseCancelAndGateProof(t *testing.T) {
	ctx := t.Context()
	steps := []workflow.Step{{ID: "gate", Type: workflow.Approval, Action: "review", Target: "target", When: []workflow.Condition{{Ref: "inputs.x", Test: "present"}}}, {ID: "target", Type: workflow.Command, Executable: "true"}}
	s, _ := conditionFixture(t, steps)
	c, err := s.LoadCheckpoint(ctx, "run")
	requireOK(t, err)
	requireOK(t, s.RequestControl(ctx, "run", PauseRequested, true))
	err = s.FinishConditionalPending(ctx, "run", "gate", Skipped, c.LastSequence, conditionDecision(ConditionOwnFalse, false))
	if !errors.Is(err, ErrPaused) {
		t.Fatalf("pause: %v", err)
	}
	c, err = s.LoadCheckpoint(ctx, "run")
	requireOK(t, err)
	if c.Status != Paused || len(c.Conditions) != 0 || c.NextStep != 0 {
		t.Fatal(c)
	}
	requireOK(t, s.ResumeRun(ctx, "run", c.LastSequence))
	c, err = s.LoadCheckpoint(ctx, "run")
	requireOK(t, err)
	requireOK(t, s.RequestControl(ctx, "run", CancelRequested, true))
	err = s.FinishConditionalPending(ctx, "run", "gate", Skipped, c.LastSequence, conditionDecision(ConditionOwnFalse, false))
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel: %v", err)
	}
	c, err = s.LoadCheckpoint(ctx, "run")
	requireOK(t, err)
	if c.Status != Cancelled || len(c.Conditions) != 0 || c.NextStep != 0 {
		t.Fatal(c)
	}
}

func TestTargetProofRejectsInterveningProducer(t *testing.T) {
	d := workflow.Definition{Version: 1, Name: "test", Steps: []workflow.Step{
		{ID: "gate", Type: workflow.Approval, Action: "review", Target: "target"},
		{ID: "producer", Type: workflow.Command, Executable: "true", Outputs: map[string]workflow.Output{"out": {Source: workflow.Stdout, Filename: "out"}}},
		{ID: "target", Type: workflow.Command, Executable: "true", When: []workflow.Condition{{Ref: "steps.producer.outputs.out.content", Test: "present"}}},
	}}
	requireOK(t, d.Validate())
	decision := ConditionDecision{Outcome: ConditionTargetFalse, Results: []workflow.ConditionResult{{Ref: "steps.producer.outputs.out.content", Test: "present"}}}
	if !errors.Is(validateDecision(d, 0, decision, Skipped), ErrStale) {
		t.Fatal("accepted future producer")
	}
}

func TestConditionMigrationPreservesLegacy(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "legacy.db")
	db, err := sql.Open("sqlite", path)
	requireOK(t, err)
	requireOK(t, migrate(ctx, db, migrations[:8])) // Before condition decisions.
	_, err = db.Exec(`UPDATE settings SET max_concurrent_runs=7`)
	requireOK(t, err)
	requireOK(t, db.Close())
	s := openTestStore(t, path)
	settings, err := s.LoadSettings(ctx)
	requireOK(t, err)
	if settings.MaxConcurrentRuns != 7 {
		t.Fatal(settings)
	}
}

func TestConditionMigrationPreservesCheckpoint(t *testing.T) {
	ctx := t.Context()
	s, path, key, _ := runFixture(t)
	_, err := s.StartRun(ctx, key.RunID)
	requireOK(t, err)
	requireOK(t, s.BeginAttempt(ctx, key))
	before, err := s.LoadCheckpoint(ctx, key.RunID)
	requireOK(t, err)
	requireOK(t, s.Close())
	db, err := sql.Open("sqlite", path)
	requireOK(t, err)
	_, err = db.Exec(dropLimitColumns + `DROP TABLE condition_decisions; PRAGMA user_version=8`)
	requireOK(t, err)
	requireOK(t, db.Close())
	s = openTestStore(t, path)
	after, err := s.LoadCheckpoint(ctx, key.RunID)
	requireOK(t, err)
	if !reflect.DeepEqual(before, after) {
		t.Fatalf("legacy checkpoint changed: %+v", after)
	}
}

func TestLinkedSkipRequiresProof(t *testing.T) {
	ctx := t.Context()
	s, _ := conditionFixture(t, []workflow.Step{{ID: "first", Type: workflow.Command, Executable: "true", When: []workflow.Condition{{Ref: "inputs.x", Test: "present"}}}, {ID: "last", Type: workflow.Command, Executable: "true"}})
	c, err := s.LoadCheckpoint(ctx, "run")
	requireOK(t, err)
	requireOK(t, s.FinishConditionalPending(ctx, "run", "first", Skipped, c.LastSequence, conditionDecision(ConditionOwnFalse, false)))
	key := executor.AttemptKey{RunID: "run", StepID: "last", AttemptID: "a"}
	requireOK(t, s.BeginAttempt(ctx, key))
	requireOK(t, s.FinishAttempt(ctx, key, Completed, nil, nil))
	c, err = s.LoadCheckpoint(ctx, "run")
	requireOK(t, err)
	_, err = s.db.Exec(`DELETE FROM condition_decisions WHERE run_id='run' AND step_id='first'`)
	requireOK(t, err)
	if !errors.Is(s.LinkRun(ctx, RerunRequest{ParentID: "run", RunID: "child", StepID: "last", Sequence: c.LastSequence}), ErrStale) {
		t.Fatal("linked skip without proof")
	}
}

func TestConditionRecordOmitsComparedValues(t *testing.T) {
	ctx := t.Context()
	secret := "synthetic-compared-value"
	s, _ := conditionFixture(t, []workflow.Step{{ID: "first", Type: workflow.Command, Executable: "true", When: []workflow.Condition{{Ref: "inputs.x", Test: "equals", Value: &secret}}}})
	c, err := s.LoadCheckpoint(ctx, "run")
	requireOK(t, err)
	decision := ConditionDecision{Outcome: ConditionOwnFalse, Results: []workflow.ConditionResult{{Ref: "inputs.x", Test: "equals"}}}
	requireOK(t, s.FinishConditionalPending(ctx, "run", "first", Skipped, c.LastSequence, decision))
	var data []byte
	requireOK(t, s.db.QueryRowContext(ctx, `SELECT results FROM condition_decisions WHERE run_id='run' AND step_id='first'`).Scan(&data))
	if strings.Contains(string(data), secret) || strings.Contains(string(data), "Value") {
		t.Fatalf("condition record contains value: %s", data)
	}
}

func TestRetryReusesDecision(t *testing.T) {
	ctx := t.Context()
	s, _ := conditionFixture(t, []workflow.Step{{ID: "first", Type: workflow.Command, Executable: "true", When: []workflow.Condition{{Ref: "inputs.x", Test: "present"}}}})
	c, err := s.LoadCheckpoint(ctx, "run")
	requireOK(t, err)
	key := executor.AttemptKey{RunID: "run", StepID: "first", AttemptID: "a"}
	requireOK(t, s.BeginConditionalAttempt(ctx, key, c.LastSequence, conditionDecision(ConditionRun, true)))
	requireOK(t, s.FinishAttempt(ctx, key, Failed, nil, nil))
	c, err = s.LoadCheckpoint(ctx, "run")
	requireOK(t, err)
	requireOK(t, s.PrepareRetry(ctx, "run", "first", c.LastSequence))
	c, err = s.LoadCheckpoint(ctx, "run")
	requireOK(t, err)
	requireOK(t, s.ResumeRun(ctx, "run", c.LastSequence))
	c, err = s.LoadCheckpoint(ctx, "run")
	requireOK(t, err)
	if !errors.Is(s.FinishConditionalPending(ctx, "run", "first", Skipped, c.LastSequence, conditionDecision(ConditionOwnFalse, false)), ErrStale) {
		t.Fatal("conflicting decision accepted")
	}
	key.AttemptID = "b"
	requireOK(t, s.BeginConditionalAttempt(ctx, key, c.LastSequence, c.Conditions["first"]))
}

func TestConditionEvidenceTampering(t *testing.T) {
	for _, tc := range []struct {
		name, query string
		args        []any
	}{
		{"results", `UPDATE condition_decisions SET results=?`, []any{[]byte(`[{"Ref":"inputs.x","Test":"present","Match":true}]`)}},
		{"sequence", `UPDATE condition_decisions SET event_sequence=1`, nil},
		{"digest", `UPDATE condition_decisions SET digest=?`, []any{make([]byte, 32)}},
		{"outcome", `UPDATE condition_decisions SET outcome='target_false'`, nil},
		{"event status", `UPDATE run_events SET status='completed' WHERE step_id='first'`, nil},
		{"source", `UPDATE condition_decisions SET source_run='other'`, nil},
		{"status", `UPDATE step_runs SET status='completed' WHERE step_id='first'`, nil},
		{"misplaced", `UPDATE condition_decisions SET step_id='last'`, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, _ := conditionFixture(t, []workflow.Step{{ID: "first", Type: workflow.Command, Executable: "true", When: []workflow.Condition{{Ref: "inputs.x", Test: "present"}}}, {ID: "last", Type: workflow.Command, Executable: "true"}})
			c, err := s.LoadCheckpoint(t.Context(), "run")
			requireOK(t, err)
			requireOK(t, s.FinishConditionalPending(t.Context(), "run", "first", Skipped, c.LastSequence, conditionDecision(ConditionOwnFalse, false)))
			_, err = s.db.Exec(tc.query, tc.args...)
			requireOK(t, err)
			if _, err := s.LoadCheckpoint(t.Context(), "run"); !errors.Is(err, ErrStale) {
				t.Fatalf("tamper accepted: %v", err)
			}
		})
	}
}

func TestGateEvidenceRequiredAndPendingApproval(t *testing.T) {
	ctx := t.Context()
	steps := []workflow.Step{{ID: "gate", Type: workflow.Approval, Action: "review", Target: "target", When: []workflow.Condition{{Ref: "inputs.x", Test: "present"}}}, {ID: "target", Type: workflow.Command, Executable: "true"}}
	s, _ := conditionFixture(t, steps)
	c, err := s.LoadCheckpoint(ctx, "run")
	requireOK(t, err)
	requireOK(t, s.FinishConditionalPending(ctx, "run", "gate", AwaitingApproval, c.LastSequence, conditionDecision(ConditionRun, true)))
	c, err = s.LoadCheckpoint(ctx, "run")
	requireOK(t, err)
	if c.Status != AwaitingApproval || c.Conditions["gate"].Outcome != ConditionRun {
		t.Fatal(c)
	}
	s2, _ := conditionFixture(t, steps)
	c, err = s2.LoadCheckpoint(ctx, "run")
	requireOK(t, err)
	requireOK(t, s2.FinishConditionalPending(ctx, "run", "gate", Skipped, c.LastSequence, conditionDecision(ConditionOwnFalse, false)))
	_, err = s2.db.Exec(`DELETE FROM condition_decisions WHERE run_id='run' AND step_id='gate'`)
	requireOK(t, err)
	if _, err := s2.LoadCheckpoint(ctx, "run"); !errors.Is(err, ErrStale) {
		t.Fatalf("missing proof accepted: %v", err)
	}
}

func TestDecisionRejectsChangedDefinitionSameVersion(t *testing.T) {
	ctx := t.Context()
	value := "original"
	steps := []workflow.Step{{ID: "gate", Type: workflow.Approval, Action: "review", Target: "target", When: []workflow.Condition{{Ref: "inputs.x", Test: "equals", Value: &value}}}, {ID: "target", Type: workflow.Command, Executable: "true"}}
	s, _ := conditionFixture(t, steps)
	c, err := s.LoadCheckpoint(ctx, "run")
	requireOK(t, err)
	decision := ConditionDecision{Outcome: ConditionRun, Results: []workflow.ConditionResult{{Ref: "inputs.x", Test: "equals", Match: true}}}
	requireOK(t, s.FinishConditionalPending(ctx, "run", "gate", AwaitingApproval, c.LastSequence, decision))
	value = "replacement"
	d := workflow.Definition{Version: 1, Name: "condition", Inputs: map[string]workflow.Input{"x": {Type: "string"}}, Steps: steps}
	data, err := workflow.Marshal(d)
	requireOK(t, err)
	_, err = s.db.Exec(`UPDATE workflow_versions SET definition_yaml=? WHERE id='v'`, data)
	requireOK(t, err)
	if _, err := s.LoadCheckpoint(ctx, "run"); !errors.Is(err, ErrStale) {
		t.Fatalf("changed definition accepted: %v", err)
	}
}

func TestConditionSecondGenerationProvenance(t *testing.T) {
	ctx := t.Context()
	s, _ := conditionFixture(t, []workflow.Step{{ID: "first", Type: workflow.Command, Executable: "true", When: []workflow.Condition{{Ref: "inputs.x", Test: "present"}}}, {ID: "last", Type: workflow.Command, Executable: "true"}})
	c, err := s.LoadCheckpoint(ctx, "run")
	requireOK(t, err)
	requireOK(t, s.FinishConditionalPending(ctx, "run", "first", Skipped, c.LastSequence, conditionDecision(ConditionOwnFalse, false)))
	key := executor.AttemptKey{RunID: "run", StepID: "last", AttemptID: "a"}
	requireOK(t, s.BeginAttempt(ctx, key))
	requireOK(t, s.FinishAttempt(ctx, key, Completed, nil, nil))
	c, err = s.LoadCheckpoint(ctx, "run")
	requireOK(t, err)
	requireOK(t, s.LinkRun(ctx, RerunRequest{ParentID: "run", RunID: "child", StepID: "last", Sequence: c.LastSequence}))
	c, err = s.LoadCheckpoint(ctx, "child")
	requireOK(t, err)
	requireOK(t, s.ResumeRun(ctx, "child", c.LastSequence))
	key.RunID, key.AttemptID = "child", "b"
	requireOK(t, s.BeginAttempt(ctx, key))
	requireOK(t, s.FinishAttempt(ctx, key, Completed, nil, nil))
	c, err = s.LoadCheckpoint(ctx, "child")
	requireOK(t, err)
	requireOK(t, s.LinkRun(ctx, RerunRequest{ParentID: "child", RunID: "grandchild", StepID: "last", Sequence: c.LastSequence}))
	c, err = s.LoadCheckpoint(ctx, "grandchild")
	requireOK(t, err)
	if c.Conditions["first"].Outcome != ConditionOwnFalse {
		t.Fatal(c)
	}
	var source string
	requireOK(t, s.db.QueryRowContext(ctx, `SELECT source_run FROM condition_decisions WHERE run_id='grandchild'`).Scan(&source))
	if source != "child" {
		t.Fatalf("source %q", source)
	}
	_, err = s.db.Exec(`UPDATE condition_decisions SET digest=? WHERE run_id='run'`, make([]byte, 32))
	requireOK(t, err)
	if _, err = s.LoadCheckpoint(ctx, "grandchild"); err != nil {
		t.Fatalf("child depends on parent row: %v", err)
	}
}

func TestStaticAndManualSkipsRemainDistinct(t *testing.T) {
	ctx := t.Context()
	s, _ := conditionFixture(t, []workflow.Step{{ID: "disabled", Type: workflow.Command, Executable: "true", Disabled: true}, {ID: "first", Type: workflow.Command, Executable: "true", When: []workflow.Condition{{Ref: "inputs.x", Test: "present"}}}})
	requireOK(t, s.FinishPending(ctx, "run", "disabled", Skipped))
	c, err := s.LoadCheckpoint(ctx, "run")
	requireOK(t, err)
	if len(c.Conditions) != 0 {
		t.Fatal(c)
	}
	key := executor.AttemptKey{RunID: "run", StepID: "first", AttemptID: "a"}
	requireOK(t, s.BeginConditionalAttempt(ctx, key, c.LastSequence, conditionDecision(ConditionRun, true)))
	requireOK(t, s.FinishAttempt(ctx, key, Failed, nil, nil))
	c, err = s.LoadCheckpoint(ctx, "run")
	requireOK(t, err)
	requireOK(t, s.SkipStep(ctx, "run", "first", c.LastSequence, func(string, string) bool { return true }))
	c, err = s.LoadCheckpoint(ctx, "run")
	requireOK(t, err)
	if c.Steps[1].Status != Skipped || c.Conditions["first"].Outcome != ConditionRun {
		t.Fatal(c)
	}
}

func TestConditionDecisionRollsBackWithCursor(t *testing.T) {
	ctx := t.Context()
	s, _ := conditionFixture(t, []workflow.Step{{ID: "first", Type: workflow.Command, Executable: "true", When: []workflow.Condition{{Ref: "inputs.x", Test: "present"}}}, {ID: "last", Type: workflow.Command, Executable: "true"}})
	before, err := s.LoadCheckpoint(ctx, "run")
	requireOK(t, err)
	_, err = s.db.Exec(`CREATE TRIGGER stop_condition_cursor AFTER UPDATE OF next_step ON workflow_runs BEGIN SELECT RAISE(ABORT,'rollback'); END`)
	requireOK(t, err)
	if s.FinishConditionalPending(ctx, "run", "first", Skipped, before.LastSequence, conditionDecision(ConditionOwnFalse, false)) == nil {
		t.Fatal("expected rollback")
	}
	after, err := s.LoadCheckpoint(ctx, "run")
	requireOK(t, err)
	if !reflect.DeepEqual(before, after) {
		t.Fatalf("partial decision committed: %+v", after)
	}
}
