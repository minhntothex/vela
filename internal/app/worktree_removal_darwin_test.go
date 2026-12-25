package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/minhntothex/vela/internal/storage"
)

func TestWorktreeRemovalCleanAndAfterEffects(t *testing.T) {
	const wf = `version: 1
name: Clean remove
steps:
  - id: step1
    type: command
    executable: /bin/sh
    args: ["-c", "echo ok"]
`
	h := newWorktreeHarness(t, wf, "worktrees")
	h.git(h.repo, "branch", "user-branch")
	branchesBefore := h.branches()
	headBefore := h.git(h.repo, "rev-parse", "HEAD")

	p, res := h.start(h.req)
	detail := h.waitStopped(res.ID)
	if detail.Status != storage.Completed || detail.Worktree == nil || detail.Worktree.Missing {
		t.Fatalf("detail = %+v", detail)
	}

	var gotConfirm WorktreeConfirm
	AttachWorktreeConfirm(h.r, func(_ context.Context, c WorktreeConfirm) bool {
		gotConfirm = c
		return true
	})

	removed, err := h.r.RemoveWorktree(h.ctx, res.ID)
	check(t, err)
	if removed.Branch != p.Worktree.Branch || removed.BranchKept {
		t.Fatalf("removed = %+v", removed)
	}
	if gotConfirm.Folder != p.Worktree.Folder || gotConfirm.Branch != p.Worktree.Branch || gotConfirm.BranchStays {
		t.Fatalf("confirm = %+v", gotConfirm)
	}
	if _, err := os.Lstat(p.Worktree.Folder); !os.IsNotExist(err) {
		t.Fatalf("folder stayed: %v", err)
	}
	if got := h.branches(); !slices.Equal(got, branchesBefore) {
		t.Fatalf("branches = %v, want %v", got, branchesBefore)
	}
	if h.git(h.repo, "rev-parse", "HEAD") != headBefore || h.git(h.repo, "diff", "--cached") != "" {
		t.Fatal("user checkout or index changed")
	}

	// After removal: Missing is true, rerunning refuses with the gone sentence,
	// and a fresh run in a new worktree succeeds (no leaked lease owner).
	after, err := h.execs.GetRunSnapshot(h.ctx, res.ID)
	check(t, err)
	if after.Worktree == nil || !after.Worktree.Missing {
		t.Fatalf("after.Worktree = %+v, want Missing=true", after.Worktree)
	}
	if _, err := h.r.RerunFromStep(h.ctx, LinkedRerunRequest{
		ParentRunID: res.ID, StepID: "step1", Sequence: after.LastSequence,
	}); err == nil || err.Error() != errWorktreeGone.Error() {
		t.Fatalf("rerun after removal = %v", err)
	}

	_, res2 := h.start(h.req)
	d2 := h.waitStopped(res2.ID)
	if d2.Status != storage.Completed {
		t.Fatalf("fresh run after removal = %s", d2.Status)
	}
}

func TestWorktreeRemovalChangesIgnoredCommitDeclineAndChangedWhileOpen(t *testing.T) {
	const wf = `version: 1
name: Dirty remove
steps:
  - id: step1
    type: command
    executable: /bin/sh
    args: ["-c", "echo ok"]
`
	h := newWorktreeHarness(t, "", "worktrees")
	check(t, os.WriteFile(filepath.Join(h.repo, ".gitignore"), []byte("*.log\n"), 0o600))
	h.git(h.repo, "add", ".gitignore")
	h.git(h.repo, "commit", "-qm", "ignore")
	h.setupProjectAndWorkflow(storage.Project{Name: "Dirty", Root: h.repo}, wf)

	p, res := h.start(h.req)
	h.waitStopped(res.ID)

	// Add a commit, an uncommitted change, and an ignored file in the worktree.
	check(t, os.WriteFile(filepath.Join(p.Worktree.Folder, "committed.txt"), []byte("c\n"), 0o600))
	h.git(p.Worktree.Folder, "add", "committed.txt")
	h.git(p.Worktree.Folder, "commit", "-qm", "worktree commit")
	check(t, os.WriteFile(filepath.Join(p.Worktree.Folder, "dirty.txt"), []byte("d\n"), 0o600))
	check(t, os.WriteFile(filepath.Join(p.Worktree.Folder, "debug.log"), []byte("i\n"), 0o600))

	// Declining leaves everything intact.
	var seen WorktreeConfirm
	AttachWorktreeConfirm(h.r, func(_ context.Context, c WorktreeConfirm) bool {
		seen = c
		return false
	})
	if _, err := h.r.RemoveWorktree(h.ctx, res.ID); !errors.Is(err, errDeclined) {
		t.Fatalf("declined err = %v", err)
	}
	if seen.Changes != 1 || seen.IgnoredTotal != 1 || !slices.Equal(seen.Ignored, []string{"debug.log"}) ||
		seen.Commits != 1 || !seen.BranchStays {
		t.Fatalf("seen = %+v", seen)
	}
	if _, err := os.Stat(filepath.Join(p.Worktree.Folder, "dirty.txt")); err != nil {
		t.Fatalf("declined removed file: %v", err)
	}

	// Writing a file while the confirmation is open refuses and removes nothing.
	AttachWorktreeConfirm(h.r, func(_ context.Context, _ WorktreeConfirm) bool {
		check(t, os.WriteFile(filepath.Join(p.Worktree.Folder, "late.txt"), []byte("late\n"), 0o600))
		return true
	})
	if _, err := h.r.RemoveWorktree(h.ctx, res.ID); err == nil || err.Error() != errWorktreeLossesChanged.Error() {
		t.Fatalf("changed while open err = %v", err)
	}
	if _, err := os.Stat(filepath.Join(p.Worktree.Folder, "late.txt")); err != nil {
		t.Fatalf("refused removal deleted file: %v", err)
	}

	// Accepting removes the folder and keeps the branch with the commit.
	AttachWorktreeConfirm(h.r, func(context.Context, WorktreeConfirm) bool { return true })
	removed, err := h.r.RemoveWorktree(h.ctx, res.ID)
	check(t, err)
	if !removed.BranchKept || removed.Branch != p.Worktree.Branch {
		t.Fatalf("removed = %+v", removed)
	}
	if _, err := os.Lstat(p.Worktree.Folder); !os.IsNotExist(err) {
		t.Fatalf("folder stayed: %v", err)
	}
	if !slices.Contains(h.branches(), p.Worktree.Branch) {
		t.Fatalf("branch %s was deleted despite commit", p.Worktree.Branch)
	}
}

func TestWorktreeRemovalActivePausedLinkedRerunAndSubfolder(t *testing.T) {
	t.Run("paused run and paused linked rerun refuse", func(t *testing.T) {
		const wf = `version: 1
name: Pause remove
steps:
  - id: step1
    type: agent
    agent: claude
    prompt: Work
`
		h := newWorktreeHarness(t, wf, "worktrees")
		AttachWorktreeConfirm(h.r, func(context.Context, WorktreeConfirm) bool { return true })

		// Paused run refuses.
		resetAt := time.Now().Add(20 * time.Minute).Truncate(time.Second)
		check(t, os.WriteFile(filepath.Join(h.trace, "limit"), []byte(fmt.Sprintf("%d", resetAt.Unix())), 0o600))
		_, res := h.start(h.req)
		detail := h.waitStopped(res.ID)
		if detail.Status != storage.Paused {
			t.Fatalf("status = %s", detail.Status)
		}
		if _, err := h.r.RemoveWorktree(h.ctx, res.ID); err == nil || err.Error() != errWorktreeNotEnded.Error() {
			t.Fatalf("paused run err = %v", err)
		}

		// Finish parent, then start a linked rerun that pauses: removing via parent must still refuse!
		_, err := h.r.ResumeRun(h.ctx, res.ID)
		check(t, err)
		parent := h.waitStopped(res.ID)
		if parent.Status != storage.Completed {
			t.Fatalf("parent = %s", parent.Status)
		}
		check(t, os.WriteFile(filepath.Join(h.trace, "limit"), []byte(fmt.Sprintf("%d", resetAt.Unix())), 0o600))
		child, err := h.r.RerunFromStep(h.ctx, LinkedRerunRequest{
			ParentRunID: res.ID, StepID: "step1", Sequence: parent.LastSequence,
		})
		check(t, err)
		childDetail := h.waitStopped(child.ID)
		if childDetail.Status != storage.Paused {
			t.Fatalf("child = %s", childDetail.Status)
		}
		if _, err := h.r.RemoveWorktree(h.ctx, res.ID); err == nil || err.Error() != errWorktreeNotEnded.Error() {
			t.Fatalf("completed parent with paused linked rerun err = %v", err)
		}
	})

	t.Run("project in a subfolder removes cleanly", func(t *testing.T) {
		const wf = `version: 1
name: Sub remove
steps:
  - id: step1
    type: command
    executable: /bin/sh
    args: ["-c", "echo ok"]
`
		h := newWorktreeHarness(t, "", "worktrees")
		sub := filepath.Join(h.repo, "sub")
		check(t, os.MkdirAll(sub, 0o755))
		check(t, os.WriteFile(filepath.Join(sub, "f.txt"), []byte("x\n"), 0o600))
		h.git(h.repo, "add", "sub/f.txt")
		h.git(h.repo, "commit", "-qm", "sub")
		h.setupProjectAndWorkflow(storage.Project{Name: "Sub", Root: h.repo, WorkingDirectory: "sub"}, wf)
		AttachWorktreeConfirm(h.r, func(context.Context, WorktreeConfirm) bool { return true })

		p, res := h.start(h.req)
		h.waitStopped(res.ID)
		removed, err := h.r.RemoveWorktree(h.ctx, res.ID)
		check(t, err)
		if removed.BranchKept {
			t.Fatalf("branch kept unexpectedly: %+v", removed)
		}
		if _, err := os.Lstat(p.Worktree.Folder); !os.IsNotExist(err) {
			t.Fatalf("folder stayed: %v", err)
		}
	})
}

func TestWorktreeRemovalGoneReplacedDeletedRepoAndShutdown(t *testing.T) {
	const wf = `version: 1
name: Edge remove
steps:
  - id: step1
    type: command
    executable: /bin/sh
    args: ["-c", "echo ok"]
`
	t.Run("absent folder, replaced folder, and deleted repository", func(t *testing.T) {
		h := newWorktreeHarness(t, wf, "worktrees")
		AttachWorktreeConfirm(h.r, func(context.Context, WorktreeConfirm) bool { return true })

		p, res := h.start(h.req)
		h.waitStopped(res.ID)

		// Folder absent.
		check(t, os.RemoveAll(p.Worktree.Folder))
		if _, err := h.r.RemoveWorktree(h.ctx, res.ID); err == nil || err.Error() != errWorktreeAlreadyGone.Error() {
			t.Fatalf("absent err = %v", err)
		}

		// Folder replaced by an ordinary folder with a file in it: refuses and file survives.
		check(t, os.MkdirAll(p.Worktree.Folder, 0o755))
		keepFile := filepath.Join(p.Worktree.Folder, "precious.txt")
		check(t, os.WriteFile(keepFile, []byte("keep\n"), 0o600))
		if _, err := h.r.RemoveWorktree(h.ctx, res.ID); err == nil || err.Error() != errWorktreeFinderOnly.Error() {
			t.Fatalf("replaced err = %v", err)
		}
		if _, err := os.Stat(keepFile); err != nil {
			t.Fatalf("replaced folder file did not survive: %v", err)
		}

		// Deleted repository: refuses with Finder-only sentence and worktree survives.
		p2, res2 := h.start(h.req)
		h.waitStopped(res2.ID)
		check(t, os.RemoveAll(h.repo))
		if _, err := h.r.RemoveWorktree(h.ctx, res2.ID); err == nil || err.Error() != errWorktreeFinderOnly.Error() {
			t.Fatalf("deleted repo err = %v", err)
		}
		if _, err := os.Stat(p2.Worktree.Folder); err != nil {
			t.Fatalf("worktree did not survive deleted repo: %v", err)
		}
	})

	t.Run("shutdown while confirmation is open", func(t *testing.T) {
		h := newWorktreeHarness(t, wf, "worktrees")
		p, res := h.start(h.req)
		h.waitStopped(res.ID)

		inConfirm := make(chan struct{})
		AttachWorktreeConfirm(h.r, func(ctx context.Context, _ WorktreeConfirm) bool {
			close(inConfirm)
			<-ctx.Done()
			return false
		})
		errCh := make(chan error, 1)
		go func() {
			_, err := h.r.RemoveWorktree(h.ctx, res.ID)
			errCh <- err
		}()
		<-inConfirm

		doneShutdown := make(chan struct{})
		go func() {
			ShutdownRuns(h.r)
			close(doneShutdown)
		}()
		select {
		case <-doneShutdown:
		case <-time.After(10 * time.Second):
			t.Fatal("ShutdownRuns hung while removal confirmation was open")
		}
		if err := <-errCh; err == nil {
			t.Fatal("expected error when shutdown cancelled confirmation")
		}
		if _, err := os.Stat(p.Worktree.Folder); err != nil {
			t.Fatalf("worktree was removed during shutdown: %v", err)
		}
	})
}

func TestWorktreeUsageAndShowFolders(t *testing.T) {
	const wf = `version: 1
name: Usage check
steps:
  - id: step1
    type: command
    executable: /bin/sh
    args: ["-c", "echo ok"]
`
	h := newWorktreeHarness(t, wf, "worktrees")

	// Missing worktrees folder returns zero.
	usage, err := h.r.WorktreeUsage(h.ctx)
	check(t, err)
	if usage.Count != 0 || usage.Bytes != 0 || usage.Unlisted != 0 || usage.Folder != h.worktreesDir {
		t.Fatalf("empty usage = %+v", usage)
	}

	// Create one real run worktree and one unlisted folder containing a symlink to a big file outside.
	p, res := h.start(h.req)
	h.waitStopped(res.ID)
	bigOutside := filepath.Join(h.root, "big.bin")
	check(t, os.WriteFile(bigOutside, make([]byte, 4<<20), 0o600))
	unlisted := filepath.Join(h.worktreesDir, "orphan-run")
	check(t, os.MkdirAll(unlisted, 0o755))
	check(t, os.WriteFile(filepath.Join(unlisted, "small.txt"), []byte("small\n"), 0o600))
	check(t, os.Symlink(bigOutside, filepath.Join(unlisted, "link-to-big")))

	usage, err = h.r.WorktreeUsage(h.ctx)
	check(t, err)
	if usage.Count != 2 || usage.Unlisted != 1 || usage.Bytes <= 0 || usage.Bytes >= 2<<20 {
		t.Fatalf("usage = %+v (symlink must not be followed)", usage)
	}

	// ShowWorktree and ShowWorktreesFolder open existing folders and refuse missing ones.
	var opened []string
	AttachOpenFolder(h.r, func(path string) error {
		opened = append(opened, path)
		return nil
	})
	check(t, h.r.ShowWorktree(h.ctx, res.ID))
	check(t, h.r.ShowWorktreesFolder(h.ctx))
	if !slices.Equal(opened, []string{p.Worktree.Folder, h.worktreesDir}) {
		t.Fatalf("opened = %v", opened)
	}
	check(t, os.RemoveAll(p.Worktree.Folder))
	if err := h.r.ShowWorktree(h.ctx, res.ID); err == nil || err.Error() != errWorktreeMissingFolder.Error() {
		t.Fatalf("ShowWorktree missing = %v", err)
	}
}
