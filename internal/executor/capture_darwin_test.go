package executor

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
)

const raisedLimit = 1 << 20

func runCapture(t *testing.T, command Command) CommandResult {
	return RunCommand(t.Context(), Attempt{Key: AttemptKey{RunID: "run", StepID: "step", AttemptID: "attempt"}, Workspace: t.TempDir()}, command)
}

func TestCaptureLimits(t *testing.T) {
	for _, tc := range []struct {
		name            string
		stderr          bool
		requested, kept int
	}{
		{"default stdout", false, 0, captureLimit},
		{"raised stdout", false, raisedLimit, raisedLimit},
		{"smaller request keeps the default", false, 10, captureLimit},
		{"stderr beside a raised stdout", true, raisedLimit, captureLimit},
	} {
		for _, size := range []int{tc.kept - 1, tc.kept, tc.kept + 1} {
			t.Run(tc.name+" "+strconv.Itoa(size), func(t *testing.T) {
				script := `head -c "$1" /dev/zero | tr '\0' x`
				if tc.stderr {
					script += " >&2"
				}
				logged := 0
				out := runCapture(t, Command{Executable: "/bin/sh", Args: []string{"-c", script, "sh", strconv.Itoa(size)},
					StdoutLimit: tc.requested, OnOutput: func(_ string, chunk []byte) { logged += len(chunk) }})
				got := out.Stdout
				if tc.stderr {
					got = out.Stderr
				}
				if out.Terminal.Result.Status != Completed || got.Text != strings.Repeat("x", min(size, tc.kept)) ||
					got.Truncated != (size > tc.kept) || logged != size {
					t.Fatalf("status %s, kept %d, truncated %t, logged %d", out.Terminal.Result.Status, len(got.Text), got.Truncated, logged)
				}
			})
		}
	}
}

func TestRedactionAtRaisedLimit(t *testing.T) {
	for _, tc := range []struct{ name, text, secret string }{
		{"secret across the cut", strings.Repeat("x", raisedLimit-7) + "private-value", "private-value"},
		// Fits as printed, but each replacement is longer than the secret.
		{"redaction grows past the limit", strings.Repeat("x", raisedLimit-100) + strings.Repeat("qz", 20), "qz"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Too long for an argument.
			file := filepath.Join(t.TempDir(), "output")
			if err := os.WriteFile(file, []byte(tc.text), 0600); err != nil {
				t.Fatal(err)
			}
			out := runCapture(t, Command{Executable: "/bin/cat", Args: []string{file}, Secrets: []string{tc.secret}, StdoutLimit: raisedLimit})
			if !out.Stdout.Truncated || len(out.Stdout.Text) > raisedLimit || strings.Contains(out.Stdout.Text, tc.secret[:2]) {
				t.Fatalf("kept %d, truncated %t", len(out.Stdout.Text), out.Stdout.Truncated)
			}
		})
	}
}

func TestConcurrentCapturesStayBounded(t *testing.T) {
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			out := runCapture(t, Command{Executable: "/bin/sh", Args: []string{"-c", `head -c 3145728 /dev/zero | tr '\0' x`}, StdoutLimit: raisedLimit})
			if out.Terminal.Result.Status != Completed || len(out.Stdout.Text) != raisedLimit || !out.Stdout.Truncated {
				t.Errorf("status %s, kept %d", out.Terminal.Result.Status, len(out.Stdout.Text))
			}
		})
	}
	wg.Wait()

	c := capture{limit: raisedLimit}
	chunk := make([]byte, 32<<10)
	for range 4 * raisedLimit / len(chunk) {
		if _, err := c.Write(chunk); err != nil {
			t.Fatal(err)
		}
	}
	if c.buf.Len() != raisedLimit || c.buf.Cap() > 2*raisedLimit || !c.truncated {
		t.Fatalf("length %d, capacity %d", c.buf.Len(), c.buf.Cap())
	}
}
