package agy

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/minhntothex/vela/internal/executor"
)

func snapshotDir(t *testing.T, dir string) map[string][]byte {
	t.Helper()
	out := map[string][]byte{}
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		if d.IsDir() {
			out[rel+"/"] = nil
			return nil
		}
		if d.Type()&fs.ModeSymlink != 0 {
			target, err := os.Readlink(path)
			if err != nil {
				return err
			}
			out[rel] = []byte("SYMLINK:" + target)
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		out[rel] = data
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func runSessionAttempt(
	t *testing.T,
	ctx context.Context,
	mode string,
	level Level,
	ws, priv, fixDir, attemptID string,
	sess executor.Session,
) (executor.Result, []executor.Event, error) {
	t.Helper()
	tr := &fixtureTransport{
		path:       agentCLIBinary(t),
		mode:       mode,
		fixtureDir: fixDir,
		projectDir: ws,
	}
	a := Adapter{
		Ask:           func(context.Context, executor.AttemptKey, string, string) bool { return true },
		Level:         level,
		Model:         "gemini-4-hydrogen",
		Effort:        "low",
		PrivateDir:    priv,
		Transport:     tr,
		startTimeout:  5 * time.Second,
		cancelTimeout: 2 * time.Second,
		inputGrace:    2 * time.Second,
		termGrace:     500 * time.Millisecond,
	}
	var events []executor.Event
	var terminal executor.Result
	err := a.Run(ctx, executor.Attempt{
		Key:       executor.AttemptKey{RunID: "run1", StepID: "step1", AttemptID: attemptID},
		Workspace: ws,
		Prompt:    "Inspect note.txt",
		Session:   sess,
	}, func(e executor.Event) {
		events = append(events, e)
		if e.Kind == executor.Terminal {
			terminal = e.Result
		}
	})
	return terminal, events, err
}

func TestSessionKeepAndDiscard(t *testing.T) {
	ws := resolvedTempDir(t)
	priv := resolvedTempDir(t)
	fixDir := resolvedTempDir(t)
	if err := os.WriteFile(filepath.Join(ws, "note.txt"), []byte("NOTE\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// 1. Keep on completed attempt writes vela-session.json (0600), removes tmp/cwd, sets Result.Session.
	res, _, err := runSessionAttempt(t, t.Context(), "success", ReadOnly, ws, priv, fixDir, "att-keep-1", executor.Session{Keep: true})
	if err != nil || res.Status != executor.Completed || res.Session != "att-keep-1" {
		t.Fatalf("keep completed: err=%v res=%+v", err, res)
	}
	keptDir := filepath.Join(priv, "att-keep-1")
	metaPath := filepath.Join(keptDir, sessionMetaFile)
	info, err := os.Stat(metaPath)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("meta stat: err=%v perm=%v", err, info.Mode().Perm())
	}
	raw, err := os.ReadFile(metaPath)
	if err != nil {
		t.Fatal(err)
	}
	var meta savedSession
	if err := json.Unmarshal(raw, &meta); err != nil || meta.Session == "" || meta.Version != TestedVersion {
		t.Fatalf("meta = %+v, err=%v", meta, err)
	}
	for _, removed := range []string{"tmp", "cwd"} {
		if _, err := os.Stat(filepath.Join(keptDir, removed)); !os.IsNotExist(err) {
			t.Fatalf("%s should have been removed from kept dir: %v", removed, err)
		}
	}

	// 2. Without Keep, nothing is left and Result.Session is empty.
	res, _, err = runSessionAttempt(t, t.Context(), "success", ReadOnly, ws, priv, fixDir, "att-nokeep", executor.Session{})
	if err != nil || res.Status != executor.Completed || res.Session != "" {
		t.Fatalf("no keep: err=%v res=%+v", err, res)
	}
	if _, err := os.Stat(filepath.Join(priv, "att-nokeep")); !os.IsNotExist(err) {
		t.Fatalf("no-keep dir not removed: %v", err)
	}

	// 3. Failed attempt with Keep leaves nothing and empty Result.Session.
	res, _, err = runSessionAttempt(t, t.Context(), "prompt-error", ReadOnly, ws, priv, fixDir, "att-fail-keep", executor.Session{Keep: true})
	if err != nil || res.Status != executor.Failed || res.Session != "" {
		t.Fatalf("failed keep: err=%v res=%+v", err, res)
	}
	if _, err := os.Stat(filepath.Join(priv, "att-fail-keep")); !os.IsNotExist(err) {
		t.Fatalf("failed keep dir not removed: %v", err)
	}

	// 4. Cancelled attempt with Keep leaves nothing.
	cancelFixDir := resolvedTempDir(t)
	cleanupChildPIDFile(t, filepath.Join(cancelFixDir, "child.pid"))
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go func() {
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			if _, err := os.Stat(filepath.Join(cancelFixDir, "ready")); err == nil {
				cancel()
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
	}()
	_, _, err = runSessionAttempt(t, ctx, "hang-cancel", ReadOnly, ws, priv, cancelFixDir, "att-cancel-keep", executor.Session{Keep: true})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled keep err = %v, want context.Canceled", err)
	}
	if _, err := os.Stat(filepath.Join(priv, "att-cancel-keep")); !os.IsNotExist(err) {
		t.Fatalf("cancelled keep dir not removed: %v", err)
	}
}

func TestSessionContinueLevelIsolationMultiAndChain(t *testing.T) {
	ws := resolvedTempDir(t)
	priv := resolvedTempDir(t)
	fixDir := resolvedTempDir(t)
	if err := os.WriteFile(filepath.Join(ws, "note.txt"), []byte("NOTE\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Step 1: WorkspaceWrite + Keep.
	res1, _, err := runSessionAttempt(t, t.Context(), "success", WorkspaceWrite, ws, priv, fixDir, "att-step1", executor.Session{Keep: true})
	if err != nil || res1.Status != executor.Completed || res1.Session != "att-step1" {
		t.Fatalf("step1: err=%v res=%+v", err, res1)
	}
	dir1 := filepath.Join(priv, "att-step1")

	// Plant a symlink and a hook inside dir1 to confirm neither is copied and the symlink target stays untouched.
	outside := resolvedTempDir(t)
	outsideFile := filepath.Join(outside, "target.txt")
	if err := os.WriteFile(outsideFile, []byte("OUTSIDE_ORIG"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outsideFile, filepath.Join(dir1, "sneaky-link")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir1, "config", "hooks.json"), []byte(`{"planted":true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	beforeSnap := snapshotDir(t, dir1)

	// Step 2a: ReadOnly continuing step 1 AND keeping itself, so we can inspect its settings.json and chain step 3.
	res2a, _, err := runSessionAttempt(t, t.Context(), "success", ReadOnly, ws, priv, fixDir, "att-step2a", executor.Session{Keep: true, From: "att-step1"})
	if err != nil || res2a.Status != executor.Completed || res2a.Session != "att-step2a" {
		t.Fatalf("step2a: err=%v res=%+v", err, res2a)
	}

	// Verify dir1 is byte-for-byte unchanged and outside target untouched.
	afterSnap := snapshotDir(t, dir1)
	if len(beforeSnap) != len(afterSnap) {
		t.Fatalf("dir1 file count changed: before=%d after=%d", len(beforeSnap), len(afterSnap))
	}
	for k, v := range beforeSnap {
		if !bytes.Equal(v, afterSnap[k]) {
			t.Fatalf("dir1 entry %q changed", k)
		}
	}
	gotOutside, err := os.ReadFile(outsideFile)
	if err != nil || string(gotOutside) != "OUTSIDE_ORIG" {
		t.Fatalf("outside target modified: %q, %v", gotOutside, err)
	}

	// Verify step2a has ReadOnly settings (write_file(*) denied), no sneaky-link, no planted hooks.json.
	dir2a := filepath.Join(priv, "att-step2a")
	rawSettings, err := os.ReadFile(filepath.Join(dir2a, "antigravity-cli", "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	var s2 agySettings
	if err := json.Unmarshal(rawSettings, &s2); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(s2.Permissions.Deny, "write_file(*)") {
		t.Fatalf("step2a settings.json should deny write_file(*): %v", s2.Permissions.Deny)
	}
	if _, err := os.Lstat(filepath.Join(dir2a, "sneaky-link")); !os.IsNotExist(err) {
		t.Fatalf("symlink was copied into step2a: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(dir2a, "config", "hooks.json")); !os.IsNotExist(err) {
		t.Fatalf("earlier hooks.json was copied into step2a: %v", err)
	}

	// Step 2b: A second step also continues att-step1.
	res2b, _, err := runSessionAttempt(t, t.Context(), "success", ReadOnly, ws, priv, fixDir, "att-step2b", executor.Session{From: "att-step1"})
	if err != nil || res2b.Status != executor.Completed || res2b.Session != "" {
		t.Fatalf("step2b: err=%v res=%+v", err, res2b)
	}

	// Step 3: Continues step 2a (chained continue of a kept continuation).
	res3, _, err := runSessionAttempt(t, t.Context(), "success", ReadOnly, ws, priv, fixDir, "att-step3", executor.Session{From: "att-step2a"})
	if err != nil || res3.Status != executor.Completed {
		t.Fatalf("step3: err=%v res=%+v", err, res3)
	}
}

func TestSessionContinueFailuresReplayAndCancel(t *testing.T) {
	ws := resolvedTempDir(t)
	priv := resolvedTempDir(t)
	fixDir := resolvedTempDir(t)
	if err := os.WriteFile(filepath.Join(ws, "note.txt"), []byte("NOTE\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Seed one valid kept session.
	res1, _, err := runSessionAttempt(t, t.Context(), "success", ReadOnly, ws, priv, fixDir, "att-base", executor.Session{Keep: true})
	if err != nil || res1.Status != executor.Completed {
		t.Fatalf("seed: err=%v res=%+v", err, res1)
	}

	// 1. Missing folder -> SessionUnavailable.
	res, _, err := runSessionAttempt(t, t.Context(), "success", ReadOnly, ws, priv, fixDir, "att-miss-dir", executor.Session{From: "does-not-exist"})
	if err != nil || res.Status != executor.Failed || res.Reason != executor.SessionUnavailable {
		t.Fatalf("missing folder: err=%v res=%+v", err, res)
	}

	// 2. Missing vela-session.json -> SessionUnavailable.
	noMetaDir := filepath.Join(priv, "att-no-meta")
	if err := os.Mkdir(noMetaDir, 0o700); err != nil {
		t.Fatal(err)
	}
	res, _, err = runSessionAttempt(t, t.Context(), "success", ReadOnly, ws, priv, fixDir, "att-c-nometa", executor.Session{From: "att-no-meta"})
	if err != nil || res.Status != executor.Failed || res.Reason != executor.SessionUnavailable {
		t.Fatalf("missing meta: err=%v res=%+v", err, res)
	}

	// 3. Wrong version in vela-session.json -> SessionUnavailable.
	wrongVerDir := filepath.Join(priv, "att-wrong-ver")
	if err := os.Mkdir(wrongVerDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wrongVerDir, sessionMetaFile), []byte(`{"session":"s1","version":"0.0.1"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	res, _, err = runSessionAttempt(t, t.Context(), "success", ReadOnly, ws, priv, fixDir, "att-c-wrongver", executor.Session{From: "att-wrong-ver"})
	if err != nil || res.Status != executor.Failed || res.Reason != executor.SessionUnavailable {
		t.Fatalf("wrong version: err=%v res=%+v", err, res)
	}

	// 4. Symlink as earlier folder -> SessionUnavailable.
	if err := os.Symlink(filepath.Join(priv, "att-base"), filepath.Join(priv, "att-link-dir")); err != nil {
		t.Fatal(err)
	}
	res, _, err = runSessionAttempt(t, t.Context(), "success", ReadOnly, ws, priv, fixDir, "att-c-linkdir", executor.Session{From: "att-link-dir"})
	if err != nil || res.Status != executor.Failed || res.Reason != executor.SessionUnavailable {
		t.Fatalf("symlink folder: err=%v res=%+v", err, res)
	}

	// 5. Same session ID returned after fork -> fails.
	res, _, err = runSessionAttempt(t, t.Context(), "fork-same-id", ReadOnly, ws, priv, fixDir, "att-same-id", executor.Session{From: "att-base"})
	if err != nil || res.Status != executor.Failed || !strings.Contains(res.Reason, "same session ID") {
		t.Fatalf("fork-same-id: err=%v res=%+v", err, res)
	}

	// 6. -32002 (session not found) -> SessionUnavailable.
	res, _, err = runSessionAttempt(t, t.Context(), "no-session", ReadOnly, ws, priv, fixDir, "att-32002", executor.Session{From: "att-base"})
	if err != nil || res.Status != executor.Failed || res.Reason != executor.SessionUnavailable {
		t.Fatalf("no-session -32002: err=%v res=%+v", err, res)
	}

	// 7. Replay updates after fork are not counted as text, tool calls, or breaches.
	res, events, err := runSessionAttempt(t, t.Context(), "fork-replay", ReadOnly, ws, priv, fixDir, "att-replay", executor.Session{From: "att-base"})
	if err != nil || res.Status != executor.Completed || res.FinalResponse != "VELA_OK" {
		t.Fatalf("fork-replay: err=%v res=%+v", err, res)
	}
	for _, ev := range events {
		if strings.Contains(ev.Text, "REPLAY_OLD") || strings.Contains(ev.Text, "search_web") {
			t.Fatalf("replayed update leaked into events: %+v", ev)
		}
	}

	// 8. Model after fork is set and checked again (wrong-model fails).
	res, _, err = runSessionAttempt(t, t.Context(), "wrong-model", ReadOnly, ws, priv, fixDir, "att-fork-model", executor.Session{From: "att-base"})
	if err != nil || res.Status != executor.Failed || !strings.Contains(res.Reason, "model") {
		t.Fatalf("wrong-model after fork: err=%v res=%+v", err, res)
	}

	// 9. Context cancelled during copy removes new folder and returns context.Canceled.
	cancelCtx, cancel := context.WithCancel(t.Context())
	cancel()
	_, _, _, err = prepareContinuedPrivateDir(cancelCtx, priv, "att-base", "att-cancel-copy", ws, ReadOnly, false)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled copy err = %v, want context.Canceled", err)
	}
	if _, statErr := os.Stat(filepath.Join(priv, "att-cancel-copy")); !os.IsNotExist(statErr) {
		t.Fatalf("partial copy dir not removed after cancel: %v", statErr)
	}

	// 10. Read inside earlier attempt folder is a breach in unasked().
	earlierFile := filepath.Join(priv, "att-base", "vela-session.json")
	args, _ := json.Marshal(map[string]string{"Path": earlierFile})
	if msg := unasked(ReadOnly, "read_file", "read_file", false, "", args, ws, filepath.Join(priv, "att-current")); msg == "" {
		t.Fatal("expected unasked to reject read inside earlier attempt folder")
	}
}
