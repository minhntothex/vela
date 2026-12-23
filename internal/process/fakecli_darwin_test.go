package process_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func TestFakeCLI(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "fakecli")
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	build := exec.CommandContext(ctx, "go", "build", "-mod=readonly", "-o", bin, "../../testdata/fakecli")
	build.WaitDelay = time.Second
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build fakecli: %v\n%s", err, out)
	}

	const result = "{\"type\":\"result\",\"text\":\"synthetic success\"}\n"
	for _, tc := range []struct {
		mode   string
		stdout string
	}{
		{"success", "{\"type\":\"accepted\"}\n" + result},
		{"malformed", "{\"type\":\"result\",\"text\":\n"},
		{"stderr-flood", result},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			// The first start of a new binary can take seconds on a busy Mac.
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, bin, tc.mode)
			cmd.WaitDelay = time.Second
			var stderr bytes.Buffer
			cmd.Stderr = &stderr
			out, err := cmd.Output()
			if err != nil || string(out) != tc.stdout {
				t.Fatalf("stdout %q, error %v", out, err)
			}
			if tc.mode == "stderr-flood" {
				line := append(bytes.Repeat([]byte{'x'}, 1023), '\n')
				if !bytes.Equal(stderr.Bytes(), bytes.Repeat(line, 1024)) {
					t.Fatalf("unexpected stderr flood (%d bytes)", stderr.Len())
				}
			} else if stderr.Len() != 0 {
				t.Fatalf("unexpected stderr (%d bytes)", stderr.Len())
			}
		})
	}

	for _, mode := range []string{"timeout", "grandchild"} {
		t.Run(mode, func(t *testing.T) { checkHang(t, bin, mode) })
	}
}

func checkHang(t *testing.T, bin, mode string) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	cmd := exec.Command(bin, mode)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Stdout = w
	err = cmd.Start()
	w.Close()
	if err != nil {
		t.Fatal(err)
	}
	wantSignal := syscall.SIGKILL
	defer func() { stopFixture(t, cmd, wantSignal) }()

	if err := r.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	reader := bufio.NewReader(r)
	line, err := reader.ReadSlice('\n')
	if err != nil {
		t.Fatalf("waiting for ready: %v", err)
	}
	var ready struct {
		Type string
		PID  int
		PPID int
	}
	if err := json.Unmarshal(line, &ready); err != nil || ready.Type != "ready" || ready.PID <= 1 {
		t.Fatalf("invalid readiness: %q", line)
	}
	root := cmd.Process.Pid
	if mode == "timeout" {
		if ready.PID != root || ready.PPID != os.Getpid() {
			t.Fatalf("wrong timeout process: %+v", ready)
		}
	} else if ready.PID == root || ready.PPID != root {
		t.Fatalf("wrong grandchild: %+v", ready)
	}
	if pgid, err := syscall.Getpgid(ready.PID); err != nil || pgid != root {
		t.Fatalf("ready process outside fixture group: %d, %v", pgid, err)
	}

	if mode == "grandchild" {
		// The parent should exit on TERM while its child keeps stdout open.
		if err := syscall.Kill(-root, syscall.SIGTERM); err != nil {
			t.Fatal(err)
		}
		wantSignal = syscall.SIGTERM
	}

	// Start the observation window only after the blocking process is ready.
	if err := r.SetReadDeadline(time.Now().Add(100 * time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	if _, err := reader.ReadByte(); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("expected an open, quiet stdout until timeout, got %v", err)
	}
}

func stopFixture(t *testing.T, cmd *exec.Cmd, wantSignal syscall.Signal) {
	// The group leader is still unreaped. Never signal a PID from fixture output.
	group := -cmd.Process.Pid
	if err := syscall.Kill(group, syscall.SIGKILL); err != nil {
		t.Errorf("stop fixture group: %v", err)
		cmd.Process.Kill()
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		if cmd.ProcessState == nil || cmd.ProcessState.Sys().(syscall.WaitStatus).Signal() != wantSignal {
			t.Errorf("expected parent signal %v, got %v", wantSignal, err)
		}
	case <-time.After(3 * time.Second):
		t.Error("timed out reaping fixture")
	}
	// Allow launchd to reap an orphaned grandchild.
	deadline := time.Now().Add(3 * time.Second)
	for {
		err := syscall.Kill(group, 0)
		if err == syscall.ESRCH {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("fixture group still present or inaccessible: %v", err)
		}
		time.Sleep(10 * time.Millisecond)
	}
}
