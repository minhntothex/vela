package executor_test

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/minhntothex/vela/internal/executor"
)

func TestInvalidAttemptKeyDoesNotLaunch(t *testing.T) {
	for _, key := range []executor.AttemptKey{
		{},
		{RunID: " ", StepID: "step", AttemptID: "attempt"},
		{RunID: "run", StepID: "\t", AttemptID: "attempt"},
		{RunID: "run", StepID: "step", AttemptID: "\u2003"},
	} {
		workspace := t.TempDir()
		out := executor.RunCommand(t.Context(), executor.Attempt{Key: key, Workspace: workspace}, executor.Command{
			Executable: "/usr/bin/touch", Args: []string{"launched"}, Timeout: time.Second,
		})
		if out.Terminal.Result.Status != executor.Failed || out.Terminal.Result.Reason != "invalid attempt key" ||
			out.ExitCode != nil || out.CleanupFailed {
			t.Fatalf("invalid key %+v: %+v", key, out)
		}
		if _, err := os.Stat(filepath.Join(workspace, "launched")); !os.IsNotExist(err) {
			t.Fatalf("command side effect for key %+v: %v", key, err)
		}
	}
}

func TestCommand(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "fake cli")
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	if output, err := exec.CommandContext(ctx, "go", "build", "-mod=readonly", "-o", bin, "../../testdata/fakecli").CombinedOutput(); err != nil {
		t.Fatalf("build: %v: %s", err, output)
	}

	attempt := executor.Attempt{
		Key:       executor.AttemptKey{RunID: "run", StepID: "test", AttemptID: "1"},
		Workspace: t.TempDir(),
	}
	run := func(t *testing.T, command executor.Command, want executor.Status) executor.CommandResult {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
		defer cancel()
		out := executor.RunCommand(ctx, attempt, command)
		result, ok := executor.NewCompletion(attempt.Key).Accept(out.Terminal)
		if !ok || result.Status != want || out.CleanupFailed {
			t.Fatalf("unexpected terminal %+v, cleanup failed=%t", out.Terminal, out.CleanupFailed)
		}
		return out
	}

	for _, tc := range []struct {
		name  string
		mode  string
		codes []int
		want  executor.Status
		code  int
	}{
		{"default success", "success", nil, executor.Completed, 0},
		{"default failure", "invalid", nil, executor.Failed, 2},
		{"accepted nonzero", "invalid", []int{0, 2}, executor.Completed, 2},
		{"zero excluded", "success", []int{2}, executor.Failed, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out := run(t, executor.Command{Executable: bin, Args: []string{tc.mode}, AcceptedExitCodes: tc.codes}, tc.want)
			if out.ExitCode == nil || *out.ExitCode != tc.code {
				t.Fatalf("expected exit %d", tc.code)
			}
		})
	}

	t.Run("literal arguments", func(t *testing.T) {
		out := run(t, executor.Command{
			Executable: "/usr/bin/printf",
			Args:       []string{"<%s>", "a b", "", "$HOME", "λ", "*.go", "; echo expanded"},
		}, executor.Completed)
		if out.Stdout.Text != "<a b><><$HOME><λ><*.go><; echo expanded>" {
			t.Fatalf("arguments changed: %q", out.Stdout.Text)
		}
	})

	t.Run("explicit shell and workspace", func(t *testing.T) {
		out := run(t, executor.Command{
			Executable: "/bin/sh", Args: []string{"-c", "pwd; printf 'failure demo-token' >&2; exit 4"},
			Secrets: []string{"demo-token"},
		}, executor.Failed)
		dir, err := filepath.EvalSymlinks(strings.TrimSuffix(out.Stdout.Text, "\n"))
		want, _ := filepath.EvalSymlinks(attempt.Workspace)
		if err != nil || dir != want || out.Stderr.Text != "failure [REDACTED]" {
			t.Fatalf("dir=%q, err=%v, stderr=%q", dir, err, out.Stderr.Text)
		}
	})

	t.Run("missing executable", func(t *testing.T) {
		out := run(t, executor.Command{Executable: filepath.Join(attempt.Workspace, "demo-secret"), Secrets: []string{"demo-secret"}}, executor.Failed)
		if out.ExitCode != nil || !strings.Contains(out.Terminal.Result.Reason, "[REDACTED]") {
			t.Fatalf("unexpected start failure: %+v", out)
		}
	})

	t.Run("flood", func(t *testing.T) {
		out := run(t, executor.Command{Executable: bin, Args: []string{"stderr-flood"}}, executor.Completed)
		if !out.Stderr.Truncated || len(out.Stderr.Text) != 64<<10 || out.Stdout.Truncated ||
			!strings.Contains(out.Stdout.Text, "synthetic success") {
			t.Fatalf("stderr bytes=%d truncated=%t stdout=%+v", len(out.Stderr.Text), out.Stderr.Truncated, out.Stdout)
		}
	})

	for _, mode := range []string{"timeout", "grandchild"} {
		t.Run(mode, func(t *testing.T) {
			out := run(t, executor.Command{Executable: bin, Args: []string{mode}, Timeout: time.Second}, executor.Failed)
			var ready struct {
				Type string
				PID  int
			}
			if out.Terminal.Result.Reason != "command timed out" || out.ExitCode != nil ||
				json.Unmarshal([]byte(out.Stdout.Text), &ready) != nil || ready.Type != "ready" || ready.PID <= 1 {
				t.Fatalf("unexpected timeout: %+v", out)
			}
			if err := syscall.Kill(ready.PID, 0); err != syscall.ESRCH {
				t.Fatalf("fixture still present: %v", err)
			}
		})
	}

	t.Run("redact across capture limit", func(t *testing.T) {
		value := strings.Repeat("x", (64<<10)-7) + "private-value"
		out := run(t, executor.Command{
			Executable: "/usr/bin/printf", Args: []string{"%s", value},
			Secrets: []string{"private-value"},
		}, executor.Completed)
		if !out.Stdout.Truncated || len(out.Stdout.Text) > 64<<10 || strings.Contains(out.Stdout.Text, "private") {
			t.Fatal("truncation exposed a partial secret or exceeded the limit")
		}
	})

	t.Run("leader exits with inherited pipes", func(t *testing.T) {
		out := run(t, executor.Command{
			Executable: "/bin/sh", Args: []string{"-c", "sleep 30 & echo $!"},
		}, executor.Completed)
		var pid int
		if json.Unmarshal([]byte(out.Stdout.Text), &pid) != nil || pid <= 1 {
			t.Fatalf("missing descendant pid: %q", out.Stdout.Text)
		}
		if err := syscall.Kill(pid, 0); err != syscall.ESRCH {
			t.Fatalf("descendant still present: %v", err)
		}
	})

	t.Run("signal cannot be accepted as exit code", func(t *testing.T) {
		out := run(t, executor.Command{
			Executable: "/bin/sh", Args: []string{"-c", "kill -TERM $$"}, AcceptedExitCodes: []int{-1, 0},
		}, executor.Failed)
		if out.ExitCode != nil || out.Terminal.Result.Reason == "" {
			t.Fatalf("unexpected signal outcome: %+v", out)
		}
	})

	t.Run("cancel before dispatch", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		out := executor.RunCommand(ctx, attempt, executor.Command{Executable: bin, Args: []string{"success"}})
		if out.Terminal.Result.Status != executor.Cancelled || out.ExitCode != nil || out.Stdout.Text != "" {
			t.Fatalf("unexpected cancellation: %+v", out)
		}
	})
}
