package app

import (
	"context"
	"crypto/rand"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/minhntothex/vela/internal/artifacts"
	"github.com/minhntothex/vela/internal/executor"
	"github.com/minhntothex/vela/internal/storage"
	"github.com/minhntothex/vela/internal/workflow"
)

func seedRunWithAttempt(t *testing.T, m *Management, runID, stepID, attemptID string, ws string, finish storage.Status, opt storage.OutcomeOptions) {
	t.Helper()
	ctx := t.Context()
	def := workflow.Definition{
		Version: 1, Name: "Flow " + runID,
		Steps: []workflow.Step{{ID: stepID, Type: workflow.Agent, Agent: "agy", Prompt: "Check."}},
	}
	vID := "v-" + runID
	check(t, m.db.SaveWorkflowVersion(ctx, storage.WorkflowVersion{ID: vID, WorkflowID: "wf-" + runID, Definition: def}))
	_, err := m.db.CreateRunSnapshot(ctx, runID, vID, ws, nil)
	check(t, err)
	_, err = m.db.StartRun(ctx, runID)
	check(t, err)
	key := executor.AttemptKey{RunID: runID, StepID: stepID, AttemptID: attemptID}
	check(t, m.db.BeginAttempt(ctx, key))
	if finish != "" {
		var cause error
		if opt.Uncertain {
			cause = executor.ErrCleanup
		}
		_, err = m.db.CommitOutcome(ctx, key, finish, cause, nil, opt)
		check(t, err)
	}
}

func makeAttemptDir(t *testing.T, agyDir, name string) string {
	t.Helper()
	dir := filepath.Join(agyDir, name)
	check(t, os.MkdirAll(filepath.Join(dir, "antigravity-cli"), 0o700))
	check(t, os.WriteFile(filepath.Join(dir, "antigravity-cli", "settings.json"), []byte(`{"ok":true}`), 0o600))
	return dir
}

func TestAGYSweepRulesSymlinksAndForeignEntries(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	ws := filepath.Join(root, "ws")
	check(t, os.Mkdir(ws, 0o700))
	ws, err := filepath.EvalSymlinks(ws)
	check(t, err)

	m := open(t, filepath.Join(root, "vela.db"))
	store, err := artifacts.Open(root, 1<<20)
	check(t, err)
	defer store.Close()
	r := NewRuns(m, store, nil)
	agyDir := filepath.Join(root, "agy")
	check(t, os.Mkdir(agyDir, 0o700))
	AttachAGYDir(r, agyDir)

	// 1. Completed attempt WITH stored session (session_id == attempt_id) -> stays.
	idKeptSession := rand.Text()
	seedRunWithAttempt(t, m, "run-kept", "s1", idKeptSession, ws, storage.Completed, storage.OutcomeOptions{Session: idKeptSession})
	makeAttemptDir(t, agyDir, idKeptSession)

	// 2. Completed attempt WITHOUT stored session -> removed.
	idNoSession := rand.Text()
	seedRunWithAttempt(t, m, "run-nosess", "s1", idNoSession, ws, storage.Completed, storage.OutcomeOptions{})
	dirNoSession := makeAttemptDir(t, agyDir, idNoSession)
	// Plant a nested symlink inside the removable folder pointing to an outside dir;
	// removing the folder must unlink the symlink without touching the target.
	outsideTarget := filepath.Join(root, "outside-target")
	check(t, os.Mkdir(outsideTarget, 0o700))
	outsideFile := filepath.Join(outsideTarget, "keep.txt")
	check(t, os.WriteFile(outsideFile, []byte("precious"), 0o600))
	check(t, os.Symlink(outsideTarget, filepath.Join(dirNoSession, "escape-link")))

	// 3. Uncertain attempt (cleanup failed, unresolved) -> stays.
	idUncertain := rand.Text()
	seedRunWithAttempt(t, m, "run-uncertain", "s1", idUncertain, ws, storage.Failed, storage.OutcomeOptions{Uncertain: true})
	makeAttemptDir(t, agyDir, idUncertain)

	// 4. Active/paused run attempt -> stays.
	idPaused := rand.Text()
	seedRunWithAttempt(t, m, "run-paused", "s1", idPaused, ws, "", storage.OutcomeOptions{})
	makeAttemptDir(t, agyDir, idPaused)

	// 5. Orphan attempt ID not in DB -> removed.
	idOrphan := rand.Text()
	makeAttemptDir(t, agyDir, idOrphan)

	// 6. Direct child symlink with valid attempt ID name -> untouched, target untouched.
	idChildLink := rand.Text()
	childLinkTarget := filepath.Join(root, "child-link-target")
	check(t, os.Mkdir(childLinkTarget, 0o700))
	childLinkFile := filepath.Join(childLinkTarget, "keep.txt")
	check(t, os.WriteFile(childLinkFile, []byte("keep"), 0o600))
	check(t, os.Symlink(childLinkTarget, filepath.Join(agyDir, idChildLink)))

	// 7. Foreign file and foreign folder -> untouched silently.
	foreignFile := filepath.Join(agyDir, "notes.txt")
	check(t, os.WriteFile(foreignFile, []byte("hi"), 0o600))
	foreignDir := filepath.Join(agyDir, "not-an-attempt")
	check(t, os.Mkdir(foreignDir, 0o700))

	check(t, SweepAGYDir(ctx, r))

	// Must stay:
	for _, p := range []string{
		filepath.Join(agyDir, idKeptSession),
		filepath.Join(agyDir, idUncertain),
		filepath.Join(agyDir, idPaused),
		filepath.Join(agyDir, idChildLink),
		childLinkFile,
		outsideFile,
		foreignFile,
		foreignDir,
	} {
		if _, err := os.Lstat(p); err != nil {
			t.Fatalf("expected %s to remain: %v", p, err)
		}
	}
	// Must be removed:
	for _, p := range []string{
		filepath.Join(agyDir, idNoSession),
		filepath.Join(agyDir, idOrphan),
	} {
		if _, err := os.Lstat(p); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("expected %s to be removed, got err=%v", p, err)
		}
	}

	// Resolving the uncertain attempt removes its folder immediately.
	risks, err := r.survivorRuns(ctx, ws, "")
	check(t, err)
	var uncertainRisks []storage.WorkspaceRisk
	for _, rk := range risks {
		if rk.RunID == "run-uncertain" {
			uncertainRisks = append(uncertainRisks, rk)
		}
	}
	if len(uncertainRisks) == 0 {
		t.Fatal("expected survivor risk for run-uncertain")
	}
	// Acknowledge only if survivorRuns matches; here run-paused is also running so include all current risks.
	check(t, r.acknowledgeSurvivors(ctx, ws, "", risks))
	if _, err := os.Lstat(filepath.Join(agyDir, idUncertain)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected resolved uncertain folder to be removed, got err=%v", err)
	}

	// agyDir itself is a symlink -> SweepAGYDir and AGYSessionUsage never follow it.
	linkAGY := filepath.Join(root, "agy-symlink")
	realTarget := filepath.Join(root, "real-agy")
	check(t, os.Mkdir(realTarget, 0o700))
	idInsideLink := rand.Text()
	makeAttemptDir(t, realTarget, idInsideLink)
	check(t, os.Symlink(realTarget, linkAGY))
	AttachAGYDir(r, linkAGY)
	check(t, SweepAGYDir(ctx, r))
	if _, err := os.Lstat(filepath.Join(realTarget, idInsideLink)); err != nil {
		t.Fatalf("symlink agyDir was followed: %v", err)
	}
	u, err := r.AGYSessionUsage(ctx)
	check(t, err)
	if u.Count != 0 || u.Bytes != 0 {
		t.Fatalf("symlink agyDir usage = %+v, want zero", u)
	}
}

func TestAGYUsageCleanupFailureAndConcurrentDeletion(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	ws := filepath.Join(root, "ws")
	check(t, os.Mkdir(ws, 0o700))
	ws, err := filepath.EvalSymlinks(ws)
	check(t, err)

	m := open(t, filepath.Join(root, "vela.db"))
	store, err := artifacts.Open(root, 1<<20)
	check(t, err)
	defer store.Close()
	r := NewRuns(m, store, nil)
	agyDir := filepath.Join(root, "agy")
	check(t, os.Mkdir(agyDir, 0o700))
	AttachAGYDir(r, agyDir)
	local := NewLocal(m, nil)
	AttachLocalRuns(local, r)

	// Kept session folder with an unreadable subdirectory -> AGYSessionUsage still succeeds and counts it.
	idKept := rand.Text()
	seedRunWithAttempt(t, m, "run-kept", "s1", idKept, ws, storage.Completed, storage.OutcomeOptions{Session: idKept})
	keptDir := makeAttemptDir(t, agyDir, idKept)
	lockedSub := filepath.Join(keptDir, "locked")
	check(t, os.Mkdir(lockedSub, 0o700))
	check(t, os.WriteFile(filepath.Join(lockedSub, "secret"), []byte("data"), 0o600))
	check(t, os.Chmod(lockedSub, 0o000))
	t.Cleanup(func() { _ = os.Chmod(lockedSub, 0o700) })

	u, err := r.AGYSessionUsage(ctx)
	check(t, err)
	if u.Count != 1 || u.Bytes <= 0 {
		t.Fatalf("AGYSessionUsage = %+v, want count=1 bytes>0", u)
	}

	// Orphan folder whose deletion fails (read-only child dir) does not fail ConfirmCleanup;
	// after permissions are restored, next startup sweep removes it.
	idLocked := rand.Text()
	lockedDir := makeAttemptDir(t, agyDir, idLocked)
	check(t, os.Chmod(filepath.Join(lockedDir, "antigravity-cli"), 0o500))
	check(t, os.Chmod(lockedDir, 0o500))
	t.Cleanup(func() {
		_ = os.Chmod(lockedDir, 0o700)
		_ = os.Chmod(filepath.Join(lockedDir, "antigravity-cli"), 0o700)
	})

	idRemovable := rand.Text()
	makeAttemptDir(t, agyDir, idRemovable)

	prev, err := local.PreviewCleanup(ctx)
	check(t, err)
	if prev.Token == "" || prev.AGYFolders != 2 || prev.AGYBytes <= 0 {
		t.Fatalf("PreviewCleanup = %+v, want 2 AGY folders", prev)
	}
	// ConfirmCleanup succeeds even though idLocked cannot be deleted.
	check(t, local.ConfirmCleanup(ctx, prev.Token, true))
	if _, err := os.Lstat(filepath.Join(agyDir, idRemovable)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected %s removed by ConfirmCleanup, err=%v", idRemovable, err)
	}
	if _, err := os.Lstat(lockedDir); err != nil {
		t.Fatalf("expected locked folder to still exist before chmod: %v", err)
	}

	// Restore permissions and run startup sweep -> lockedDir is now removed.
	check(t, os.Chmod(lockedDir, 0o700))
	check(t, os.Chmod(filepath.Join(lockedDir, "antigravity-cli"), 0o700))
	stop := StartRunRecovery(r)
	defer stop()
	waitCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	check(t, r.waitAGYSweep(waitCtx))
	if _, err := os.Lstat(lockedDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected %s removed on startup sweep, err=%v", lockedDir, err)
	}

	// Two deletions at once on overlapping attempt folders must both succeed cleanly.
	var ids []string
	for range 8 {
		id := rand.Text()
		makeAttemptDir(t, agyDir, id)
		ids = append(ids, id)
	}
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		RemoveAGYAttemptFolders(agyDir, ids)
	}()
	go func() {
		defer wg.Done()
		_ = SweepAGYDir(ctx, r)
	}()
	wg.Wait()
	for _, id := range ids {
		if _, err := os.Lstat(filepath.Join(agyDir, id)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("expected %s removed after concurrent deletions, err=%v", id, err)
		}
	}
}
