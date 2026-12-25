package app

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/minhntothex/vela/internal/storage"
)

func TestLocalDetection(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	dir := t.TempDir()
	binary := filepath.Join(dir, "codex")
	check(t, exec.CommandContext(ctx, "go", "build", "-mod=readonly", "-o", binary, "../../testdata/agentcli").Run())
	// Run the newly built binary once under ctx so macOS first-launch
	// verification does not consume process.Probe's 5s timeout under load.
	check(t, exec.CommandContext(ctx, binary, "--version").Run())
	m := open(t, filepath.Join(dir, "db"))
	alias := filepath.Join(dir, "alias")
	check(t, os.Symlink(binary, alias))
	save := func(name, agent, path string) string {
		p, err := m.SaveProfile(ctx, storage.Profile{Name: name, Agent: agent, Executable: path})
		check(t, err)
		return p.ID
	}
	explicit := save("Explicit", "codex", binary)
	linked := save("Linked", "codex", alias)
	save("Different", "codex", "/usr/bin/true")
	save("Missing", "codex", filepath.Join(dir, "missing"))
	for _, agent := range []string{"codex", "claude"} {
		t.Run(agent, func(t *testing.T) {
			t.Setenv("VELA_FIXTURE_MODE", agent+"-success")
			profile := storage.Profile{Name: agent, Agent: agent, Executable: binary}
			if agent == "codex" {
				profile.Executable = ""
				t.Setenv("PATH", dir)
			}
			p, err := m.SaveProfile(ctx, profile)
			check(t, err)
			approved := false
			called := false
			l := NewLocal(m, func(_ context.Context, name, path string, names bool) bool {
				called = true
				resolved, err := filepath.EvalSymlinks(binary)
				check(t, err)
				if name != agent || path != resolved || names {
					t.Fatal("wrong check target")
				}
				return approved
			})
			if _, err := l.DetectProfile(ctx, binary); err == nil || called {
				t.Fatal("accepted executable instead of saved profile")
			}
			if _, err := l.DetectProfile(ctx, p.ID); err == nil || !called {
				t.Fatal("bypassed native review")
			}
			approved = true
			d, err := l.DetectProfile(ctx, p.ID)
			check(t, err)
			want := []string{p.ID}
			if agent == "codex" {
				want = append(want, explicit, linked)
			}
			if !slices.Equal(d.ProfileIDs, want) {
				t.Fatalf("wrong profiles for %s: got %v, want %v", agent, d.ProfileIDs, want)
			}
			if d.Interrupt != "Available" || d.Questions != "Unknown" {
				t.Fatal(d)
			}
			if agent == "codex" && (d.Version != "0.177.3" || d.Authentication != "Unknown" || d.Permissions != "Unavailable") {
				t.Fatal(d)
			}
			if agent == "claude" && (d.Version != "2.1.346" || d.Authentication != "Available") {
				t.Fatal(d)
			}
		})
	}
}

func TestLocalReopenAndCleanup(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "db")
	m := open(t, path)
	root := t.TempDir()
	// A file of the user's, which cleanup must leave alone.
	notes := filepath.Join(root, "notes.txt")
	check(t, os.WriteFile(notes, []byte("kept"), 0600))
	p, err := m.SaveProject(ctx, storage.Project{Name: "Demo", Root: root})
	check(t, err)
	settings, err := m.Settings(ctx)
	check(t, err)
	if settings.RetentionDays != 0 || settings.MaxAttempts != 1 || settings.Notifications {
		t.Fatal(settings)
	}
	w, err := m.ImportWorkflow(ctx, sample(t))
	check(t, err)
	check(t, m.RemoveWorkflow(ctx, w.ID, w.VersionID))
	l := NewLocal(m, nil)
	preview, err := l.PreviewCleanup(ctx)
	check(t, err)
	if preview.Token != "" || preview.Versions != 0 || l.ConfirmCleanup(ctx, "", true) == nil {
		t.Fatal(preview)
	}
	settings.RetentionDays = 1
	settings.TimeoutSeconds = 25
	check(t, m.SaveSettings(ctx, settings))
	check(t, l.SetTheme(ctx, "dark"))
	check(t, m.db.Close())
	// Age only this test database, never application data.
	ageFixture(t, path)
	m = open(t, path)
	l = NewLocal(m, nil)
	if got, err := m.db.Project(ctx, p.ID); err != nil || got.Name != "Demo" || got.Root != p.Root {
		t.Fatal(got, err)
	}
	settings.Theme = "dark"
	if got, err := m.Settings(ctx); err != nil || got != settings {
		t.Fatal(got, err)
	}
	u, err := l.StorageUsage(ctx)
	check(t, err)
	if u.DatabaseBytes <= 0 {
		t.Fatal(u)
	}
	preview, err = l.PreviewCleanup(ctx)
	check(t, err)
	if preview.Versions != 1 || preview.Token == "" || preview.Bytes <= 0 {
		t.Fatal(preview)
	}
	if l.ConfirmCleanup(ctx, "invalid", true) == nil || l.ConfirmCleanup(ctx, preview.Token, false) == nil || l.ConfirmCleanup(ctx, preview.Token, true) == nil {
		t.Fatal("invalid confirmation")
	}
	if _, err = m.db.LoadWorkflowVersion(ctx, w.VersionID); err != nil {
		t.Fatal(err)
	}
	preview, err = l.PreviewCleanup(ctx)
	check(t, err)
	check(t, l.ConfirmCleanup(ctx, preview.Token, true))
	if l.ConfirmCleanup(ctx, preview.Token, true) == nil {
		t.Fatal("reused token")
	}
	if _, err = m.db.LoadWorkflowVersion(ctx, w.VersionID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
	if got, err := m.db.Project(ctx, p.ID); err != nil || got.Name != "Demo" || got.Root != p.Root {
		t.Fatal("project modified", got, err)
	}
	if kept, err := os.ReadFile(notes); err != nil || string(kept) != "kept" {
		t.Fatal("cleanup touched the project folder", err)
	}
}
func ageFixture(t *testing.T, path string) {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	check(t, err)
	defer db.Close()
	_, err = db.Exec("UPDATE retired_versions SET retired_at=0")
	check(t, err)
}
