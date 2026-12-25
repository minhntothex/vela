package app

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/minhntothex/vela/internal/storage"
)

func isolateGitConfig(t *testing.T) string {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	check(t, err)
	home := filepath.Join(root, "home")
	check(t, os.MkdirAll(home, 0o755))
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(home, ".gitconfig"))
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	check(t, os.WriteFile(filepath.Join(home, ".gitconfig"), []byte("[init]\n\tdefaultBranch = main\n"), 0o644))
	return root
}

func runGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = slices.DeleteFunc(os.Environ(), func(e string) bool {
		return strings.HasPrefix(e, "GIT_") && !strings.HasPrefix(e, "GIT_CONFIG_")
	})
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %q: %v\n%s", args, err, out)
	}
}

func TestCommitIdentitiesCRUDAndValidation(t *testing.T) {
	ctx := t.Context()
	m := open(t, filepath.Join(t.TempDir(), "db"))

	genBefore, err := m.db.Generation(ctx)
	check(t, err)

	// Trim and save, plus list order (name, then email).
	b, err := m.SaveCommitIdentity(ctx, storage.CommitIdentity{Name: "  Zoe Example  ", Email: " zoe@example.com "})
	check(t, err)
	if b.ID == "" || b.Name != "Zoe Example" || b.Email != "zoe@example.com" {
		t.Fatalf("unexpected saved identity: %+v", b)
	}
	a2, err := m.SaveCommitIdentity(ctx, storage.CommitIdentity{Name: "Alex Example", Email: "work@example.com"})
	check(t, err)
	a1, err := m.SaveCommitIdentity(ctx, storage.CommitIdentity{Name: "Alex Example", Email: "home@example.com"})
	check(t, err)

	list, err := m.ListCommitIdentities(ctx)
	check(t, err)
	wantOrder := []storage.CommitIdentity{a1, a2, b}
	if !reflect.DeepEqual(list, wantOrder) {
		t.Fatalf("list order = %+v, want %+v", list, wantOrder)
	}

	// Edit preserves ID and updates values.
	b.Name = "  Zoe Updated "
	b.Email = " updated@example.com "
	b, err = m.SaveCommitIdentity(ctx, b)
	check(t, err)
	if b.Name != "Zoe Updated" || b.Email != "updated@example.com" {
		t.Fatalf("edited identity = %+v", b)
	}

	// Duplicate refused with exact sentence.
	if _, err := m.SaveCommitIdentity(ctx, storage.CommitIdentity{Name: "Alex Example", Email: "home@example.com"}); err == nil || err.Error() != "This name and email are already in the list." {
		t.Fatalf("duplicate err = %v", err)
	}

	// Every validation refusal.
	long201 := strings.Repeat("a", 201)
	for _, tc := range []struct {
		name string
		in   storage.CommitIdentity
		want string
	}{
		{"empty name", storage.CommitIdentity{Name: "   ", Email: "a@example.com"}, errIdentityEmpty.Error()},
		{"empty email", storage.CommitIdentity{Name: "Alex", Email: " "}, errIdentityEmpty.Error()},
		{"long name", storage.CommitIdentity{Name: long201, Email: "a@example.com"}, errIdentityTooLong.Error()},
		{"long email", storage.CommitIdentity{Name: "Alex", Email: long201 + "@example.com"}, errIdentityTooLong.Error()},
		{"newline", storage.CommitIdentity{Name: "Alex\nExample", Email: "a@example.com"}, errIdentityChars.Error()},
		{"tab control", storage.CommitIdentity{Name: "Alex", Email: "a\tb@example.com"}, errIdentityChars.Error()},
		{"escape control", storage.CommitIdentity{Name: "Alex\x1b", Email: "a@example.com"}, errIdentityChars.Error()},
		{"angle left", storage.CommitIdentity{Name: "Alex <", Email: "a@example.com"}, errIdentityChars.Error()},
		{"angle right", storage.CommitIdentity{Name: "Alex", Email: "a>@example.com"}, errIdentityChars.Error()},
		{"invalid utf8", storage.CommitIdentity{Name: "Alex\xff", Email: "a@example.com"}, errIdentityChars.Error()},
		{"missing at", storage.CommitIdentity{Name: "Alex", Email: "no-at-sign"}, errIdentityEmail.Error()},
		{"secret", storage.CommitIdentity{Name: "opaque-private-marker", Email: "a@example.com"}, errInvalid.Error()},
	} {
		if _, err := m.SaveCommitIdentity(ctx, tc.in); err == nil || err.Error() != tc.want {
			t.Errorf("%s: got %v, want %q", tc.name, err, tc.want)
		}
	}

	// Stale edit (record removed) tells user to reopen Settings.
	check(t, m.RemoveCommitIdentity(ctx, a2.ID))
	if _, err := m.SaveCommitIdentity(ctx, a2); err == nil || !strings.Contains(err.Error(), "Reopen Settings.") {
		t.Fatalf("stale save err = %v", err)
	}

	// Changing identities must not touch settings.generation.
	genAfter, err := m.db.Generation(ctx)
	check(t, err)
	if genAfter != genBefore {
		t.Fatalf("settings.generation changed from %d to %d", genBefore, genAfter)
	}
}

func TestCommitIdentityProjectForeignKeyAndRemoval(t *testing.T) {
	ctx := t.Context()
	m := open(t, filepath.Join(t.TempDir(), "db"))

	id, err := m.SaveCommitIdentity(ctx, storage.CommitIdentity{Name: "Example Person", Email: "person@example.com"})
	check(t, err)

	// Unknown identity in SaveProject is refused.
	if _, err := m.SaveProject(ctx, storage.Project{Name: "bad", Root: t.TempDir(), CommitIdentityID: "missing"}); err == nil {
		t.Fatal("accepted unknown commit identity")
	}

	p1, err := m.SaveProject(ctx, storage.Project{Name: "atlas", Root: t.TempDir(), CommitIdentityID: id.ID})
	check(t, err)
	p2, err := m.SaveProject(ctx, storage.Project{Name: "beacon", Root: t.TempDir(), CommitIdentityID: id.ID})
	check(t, err)

	// Removal in use names the projects.
	if err := m.RemoveCommitIdentity(ctx, id.ID); err == nil || err.Error() != "Used by atlas and beacon. Choose another identity there first." {
		t.Fatalf("removal in use (2) err = %v", err)
	}

	// Change one project away; removal still blocked by the remaining one.
	p2.CommitIdentityID = ""
	p2, err = m.SaveProject(ctx, p2)
	check(t, err)
	if err := m.RemoveCommitIdentity(ctx, id.ID); err == nil || err.Error() != "Used by atlas. Choose another identity there first." {
		t.Fatalf("removal in use (1) err = %v", err)
	}

	// Change the last project away; removal now succeeds.
	p1.CommitIdentityID = ""
	_, err = m.SaveProject(ctx, p1)
	check(t, err)
	check(t, m.RemoveCommitIdentity(ctx, id.ID))

	// A project without CommitIdentityID omits the field in JSON and keeps its digest.
	data, err := json.Marshal(storage.Project{ID: "project"})
	check(t, err)
	if strings.Contains(string(data), "commitIdentityId") {
		t.Fatalf("unexpected commitIdentityId in JSON: %s", data)
	}
	wantHash := fmt.Sprintf("%x", sha256.Sum256([]byte(`{"id":"project","name":"","root":"","workingDirectory":"","contextFiles":null,"environmentRefs":null,"defaultProfileId":""}`)))
	if gotHash := fmt.Sprintf("%x", sha256.Sum256(data)); gotHash != wantHash {
		t.Fatalf("project JSON hash = %s, want %s (%s)", gotHash, wantHash, data)
	}
}

func TestProjectGitIdentity(t *testing.T) {
	ctx := t.Context()
	root := isolateGitConfig(t)
	m := open(t, filepath.Join(root, "db"))

	// 1. Repository with its own local setting.
	repoWith := filepath.Join(root, "with-ident")
	check(t, os.MkdirAll(repoWith, 0o755))
	runGit(t, repoWith, "init", "-q")
	runGit(t, repoWith, "config", "user.name", "Local Author")
	runGit(t, repoWith, "config", "user.email", "local@example.com")
	pWith, err := m.SaveProject(ctx, storage.Project{Name: "with", Root: repoWith})
	check(t, err)
	got, err := m.ProjectGitIdentity(ctx, pWith.ID)
	check(t, err)
	if !got.Found || got.Name != "Local Author" || got.Email != "local@example.com" {
		t.Fatalf("with local config: got %+v", got)
	}

	// 2. Repository with no identity configured (global config isolated).
	repoNone := filepath.Join(root, "without-ident")
	check(t, os.MkdirAll(repoNone, 0o755))
	runGit(t, repoNone, "init", "-q")
	pNone, err := m.SaveProject(ctx, storage.Project{Name: "none", Root: repoNone})
	check(t, err)
	got, err = m.ProjectGitIdentity(ctx, pNone.ID)
	check(t, err)
	if got.Found || got.Name != "" || got.Email != "" {
		t.Fatalf("without config: got %+v", got)
	}

	// 3. Outside a Git repository (still no global identity).
	outside := filepath.Join(root, "not-a-repo")
	check(t, os.MkdirAll(outside, 0o755))
	pOut, err := m.SaveProject(ctx, storage.Project{Name: "outside", Root: outside})
	check(t, err)
	got, err = m.ProjectGitIdentity(ctx, pOut.ID)
	check(t, err)
	if got.Found || got.Name != "" || got.Email != "" {
		t.Fatalf("outside repo: got %+v", got)
	}
}
