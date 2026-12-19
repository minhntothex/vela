package storage

import (
	"context"
	"crypto/rand"
	"encoding/json"

	"github.com/minhntothex/vela/internal/workflow"
)

// PutWorkflow compares the editor's version before switching the head.
// Immutable versions referenced by existing snapshots survive deletion.
func (s *Store) PutWorkflow(ctx context.Context, id, previous string, d workflow.Definition) (WorkflowVersion, error) {
	data, err := workflow.Marshal(d)
	if err != nil {
		return WorkflowVersion{}, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return WorkflowVersion{}, err
	}
	defer tx.Rollback()
	create := id == "" && previous == ""
	if create {
		id = rand.Text()
	}
	version := rand.Text()
	if _, err = tx.ExecContext(ctx, "INSERT INTO workflow_versions(id,workflow_id,definition_yaml,managed) VALUES(?,?,?,1)", version, id, data); err != nil {
		return WorkflowVersion{}, err
	}
	if create {
		_, err = tx.ExecContext(ctx, "INSERT INTO workflow_catalog(id,version_id) VALUES(?,?)", id, version)
	} else {
		err = oneRequest(tx.ExecContext(ctx, "UPDATE workflow_catalog SET version_id=? WHERE id=? AND version_id=?", version, id, previous))
	}
	if err != nil {
		return WorkflowVersion{}, err
	}
	if err = tx.Commit(); err != nil {
		return WorkflowVersion{}, err
	}
	return WorkflowVersion{WorkflowID: id, ID: version, Definition: d}, nil
}

func (s *Store) CurrentWorkflow(ctx context.Context, id string) (WorkflowVersion, error) {
	var version string
	if err := s.db.QueryRowContext(ctx, "SELECT version_id FROM workflow_catalog WHERE id=?", id).Scan(&version); err != nil {
		return WorkflowVersion{}, err
	}
	return s.LoadWorkflowVersion(ctx, version)
}

func (s *Store) WorkflowHeads(ctx context.Context) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT version_id FROM workflow_catalog ORDER BY rowid")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	ids := []string{}
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

func (s *Store) RemoveWorkflow(ctx context.Context, id, version string) error {
	return oneRequest(s.db.ExecContext(ctx, "DELETE FROM workflow_catalog WHERE id=? AND version_id=?", id, version))
}

type ReviewKey struct {
	ProjectID, WorkflowID, VersionID, Digest string
	Generation                               int64
}

func (s *Store) Generation(ctx context.Context) (int64, error) {
	var n int64
	err := s.db.QueryRowContext(ctx, "SELECT generation FROM settings WHERE id=1").Scan(&n)
	return n, err
}

func (s *Store) RecordReview(ctx context.Context, k ReviewKey) error {
	return oneRequest(s.db.ExecContext(ctx, `INSERT INTO workflow_reviews(project_id,version_id,digest,generation)
 SELECT ?,?,?,generation FROM settings WHERE id=1 AND generation=?
 ON CONFLICT(project_id,version_id) DO UPDATE SET digest=excluded.digest,generation=excluded.generation`, k.ProjectID, k.VersionID, k.Digest, k.Generation))
}

func (s *Store) RevokeReview(ctx context.Context, project, version string) error {
	return oneRequest(s.db.ExecContext(ctx, "DELETE FROM workflow_reviews WHERE project_id=? AND version_id=?", project, version))
}

const reviewed = ` FROM workflow_reviews r JOIN settings s ON s.id=1 AND s.generation=r.generation
 WHERE r.project_id=? AND r.version_id=? AND r.digest=? AND r.generation=?`

func (s *Store) Reviewed(ctx context.Context, k ReviewKey) (bool, error) {
	var ok bool
	err := s.db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1"+reviewed+")", k.ProjectID, k.VersionID, k.Digest, k.Generation).Scan(&ok)
	return ok, err
}

// SaveReviewedSnapshot consumes the exact frozen prompts hashed by the
// application. Fresh UI starts also require the same selection and catalog head.
func (s *Store) SaveReviewedSnapshot(ctx context.Context, k ReviewKey, runID string, f workflow.Frozen) error {
	if f.UIStart && !f.Managed || f.DefaultTimeout < 0 {
		return ErrStale
	}
	data, err := json.Marshal(f)
	if err != nil {
		return err
	}
	return oneRequest(s.db.ExecContext(ctx, `INSERT INTO run_snapshots(run_id,workflow_version_id,frozen_json,project_id,review_digest)
 SELECT ?,r.version_id,?,r.project_id,r.digest`+reviewed+`
 AND (NOT ? OR (s.active_project=r.project_id
 AND EXISTS (SELECT 1 FROM workflow_catalog c WHERE c.id=? AND c.version_id=r.version_id)))`,
		runID, data, k.ProjectID, k.VersionID, k.Digest, k.Generation, f.UIStart, k.WorkflowID))
}

// Legacy fixtures can still supply live context paths. A pre-upgrade
// managed snapshot without fingerprints must never use that fallback.
func (s *Store) AllowsLiveContext(ctx context.Context, versionID string) bool {
	var managed bool
	err := s.db.QueryRowContext(ctx, "SELECT managed FROM workflow_versions WHERE id=?", versionID).Scan(&managed)
	return err == nil && !managed
}
