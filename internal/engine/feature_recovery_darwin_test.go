package engine

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/minhntothex/vela/internal/adapters/claude"
	"github.com/minhntothex/vela/internal/adapters/codex"
	"github.com/minhntothex/vela/internal/artifacts"
	"github.com/minhntothex/vela/internal/executor"
	"github.com/minhntothex/vela/internal/storage"
	"github.com/minhntothex/vela/internal/workflow"
	"github.com/minhntothex/vela/internal/workspace"
)

// Each fixture is a process group leader. The go and git wrappers exec
// the real tools in place, so their groups also cover command descendants.
func featureTrace(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	var calls []string
	for line := range strings.Lines(string(data)) {
		id, name, ok := strings.Cut(strings.TrimSuffix(line, "\n"), " ")
		pid, err := strconv.Atoi(id)
		if !ok || err != nil || pid <= 1 || syscall.Kill(-pid, 0) != syscall.ESRCH {
			return "", workspace.ErrUnverified
		}
		calls = append(calls, name)
	}
	return strings.Join(calls, " "), nil
}

func TestFeatureRecovery(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	bin := t.TempDir()
	fixture := filepath.Join(bin, "fixture")
	t.Setenv("GOPROXY", "off")
	t.Setenv("GOWORK", "off")
	if data, err := exec.CommandContext(ctx, "go", "build", "-buildvcs=false", "-mod=readonly", "-o", fixture, "../../testdata/scheduler").CombinedOutput(); err != nil {
		t.Fatalf("build scheduler fixture: %v %s", err, data)
	}
	for _, name := range []string{"git", "go", "claude", "codex"} {
		check(t, os.Symlink(fixture, filepath.Join(bin, name)))
	}
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	t.Setenv("GOFLAGS", "-count=1 -buildvcs=false")
	for _, outcome := range []string{"committed", "lost commit"} {
		t.Run(outcome, func(t *testing.T) {
			runFeatureRecovery(t, ctx, bin, outcome == "lost commit")
		})
	}
}

func runFeatureRecovery(t *testing.T, ctx context.Context, bin string, loseCommit bool) {
	root, state := t.TempDir(), t.TempDir()
	path, trace := filepath.Join(state, "runs.db"), filepath.Join(state, "calls")
	check(t, os.WriteFile(trace, nil, 0600))
	t.Setenv("VELA_SCHEDULER_TRACE", trace)
	check(t, os.WriteFile(filepath.Join(root, "go.mod"), []byte("module example.org/sample\n\ngo 1.24\n"), 0600))
	file := filepath.Join(root, "sample_test.go")
	check(t, os.WriteFile(file, []byte("package sample\n"), 0600))
	for _, args := range [][]string{{"init", "-q"}, {"add", "sample_test.go"}, {"-c", "user.name=Fixture", "-c", "user.email=test@example.invalid", "commit", "-qm", "baseline"}} {
		cmd := exec.CommandContext(ctx, "/usr/bin/git", args...)
		cmd.Dir = root
		cmd.Env = []string{"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null"}
		check(t, cmd.Run())
	}
	check(t, os.WriteFile(file, []byte("package sample\nimport \"testing\"\nfunc TestSynthetic(t *testing.T) {}\n"), 0600))

	def := feature(t)
	lease, err := workspace.Acquire(root, "run", def.Steps, nil)
	check(t, err)
	defer func() {
		if lease != nil {
			_, err := featureTrace(trace)
			check(t, lease.Release(err == nil))
		}
	}()
	db, err := storage.Open(ctx, path)
	check(t, err)
	defer func() {
		if db != nil {
			check(t, db.Close())
		}
	}()
	store, err := artifacts.Open(state, 1<<20)
	check(t, err)
	defer store.Close()
	check(t, db.SaveWorkflowVersion(ctx, storage.WorkflowVersion{ID: "v", WorkflowID: "feature", Definition: def}))
	_, err = db.CreateRunSnapshot(ctx, "run", "v", lease.Path(), workflow.NonsecretInputs{"task": "synthetic"})
	check(t, err)
	checks := 0
	newScheduler := func() *Scheduler {
		cl, err := claude.NewProcessTransport(filepath.Join(bin, "claude"))
		check(t, err)
		cx, err := codex.NewProcessTransport(filepath.Join(bin, "codex"))
		check(t, err)
		d := Decisions{Store: db, Artifacts: store}
		return &Scheduler{Snapshots: db, Artifacts: store, Revalidate: d.Revalidate,
			Adapter: func(agent, profile string) executor.Adapter {
				switch agent {
				case "claude":
					return claude.Adapter{Transport: cl}
				case "codex":
					return codex.Adapter{Transport: cx}
				}
				return nil
			},
			RevalidateWorkspace: func(_ context.Context, id, dir string) error {
				if dir != lease.Path() {
					return workspace.ErrUnverified
				}
				return lease.Check()
			},
			CheckSurvivors: func(_ context.Context, id, dir string) error {
				checks++
				_, err := featureTrace(trace)
				return err
			},
		}
	}
	s := newScheduler()
	d := Decisions{Store: db, Artifacts: store}
	restart := func(id string) {
		t.Helper()
		_, err := featureTrace(trace)
		check(t, err)
		check(t, db.Close())
		check(t, lease.Release(true))
		lease, err = workspace.Acquire(root, id, def.Steps, nil)
		check(t, err)
		db, err = storage.Open(ctx, path)
		check(t, err)
		s = newScheduler()
		d.Store = db
		checks = 0
	}
	assertCalls := func(want string) {
		t.Helper()
		got, err := featureTrace(trace)
		check(t, err)
		if got != want {
			t.Fatalf("process starts %q, want %q", got, want)
		}
	}
	const original = "claude codex go claude"
	const rerun = original + " codex go claude"
	parent, err := s.Run(ctx, "run")
	check(t, err)
	until := time.Now().Add(time.Hour)
	gate, err := d.OpenGate(ctx, "run", "approve", until)
	check(t, err)
	assertCalls(original)
	restart("run")
	recovered, err := s.Recover(ctx, "run")
	check(t, err)
	if checks == 0 || recovered.Status != AwaitingApproval || recovered.NextStep != 4 || !reflect.DeepEqual(parent.Run, recovered.Run) {
		t.Fatal("approval checkpoint did not survive reopening")
	}
	saved, err := db.LatestGate(ctx, "run", "approve")
	check(t, err)
	if len(saved.Scope.Evidence) != 2 || !reflect.DeepEqual(gate, saved) {
		t.Fatal("pending gate changed on restart")
	}
	assertCalls(original)

	// Change the stored report without changing the workspace or its size.
	report := saved.Scope.Evidence[1]
	name, err := store.Path(report)
	check(t, err)
	data, err := store.Read(report)
	check(t, err)
	damaged := slices.Clone(data)
	damaged[0] ^= 1
	check(t, os.WriteFile(name, damaged, 0600))
	if _, err := s.Recover(ctx, "run"); err == nil {
		t.Fatal("recovered damaged evidence")
	}
	if err := d.DecideGate(ctx, saved, storage.Approved, ""); !errors.Is(err, storage.ErrStale) {
		t.Fatalf("stale evidence: %v", err)
	}
	check(t, os.WriteFile(name, data, 0600))
	const feedback = "Revise {{ inputs.task }} literally"
	check(t, d.DecideGate(ctx, saved, storage.Rejected, feedback))
	if _, err := s.ContinueAfterGate(ctx, "run"); err == nil {
		t.Fatal("continued rejected run")
	}
	rejected, err := db.LoadCheckpoint(ctx, "run")
	check(t, err)
	if rejected.Status != Cancelled || len(rejected.Steps[5].Attempts) != 0 {
		t.Fatal("rejection did not protect summary")
	}
	assertCalls(original)
	refused, err := db.LatestGate(ctx, "run", "approve")
	check(t, err)
	if refused.Decision != storage.Rejected || refused.Feedback != feedback {
		t.Fatal("missing durable rejection feedback")
	}
	originalPrompt := read(t, root, "implement.txt")

	check(t, lease.Release(true))
	lease, err = workspace.Acquire(root, "child", def.Steps, nil)
	check(t, err)
	child, err := s.Rerun(ctx, storage.RerunRequest{ParentID: "run", RunID: "child", Sequence: rejected.LastSequence, StepID: "implement", Feedback: refused.Feedback})
	check(t, err)
	if child.ParentRunID != "run" || child.Status != AwaitingApproval || len(child.Steps[0].Attempts) != 0 ||
		child.Accepted["plan"].Outputs["plan"] != parent.Accepted["plan"].Outputs["plan"] ||
		read(t, root, "implement.txt") != originalPrompt+"\nReviewer feedback:\n"+feedback {
		t.Fatal("linked rerun lost the original plan or literal feedback")
	}
	fresh, err := d.OpenGate(ctx, "child", "approve", until)
	check(t, err)
	if fresh.ID == saved.ID || fresh.EvidenceVersion == saved.EvidenceVersion || len(fresh.Scope.Evidence) != 2 || !slices.Equal(child.Evidence, fresh.Scope.Evidence) {
		t.Fatal("child did not request fresh review")
	}
	for i, m := range fresh.Scope.Evidence {
		if m.Key.RunID != "child" || m.Key.AttemptID == saved.Scope.Evidence[i].Key.AttemptID {
			t.Fatal("reused downstream evidence")
		}
	}
	if d.DecideGate(ctx, saved, storage.Approved, "") == nil {
		t.Fatal("replayed parent decision")
	}
	check(t, d.DecideGate(ctx, fresh, storage.Approved, ""))
	if d.DecideGate(ctx, fresh, storage.Approved, "") == nil {
		t.Fatal("accepted duplicate approval before continuation")
	}
	assertCalls(rerun)
	if loseCommit {
		// Model the gap between a successful command and durable completion.
		fault, err := sql.Open("sqlite", path)
		check(t, err)
		_, err = fault.Exec(`CREATE TRIGGER lose_summary BEFORE INSERT ON run_events
 WHEN NEW.run_id='child' AND NEW.step_id='summary' AND NEW.status='completed'
 BEGIN SELECT RAISE(ABORT,'lost summary outcome'); END`)
		check(t, err)
		check(t, fault.Close())
	}
	out, err := s.ContinueAfterGate(ctx, "child")
	want := Completed
	if loseCommit {
		want = Interrupted
		if err == nil || !strings.Contains(err.Error(), "lost summary outcome") {
			t.Fatalf("missing simulated commit failure: %v", err)
		}
	} else {
		check(t, err)
		if out.Status != Completed {
			t.Fatal("summary did not complete")
		}
	}
	if _, err := s.ContinueAfterGate(ctx, "child"); err == nil {
		t.Fatal("repeated continuation before restart")
	}
	assertCalls(rerun + " git")
	for range 2 {
		restart("child")
		c, err := s.Recover(ctx, "child")
		if loseCommit {
			if !errors.Is(err, ErrUnknownOutcome) || !c.Uncertain {
				t.Fatalf("expected uncertain outcome: %v", err)
			}
		} else {
			check(t, err)
		}
		if loseCommit {
			if _, err := s.Resume(ctx, "child"); err == nil {
				t.Fatal("resumed uncertain action")
			}
			if _, err := s.Retry(ctx, "child", "summary", c.LastSequence); err == nil {
				t.Fatal("retried uncertain action")
			}
		}
		attempts := c.Steps[5].Attempts
		if checks == 0 || c.Status != want || len(attempts) != 1 || attempts[0].Status != want {
			t.Fatal("unexpected summary history")
		}
		if d.DecideGate(ctx, fresh, storage.Approved, "") == nil {
			t.Fatal("accepted duplicate decision")
		}
		if _, err := s.ContinueAfterGate(ctx, "child"); err == nil {
			t.Fatal("continued twice")
		}
		assertCalls(rerun + " git")
	}
}
