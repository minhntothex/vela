package claude_test

import (
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"syscall"
	"testing"
)

func TestMissingClaude(t *testing.T) {
	dir, err := filepath.Abs(t.TempDir())
	if err != nil {
		t.Fatalf("absolute directory: %T", err)
	}
	path := filepath.Join(dir, "claude.exe")
	if _, err := os.Lstat(path); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("expected absent fixture, got %T", err)
	}

	resolved, lookupErr := exec.LookPath(path)
	var lookup *exec.Error
	if resolved != "" || !errors.As(lookupErr, &lookup) || !errors.Is(lookupErr, fs.ErrNotExist) {
		t.Fatalf("lookup: resolved=%t error=%T missing=%t", resolved != "", lookupErr, errors.Is(lookupErr, fs.ErrNotExist))
	}

	// Start independently of the failed lookup. A cached error would skip the OS call.
	cmd := exec.Command(path)
	if cmd.Err != nil {
		t.Fatalf("unexpected command preflight error: %T", cmd.Err)
	}
	startErr := cmd.Start()
	if startErr == nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		t.Fatal("unexpected child started")
	}
	if cmd.Process != nil || cmd.ProcessState != nil {
		t.Fatalf("child=%t exit_state=%t", cmd.Process != nil, cmd.ProcessState != nil)
	}

	var pathErr *os.PathError
	var errno syscall.Errno
	if !errors.As(startErr, &pathErr) || !errors.Is(startErr, fs.ErrNotExist) || !errors.As(startErr, &errno) {
		t.Fatalf("start: error=%T missing=%t", startErr, errors.Is(startErr, fs.ErrNotExist))
	}
	// Windows ERROR_FILE_NOT_FOUND (2) differs from ERROR_PATH_NOT_FOUND (3).
	if runtime.GOOS == "windows" && errno != 2 {
		t.Fatalf("expected missing file, got Windows error %d", errno)
	}
	t.Logf("%s/%s %s lookup=%T missing=true start=%T missing=true errno=%d child=false exit_state=false",
		runtime.GOOS, runtime.GOARCH, runtime.Version(), lookupErr, startErr, errno)
}
