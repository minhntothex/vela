package storage

import (
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/minhntothex/vela/internal/workflow"
)

func TestWorkflowMigrationUpgradeAndRollback(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "vela.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := migrate(ctx, db, migrations[:1]); err != nil {
		t.Fatal(err)
	}
	legacy := &Store{db: db}
	want := Settings{MaxConcurrentRuns: 3, Notifications: true}
	if err := legacy.SaveSettings(ctx, want); err != nil {
		t.Fatal(err)
	}

	// Fail the snapshot migration after its tables have been created.
	broken := []string{migrations[0], migrations[1] + " INSERT INTO missing_table VALUES (1);"}
	if err := migrate(ctx, db, broken); err == nil {
		t.Fatal("broken migration succeeded")
	}
	var tables, version int
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_schema WHERE name IN ('workflow_versions', 'run_snapshots')").
		Scan(&tables); err != nil || tables != 0 {
		t.Fatalf("migration left %d tables: %v", tables, err)
	}
	if err := db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil || version != 1 {
		t.Fatalf("migration left version %d: %v", version, err)
	}
	if got, err := legacy.LoadSettings(ctx); err != nil || got != want {
		t.Fatalf("legacy settings changed after rollback: %+v, %v", got, err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	upgraded := openTestStore(t, path)
	if got, err := upgraded.LoadSettings(ctx); err != nil || got != want {
		t.Fatalf("legacy settings changed after upgrade: %+v, %v", got, err)
	}
	record := WorkflowVersion{ID: "v1", WorkflowID: "workflow", Definition: workflow.Definition{
		Version: 1, Name: "Existing database",
		Steps: []workflow.Step{{ID: "test", Type: workflow.Command, Executable: "true"}},
	}}
	if err := upgraded.SaveWorkflowVersion(ctx, record); err != nil {
		t.Fatal(err)
	}
	got, err := upgraded.LoadWorkflowVersion(ctx, record.ID)
	if err != nil || got.WorkflowID != record.WorkflowID || got.Definition.Name != record.Definition.Name {
		t.Fatalf("version unavailable after migration: %+v, %v", got, err)
	}
}
