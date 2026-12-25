package gitrepo

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

var tester = Identity{Name: "Test", Email: "test@example.com"}

// hermetic gives Git a home and a configuration of its own, without an identity.
func hermetic(t *testing.T) string {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(root, "home")
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(home, ".gitconfig"))
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	write(t, filepath.Join(home, ".gitconfig"), "[init]\n\tdefaultBranch = main\n[protocol \"file\"]\n\tallow = always\n")
	return root
}

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func script(t *testing.T, path, body string) {
	t.Helper()
	write(t, path, "#!/bin/sh\n"+body+"\n")
	if err := os.Chmod(path, 0o755); err != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// plain runs Git as a user would, for fixtures and to check the results.
func plain(dir string, args ...string) (string, error) {
	cmd := exec.Command(gitPath, args...)
	cmd.Dir = dir
	cmd.Env = slices.DeleteFunc(os.Environ(), func(e string) bool {
		return strings.HasPrefix(e, "GIT_") && !strings.HasPrefix(e, "GIT_CONFIG_") && !strings.HasPrefix(e, "GIT_ASKPASS=")
	})
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		err = errors.New(err.Error() + ": " + stderr.String())
	}
	return strings.TrimSuffix(string(out), "\n"), err
}

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := plain(dir, append([]string{"-c", "user.name=Fixture", "-c", "user.email=fixture@example.com"}, args...)...)
	if err != nil {
		t.Fatalf("git %q: %v", args, err)
	}
	return out
}

// newRepo makes a repository at root/repo with one commit of files.
func newRepo(t *testing.T, root string, files map[string]string) string {
	t.Helper()
	dir := filepath.Join(root, "repo")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	git(t, dir, "init", "-q")
	for name, content := range files {
		write(t, filepath.Join(dir, name), content)
	}
	git(t, dir, "add", "-A")
	git(t, dir, "commit", "-qm", "base")
	return dir
}

// addWorktree makes the worktree of a run from the repository's current commit.
func addWorktree(t *testing.T, root, dir string) Worktree {
	t.Helper()
	repo, err := Open(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	wt, err := Add(context.Background(), repo, filepath.Join(root, "data", "worktrees", "run1"), BranchName("flow", "run1"), repo.Head)
	if err != nil {
		t.Fatal(err)
	}
	return wt
}

func prepare(t *testing.T, wt Worktree, secrets ...string) Change {
	t.Helper()
	change, err := Prepare(context.Background(), wt, secrets)
	if err != nil {
		t.Fatal(err)
	}
	return change
}

func approval(c Change) Approval { return Approval{c.Base, c.Parent, c.Branch, c.Tree} }

func wantError(t *testing.T, err, want error, path string) {
	t.Helper()
	if !errors.Is(err, want) {
		t.Fatalf("error %v, want %v", err, want)
	}
	var failed *Error
	if path != "" && (!errors.As(err, &failed) || failed.Path != path) {
		t.Fatalf("error %v, want path %q", err, path)
	}
}

// snapshot is every file under dir with its mode and content.
func snapshot(t *testing.T, dir string) map[string]string {
	t.Helper()
	files := map[string]string{}
	err := filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		var content []byte
		if info.Mode()&os.ModeSymlink != 0 {
			target, err := os.Readlink(path)
			if err != nil {
				return err
			}
			content = []byte(target)
		} else if content, err = os.ReadFile(path); err != nil {
			return err
		}
		relative, err := filepath.Rel(dir, path)
		files[relative] = info.Mode().String() + " " + string(content)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}
