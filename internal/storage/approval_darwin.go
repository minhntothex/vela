package storage

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"time"
	"unicode/utf8"

	"github.com/minhntothex/vela/internal/artifacts"
	"github.com/minhntothex/vela/internal/executor"
	"github.com/minhntothex/vela/internal/workspace"
)

type GateScope struct {
	RunID, StepID, Action, Target, VersionID string
	SnapshotSHA256                           [32]byte
	Workspace                                workspace.Fingerprint
	Evidence                                 []artifacts.Metadata
}

// EvidenceVersion hashes the exact durable scope, including ordered source
// attempts, artifact digests, frozen inputs, action, target and workspace.
type Gate struct {
	EvidenceVersion      [sha256.Size]byte
	ID                   string
	Scope                GateScope
	ExpiresMS            int64
	Decision             string
	Feedback             string
	CreatedMS, DecidedMS int64
}

const (
	Approved = "approved"
	Rejected = "rejected"
)

// LatestGate returns a live pending request or settled history. A stale
// pending row never falls back to an older decision. Reading is not approval.
func (s *Store) LatestGate(ctx context.Context, runID, stepID string) (Gate, error) {
	var g Gate
	var scope []byte
	var target string
	var valid bool
	err := s.db.QueryRowContext(ctx, `SELECT id,target,scope,expires_ms,decision,feedback,created_ms,coalesce(decided_ms,0),
 decision<>'pending' OR (expires_ms>CAST(unixepoch('subsec')*1000 AS INTEGER) AND EXISTS (
 SELECT 1 FROM active_gates g WHERE g.run_id=a.run_id AND g.step_id=a.step_id
 AND g.target=a.target AND g.last_sequence=a.sequence))
 FROM approvals a WHERE run_id=? AND step_id=? ORDER BY rowid DESC LIMIT 1`, runID, stepID).
		Scan(&g.ID, &target, &scope, &g.ExpiresMS, &g.Decision, &g.Feedback, &g.CreatedMS, &g.DecidedMS, &valid)
	if err != nil {
		return Gate{}, err
	}
	if !valid || json.Unmarshal(scope, &g.Scope) != nil || g.Scope.RunID != runID || g.Scope.StepID != stepID || g.Scope.Target != target {
		return Gate{}, ErrStale
	}
	g.EvidenceVersion = sha256.Sum256(scope)
	return g, nil
}

// CheckProtectedTarget confirms that the reviewed checkpoint still permits
// dispatch, including cancellation requested before the checkpoint was read.
func (s *Store) CheckProtectedTarget(ctx context.Context, runID, target string, sequence, expiresMS int64) error {
	var valid bool
	err := s.db.QueryRowContext(ctx, `SELECT EXISTS(
 SELECT 1 FROM decision_runs r JOIN step_runs s ON s.run_id=r.run_id AND s.position=r.next_step
 WHERE r.run_id=? AND s.step_id=? AND r.last_sequence=? AND r.status='running' AND s.status='pending'
 AND s.disabled=0 AND s.kind IN ('command','agent') AND ?>CAST(unixepoch('subsec')*1000 AS INTEGER))`,
		runID, target, sequence, expiresMS).Scan(&valid)
	if err != nil {
		return err
	}
	if !valid {
		return ErrStale
	}
	return nil
}

// gateTx pins the checkpoint used by the engine while verifying evidence.
// File reads happen outside SQLite's write lock.
func (s *Store) gateTx(ctx context.Context, scope GateScope, sequence int64) (*sql.Tx, error) {
	if scope.Workspace == (workspace.Fingerprint{}) || scope.Action == "" {
		return nil, ErrStale
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	var ok bool
	err = tx.QueryRowContext(ctx, `SELECT EXISTS(
 SELECT 1 FROM active_gates WHERE run_id=? AND last_sequence=? AND workflow_version_id=? AND step_id=? AND target=?)`,
		scope.RunID, sequence, scope.VersionID, scope.StepID, scope.Target).Scan(&ok)
	if err != nil || !ok {
		tx.Rollback()
		if err != nil {
			return nil, err
		}
		return nil, ErrStale
	}
	return tx, nil
}

// CreateGate replaces a pending request only for changed or expired evidence.
// An old request ID cannot authorize the replacement.
func (s *Store) CreateGate(ctx context.Context, scope GateScope, sequence int64, expires time.Time) (Gate, error) {
	data, err := json.Marshal(scope)
	if err != nil {
		return Gate{}, err
	}
	tx, err := s.gateTx(ctx, scope, sequence)
	if err != nil {
		return Gate{}, err
	}
	defer tx.Rollback()
	now := time.Now().UnixMilli()
	if expires.UnixMilli() <= now {
		return Gate{}, ErrStale
	}
	_, err = tx.ExecContext(ctx, `UPDATE approvals SET decision='superseded',decided_ms=?
 WHERE run_id=? AND step_id=? AND decision='pending' AND (expires_ms<=? OR scope<>? OR sequence<>?)`,
		now, scope.RunID, scope.StepID, now, data, sequence)
	if err != nil {
		return Gate{}, err
	}
	g := Gate{ID: rand.Text(), Scope: scope, EvidenceVersion: sha256.Sum256(data),
		ExpiresMS: expires.UnixMilli(), CreatedMS: now, Decision: "pending"}
	res, err := tx.ExecContext(ctx, `INSERT INTO approvals(id,run_id,step_id,target,scope,sequence,expires_ms,created_ms)
 VALUES(?,?,?,?,?,?,?,?) ON CONFLICT DO NOTHING`, g.ID, scope.RunID, scope.StepID, scope.Target, data, sequence, g.ExpiresMS, now)
	if err = oneRequest(res, err); err != nil {
		return Gate{}, err
	}
	if err = tx.Commit(); err != nil {
		return Gate{}, err
	}
	return g, nil
}

func oneRequest(res sql.Result, err error) error {
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return ErrStale
	}
	return nil
}

// RecordGateDecision commits the verified decision and lifecycle events
// together. Feedback must already be cleared for local persistence.
func (s *Store) RecordGateDecision(ctx context.Context, request Gate, sequence int64, choice, feedback string) error {
	scope := request.Scope
	if choice != Approved && choice != Rejected || !utf8.ValidString(feedback) || len(feedback) > 64<<10 {
		return ErrStale
	}
	data, err := json.Marshal(scope)
	if err != nil {
		return err
	}
	if request.Decision != "pending" || request.EvidenceVersion != sha256.Sum256(data) {
		return ErrStale
	}
	tx, err := s.gateTx(ctx, scope, sequence)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := time.Now().UnixMilli()
	if err = oneRequest(tx.ExecContext(ctx, `UPDATE approvals SET decision=?,feedback=?,decided_ms=?
 WHERE id=? AND run_id=? AND step_id=? AND target=? AND scope=? AND sequence=? AND decision='pending' AND expires_ms=? AND expires_ms>?`,
		choice, feedback, now, request.ID, scope.RunID, scope.StepID, scope.Target, data, sequence, request.ExpiresMS, now)); err != nil {
		return err
	}
	step, run := Completed, Running
	if choice == Rejected {
		step, run = Cancelled, Cancelled
	}
	if _, err = tx.ExecContext(ctx, "UPDATE step_runs SET status=? WHERE run_id=? AND step_id=?", step, scope.RunID, scope.StepID); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, "UPDATE workflow_runs SET status=?,next_step=next_step+? WHERE run_id=?", run, choice == Approved, scope.RunID); err != nil {
		return err
	}
	var emitted []RunEvent
	if err = recordEvent(ctx, tx, &emitted, executor.AttemptKey{RunID: scope.RunID, StepID: scope.StepID}, step); err != nil {
		return err
	}
	if err = recordEvent(ctx, tx, &emitted, executor.AttemptKey{RunID: scope.RunID}, run); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	s.emitEvents(emitted)
	return nil
}
