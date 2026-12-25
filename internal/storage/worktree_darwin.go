package storage

import "context"

// ActiveWorktreeRuns returns run IDs sharing worktree root whose status is not
// completed, failed, or cancelled.
func (s *Store) ActiveWorktreeRuns(ctx context.Context, root string) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT r.run_id
 FROM workflow_runs r JOIN run_snapshots rs USING(run_id)
 WHERE json_extract(rs.frozen_json, '$.Worktree.Root') = ?
   AND r.status NOT IN ('completed', 'failed', 'cancelled')
 ORDER BY r.rowid`, root)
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

// KnownWorktreeRoots returns the set of worktree root paths referenced by any
// stored run snapshot.
func (s *Store) KnownWorktreeRoots(ctx context.Context) (map[string]bool, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT DISTINCT json_extract(frozen_json, '$.Worktree.Root')
 FROM run_snapshots
 WHERE json_extract(frozen_json, '$.Worktree.Root') IS NOT NULL`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	roots := make(map[string]bool)
	for rows.Next() {
		var root string
		if err := rows.Scan(&root); err != nil {
			return nil, err
		}
		if root != "" {
			roots[root] = true
		}
	}
	return roots, rows.Err()
}
