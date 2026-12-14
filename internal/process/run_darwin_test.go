package process_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"syscall"
	"testing"
	"time"

	"github.com/minhntothex/vela/internal/process"
)

type failingWriter struct {
	err error
}

func (w failingWriter) Write([]byte) (int, error) {
	return 0, w.err
}

func TestStreamErrorsSurviveExit(t *testing.T) {
	for _, code := range []string{"0", "2"} {
		for _, stream := range []string{"stdout", "stderr", "both"} {
			t.Run(stream+"/exit"+code, func(t *testing.T) {
				ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
				defer cancel()
				// Each stream exceeds pipe capacity, so the full exit code
				// also verifies that a failed writer did not stop draining.
				cmd := exec.Command("/bin/sh", "-c",
					"/usr/bin/head -c 1048576 /dev/zero && /usr/bin/head -c 1048576 /dev/zero >&2 || exit 3; exit \"$1\"",
					"stream-test", code)
				if stream != "stderr" {
					cmd.Stdout = failingWriter{io.ErrClosedPipe}
				}
				if stream != "stdout" {
					cmd.Stderr = failingWriter{nil} // Short writes also fail.
				}
				err := process.Run(ctx, cmd)
				if err == nil || errors.Is(err, process.ErrCleanup) ||
					errors.Is(err, io.ErrClosedPipe) != (stream != "stderr") ||
					errors.Is(err, io.ErrShortWrite) != (stream != "stdout") {
					t.Fatalf("unexpected stream errors: %v", err)
				}
				if state := cmd.ProcessState; state == nil || strconv.Itoa(state.ExitCode()) != code {
					t.Fatalf("expected exit %s, state = %v", code, state)
				}
			})
		}
	}
}

func TestSharedWriter(t *testing.T) {
	var output bytes.Buffer
	cmd := exec.Command("/bin/sh", "-c", "printf out; printf err >&2")
	cmd.Stdout, cmd.Stderr = &output, &output
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err := process.Run(ctx, cmd); err != nil || output.String() != "outerr" {
		t.Fatalf("output=%q error=%v", output.String(), err)
	}
}

func TestFileWritersRemainDirect(t *testing.T) {
	file, err := os.CreateTemp(t.TempDir(), "output")
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	cmd := exec.Command("/bin/sh", "-c", "printf out; printf err >&2; exit 2")
	cmd.Stdout, cmd.Stderr = file, file
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err := process.Run(ctx, cmd); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(file.Name())
	if err != nil || string(got) != "outerr" || cmd.Stdout != file || cmd.Stderr != file || cmd.ProcessState.ExitCode() != 2 {
		t.Fatalf("output=%q read error=%v state=%v", got, err, cmd.ProcessState)
	}
}

func TestCleanupFailure(t *testing.T) {
	// Simulate a copier that cannot finish even after the child exits.
	// Closing the reader on return releases the blocked writer and reaper.
	reader, writer := io.Pipe()
	defer reader.Close()
	cmd := exec.Command("/usr/bin/printf", "unread")
	cmd.Stdout = writer
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err := process.Run(ctx, cmd); !errors.Is(err, process.ErrCleanup) {
		t.Fatalf("expected explicit cleanup failure, got %v", err)
	}
}

func TestCancelGroup(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "fakecli")
	buildCtx, cancelBuild := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancelBuild()
	if output, err := exec.CommandContext(buildCtx, "go", "build", "-mod=readonly", "-o", bin, "../../testdata/fakecli").CombinedOutput(); err != nil {
		t.Fatalf("build: %v: %s", err, output)
	}

	for _, mode := range []string{"timeout", "grandchild"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			r, w, err := os.Pipe()
			if err != nil {
				t.Fatal(err)
			}
			defer r.Close()
			defer w.Close()
			if err := r.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command(bin, mode)
			cmd.Stdout = w
			done := make(chan error, 1)
			go func() { done <- process.Run(ctx, cmd) }()

			// Cancel only once the fixture has installed its signal policy.
			line, err := bufio.NewReader(r).ReadBytes('\n')
			cancel()
			if err != nil {
				t.Fatalf("read ready: %v", err)
			}
			select {
			case err := <-done:
				if !errors.Is(err, context.Canceled) || errors.Is(err, process.ErrCleanup) {
					t.Fatalf("cancel: %v", err)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("group cleanup did not finish")
			}
			var ready struct {
				Type      string
				PID, PPID int
			}
			if json.Unmarshal(line, &ready) != nil || ready.Type != "ready" || ready.PID <= 1 {
				t.Fatalf("invalid ready: %q", line)
			}
			root := cmd.Process.Pid
			if mode == "grandchild" && (ready.PPID != root || ready.PID == root) {
				t.Fatalf("wrong child: %+v", ready)
			}
			if cmd.ProcessState == nil || cmd.ProcessState.Sys().(syscall.WaitStatus).Signal() != syscall.SIGTERM {
				t.Fatalf("leader did not exit gracefully: %v", cmd.ProcessState)
			}
			for _, id := range []int{-root, root, ready.PID} {
				if err := syscall.Kill(id, 0); err != syscall.ESRCH {
					t.Fatalf("process or group %d still present: %v", id, err)
				}
			}
		})
	}
}
