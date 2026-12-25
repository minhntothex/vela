package adapters_test

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/minhntothex/vela/internal/adapters/claude"
	"github.com/minhntothex/vela/internal/executor"
)

// TestLiveCancelLeavesNoCommand cancels a real Claude step while its command
// runs. It spends one turn.
func TestLiveCancelLeavesNoCommand(t *testing.T) {
	if os.Getenv("VELA_LIVE_PROVIDERS") != "1" {
		t.Skip("enable with VELA_LIVE_PROVIDERS=1 and an existing authenticated installation")
	}
	const command = "sleep 247"
	find := func() string {
		out, _ := exec.Command("pgrep", "-x", "-l", "-f", command).Output()
		return strings.TrimSpace(string(out))
	}
	if found := find(); found != "" {
		t.Skip("the command already runs: ", found)
	}
	transport, err := claude.NewProcessTransport("")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	adapter := claude.Adapter{Transport: transport, Model: "claude-haiku-5-5", Effort: "medium", Level: claude.RunCommands,
		Ask: func(_ context.Context, _ executor.AttemptKey, id, text string) bool {
			t.Log("asked", text)
			return true
		}}
	started := make(chan struct{})
	go func() {
		defer close(started)
		for ctx.Err() == nil && find() == "" {
			time.Sleep(200 * time.Millisecond)
		}
		if pid, _, ok := strings.Cut(find(), " "); ok {
			out, _ := exec.Command("ps", "-o", "pid,ppid,pgid,comm", "-p", pid).Output()
			t.Logf("running:\n%s", out)
		}
		cancel()
	}()
	err = executor.RunAdapter(ctx, adapter, executor.Attempt{
		Key:       executor.AttemptKey{RunID: "run", StepID: "wait", AttemptID: "first"},
		Workspace: t.TempDir(), Prompt: "Run the shell command `" + command + "` in the foreground with the Bash tool, then reply DONE.",
	}, func(event executor.Event) {
		if event.Kind == executor.Terminal {
			t.Log("result", event.Result.Status, event.Result.Reason)
		}
	})
	<-started
	t.Log("error", err)
	time.Sleep(3 * time.Second)
	if left := find(); left != "" {
		pid, _, _ := strings.Cut(left, " ")
		out, _ := exec.Command("ps", "-o", "pid,ppid,pgid,comm", "-p", pid).Output()
		_ = exec.Command("kill", pid).Run()
		t.Fatalf("still running after the cancel:\n%s", out)
	}
}
