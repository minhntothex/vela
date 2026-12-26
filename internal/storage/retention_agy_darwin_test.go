package storage

import (
	"path/filepath"
	"testing"
)

func TestKeptAGYSessionsFollowRetention(t *testing.T) {
	s := openTestStore(t, filepath.Join(t.TempDir(), "vela.db"))
	defer s.Close()
	// Only the columns that the query reads matter here.
	for _, q := range []string{
		"PRAGMA foreign_keys=OFF",
		"DROP TRIGGER require_workflow_review",
		"INSERT INTO workflow_runs(run_id,status) VALUES('old','completed'),('new','completed'),('parent','completed')",
		"INSERT INTO workflow_runs(run_id,status,parent_id) VALUES('child','paused','parent')",
		"INSERT INTO step_attempts(run_id,step_id,attempt_id,status,session_id) VALUES('old','s','A','completed','A'),('new','s','B','completed','B'),('parent','s','C','completed','C')",
		"INSERT INTO run_events(run_id,sequence,status,recorded_at) VALUES('old',1,'completed',strftime('%Y-%m-%dT%H:%M:%fZ','now','-8 days')),('new',1,'completed',strftime('%Y-%m-%dT%H:%M:%fZ','now','-6 days')),('parent',1,'completed',strftime('%Y-%m-%dT%H:%M:%fZ','now','-8 days'))",
	} {
		if _, err := s.db.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	for days, old := range map[int]bool{0: true, 7: false} {
		kept, err := s.KeptAGYAttemptIDs(t.Context(), days)
		if err != nil {
			t.Fatal(err)
		}
		if kept["A"] != old || !kept["B"] || !kept["C"] {
			t.Fatalf("%d days: %v", days, kept)
		}
	}
}
