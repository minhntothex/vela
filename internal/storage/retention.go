package storage

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"errors"
)

// No earlier retirement timestamps exist. Start their clock at upgrade,
// never assume that a pre-existing version has already expired.
const retentionSchema = `
CREATE TABLE retired_versions (
 version_id TEXT PRIMARY KEY REFERENCES workflow_versions(id) ON DELETE CASCADE,
 retired_at INTEGER NOT NULL DEFAULT (unixepoch())
) STRICT;
INSERT INTO retired_versions(version_id) SELECT id FROM workflow_versions v
 WHERE managed=1 AND NOT EXISTS(SELECT 1 FROM workflow_catalog c WHERE c.version_id=v.id);
CREATE TRIGGER retire_edit AFTER UPDATE OF version_id ON workflow_catalog BEGIN
 INSERT INTO retired_versions(version_id) VALUES(OLD.version_id);
END;
CREATE TRIGGER retire_delete AFTER DELETE ON workflow_catalog BEGIN
 INSERT INTO retired_versions(version_id) VALUES(OLD.version_id);
END;
CREATE INDEX snapshot_version ON run_snapshots(workflow_version_id);`

type Usage struct {
	DatabaseBytes int64 `json:"databaseBytes"`
	ArtifactBytes int64 `json:"artifactBytes"`
	ArtifactCount int   `json:"artifactCount"`
}

func (s *Store) Usage(ctx context.Context) (Usage, error) {
	var u Usage
	err := s.db.QueryRowContext(ctx, `SELECT (SELECT page_count FROM pragma_page_count)*(SELECT page_size FROM pragma_page_size),
 coalesce(sum(size),0),count(*) FROM artifacts`).Scan(&u.DatabaseBytes, &u.ArtifactBytes, &u.ArtifactCount)
	return u, err
}

type CleanupPlan struct {
	Days   int
	Count  int
	Bytes  int64
	digest [32]byte
}

const expired = `SELECT r.version_id FROM retired_versions r
 JOIN workflow_versions v ON r.version_id=v.id
 WHERE v.managed=1 AND ?>0 AND r.retired_at<=?-?*86400
 AND NOT EXISTS(SELECT 1 FROM workflow_catalog c WHERE c.version_id=v.id)
 AND NOT EXISTS(SELECT 1 FROM run_snapshots s WHERE s.workflow_version_id=v.id)`

// Cleanup confirms the exact eligible set under BEGIN IMMEDIATE. With no
// expected plan it only previews. No filesystem path participates in deletion.
func (s *Store) Cleanup(ctx context.Context, expected *CleanupPlan) (CleanupPlan, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: expected == nil})
	if err != nil {
		return CleanupPlan{}, err
	}
	defer tx.Rollback()
	var p CleanupPlan
	if err = tx.QueryRowContext(ctx, "SELECT retention_days FROM settings WHERE id=1").Scan(&p.Days); err != nil {
		return CleanupPlan{}, err
	}
	var now int64
	if err = tx.QueryRowContext(ctx, "SELECT unixepoch()").Scan(&now); err != nil {
		return CleanupPlan{}, err
	}
	rows, err := tx.QueryContext(ctx, "SELECT id,length(definition_yaml) FROM workflow_versions WHERE id IN ("+expired+") ORDER BY id", p.Days, now, p.Days)
	if err != nil {
		return CleanupPlan{}, err
	}
	defer rows.Close()
	h := sha256.New()
	for rows.Next() {
		var id string
		var n int64
		if err = rows.Scan(&id, &n); err != nil {
			return CleanupPlan{}, err
		}
		h.Write(binary.BigEndian.AppendUint64(nil, uint64(len(id))))
		h.Write([]byte(id))
		p.Count++
		p.Bytes += n
	}
	if err = rows.Err(); err != nil {
		return CleanupPlan{}, err
	}
	copy(p.digest[:], h.Sum(nil))
	if expected == nil {
		return p, nil
	}
	stale := errors.New("cleanup preview expired")
	if p != *expected || p.Count == 0 {
		return CleanupPlan{}, stale
	}
	res, err := tx.ExecContext(ctx, "DELETE FROM workflow_versions WHERE id IN ("+expired+")", p.Days, now, p.Days)
	if err != nil {
		return CleanupPlan{}, err
	}
	if n, err := res.RowsAffected(); err != nil || n != int64(p.Count) {
		return CleanupPlan{}, stale
	}
	return p, tx.Commit()
}

func (s *Store) SetTheme(ctx context.Context, theme string) error {
	_, err := s.db.ExecContext(ctx, "UPDATE settings SET theme=? WHERE id=1", theme)
	return err
}

// KeptAGYAttemptIDs returns every attempt ID whose Antigravity private folder
// still has a reason to stay: it holds its own session ID (with days above 0,
// only while its run had an event in that time), is an unresolved
// uncertain attempt, or belongs to a run that may still be active or resumed.
func (s *Store) KeptAGYAttemptIDs(ctx context.Context, days int) (map[string]bool, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT a.attempt_id
FROM step_attempts a
JOIN workflow_runs r ON r.run_id = a.run_id
WHERE (a.session_id = a.attempt_id AND (?1 = 0 OR EXISTS (SELECT 1 FROM run_events e
        WHERE e.run_id = a.run_id AND julianday(e.recorded_at) > julianday('now') - ?1)))
   OR EXISTS (SELECT 1 FROM workflow_runs c WHERE c.parent_id = a.run_id AND c.status IN ('running', 'paused', 'awaiting_approval', 'interrupted'))
   OR (a.survivor_cleared = 0 AND (a.status IN ('running', 'interrupted') OR a.reason = 'cleanup failed'))
   OR r.status IN ('running', 'paused', 'awaiting_approval', 'interrupted')`, days)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	kept := make(map[string]bool)
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		kept[id] = true
	}
	return kept, rows.Err()
}
