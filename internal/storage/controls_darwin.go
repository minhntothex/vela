package storage

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"

	"github.com/minhntothex/vela/internal/executor"
	"github.com/minhntothex/vela/internal/workflow"
)

// Requests are run-level events, not run states. The next run transition
// supersedes the request in the same transaction as the step boundary.
const (
	PauseRequested  Status = "pause_requested"
	CancelRequested Status = "cancel_requested"
)

var ErrPaused = errors.New("paused before dispatch")

func lastRunEvent(ctx context.Context, tx *sql.Tx, id string) (Status, error) {
	var status Status
	err := tx.QueryRowContext(ctx, `SELECT status FROM run_events
 WHERE run_id=? AND step_id IS NULL ORDER BY sequence DESC LIMIT 1`, id).Scan(&status)
	return status, err
}

func setRunStatus(ctx context.Context, tx *sql.Tx, emitted *[]RunEvent, id string, status Status) error {
	if _, err := tx.ExecContext(ctx, "UPDATE workflow_runs SET status=? WHERE run_id=?", status, id); err != nil {
		return err
	}
	return recordEvent(ctx, tx, emitted, executor.AttemptKey{RunID: id}, status)
}

// The decision service leaves a running cursor with no worker between a
// completed gate and the next step. Never infer that gap from local memory.
const approvedBoundary = `r.status='running' AND s.status='pending'
 AND EXISTS (SELECT 1 FROM step_runs g WHERE g.run_id=r.run_id
  AND g.position=r.next_step-1 AND g.kind='approval' AND g.disabled=0 AND g.status='completed')
 AND NOT EXISTS (SELECT 1 FROM step_attempts a WHERE a.run_id=r.run_id
  AND (a.step_id=s.step_id OR a.status='running'))`

// CheckApprovedCursor rejects changes during preparation. BeginAttempt
// arbitrates concurrent callers again in its write transaction after review.
func (s *Store) CheckApprovedCursor(ctx context.Context, id string, sequence int64) error {
	var ok bool
	err := s.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM workflow_runs r JOIN step_runs s
 ON s.run_id=r.run_id AND s.position=r.next_step
 WHERE r.run_id=? AND r.last_sequence=? AND `+approvedBoundary+`
 AND (SELECT status FROM run_events WHERE run_id=r.run_id AND step_id IS NULL
 ORDER BY sequence DESC LIMIT 1) NOT IN ('pause_requested','cancel_requested'))`, id, sequence).Scan(&ok)
	if err != nil {
		return err
	}
	if !ok {
		return ErrStale
	}
	return nil
}

// RequestControl records a request for the owning scheduler. A stopped run
// has no worker to finish cancellation, so cancel its current step here.
func (s *Store) RequestControl(ctx context.Context, id string, request Status, active bool) error {
	if request != PauseRequested && request != CancelRequested {
		return ErrStale
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var status Status
	var step string
	var approved bool
	err = tx.QueryRowContext(ctx, `SELECT r.status,s.step_id,`+approvedBoundary+` FROM workflow_runs r JOIN step_runs s
 ON s.run_id=r.run_id AND s.position=r.next_step WHERE r.run_id=?`, id).Scan(&status, &step, &approved)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrStale
	}
	if err != nil {
		return err
	}
	var emitted []RunEvent
	switch {
	case status == Running && active:
		prior, err := lastRunEvent(ctx, tx, id)
		if err != nil {
			return err
		}
		if prior == CancelRequested || prior == request {
			return ErrStale
		}
		if err = recordEvent(ctx, tx, &emitted, executor.AttemptKey{RunID: id}, request); err != nil {
			return err
		}
	case request == CancelRequested && (status == Paused || status == AwaitingApproval || approved):
		if err = cancelPending(ctx, tx, &emitted, id, step); err != nil {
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

func cancelPending(ctx context.Context, tx *sql.Tx, emitted *[]RunEvent, id, step string) error {
	if _, err := tx.ExecContext(ctx, `UPDATE step_runs SET status=? WHERE run_id=? AND step_id=?`, Cancelled, id, step); err != nil {
		return err
	}
	if err := recordEvent(ctx, tx, emitted, executor.AttemptKey{RunID: id, StepID: step}, Cancelled); err != nil {
		return err
	}
	return setRunStatus(ctx, tx, emitted, id, Cancelled)
}

// ResumeRun claims the exact paused checkpoint validated by the scheduler.
func (s *Store) ResumeRun(ctx context.Context, id string, sequence int64) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	result, err := tx.ExecContext(ctx, `UPDATE workflow_runs SET status=?,session=?
 WHERE run_id=? AND status=? AND last_sequence=?`, Running, s.session, id, Paused, sequence)
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil || n != 1 {
		return ErrStale
	}
	var emitted []RunEvent
	if err = recordEvent(ctx, tx, &emitted, executor.AttemptKey{RunID: id}, Running); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	s.emitEvents(emitted)
	return nil
}

// SkipStep requires explicit authorization from the caller and can only
// advance the current stopped step. A failed attempt remains in history.
func (s *Store) SkipStep(ctx context.Context, id, stepID string, sequence int64, allow func(runID, stepID string) bool) error {
	if allow == nil || !allow(id, stepID) {
		return ErrStale
	}
	snap, err := s.LoadRunSnapshot(ctx, id)
	if err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var index int
	err = tx.QueryRowContext(ctx, `SELECT r.next_step FROM workflow_runs r JOIN step_runs s
 ON s.run_id=r.run_id AND s.position=r.next_step
 WHERE r.run_id=? AND s.step_id=? AND r.last_sequence=?
 AND NOT EXISTS(SELECT 1 FROM step_attempts a WHERE a.run_id=r.run_id AND a.uncertain)
 AND ((r.status='paused' AND s.status='pending') OR (r.status='failed' AND s.status='failed'
 AND EXISTS(SELECT 1 FROM step_attempts a WHERE a.run_id=r.run_id AND a.step_id=s.step_id
 AND a.status='failed')))`, id, stepID, sequence).Scan(&index)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrStale
	}
	if err != nil {
		return err
	}
	if !canSkip(snap, index, stepID) {
		return ErrStale
	}
	var emitted []RunEvent
	if _, err = tx.ExecContext(ctx, `UPDATE step_runs SET status=? WHERE run_id=? AND step_id=?`, Skipped, id, stepID); err != nil {
		return err
	}
	if err = recordEvent(ctx, tx, &emitted, executor.AttemptKey{RunID: id, StepID: stepID}, Skipped); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, "UPDATE workflow_runs SET next_step=next_step+1 WHERE run_id=?", id); err != nil {
		return err
	}
	next := Paused
	if index+1 == len(snap.Version.Definition.Steps) {
		next = Completed
	}
	if err = setRunStatus(ctx, tx, &emitted, id, next); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	s.emitEvents(emitted)
	return nil
}

// Validate a private copy with the candidate disabled. This reuses the V1
// producer, gate target and evidence rules, including frozen Markdown prompts.
func canSkip(snap RunSnapshot, index int, id string) bool {
	d := snap.Version.Definition
	if index < 0 || index >= len(d.Steps) {
		return false
	}
	d.Steps = slices.Clone(d.Steps)
	step := &d.Steps[index]
	if step.ID != id || step.Disabled || step.Type == workflow.Approval {
		return false
	}
	for _, out := range step.Outputs {
		if out.Required {
			return false
		}
	}
	for name, in := range d.Inputs {
		if in.Required && strings.TrimSpace(snap.Frozen.Inputs[name]) == "" {
			return false
		}
	}
	for i, s := range d.Steps {
		if !s.Disabled && s.Type == workflow.Agent {
			d.Steps[i].Prompt = string(snap.Frozen.Prompts[s.ID])
			d.Steps[i].PromptFile = ""
		}
	}
	step.Disabled = true
	return d.Validate() == nil
}
