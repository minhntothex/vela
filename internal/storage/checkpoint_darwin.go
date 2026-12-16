package storage

import (
	"context"
	"database/sql"

	"github.com/minhntothex/vela/internal/artifacts"
	"github.com/minhntothex/vela/internal/executor"
)

// NextStep is the zero-based first unfinished step. LastSequence is the
// inclusive cursor for this consistent view of committed state.
type Checkpoint struct {
	Run
	NextStep     int
	LastSequence int64
	Artifacts    []artifacts.Metadata
}

// LoadCheckpoint only reads state. It neither dispatches nor repairs attempts.
func (s *Store) LoadCheckpoint(ctx context.Context, id string) (Checkpoint, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Checkpoint{}, err
	}
	defer tx.Rollback()
	var c Checkpoint
	err = tx.QueryRowContext(ctx, `SELECT r.run_id,s.workflow_version_id,r.status,r.next_step,r.last_sequence
 FROM workflow_runs r JOIN run_snapshots s USING(run_id) WHERE r.run_id=?`, id).Scan(&c.ID, &c.WorkflowVersionID, &c.Status, &c.NextStep, &c.LastSequence)
	if err != nil {
		return Checkpoint{}, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT s.step_id,s.status,COALESCE(a.attempt_id,''),COALESCE(a.status,''),COALESCE(a.reason,'')
 FROM step_runs s LEFT JOIN step_attempts a USING(run_id,step_id)
 WHERE s.run_id=? ORDER BY s.position,a.rowid`, id)
	if err != nil {
		return Checkpoint{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var step StepRun
		var a Attempt
		if err := rows.Scan(&step.StepID, &step.Status, &a.ID, &a.Status, &a.Reason); err != nil {
			return Checkpoint{}, err
		}
		if len(c.Steps) == 0 || c.Steps[len(c.Steps)-1].StepID != step.StepID {
			c.Steps = append(c.Steps, step)
		}
		if a.ID != "" {
			current := &c.Steps[len(c.Steps)-1]
			current.Attempts = append(current.Attempts, a)
		}
	}
	if err := rows.Err(); err != nil {
		return Checkpoint{}, err
	}
	c.Artifacts, err = readArtifacts(ctx, tx, id)
	if err != nil {
		return Checkpoint{}, err
	}
	return c, nil
}

func readArtifacts(ctx context.Context, tx *sql.Tx, id string) ([]artifacts.Metadata, error) {
	rows, err := tx.QueryContext(ctx, `SELECT step_id,attempt_id,name,source,filename,size,sha256
 FROM artifacts WHERE run_id=? ORDER BY step_id,attempt_id,name`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var all []artifacts.Metadata
	for rows.Next() {
		var m artifacts.Metadata
		var digest []byte
		m.Key.RunID = id
		if err := rows.Scan(&m.Key.StepID, &m.Key.AttemptID, &m.Name, &m.Source, &m.Filename, &m.Size, &digest); err != nil {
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
