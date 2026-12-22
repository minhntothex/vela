package executor

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"slices"
	"sync"
	"time"

	"github.com/minhntothex/vela/internal/process"
	"github.com/minhntothex/vela/internal/redact"
)

// Command runs an executable directly. Shell syntax requires selecting a
// shell executable and passing its script explicitly as an argument.
type Command struct {
	Executable        string
	Args              []string
	AcceptedExitCodes []int
	Timeout           time.Duration // Zero uses the caller's deadline.
	Secrets           []string
	OnOutput          func(stream string, chunk []byte)
	StdoutLimit       int // Raises the 64 KiB of stdout kept; stderr is unaffected.
}

type Output struct {
	Text      string
	Truncated bool
}

type CommandResult struct {
	Terminal       Event
	ExitCode       *int // Nil if the process never started or died by signal.
	Stdout, Stderr Output
	CleanupFailed  bool // Keep the workspace reserved until ownership is resolved.
}

// RunCommand returns one terminal event and separate bounded diagnostics.
// Truncated output cannot be used as a complete artifact.
func RunCommand(ctx context.Context, attempt Attempt, command Command) CommandResult {
	out := CommandResult{Terminal: Event{Key: attempt.Key, Kind: Terminal}}
	result := &out.Terminal.Result
	result.Status = Failed
	if !validAttemptKey(attempt.Key) {
		result.Reason = "invalid attempt key"
		return out
	}
	if attempt.Workspace == "" || command.Executable == "" || command.Timeout < 0 {
		result.Reason = "invalid command, workspace or timeout"
		return out
	}
	if command.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, command.Timeout)
		defer cancel()
	}

	cmd := exec.Command(command.Executable, command.Args...)
	cmd.Dir = attempt.Workspace
	stdout := capture{stream: "stdout", onOutput: command.OnOutput, limit: max(captureLimit, command.StdoutLimit)}
	stderr := capture{stream: "stderr", onOutput: command.OnOutput, limit: captureLimit}
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := process.Run(ctx, cmd)
	out.Stdout = stdout.output(command.Secrets)
	out.Stderr = stderr.output(command.Secrets)
	if errors.Is(err, process.ErrCleanup) {
		out.CleanupFailed = true
		result.Reason = redact.Text(err.Error(), command.Secrets...)
		return out
	}
	if state := cmd.ProcessState; state != nil && state.Exited() {
		code := state.ExitCode()
		out.ExitCode = &code
	}

	switch {
	case errors.Is(err, context.DeadlineExceeded):
		result.Reason = "command timed out"
	case errors.Is(err, context.Canceled):
		result.Status = Cancelled
		result.Reason = "command cancelled"
	case err != nil:
		result.Reason = redact.Text(err.Error(), command.Secrets...)
	case out.ExitCode == nil:
		result.Reason = "missing exit code"
	case slices.Contains(command.AcceptedExitCodes, *out.ExitCode) ||
		len(command.AcceptedExitCodes) == 0 && *out.ExitCode == 0:
		result.Status = Completed
	default:
		result.Reason = fmt.Sprintf("unexpected exit code %d", *out.ExitCode)
	}
	return out
}

const captureLimit = 64 << 10

// A separate os/exec copier drains each stream. Keep accepting writes even
// after the retained prefix fills so children never block on a full pipe.
type capture struct {
	mu        sync.Mutex // A failed cleanup can leave the copier active.
	buf       bytes.Buffer
	truncated bool
	stream    string
	onOutput  func(stream string, chunk []byte)
	limit     int // Bytes retained, before and after redaction.
}

func (c *capture) Write(p []byte) (int, error) {
	c.mu.Lock()
	n := min(len(p), c.limit-c.buf.Len())
	c.buf.Write(p[:n])
	c.truncated = c.truncated || n < len(p)
	cb, stream := c.onOutput, c.stream
	c.mu.Unlock()
	if cb != nil && len(p) > 0 {
		cb(stream, p)
	}
	return len(p), nil
}

func (c *capture) output(secrets []string) Output {
	c.mu.Lock()
	text, truncated := c.buf.String(), c.truncated
	c.mu.Unlock()
	if truncated {
		// Complete the longest partial match at the cut so the redactor
		// masks it without treating every short prefix as a secret.
		var suffix string
		matched := 0
		for _, secret := range secrets {
			for n := min(len(text), len(secret)-1); n > matched; n-- {
				if text[len(text)-n:] == secret[:n] {
					matched, suffix = n, secret[n:]
					break
				}
			}
		}
		text += suffix
	}
	text = redact.Text(text, secrets...)
	if len(text) > c.limit {
		text = text[:c.limit]
		truncated = true
	}
	return Output{Text: text, Truncated: truncated}
}
