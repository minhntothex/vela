package adapters_test

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/minhntothex/vela/internal/adapters/claude"
	"github.com/minhntothex/vela/internal/adapters/codex"
	"github.com/minhntothex/vela/internal/executor"
	"github.com/minhntothex/vela/internal/workflow"
)

func provider(t *testing.T, name, path string) executor.Adapter {
	t.Helper()
	if name == "claude" {
		transport, err := claude.NewProcessTransport(path)
		if err != nil {
			t.Fatal(err)
		}
		return claude.Adapter{Transport: transport}
	}
	transport, err := codex.NewProcessTransport(path)
	if err != nil {
		t.Fatal(err)
	}
	return codex.Adapter{Transport: transport}
}

func runAttempt(t *testing.T, ctx context.Context, adapter executor.Adapter, workspace string) ([]executor.Event, error) {
	t.Helper()
	attempt := executor.Attempt{
		Key:       executor.AttemptKey{RunID: "run", StepID: "smoke", AttemptID: "first"},
		Workspace: workspace,
		Prompt:    "Use no tools. Do not read or write files. Reply with exactly VELA_OK and nothing else.",
	}
	var events []executor.Event
	err := executor.RunAdapter(ctx, adapter, attempt, func(event executor.Event) {
		events = append(events, event)
		if event.Key != attempt.Key {
			t.Error("event has the wrong attempt key")
		}
	})
	return events, err
}

func TestLiveProviders(t *testing.T) {
	if os.Getenv("VELA_LIVE_PROVIDERS") != "1" {
		t.Skip("enable with VELA_LIVE_PROVIDERS=1 and an existing authenticated installation")
	}
	for _, name := range []string{"claude", "codex"} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
			defer cancel()
			adapter := provider(t, name, "")
			caps, err := adapter.Detect(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if name == "claude" && caps.Authentication != executor.Available {
				t.Fatal("existing Claude login not verified")
			}
			t.Logf("version %s, interrupt=%d, permissions=%d, questions=%d, authentication=%d",
				caps.Version, caps.Interrupt, caps.Permissions, caps.Questions, caps.Authentication)
			workspace, err := os.MkdirTemp("", "vela-live-")
			if err != nil {
				t.Fatal("create live workspace failed")
			}
			events, err := runAttempt(t, ctx, adapter, workspace)
			if !errors.Is(err, executor.ErrCleanup) {
				defer os.RemoveAll(workspace)
			}
			if err != nil {
				t.Fatal(err)
			}
			result := verifyTerminal(t, events, executor.Completed, false)
			if result.FinalResponse != "VELA_OK" {
				t.Fatal("live response differed from the expected synthetic output")
			}
			entries, err := os.ReadDir(workspace)
			if err != nil || len(entries) != 0 {
				t.Fatal("live workspace changed or could not be read")
			}
			t.Log("exact VELA_OK, one matching terminal, disposable workspace unchanged")
		})
	}
}

func verifyTerminal(t *testing.T, events []executor.Event, want executor.Status, wantAck bool) executor.Result {
	t.Helper()
	var count, acknowledgements int
	var result executor.Result
	for i, event := range events {
		switch event.Kind {
		case executor.Acknowledged:
			acknowledgements++
		case executor.Terminal:
			count++
			result = event.Result
			if i != len(events)-1 {
				t.Error("terminal was not last")
			}
		}
	}
	expected := 1
	if want == "" {
		expected = 0
	}
	if count != expected || result.Status != want || (acknowledgements == 1) != wantAck || acknowledgements > 1 {
		t.Fatalf("terminal count=%d status=%q acknowledgements=%d", count, result.Status, acknowledgements)
	}
	if want != executor.Completed && result.FinalResponse != "" {
		t.Error("non-success supplied final output")
	}
	return result
}

func agentFixture(t *testing.T) string {
	t.Helper()
	binary := filepath.Join(t.TempDir(), "vela-agent-fixture")
	buildCtx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	build := exec.CommandContext(buildCtx, "go", "build", "-mod=readonly", "-o", binary, "../../testdata/agentcli")
	build.WaitDelay = time.Second
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build fixture: %v\n%s", err, out)
	}
	// Run the newly built binary once under buildCtx so macOS first-launch
	// verification does not consume process.Probe's 5s timeout under load.
	warm := exec.CommandContext(buildCtx, binary, "--version")
	warm.WaitDelay = time.Second
	if out, err := warm.CombinedOutput(); err != nil {
		t.Fatalf("warm fixture: %v\n%s", err, out)
	}
	return binary
}

// The largest prompt Vela resolves goes through the real process transport and
// comes back, plain and with the worst JSON escaping.
func TestProcessLargePrompt(t *testing.T) {
	binary := agentFixture(t)
	t.Setenv("VELA_FIXTURE_MODE", "codex-large")
	for name, prompt := range map[string]string{
		"plain":   strings.Repeat("a", workflow.MaxInlineBytes),
		"escaped": strings.Repeat("\x01<&>", workflow.MaxInlineBytes/4),
	} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
			defer cancel()
			var events []executor.Event
			err := executor.RunAdapter(ctx, provider(t, "codex", binary), executor.Attempt{
				Key:       executor.AttemptKey{RunID: "run", StepID: "large", AttemptID: "first"},
				Workspace: t.TempDir(), Prompt: prompt,
			}, func(event executor.Event) { events = append(events, event) })
			if err != nil {
				t.Fatal(err)
			}
			result := verifyTerminal(t, events, executor.Completed, false)
			if result.FinalResponse != fmt.Sprintf("%x", sha256.Sum256([]byte(prompt))) {
				t.Fatal("the server did not receive the prompt unchanged")
			}
		})
	}
}

func TestProcessAdapters(t *testing.T) {
	binary := agentFixture(t)
	for _, name := range []string{"claude", "codex"} {
		for _, tc := range []struct {
			mode   string
			status executor.Status
			ack    bool
		}{
			{"success", executor.Completed, false},
			{"failure", executor.Failed, false},
			{"cancel", executor.Interrupted, true},
			{"ack-only", "", true},
			{"oversize", "", false},
			{"hang", "", false},
		} {
			t.Run(name+"/"+tc.mode, func(t *testing.T) {
				t.Setenv("VELA_FIXTURE_MODE", name+"-"+tc.mode)
				adapter := provider(t, name, binary)
				if caps, err := adapter.Detect(t.Context()); err != nil || caps.Executable != binary ||
					caps.Interrupt != executor.Available {
					t.Fatalf("fixture detection failed: %v", err)
				}
				workspace := filepath.Join(t.TempDir(), "workspace with spaces")
				if err := os.Mkdir(workspace, 0700); err != nil {
					t.Fatal(err)
				}
				limit := 10 * time.Second
				if tc.mode == "hang" {
					limit = 2 * time.Second
				}
				ctx, cancel := context.WithTimeout(t.Context(), limit)
				defer cancel()
				if tc.ack {
					done := make(chan struct{})
					defer func() { cancel(); <-done }()
					go func() {
						defer close(done)
						for ctx.Err() == nil {
							if _, err := os.Stat(filepath.Join(workspace, "parent-ready")); err == nil {
								cancel()
								return
							}
							time.Sleep(5 * time.Millisecond)
						}
					}()
				}
				events, err := runAttempt(t, ctx, adapter, workspace)
				if (err != nil) != (tc.status == "") || errors.Is(err, executor.ErrCleanup) {
					t.Fatalf("unexpected outcome: %v", err)
				}
				if tc.mode == "hang" && !errors.Is(ctx.Err(), context.DeadlineExceeded) {
					t.Fatal("hanging attempt did not reach its deadline")
				}
				if strings.Contains(fmt.Sprint(events, err), "fixture-secret") {
					t.Fatal("private diagnostics leaked")
				}
				if !slices.ContainsFunc(events, func(event executor.Event) bool {
					return event.Kind == executor.Diagnostic &&
						event.Text == "Provider stderr: at least 65536 bytes discarded (count capped)"
				}) {
					t.Error("missing bounded stderr diagnostic")
				}
				result := verifyTerminal(t, events, tc.status, tc.ack)
				if tc.status == executor.Completed && result.FinalResponse != "VELA_OK" {
					t.Fatal("incorrect final response")
				}
				checkGone(t, workspace, "parent-ready")
				if tc.mode == "hang" {
					checkGone(t, workspace, "child-ready")
				}
			})
		}
	}
}

func checkGone(t *testing.T, workspace, name string) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(workspace, name))
	if err != nil {
		t.Fatalf("fixture readiness missing: %s", name)
	}
	pid, err := strconv.Atoi(string(data))
	if err != nil || pid <= 1 {
		t.Fatal("invalid fixture PID")
	}
	if err := syscall.Kill(pid, 0); err != syscall.ESRCH {
		t.Errorf("owned fixture process still present or unverified: %v", err)
	}
}
