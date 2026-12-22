package storage

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"

	"github.com/minhntothex/vela/internal/workflow"
)

type ConditionOutcome string

const (
	ConditionRun         ConditionOutcome = "run"
	ConditionOwnFalse    ConditionOutcome = "own_false"
	ConditionTargetFalse ConditionOutcome = "target_false"
)

// ConditionDecision contains references and outcomes, never compared values.
type ConditionDecision struct {
	Outcome ConditionOutcome
	Results []workflow.ConditionResult
}

func validateDecision(d workflow.Definition, index int, decision ConditionDecision, status Status) error {
	if index < 0 || index >= len(d.Steps) || d.Steps[index].Disabled {
		return ErrStale
	}
	step := d.Steps[index]
	conditions := step.When
	if decision.Outcome == ConditionTargetFalse {
		if step.Type != workflow.Approval || status != Skipped {
			return ErrStale
		}
		var target *workflow.Step
		for i := range d.Steps {
			if d.Steps[i].ID == step.Target {
				target = &d.Steps[i]
				break
			}
		}
		if target == nil {
			return ErrStale
		}
		conditions = target.When
		for _, result := range decision.Results {
			parts := strings.Split(result.Ref, ".")
			if len(parts) > 1 && parts[0] == "steps" {
				found := false
				for _, prior := range d.Steps[:index] {
					if prior.ID == parts[1] {
						found = true
						break
					}
				}
				if !found {
					return ErrStale
				}
			}
		}
	} else if decision.Outcome == ConditionOwnFalse {
		if status != Skipped {
			return ErrStale
		}
	} else if decision.Outcome == ConditionRun {
		if status != Running && status != AwaitingApproval {
			return ErrStale
		}
	} else {
		return ErrStale
	}
	if len(conditions) == 0 || len(decision.Results) == 0 || len(decision.Results) > len(conditions) {
		return ErrStale
	}
	for i, result := range decision.Results {
		if result.Ref != conditions[i].Ref || result.Test != conditions[i].Test || (!result.Match && i != len(decision.Results)-1) {
			return ErrStale
		}
	}
	last := decision.Results[len(decision.Results)-1]
	if decision.Outcome == ConditionRun {
		if !last.Match || len(decision.Results) != len(conditions) {
			return ErrStale
		}
	} else if last.Match {
		return ErrStale
	}
	return nil
}

type decisionBinding struct {
	RunID, StepID, VersionID string
	DefinitionDigest         [32]byte
	Sequence                 int64
	Outcome                  ConditionOutcome
	Results                  []byte
	SourceRun                string
	SourceDigest             []byte
}

func decisionDigest(b decisionBinding) ([]byte, error) {
	data, err := json.Marshal(b)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(data)
	return sum[:], nil
}

func readDecision(ctx context.Context, tx *sql.Tx, run runSteps, stepID string) (ConditionDecision, []byte, error) {
	runID := run.RunID
	b := decisionBinding{RunID: runID, StepID: stepID, VersionID: run.Version.ID, DefinitionDigest: run.digest}
	var digest []byte
	err := tx.QueryRowContext(ctx, `SELECT event_sequence,outcome,results,source_run,source_digest,digest FROM condition_decisions WHERE run_id=? AND step_id=?`, runID, stepID).
		Scan(&b.Sequence, &b.Outcome, &b.Results, &b.SourceRun, &b.SourceDigest, &digest)
	if err != nil {
		return ConditionDecision{}, nil, err
	}
	want, err := decisionDigest(b)
	if err != nil || !bytes.Equal(want, digest) {
		return ConditionDecision{}, nil, ErrStale
	}
	var eventStep, eventStatus, attempt, parent string
	var kind workflow.StepType
	err = tx.QueryRowContext(ctx, `SELECT coalesce(e.step_id,''),e.status,coalesce(e.attempt_id,''),coalesce(r.parent_id,''),s.kind FROM run_events e JOIN workflow_runs r ON r.run_id=e.run_id JOIN step_runs s ON s.run_id=e.run_id AND s.step_id=? WHERE e.run_id=? AND e.sequence=? AND e.sequence<=r.last_sequence`, stepID, runID, b.Sequence).Scan(&eventStep, &eventStatus, &attempt, &parent, &kind)
	if err != nil || eventStep != stepID {
		return ConditionDecision{}, nil, ErrStale
	}
	if b.SourceRun == "" {
		ran := eventStatus == string(Running) || eventStatus == string(AwaitingApproval)
		if kind.LoopLimit() {
			ran = eventStatus == string(Completed) // A limit record runs only by a continue.
		}
		if len(b.SourceDigest) != 0 || (b.Outcome == ConditionRun && !ran) || (b.Outcome != ConditionRun && eventStatus != string(Skipped)) {
			return ConditionDecision{}, nil, ErrStale
		}
	} else if b.SourceRun != parent || len(b.SourceDigest) != sha256.Size || (b.Outcome == ConditionRun && eventStatus != string(Completed)) || (b.Outcome != ConditionRun && eventStatus != string(Skipped)) {
		return ConditionDecision{}, nil, ErrStale
	}
	if (eventStatus == string(Running)) != (attempt != "") {
		return ConditionDecision{}, nil, ErrStale
	}
	if b.Outcome == ConditionRun && b.SourceRun == "" && ((kind == workflow.Approval) != (eventStatus == string(AwaitingApproval))) {
		return ConditionDecision{}, nil, ErrStale
	}
	var d ConditionDecision
	d.Outcome = b.Outcome
	if err := json.Unmarshal(b.Results, &d.Results); err != nil {
		return ConditionDecision{}, nil, ErrStale
	}
	return d, digest, nil
}

// loadConditions returns the run's decisions, or ErrStale when any of them
// cannot be proven against its event, the definition and the step state.
// A run without decisions returns nil.
func loadConditions(ctx context.Context, tx *sql.Tx, run runSteps, steps []StepRun) (map[string]ConditionDecision, error) {
	runID, d := run.RunID, run.Version.Definition
	rows, err := tx.QueryContext(ctx, `SELECT step_id FROM condition_decisions WHERE run_id=?`, runID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var decisionSteps []string
	for rows.Next() {
		var step string
		if err := rows.Scan(&step); err != nil {
			return nil, err
		}
		decisionSteps = append(decisionSteps, step)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	if len(decisionSteps) == 0 {
		return nil, nil
	}
	if len(d.Steps) != len(steps) {
		return nil, ErrStale
	}
	conditions := make(map[string]ConditionDecision, len(decisionSteps))
	for _, stepID := range decisionSteps {
		decision, _, err := readDecision(ctx, tx, run, stepID)
		if err != nil {
			return nil, err
		}
		index := -1
		for i, step := range d.Steps {
			if step.ID == stepID {
				index = i
				break
			}
		}
		if index < 0 || steps[index].StepID != stepID {
			return nil, ErrStale
		}
		status := Skipped
		if decision.Outcome == ConditionRun {
			status = Running
			if d.Steps[index].Type == workflow.Approval {
				status = AwaitingApproval
			}
			current := steps[index]
			switch current.Status {
			case Pending:
				if d.Steps[index].Type == workflow.Approval || len(current.Attempts) == 0 {
					return nil, ErrStale
				}
			case Skipped:
				if d.Steps[index].Type == workflow.Approval {
					return nil, ErrStale
				}
				var manual bool
				if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM run_events e JOIN condition_decisions d ON d.run_id=e.run_id AND d.step_id=e.step_id WHERE e.run_id=? AND e.step_id=? AND e.status='skipped' AND e.sequence>d.event_sequence)`, runID, stepID).Scan(&manual); err != nil || !manual {
					return nil, ErrStale
				}
			case Running:
				if d.Steps[index].Type == workflow.Approval {
					return nil, ErrStale
				}
			case AwaitingApproval:
				if d.Steps[index].Type != workflow.Approval {
					return nil, ErrStale
				}
			case Completed, Failed, Cancelled, Interrupted:
			default:
				return nil, ErrStale
			}
		} else if steps[index].Status != Skipped {
			return nil, ErrStale
		}
		if validateDecision(d, index, decision, status) != nil {
			return nil, ErrStale
		}
		conditions[stepID] = decision
	}
	return conditions, nil
}

// checkLimits refuses every state of a limit record except pending, skipped by
// its conditions, completed by a continue, and cancelled together with its run.
// A skipped record is the proof that a round ended the loop.
func checkLimits(ctx context.Context, tx *sql.Tx, run runSteps, conditions map[string]ConditionDecision, steps []StepRun, status Status, next int) error {
	if run.Frozen.Expansion == nil {
		return nil
	}
	d := run.Version.Definition
	if len(d.Steps) != len(steps) {
		return ErrStale
	}
	for i, step := range d.Steps {
		if !step.Type.LoopLimit() {
			continue
		}
		record := steps[i]
		decision, decided := conditions[step.ID]
		var ok bool
		events := 1 // The one event that reached the status.
		switch record.Status {
		case Pending:
			ok, events = !decided && i >= next, 0
		case Skipped:
			ok = decision.Outcome == ConditionOwnFalse && i < next
		case Completed:
			ok = decision.Outcome == ConditionRun && i < next
		case Cancelled:
			ok = !decided && i == next && status == Cancelled
		}
		if !ok || record.StepID != step.ID || len(record.Attempts) != 0 {
			return ErrStale
		}
		var all, matching int
		if err := tx.QueryRowContext(ctx, `SELECT count(*),coalesce(sum(status=?),0) FROM run_events WHERE run_id=? AND step_id=?`, record.Status, run.RunID, step.ID).Scan(&all, &matching); err != nil {
			return err
		}
		if all != events || matching != events {
			return ErrStale
		}
	}
	return nil
}

func writeDecision(ctx context.Context, tx *sql.Tx, run runSteps, stepID string, d ConditionDecision, sourceRun string, sourceDigest []byte) error {
	if sourceDigest == nil {
		sourceDigest = []byte{}
	}
	data, err := json.Marshal(d.Results)
	if err != nil {
		return err
	}
	prior, _, err := readDecision(ctx, tx, run, stepID)
	if err == nil {
		old, _ := json.Marshal(prior.Results)
		if prior.Outcome != d.Outcome || string(old) != string(data) || sourceRun != "" {
			return ErrStale
		}
		return nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	b := decisionBinding{RunID: run.RunID, StepID: stepID, VersionID: run.Version.ID, DefinitionDigest: run.digest, Outcome: d.Outcome, Results: data, SourceRun: sourceRun, SourceDigest: sourceDigest}
	if err = tx.QueryRowContext(ctx, `SELECT last_sequence FROM workflow_runs WHERE run_id=?`, run.RunID).Scan(&b.Sequence); err != nil {
		return err
	}
	digest, err := decisionDigest(b)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO condition_decisions(run_id,step_id,outcome,results,event_sequence,source_run,source_digest,digest) VALUES(?,?,?,?,?,?,?,?)`, run.RunID, stepID, d.Outcome, data, b.Sequence, sourceRun, sourceDigest, digest)
	return err
}
