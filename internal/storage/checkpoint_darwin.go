package storage

import (
	"context"
	"database/sql"

	"github.com/minhntothex/vela/internal/artifacts"
	"github.com/minhntothex/vela/internal/executor"
	"github.com/minhntothex/vela/internal/workflow"
	"github.com/minhntothex/vela/internal/workspace"
)

// NextStep is the zero-based first unfinished step. LastSequence is the
// inclusive cursor for this consistent view of committed state.
type Checkpoint struct {
	Run
	NextStep     int
	LastSequence int64
	Artifacts    []artifacts.Metadata
	Reused       map[string]executor.AttemptKey
	Workspace    workspace.Fingerprint
	session      string
	Uncertain    bool
	Conditions   map[string]ConditionDecision
}

// LoadCheckpoint only reads state. It neither dispatches nor repairs attempts.
func (s *Store) LoadCheckpoint(ctx context.Context, id string) (Checkpoint, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return Checkpoint{}, err
	}
	defer tx.Rollback()
	var c Checkpoint
	var fingerprint []byte
	err = tx.QueryRowContext(ctx, `SELECT r.run_id,s.workflow_version_id,r.status,r.next_step,r.last_sequence,coalesce(r.parent_id,''),r.workspace_hash,r.session,EXISTS(SELECT 1 FROM step_attempts a WHERE a.run_id=r.run_id AND a.uncertain)
 FROM workflow_runs r JOIN run_snapshots s USING(run_id) WHERE r.run_id=?`, id).Scan(&c.ID, &c.WorkflowVersionID, &c.Status, &c.NextStep, &c.LastSequence, &c.ParentRunID, &fingerprint, &c.session, &c.Uncertain)
	copy(c.Workspace[:], fingerprint)
	if err != nil {
		return Checkpoint{}, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT s.step_id,s.status,s.kind,s.disabled,s.position,COALESCE(a.attempt_id,''),COALESCE(a.status,''),COALESCE(a.reason,'')
 FROM step_runs s LEFT JOIN step_attempts a USING(run_id,step_id)
 WHERE s.run_id=? ORDER BY s.position,a.rowid`, id)
	if err != nil {
		return Checkpoint{}, err
	}
	defer rows.Close()
	var kinds []workflow.StepType
	var disabled []bool
	var positions []int
	for rows.Next() {
		var step StepRun
		var a Attempt
		var kind workflow.StepType
		var isDisabled bool
		var position int
		if err := rows.Scan(&step.StepID, &step.Status, &kind, &isDisabled, &position, &a.ID, &a.Status, &a.Reason); err != nil {
			return Checkpoint{}, err
		}
		if len(c.Steps) == 0 || c.Steps[len(c.Steps)-1].StepID != step.StepID {
			c.Steps = append(c.Steps, step)
			kinds = append(kinds, kind)
			disabled = append(disabled, isDisabled)
			positions = append(positions, position)
		}
		if a.ID != "" {
			current := &c.Steps[len(c.Steps)-1]
			current.Attempts = append(current.Attempts, a)
		}
	}
	if err := rows.Err(); err != nil {
		return Checkpoint{}, err
	}
	if err := rows.Close(); err != nil {
		return Checkpoint{}, err
	}
	decisions, err := tx.QueryContext(ctx, `SELECT step_id FROM condition_decisions WHERE run_id=?`, id)
	if err != nil {
		return Checkpoint{}, err
	}
	defer decisions.Close()
	var decisionSteps []string
	for decisions.Next() {
		var step string
		if err := decisions.Scan(&step); err != nil {
			return Checkpoint{}, err
		}
		decisionSteps = append(decisionSteps, step)
	}
	if err := decisions.Err(); err != nil {
		return Checkpoint{}, err
	}
	if err := decisions.Close(); err != nil {
		return Checkpoint{}, err
	}
	d, err := conditionDefinition(ctx, tx, id)
	if err != nil {
		return Checkpoint{}, err
	}
	if len(d.Steps) != len(c.Steps) {
		return Checkpoint{}, ErrStale
	}
	for _, stepID := range decisionSteps {
		decision, _, err := readDecision(ctx, tx, id, stepID)
		if err != nil {
			return Checkpoint{}, err
		}
		index := -1
		for i, step := range d.Steps {
			if step.ID == stepID {
				index = i
				break
			}
		}
		if index < 0 || c.Steps[index].StepID != stepID {
			return Checkpoint{}, ErrStale
		}
		status := Skipped
		if decision.Outcome == ConditionRun {
			status = Running
			if d.Steps[index].Type == workflow.Approval {
				status = AwaitingApproval
			}
			current := c.Steps[index]
			switch current.Status {
			case Pending:
				if d.Steps[index].Type == workflow.Approval || len(current.Attempts) == 0 {
					return Checkpoint{}, ErrStale
				}
			case Skipped:
				if d.Steps[index].Type == workflow.Approval {
					return Checkpoint{}, ErrStale
				}
				var manual bool
				if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM run_events e JOIN condition_decisions d ON d.run_id=e.run_id AND d.step_id=e.step_id WHERE e.run_id=? AND e.step_id=? AND e.status='skipped' AND e.sequence>d.event_sequence)`, id, stepID).Scan(&manual); err != nil || !manual {
					return Checkpoint{}, ErrStale
				}
			case Running:
				if d.Steps[index].Type == workflow.Approval {
					return Checkpoint{}, ErrStale
				}
			case AwaitingApproval:
				if d.Steps[index].Type != workflow.Approval {
					return Checkpoint{}, ErrStale
				}
			case Completed, Failed, Cancelled, Interrupted:
			default:
				return Checkpoint{}, ErrStale
			}
		} else if c.Steps[index].Status != Skipped {
			return Checkpoint{}, ErrStale
		}
		if validateDecision(d, index, decision, status) != nil {
			return Checkpoint{}, ErrStale
		}
		if c.Conditions == nil {
			c.Conditions = make(map[string]ConditionDecision)
		}
		c.Conditions[stepID] = decision
	}
	for i, step := range d.Steps {
		if c.Steps[i].StepID != step.ID || kinds[i] != step.Type || disabled[i] != step.Disabled || positions[i] != i {
			return Checkpoint{}, ErrStale
		}
		status := c.Steps[i].Status
		_, hasDecision := c.Conditions[step.ID]
		if !hasDecision && ((step.Type == workflow.Approval && status == Skipped) || (!step.Disabled && len(step.When) > 0 && (status == Running || status == AwaitingApproval || status == Completed))) {
			return Checkpoint{}, ErrStale
		}
	}
	c.Reused, err = loadSources(ctx, tx, id)
	if err != nil {
		return Checkpoint{}, err
	}
	c.Artifacts, err = readArtifacts(ctx, tx, id)
	if err != nil {
		return Checkpoint{}, err
	}
	return c, nil
}

func readArtifacts(ctx context.Context, tx *sql.Tx, id string) ([]artifacts.Metadata, error) {
	rows, err := tx.QueryContext(ctx, `SELECT run_id,step_id,attempt_id,name,source,filename,size,sha256
 FROM artifacts WHERE run_id=?
 UNION ALL SELECT a.run_id,a.step_id,a.attempt_id,a.name,a.source,a.filename,a.size,a.sha256
 FROM reused_steps r JOIN artifacts a ON a.run_id=r.source_run AND a.step_id=r.step_id
 AND a.attempt_id=r.source_attempt WHERE r.run_id=? ORDER BY step_id,attempt_id,name`, id, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var all []artifacts.Metadata
	for rows.Next() {
		var m artifacts.Metadata
		var digest []byte
		if err := rows.Scan(&m.Key.RunID, &m.Key.StepID, &m.Key.AttemptID, &m.Name, &m.Source, &m.Filename, &m.Size, &digest); err != nil {
			return nil, err
		}
		copy(m.SHA256[:], digest)
		all = append(all, m)
	}
	return all, rows.Err()
}

// An empty StepID identifies a run transition. Attempt transitions carry
// the full key and also set the owning step's status.
type RunEvent struct {
	Sequence   int64
	Key        executor.AttemptKey
	Status     Status
	RecordedAt string
}

func (s *Store) EventsAfter(ctx context.Context, id string, after int64) ([]RunEvent, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT sequence,coalesce(step_id,''),coalesce(attempt_id,''),status,recorded_at
 FROM run_events WHERE run_id=? AND sequence>? ORDER BY sequence`, id, after)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var events []RunEvent
	for rows.Next() {
		var e RunEvent
		e.Key.RunID = id
		if err := rows.Scan(&e.Sequence, &e.Key.StepID, &e.Key.AttemptID, &e.Status, &e.RecordedAt); err != nil {
			return nil, err
		}
		events = append(events, e)
	}
	return events, rows.Err()
}
