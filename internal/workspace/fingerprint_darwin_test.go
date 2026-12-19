package workspace

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func write(t *testing.T, path, text string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
}

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/usr/bin/git", args...)
	cmd.Dir = dir
	cmd.Env = []string{"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_AUTHOR_NAME=Fixture",
		"GIT_AUTHOR_EMAIL=fixture@example.invalid", "GIT_COMMITTER_NAME=Fixture", "GIT_COMMITTER_EMAIL=fixture@example.invalid"}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("fixture git %s: %v (%s)", args[0], err, out)
	}
	return string(out)
}

func snapshot(t *testing.T, dir string) Fingerprint {
	t.Helper()
	got, err := Capture(t.Context(), dir)
	if err != nil || got == (Fingerprint{}) {
		t.Fatalf("capture: %v", err)
	}
	return got
}

func TestGitChanges(t *testing.T) {
	dir := t.TempDir()
	git(t, dir, "init", "-q")
	file := filepath.Join(dir, "tracked")
	write(t, file, "clean")
	git(t, dir, "add", "tracked")
	git(t, dir, "commit", "-qm", "fixture")
	head := git(t, dir, "rev-parse", "HEAD")
	last := snapshot(t, dir)
	if err := Verify(t.Context(), dir, last); err != nil {
		t.Fatal(err)
	}
	changed := func(reason string) {
		t.Helper()
		if err := Verify(t.Context(), dir, last); err != ErrChanged {
			t.Fatalf("%s: got %v", reason, err)
		}
		last = snapshot(t, dir)
	}
	write(t, file, "dirty")
	changed("dirty")
	info, err := os.Stat(file)
	if err != nil {
		t.Fatal(err)
	}
	write(t, file, "other")
	if err := os.Chtimes(file, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	changed("same size and timestamp while already dirty")
	git(t, dir, "add", "tracked")
	changed("index alone")
	untracked := filepath.Join(dir, "new\nfile")
	write(t, untracked, "one")
	changed("untracked")
	write(t, untracked, "two")
	changed("untracked content")
	if err := os.Remove(untracked); err != nil {
		t.Fatal(err)
	}
	changed("untracked removal")
	if head != git(t, dir, "rev-parse", "HEAD") {
		t.Fatal("HEAD moved unexpectedly")
	}
	git(t, dir, "commit", "-qm", "stage")
	changed("HEAD only")
	git(t, dir, "checkout", "-qb", "another")
	changed("branch with same commit")
}

func TestGitUnbornHead(t *testing.T) {
	dir := t.TempDir()
	git(t, dir, "init", "-q")

	last := snapshot(t, dir)
	if err := Verify(t.Context(), dir, last); err != nil {
		t.Fatalf("unborn repo verify: %v", err)
	}
	changed := func(reason string) {
		t.Helper()
		if err := Verify(t.Context(), dir, last); err != ErrChanged {
			t.Fatalf("%s: got %v, want ErrChanged", reason, err)
		}
		last = snapshot(t, dir)
	}

	file := filepath.Join(dir, "readme.txt")
	write(t, file, "hello")
	changed("untracked file in unborn repo")

	git(t, dir, "add", "readme.txt")
	changed("staged file in unborn repo")

	git(t, dir, "checkout", "-qb", "feature")
	changed("unborn branch rename")

	git(t, dir, "commit", "-qm", "initial")
	changed("first commit from unborn head")

	// Corrupt HEAD in an unborn repo must still fail closed with ErrUnverified.
	corrupt := t.TempDir()
	git(t, corrupt, "init", "-q")
	write(t, filepath.Join(corrupt, ".git", "HEAD"), "not-a-valid-ref\n")
	if got, err := Capture(t.Context(), corrupt); err != ErrUnverified || got != (Fingerprint{}) {
		t.Fatalf("corrupt HEAD: got=%x err=%v, want ErrUnverified", got, err)
	}
}

func TestGitMetadataLinks(t *testing.T) {
	for _, tc := range []struct {
		name, target, through string
	}{
		{"file", ".git/local-note", "note"},
		{"directory", ".git", "note/local-note"},
		{"chain", "middle", "note"},
		{"case alias", ".GiT/local-note", "note"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			git(t, dir, "init", "-q")
			git(t, dir, "commit", "--allow-empty", "-qm", "fixture")
			hidden := filepath.Join(dir, ".git", "local-note")
			write(t, hidden, "first")
			before := snapshot(t, dir)
			if tc.name == "chain" {
				if err := os.Symlink(".git/local-note", filepath.Join(dir, "middle")); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.Symlink(tc.target, filepath.Join(dir, "note")); err != nil {
				t.Fatal(err)
			}
			check := func(want string) {
				t.Helper()
				got, err := os.ReadFile(filepath.Join(dir, tc.through))
				if tc.name == "case alias" && os.IsNotExist(err) {
					t.Log("case-sensitive volume: alias is dangling")
					return
				}
				if err != nil || string(got) != want {
					t.Fatalf("fixture link did not expose expected bytes: %v", err)
				}
			}
			check("first")
			got, err := Capture(t.Context(), dir)
			write(t, hidden, "later")
			check("later")
			if err == nil && Verify(t.Context(), dir, got) == nil {
				t.Fatal("accepted stale bytes exposed through Git metadata")
			}
			if err != ErrUnverified || got != (Fingerprint{}) || Verify(t.Context(), dir, before) != ErrUnverified {
				t.Fatal("Git metadata link must block capture and verification")
			}
		})
	}
}

func TestGitInternalLinks(t *testing.T) {
	dir := t.TempDir()
	git(t, dir, "init", "-q")
	git(t, dir, "commit", "--allow-empty", "-qm", "fixture")
	if err := os.Mkdir(filepath.Join(dir, "docs"), 0700); err != nil {
		t.Fatal(err)
	}
	note := filepath.Join(dir, "docs", "note")
	write(t, note, "first")
	for link, target := range map[string]string{"notes": "docs", "docs/current": "../notes/note"} {
		if err := os.Symlink(target, filepath.Join(dir, link)); err != nil {
			t.Fatal(err)
		}
	}
	before := snapshot(t, dir)
	write(t, filepath.Join(dir, ".git", "local-note"), "unrelated")
	if err := Verify(t.Context(), dir, before); err != nil {
		t.Fatalf("safe internal links: %v", err)
	}
	write(t, note, "later")
	if err := Verify(t.Context(), dir, before); err != ErrChanged {
		t.Fatalf("linked content: %v", err)
	}
}

func TestLocalEvidence(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "data")
	write(t, file, "unchanged")
	link := filepath.Join(dir, "link")
	if err := os.Symlink("data", link); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(t.TempDir(), "alias")
	if err := os.Symlink(dir, alias); err != nil {
		t.Fatal(err)
	}
	first := snapshot(t, dir)
	if err := Verify(t.Context(), alias, first); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(file, 0700); err != nil {
		t.Fatal(err)
	}
	if err := Verify(t.Context(), dir, first); err != ErrChanged {
		t.Fatalf("mode change: %v", err)
	}
	second := snapshot(t, dir)
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("./data", link); err != nil {
		t.Fatal(err)
	}
	if err := Verify(t.Context(), dir, second); err != ErrChanged {
		t.Fatalf("link change: %v", err)
	}
}

func TestUnverifiable(t *testing.T) {
	dir := t.TempDir()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := Verify(t.Context(), dir, Fingerprint{}); err != ErrUnverified {
		t.Fatal("accepted empty evidence")
	}
	first := snapshot(t, dir)
	if err := Verify(ctx, dir, first); err != ErrUnverified {
		t.Fatal("accepted cancelled scan")
	}
	for _, path := range []string{"", ".", filepath.Join(dir, "missing")} {
		if _, err := Acquire(path, "run", nil, nil); err != ErrUnverified {
			t.Fatalf("invalid lease: %v", err)
		}
		if err := Verify(t.Context(), path, first); err != ErrUnverified {
			t.Fatalf("invalid path: %v", err)
		}
	}
	if _, err := Acquire(dir, "   ", nil, nil); err != ErrUnverified {
		t.Fatal("accepted blank run")
	}
	for _, tc := range []struct {
		name   string
		create func(string) error
	}{
		{"broken git", func(dir string) error { return os.Mkdir(filepath.Join(dir, ".git"), 0700) }},
		{"fifo", func(dir string) error { return syscall.Mkfifo(filepath.Join(dir, "pipe"), 0600) }},
		{"escape", func(dir string) error { return os.Symlink(t.TempDir(), filepath.Join(dir, "outside")) }},
		{"missing target", func(dir string) error { return os.Symlink("absent", filepath.Join(dir, "link")) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			before := snapshot(t, root)
			if err := tc.create(root); err != nil {
				t.Fatal(err)
			}
			if err := Verify(t.Context(), root, before); err != ErrUnverified {
				t.Fatalf("expected unverifiable, got %v", err)
			}
			if got, err := Capture(t.Context(), root); err != ErrUnverified || got != (Fingerprint{}) {
				t.Fatal("returned partial evidence")
			}
		})
	}
}
