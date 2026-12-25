package storage

import (
	"context"
	"database/sql"
)

// RunCommit is one approved commit made by Vela for a run.
type RunCommit struct {
	CommitHash string `json:"commitHash"`
	ParentHash string `json:"parentHash"`
	TreeHash   string `json:"treeHash"`
	Branch     string `json:"branch"`
	Name       string `json:"name"`
	Email      string `json:"email"`
	Message    string `json:"message"`
	CreatedAt  string `json:"createdAt"`
}

// RunPush is one push attempt made by Vela for a run.
type RunPush struct {
	CommitHash  string `json:"commitHash"`
	Branch      string `json:"branch"`
	Remote      string `json:"remote"`
	URL         string `json:"url"`
	Result      string `json:"result"`
	FailureKind string `json:"failureKind,omitempty"`
	CreatedAt   string `json:"createdAt"`
}

// RecordRunCommit inserts one approved commit record for runID.
func (s *Store) RecordRunCommit(ctx context.Context, runID string, c RunCommit) (RunCommit, error) {
	err := s.db.QueryRowContext(ctx, `INSERT INTO run_commits(
 run_id,commit_hash,parent_hash,tree_hash,branch,author_name,author_email,message
) VALUES(?,?,?,?,?,?,?,?) RETURNING created_at`,
		runID, c.CommitHash, c.ParentHash, c.TreeHash, c.Branch, c.Name, c.Email, c.Message,
	).Scan(&c.CreatedAt)
	return c, err
}

// RecordRunPush inserts one push record for runID.
func (s *Store) RecordRunPush(ctx context.Context, runID string, p RunPush) (RunPush, error) {
	err := s.db.QueryRowContext(ctx, `INSERT INTO run_pushes(
 run_id,commit_hash,branch,remote,remote_url,result,failure_kind
) VALUES(?,?,?,?,?,?,?) RETURNING created_at`,
		runID, p.CommitHash, p.Branch, p.Remote, p.URL, p.Result, p.FailureKind,
	).Scan(&p.CreatedAt)
	return p, err
}

// ListRunCommits returns approved commits recorded for runID in creation order.
func (s *Store) ListRunCommits(ctx context.Context, runID string) ([]RunCommit, error) {
	return listRunCommits(ctx, s.db, runID)
}

// ListRunPushes returns push attempts recorded for runID in creation order.
func (s *Store) ListRunPushes(ctx context.Context, runID string) ([]RunPush, error) {
	return listRunPushes(ctx, s.db, runID)
}

type queryable interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

func listRunCommits(ctx context.Context, q queryable, runID string) ([]RunCommit, error) {
	rows, err := q.QueryContext(ctx, `SELECT commit_hash,parent_hash,tree_hash,branch,author_name,author_email,message,created_at
 FROM run_commits WHERE run_id=? ORDER BY id`, runID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []RunCommit
	for rows.Next() {
		var c RunCommit
		if err := rows.Scan(&c.CommitHash, &c.ParentHash, &c.TreeHash, &c.Branch, &c.Name, &c.Email, &c.Message, &c.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func listRunPushes(ctx context.Context, q queryable, runID string) ([]RunPush, error) {
	rows, err := q.QueryContext(ctx, `SELECT commit_hash,branch,remote,remote_url,result,failure_kind,created_at
 FROM run_pushes WHERE run_id=? ORDER BY id`, runID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []RunPush
	for rows.Next() {
		var p RunPush
		if err := rows.Scan(&p.CommitHash, &p.Branch, &p.Remote, &p.URL, &p.Result, &p.FailureKind, &p.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}
