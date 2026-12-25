package gitrepo

import (
	"context"
	"path/filepath"
	"slices"
	"strconv"
	"testing"
)

func TestReviewLFSUnpushedAndHooks(t *testing.T) {
	ctx := context.Background()

	t.Run("LFS pointer and filter attribute", func(t *testing.T) {
		root := hermetic(t)
		dir := newRepo(t, root, map[string]string{"a.txt": "hello\n"})
		wt := addWorktree(t, root, dir)

		c := prepare(t, wt)
		if c.HasLFS {
			t.Fatal("plain change reported HasLFS")
		}

		// LFS pointer content alone triggers HasLFS.
		write(t, filepath.Join(wt.Root, "asset.bin"), "version https://git-lfs.github.com/spec/v1\noid sha256:0000000000000000000000000000000000000000000000000000000000000000\nsize 123\n")
		c = prepare(t, wt)
		if !c.HasLFS {
			t.Fatal("LFS pointer did not trigger HasLFS")
		}

		// Even after committing the pointer and deleting it in a later commit,
		// the commit since base still holds the LFS blob.
		git(t, wt.Root, "add", "asset.bin")
		git(t, wt.Root, "commit", "-qm", "add pointer")
		git(t, wt.Root, "rm", "-q", "asset.bin")
		git(t, wt.Root, "commit", "-qm", "remove pointer")
		c = prepare(t, wt)
		if !c.HasLFS {
			t.Fatal("LFS pointer in earlier commit since base did not trigger HasLFS")
		}

		// filter=lfs attribute triggers HasLFS even with non-pointer content.
		repo2, err := Open(ctx, dir)
		if err != nil {
			t.Fatal(err)
		}
		wt2, err := Add(ctx, repo2, filepath.Join(root, "w2"), BranchName("flow", "run2"), repo2.Head)
		if err != nil {
			t.Fatal(err)
		}
		write(t, filepath.Join(wt2.Root, ".gitattributes"), "*.dat filter=lfs diff=lfs merge=lfs -text\n")
		write(t, filepath.Join(wt2.Root, "big.dat"), "raw bytes\n")
		c2 := prepare(t, wt2)
		if !c2.HasLFS {
			t.Fatal("filter=lfs attribute did not trigger HasLFS")
		}
	})

	t.Run("UnpushedBeforeBase with and without remote tracking branches", func(t *testing.T) {
		root := hermetic(t)
		bare := filepath.Join(root, "remote.git")
		git(t, root, "init", "--bare", "-q", bare)
		dir := newRepo(t, root, map[string]string{"a.txt": "0\n"})
		git(t, dir, "remote", "add", "origin", bare)

		// Before any fetch/push, origin has no remote-tracking branches: all commits count.
		wt0 := addWorktree(t, filepath.Join(root, "w0"), dir)
		list0, total0, err := UnpushedBeforeBase(ctx, wt0, "origin")
		if err != nil || total0 != 1 || len(list0) != 1 {
			t.Fatalf("no tracking refs: total=%d len=%d err=%v", total0, len(list0), err)
		}

		// Push base, then add 25 local commits before creating the worktree.
		git(t, dir, "push", "-q", "origin", "HEAD:refs/heads/main")
		for i := 1; i <= 25; i++ {
			write(t, filepath.Join(dir, "a.txt"), strconv.Itoa(i)+"\n")
			git(t, dir, "add", "a.txt")
			git(t, dir, "commit", "-qm", "local "+strconv.Itoa(i))
		}
		repo1, err := Open(ctx, dir)
		if err != nil {
			t.Fatal(err)
		}
		wt1, err := Add(ctx, repo1, filepath.Join(root, "w1"), BranchName("flow", "run2"), repo1.Head)
		if err != nil {
			t.Fatal(err)
		}
		list1, total1, err := UnpushedBeforeBase(ctx, wt1, "origin")
		if err != nil || total1 != 25 || len(list1) != 20 || list1[0].Subject != "local 25" {
			t.Fatalf("25 unpushed: total=%d len=%d first=%+v err=%v", total1, len(list1), list1, err)
		}
	})

	t.Run("ActiveHooks default and configured hooksPath", func(t *testing.T) {
		root := hermetic(t)
		dir := newRepo(t, root, map[string]string{"a.txt": "a\n"})
		wt := addWorktree(t, root, dir)

		hooks, err := ActiveHooks(ctx, wt)
		if err != nil || len(hooks) != 0 {
			t.Fatalf("no hooks: %v, %v", hooks, err)
		}
		// Default hooks folder: executable pre-commit and non-executable pre-push.
		script(t, filepath.Join(dir, ".git", "hooks", "pre-commit"), "exit 1")
		write(t, filepath.Join(dir, ".git", "hooks", "pre-push"), "#!/bin/sh\nexit 1\n")
		hooks, err = ActiveHooks(ctx, wt)
		if err != nil || !slices.Equal(hooks, []string{"pre-commit"}) {
			t.Fatalf("default hooks: %v, %v", hooks, err)
		}

		// Configured core.hooksPath (relative).
		custom := filepath.Join(wt.Root, ".githooks")
		script(t, filepath.Join(custom, "commit-msg"), "exit 1")
		script(t, filepath.Join(custom, "pre-push"), "exit 1")
		git(t, dir, "config", "core.hooksPath", ".githooks")
		hooks, err = ActiveHooks(ctx, wt)
		if err != nil || !slices.Equal(hooks, []string{"commit-msg", "pre-push"}) {
			t.Fatalf("custom hooks: %v, %v", hooks, err)
		}
	})
}
