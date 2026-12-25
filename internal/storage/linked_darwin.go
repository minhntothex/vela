package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"reflect"
	"strings"
	"unicode/utf8"

	"github.com/minhntothex/vela/internal/executor"
	"github.com/minhntothex/vela/internal/workflow"
)

// RerunRequest uses the new run ID as an idempotency key. Feedback is
// nonsecret, reviewed text for the selected agent only.
type RerunRequest struct {
	ParentID, RunID, StepID string
	Sequence                int64
	Feedback                string
	// Agents replaces the parent's record, because a child runs with the
	// profiles as they are when it is reviewed. Nil keeps the parent's.
	Agents map[string]workflow.AgentRecord
	// ReviewDigest is the review the child was confirmed with. A review of the
	// parent no longer holds after a change to a profile or a setting. Set it
	// only when the content the child copies is what was reviewed. Empty
	// keeps the parent's.
	ReviewDigest string
}

func loadSources(ctx context.Context, tx *sql.Tx, id string) (map[string]executor.AttemptKey, error) {
	rows, err := tx.QueryContext(ctx, "SELECT step_id,source_run,source_attempt FROM reused_steps WHERE run_id=?", id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	sources := make(map[string]executor.AttemptKey)
	for rows.Next() {
		var key executor.AttemptKey
		if err := rows.Scan(&key.StepID, &key.RunID, &key.AttemptID); err != nil {
			return nil, err
		}
		sources[key.StepID] = key
	}
	return sources, rows.Err()
}

// RerunStart returns the earliest step requiring fresh execution or review.
// Never silently rewind over intervening executable work.
func RerunStart(snap RunSnapshot, req RerunRequest) (int, error) {
	if snap.Frozen.Test != nil || snap.RunID != req.ParentID || strings.TrimSpace(req.RunID) == "" || req.RunID == req.ParentID ||
		!utf8.ValidString(req.Feedback) || len(req.Feedback) > 64<<10 || strings.ContainsRune(req.Feedback, 0) {
		return 0, ErrStale
	}
	steps := snap.Version.Definition.Steps
	for i, step := range steps {
		if step.ID != req.StepID {
			continue
		}
		if step.Disabled || step.Type.LoopLimit() || req.Feedback != "" && step.Type != workflow.Agent {
			return 0, ErrStale
		}
		for i > 0 && steps[i-1].Type == workflow.Approval {
			i--
		}
		for _, prior := range steps[:i] {
			if prior.Type == workflow.Approval {
				return 0, ErrStale
			}
		}
		return i, nil
	}
	return 0, ErrStale
}

// LinkRun freezes the parent snapshot, provenance and all step records in
// one transaction. Only committed producers can supply inherited outputs.
func (s *Store) LinkRun(ctx context.Context, req RerunRequest) error {
	run, err := loadRunSteps(ctx, s.db, req.ParentID)
	if err != nil {
		return err
	}
	snap := run.RunSnapshot
	if snap.Frozen.Test != nil {
		return ErrStale
	}
	start, err := RerunStart(snap, req)
	if err != nil {
		return err
	}
	c, err := s.LoadCheckpoint(ctx, req.ParentID)
	if err != nil {
		return err
	}
	if c.LastSequence != req.Sequence || c.Uncertain || start > c.NextStep || len(c.Steps) != len(snap.Version.Definition.Steps) {
		return ErrStale
	}
	// Nil copies the parent's stored value as it is.
	var frozen, digest any
	if req.ReviewDigest != "" {
		digest = req.ReviewDigest
	}
	if req.Agents != nil {
		replaced := snap.Frozen
		replaced.Agents = req.Agents
		data, err := json.Marshal(replaced)
		if err != nil {
			return err
		}
		frozen = data
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = oneRequest(tx.ExecContext(ctx, `INSERT INTO run_snapshots(run_id,workflow_version_id,frozen_json,from_step,feedback,project_id,review_digest)
 SELECT ?,v.workflow_version_id,COALESCE(?,v.frozen_json),?,?,v.project_id,COALESCE(?,v.review_digest) FROM run_snapshots v JOIN workflow_runs r USING(run_id)
 WHERE r.run_id=? AND r.last_sequence=? AND r.status IN ('completed','failed','cancelled')
 AND NOT EXISTS(SELECT 1 FROM step_attempts a WHERE a.run_id=r.run_id AND a.uncertain)`,
		req.RunID, frozen, req.StepID, req.Feedback, digest, req.ParentID, req.Sequence)); err != nil {
		return err
	}
	var emitted []RunEvent
	// The digest covers the version, which the child copies.
	child := run
	child.RunID = req.RunID
	snap.RunID = req.RunID
	if err = s.insertRun(ctx, tx, &emitted, snap, c.Workspace, Paused); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, "UPDATE workflow_runs SET parent_id=?,next_step=? WHERE run_id=?", req.ParentID, start, req.RunID); err != nil {
		return err
	}
	for i, record := range c.Steps[:start] {
		step := snap.Version.Definition.Steps[i]
		if record.StepID != step.ID {
			return ErrStale
		}
		switch {
		case step.Disabled && record.Status == Skipped:
		case !step.Disabled && record.Status == Skipped && c.Conditions[step.ID].Outcome == ConditionOwnFalse:
			if validateDecision(snap.Version.Definition, i, c.Conditions[step.ID], Skipped) != nil {
				return ErrStale
			}
		case step.Type.LoopLimit() && record.Status == Completed:
			// A continue left no attempt to reuse. The copied decision is the proof.
			if validateDecision(snap.Version.Definition, i, c.Conditions[step.ID], Running) != nil {
				return ErrStale
			}
		case record.Status == Completed && !step.Disabled:
			if len(step.When) != 0 && validateDecision(snap.Version.Definition, i, c.Conditions[step.ID], Running) != nil {
				return ErrStale
			}
			source, ok := c.Reused[step.ID]
			if !ok {
				n := len(record.Attempts)
				if n == 0 || record.Attempts[n-1].Status != Completed {
					return ErrStale
				}
				source = executor.AttemptKey{RunID: c.ID, StepID: step.ID, AttemptID: record.Attempts[n-1].ID}
			}
			if err = oneRequest(tx.ExecContext(ctx, `INSERT INTO reused_steps(run_id,step_id,source_run,source_attempt)
   SELECT ?,step_id,run_id,attempt_id FROM step_attempts
   WHERE run_id=? AND step_id=? AND attempt_id=? AND status='completed'`, req.RunID, source.RunID, step.ID, source.AttemptID)); err != nil {
				return err
			}
		default:
			return ErrStale
		}
		if _, err = tx.ExecContext(ctx, "UPDATE step_runs SET status=? WHERE run_id=? AND step_id=?", record.Status, req.RunID, step.ID); err != nil {
			return err
		}
		if err = recordEvent(ctx, tx, &emitted, executor.AttemptKey{RunID: req.RunID, StepID: step.ID}, record.Status); err != nil {
			return err
		}
		if decision, exists := c.Conditions[step.ID]; exists {
			parent, digest, err := readDecision(ctx, tx, run, step.ID)
			if err != nil || !reflect.DeepEqual(parent, decision) {
				return ErrStale
			}
			if err = writeDecision(ctx, tx, child, step.ID, decision, req.ParentID, digest); err != nil {
				return err
			}
		}
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	s.emitEvents(emitted)
	return nil
}
