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
	LimitReached bool
	AutoResumes  int
}

// LoadCheckpoint only reads state. It neither dispatches nor repairs attempts.
func (s *Store) LoadCheckpoint(ctx context.Context, id string) (Checkpoint, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return Checkpoint{}, err
	}
	defer tx.Rollback()
	c, _, err := loadCheckpoint(ctx, tx, id)
	return c, err
}

// loadCheckpoint also returns the steps that the checkpoint was checked against.
func loadCheckpoint(ctx context.Context, tx *sql.Tx, id string) (Checkpoint, runSteps, error) {
	var c Checkpoint
	var fingerprint []byte
	err := tx.QueryRowContext(ctx, `SELECT r.run_id,s.workflow_version_id,r.status,r.next_step,r.last_sequence,coalesce(r.parent_id,''),r.workspace_hash,r.session,r.auto_resumes,EXISTS(SELECT 1 FROM step_attempts a WHERE a.run_id=r.run_id AND a.uncertain)
 FROM workflow_runs r JOIN run_snapshots s USING(run_id) WHERE r.run_id=?`, id).Scan(&c.ID, &c.WorkflowVersionID, &c.Status, &c.NextStep, &c.LastSequence, &c.ParentRunID, &fingerprint, &c.session, &c.AutoResumes, &c.Uncertain)
	copy(c.Workspace[:], fingerprint)
	if err != nil {
		return Checkpoint{}, runSteps{}, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT s.step_id,s.status,s.kind,s.disabled,s.position,COALESCE(a.attempt_id,''),COALESCE(a.status,''),COALESCE(a.reason,''),COALESCE(a.limit_kind,'')
 FROM step_runs s LEFT JOIN step_attempts a USING(run_id,step_id)
 WHERE s.run_id=? ORDER BY s.position,a.rowid`, id)
	if err != nil {
		return Checkpoint{}, runSteps{}, err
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
		if err := rows.Scan(&step.StepID, &step.Status, &kind, &isDisabled, &position, &a.ID, &a.Status, &a.Reason, &a.UsageLimit); err != nil {
			return Checkpoint{}, runSteps{}, err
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
		return Checkpoint{}, runSteps{}, err
	}
	if err := rows.Close(); err != nil {
		return Checkpoint{}, runSteps{}, err
	}
	run, err := loadRunSteps(ctx, tx, id)
	if err != nil {
		return Checkpoint{}, runSteps{}, err
	}
	d := run.Version.Definition
	if len(d.Steps) != len(c.Steps) {
		return Checkpoint{}, runSteps{}, ErrStale
	}
	c.Conditions, err = loadConditions(ctx, tx, run, c.Steps)
	if err != nil {
		return Checkpoint{}, runSteps{}, err
	}
	for i, step := range d.Steps {
		if c.Steps[i].StepID != step.ID || kinds[i] != step.Type || disabled[i] != step.Disabled || positions[i] != i {
			return Checkpoint{}, runSteps{}, ErrStale
		}
		status := c.Steps[i].Status
		_, hasDecision := c.Conditions[step.ID]
		if !hasDecision && ((step.Type == workflow.Approval && status == Skipped) || (!step.Disabled && len(step.When) > 0 && (status == Running || status == AwaitingApproval || status == Completed))) {
			return Checkpoint{}, runSteps{}, ErrStale
		}
	}
	if err = checkLimits(ctx, tx, run, c.Conditions, c.Steps, c.Status, c.NextStep); err != nil {
		return Checkpoint{}, runSteps{}, err
	}
	c.Reused, err = loadSources(ctx, tx, id)
	if err != nil {
		return Checkpoint{}, runSteps{}, err
	}
	c.Artifacts, err = readArtifacts(ctx, tx, id)
	if err != nil {
		return Checkpoint{}, runSteps{}, err
	}
	if c.Status == Paused && c.NextStep >= 0 && c.NextStep < len(d.Steps) && d.Steps[c.NextStep].Type.LoopLimit() {
		c.LimitReached = limitReached(d, c, d.Steps[c.NextStep].ID)
	}
	return c, run, nil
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

// PreviousRunStatus reads the run transition immediately before sequence.
func (s *Store) PreviousRunStatus(ctx context.Context, id string, sequence int64) (Status, error) {
	var status Status
	err := s.db.QueryRowContext(ctx, `SELECT status FROM run_events WHERE run_id=? AND step_id IS NULL AND sequence<? ORDER BY sequence DESC LIMIT 1`, id, sequence).Scan(&status)
	return status, err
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
