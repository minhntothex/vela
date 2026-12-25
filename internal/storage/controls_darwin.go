package storage

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"slices"
	"strings"

	"github.com/minhntothex/vela/internal/artifacts"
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
 AND coalesce(json_extract((SELECT frozen_json FROM run_snapshots WHERE run_id=r.run_id),'$.Test.Step'),'')=''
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
 WHERE run_id=? AND status=? AND last_sequence=?
 AND coalesce(json_extract((SELECT frozen_json FROM run_snapshots WHERE run_id=workflow_runs.run_id),'$.Test.Step'),'')=''`, Running, s.session, id, Paused, sequence)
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
	if snap.Frozen.Test != nil {
		return ErrStale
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

// ContinuePastLimit completes the limit record of a loop that no round ended.
// The run stays paused for the normal resume, or completes if the loop was last.
func (s *Store) ContinuePastLimit(ctx context.Context, id, stepID string, sequence int64) error {
	// BEGIN IMMEDIATE holds every check until the write.
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	c, run, err := loadCheckpoint(ctx, tx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrStale
	}
	if err != nil {
		return err
	}
	if run.Frozen.Test != nil {
		return ErrStale
	}
	if c.Status != Paused || c.LastSequence != sequence || c.Uncertain || c.NextStep >= len(c.Steps) ||
		c.Steps[c.NextStep].StepID != stepID || c.Steps[c.NextStep].Status != Pending || !limitReached(run.Version.Definition, c, stepID) {
		return ErrStale
	}
	for _, step := range c.Steps {
		if slices.ContainsFunc(step.Attempts, func(a Attempt) bool { return a.Status == Running }) {
			return ErrStale
		}
	}
	// Every generated condition asks whether one round wants another, and the
	// recorded verdicts above say that each of them does.
	decision := ConditionDecision{Outcome: ConditionRun}
	for _, condition := range run.Version.Definition.Steps[c.NextStep].When {
		decision.Results = append(decision.Results, workflow.ConditionResult{Ref: condition.Ref, Test: condition.Test, Match: true})
	}
	var emitted []RunEvent
	if _, err = tx.ExecContext(ctx, `UPDATE step_runs SET status=? WHERE run_id=? AND step_id=?`, Completed, id, stepID); err != nil {
		return err
	}
	if err = recordEvent(ctx, tx, &emitted, executor.AttemptKey{RunID: id, StepID: stepID}, Completed); err != nil {
		return err
	}
	if err = writeDecision(ctx, tx, run, stepID, decision, "", nil); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, "UPDATE workflow_runs SET next_step=next_step+1 WHERE run_id=?", id); err != nil {
		return err
	}
	next := Paused
	if c.NextStep+1 == len(c.Steps) {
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

// limitReached reports whether stepID is a limit record and every round of its
// loop recorded a verdict that asks for another one. Only a listed value can be
// stored, so the recorded size and hash say which one it was.
func limitReached(d workflow.Definition, c Checkpoint, stepID string) bool {
	until, verdicts, ok := d.LimitRecord(stepID)
	if !ok {
		return false
	}
	for _, verdict := range verdicts {
		i := slices.IndexFunc(d.Steps, func(s workflow.Step) bool { return s.ID == verdict })
		if i < 0 || c.Steps[i].Status != Completed {
			return false
		}
		source, reused := c.Reused[verdict]
		if !reused {
			n := len(c.Steps[i].Attempts)
			if n == 0 || c.Steps[i].Attempts[n-1].Status != Completed {
				return false
			}
			source = executor.AttemptKey{RunID: c.ID, StepID: verdict, AttemptID: c.Steps[i].Attempts[n-1].ID}
		}
		values := d.Steps[i].Outputs[until.Output].Values
		repeats := slices.ContainsFunc(c.Artifacts, func(m artifacts.Metadata) bool {
			return m.Key == source && m.Name == until.Output && slices.ContainsFunc(values, func(v string) bool {
				return !until.Ends(v) && m.Size == int64(len(v)) && m.SHA256 == sha256.Sum256([]byte(v))
			})
		})
		if !repeats {
			return false
		}
	}
	return true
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
	// A skipped limit record would say that a round ended its loop.
	if step.ID != id || step.Disabled || step.Type == workflow.Approval || step.Type.LoopLimit() {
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
			d.Steps[i].Prompt = string(snap.Frozen.Prompts[d.SourceID(s.ID)])
			d.Steps[i].PromptFile = ""
		}
	}
	step.Disabled = true
	return d.Validate() == nil
}

// UseAutoResume increments a run's automatic resume count in one transaction
// while verifying that the run is still paused at the expected sequence and
// below max.
func (s *Store) UseAutoResume(ctx context.Context, id string, sequence int64, max int) error {
	if max <= 0 {
		return ErrStale
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := oneRequest(tx.ExecContext(ctx, `UPDATE workflow_runs
 SET auto_resumes=auto_resumes+1
 WHERE run_id=? AND status='paused' AND last_sequence=? AND auto_resumes<?
 AND coalesce(json_extract((SELECT frozen_json FROM run_snapshots WHERE run_id=workflow_runs.run_id),'$.Test.Step'),'')=''`, id, sequence, max)); err != nil {
		return err
	}
	return tx.Commit()
}
