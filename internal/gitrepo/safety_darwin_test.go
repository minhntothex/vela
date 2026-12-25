package gitrepo

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestNoHookRuns(t *testing.T) {
	hooks := []string{
		"pre-commit", "prepare-commit-msg", "commit-msg", "post-commit", "post-checkout", "post-index-change",
		"reference-transaction", "pre-push", "pre-auto-gc", "post-rewrite",
	}
	for _, place := range []string{"repository", "global"} {
		t.Run(place, func(t *testing.T) {
			root := hermetic(t)
			ctx := context.Background()
			dir := newRepo(t, root, map[string]string{"a": "a\n"})
			remote := filepath.Join(root, "remote.git")
			git(t, root, "init", "-q", "--bare", remote)
			git(t, dir, "remote", "add", "origin", remote)
			marker := filepath.Join(root, "ran")
			folder := filepath.Join(dir, ".git", "hooks")
			if place == "global" {
				folder = filepath.Join(root, "hooks")
				git(t, dir, "config", "--global", "core.hooksPath", folder)
			}
			for _, hook := range hooks {
				script(t, filepath.Join(folder, hook), "echo "+hook+" >> "+marker)
			}
			monitor := filepath.Join(root, "monitor")
			script(t, monitor, "echo fsmonitor >> "+marker)
			git(t, dir, "config", "core.fsmonitor", monitor)

			// The traps work when Git runs as usual.
			git(t, dir, "commit", "-q", "--allow-empty", "-m", "control")
			git(t, dir, "checkout", "-qb", "control")
			git(t, dir, "status")
			git(t, dir, "push", "-q", "origin", "control")
			ran := read(t, marker)
			for _, hook := range []string{"pre-commit", "commit-msg", "post-checkout", "post-index-change", "reference-transaction", "pre-push", "fsmonitor"} {
				if !strings.Contains(ran, hook+"\n") {
					t.Fatalf("control: %s did not run: %q", hook, ran)
				}
			}
			if err := os.Remove(marker); err != nil {
				t.Fatal(err)
			}

			repo, err := Open(ctx, dir)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := Lacks(ctx, repo); err != nil {
				t.Fatal(err)
			}
			if _, err := Differs(ctx, repo, repo.Head, "a"); err != nil {
				t.Fatal(err)
			}
			if err := Undo(ctx, addWorktree(t, root, dir)); err != nil {
				t.Fatal(err)
			}
			wt := addWorktree(t, root, dir)
			write(t, filepath.Join(wt.Root, "a"), "b\n")
			change := prepare(t, wt)
			commit, err := Commit(ctx, wt, approval(change), "change", tester, nil)
			if err != nil {
				t.Fatal(err)
			}
			noneRan := func(when string) {
				t.Helper()
				if data, err := os.ReadFile(marker); err == nil {
					t.Fatalf("%s: hooks ran: %q", when, data)
				}
			}
			noneRan("before the push")
			if err := Push(ctx, wt, "origin", remote, commit, wt.Branch); err != nil {
				t.Fatal(err)
			}
			// The global folder also applies to the programs that receive the push
			// in the bare remote, so only the sender's hooks are known to be off.
			if place == "global" {
				data, _ := os.ReadFile(marker)
				if strings.Contains(string(data), "pre-push\n") {
					t.Fatalf("pre-push ran: %q", data)
				}
				if err := os.RemoveAll(marker); err != nil {
					t.Fatal(err)
				}
			}
			noneRan("after the push")
			losses, err := AtRisk(ctx, wt)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := Remove(ctx, wt, losses); err != nil {
				t.Fatal(err)
			}
			noneRan("after the removal")
		})
	}
}

// Filters and line endings are part of the user's files, so they apply.
func TestFiltersAndLineEndings(t *testing.T) {
	root := hermetic(t)
	ctx := context.Background()
	dir := newRepo(t, root, map[string]string{".gitattributes": "*.up filter=up\n"})
	git(t, dir, "config", "--global", "filter.up.clean", "tr a-z A-Z")
	git(t, dir, "config", "--global", "filter.up.smudge", "tr A-Z a-z")
	git(t, dir, "config", "--global", "core.autocrlf", "true")
	git(t, dir, "config", "--global", "core.excludesFile", filepath.Join(root, "ignore"))
	write(t, filepath.Join(root, "ignore"), "*.private\n")
	write(t, filepath.Join(dir, "word.up"), "hello\n")
	write(t, filepath.Join(dir, "lines.txt"), "one\r\ntwo\r\n")
	git(t, dir, "add", "-A")
	git(t, dir, "commit", "-qm", "files")

	repo, err := Open(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	differs := func(path string) bool {
		t.Helper()
		out, err := Differs(ctx, repo, repo.Head, path)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	if differs("word.up") || differs("lines.txt") {
		t.Fatal("an unchanged file differs")
	}
	write(t, filepath.Join(dir, "word.up"), "bye\n")
	write(t, filepath.Join(dir, "untracked"), "x\n")
	if !differs("word.up") || !differs("untracked") || !differs("absent") {
		t.Fatal("a changed file does not differ")
	}

	wt := addWorktree(t, root, dir)
	if got := read(t, filepath.Join(wt.Root, "word.up")); got != "hello\r\n" && got != "hello\n" {
		t.Fatalf("checked out %q", got)
	}
	if got := read(t, filepath.Join(wt.Root, "lines.txt")); got != "one\r\ntwo\r\n" {
		t.Fatalf("checked out %q", got)
	}
	write(t, filepath.Join(wt.Root, "key.private"), "x\n")
	if change := prepare(t, wt); !change.Unchanged || change.FilesTotal != 0 {
		t.Fatalf("change %+v", change.Files)
	}
	write(t, filepath.Join(wt.Root, "word.up"), "changed\r\n")
	change := prepare(t, wt)
	diff, err := Diff(ctx, wt, change.Base, change.Tree, "word.up")
	if err != nil || len(diff.Hunks) != 1 || diff.Hunks[0].Blocks[1].Lines[0] != "CHANGED\n" {
		t.Fatalf("diff %+v, %v", diff, err)
	}
}

// cancelAtFilter returns a context that is cancelled as soon as a filter that
// writes its process ID to file runs, and that ID.
func cancelAtFilter(t *testing.T, file string) (context.Context, <-chan int) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	started := make(chan int, 1)
	go func() {
		defer cancel()
		for range 1000 {
			data, _ := os.ReadFile(file)
			if pid, err := strconv.Atoi(strings.TrimSpace(string(data))); err == nil {
				started <- pid
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		close(started)
	}()
	return ctx, started
}

func wantStopped(t *testing.T, err error, started <-chan int) {
	t.Helper()
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("error %v", err)
	}
	pid, ok := <-started
	if !ok {
		t.Fatal("the filter did not start")
	}
	if err := syscall.Kill(pid, 0); !errors.Is(err, syscall.ESRCH) {
		t.Fatalf("the filter still runs: %v", err)
	}
}

func TestTheTemporaryIndexIsRemoved(t *testing.T) {
	root := hermetic(t)
	dir := newRepo(t, root, map[string]string{".gitattributes": "*.slow filter=slow\n"})
	wt := addWorktree(t, root, dir)
	temporary := filepath.Join(root, "tmp")
	if err := os.Mkdir(temporary, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMPDIR", temporary)
	noneLeft := func(after string) {
		t.Helper()
		if left, err := filepath.Glob(filepath.Join(temporary, "vela-index-*")); err != nil || len(left) > 0 {
			t.Fatalf("after %s: %q, %v", after, left, err)
		}
	}
	prepare(t, wt)
	noneLeft("a success")

	locked := filepath.Join(wt.Root, "locked")
	lock(t, locked)
	wantError(t, errorOf(Prepare(context.Background(), wt, nil)), ErrUnreadable, "locked")
	noneLeft("a refusal")
	if err := os.Chmod(locked, 0o755); err != nil {
		t.Fatal(err)
	}

	pids := filepath.Join(root, "pid")
	git(t, dir, "config", "filter.slow.clean", "echo $$ > "+pids+"; sleep 30; cat")
	write(t, filepath.Join(wt.Root, "a.slow"), "a\n")
	ctx, started := cancelAtFilter(t, pids)
	wantStopped(t, errorOf(Prepare(ctx, wt, nil)), started)
	noneLeft("a cancel")
}

func TestCancelDuringAFilter(t *testing.T) {
	root := hermetic(t)
	dir := newRepo(t, root, map[string]string{".gitattributes": "*.slow filter=slow\n", "a.slow": "a\n"})
	pids := filepath.Join(root, "pid")
	git(t, dir, "config", "filter.slow.smudge", "echo $$ > "+pids+"; sleep 30; cat")
	repo, err := Open(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx, started := cancelAtFilter(t, pids)
	folder := filepath.Join(root, "data", "worktrees", "run1")
	wantStopped(t, errorOf(Add(ctx, repo, folder, "vela/slow", repo.Head)), started)
	for _, path := range []string{folder, filepath.Dir(folder), filepath.Join(dir, ".git", "worktrees", "run1")} {
		if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s stayed: %v", path, err)
		}
	}
	if branches := git(t, dir, "branch", "--list", "vela/*"); branches != "" {
		t.Errorf("branch stayed: %q", branches)
	}
}
