package storage

import (
	"context"
	"crypto/rand"
	"strings"
	"time"

	"github.com/minhntothex/vela/internal/executor"
)

// Permission identifies one inbound provider request. RequestID must retain
// its wire type (for example numeric 0 and string "0" are distinct).
type Permission struct {
	ID                  string
	Key                 executor.AttemptKey
	Provider, RequestID string
	ExpiresMS           int64
}

const activeAgent = `EXISTS (
 SELECT 1 FROM decision_runs r JOIN step_runs s ON s.run_id=r.run_id AND s.position=r.next_step
 JOIN step_attempts a ON a.run_id=r.run_id AND a.step_id=s.step_id
 WHERE r.run_id=? AND s.step_id=? AND a.attempt_id=? AND s.kind='agent'
 AND r.status='running' AND s.status='running' AND a.status='running'
 AND a.rowid=(SELECT max(rowid) FROM step_attempts WHERE run_id=r.run_id AND step_id=s.step_id))`

func (s *Store) OpenPermission(ctx context.Context, key executor.AttemptKey, provider, requestID string, expires time.Time) (Permission, error) {
	if strings.TrimSpace(requestID) == "" || strings.TrimSpace(key.AttemptID) == "" {
		return Permission{}, ErrStale
	}
	snap, err := s.LoadRunSnapshot(ctx, key.RunID)
	if err != nil {
		return Permission{}, err
	}
	matched := false
	for _, step := range snap.Version.Definition.Steps {
		if step.ID == key.StepID && step.Agent != "" && step.Agent == provider {
			matched = true
			break
		}
	}
	if !matched {
		return Permission{}, ErrStale
	}
	p := Permission{ID: rand.Text(), Key: key, Provider: provider, RequestID: requestID, ExpiresMS: expires.UnixMilli()}
	err = oneRequest(s.db.ExecContext(ctx, `INSERT INTO permission_requests
 (id,run_id,step_id,attempt_id,provider,request_id,expires_ms,created_ms)
 SELECT ?,?,?,?,?,?,?,CAST(unixepoch('subsec')*1000 AS INTEGER)
 WHERE ?>CAST(unixepoch('subsec')*1000 AS INTEGER) AND `+activeAgent+` ON CONFLICT DO NOTHING`,
		p.ID, key.RunID, key.StepID, key.AttemptID, provider, requestID, p.ExpiresMS, p.ExpiresMS, key.RunID, key.StepID, key.AttemptID))
	if err != nil {
		return Permission{}, err
	}
	return p, nil
}

const pendingPermission = ` WHERE id=? AND run_id=? AND step_id=? AND attempt_id=? AND provider=? AND request_id=? AND decision='pending'
 AND expires_ms=? AND expires_ms>CAST(unixepoch('subsec')*1000 AS INTEGER) AND ` + activeAgent

// PermissionPending is for display only. AnswerPermission repeats this check
// inside the write statement.
func (s *Store) PermissionPending(ctx context.Context, p Permission) (bool, error) {
	k := p.Key
	var pending bool
	err := s.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM permission_requests`+pendingPermission+`)`,
		p.ID, k.RunID, k.StepID, k.AttemptID, p.Provider, p.RequestID, p.ExpiresMS, k.RunID, k.StepID, k.AttemptID).Scan(&pending)
	return pending, err
}

// AnswerPermission consumes exactly one live request. A nil error records
// consent or denial only. It says nothing about delivery or tool completion.
func (s *Store) AnswerPermission(ctx context.Context, p Permission, allow bool) error {
	decision := "denied"
	if allow {
		decision = "allowed"
	}
	k := p.Key
	return oneRequest(s.db.ExecContext(ctx, `UPDATE permission_requests SET decision=?,decided_ms=CAST(unixepoch('subsec')*1000 AS INTEGER)`+pendingPermission,
		decision, p.ID, k.RunID, k.StepID, k.AttemptID, p.Provider, p.RequestID, p.ExpiresMS, k.RunID, k.StepID, k.AttemptID))
}

// ClosePermission withdraws a request while its attempt can still be running.
func (s *Store) ClosePermission(ctx context.Context, p Permission) error {
	return oneRequest(s.db.ExecContext(ctx, `UPDATE permission_requests SET decision='cancelled',decided_ms=CAST(unixepoch('subsec')*1000 AS INTEGER)
 WHERE id=? AND run_id=? AND step_id=? AND attempt_id=? AND provider=? AND request_id=? AND decision='pending'`,
		p.ID, p.Key.RunID, p.Key.StepID, p.Key.AttemptID, p.Provider, p.RequestID))
}
