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
	path        string
	mode        string
	usageMode   string
	fixtureDir  string
	projectDir  string
	promptOut   string
	lastReq     StartRequest
	usageCalled bool
	usageCwd    string
}

func (f *fixtureTransport) Probe(ctx context.Context, args ...string) (string, []byte, error) {
	cmd := exec.Command(f.path, args...)
	cmd.Env = append(os.Environ(), "VELA_FIXTURE_MODE=agy-"+f.mode)
	out, err := cmd.Output()
	return f.path, out, err
}

func (f *fixtureTransport) Usage(ctx context.Context, cwd string) ([]byte, error) {
	f.usageCalled = true
	f.usageCwd = cwd
	m := f.usageMode
	if m == "" {
		m = f.mode
	}
	cmd := exec.CommandContext(ctx, f.path, "usage", "--json")
	cmd.Dir = cwd
	cmd.Env = append(os.Environ(), "VELA_FIXTURE_MODE=agy-"+m)
	return cmd.Output()
}

func (f *fixtureTransport) Start(ctx context.Context, req StartRequest) (SessionConn, error) {
	f.lastReq = req
	extra := append(slices.Clone(req.ExtraEnv),
		"VELA_FIXTURE_MODE=agy-"+f.mode,
		"VELA_FIXTURE_DIR="+f.fixtureDir,
		"VELA_FIXTURE_PROJECT="+f.projectDir,
	)
	if f.promptOut != "" {
		extra = append(extra, "VELA_FIXTURE_PROMPT_OUT="+f.promptOut)
	}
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
	if a.effStartTimeout() != 90*time.Second ||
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

	// WorkspaceWrite and RunCommands without Ask.
	a = base
	a.Level = WorkspaceWrite
	runRefusal(a, att)

	a = base
	a.Level = RunCommands
	runRefusal(a, att)

	// Invalid Session.From (traversal or self) refused before starting a process.
	attTrav := att
	attTrav.Session = executor.Session{From: "../other"}
	if r := runRefusal(base, attTrav); r != executor.SessionUnavailable {
		t.Fatalf("Session.From traversal refusal = %q, want %q", r, executor.SessionUnavailable)
	}
	attSelf := att
	attSelf.Session = executor.Session{From: att.Key.AttemptID}
	if r := runRefusal(base, attSelf); r != executor.SessionUnavailable {
		t.Fatalf("Session.From self refusal = %q, want %q", r, executor.SessionUnavailable)
	}

	// Unknown level.
	a = base
	a.Level = "full-access"
	runRefusal(a, att)
}

func TestPrivateDirSettingsAndAgentFiles(t *testing.T) {
	ws := resolvedTempDir(t)
	base := resolvedTempDir(t)

	for _, level := range []Level{ReadOnly, WorkspaceWrite, RunCommands} {
		dir, cwd, err := preparePrivateDir(base, "att-"+string(level), ws, level, level == RunCommands)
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
		hasCmdDeny := slices.Contains(s.Permissions.Deny, "command(*)")
		if (level != RunCommands) != hasCmdDeny {
			t.Fatalf("level=%s hasCmdDeny=%v deny=%v", level, hasCmdDeny, s.Permissions.Deny)
		}
		hasWriteAllow := slices.Contains(s.Permissions.Allow, "write_file("+ws+")")
		if (level == RunCommands) != hasWriteAllow {
			t.Fatalf("level=%s hasWriteAllow=%v allow=%v", level, hasWriteAllow, s.Permissions.Allow)
		}
		agentRaw, err := os.ReadFile(filepath.Join(dir, "config", "agents", "vela.md"))
		if err != nil {
			t.Fatal(err)
		}
		hasWriteTool := strings.Contains(string(agentRaw), "write_file")
		if (level != ReadOnly) != hasWriteTool {
			t.Fatalf("level=%s vela.md:\n%s", level, agentRaw)
		}
		hasCmdTool := strings.Contains(string(agentRaw), "run_command")
		if (level == RunCommands) != hasCmdTool {
			t.Fatalf("level=%s vela.md:\n%s", level, agentRaw)
		}
		hasAskTool := strings.Contains(string(agentRaw), "ask_question")
		if (level == RunCommands) != hasAskTool {
			t.Fatalf("level=%s hasAskTool=%v vela.md:\n%s", level, hasAskTool, agentRaw)
		}
	}

	// Must fail if directory already exists.
	if _, _, err := preparePrivateDir(base, "att-read-only", ws, ReadOnly, false); err == nil {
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
	_, _, denied, _, _, _ := evaluatePermission(t.Context(), a, att, "sess-1", json.RawMessage(`"1"`),
		makeParams("write_file", map[string]any{"Path": linked, "Content": "y"}), false)
	if !denied {
		t.Fatal("hard link should be denied")
	}

	// .git refused.
	_, _, denied, _, _, _ = evaluatePermission(t.Context(), a, att, "sess-1", json.RawMessage(`"2"`),
		makeParams("write_file", map[string]any{"Path": gitCfg, "Content": "y"}), false)
	if !denied {
		t.Fatal(".git path should be denied")
	}

	// Unknown edit_file field refused.
	_, _, denied, _, _, _ = evaluatePermission(t.Context(), a, att, "sess-1", json.RawMessage(`"3"`),
		makeParams("edit_file", map[string]any{"Path": filepath.Join(ws, "c.txt"), "Target": "a", "Replacement": "b", "Extra": 1}), false)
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
	_, _, denied, reason, _, _ := evaluatePermission(t.Context(), aSwap, att, "sess-1", json.RawMessage(`"4"`),
		makeParams("write_file", map[string]any{"Path": swapTarget, "Content": "x"}), false)
	if !denied || !strings.Contains(reason, "changed") {
		t.Fatalf("swap should be denied, got denied=%v reason=%q", denied, reason)
	}

	// Foreign session permission request -> refused without marking attempt denied.
	pForeign := makeParams("write_file", map[string]any{"Path": filepath.Join(ws, "ok.txt"), "Content": "x"})
	pForeign.SessionID = "other-session"
	_, foreign, denied, _, _, _ := evaluatePermission(t.Context(), a, att, "sess-1", json.RawMessage(`"5"`), pForeign, false)
	if !foreign || denied {
		t.Fatalf("foreign=%v denied=%v, want foreign=true denied=false", foreign, denied)
	}

	// Option list with only allow_always (no allow_once) -> cancelled and denied.
	pAlways := makeParams("write_file", map[string]any{"Path": filepath.Join(ws, "new.txt"), "Content": "x"})
	pAlways.Options = []permissionOption{{OptionID: "always", Kind: "allow_always"}}
	reply, _, denied, _, _, _ := evaluatePermission(t.Context(), a, att, "sess-1", json.RawMessage(`"6"`), pAlways, false)
	rawReply, _ := json.Marshal(reply)
	if !denied || !strings.Contains(string(rawReply), `"cancelled"`) {
		t.Fatalf("allow_always only: denied=%v reply=%s", denied, rawReply)
	}
	_ = io.EOF
}

func TestProjectFileListGitAndNonGit(t *testing.T) {
	// 1. Non-Git workspace: skips .git and symlinks, sorts, emits activity and prompt.
	t.Run("non-git", func(t *testing.T) {
		promptOut := filepath.Join(resolvedTempDir(t), "prompt.txt")
		res, events, _, _, tr, err := runOffline(t, "success", ReadOnly, nil, func(a *Adapter, att *executor.Attempt) {
			a.Transport.(*fixtureTransport).promptOut = promptOut
			_ = os.MkdirAll(filepath.Join(att.Workspace, "sub"), 0o700)
			_ = os.WriteFile(filepath.Join(att.Workspace, "sub", "alpha.txt"), []byte("a"), 0o600)
			_ = os.MkdirAll(filepath.Join(att.Workspace, "sub", ".git"), 0o700)
			_ = os.WriteFile(filepath.Join(att.Workspace, "sub", ".git", "HEAD"), []byte("ref"), 0o600)
		})
		if err != nil || res.Status != executor.Completed {
			t.Fatalf("err=%v res=%+v", err, res)
		}
		if tr.usageCalled {
			t.Fatal("usage should not be called on success")
		}
		rawPrompt, err := os.ReadFile(promptOut)
		if err != nil {
			t.Fatal(err)
		}
		p := string(rawPrompt)
		if !strings.Contains(p, "Project files:\nedit.txt\nnote.txt\nsub/alpha.txt") {
			t.Fatalf("unexpected file list in prompt:\n%s", p)
		}
		if strings.Contains(p, ".git") || strings.Contains(p, "link") {
			t.Fatalf("prompt leaked .git or symlink:\n%s", p)
		}
		var sawActivity bool
		for _, ev := range events {
			if ev.Kind == executor.Activity && ev.Text == "Project file list: 3 files" {
				sawActivity = true
			}
		}
		if !sawActivity {
			t.Fatalf("missing file list activity in %+v", events)
		}
	})

	// 2. Git work tree: excludes ignored files and deleted tracked files; corrupt .git refuses.
	t.Run("git-and-corrupt", func(t *testing.T) {
		ws := resolvedTempDir(t)
		runGit := func(args ...string) {
			t.Helper()
			cmd := exec.Command("/usr/bin/git", args...)
			cmd.Dir = ws
			cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=a", "GIT_AUTHOR_EMAIL=a@b", "GIT_COMMITTER_NAME=a", "GIT_COMMITTER_EMAIL=a@b")
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("git %v: %v\n%s", args, err, out)
			}
		}
		runGit("init", "-q")
		if err := os.WriteFile(filepath.Join(ws, ".gitignore"), []byte("ignored.log\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(ws, "kept.txt"), []byte("ok"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(ws, "gone.txt"), []byte("bye"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(ws, "ignored.log"), []byte("secret"), 0o600); err != nil {
			t.Fatal(err)
		}
		runGit("add", ".gitignore", "kept.txt", "gone.txt")
		if err := os.Remove(filepath.Join(ws, "gone.txt")); err != nil {
			t.Fatal(err)
		}

		listText, shown, err := projectFileList(t.Context(), ws)
		if err != nil {
			t.Fatalf("buildProjectFileList: %v", err)
		}
		if shown != 2 || !strings.Contains(listText, "kept.txt") || strings.Contains(listText, "ignored.log") || strings.Contains(listText, "gone.txt") {
			t.Fatalf("shown=%d list:\n%s", shown, listText)
		}

		// Corrupt .git -> must refuse rather than fall back to walking ignored.log!
		if err := os.RemoveAll(filepath.Join(ws, ".git")); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(ws, ".git"), []byte("not-a-valid-gitdir\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, _, err := projectFileList(t.Context(), ws); err == nil {
			t.Fatal("expected error for corrupt .git rather than fallback walk")
		}
	})

	t.Run("unreadable-subfolder", func(t *testing.T) {
		ws := resolvedTempDir(t)
		if err := os.WriteFile(filepath.Join(ws, "seen.txt"), nil, 0o600); err != nil {
			t.Fatal(err)
		}
		closed := filepath.Join(ws, "closed")
		if err := os.Mkdir(closed, 0o000); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(closed, 0o700) })
		listText, shown, err := projectFileList(t.Context(), ws)
		if err != nil || shown != 1 || !strings.Contains(listText, "seen.txt") {
			t.Fatalf("shown=%d err=%v list:\n%s", shown, err, listText)
		}
	})

	// 3. Truncation at 2,000 names.
	t.Run("truncation", func(t *testing.T) {
		ws := resolvedTempDir(t)
		for i := 0; i < 2010; i++ {
			name := filepath.Join(ws, "f"+strconv.Itoa(10000+i)+".txt")
			if err := os.WriteFile(name, nil, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		listText, shown, err := projectFileList(t.Context(), ws)
		if err != nil {
			t.Fatalf("buildProjectFileList: %v", err)
		}
		if shown != maxFileListNames || !strings.Contains(listText, "This list is cut") || !strings.Contains(listText, "2000") {
			t.Fatalf("shown=%d len=%d tail=%q", shown, len(listText), listText[max(0, len(listText)-80):])
		}
		if len(listText) > maxFileListBytes {
			t.Fatalf("listText len = %d > %d", len(listText), maxFileListBytes)
		}
	})
}

func TestOfflineQuestions(t *testing.T) {
	// 1. Choice answer ("Red") -> maps to const "1".
	t.Run("choice", func(t *testing.T) {
		var gotInq executor.Inquiry
		res, _, _, _, _, err := runOffline(t, "question", ReadOnly, nil, func(_ *Adapter, att *executor.Attempt) {
			att.Ask = func(_ context.Context, inq executor.Inquiry) ([]string, error) {
				gotInq = inq
				return []string{"Red"}, nil
			}
		})
		if err != nil || res.Status != executor.Completed || res.FinalResponse != "Answer: Red" {
			t.Fatalf("err=%v res=%+v", err, res)
		}
		if len(gotInq.Questions) != 1 || gotInq.Questions[0].Question != "Which color?" || len(gotInq.Questions[0].Options) != 2 {
			t.Fatalf("gotInq = %+v", gotInq)
		}
	})

	// 2. Free-form answer ("Blue") -> maps to q1_other.
	t.Run("other", func(t *testing.T) {
		res, _, _, _, _, err := runOffline(t, "question", ReadOnly, nil, func(_ *Adapter, att *executor.Attempt) {
			att.Ask = func(_ context.Context, _ executor.Inquiry) ([]string, error) {
				return []string{"Blue"}, nil
			}
		})
		if err != nil || res.Status != executor.Completed || res.FinalResponse != "Answer: Blue" {
			t.Fatalf("err=%v res=%+v", err, res)
		}
	})

	// 3. Questions off (attempt.Ask == nil) -> declined and QuestionsOff.
	t.Run("questions-off", func(t *testing.T) {
		res, _, _, _, _, err := runOffline(t, "question-off", ReadOnly, nil, nil)
		if err != nil || res.Status != executor.Failed || res.Reason != executor.QuestionsOff {
			t.Fatalf("err=%v res=%+v, want QuestionsOff", err, res)
		}
	})

	// 4. Unsupported schema (nested object) and multi-select -> UnshowableAsk.
	for _, mode := range []string{"question-odd", "question-multi"} {
		t.Run(mode, func(t *testing.T) {
			called := false
			res, _, _, _, _, err := runOffline(t, mode, ReadOnly, nil, func(_ *Adapter, att *executor.Attempt) {
				att.Ask = func(_ context.Context, _ executor.Inquiry) ([]string, error) {
					called = true
					return []string{"Red"}, nil
				}
			})
			if err != nil || res.Status != executor.Failed || res.Reason != executor.UnshowableAsk || called {
				t.Fatalf("mode=%s err=%v res=%+v called=%v", mode, err, res, called)
			}
		})
	}

	// 5. ErrUnanswered -> Unanswered.
	t.Run("unanswered", func(t *testing.T) {
		res, _, _, _, _, err := runOffline(t, "question", ReadOnly, nil, func(_ *Adapter, att *executor.Attempt) {
			att.Ask = func(_ context.Context, _ executor.Inquiry) ([]string, error) {
				return nil, executor.ErrUnanswered
			}
		})
		if err != nil || res.Status != executor.Failed || res.Reason != executor.Unanswered {
			t.Fatalf("err=%v res=%+v, want Unanswered", err, res)
		}
	})

	// 6. Foreign session elicitation is declined without touching attempt.
	t.Run("foreign", func(t *testing.T) {
		inquiries := 0
		reply, foreign, failReason := handleElicitation(t.Context(), executor.Attempt{}, "sess-1", json.RawMessage(`"9"`),
			json.RawMessage(`{"sessionId":"other","mode":"form","requestedSchema":{"type":"object","properties":{"q1":{"type":"string","title":"Hi?"}}}}`),
			&inquiries, nil)
		if !foreign || failReason != "" || reply["action"] != "decline" || inquiries != 0 {
			t.Fatalf("foreign=%v fail=%q reply=%v inquiries=%d", foreign, failReason, reply, inquiries)
		}
	})
}

func TestUsageLimitParsingAndOfflineIntegration(t *testing.T) {
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	r1 := now.Add(2 * time.Hour).Format(time.RFC3339)
	r2 := now.Add(5 * time.Hour).Format(time.RFC3339)

	// Gemini model matches gemini-* buckets and takes latest reset time.
	raw := []byte(`{"command":{"name":"usage","data":{"groups":[` +
		`{"buckets":[` +
		`{"id":"gemini-5h","remaining_fraction":0,"reset_time":"` + r1 + `"},` +
		`{"id":"gemini-weekly","remaining_fraction":0,"reset_time":"` + r2 + `"},` +
		`{"id":"gemini-disabled","disabled":true,"remaining_fraction":0,"reset_time":""}` +
		`]},` +
		`{"buckets":[{"id":"3p-5h","remaining_fraction":0,"reset_time":"` + r1 + `"}]}` +
		`]}}}`)
	got := parseUsageLimit(raw, "gemini-4-hydrogen", now)
	if got.Kind != executor.LimitUsage || !got.ResetsAt.Equal(now.Add(5*time.Hour)) {
		t.Fatalf("gemini limit = %+v", got)
	}

	// Non-gemini model matches 3p-* buckets only.
	got3p := parseUsageLimit(raw, "claude-sonnet", now)
	if got3p.Kind != executor.LimitUsage || !got3p.ResetsAt.Equal(now.Add(2*time.Hour)) {
		t.Fatalf("3p limit = %+v", got3p)
	}

	// Missing reset_time on any empty bucket yields zero ResetsAt (unknown).
	rawUnknown := []byte(`{"command":{"name":"usage","data":{"groups":[{"buckets":[` +
		`{"id":"gemini-5h","remaining_fraction":0,"reset_time":"` + r1 + `"},` +
		`{"id":"gemini-weekly","remaining_fraction":0,"reset_time":""}` +
		`]}]}}}`)
	gotUnknown := parseUsageLimit(rawUnknown, "gemini-4-hydrogen", now)
	if gotUnknown.Kind != executor.LimitUsage || !gotUnknown.ResetsAt.IsZero() {
		t.Fatalf("unknown reset = %+v", gotUnknown)
	}

	// Offline prompt error + limit usage -> LimitUsage with future reset time.
	for _, mode := range []string{"limit", "limit-no-usage"} {
		t.Run(mode, func(t *testing.T) {
			res, _, _, _, tr, err := runOffline(t, mode, ReadOnly, nil, nil)
			if err != nil {
				t.Fatalf("err = %v", err)
			}
			if !tr.usageCalled || tr.usageCwd != tr.lastReq.Cwd {
				t.Fatalf("usageCalled=%v usageCwd=%q want %q", tr.usageCalled, tr.usageCwd, tr.lastReq.Cwd)
			}
			if res.Status != executor.Failed || res.UsageLimit.Kind != executor.LimitUsage || res.UsageLimit.ResetsAt.IsZero() {
				t.Fatalf("res = %+v, want LimitUsage with ResetsAt", res)
			}
		})
	}

	// Broken usage JSON leaves original failure unchanged.
	t.Run("usage-broken", func(t *testing.T) {
		res, _, _, _, tr, err := runOffline(t, "prompt-error", ReadOnly, nil, func(a *Adapter, _ *executor.Attempt) {
			a.Transport.(*fixtureTransport).usageMode = "usage-broken"
		})
		if err != nil || !tr.usageCalled || res.Status != executor.Failed || res.UsageLimit.Kind != "" {
			t.Fatalf("usage-broken: err=%v called=%v res=%+v", err, tr.usageCalled, res)
		}
	})
}

func TestOfflineRunCommandsAndLeftovers(t *testing.T) {
	// 1. Approved command runs, Ask sees exact CommandLine (not toolSummary), prompt has command-folder note and no file list.
	t.Run("command-allow", func(t *testing.T) {
		promptOut := filepath.Join(resolvedTempDir(t), "prompt.txt")
		var asked string
		res, events, _, _, _, err := runOffline(t, "command", RunCommands, func(_ context.Context, _ executor.AttemptKey, _, desc string) bool {
			asked = desc
			return true
		}, func(a *Adapter, _ *executor.Attempt) {
			a.Transport.(*fixtureTransport).promptOut = promptOut
		})
		if err != nil || res.Status != executor.Completed || res.FinalResponse != "VELA_OK" {
			t.Fatalf("err=%v res=%+v", err, res)
		}
		if asked != "Run command:\necho VELA_CMD" || strings.Contains(asked, "Run fixture command") {
			t.Fatalf("asked = %q", asked)
		}
		rawPrompt, err := os.ReadFile(promptOut)
		if err != nil {
			t.Fatal(err)
		}
		p := string(rawPrompt)
		if !strings.Contains(p, "Commands start in another, empty folder") || strings.Contains(p, "Project files:") {
			t.Fatalf("unexpected run-commands prompt:\n%s", p)
		}
		for _, ev := range events {
			if strings.Contains(ev.Text, "Project file list:") {
				t.Fatalf("file list activity should not be emitted at run-commands: %+v", ev)
			}
		}
	})

	// 2. Denied command fails.
	t.Run("command-deny", func(t *testing.T) {
		res, _, _, _, _, err := runOffline(t, "command", RunCommands, func(context.Context, executor.AttemptKey, string, string) bool {
			return false
		}, nil)
		if err != nil || res.Status != executor.Failed || !strings.Contains(res.Reason, "User denied run_command") {
			t.Fatalf("err=%v res=%+v", err, res)
		}
	})

	// 3. BypassSandbox: true -> refused without asking.
	t.Run("command-bypass", func(t *testing.T) {
		asked := false
		res, _, _, _, _, err := runOffline(t, "command-outside", RunCommands, func(context.Context, executor.AttemptKey, string, string) bool {
			asked = true
			return true
		}, nil)
		if err != nil || res.Status != executor.Failed || asked || !strings.Contains(res.Reason, "BypassSandbox") {
			t.Fatalf("err=%v res=%+v asked=%v", err, res, asked)
		}
	})

	t.Run("bypass-only-false", func(t *testing.T) {
		for value, refused := range map[string]bool{"false": false, "null": true, "0": true, "true": true} {
			raw := json.RawMessage(`{"CommandLine":"ls","BypassSandbox":` + value + `}`)
			if _, _, why := checkRunCommandInput(raw, raw); (why != "") != refused {
				t.Errorf("BypassSandbox %s: %q", value, why)
			}
		}
	})

	// 4. Unknown field -> refused naming the field.
	t.Run("command-unknown-field", func(t *testing.T) {
		asked := false
		res, _, _, _, _, err := runOffline(t, "command-unknown-field", RunCommands, func(context.Context, executor.AttemptKey, string, string) bool {
			asked = true
			return true
		}, nil)
		if err != nil || res.Status != executor.Failed || asked || !strings.Contains(res.Reason, "ExtraFlag") {
			t.Fatalf("err=%v res=%+v asked=%v", err, res, asked)
		}
	})

	// 5. Tampered CommandLine under same toolCallId -> fails.
	t.Run("command-tamper", func(t *testing.T) {
		res, _, _, _, _, err := runOffline(t, "command-tamper", RunCommands, func(context.Context, executor.AttemptKey, string, string) bool {
			return true
		}, nil)
		if err != nil || res.Status != executor.Failed || !strings.Contains(res.Reason, "different command") {
			t.Fatalf("err=%v res=%+v", err, res)
		}
	})

	// A command that ran unasked is noticed also when it ended badly.
	t.Run("command-unasked", func(t *testing.T) {
		res, _, _, _, _, err := runOffline(t, "command-unasked", RunCommands, func(context.Context, executor.AttemptKey, string, string) bool {
			return true
		}, nil)
		if err != nil || res.Status != executor.Failed || !strings.Contains(res.Reason, "without asking") {
			t.Fatalf("err=%v res=%+v", err, res)
		}
	})

	// 6. Control characters / bidi / bracket spelled out; > 4 KiB refused.
	t.Run("command-visible-and-limit", func(t *testing.T) {
		raw, _ := json.Marshal(map[string]any{"CommandLine": "echo \u202e⟨\x07ok"})
		_, text, why := checkRunCommandInput(raw, raw)
		if why != "" || text != "Run command:\necho ⟨U+202E⟩⟨U+27E8⟩⟨U+0007⟩ok" {
			t.Fatalf("text=%q why=%q", text, why)
		}
		longRaw, _ := json.Marshal(map[string]any{"CommandLine": strings.Repeat("a", maxCommandQuestion+1)})
		_, _, why = checkRunCommandInput(longRaw, longRaw)
		if !strings.Contains(why, "too long") {
			t.Fatalf("long command why=%q", why)
		}
	})

	// 7. Unasked write inside workspace allowed at RunCommands; unasked write to .git refused.
	t.Run("unasked-write-and-git", func(t *testing.T) {
		allowAll := func(context.Context, executor.AttemptKey, string, string) bool { return true }
		res, _, _, _, _, err := runOffline(t, "write-unasked", RunCommands, allowAll, nil)
		if err != nil || res.Status != executor.Completed {
			t.Fatalf("write-unasked at RunCommands: err=%v res=%+v", err, res)
		}
		res, _, _, _, _, err = runOffline(t, "command-write-git", RunCommands, allowAll, nil)
		if err != nil || res.Status != executor.Failed || !strings.Contains(res.Reason, "outside") {
			t.Fatalf("command-write-git at RunCommands: err=%v res=%+v", err, res)
		}
	})

	// 8. Background command outliving normal end -> ErrCleanup and private dir kept.
	t.Run("command-background-normal-end", func(t *testing.T) {
		bin := agentCLIBinary(t)
		ws := resolvedTempDir(t)
		priv := resolvedTempDir(t)
		fixDir := resolvedTempDir(t)
		cleanupChildPIDFile(t, filepath.Join(fixDir, "child.pid"))
		tr := &fixtureTransport{path: bin, mode: "command-background", fixtureDir: fixDir, projectDir: ws}
		a := Adapter{
			Ask:   func(context.Context, executor.AttemptKey, string, string) bool { return true },
			Level: RunCommands, Model: "gemini-4-hydrogen", Effort: "low",
			PrivateDir: priv, Transport: tr,
			startTimeout: 5 * time.Second, cancelTimeout: 2 * time.Second,
			inputGrace: 200 * time.Millisecond, termGrace: 200 * time.Millisecond,
		}
		err := a.Run(t.Context(), executor.Attempt{
			Key: executor.AttemptKey{RunID: "r", StepID: "s", AttemptID: "att-bg"}, Workspace: ws, Prompt: "go",
		}, func(executor.Event) {})
		if !errors.Is(err, executor.ErrCleanup) {
			t.Fatalf("Run = %v, want ErrCleanup", err)
		}
		if _, statErr := os.Stat(filepath.Join(priv, "att-bg")); statErr != nil {
			t.Fatalf("private dir should be kept after ErrCleanup: %v", statErr)
		}
	})

	// 9. Running command cancelled cleanly via session/cancel -> context.Canceled and private dir removed.
	t.Run("command-hang-cancel", func(t *testing.T) {
		bin := agentCLIBinary(t)
		ws := resolvedTempDir(t)
		priv := resolvedTempDir(t)
		fixDir := resolvedTempDir(t)
		cleanupChildPIDFile(t, filepath.Join(fixDir, "child.pid"))
		tr := &fixtureTransport{path: bin, mode: "hang", fixtureDir: fixDir, projectDir: ws}
		a := Adapter{
			Ask:   func(context.Context, executor.AttemptKey, string, string) bool { return true },
			Level: RunCommands, Model: "gemini-4-hydrogen", Effort: "low",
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
			Key: executor.AttemptKey{RunID: "r", StepID: "s", AttemptID: "att-hang"}, Workspace: ws, Prompt: "go",
		}, func(executor.Event) {})
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Run = %v, want context.Canceled", err)
		}
		if _, statErr := os.Stat(filepath.Join(priv, "att-hang")); !os.IsNotExist(statErr) {
			t.Fatalf("private dir not removed after clean cancel")
		}
	})
}

func TestLongPrivateDirWithSpaceAndNoPathLeak(t *testing.T) {
	base := resolvedTempDir(t)
	longPriv := filepath.Join(base, "Library", "Application Support", "Vela Desktop App", "private-agent-dirs")
	if err := os.MkdirAll(longPriv, 0o700); err != nil {
		t.Fatal(err)
	}

	// Normal success with long private dir containing spaces.
	res, events, _, privDir, _, err := runOffline(t, "success", ReadOnly, nil, func(a *Adapter, _ *executor.Attempt) {
		a.PrivateDir = longPriv
	})
	if err != nil || res.Status != executor.Completed {
		t.Fatalf("err=%v res=%+v", err, res)
	}
	if _, statErr := os.Stat(privDir); !os.IsNotExist(statErr) {
		t.Fatalf("long private dir not removed: %v", statErr)
	}
	for _, ev := range events {
		if strings.Contains(ev.Text, longPriv) || strings.Contains(ev.Result.Reason, longPriv) {
			t.Fatalf("private path leaked in event: %+v", ev)
		}
	}

	// Existing attempt folder -> failure reason must not leak private path.
	existing := filepath.Join(longPriv, "att-success")
	if err := os.MkdirAll(existing, 0o700); err != nil {
		t.Fatal(err)
	}
	res, events, _, _, _, err = runOffline(t, "success", ReadOnly, nil, func(a *Adapter, _ *executor.Attempt) {
		a.PrivateDir = longPriv
	})
	if err != nil || res.Status != executor.Failed {
		t.Fatalf("existing dir: err=%v res=%+v", err, res)
	}
	if strings.Contains(res.Reason, longPriv) || strings.Contains(res.Reason, "Application Support") {
		t.Fatalf("private path leaked in reason: %q", res.Reason)
	}
}
