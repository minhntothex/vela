package storage

import (
	"database/sql"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/minhntothex/vela/internal/executor"
	"github.com/minhntothex/vela/internal/workflow"
)

// detailDecisions maps each step to its serialized decision, or "" without one.
func detailDecisions(t *testing.T, s *Store, runID string) map[string]string {
	t.Helper()
	detail, err := s.LoadRunDetail(t.Context(), runID)
	requireOK(t, err)
	got := map[string]string{}
	for _, step := range detail.Steps {
		got[step.StepID] = ""
		if step.ConditionDecision != nil {
			data, err := json.Marshal(step.ConditionDecision)
			requireOK(t, err)
			got[step.StepID] = string(data)
		}
	}
	return got
}

func wantDecisions(t *testing.T, s *Store, runID string, want map[string]string) {
	t.Helper()
	if got := detailDecisions(t, s, runID); !reflect.DeepEqual(got, want) {
		t.Fatalf("decisions for %s: %v, want %v", runID, got, want)
	}
}

const (
	detailRun         = `{"outcome":"run","results":[{"ref":"inputs.x","test":"present","match":true}]}`
	detailOwnFalse    = `{"outcome":"own_false","results":[{"ref":"inputs.x","test":"present","match":false}]}`
	detailTargetFalse = `{"outcome":"target_false","results":[{"ref":"inputs.x","test":"present","match":false}]}`
)

func conditionalStep(id string) workflow.Step {
	return workflow.Step{ID: id, Type: workflow.Command, Executable: "true", When: []workflow.Condition{{Ref: "inputs.x", Test: "present"}}}
}

func TestRunDetailConditionOutcomes(t *testing.T) {
	ctx := t.Context()
	s, _ := conditionFixture(t, []workflow.Step{
		{ID: "off", Type: workflow.Command, Executable: "true", Disabled: true},
		conditionalStep("no"),
		conditionalStep("yes"),
		{ID: "gate", Type: workflow.Approval, Action: "review", Target: "target"},
		conditionalStep("target"),
		{ID: "last", Type: workflow.Command, Executable: "true"},
	})
	sequence := func() int64 {
		c, err := s.LoadCheckpoint(ctx, "run")
		requireOK(t, err)
		return c.LastSequence
	}
	finish := func(step string) {
		key := executor.AttemptKey{RunID: "run", StepID: step, AttemptID: step}
		requireOK(t, s.FinishAttempt(ctx, key, Completed, nil, nil))
	}
	requireOK(t, s.FinishPending(ctx, "run", "off", Skipped))
	requireOK(t, s.FinishConditionalPending(ctx, "run", "no", Skipped, sequence(), conditionDecision(ConditionOwnFalse, false)))
	requireOK(t, s.BeginConditionalAttempt(ctx, executor.AttemptKey{RunID: "run", StepID: "yes", AttemptID: "yes"}, sequence(), conditionDecision(ConditionRun, true)))
	finish("yes")
	requireOK(t, s.FinishConditionalPending(ctx, "run", "gate", Skipped, sequence(), conditionDecision(ConditionTargetFalse, false)))
	requireOK(t, s.FinishConditionalPending(ctx, "run", "target", Skipped, sequence(), conditionDecision(ConditionOwnFalse, false)))
	requireOK(t, s.BeginAttempt(ctx, executor.AttemptKey{RunID: "run", StepID: "last", AttemptID: "last"}))
	finish("last")
	wantDecisions(t, s, "run", map[string]string{"off": "", "no": detailOwnFalse, "yes": detailRun, "gate": detailTargetFalse, "target": detailOwnFalse, "last": ""})
}

// A rerun never crosses an approval, so only own_false and run are copied.
func TestRunDetailConditionLinkedCopy(t *testing.T) {
	ctx := t.Context()
	s, _ := conditionFixture(t, []workflow.Step{conditionalStep("no"), conditionalStep("yes"), {ID: "last", Type: workflow.Command, Executable: "true"}})
	sequence := func() int64 {
		c, err := s.LoadCheckpoint(ctx, "run")
		requireOK(t, err)
		return c.LastSequence
	}
	requireOK(t, s.FinishConditionalPending(ctx, "run", "no", Skipped, sequence(), conditionDecision(ConditionOwnFalse, false)))
	yes := executor.AttemptKey{RunID: "run", StepID: "yes", AttemptID: "yes"}
	requireOK(t, s.BeginConditionalAttempt(ctx, yes, sequence(), conditionDecision(ConditionRun, true)))
	requireOK(t, s.FinishAttempt(ctx, yes, Completed, nil, nil))
	last := executor.AttemptKey{RunID: "run", StepID: "last", AttemptID: "last"}
	requireOK(t, s.BeginAttempt(ctx, last))
	requireOK(t, s.FinishAttempt(ctx, last, Completed, nil, nil))
	requireOK(t, s.LinkRun(ctx, RerunRequest{ParentID: "run", RunID: "child", StepID: "last", Sequence: sequence()}))
	wantDecisions(t, s, "child", map[string]string{"no": detailOwnFalse, "yes": detailRun, "last": ""})
}

func TestRunDetailConditionRetryAndManualSkip(t *testing.T) {
	ctx := t.Context()
	s, _ := conditionFixture(t, []workflow.Step{conditionalStep("first"), {ID: "plain", Type: workflow.Command, Executable: "true"}})
	load := func() Checkpoint {
		c, err := s.LoadCheckpoint(ctx, "run")
		requireOK(t, err)
		return c
	}
	allow := func(string, string) bool { return true }
	key := executor.AttemptKey{RunID: "run", StepID: "first", AttemptID: "a"}
	requireOK(t, s.BeginConditionalAttempt(ctx, key, load().LastSequence, conditionDecision(ConditionRun, true)))
	requireOK(t, s.FinishAttempt(ctx, key, Failed, nil, nil))
	requireOK(t, s.PrepareRetry(ctx, "run", "first", load().LastSequence))
	wantDecisions(t, s, "run", map[string]string{"first": detailRun, "plain": ""})

	// A manual skip after the condition matched keeps the "run" outcome.
	requireOK(t, s.SkipStep(ctx, "run", "first", load().LastSequence, allow))
	wantDecisions(t, s, "run", map[string]string{"first": detailRun, "plain": ""})

	requireOK(t, s.ResumeRun(ctx, "run", load().LastSequence))
	key = executor.AttemptKey{RunID: "run", StepID: "plain", AttemptID: "b"}
	requireOK(t, s.BeginAttempt(ctx, key))
	requireOK(t, s.FinishAttempt(ctx, key, Failed, nil, nil))
	requireOK(t, s.SkipStep(ctx, "run", "plain", load().LastSequence, allow))
	detail, err := s.LoadRunDetail(ctx, "run")
	requireOK(t, err)
	if detail.Steps[1].Status != Skipped || detail.Steps[1].ConditionDecision != nil {
		t.Fatalf("manual skip: %+v", detail.Steps[1])
	}
}

func TestRunDetailOmitsComparedValues(t *testing.T) {
	const secret = "zq-distinctive-compared-literal"
	value := secret
	s, _ := conditionFixture(t, []workflow.Step{
		{ID: "first", Type: workflow.Command, Executable: "true", When: []workflow.Condition{{Ref: "inputs.x", Test: "equals", Value: &value}}},
		{ID: "last", Type: workflow.Command, Executable: "true"},
	})
	c, err := s.LoadCheckpoint(t.Context(), "run")
	requireOK(t, err)
	requireOK(t, s.FinishConditionalPending(t.Context(), "run", "first", Skipped, c.LastSequence, ConditionDecision{
		Outcome: ConditionOwnFalse, Results: []workflow.ConditionResult{{Ref: "inputs.x", Test: "equals"}},
	}))
	detail, err := s.LoadRunDetail(t.Context(), "run")
	requireOK(t, err)
	data, err := json.Marshal(detail)
	requireOK(t, err)
	if strings.Contains(string(data), secret) || !strings.Contains(string(data), `"conditionDecision":{"outcome":"own_false","results":[{"ref":"inputs.x","test":"equals","match":false}]}`) {
		t.Fatalf("detail: %s", data)
	}
}

func TestRunDetailUnchangedWithoutDecisions(t *testing.T) {
	ctx := t.Context()
	s, path, key, _ := runFixture(t)
	_, err := s.StartRun(ctx, key.RunID)
	requireOK(t, err)
	requireOK(t, s.BeginAttempt(ctx, key))
	before, err := s.LoadRunDetail(ctx, key.RunID)
	requireOK(t, err)
	requireOK(t, s.Close())
	db, err := sql.Open("sqlite", path)
	requireOK(t, err)
	_, err = db.Exec(dropLimitColumns + `DROP TABLE condition_decisions; PRAGMA user_version=8`)
	requireOK(t, err)
	requireOK(t, db.Close())
	s = openTestStore(t, path)
	after, err := s.LoadRunDetail(ctx, key.RunID)
	requireOK(t, err)
	data, err := json.Marshal(after)
	requireOK(t, err)
	if !reflect.DeepEqual(before, after) || strings.Contains(string(data), "conditionDecision") {
		t.Fatalf("legacy detail changed: %s", data)
	}
}

func TestRunDetailRejectsTamperedDecision(t *testing.T) {
	for name, query := range map[string]string{
		"results":      `UPDATE condition_decisions SET results=CAST('[{"Ref":"inputs.x","Test":"present","Match":true}]' AS BLOB)`,
		"sequence":     `UPDATE condition_decisions SET event_sequence=1`,
		"digest":       `UPDATE condition_decisions SET digest=zeroblob(32)`,
		"outcome":      `UPDATE condition_decisions SET outcome='target_false'`,
		"event status": `UPDATE run_events SET status='completed' WHERE step_id='first'`,
		"source":       `UPDATE condition_decisions SET source_run='other'`,
		"step status":  `UPDATE step_runs SET status='completed' WHERE step_id='first'`,
		"misplaced":    `UPDATE condition_decisions SET step_id='last'`,
	} {
		t.Run(name, func(t *testing.T) {
			s, _ := conditionFixture(t, []workflow.Step{conditionalStep("first"), {ID: "last", Type: workflow.Command, Executable: "true"}})
			c, err := s.LoadCheckpoint(t.Context(), "run")
			requireOK(t, err)
			requireOK(t, s.FinishConditionalPending(t.Context(), "run", "first", Skipped, c.LastSequence, conditionDecision(ConditionOwnFalse, false)))
			_, err = s.db.Exec(query)
			requireOK(t, err)
			if _, err := s.LoadRunDetail(t.Context(), "run"); !errors.Is(err, ErrStale) {
				t.Fatalf("tamper accepted: %v", err)
			}
		})
	}
}
