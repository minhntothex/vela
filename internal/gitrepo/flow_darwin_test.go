package gitrepo

import (
	"context"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// The whole way of a change, with the user's checkout compared before and after.
func TestPublishLeavesTheCheckoutAlone(t *testing.T) {
	root := hermetic(t)
	ctx := context.Background()
	dir := newRepo(t, root, map[string]string{"a.txt": "one\ntwo\n", "keep/b.txt": "b\n", ".gitignore": "*.log\n"})
	remote := filepath.Join(root, "remote.git")
	git(t, root, "init", "-q", "--bare", remote)
	git(t, dir, "remote", "add", "origin", remote)
	// The user's own unfinished work: a stash, a staged and an unstaged change,
	// an untracked and an ignored file.
	write(t, filepath.Join(dir, "a.txt"), "stashed\n")
	git(t, dir, "stash", "push", "-q")
	write(t, filepath.Join(dir, "keep/b.txt"), "staged\n")
	git(t, dir, "add", "keep/b.txt")
	write(t, filepath.Join(dir, "a.txt"), "unstaged\n")
	write(t, filepath.Join(dir, "new.txt"), "untracked\n")
	write(t, filepath.Join(dir, "debug.log"), "ignored\n")
	before := snapshot(t, dir)

	repo, err := Open(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	missing, err := Lacks(ctx, repo)
	if err != nil {
		t.Fatal(err)
	}
	if missing.Changes != 3 || !reflect.DeepEqual(missing.Ignored, List{Paths: []string{"debug.log"}, Total: 1}) || missing.Submodules.Total != 0 {
		t.Fatalf("missing %+v", missing)
	}

	// A worktree that stays fresh can be undone.
	fresh := addWorktree(t, root, dir)
	if err := Undo(ctx, fresh); err != nil {
		t.Fatal(err)
	}
	wantError(t, errorOf(Check(ctx, fresh)), ErrGone, "")

	wt := addWorktree(t, root, dir)
	if state, err := Check(ctx, wt); err != nil || !state.OnBranch || state.Head != wt.Base {
		t.Fatalf("state %+v, %v", state, err)
	}
	if change := prepare(t, wt); !change.Unchanged || change.FilesTotal != 0 {
		t.Fatalf("change %+v", change)
	}
	write(t, filepath.Join(wt.Root, "a.txt"), "one\nthree\n")
	write(t, filepath.Join(wt.Root, "added.txt"), "new\n")
	write(t, filepath.Join(wt.Root, "debug.log"), "ignored\n")
	index := git(t, wt.Root, "ls-files", "--stage")
	change := prepare(t, wt)
	if got := git(t, wt.Root, "ls-files", "--stage"); got != index {
		t.Fatalf("Prepare changed the index: %q", got)
	}
	var names []string
	for _, f := range change.Files {
		names = append(names, f.Kind+" "+f.Path)
	}
	if want := []string{"modified a.txt", "added added.txt"}; !slices.Equal(names, want) || change.Unchanged || change.Parent != wt.Base {
		t.Fatalf("files %q of %+v", names, change)
	}
	if f := change.Files[0]; f.Added != 1 || f.Removed != 1 {
		t.Fatalf("counts %+v", f)
	}
	diff, err := Diff(ctx, wt, change.Base, change.Tree, "a.txt")
	if err != nil {
		t.Fatal(err)
	}
	want := FileDiff{Hunks: []Hunk{{OldStart: 1, NewStart: 1, Blocks: []Block{
		{LineSame, []string{"one\n"}}, {LineRemoved, []string{"two\n"}}, {LineAdded, []string{"three\n"}},
	}}}}
	if !reflect.DeepEqual(diff, want) {
		t.Fatalf("diff %+v", diff)
	}
	wantError(t, errorOf(Diff(ctx, wt, change.Base, change.Tree, "keep/b.txt")), ErrNoFile, "")

	remotes, err := Remotes(ctx, wt.Root)
	if err != nil || !reflect.DeepEqual(remotes, []Remote{{Name: "origin", URL: remote}}) {
		t.Fatalf("remotes %+v, %v", remotes, err)
	}
	commit, err := Commit(ctx, wt, approval(change), "Change a\n\nBody", tester, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := git(t, wt.Root, "log", "-1", "--format=%H %T %P %an <%ae> %cn <%ce> %B"); got != commit+" "+change.Tree+" "+wt.Base+" Test <test@example.com> Test <test@example.com> Change a\n\nBody" {
		t.Fatalf("commit %q", got)
	}
	if status, staged := git(t, wt.Root, "status", "--porcelain"), git(t, wt.Root, "diff", "--cached"); status != "" || staged != "" {
		t.Fatalf("status %q, staged %q", status, staged)
	}
	for range 2 { // Sending the same commit again succeeds.
		if err := Push(ctx, wt, "origin", remote, commit, wt.Branch); err != nil {
			t.Fatal(err)
		}
	}
	if got := git(t, remote, "rev-parse", "refs/heads/"+wt.Branch); got != commit {
		t.Fatalf("remote %q", got)
	}

	losses, err := AtRisk(ctx, wt)
	if err != nil || losses.Changes != 0 || losses.Commits != 0 || !slices.Equal(losses.Ignored.Paths, []string{"debug.log"}) {
		t.Fatalf("losses %+v, %v", losses, err)
	}
	kept, err := Remove(ctx, wt, losses)
	if err != nil || !kept {
		t.Fatalf("kept %v, %v", kept, err)
	}
	wantError(t, errorOf(Check(ctx, wt)), ErrGone, "")

	// Only the branch, its remote-tracking ref, their logs and new objects may
	// have been added; nothing may have changed or gone.
	after := snapshot(t, dir)
	for path, content := range before {
		if after[path] != content {
			t.Errorf("changed or removed: %s", path)
		}
	}
	allowed := []string{
		".git/refs/heads/" + wt.Branch, ".git/logs/refs/heads/" + wt.Branch,
		".git/refs/remotes/origin/" + wt.Branch, ".git/logs/refs/remotes/origin/" + wt.Branch,
	}
	for path := range after {
		if _, ok := before[path]; !ok && !strings.HasPrefix(path, ".git/objects/") && !slices.Contains(allowed, path) {
			t.Errorf("added: %s", path)
		}
	}
}

func errorOf[T any](_ T, err error) error { return err }
