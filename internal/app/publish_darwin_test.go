package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/minhntothex/vela/internal/executor"
	"github.com/minhntothex/vela/internal/storage"
)

func TestPublishPrepareCommitDiffAndPostCommitRerunRefusal(t *testing.T) {
	const wf = `version: 1
name: Publish flow
steps:
  - id: edit
    type: command
    executable: /bin/sh
    args: ["-c", "echo ok"]
`
	h := newWorktreeHarness(t, "", "worktrees")
	// Seed base files: one to edit, one to delete, one to rename, one with a known secret on base side.
	check(t, os.WriteFile(filepath.Join(h.repo, "edit.txt"), []byte("before\n"), 0o600))
	check(t, os.WriteFile(filepath.Join(h.repo, "del.txt"), []byte("gone\n"), 0o600))
	check(t, os.WriteFile(filepath.Join(h.repo, "old.txt"), []byte("same content for rename detection\nline 2\nline 3\n"), 0o600))
	h.git(h.repo, "add", "edit.txt", "del.txt", "old.txt")
	h.git(h.repo, "commit", "-qm", "seed files")

	// Install an executable pre-commit hook that would write a marker if ever executed.
	hookMarker := filepath.Join(h.trace, "hook-ran")
	hookPath := filepath.Join(h.repo, ".git", "hooks", "pre-commit")
	writeScript(t, hookPath, "touch '"+hookMarker+"'\nexit 1\n")

	id, err := h.m.SaveCommitIdentity(h.ctx, storage.CommitIdentity{Name: "Alex Example", Email: "alex@example.com"})
	check(t, err)
	h.setupProjectAndWorkflow(storage.Project{Name: "Pub", Root: h.repo, CommitIdentityID: id.ID}, wf)
	h.m.secrets = append(h.m.secrets, "TOP-SECRET-VAL-123")

	headBefore := h.git(h.repo, "rev-parse", "HEAD")
	branchBefore := h.git(h.repo, "rev-parse", "--abbrev-ref", "HEAD")

	p, res := h.start(h.req)
	detail := h.waitStopped(res.ID)
	if detail.Status != storage.Completed {
		t.Fatalf("status = %s", detail.Status)
	}

	// Make a step commit in the worktree (bypassing the hook we installed to verify Vela doesn't run it),
	// then create new, modified, deleted, renamed, and binary changes.
	check(t, os.WriteFile(filepath.Join(p.Worktree.Folder, "step_commit.txt"), []byte("step\n"), 0o600))
	h.git(p.Worktree.Folder, "add", "step_commit.txt")
	h.git(p.Worktree.Folder, "commit", "--no-verify", "-qm", "step made commit")

	check(t, os.WriteFile(filepath.Join(p.Worktree.Folder, "added.txt"), []byte("new file\n"), 0o600))
	check(t, os.WriteFile(filepath.Join(p.Worktree.Folder, "edit.txt"), []byte("after\n"), 0o600))
	check(t, os.Remove(filepath.Join(p.Worktree.Folder, "del.txt")))
	check(t, os.Rename(filepath.Join(p.Worktree.Folder, "old.txt"), filepath.Join(p.Worktree.Folder, "renamed.txt")))
	check(t, os.WriteFile(filepath.Join(p.Worktree.Folder, "bin.dat"), []byte{0, 1, 2, 3, 4}, 0o600))

	review, err := h.r.PrepareChange(h.ctx, res.ID)
	check(t, err)
	if review.Unchanged || review.Identity.Source != "project" || review.Identity.ID != id.ID ||
		review.CommitsTotal != 1 || len(review.Commits) != 1 || review.Commits[0].Subject != "step made commit" {
		t.Fatalf("review = %+v", review)
	}
	if !slices.Equal(review.Hooks, []string{"pre-commit"}) {
		t.Fatalf("hooks = %v", review.Hooks)
	}
	kinds := map[string]string{}
	for _, f := range review.Files {
		kinds[f.Path] = f.Kind
		if f.Path == "bin.dat" && !f.Binary {
			t.Fatal("bin.dat not marked binary")
		}
	}
	for path, want := range map[string]string{
		"added.txt":   "added",
		"edit.txt":    "modified",
		"del.txt":     "deleted",
		"renamed.txt": "renamed",
		"bin.dat":     "added",
	} {
		if kinds[path] != want {
			t.Fatalf("file %s kind = %q, want %q (all=%v)", path, kinds[path], want, kinds)
		}
	}

	// ChangeFile works for a reviewed path and refuses an unlisted path.
	diff, err := h.r.ChangeFile(h.ctx, review.Token, "edit.txt")
	check(t, err)
	if diff.Binary || len(diff.Hunks) == 0 {
		t.Fatalf("diff = %+v", diff)
	}
	if _, err := h.r.ChangeFile(h.ctx, review.Token, "not-in-review.txt"); err == nil {
		t.Fatal("expected refusal for unlisted path")
	}

	// Commit with the chosen identity; verify exact tree, author, no hook ran,
	// project unchanged, DB row recorded, and linked rerun refused as changed workspace.
	var seenConfirm PublishConfirm
	AttachPublishConfirm(h.r, func(_ context.Context, c PublishConfirm) bool {
		seenConfirm = c
		return true
	})
	commitRes, err := h.r.CommitChange(h.ctx, CommitChangeRequest{
		Token:      review.Token,
		Message:    "Ship changes\n\nDetails line",
		IdentityID: id.ID,
	})
	check(t, err)
	if commitRes.Commit == "" || commitRes.IndexBehind || commitRes.RecordError != "" {
		t.Fatalf("commitRes = %+v", commitRes)
	}
	if seenConfirm.AuthorName != "Alex Example" || seenConfirm.MessageFirstLine != "Ship changes" || seenConfirm.MessageExtraLines != 2 {
		t.Fatalf("seenConfirm = %+v", seenConfirm)
	}
	if _, err := os.Stat(hookMarker); !os.IsNotExist(err) {
		t.Fatal("pre-commit hook ran!")
	}
	gotTree := h.git(p.Worktree.Folder, "rev-parse", commitRes.Commit+"^{tree}")
	if gotTree != review.Tree {
		t.Fatalf("committed tree = %s, want %s", gotTree, review.Tree)
	}
	gotAuthor := h.git(p.Worktree.Folder, "show", "-s", "--format=%an <%ae>", commitRes.Commit)
	if gotAuthor != "Alex Example <alex@example.com>" {
		t.Fatalf("author = %q", gotAuthor)
	}
	// User's checkout, index, and branch are unchanged.
	if h.git(h.repo, "rev-parse", "HEAD") != headBefore || h.git(h.repo, "rev-parse", "--abbrev-ref", "HEAD") != branchBefore ||
		h.git(h.repo, "diff", "--cached") != "" {
		t.Fatal("project repository changed")
	}
	afterDetail, err := h.execs.GetRunSnapshot(h.ctx, res.ID)
	check(t, err)
	if len(afterDetail.Commits) != 1 || afterDetail.Commits[0].CommitHash != commitRes.Commit {
		t.Fatalf("detail.Commits = %+v", afterDetail.Commits)
	}
	// Linked rerun refuses because the commit changed the worktree's Git state.
	if _, err := h.r.RerunFromStep(h.ctx, LinkedRerunRequest{
		ParentRunID: res.ID, StepID: "edit", Sequence: afterDetail.LastSequence,
	}); err == nil || !strings.Contains(err.Error(), "changed since the checkpoint") {
		t.Fatalf("rerun after commit = %v", err)
	}
}

func TestPublishRefusalsMovedIdentityDeclineAndSecondPrepare(t *testing.T) {
	const wf = `version: 1
name: Refusal flow
steps:
  - id: edit
    type: command
    executable: /bin/sh
    args: ["-c", "echo change > out.txt"]
`
	h := newWorktreeHarness(t, "", "worktrees")
	id1, err := h.m.SaveCommitIdentity(h.ctx, storage.CommitIdentity{Name: "One", Email: "one@example.com"})
	check(t, err)
	id2, err := h.m.SaveCommitIdentity(h.ctx, storage.CommitIdentity{Name: "Two", Email: "two@example.com"})
	check(t, err)
	h.setupProjectAndWorkflow(storage.Project{Name: "Ref", Root: h.repo, CommitIdentityID: id1.ID}, wf)

	p, res := h.start(h.req)
	h.waitStopped(res.ID)

	rev1, err := h.r.PrepareChange(h.ctx, res.ID)
	check(t, err)

	// Second PrepareChange invalidates first token.
	rev2, err := h.r.PrepareChange(h.ctx, res.ID)
	check(t, err)
	if _, err := h.r.ChangeFile(h.ctx, rev1.Token, "out.txt"); err == nil || err.Error() != errReviewOutOfDate.Error() {
		t.Fatalf("stale token err = %v", err)
	}

	// Declining changes nothing.
	AttachPublishConfirm(h.r, func(context.Context, PublishConfirm) bool { return false })
	if _, err := h.r.CommitChange(h.ctx, CommitChangeRequest{Token: rev2.Token, Message: "msg", IdentityID: id1.ID}); !errors.Is(err, errDeclined) {
		t.Fatalf("declined err = %v", err)
	}
	if h.git(p.Worktree.Folder, "rev-parse", "HEAD") != rev2.Parent {
		t.Fatal("declined commit moved HEAD")
	}

	// File changed while confirmation is open refuses and commits nothing.
	AttachPublishConfirm(h.r, func(context.Context, PublishConfirm) bool {
		check(t, os.WriteFile(filepath.Join(p.Worktree.Folder, "out.txt"), []byte("tampered\n"), 0o600))
		return true
	})
	if _, err := h.r.CommitChange(h.ctx, CommitChangeRequest{Token: rev2.Token, Message: "msg", IdentityID: id1.ID}); err == nil || !strings.Contains(err.Error(), "changed since this review") {
		t.Fatalf("moved err = %v", err)
	}

	// Changed project identity refuses.
	rev3, err := h.r.PrepareChange(h.ctx, res.ID)
	check(t, err)
	h.project.CommitIdentityID = id2.ID
	h.project, err = h.m.SaveProject(h.ctx, h.project)
	check(t, err)
	AttachPublishConfirm(h.r, func(context.Context, PublishConfirm) bool { return true })
	if _, err := h.r.CommitChange(h.ctx, CommitChangeRequest{Token: rev3.Token, Message: "msg", IdentityID: id1.ID}); err == nil || err.Error() != errProjectIDChanged.Error() {
		t.Fatalf("changed project identity err = %v", err)
	}
}

func TestPublishCommitAndPushFailedPushThenPushChangeAndUnpushedBeforeBase(t *testing.T) {
	const wf = `version: 1
name: Push flow
steps:
  - id: edit
    type: command
    executable: /bin/sh
    args: ["-c", "echo shipped > out.txt"]
`
	h := newWorktreeHarness(t, "", "worktrees")
	bare := filepath.Join(h.root, "origin.git")
	h.git(h.root, "init", "--bare", "-q", bare)
	h.git(h.repo, "remote", "add", "origin", bare)
	h.git(h.repo, "push", "-q", "origin", "HEAD:refs/heads/main")
	// Add 2 unpushed commits before base.
	for i := 1; i <= 2; i++ {
		check(t, os.WriteFile(filepath.Join(h.repo, "notes.txt"), []byte(fmt.Sprintf("v%d\n", i)), 0o600))
		h.git(h.repo, "add", "notes.txt")
		h.git(h.repo, "commit", "-qm", fmt.Sprintf("pre-base %d", i))
	}

	id, err := h.m.SaveCommitIdentity(h.ctx, storage.CommitIdentity{Name: "Pusher", Email: "push@example.com"})
	check(t, err)
	h.setupProjectAndWorkflow(storage.Project{Name: "Push", Root: h.repo, CommitIdentityID: id.ID}, wf)
	AttachPublishConfirm(h.r, func(context.Context, PublishConfirm) bool { return true })

	p, res := h.start(h.req)
	h.waitStopped(res.ID)

	rev, err := h.r.PrepareChange(h.ctx, res.ID)
	check(t, err)
	if len(rev.Remotes) != 1 || !rev.Remotes[0].CanPush || rev.Remotes[0].UnpushedBeforeBase != 2 {
		t.Fatalf("remotes = %+v", rev.Remotes)
	}

	// Commit and push to bare remote: branch appears at that commit and no other new ref.
	var seen PublishConfirm
	AttachPublishConfirm(h.r, func(_ context.Context, c PublishConfirm) bool {
		seen = c
		return true
	})
	commitRes, err := h.r.CommitChange(h.ctx, CommitChangeRequest{
		Token: rev.Token, Message: "Ship it", IdentityID: id.ID, Remote: "origin",
	})
	check(t, err)
	if !commitRes.Pushed || commitRes.PushResult != "pushed" || seen.UnpushedBeforeBase != 2 {
		t.Fatalf("commitRes=%+v seen=%+v", commitRes, seen)
	}
	remoteTip := h.git(bare, "rev-parse", "refs/heads/"+p.Worktree.Branch)
	if remoteTip != commitRes.Commit {
		t.Fatalf("remote tip = %s, want %s", remoteTip, commitRes.Commit)
	}
	refs := strings.Split(h.git(bare, "for-each-ref", "--format=%(refname)"), "\n")
	if len(refs) != 2 {
		t.Fatalf("unexpected refs in bare remote: %v", refs)
	}

	// Now make a second change, move the remote branch ahead so push fails, verify
	// commit stays and failed push is recorded, then reset remote and succeed with PushChange.
	check(t, os.WriteFile(filepath.Join(p.Worktree.Folder, "out2.txt"), []byte("second\n"), 0o600))
	rev2, err := h.r.PrepareChange(h.ctx, res.ID)
	check(t, err)
	// Temporarily delete bare remote to simulate unreachable/missing remote during CommitChange.
	backupBare := filepath.Join(h.root, "origin.bak")
	check(t, os.Rename(bare, backupBare))
	commitRes2, err := h.r.CommitChange(h.ctx, CommitChangeRequest{
		Token: rev2.Token, Message: "Second commit", IdentityID: id.ID, Remote: "origin",
	})
	check(t, err)
	if commitRes2.Commit == "" || commitRes2.Pushed || commitRes2.PushResult != "failed" || commitRes2.PushMessage == "" {
		t.Fatalf("expected commit + failed push, got %+v", commitRes2)
	}
	// Restore bare remote and push the already-committed tip via PushChange.
	check(t, os.Rename(backupBare, bare))
	rev3, err := h.r.PrepareChange(h.ctx, res.ID)
	check(t, err)
	pushRes, err := h.r.PushChange(h.ctx, PushChangeRequest{Token: rev3.Token, Remote: "origin"})
	check(t, err)
	if !pushRes.Pushed || pushRes.Commit != commitRes2.Commit {
		t.Fatalf("PushChange = %+v", pushRes)
	}
	detail, err := h.execs.GetRunSnapshot(h.ctx, res.ID)
	check(t, err)
	if len(detail.Commits) != 2 || len(detail.Pushes) != 3 ||
		detail.Pushes[0].Result != "pushed" || detail.Pushes[1].Result != "failed" || detail.Pushes[2].Result != "pushed" {
		t.Fatalf("history: commits=%+v pushes=%+v", detail.Commits, detail.Pushes)
	}
}

func TestPublishSecretsLFSAndGating(t *testing.T) {
	const wf = `version: 1
name: Guard flow
steps:
  - id: edit
    type: agent
    agent: claude
    prompt: Work
`
	t.Run("secrets in file, message, and step commit refuse without leaking value", func(t *testing.T) {
		h := newWorktreeHarness(t, wf, "worktrees")
		const secret = "VELA-SYNTHETIC-SECRET-998877"
		h.m.secrets = append(h.m.secrets, secret)
		id, err := h.m.SaveCommitIdentity(h.ctx, storage.CommitIdentity{Name: "Sec", Email: "sec@example.com"})
		check(t, err)
		h.project.CommitIdentityID = id.ID
		h.project, err = h.m.SaveProject(h.ctx, h.project)
		check(t, err)
		h.reviewAndConfirm()

		p, res := h.start(h.req)
		h.waitStopped(res.ID)

		// Secret in file.
		check(t, os.WriteFile(filepath.Join(p.Worktree.Folder, "leak.txt"), []byte("token="+secret+"\n"), 0o600))
		if _, err := h.r.PrepareChange(h.ctx, res.ID); err == nil || !strings.Contains(err.Error(), "leak.txt") || strings.Contains(err.Error(), secret) {
			t.Fatalf("secret in file err = %v", err)
		}
		check(t, os.Remove(filepath.Join(p.Worktree.Folder, "leak.txt")))

		// Clean file, secret in commit message.
		check(t, os.WriteFile(filepath.Join(p.Worktree.Folder, "ok.txt"), []byte("clean\n"), 0o600))
		rev, err := h.r.PrepareChange(h.ctx, res.ID)
		check(t, err)
		AttachPublishConfirm(h.r, func(context.Context, PublishConfirm) bool { return true })
		if _, err := h.r.CommitChange(h.ctx, CommitChangeRequest{Token: rev.Token, Message: "msg " + secret, IdentityID: id.ID}); err == nil || strings.Contains(err.Error(), secret) || !strings.Contains(err.Error(), "commit message") {
			t.Fatalf("secret in message err = %v", err)
		}

		// Secret in a step's commit message.
		h.git(p.Worktree.Folder, "add", "ok.txt")
		h.git(p.Worktree.Folder, "commit", "-qm", "leaked "+secret)
		if _, err := h.r.PrepareChange(h.ctx, res.ID); err == nil || strings.Contains(err.Error(), secret) || !strings.Contains(err.Error(), "commit ") {
			t.Fatalf("secret in step commit err = %v", err)
		}
	})

	t.Run("LFS pointer commits cleanly but push refuses before sending", func(t *testing.T) {
		h := newWorktreeHarness(t, wf, "worktrees")
		bare := filepath.Join(h.root, "lfs-origin.git")
		h.git(h.root, "init", "--bare", "-q", bare)
		h.git(h.repo, "remote", "add", "origin", bare)
		id, err := h.m.SaveCommitIdentity(h.ctx, storage.CommitIdentity{Name: "LFS", Email: "lfs@example.com"})
		check(t, err)
		h.project.CommitIdentityID = id.ID
		h.project, err = h.m.SaveProject(h.ctx, h.project)
		check(t, err)
		h.reviewAndConfirm()

		p, res := h.start(h.req)
		h.waitStopped(res.ID)
		check(t, os.WriteFile(filepath.Join(p.Worktree.Folder, "model.bin"), []byte("version https://git-lfs.github.com/spec/v1\noid sha256:0000000000000000000000000000000000000000000000000000000000000000\nsize 42\n"), 0o600))

		rev, err := h.r.PrepareChange(h.ctx, res.ID)
		check(t, err)
		if !rev.HasLFS || len(rev.Remotes) != 1 || rev.Remotes[0].CanPush {
			t.Fatalf("LFS review = %+v", rev)
		}
		AttachPublishConfirm(h.r, func(context.Context, PublishConfirm) bool { return true })
		if _, err := h.r.CommitChange(h.ctx, CommitChangeRequest{Token: rev.Token, Message: "lfs", IdentityID: id.ID, Remote: "origin"}); err == nil || !strings.Contains(err.Error(), "Git LFS") {
			t.Fatalf("commit+push LFS err = %v", err)
		}
		commitRes, err := h.r.CommitChange(h.ctx, CommitChangeRequest{Token: rev.Token, Message: "lfs", IdentityID: id.ID})
		check(t, err)
		if commitRes.Commit == "" {
			t.Fatal("commit of LFS pointer failed")
		}
		rev2, err := h.r.PrepareChange(h.ctx, res.ID)
		check(t, err)
		if _, err := h.r.PushChange(h.ctx, PushChangeRequest{Token: rev2.Token, Remote: "origin"}); err == nil || !strings.Contains(err.Error(), "Git LFS") {
			t.Fatalf("push LFS err = %v", err)
		}
	})

	t.Run("paused run, paused linked rerun, uncertain attempt, and shutdown while open", func(t *testing.T) {
		h := newWorktreeHarness(t, wf, "worktrees")
		id, err := h.m.SaveCommitIdentity(h.ctx, storage.CommitIdentity{Name: "Gate", Email: "gate@example.com"})
		check(t, err)
		h.project.CommitIdentityID = id.ID
		h.project, err = h.m.SaveProject(h.ctx, h.project)
		check(t, err)
		h.reviewAndConfirm()

		// Paused run refuses.
		resetAt := time.Now().Add(20 * time.Minute).Truncate(time.Second)
		check(t, os.WriteFile(filepath.Join(h.trace, "limit"), []byte(fmt.Sprintf("%d", resetAt.Unix())), 0o600))
		p, res := h.start(h.req)
		h.waitStopped(res.ID)
		if _, err := h.r.PrepareChange(h.ctx, res.ID); err == nil || err.Error() != errWorktreeNotEnded.Error() {
			t.Fatalf("paused prepare err = %v", err)
		}

		// Finish parent, pause linked rerun: parent refuses PrepareChange.
		_, err = h.r.ResumeRun(h.ctx, res.ID)
		check(t, err)
		parent := h.waitStopped(res.ID)
		check(t, os.WriteFile(filepath.Join(h.trace, "limit"), []byte(fmt.Sprintf("%d", resetAt.Unix())), 0o600))
		child, err := h.r.RerunFromStep(h.ctx, LinkedRerunRequest{ParentRunID: res.ID, StepID: "edit", Sequence: parent.LastSequence})
		check(t, err)
		h.waitStopped(child.ID)
		if _, err := h.r.PrepareChange(h.ctx, res.ID); err == nil || err.Error() != errWorktreeNotEnded.Error() {
			t.Fatalf("paused linked rerun prepare err = %v", err)
		}
		check(t, h.r.CancelActiveRun(h.ctx, child.ID))

		// Uncertain attempt refuses PrepareChange.
		uncID := "uncertain-wt"
		v, err := h.m.prepare(h.ctx, h.project.ID, h.workflow.ID, map[string]string{}, false)
		check(t, err)
		v.frozen.Workspace = p.Worktree.Folder
		snap, err := h.m.db.LoadRunSnapshot(h.ctx, res.ID)
		check(t, err)
		v.frozen.Worktree = snap.Frozen.Worktree
		check(t, h.m.db.SaveReviewedSnapshot(h.ctx, v.key, uncID, v.frozen))
		_, err = h.m.db.StartRun(h.ctx, uncID)
		check(t, err)
		key := executor.AttemptKey{RunID: uncID, StepID: "edit", AttemptID: "a1"}
		check(t, h.m.db.BeginAttempt(h.ctx, key))
		_, err = h.m.db.CommitOutcome(h.ctx, key, storage.Failed, nil, nil, storage.OutcomeOptions{Uncertain: true})
		check(t, err)
		if _, err := h.r.PrepareChange(h.ctx, uncID); err == nil || err.Error() != errReviewUncertain.Error() {
			t.Fatalf("uncertain prepare err = %v", err)
		}

		// Shutdown while confirmation is open does not hang and commits nothing.
		check(t, os.WriteFile(filepath.Join(p.Worktree.Folder, "shut.txt"), []byte("x\n"), 0o600))
		rev, err := h.r.PrepareChange(h.ctx, res.ID)
		check(t, err)
		inConfirm := make(chan struct{})
		AttachPublishConfirm(h.r, func(ctx context.Context, _ PublishConfirm) bool {
			close(inConfirm)
			<-ctx.Done()
			return false
		})
		errCh := make(chan error, 1)
		go func() {
			_, commitErr := h.r.CommitChange(h.ctx, CommitChangeRequest{Token: rev.Token, Message: "shut", IdentityID: id.ID})
			errCh <- commitErr
		}()
		<-inConfirm
		doneShut := make(chan struct{})
		go func() {
			ShutdownRuns(h.r)
			close(doneShut)
		}()
		select {
		case <-doneShut:
		case <-time.After(10 * time.Second):
			t.Fatal("ShutdownRuns hung while commit confirmation was open")
		}
		if err := <-errCh; err == nil {
			t.Fatal("expected error on shutdown during commit confirmation")
		}
		if h.git(p.Worktree.Folder, "rev-parse", "HEAD") != rev.Parent {
			t.Fatal("commit happened during shutdown")
		}
	})
}
