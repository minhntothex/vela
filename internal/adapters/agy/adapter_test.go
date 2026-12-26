package agy

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/minhntothex/vela/internal/adapters"
	"github.com/minhntothex/vela/internal/executor"
	"github.com/minhntothex/vela/internal/process"
)

var (
	fixtureOnce sync.Once
	fixtureBin  string
	fixtureErr  error
)

func agentCLIBinary(t *testing.T) string {
	t.Helper()
	fixtureOnce.Do(func() {
		dir, err := os.MkdirTemp("", "vela-agy-fixture-*")
		if err != nil {
			fixtureErr = err
			return
		}
		bin := filepath.Join(dir, "agentcli")
		cmd := exec.Command("go", "build", "-o", bin, "../../../testdata/agentcli")
		if out, err := cmd.CombinedOutput(); err != nil {
			fixtureErr = errors.New(string(out) + ": " + err.Error())
			return
		}
		fixtureBin = bin
	})
	if fixtureErr != nil {
		t.Fatal(fixtureErr)
	}
	return fixtureBin
}

func resolvedTempDir(t *testing.T) string {
	t.Helper()
	d, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// fixtureTransport wraps ProcessTransport and injects VELA_FIXTURE_* env vars.
type fixtureTransport struct {
	path       string
	mode       string
	fixtureDir string
	projectDir string
	lastReq    StartRequest
}

func (f *fixtureTransport) Probe(ctx context.Context, args ...string) (string, []byte, error) {
	cmd := exec.Command(f.path, args...)
	cmd.Env = append(os.Environ(), "VELA_FIXTURE_MODE=agy-"+f.mode)
	out, err := cmd.Output()
	return f.path, out, err
}

func (f *fixtureTransport) Start(ctx context.Context, req StartRequest) (SessionConn, error) {
	f.lastReq = req
	extra := append(slices.Clone(req.ExtraEnv),
		"VELA_FIXTURE_MODE=agy-"+f.mode,
		"VELA_FIXTURE_DIR="+f.fixtureDir,
		"VELA_FIXTURE_PROJECT="+f.projectDir,
	)
	return process.OpenStdioWithOptions(ctx, f.path, req.Cwd, MaxLineBytes, process.Options{
		InputGrace:       req.InputGrace,
		TermGrace:        req.TermGrace,
		TrackDescendants: true,
		ExtraEnv:         extra,
	}, req.Args...)
}

func cleanupChildPIDFile(t *testing.T, pidFile string) {
	t.Helper()
	t.Cleanup(func() {
		data, err := os.ReadFile(pidFile)
		if err != nil {
			return
		}
		pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
		if err != nil || pid <= 0 {
			return
		}
		_ = syscall.Kill(-pid, syscall.SIGKILL)
		_ = syscall.Kill(pid, syscall.SIGKILL)
	})
}

func TestDefaultTimings(t *testing.T) {
	var a Adapter
	if a.effStartTimeout() != 15*time.Second ||
		a.effCancelTimeout() != 5*time.Second ||
		a.effInputGrace() != 15*time.Second ||
		a.effTermGrace() != 5*time.Second {
		t.Fatalf("unexpected defaults: start=%v cancel=%v input=%v term=%v",
			a.effStartTimeout(), a.effCancelTimeout(), a.effInputGrace(), a.effTermGrace())
	}
}

func TestDetectVersionAndAuth(t *testing.T) {
	bin := agentCLIBinary(t)

	// 1. Tested version 1.6.4.
	caps, err := (Adapter{Transport: &fixtureTransport{path: bin, mode: "success"}}).Detect(t.Context())
	if err != nil {
		t.Fatalf("Detect = %v", err)
	}
	if caps.Version != TestedVersion || caps.Authentication != executor.Unknown || caps.Interrupt != executor.Available {
		t.Fatalf("caps = %+v", caps)
	}

	// 2. Untested version 1.6.5 -> refused naming both found and tested version.
	_, err = (Adapter{Transport: &fixtureTransport{path: bin, mode: "version"}}).Detect(t.Context())
	if err == nil || !strings.Contains(err.Error(), "1.6.5") || !strings.Contains(err.Error(), TestedVersion) {
		t.Fatalf("version Detect err = %v, want found 1.6.5 and tested %s", err, TestedVersion)
	}
}

func TestPreStartRefusalsAndValidateOptions(t *testing.T) {
	if err := adapters.ValidateOptions("agy", "gemini-4-hydrogen", "low"); err != nil {
		t.Fatalf("valid agy options rejected: %v", err)
	}
	for _, tc := range [][2]string{
		{"", "low"},
		{"gemini-4-hydrogen", ""},
		{"gemini-4-hydrogen", "max"},
		{"bad model", "low"},
	} {
		if err := adapters.ValidateOptions("agy", tc[0], tc[1]); err == nil {
			t.Fatalf("ValidateOptions(agy, %q, %q) = nil, want error", tc[0], tc[1])
		}
	}

	ws := resolvedTempDir(t)
	priv := resolvedTempDir(t)
	// A transport that panics if Start is ever called.
	neverStart := &fixtureTransport{path: "/nonexistent/never-called"}

	base := Adapter{
		Level:      ReadOnly,
		Model:      "gemini-4-hydrogen",
		Effort:     "low",
		PrivateDir: priv,
		Transport:  neverStart,
	}
	runRefusal := func(a Adapter, att executor.Attempt) string {
		t.Helper()
		var terminal *executor.Result
		err := a.Run(t.Context(), att, func(e executor.Event) {
			if e.Kind == executor.Terminal {
				r := e.Result
				terminal = &r
			}
		})
		if err != nil {
			t.Fatalf("Run error = %v, want nil with Failed terminal", err)
		}
		if terminal == nil || terminal.Status != executor.Failed || terminal.Reason == "" {
			t.Fatalf("terminal = %+v, want Failed with reason", terminal)
		}
		return terminal.Reason
	}

	att := executor.Attempt{
		Key:       executor.AttemptKey{RunID: "r1", StepID: "s1", AttemptID: "a1"},
		Workspace: ws,
		Prompt:    "Read note.txt",
	}

	// Missing model / effort / invalid effort.
	a := base
	a.Model = ""
	runRefusal(a, att)

	a = base
	a.Effort = "xhigh"
	runRefusal(a, att)

	// Prompt starting with "/".
	attSlash := att
	attSlash.Prompt = "  /plan"
	runRefusal(base, attSlash)

	// Workspace with glob/pattern metacharacters.
	badWS := filepath.Join(ws, "dir[1]")
	if err := os.Mkdir(badWS, 0o700); err != nil {
		t.Fatal(err)
	}
	attBadWS := att
	attBadWS.Workspace = badWS
	runRefusal(base, attBadWS)

	// Unresolved symlink workspace.
	linkWS := filepath.Join(ws, "sym")
	if err := os.Symlink(ws, linkWS); err != nil {
		t.Fatal(err)
	}
	attLinkWS := att
	attLinkWS.Workspace = linkWS
	runRefusal(base, attLinkWS)

	// WorkspaceWrite without Ask.
	a = base
	a.Level = WorkspaceWrite
	runRefusal(a, att)

	// Unknown level.
	a = base
	a.Level = "run-commands"
	runRefusal(a, att)
}

func TestPrivateDirSettingsAndAgentFiles(t *testing.T) {
	ws := resolvedTempDir(t)
	base := resolvedTempDir(t)

	for _, level := range []Level{ReadOnly, WorkspaceWrite} {
		dir, cwd, err := preparePrivateDir(base, "att-"+string(level), ws, level)
		if err != nil {
			t.Fatalf("preparePrivateDir(%s): %v", level, err)
		}
		info, err := os.Stat(dir)
		if err != nil || info.Mode().Perm() != 0o700 {
			t.Fatalf("dir perm = %v, err = %v", info.Mode().Perm(), err)
		}
		if entries, err := os.ReadDir(cwd); err != nil || len(entries) != 0 {
			t.Fatalf("cwd not empty: %v, %v", entries, err)
		}
		sPath := filepath.Join(dir, "antigravity-cli", "settings.json")
		sInfo, err := os.Stat(sPath)
		if err != nil || sInfo.Mode().Perm() != 0o600 {
			t.Fatalf("settings perm = %v, err = %v", sInfo.Mode().Perm(), err)
		}
		raw, err := os.ReadFile(sPath)
		if err != nil {
			t.Fatal(err)
		}
		var s agySettings
		if err := json.Unmarshal(raw, &s); err != nil {
			t.Fatal(err)
		}
		hasWriteDeny := slices.Contains(s.Permissions.Deny, "write_file(*)")
		if (level == ReadOnly) != hasWriteDeny {
			t.Fatalf("level=%s hasWriteDeny=%v deny=%v", level, hasWriteDeny, s.Permissions.Deny)
		}
		agentRaw, err := os.ReadFile(filepath.Join(dir, "config", "agents", "vela.md"))
		if err != nil {
			t.Fatal(err)
		}
		hasWriteTool := strings.Contains(string(agentRaw), "write_file")
		if (level == WorkspaceWrite) != hasWriteTool {
			t.Fatalf("level=%s vela.md:\n%s", level, agentRaw)
		}
	}

	// Must fail if directory already exists.
	if _, _, err := preparePrivateDir(base, "att-read-only", ws, ReadOnly); err == nil {
		t.Fatal("expected error when attempt private directory already exists")
	}
}

func runOffline(t *testing.T, mode string, level Level, ask AskPermission, configure func(*Adapter, *executor.Attempt)) (executor.Result, []executor.Event, []string, string, *fixtureTransport, error) {
	t.Helper()
	bin := agentCLIBinary(t)
	ws := resolvedTempDir(t)
	priv := resolvedTempDir(t)
	fixDir := resolvedTempDir(t)

	if err := os.WriteFile(filepath.Join(ws, "note.txt"), []byte("NOTE\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ws, "edit.txt"), []byte("hello OLD world\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	outside := resolvedTempDir(t)
	if err := os.Symlink(outside, filepath.Join(ws, "link")); err != nil {
		t.Fatal(err)
	}

	tr := &fixtureTransport{path: bin, mode: mode, fixtureDir: fixDir, projectDir: ws}
	a := Adapter{
		Ask:           ask,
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
	var providerErrs []string
	att := executor.Attempt{
		Key:           executor.AttemptKey{RunID: "run1", StepID: "step1", AttemptID: "att-" + mode},
		Workspace:     ws,
		Prompt:        "Inspect note.txt",
		ProviderError: func(s string) { providerErrs = append(providerErrs, s) },
	}
	if configure != nil {
		configure(&a, &att)
	}
	var events []executor.Event
	var terminal executor.Result
	err := a.Run(t.Context(), att, func(e executor.Event) {
		events = append(events, e)
		if e.Kind == executor.Terminal {
			terminal = e.Result
		}
	})
	return terminal, events, providerErrs, filepath.Join(priv, att.Key.AttemptID), tr, err
}

func TestOfflineSuccessAndArgs(t *testing.T) {
	res, events, _, privDir, tr, err := runOffline(t, "success", ReadOnly, nil, nil)
	if err != nil {
		t.Fatalf("Run error = %v", err)
	}
	if res.Status != executor.Completed || res.FinalResponse != "VELA_OK" {
		t.Fatalf("result = %+v, want Completed VELA_OK", res)
	}
	if _, statErr := os.Stat(privDir); !os.IsNotExist(statErr) {
		t.Fatalf("private dir not removed: %v", statErr)
	}
	// Exact env and args.
	if !slices.Contains(tr.lastReq.ExtraEnv, "AGY_CLI_DISABLE_AUTO_UPDATE=1") {
		t.Fatalf("ExtraEnv = %v", tr.lastReq.ExtraEnv)
	}
	wantArgs := []string{"acp", "--stdio", "--sandbox", "--disable-telemetry", "--gemini-dir=" + privDir, "--agent", "vela"}
	if !slices.Equal(tr.lastReq.Args, wantArgs) {
		t.Fatalf("Args = %v, want %v", tr.lastReq.Args, wantArgs)
	}
	// Thoughts excluded, tool activity & usage emitted.
	var sawRead, sawUsage bool
	for _, ev := range events {
		if strings.Contains(ev.Text, "Inspecting the project file first") {
			t.Fatalf("thought leaked into event: %+v", ev)
		}
		if ev.Kind == executor.Activity && ev.Text == "read_file note.txt" {
			sawRead = true
		}
		if ev.Kind == executor.Activity && strings.HasPrefix(ev.Text, "Token usage:") {
			sawUsage = true
		}
	}
	if !sawRead || !sawUsage {
		t.Fatalf("sawRead=%v sawUsage=%v", sawRead, sawUsage)
	}
}

func TestOfflineWriteAndEditModes(t *testing.T) {
	// Write allowed -> file written.
	var asked string
	res, _, _, privDir, tr, err := runOffline(t, "write", WorkspaceWrite, func(_ context.Context, _ executor.AttemptKey, _, desc string) bool {
		asked = desc
		return true
	}, nil)
	if err != nil || res.Status != executor.Completed || res.FinalResponse != "VELA_OK" {
		t.Fatalf("write allow: err=%v res=%+v", err, res)
	}
	if asked != "Write written.txt" {
		t.Fatalf("asked = %q", asked)
	}
	got, err := os.ReadFile(filepath.Join(tr.projectDir, "written.txt"))
	if err != nil || string(got) != "VELA_WRITTEN" {
		t.Fatalf("written.txt = %q, %v", got, err)
	}
	if _, statErr := os.Stat(privDir); !os.IsNotExist(statErr) {
		t.Fatalf("private dir not removed")
	}

	// Write denied -> no file written, attempt fails.
	res, _, _, _, tr, err = runOffline(t, "write", WorkspaceWrite, func(context.Context, executor.AttemptKey, string, string) bool {
		return false
	}, nil)
	if err != nil || res.Status != executor.Failed || !strings.Contains(res.Reason, "User denied") {
		t.Fatalf("write deny: err=%v res=%+v", err, res)
	}
	if _, statErr := os.Stat(filepath.Join(tr.projectDir, "written.txt")); !os.IsNotExist(statErr) {
		t.Fatalf("denied write still created file")
	}

	// Edit allowed -> file modified.
	res, _, _, _, tr, err = runOffline(t, "edit", WorkspaceWrite, func(context.Context, executor.AttemptKey, string, string) bool {
		return true
	}, nil)
	if err != nil || res.Status != executor.Completed || res.FinalResponse != "VELA_EDITED" {
		t.Fatalf("edit allow: err=%v res=%+v", err, res)
	}
	got, err = os.ReadFile(filepath.Join(tr.projectDir, "edit.txt"))
	if err != nil || string(got) != "hello NEW world\n" {
		t.Fatalf("edit.txt = %q, %v", got, err)
	}

	// Write through symlink -> refused without asking.
	askCalled := false
	res, _, _, _, _, err = runOffline(t, "write-link", WorkspaceWrite, func(context.Context, executor.AttemptKey, string, string) bool {
		askCalled = true
		return true
	}, nil)
	if err != nil || res.Status != executor.Failed || askCalled {
		t.Fatalf("write-link: err=%v res=%+v askCalled=%v", err, res, askCalled)
	}
}

func TestOfflineFailureModesAndSecretIsolation(t *testing.T) {
	allowAll := func(context.Context, executor.AttemptKey, string, string) bool { return true }
	for _, tc := range []struct {
		mode   string
		level  Level
		status executor.Status
		reason string
	}{
		{"late", ReadOnly, executor.Completed, ""},
		{"version", ReadOnly, executor.Failed, "vela works with antigravity 1.6.4. this is 1.6.5."},
		{"slow-exit", ReadOnly, executor.Failed, "by itself"},
		{"no-agent", ReadOnly, executor.Failed, "without a model request"},
		{"write-unasked", WorkspaceWrite, executor.Failed, "without asking"},
		{"read-unasked", ReadOnly, executor.Failed, "outside the project"},
		{"read-outside", ReadOnly, executor.Failed, "outside"},
		{"rule-denied", WorkspaceWrite, executor.Failed, "denied"},
		{"unknown-tool", ReadOnly, executor.Failed, "unlisted tool"},
		{"unknown-command", ReadOnly, executor.Failed, "unknown command"},
		{"wrong-model", ReadOnly, executor.Failed, "model"},
		{"wrong-effort", ReadOnly, executor.Failed, "effort"},
		{"no-login", ReadOnly, executor.Failed, "sign in"},
		{"no-answer", ReadOnly, executor.Failed, "final response"},
		{"running-tool", ReadOnly, executor.Failed, "still running"},
		{"oversize", ReadOnly, executor.Failed, "protocol"},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			res, _, _, privDir, _, err := runOffline(t, tc.mode, tc.level, allowAll, nil)
			if err != nil {
				t.Fatalf("err = %v", err)
			}
			if res.Status != tc.status {
				t.Fatalf("status = %s, want %s (reason=%q)", res.Status, tc.status, res.Reason)
			}
			if tc.reason != "" && !strings.Contains(strings.ToLower(res.Reason), tc.reason) {
				t.Fatalf("reason = %q, want substring %q", res.Reason, tc.reason)
			}
			if _, statErr := os.Stat(privDir); !os.IsNotExist(statErr) {
				t.Fatalf("private dir not removed: %v", statErr)
			}
		})
	}

	// Provider error with secret must appear ONLY in ProviderError, never in any event or reason.
	res, events, provErrs, _, _, err := runOffline(t, "prompt-error", ReadOnly, nil, nil)
	if err != nil || res.Status != executor.Failed {
		t.Fatalf("prompt-error: err=%v res=%+v", err, res)
	}
	if len(provErrs) == 0 || !strings.Contains(provErrs[0], "fixture-secret") {
		t.Fatalf("ProviderError = %v", provErrs)
	}
	for _, ev := range events {
		if strings.Contains(ev.Text, "fixture-secret") || strings.Contains(ev.Result.Reason, "fixture-secret") {
			t.Fatalf("secret leaked in event: %+v", ev)
		}
	}
}

func TestOfflineCancelAndCleanupErrors(t *testing.T) {
	bin := agentCLIBinary(t)

	// 1. Clean cancel via session/cancel -> returns context.Canceled, removes private dir.
	t.Run("hang-cancel", func(t *testing.T) {
		ws := resolvedTempDir(t)
		priv := resolvedTempDir(t)
		fixDir := resolvedTempDir(t)
		cleanupChildPIDFile(t, filepath.Join(fixDir, "child.pid"))
		tr := &fixtureTransport{path: bin, mode: "hang-cancel", fixtureDir: fixDir, projectDir: ws}
		a := Adapter{
			Level: ReadOnly, Model: "gemini-4-hydrogen", Effort: "low",
			PrivateDir: priv, Transport: tr,
			startTimeout: 5 * time.Second, cancelTimeout: 3 * time.Second,
			inputGrace: 2 * time.Second, termGrace: 500 * time.Millisecond,
		}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		go func() {
			deadline := time.Now().Add(5 * time.Second)
			for time.Now().Before(deadline) {
				if _, err := os.Stat(filepath.Join(fixDir, "ready")); err == nil {
					cancel()
					return
				}
				time.Sleep(10 * time.Millisecond)
			}
		}()
		err := a.Run(ctx, executor.Attempt{
			Key: executor.AttemptKey{RunID: "r", StepID: "s", AttemptID: "att-cancel"}, Workspace: ws, Prompt: "go",
		}, func(executor.Event) {})
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Run = %v, want context.Canceled", err)
		}
		if _, statErr := os.Stat(filepath.Join(priv, "att-cancel")); !os.IsNotExist(statErr) {
			t.Fatalf("private dir not removed after clean cancel")
		}
	})

	// 2. hang-deaf and crash leave detached child -> ErrCleanup and private dir is KEPT.
	for _, mode := range []string{"hang-deaf", "crash"} {
		t.Run(mode, func(t *testing.T) {
			ws := resolvedTempDir(t)
			priv := resolvedTempDir(t)
			fixDir := resolvedTempDir(t)
			cleanupChildPIDFile(t, filepath.Join(fixDir, "child.pid"))
			tr := &fixtureTransport{path: bin, mode: mode, fixtureDir: fixDir, projectDir: ws}
			a := Adapter{
				Level: ReadOnly, Model: "gemini-4-hydrogen", Effort: "low",
				PrivateDir: priv, Transport: tr,
				startTimeout: 5 * time.Second, cancelTimeout: 300 * time.Millisecond,
				inputGrace: 200 * time.Millisecond, termGrace: 200 * time.Millisecond,
			}
			err := a.Run(t.Context(), executor.Attempt{
				Key: executor.AttemptKey{RunID: "r", StepID: "s", AttemptID: "att-" + mode}, Workspace: ws, Prompt: "go",
			}, func(executor.Event) {})
			if !errors.Is(err, executor.ErrCleanup) {
				t.Fatalf("%s Run = %v, want ErrCleanup", mode, err)
			}
			if _, statErr := os.Stat(filepath.Join(priv, "att-"+mode)); statErr != nil {
				t.Fatalf("private dir should be kept after ErrCleanup: %v", statErr)
			}
		})
	}
}

func TestPermissionHardLinksDotGitAndSwapBetweenAskAndReply(t *testing.T) {
	ws := resolvedTempDir(t)
	outside := resolvedTempDir(t)

	// Hard link file inside workspace -> refused.
	orig := filepath.Join(ws, "a.txt")
	linked := filepath.Join(ws, "b.txt")
	if err := os.WriteFile(orig, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(orig, linked); err != nil {
		t.Fatal(err)
	}

	// .git path -> refused.
	gitDir := filepath.Join(ws, ".git")
	if err := os.Mkdir(gitDir, 0o700); err != nil {
		t.Fatal(err)
	}
	gitCfg := filepath.Join(gitDir, "config")
	if err := os.WriteFile(gitCfg, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}

	att := executor.Attempt{Key: executor.AttemptKey{RunID: "r", StepID: "s", AttemptID: "a"}, Workspace: ws}
	opts := []permissionOption{
		{OptionID: "allow", Kind: "allow_once"},
		{OptionID: "deny", Kind: "reject_once"},
	}

	makeParams := func(tool string, args any) permissionParams {
		b, _ := json.Marshal(args)
		return permissionParams{
			SessionID: "sess-1",
			ToolCall:  permissionToolCall{ToolCallID: "c1", Name: tool, Args: b, RawInput: b},
			Options:   opts,
		}
	}

	a := Adapter{Level: WorkspaceWrite, Ask: func(context.Context, executor.AttemptKey, string, string) bool { return true }}

	// Hard link refused.
	_, _, denied, _, _ := evaluatePermission(t.Context(), a, att, "sess-1", json.RawMessage(`"1"`),
		makeParams("write_file", map[string]any{"Path": linked, "Content": "y"}))
	if !denied {
		t.Fatal("hard link should be denied")
	}

	// .git refused.
	_, _, denied, _, _ = evaluatePermission(t.Context(), a, att, "sess-1", json.RawMessage(`"2"`),
		makeParams("write_file", map[string]any{"Path": gitCfg, "Content": "y"}))
	if !denied {
		t.Fatal(".git path should be denied")
	}

	// Unknown edit_file field refused.
	_, _, denied, _, _ = evaluatePermission(t.Context(), a, att, "sess-1", json.RawMessage(`"3"`),
		makeParams("edit_file", map[string]any{"Path": filepath.Join(ws, "c.txt"), "Target": "a", "Replacement": "b", "Extra": 1}))
	if !denied {
		t.Fatal("unknown edit_file field should be denied")
	}

	// File swapped for a symlink between Ask and re-check -> refused!
	swapTarget := filepath.Join(ws, "swap.txt")
	if err := os.WriteFile(swapTarget, []byte("orig"), 0o600); err != nil {
		t.Fatal(err)
	}
	aSwap := Adapter{
		Level: WorkspaceWrite,
		Ask: func(context.Context, executor.AttemptKey, string, string) bool {
			_ = os.Remove(swapTarget)
			_ = os.Symlink(filepath.Join(outside, "evil.txt"), swapTarget)
			return true
		},
	}
	_, _, denied, reason, _ := evaluatePermission(t.Context(), aSwap, att, "sess-1", json.RawMessage(`"4"`),
		makeParams("write_file", map[string]any{"Path": swapTarget, "Content": "x"}))
	if !denied || !strings.Contains(reason, "changed") {
		t.Fatalf("swap should be denied, got denied=%v reason=%q", denied, reason)
	}

	// Foreign session permission request -> refused without marking attempt denied.
	pForeign := makeParams("write_file", map[string]any{"Path": filepath.Join(ws, "ok.txt"), "Content": "x"})
	pForeign.SessionID = "other-session"
	_, foreign, denied, _, _ := evaluatePermission(t.Context(), a, att, "sess-1", json.RawMessage(`"5"`), pForeign)
	if !foreign || denied {
		t.Fatalf("foreign=%v denied=%v, want foreign=true denied=false", foreign, denied)
	}

	// Option list with only allow_always (no allow_once) -> cancelled and denied.
	pAlways := makeParams("write_file", map[string]any{"Path": filepath.Join(ws, "new.txt"), "Content": "x"})
	pAlways.Options = []permissionOption{{OptionID: "always", Kind: "allow_always"}}
	reply, _, denied, _, _ := evaluatePermission(t.Context(), a, att, "sess-1", json.RawMessage(`"6"`), pAlways)
	rawReply, _ := json.Marshal(reply)
	if !denied || !strings.Contains(string(rawReply), `"cancelled"`) {
		t.Fatalf("allow_always only: denied=%v reply=%s", denied, rawReply)
	}
	_ = io.EOF
}
