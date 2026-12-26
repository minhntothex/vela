package process

import (
	"context"
	"encoding/json"
	"errors"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func buildDescendantFakeCLI(t *testing.T) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "fakecli")
	cmd := exec.Command("go", "build", "-o", bin, "../../testdata/fakecli")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build fakecli: %v\n%s", err, out)
	}
	return bin
}

func cleanupPID(t *testing.T, pid int) {
	t.Helper()
	if pid <= 0 {
		return
	}
	t.Cleanup(func() {
		_ = syscall.Kill(-pid, syscall.SIGKILL)
		_ = syscall.Kill(pid, syscall.SIGKILL)
	})
}

type fakePIDs struct {
	Child      int `json:"child"`
	Leader     int `json:"leader"`
	Grandchild int `json:"grandchild"`
}

func readPIDs(t *testing.T, s *Stdio) fakePIDs {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	line, err := s.Receive(ctx)
	if err != nil {
		t.Fatalf("receive pids: %v", err)
	}
	var p fakePIDs
	if err := json.Unmarshal(line, &p); err != nil {
		t.Fatalf("unmarshal %q: %v", line, err)
	}
	cleanupPID(t, p.Leader)
	cleanupPID(t, p.Grandchild)
	return p
}

func TestDescendantEndsBeforeChildIsClean(t *testing.T) {
	bin := buildDescendantFakeCLI(t)
	s, err := OpenStdioWithOptions(t.Context(), bin, t.TempDir(), 1<<16, Options{TrackDescendants: true}, "group-leader-exit-before")
	if err != nil {
		t.Fatal(err)
	}
	_ = readPIDs(t, s)
	closeCtx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err := s.Close(closeCtx); err != nil {
		t.Fatalf("Close = %v, want nil", err)
	}
}

func TestDescendantOutlivesNormalExit(t *testing.T) {
	bin := buildDescendantFakeCLI(t)

	// With tracking: ErrCleanup.
	s, err := OpenStdioWithOptions(t.Context(), bin, t.TempDir(), 1<<16, Options{TrackDescendants: true}, "group-leader-outlive")
	if err != nil {
		t.Fatal(err)
	}
	_ = readPIDs(t, s)
	closeCtx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
	defer cancel()
	if err := s.Close(closeCtx); !errors.Is(err, ErrCleanup) {
		t.Fatalf("tracked Close = %v, want ErrCleanup", err)
	}

	// Without tracking: same normal exit gives today's clean result.
	s2, err := OpenStdioWithOptions(t.Context(), bin, t.TempDir(), 1<<16, Options{}, "group-leader-outlive")
	if err != nil {
		t.Fatal(err)
	}
	_ = readPIDs(t, s2)
	closeCtx2, cancel2 := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel2()
	if err := s2.Close(closeCtx2); err != nil {
		t.Fatalf("untracked Close = %v, want nil", err)
	}
}

func TestDescendantEndedByChildOnSIGTERMWithLongerGrace(t *testing.T) {
	bin := buildDescendantFakeCLI(t)

	// With TermGrace = 3 s, the child (which takes 1 s after SIGTERM) kills its other-group leader cleanly.
	s, err := OpenStdioWithOptions(t.Context(), bin, t.TempDir(), 1<<16, Options{
		InputGrace:       50 * time.Millisecond,
		TermGrace:        3 * time.Second,
		TrackDescendants: true,
	}, "group-leader-sigterm")
	if err != nil {
		t.Fatal(err)
	}
	_ = readPIDs(t, s)
	closeCtx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if err := s.Close(closeCtx); err != nil {
		t.Fatalf("Close with 3s TermGrace = %v, want nil", err)
	}

	// With default TermGrace (250 ms), the runner SIGKILLs the child before it can clean up -> ErrCleanup.
	s2, err := OpenStdioWithOptions(t.Context(), bin, t.TempDir(), 1<<16, Options{
		InputGrace:       50 * time.Millisecond,
		TrackDescendants: true,
	}, "group-leader-sigterm")
	if err != nil {
		t.Fatal(err)
	}
	_ = readPIDs(t, s2)
	closeCtx2, cancel2 := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel2()
	if err := s2.Close(closeCtx2); !errors.Is(err, ErrCleanup) {
		t.Fatalf("Close with default TermGrace = %v, want ErrCleanup", err)
	}
}

func TestDescendantSurvivesSIGKILL(t *testing.T) {
	bin := buildDescendantFakeCLI(t)

	// 1. External SIGKILL to the child.
	s, err := OpenStdioWithOptions(t.Context(), bin, t.TempDir(), 1<<16, Options{TrackDescendants: true}, "group-leader-sigkill")
	if err != nil {
		t.Fatal(err)
	}
	pids := readPIDs(t, s)
	if err := syscall.Kill(pids.Child, syscall.SIGKILL); err != nil {
		t.Fatalf("kill child: %v", err)
	}
	closeCtx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
	defer cancel()
	if err := s.Close(closeCtx); !errors.Is(err, ErrCleanup) {
		t.Fatalf("external SIGKILL Close = %v, want ErrCleanup", err)
	}

	// 2. Runner SIGKILL after TermGrace.
	s2, err := OpenStdioWithOptions(t.Context(), bin, t.TempDir(), 1<<16, Options{
		InputGrace:       50 * time.Millisecond,
		TermGrace:        150 * time.Millisecond,
		TrackDescendants: true,
	}, "group-leader-sigkill")
	if err != nil {
		t.Fatal(err)
	}
	_ = readPIDs(t, s2)
	closeCtx2, cancel2 := context.WithTimeout(t.Context(), 6*time.Second)
	defer cancel2()
	if err := s2.Close(closeCtx2); !errors.Is(err, ErrCleanup) {
		t.Fatalf("runner SIGKILL Close = %v, want ErrCleanup", err)
	}
}

func TestDescendantGrandchildInSameGroupOutlivesLeader(t *testing.T) {
	bin := buildDescendantFakeCLI(t)
	s, err := OpenStdioWithOptions(t.Context(), bin, t.TempDir(), 1<<16, Options{TrackDescendants: true}, "group-leader-grandchild")
	if err != nil {
		t.Fatal(err)
	}
	_ = readPIDs(t, s)
	closeCtx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
	defer cancel()
	if err := s.Close(closeCtx); !errors.Is(err, ErrCleanup) {
		t.Fatalf("grandchild Close = %v, want ErrCleanup", err)
	}
}

func TestCloseShortBudgetReturnsErrCleanup(t *testing.T) {
	bin := buildDescendantFakeCLI(t)
	s, err := OpenStdioWithOptions(t.Context(), bin, t.TempDir(), 1<<16, Options{
		InputGrace: 5 * time.Second,
	}, "timeout")
	if err != nil {
		t.Fatal(err)
	}
	shortCtx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	if err := s.Close(shortCtx); !errors.Is(err, ErrCleanup) {
		t.Fatalf("short Close = %v, want ErrCleanup", err)
	}
	// Wait for the cancelled background reaper to finish so the test leaves no process behind.
	select {
	case <-s.done:
	case <-time.After(5 * time.Second):
		t.Fatal("background runner did not finish after Close")
	}
}

func TestOptionsExtraEnvAndDropEnv(t *testing.T) {
	bin := buildDescendantFakeCLI(t)
	s, err := OpenStdioWithOptions(t.Context(), bin, t.TempDir(), 1<<16, Options{
		DropEnv:  []string{"AGY_CLI_DISABLE_AUTO_UPDATE"},
		ExtraEnv: []string{"AGY_CLI_DISABLE_AUTO_UPDATE=1"},
	}, "print-env", "AGY_CLI_DISABLE_AUTO_UPDATE")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	line, err := s.Receive(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(line)) != "AGY_CLI_DISABLE_AUTO_UPDATE=1" {
		t.Fatalf("got %q, want AGY_CLI_DISABLE_AUTO_UPDATE=1", line)
	}
	if err := s.Close(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestTrackerIgnoresReusedPIDAndReportsTableReadError(t *testing.T) {
	orig := readProcTable
	t.Cleanup(func() { readProcTable = orig })

	// 1. Reused PID with a different start time is not reported as alive.
	step := 0
	readProcTable = func() ([]procEntry, error) {
		step++
		if step == 1 {
			return []procEntry{
				{id: procID{pid: 100, startSec: 10, startUsec: 0}, ppid: 1, pgid: 100},
				{id: procID{pid: 200, startSec: 11, startUsec: 0}, ppid: 100, pgid: 200},
			}, nil
		}
		// PID 200 now has a different start time (reused PID).
		return []procEntry{
			{id: procID{pid: 200, startSec: 99, startUsec: 0}, ppid: 1, pgid: 200},
		}, nil
	}
	tr := newDescendantTracker(100)
	if err := tr.waitGone(100 * time.Millisecond); err != nil {
		t.Fatalf("reused PID triggered error: %v", err)
	}

	// 2. Members of an unrelated group whose leader reuses a recorded PID are
	// not taken for descendants, while an orphan of a recorded group still is.
	root := procEntry{id: procID{pid: 100, startSec: 10}, ppid: 1, pgid: 100}
	table := []procEntry{root,
		{id: procID{pid: 200, startSec: 11}, ppid: 100, pgid: 200},
		{id: procID{pid: 300, startSec: 11}, ppid: 100, pgid: 300},
	}
	readProcTable = func() ([]procEntry, error) { return table, nil }
	reused := newDescendantTracker(100)
	table = []procEntry{root,
		{id: procID{pid: 200, startSec: 99}, ppid: 1, pgid: 200},
		{id: procID{pid: 201, startSec: 99}, ppid: 200, pgid: 200},
		{id: procID{pid: 301, startSec: 12}, ppid: 1, pgid: 300},
	}
	reused.scan()
	if _, ok := reused.descendants[procID{pid: 201, startSec: 99}]; ok {
		t.Fatal("a member of a reused group was recorded")
	}
	if _, ok := reused.descendants[procID{pid: 301, startSec: 12}]; !ok {
		t.Fatal("an orphan in a recorded group was missed")
	}
	// Group 300 empties before its ID is used again.
	table = []procEntry{root}
	reused.scan()
	table = []procEntry{root, {id: procID{pid: 302, startSec: 99}, ppid: 1, pgid: 300}}
	reused.scan()
	if _, ok := reused.descendants[procID{pid: 302, startSec: 99}]; ok {
		t.Fatal("a member of a group formed after the recorded one emptied was recorded")
	}

	// 3. Unreadable process table returns an error.
	readProcTable = func() ([]procEntry, error) {
		return nil, errors.New("sysctl failed")
	}
	tr2 := newDescendantTracker(100)
	if err := tr2.waitGone(100 * time.Millisecond); err == nil {
		t.Fatal("expected error when process table cannot be read")
	}
}

func TestMeasureSysctlProcTableCost(t *testing.T) {
	const runs = 20
	start := time.Now()
	var lastCount int
	for range runs {
		procs, err := sysctlProcTable()
		if err != nil {
			t.Fatalf("sysctlProcTable: %v", err)
		}
		lastCount = len(procs)
	}
	elapsed := time.Since(start)
	t.Logf("sysctlProcTable: %d runs, %d procs, avg %v/scan", runs, lastCount, elapsed/runs)
}
