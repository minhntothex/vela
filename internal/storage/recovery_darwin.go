package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/minhntothex/vela/internal/executor"
	"github.com/minhntothex/vela/internal/workspace"
)

// Reopened means this handle did not create the run. Never infer that
// processes from the previous session are gone just because SQLite reopened.
func (s *Store) Reopened(c Checkpoint) bool { return c.session != s.session }

func resetFailed(ctx context.Context, tx *sql.Tx, emitted *[]RunEvent, id, step string) error {
	if err := oneRequest(tx.ExecContext(ctx, `UPDATE step_runs SET status='pending'
 WHERE run_id=? AND step_id=? AND status='failed' AND disabled=0 AND kind!='approval'
 AND coalesce(json_extract((SELECT frozen_json FROM run_snapshots WHERE run_id=step_runs.run_id),'$.Test.Step'),'')=''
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
 ON r.run_id=s.run_id AND r.next_step=s.position
 JOIN run_snapshots rs ON rs.run_id=r.run_id
 WHERE r.run_id=? AND r.status='failed'
 AND s.step_id=? AND r.last_sequence=?
 AND coalesce(json_extract(rs.frozen_json,'$.Test.Step'),'')='')`, id, step, sequence).Scan(&ok)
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

// ListAbandonedRunningRuns returns run IDs still marked running from a
// different store session. Callers must hold WithExclusiveStore before
// transitioning any returned run so a live instance's work is never touched.
func (s *Store) ListAbandonedRunningRuns(ctx context.Context) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT run_id FROM workflow_runs
 WHERE status='running' AND session!=? ORDER BY rowid`, s.session)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// WorkspaceRisk identifies a persisted run in a workspace whose process exit
// has not been confirmed.
type WorkspaceRisk struct {
	RunID           string
	RunStatus       Status
	Sequence        int64
	AttemptID       string
	AttemptSurvivor bool
}

// WorkspaceSurvivorRuns returns persisted runs targeting workspaceDir that may
// still have a surviving process: any run with an attempt in status 'running'
// or 'interrupted', any attempt with reason 'cleanup failed', or any run still
// in status 'running' outside a verified approved boundary.
func (s *Store) WorkspaceSurvivorRuns(ctx context.Context, workspaceDir string) ([]WorkspaceRisk, error) {
	if strings.TrimSpace(workspaceDir) == "" {
		return nil, workspace.ErrUnverified
	}
	canon := filepath.Clean(workspaceDir)
	if resolved, err := filepath.EvalSymlinks(workspaceDir); err == nil {
		canon = resolved
	}
	targetInfo, _ := os.Stat(canon)

	rows, err := s.db.QueryContext(ctx, `SELECT r.run_id, r.status, r.last_sequence, rs.frozen_json, a.attempt_id,
 EXISTS(SELECT 1 FROM step_runs s WHERE s.run_id=r.run_id AND s.position=r.next_step AND `+approvedBoundary+`) AS approved_boundary
FROM workflow_runs r
JOIN run_snapshots rs ON rs.run_id=r.run_id
LEFT JOIN step_attempts a ON a.run_id=r.run_id AND a.survivor_cleared=0
 AND (a.status IN ('running','interrupted') OR a.reason='cleanup failed')
WHERE r.status='running' OR a.attempt_id IS NOT NULL
ORDER BY r.rowid, a.rowid`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var risks []WorkspaceRisk
	for rows.Next() {
		var runID string
		var status Status
		var frozenRaw []byte
		var sequence int64
		var attempt sql.NullString
		var isApprovedBoundary bool
		if err := rows.Scan(&runID, &status, &sequence, &frozenRaw, &attempt, &isApprovedBoundary); err != nil {
			return nil, err
		}
		if !attempt.Valid && status == Running && isApprovedBoundary {
			continue
		}
		// Only the directory is read, so bad loop data in one run cannot hide
		// the risks of the others.
		var frozen struct{ Workspace string }
		if err := json.Unmarshal(frozenRaw, &frozen); err != nil {
			return nil, workspace.ErrUnverified
		}
		if sameWorkspaceDir(frozen.Workspace, workspaceDir, canon, targetInfo) {
			risks = append(risks, WorkspaceRisk{
				RunID:           runID,
				RunStatus:       status,
				Sequence:        sequence,
				AttemptID:       attempt.String,
				AttemptSurvivor: attempt.Valid,
			})
		}
	}
	return risks, rows.Err()
}

func sameWorkspaceDir(candidate, rawTarget, canonTarget string, targetInfo os.FileInfo) bool {
	if strings.TrimSpace(candidate) == "" {
		return false
	}
	cleanCand := filepath.Clean(candidate)
	if cleanCand == canonTarget || cleanCand == filepath.Clean(rawTarget) {
		return true
	}
	if resolved, err := filepath.EvalSymlinks(candidate); err == nil {
		if resolved == canonTarget {
			return true
		}
		cleanCand = resolved
	}
	if targetInfo != nil {
		if candInfo, err := os.Stat(cleanCand); err == nil && os.SameFile(targetInfo, candInfo) {
			return true
		}
	}
	return false
}

// ClearSurvivorRisks records that the user checked the workspace of these runs.
// A running attempt is never cleared: it may belong to a live instance.
func (s *Store) ClearSurvivorRisks(ctx context.Context, risks []WorkspaceRisk) error {
	if len(risks) == 0 {
		return nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, risk := range risks {
		var current bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM workflow_runs
 WHERE run_id=? AND status=? AND last_sequence=?)`, risk.RunID, risk.RunStatus, risk.Sequence).Scan(&current); err != nil {
			return err
		}
		if !current {
			return ErrStale
		}
		if !risk.AttemptSurvivor || risk.RunStatus == Running {
			continue
		}
		if err := oneRequest(tx.ExecContext(ctx, `UPDATE step_attempts SET survivor_cleared=1
 WHERE run_id=? AND attempt_id=? AND survivor_cleared=0 AND status!='running'
 AND (status='interrupted' OR reason='cleanup failed')`, risk.RunID, risk.AttemptID)); err != nil {
			return err
		}
	}
	return tx.Commit()
}
