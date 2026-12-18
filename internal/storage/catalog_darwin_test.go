package storage

import (
	"database/sql"
	"path/filepath"
	"testing"
)

func TestCatalogUpgradePreservesPreferences(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "before.db")
	db, err := sql.Open("sqlite", path)
	requireOK(t, err)
	requireOK(t, migrate(ctx, db, migrations[:5]))
	_, err = db.Exec("UPDATE settings SET max_concurrent_runs=3,notifications=1")
	requireOK(t, err)
	requireOK(t, db.Close())

	s := openTestStore(t, path)
	p, err := s.Preferences(ctx)
	requireOK(t, err)
	if p.MaxConcurrentRuns != 3 || !p.Notifications || p.MaxAttempts != 1 || p.Theme != "system" {
		t.Fatal("upgrade lost preferences", p)
	}
	p.Theme = "dark"
	requireOK(t, s.SetPreferences(ctx, p))
	settings, err := s.LoadSettings(ctx)
	requireOK(t, err)
	if settings.MaxConcurrentRuns != 3 || !settings.Notifications {
		t.Fatal("preferences diverged", settings)
	}
}
