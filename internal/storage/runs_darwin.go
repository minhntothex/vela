package storage

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"maps"
	"strings"

	"github.com/minhntothex/vela/internal/artifacts"
	"github.com/minhntothex/vela/internal/executor"
	"github.com/minhntothex/vela/internal/redact"
	"github.com/minhntothex/vela/internal/workflow"
	"github.com/minhntothex/vela/internal/workspace"
)

var ErrStale = errors.New("unexpected run, step or attempt transition")

// StartRun claims a fresh snapshot. The primary key prevents a second dispatch
// even if the previous process stopped between dispatch and completion.
func (s *Store) StartRun(ctx context.Context, id string) (RunSnapshot, error) {
	claim, err := s.PrepareStart(ctx, id)
	if err != nil {
		return RunSnapshot{}, err
	}
	return claim()
}

// PrepareStart performs filesystem work without claiming a run. Call the
// returned transaction under the scheduler lock just before registration.
func (s *Store) PrepareStart(ctx context.Context, id string) (func() (RunSnapshot, error), error) {
	snap, err := s.LoadRunSnapshot(ctx, id)
	if err != nil {
		return nil, err
	}
	fp, err := workspace.Capture(ctx, snap.Frozen.Workspace)
	if err != nil {
		return nil, err
	}
	return func() (RunSnapshot, error) {
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			return RunSnapshot{}, err
		}
		defer tx.Rollback()
		// A project can be removed during the potentially slow workspace scan,
		// so a fresh UI claim reads it in the same transaction as the insert.
		if snap.Frozen.UIStart {
			var exists bool
			if err := tx.QueryRowContext(ctx, `SELECT EXISTS (
 SELECT 1 FROM run_snapshots r JOIN projects p ON p.id=r.project_id
 WHERE r.run_id=?)`, id).Scan(&exists); err != nil {
				return RunSnapshot{}, err
			}
			if !exists {
				return RunSnapshot{}, ErrStale
			}
		}
		var emitted []RunEvent
		if err = s.insertRun(ctx, tx, &emitted, snap, fp, Running); err != nil {
			return RunSnapshot{}, err
		}
		if err := tx.Commit(); err != nil {
			return RunSnapshot{}, err
		}
		s.emitEvents(emitted)
		return snap, nil
	}, nil
}

func (s *Store) insertRun(ctx context.Context, tx *sql.Tx, emitted *[]RunEvent, snap RunSnapshot, fp workspace.Fingerprint, state Status) error {
	id := snap.RunID
	var err error
	if _, err = tx.ExecContext(ctx, "INSERT INTO workflow_runs(run_id,status,workspace_hash,session) VALUES(?,?,?,?)", id, state, fp[:], s.session); err != nil {
		return err
	}
	for i, step := range snap.Version.Definition.Steps {
		outputs, err := json.Marshal(step.Outputs)
		if err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, `INSERT INTO step_runs(run_id,step_id,position,kind,disabled,outputs)
    VALUES(?,?,?,?,?,?)`, id, step.ID, i, step.Type, step.Disabled, outputs); err != nil {
			return err
		}
	}
	if err = recordEvent(ctx, tx, emitted, executor.AttemptKey{RunID: id}, state); err != nil {
		return err
	}

	return nil
}

// Events are lifecycle transitions only. Never persist raw provider text.
func appendEvent(ctx context.Context, tx *sql.Tx, key executor.AttemptKey, status Status) error {
	return recordEvent(ctx, tx, nil, key, status)
}

func recordEvent(ctx context.Context, tx *sql.Tx, emitted *[]RunEvent, key executor.AttemptKey, status Status) error {
	_, err := tx.ExecContext(ctx, "UPDATE workflow_runs SET last_sequence=last_sequence+1 WHERE run_id=?", key.RunID)
	if err != nil {
		return err
	}
	var seq int64
	var recordedAt string
	err = tx.QueryRowContext(ctx, `INSERT INTO run_events(run_id,sequence,step_id,attempt_id,status)
 SELECT run_id,last_sequence,NULLIF(?,''),NULLIF(?,''),? FROM workflow_runs WHERE run_id=?
 RETURNING sequence,recorded_at`, key.StepID, key.AttemptID, status, key.RunID).Scan(&seq, &recordedAt)
	if err != nil {
		return err
	}
	if emitted != nil {
		*emitted = append(*emitted, RunEvent{
			Sequence:   seq,
			Key:        key,
			Status:     status,
			RecordedAt: recordedAt,
		})
	}
	return nil
}

func (s *Store) BeginAttempt(ctx context.Context, key executor.AttemptKey) error {
	if strings.TrimSpace(key.AttemptID) == "" {
		return ErrStale
	}
	_, err := s.transition(ctx, key, Running, "", nil, OutcomeOptions{})
	return err
}

// BeginConditionalAttempt claims a step and its decision at the observed sequence.
func (s *Store) BeginConditionalAttempt(ctx context.Context, key executor.AttemptKey, sequence int64, decision ConditionDecision) error {
	if strings.TrimSpace(key.AttemptID) == "" {
		return ErrStale
	}
	_, err := s.transition(ctx, key, Running, "", nil, OutcomeOptions{decision: &decision, sequence: sequence})
	return err
}

type BeginAttemptOptions struct {
	Decision  *ConditionDecision
	Sequence  int64
	Continued *executor.AttemptKey
}

// BeginAttemptWithOptions claims an attempt with optional condition decision
// and session continuation source.
func (s *Store) BeginAttemptWithOptions(ctx context.Context, key executor.AttemptKey, opt BeginAttemptOptions) error {
	if strings.TrimSpace(key.AttemptID) == "" {
		return ErrStale
	}
	_, err := s.transition(ctx, key, Running, "", nil, OutcomeOptions{
		decision:  opt.Decision,
		sequence:  opt.Sequence,
		Continued: opt.Continued,
	})
	return err
}

// StepSession returns the validated session ID and attempt key of the accepted
// attempt of stepID in runID, following reused_steps to the parent run if
// stepID was reused in a linked rerun. A zero AttemptKey means no completed
// attempt exists; an empty session ID with a non-zero AttemptKey means the
// completed attempt has no usable session.
func (s *Store) StepSession(ctx context.Context, runID, stepID string) (string, executor.AttemptKey, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return "", executor.AttemptKey{}, err
	}
	defer tx.Rollback()

	var key executor.AttemptKey
	err = tx.QueryRowContext(ctx, `SELECT source_run, step_id, source_attempt
 FROM reused_steps WHERE run_id=? AND step_id=?`, runID, stepID).Scan(&key.RunID, &key.StepID, &key.AttemptID)
	if errors.Is(err, sql.ErrNoRows) {
		key = executor.AttemptKey{RunID: runID, StepID: stepID}
		err = tx.QueryRowContext(ctx, `SELECT attempt_id FROM step_attempts
 WHERE run_id=? AND step_id=? AND status='completed' ORDER BY rowid DESC LIMIT 1`, runID, stepID).Scan(&key.AttemptID)
		if errors.Is(err, sql.ErrNoRows) {
			return "", executor.AttemptKey{}, nil
		}
	}
	if err != nil {
		return "", executor.AttemptKey{}, err
	}
	var sessionID string
	err = tx.QueryRowContext(ctx, `SELECT session_id FROM step_attempts
 WHERE run_id=? AND step_id=? AND attempt_id=? AND status='completed'`, key.RunID, key.StepID, key.AttemptID).Scan(&sessionID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", executor.AttemptKey{}, nil
	}
	if err != nil {
		return "", executor.AttemptKey{}, err
	}
	if !executor.ValidSessionID(sessionID) {
		return "", key, nil
	}
	return sessionID, key, nil
}

// FinishPending records a disabled step, a gate or a failure before dispatch.
// Paused holds the run for fresh review without changing the pending step.
func (s *Store) FinishPending(ctx context.Context, runID, stepID string, status Status) error {
	_, err := s.transition(ctx, executor.AttemptKey{RunID: runID, StepID: stepID}, status, "", nil, OutcomeOptions{})
	return err
}

// FinishConditionalPending commits a gate or conditional skip at the observed sequence.
func (s *Store) FinishConditionalPending(ctx context.Context, runID, stepID string, status Status, sequence int64, decision ConditionDecision) error {
	_, err := s.transition(ctx, executor.AttemptKey{RunID: runID, StepID: stepID}, status, "", nil, OutcomeOptions{decision: &decision, sequence: sequence})
	return err
}

// UsageLimitError marks the definite failure of an attempt at a subscription
// limit. Its text is the reason when the provider gave no message.
type UsageLimitError struct{ Limit executor.UsageLimit }

func (UsageLimitError) Error() string { return "Usage limit reached" }

// AttemptReason accepts only fixed categories and redacted provider errors.
func AttemptReason(status Status, cause error) string {
	switch {
	case status == Completed:
		return ""
	case errors.Is(cause, executor.ErrCleanup):
		return "cleanup failed"
	case status == Cancelled:
		return string(status)
	case errors.Is(cause, context.DeadlineExceeded):
		return "timeout"
	case status == Interrupted:
		return string(status)
	default:
		if status == Failed && errors.Is(cause, executor.ErrSessionUnavailable) {
			return executor.SessionUnavailable
		}
		if status == Failed && errors.Is(cause, executor.ErrUnanswered) {
			return executor.Unanswered
		}
		if status == Failed && errors.Is(cause, executor.ErrUnshowableAsk) {
			return executor.UnshowableAsk
		}
		if status == Failed && errors.Is(cause, executor.ErrQuestionsOff) {
			return executor.QuestionsOff
		}
		if reason, ok := artifacts.OutputFailure(cause); status == Failed && ok {
			return reason
		}
		var provider redact.ProviderError
		if status == Failed && errors.As(cause, &provider) && provider.Error() != "" {
			return provider.Error()
		}
		var limit UsageLimitError
		if status == Failed && errors.As(cause, &limit) {
			return limit.Error()
		}
		return "failed"
	}
}

// FinishAttempt accepts only a matching running attempt. Exact redelivery is
// a no-op. Arbitrary executor diagnostics are never persisted.
func (s *Store) FinishAttempt(ctx context.Context, key executor.AttemptKey, status Status, cause error, outputs []artifacts.Metadata) error {
	_, err := s.CommitAttempt(ctx, key, status, cause, outputs)
	return err
}

// CommitAttempt also returns the resulting run status at the boundary.
// Only the scheduler owning this live attempt should use it to advance.
func (s *Store) CommitAttempt(ctx context.Context, key executor.AttemptKey, status Status, cause error, outputs []artifacts.Metadata) (Status, error) {
	return s.CommitOutcome(ctx, key, status, cause, outputs, OutcomeOptions{})
}

type OutcomeOptions struct {
	Workspace workspace.Fingerprint
	Uncertain bool
	AutoRetry bool
	// PauseAtLimit returns a step stopped by a usage limit to pending and
	// pauses its run, so that Resume accepts it.
	PauseAtLimit bool
	// Session is stored only when an attempt completes.
	Session   string
	Continued *executor.AttemptKey
	limit     executor.UsageLimit // Of a UsageLimitError cause.
	decision  *ConditionDecision
	sequence  int64
}

func (s *Store) CommitOutcome(ctx context.Context, key executor.AttemptKey, status Status, cause error, outputs []artifacts.Metadata, opt OutcomeOptions) (Status, error) {
	if strings.TrimSpace(key.AttemptID) == "" {
		return "", ErrStale
	}
	switch status {
	case Completed:
		if cause != nil {
			return "", ErrStale
		}
	case Failed, Cancelled, Interrupted:
		if len(outputs) != 0 {
			return "", ErrStale
		}
	default:
		return "", ErrStale
	}
	var limit UsageLimitError
	if errors.As(cause, &limit) {
		opt.limit = limit.Limit
	}
	return s.transition(ctx, key, status, AttemptReason(status, cause), outputs, opt)
}

func (s *Store) transition(ctx context.Context, k executor.AttemptKey, status Status, reason string, outputs []artifacts.Metadata, opt OutcomeOptions) (Status, error) {
	// Open uses BEGIN IMMEDIATE, serializing the state check and all writes.
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()

	finishing := k.AttemptID != "" && status != Running
	if finishing {
		var prior Status
		var priorReason string
		err = tx.QueryRowContext(ctx, `SELECT status,reason FROM step_attempts
   WHERE run_id=? AND step_id=? AND attempt_id=?`, k.RunID, k.StepID, k.AttemptID).Scan(&prior, &priorReason)
		if errors.Is(err, sql.ErrNoRows) {
			return "", ErrStale
		}
		if err != nil {
			return "", err
		}
		if prior != Running {
			if prior != status || priorReason != reason {
				return "", ErrStale
			}
			if err := checkDuplicate(ctx, tx, k, outputs); err != nil {
				return "", err
			}
			var state Status
			err := tx.QueryRowContext(ctx, "SELECT status FROM workflow_runs WHERE run_id=?", k.RunID).Scan(&state)
			return state, err
		}
	}

	var current Status
	var kind workflow.StepType
	var disabled, last bool
	var declarations []byte
	err = tx.QueryRowContext(ctx, `SELECT s.status,s.kind,s.disabled,s.outputs,
   NOT EXISTS(SELECT 1 FROM step_runs WHERE run_id=r.run_id AND position>s.position)
   FROM workflow_runs r JOIN step_runs s ON s.run_id=r.run_id AND s.position=r.next_step
   WHERE r.run_id=? AND s.step_id=? AND r.status='running'`, k.RunID, k.StepID).Scan(&current, &kind, &disabled, &declarations, &last)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrStale
	}
	if err != nil {
		return "", err
	}
	request, err := lastRunEvent(ctx, tx, k.RunID)
	if err != nil {
		return "", err
	}
	var emitted []RunEvent
	if current == Pending && !finishing {
		switch request {
		case PauseRequested:
			if status != Cancelled {
				if err = setRunStatus(ctx, tx, &emitted, k.RunID, Paused); err != nil {
					return "", err
				}
				if err = tx.Commit(); err != nil {
					return "", err
				}
				s.emitEvents(emitted)
				return Paused, ErrPaused
			}
		case CancelRequested:
			if err = cancelPending(ctx, tx, &emitted, k.RunID, k.StepID); err != nil {
				return "", err
			}
			if err = tx.Commit(); err != nil {
				return "", err
			}
			s.emitEvents(emitted)
			return Cancelled, context.Canceled
		}
	}
	var run runSteps // Loaded whenever a decision is written.
	if current == Pending && !finishing && (status == Running || status == Skipped || status == AwaitingApproval || opt.decision != nil) {
		run, err = loadRunSteps(ctx, tx, k.RunID)
		if err != nil {
			return "", err
		}
		d := run.Version.Definition
		index := -1
		for i, step := range d.Steps {
			if step.ID == k.StepID {
				index = i
				break
			}
		}
		if index < 0 {
			return "", ErrStale
		}
		if opt.decision != nil {
			var sequence int64
			if err := tx.QueryRowContext(ctx, `SELECT last_sequence FROM workflow_runs WHERE run_id=?`, k.RunID).Scan(&sequence); err != nil {
				return "", err
			}
			if sequence != opt.sequence || validateDecision(d, index, *opt.decision, status) != nil {
				return "", ErrStale
			}
		} else if len(d.Steps[index].When) != 0 && !disabled {
			return "", ErrStale
		}
	}
	limited := false // The finished attempt stays recorded as stopped by a limit.
	switch {
	case finishing:
		if request == CancelRequested && reason != "cleanup failed" {
			status, reason, outputs = Cancelled, "cancelled", nil
		}
		if current != Running {
			return "", ErrStale
		}
		uncertain := opt.Uncertain || reason == "cleanup failed" || reason == "timeout" || status == Interrupted
		var kindOfLimit executor.LimitKind
		var resetsMS int64
		changed := false
		// A cancelled or uncertain attempt is not one to resume.
		if limited = status == Failed && !uncertain && opt.limit.Kind != ""; limited {
			kindOfLimit = opt.limit.Kind
			if !opt.limit.ResetsAt.IsZero() {
				resetsMS = opt.limit.ResetsAt.UnixMilli()
			}
			// The stored hash is still the one from before this attempt.
			var before []byte
			if err := tx.QueryRowContext(ctx, "SELECT workspace_hash FROM workflow_runs WHERE run_id=?", k.RunID).Scan(&before); err != nil {
				return "", err
			}
			changed = opt.Workspace == (workspace.Fingerprint{}) || !bytes.Equal(before, opt.Workspace[:])
		}
		sessionID := ""
		if status == Completed && opt.Session != "" {
			if !executor.ValidSessionID(opt.Session) {
				return "", ErrStale
			}
			sessionID = opt.Session
		}
		_, err = tx.ExecContext(ctx, `UPDATE step_attempts SET status=?,reason=?,uncertain=?,limit_kind=?,limit_resets_ms=?,limit_changed_workspace=?,session_id=?
   WHERE run_id=? AND step_id=? AND attempt_id=?`, status, reason, uncertain, kindOfLimit, resetsMS, changed, sessionID, k.RunID, k.StepID, k.AttemptID)
		if err == nil && status == Completed {
			err = insertArtifacts(ctx, tx, k, declarations, outputs)
		}
	case current != Pending:
		return "", ErrStale
	case k.AttemptID != "":
		if disabled || kind == workflow.Approval || kind.LoopLimit() {
			return "", ErrStale
		}
		if _, err = tx.ExecContext(ctx, "UPDATE workflow_runs SET session=? WHERE run_id=?", s.session, k.RunID); err != nil {
			return "", err
		}
		var cRun, cStep, cAttempt string
		if opt.Continued != nil {
			cRun, cStep, cAttempt = opt.Continued.RunID, opt.Continued.StepID, opt.Continued.AttemptID
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO step_attempts(run_id,step_id,attempt_id,status,continued_run_id,continued_step_id,continued_attempt_id)
    VALUES(?,?,?,?,?,?,?)`, k.RunID, k.StepID, k.AttemptID, Running, cRun, cStep, cAttempt)
	case status == Paused:
		if err = setRunStatus(ctx, tx, &emitted, k.RunID, Paused); err != nil {
			return "", err
		}
		if err = tx.Commit(); err != nil {
			return "", err
		}
		s.emitEvents(emitted)
		return Paused, nil
	case status == Skipped:
		if (!disabled || kind == workflow.Approval) && (opt.decision == nil || opt.decision.Outcome == ConditionRun) {
			return "", ErrStale
		}
	case status == AwaitingApproval:
		if disabled || kind != workflow.Approval {
			return "", ErrStale
		}
	case status != Cancelled && (status != Failed || kind.LoopLimit()):
		return "", ErrStale
	}
	if err != nil {
		return "", err
	}
	if finishing && opt.Workspace != (workspace.Fingerprint{}) {
		if _, err = tx.ExecContext(ctx, "UPDATE workflow_runs SET workspace_hash=? WHERE run_id=?", opt.Workspace[:], k.RunID); err != nil {
			return "", err
		}
	}
	if _, err = tx.ExecContext(ctx, "UPDATE step_runs SET status=? WHERE run_id=? AND step_id=?", status, k.RunID, k.StepID); err != nil {
		return "", err
	}
	if err = recordEvent(ctx, tx, &emitted, k, status); err != nil {
		return "", err
	}
	if opt.decision != nil {
		if err = writeDecision(ctx, tx, run, k.StepID, *opt.decision, "", nil); err != nil {
			return "", err
		}
	}

	// Unlike an automatic retry, this also ends a requested pause.
	if limited && opt.PauseAtLimit {
		if err = resetFailed(ctx, tx, &emitted, k.RunID, k.StepID); err != nil {
			return "", err
		}
		if err = setRunStatus(ctx, tx, &emitted, k.RunID, Paused); err != nil {
			return "", err
		}
		if err = tx.Commit(); err != nil {
			return "", err
		}
		s.emitEvents(emitted)
		return Paused, nil
	}
	if finishing && status == Failed && reason != "cleanup failed" && reason != "timeout" && opt.AutoRetry && !opt.Uncertain && request == Running {
		if err = resetFailed(ctx, tx, &emitted, k.RunID, k.StepID); err != nil {
			return "", err
		}
		if err = tx.Commit(); err != nil {
			return "", err
		}
		s.emitEvents(emitted)
		return Running, nil
	}
	runStatus := status
	advance := status == Completed || status == Skipped
	if advance {
		runStatus = Running
		if last {
			runStatus = Completed
		} else if request == PauseRequested {
			runStatus = Paused
		}
	}
	if _, err = tx.ExecContext(ctx, `UPDATE workflow_runs SET status=?,next_step=next_step+? WHERE run_id=?`, runStatus, advance, k.RunID); err != nil {
		return "", err
	}
	if runStatus != Running {
		if err = recordEvent(ctx, tx, &emitted, executor.AttemptKey{RunID: k.RunID}, runStatus); err != nil {
			return "", err
		}
	}
	if err = tx.Commit(); err != nil {
		return "", err
	}
	s.emitEvents(emitted)
	return runStatus, nil
}

func insertArtifacts(ctx context.Context, tx *sql.Tx, k executor.AttemptKey, data []byte, outputs []artifacts.Metadata) error {
	var declared map[string]workflow.Output
	if err := json.Unmarshal(data, &declared); err != nil {
		return err
	}
	for _, m := range outputs {
		out, ok := declared[m.Name]
		if !ok || m.Key != k || m.Source != out.Source || m.Filename != out.Filename {
			return errors.New("artifact does not match attempt declaration")
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO artifacts(run_id,step_id,attempt_id,name,source,filename,size,sha256)
    VALUES(?,?,?,?,?,?,?,?)`, k.RunID, k.StepID, k.AttemptID, m.Name, m.Source, m.Filename, m.Size, m.SHA256[:])
		if err != nil {
			return err
		}
		delete(declared, m.Name)
	}
	for _, out := range declared {
		if out.Required {
			return errors.New("missing required artifact metadata")
		}
	}
	return nil
}

func checkDuplicate(ctx context.Context, tx *sql.Tx, key executor.AttemptKey, outputs []artifacts.Metadata) error {
	saved, err := readArtifacts(ctx, tx, key.RunID)
	if err != nil {
		return err
	}
	prior := map[string]artifacts.Metadata{}
	for _, m := range saved {
		if m.Key == key {
			prior[m.Name] = m
		}
	}
	incoming := map[string]artifacts.Metadata{}
	for _, m := range outputs {
		incoming[m.Name] = m
	}
	if len(outputs) != len(prior) || !maps.Equal(prior, incoming) {
		return ErrStale
	}
	return nil
}
