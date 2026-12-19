package storage

import (
	"context"
	"database/sql"
	"errors"

	"github.com/minhntothex/vela/internal/executor"
)

// Reopened means this handle did not create the run. Never infer that
// processes from the previous session are gone just because SQLite reopened.
func (s *Store) Reopened(c Checkpoint) bool { return c.session != s.session }

func resetFailed(ctx context.Context, tx *sql.Tx, emitted *[]RunEvent, id, step string) error {
	if err := oneRequest(tx.ExecContext(ctx, `UPDATE step_runs SET status='pending'
 WHERE run_id=? AND step_id=? AND status='failed' AND disabled=0 AND kind!='approval'
 AND EXISTS(SELECT 1 FROM step_attempts a WHERE a.run_id=? AND a.step_id=? AND a.status='failed')
 AND NOT EXISTS(SELECT 1 FROM step_attempts a WHERE a.run_id=? AND a.uncertain)`, id, step, id, step, id)); err != nil {
		return err
	}
	return recordEvent(ctx, tx, emitted, executor.AttemptKey{RunID: id, StepID: step}, Pending)
}

// PrepareRetry consumes exactly one reviewed failed checkpoint. The attempt
// rows remain immutable. A crash before dispatch leaves a paused checkpoint.
func (s *Store) PrepareRetry(ctx context.Context, id, step string, sequence int64) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var ok bool
	err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM decision_runs r JOIN step_runs s
 ON r.run_id=s.run_id AND r.next_step=s.position WHERE r.run_id=? AND r.status='failed'
 AND s.step_id=? AND r.last_sequence=?)`, id, step, sequence).Scan(&ok)
	if err != nil {
		return err
	}
	if !ok {
		return ErrStale
	}
	var emitted []RunEvent
	if err = resetFailed(ctx, tx, &emitted, id, step); err != nil {
		return err
	}
	if err = setRunStatus(ctx, tx, &emitted, id, Paused); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	s.emitEvents(emitted)
	return nil
}

// InterruptAbandoned is called only after the caller has excluded surviving
// workers. A dispatched attempt has unknown effects even without a survivor.
func (s *Store) InterruptAbandoned(ctx context.Context, id string, sequence int64) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	key := executor.AttemptKey{RunID: id}
	var current Status
	err = tx.QueryRowContext(ctx, `SELECT s.step_id,s.status,coalesce(a.attempt_id,'') FROM workflow_runs r
 JOIN step_runs s ON r.run_id=s.run_id AND r.next_step=s.position
 LEFT JOIN step_attempts a ON a.run_id=r.run_id AND a.step_id=s.step_id AND a.status='running'
 WHERE r.run_id=? AND r.status='running' AND r.last_sequence=? AND r.session!=?`, id, sequence, s.session).Scan(&key.StepID, &current, &key.AttemptID)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrStale
	}
	if err != nil {
		return err
	}
	var emitted []RunEvent
	switch {
	case current == Running && key.AttemptID != "":
		if err = oneRequest(tx.ExecContext(ctx, `UPDATE step_attempts SET status='interrupted',reason='outcome unknown',uncertain=1
 WHERE run_id=? AND step_id=? AND attempt_id=? AND status='running'`, id, key.StepID, key.AttemptID)); err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, "UPDATE step_runs SET status=? WHERE run_id=? AND step_id=?", Interrupted, id, key.StepID); err != nil {
			return err
		}
		if err = recordEvent(ctx, tx, &emitted, key, Interrupted); err != nil {
			return err
		}
		if err = setRunStatus(ctx, tx, &emitted, id, Interrupted); err != nil {
			return err
		}
	case current == Pending && key.AttemptID == "":
		request, err := lastRunEvent(ctx, tx, id)
		if err != nil {
			return err
		}
		if request == CancelRequested {
			err = cancelPending(ctx, tx, &emitted, id, key.StepID)
		} else {
			err = setRunStatus(ctx, tx, &emitted, id, Paused)
		}
		if err != nil {
			return err
		}
	default:
		return ErrStale
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	s.emitEvents(emitted)
	return nil
}
