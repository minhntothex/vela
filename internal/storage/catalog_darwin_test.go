package storage

import (
	"database/sql"
	"encoding/json"
	"path/filepath"
	"strings"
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

func TestProjectWorktreeByDefault(t *testing.T) {
	ctx := t.Context()
	s := openTestStore(t, filepath.Join(t.TempDir(), "worktree-default.db"))

	saved, err := s.PutProject(ctx, Project{
		Name:              "Atlas",
		Root:              "/synthetic/atlas",
		WorkingDirectory:  ".",
		ContextFiles:      map[string]string{},
		EnvironmentRefs:   []string{},
		WorktreeByDefault: true,
	})
	requireOK(t, err)
	loaded, err := s.Project(ctx, saved.ID)
	requireOK(t, err)
	if !loaded.WorktreeByDefault {
		t.Fatalf("loaded.WorktreeByDefault = false, want true")
	}
	list, err := s.Projects(ctx)
	requireOK(t, err)
	if len(list) != 1 || !list[0].WorktreeByDefault {
		t.Fatalf("Projects() = %+v", list)
	}

	// Clearing WorktreeByDefault omits the field from JSON so projects without it keep their digest.
	saved.WorktreeByDefault = false
	_, err = s.PutProject(ctx, saved)
	requireOK(t, err)
	var raw string
	requireOK(t, s.db.QueryRowContext(ctx, "SELECT config FROM projects WHERE id=?", saved.ID).Scan(&raw))
	if strings.Contains(raw, "worktreeByDefault") {
		t.Fatalf("config JSON unexpectedly contains worktreeByDefault: %s", raw)
	}
	wantBytes, err := json.Marshal(saved)
	requireOK(t, err)
	if raw != string(wantBytes) {
		t.Fatalf("config JSON = %s, want %s", raw, string(wantBytes))
	}
}
