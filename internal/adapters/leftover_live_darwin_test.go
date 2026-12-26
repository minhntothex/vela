package adapters_test

import (
	"context"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/minhntothex/vela/internal/adapters/claude"
	"github.com/minhntothex/vela/internal/adapters/codex"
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

// findDirectChildAncestor walks up ppid from pid until it reaches a direct
// child of selfPID, identifying the agent process without matching by name.
func findDirectChildAncestor(pid, selfPID int) int {
	cur := pid
	for range 32 {
		if cur <= 1 {
			return 0
		}
		out, err := exec.Command("ps", "-o", "ppid=", "-p", strconv.Itoa(cur)).Output()
		if err != nil {
			return 0
		}
		ppid, err := strconv.Atoi(strings.TrimSpace(string(out)))
		if err != nil || ppid <= 1 {
			return 0
		}
		if ppid == selfPID {
			return cur
		}
		cur = ppid
	}
	return 0
}

func runKillAgentObservation(t *testing.T, command string, adapter executor.Adapter, prompt string) {
	t.Helper()
	if os.Getenv("VELA_LIVE_PROVIDERS") != "1" {
		t.Skip("enable with VELA_LIVE_PROVIDERS=1 and an existing authenticated installation")
	}
	find := func() int {
		out, _ := exec.Command("pgrep", "-f", command).Output()
		for _, line := range strings.Fields(string(out)) {
			if pid, err := strconv.Atoi(line); err == nil && pid != os.Getpid() {
				return pid
			}
		}
		return 0
	}
	if pid := find(); pid != 0 {
		t.Skip("the command already runs:", pid)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()

	selfPID := os.Getpid()
	cmdPIDCh := make(chan int, 1)
	go func() {
		var cmdPID int
		for ctx.Err() == nil && cmdPID == 0 {
			cmdPID = find()
			if cmdPID == 0 {
				time.Sleep(200 * time.Millisecond)
			}
		}
		cmdPIDCh <- cmdPID
		if cmdPID == 0 {
			return
		}
		before, _ := exec.Command("ps", "-o", "pid,ppid,pgid,comm", "-p", strconv.Itoa(cmdPID)).Output()
		t.Logf("command before SIGKILL:\n%s", before)
		agentPID := findDirectChildAncestor(cmdPID, selfPID)
		if agentPID == 0 {
			t.Logf("could not resolve agent ancestor for command pid %d (self=%d)", cmdPID, selfPID)
			cancel()
			return
		}
		t.Logf("sending SIGKILL to agent pid %d (ancestor of command pid %d)", agentPID, cmdPID)
		_ = syscall.Kill(agentPID, syscall.SIGKILL)
	}()

	err := executor.RunAdapter(ctx, adapter, executor.Attempt{
		Key:       executor.AttemptKey{RunID: "run", StepID: "kill-check", AttemptID: "first"},
		Workspace: t.TempDir(),
		Prompt:    prompt,
	}, func(event executor.Event) {
		if event.Kind == executor.Terminal {
			t.Logf("adapter terminal result: status=%s reason=%q", event.Result.Status, event.Result.Reason)
		}
	})
	t.Logf("RunAdapter error: %v", err)

	cmdPID := <-cmdPIDCh
	if cmdPID == 0 {
		t.Log("command never observed")
		return
	}
	defer func() {
		_ = syscall.Kill(-cmdPID, syscall.SIGKILL)
		_ = syscall.Kill(cmdPID, syscall.SIGKILL)
	}()
	after, psErr := exec.Command("ps", "-o", "pid,ppid,pgid,stat,comm", "-p", strconv.Itoa(cmdPID)).Output()
	if psErr != nil || len(strings.TrimSpace(string(after))) == 0 {
		t.Logf("command pid %d is gone after SIGKILL of agent", cmdPID)
		return
	}
	t.Logf("command pid %d still running after SIGKILL of agent:\n%s", cmdPID, after)
}

// TestLiveKillClaudeLogsCommand starts a real Claude command, sends SIGKILL to
// the Claude process itself, and records what happens to the command and adapter.
func TestLiveKillClaudeLogsCommand(t *testing.T) {
	if os.Getenv("VELA_LIVE_PROVIDERS") != "1" {
		t.Skip("enable with VELA_LIVE_PROVIDERS=1 and an existing authenticated installation")
	}
	transport, err := claude.NewProcessTransport("")
	if err != nil {
		t.Fatal(err)
	}
	const command = "sleep 251"
	adapter := claude.Adapter{
		Transport: transport, Model: "claude-haiku-5-5", Effort: "medium", Level: claude.RunCommands,
		Ask: func(_ context.Context, _ executor.AttemptKey, _, text string) bool {
			t.Log("asked", text)
			return true
		},
	}
	runKillAgentObservation(t, command, adapter,
		"Run the shell command `"+command+"` in the foreground with the Bash tool, then reply DONE.")
}

// TestLiveKillCodexLogsCommand starts a real Codex command, sends SIGKILL to
// the Codex process itself, and records what happens to the command and adapter.
func TestLiveKillCodexLogsCommand(t *testing.T) {
	if os.Getenv("VELA_LIVE_PROVIDERS") != "1" {
		t.Skip("enable with VELA_LIVE_PROVIDERS=1 and an existing authenticated installation")
	}
	transport, err := codex.NewProcessTransport("")
	if err != nil {
		t.Fatal(err)
	}
	const command = "sleep 253"
	adapter := codex.Adapter{
		Transport: transport, Model: "gpt-6-luna", Effort: "medium", WorkspaceWrite: true,
	}
	runKillAgentObservation(t, command, adapter,
		"Run the shell command `"+command+"` in the foreground, then reply DONE.")
}
