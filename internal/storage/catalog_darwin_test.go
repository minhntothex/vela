package storage

import (
	"database/sql"
	"path/filepath"
	"testing"
)

// v1.4.3 and earlier kept a selected project. The column stays, unused, and
// must not stand in the way of removing that project.
func TestUpgradeWithSelectedProject(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "selected.db")
	db, err := sql.Open("sqlite", path)
	requireOK(t, err)
	requireOK(t, migrate(ctx, db, migrations[:11]))
	_, err = db.Exec(`INSERT INTO projects(id,root,config) VALUES('p','/synthetic','{"id":"p","name":"Old","root":"/synthetic"}');
		UPDATE settings SET active_project='p'`)
	requireOK(t, err)
	requireOK(t, db.Close())

	s := openTestStore(t, path)
	projects, err := s.Projects(ctx)
	requireOK(t, err)
	if len(projects) != 1 || projects[0].ID != "p" {
		t.Fatal(projects)
	}
	requireOK(t, s.RemoveProject(ctx, "p"))
	var selected sql.NullString
	requireOK(t, s.db.QueryRowContext(ctx, "SELECT active_project FROM settings WHERE id=1").Scan(&selected))
	if projects, err = s.Projects(ctx); err != nil || len(projects) != 0 || selected.Valid {
		t.Fatal("project left behind", projects, selected, err)
	}
}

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

func TestCommitIdentitiesUpgradeFromV13KeepsProjects(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "v13.db")
	db, err := sql.Open("sqlite", path)
	requireOK(t, err)
	requireOK(t, migrate(ctx, db, migrations[:13]))
	_, err = db.Exec(`INSERT INTO projects(id,root,config) VALUES('p1','/synthetic','{"id":"p1","name":"Atlas","root":"/synthetic","workingDirectory":".","contextFiles":{},"environmentRefs":[],"defaultProfileId":""}')`)
	requireOK(t, err)
	requireOK(t, db.Close())

	s := openTestStore(t, path)
	projects, err := s.Projects(ctx)
	requireOK(t, err)
	if len(projects) != 1 || projects[0].ID != "p1" || projects[0].Name != "Atlas" || projects[0].CommitIdentityID != "" {
		t.Fatalf("upgraded projects = %+v", projects)
	}
	identities, err := s.CommitIdentities(ctx)
	requireOK(t, err)
	if len(identities) != 0 {
		t.Fatalf("unexpected identities = %+v", identities)
	}
}
