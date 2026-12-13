package storage

import (
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"modernc.org/sqlite"
	sqlitelib "modernc.org/sqlite/lib"
)

func openTestStore(t *testing.T, path string) *Store {
	t.Helper()
	s, err := Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	})
	return s
}

func TestSettingsReopen(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "Vela Δ", "local ?#%.db")
	s, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 {
		t.Fatalf("expected private database file, got %v", info.Mode())
	}
	if got, err := s.LoadSettings(ctx); err != nil || got != (Settings{MaxConcurrentRuns: 1}) {
		t.Fatalf("fresh settings = %+v, err = %v", got, err)
	}
	want := Settings{MaxConcurrentRuns: 3, Notifications: true}
	if err := s.SaveSettings(ctx, want); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveSettings(ctx, Settings{}); err == nil {
		t.Fatal("accepted zero concurrency")
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	reopened := openTestStore(t, path)
	if got, err := reopened.LoadSettings(ctx); err != nil || got != want {
		t.Fatalf("reopened settings = %+v, err = %v", got, err)
	}
}

func TestForeignKeysOnEveryConnection(t *testing.T) {
	ctx := t.Context()
	s := openTestStore(t, filepath.Join(t.TempDir(), "vela.db"))
	// Hold both leases to force the pool to open distinct connections.
	for range 2 {
		conn, err := s.db.Conn(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		if _, err := conn.ExecContext(ctx, `
			CREATE TEMP TABLE parent (id INTEGER PRIMARY KEY);
			CREATE TEMP TABLE child (parent_id INTEGER REFERENCES parent(id));`); err != nil {
			t.Fatal(err)
		}
		_, err = conn.ExecContext(ctx, "INSERT INTO child VALUES (1)")
		var constraint *sqlite.Error
		if !errors.As(err, &constraint) || constraint.Code() != sqlitelib.SQLITE_CONSTRAINT_FOREIGNKEY {
			t.Fatalf("expected foreign key violation, got %v", err)
		}
	}
}

func TestFailedMigrationRollsBack(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "vela.db")
	s, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	want := Settings{MaxConcurrentRuns: 4}
	if err := s.SaveSettings(ctx, want); err != nil {
		t.Fatal(err)
	}
	steps := append([]string{}, migrations...)
	steps = append(steps,
		"UPDATE settings SET max_concurrent_runs = 2; CREATE TABLE pending (id INTEGER);",
		"INSERT INTO missing_table VALUES (1)",
	)
	if err := migrate(ctx, s.db, steps); err == nil {
		t.Fatal("invalid migration succeeded")
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	reopened := openTestStore(t, path)
	if got, err := reopened.LoadSettings(ctx); err != nil || got != want {
		t.Fatalf("previous settings lost: %+v, err = %v", got, err)
	}
	var version int
	if err := reopened.db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil || version != len(migrations) {
		t.Fatalf("version = %d, err = %v", version, err)
	}
	var name string
	err = reopened.db.QueryRowContext(ctx, "SELECT name FROM sqlite_schema WHERE name = 'pending'").Scan(&name)
	if !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("unexpected schema after rollback: %q, err = %v", name, err)
	}
}
