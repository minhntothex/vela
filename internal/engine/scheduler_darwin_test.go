package engine

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/minhntothex/vela/internal/adapters/claude"
	"github.com/minhntothex/vela/internal/adapters/codex"
	"github.com/minhntothex/vela/internal/artifacts"
	"github.com/minhntothex/vela/internal/executor"
	"github.com/minhntothex/vela/internal/storage"
	"github.com/minhntothex/vela/internal/workflow"
	"go.yaml.in/yaml/v3"
)

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T, dir, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, name))
	check(t, err)
	return string(b)
}

func feature(t *testing.T) workflow.Definition {
	t.Helper()
	d, err := workflow.Parse(strings.NewReader(read(t, "../../docs/examples", "feature.yaml")))
	check(t, err)
	return d
}

func setupRun(t *testing.T, d workflow.Definition) (Scheduler, string, string) {
	t.Helper()
	return setupRunAt(t, d, filepath.Join(t.TempDir(), "vela.db"))
}

func setupRunAt(t *testing.T, d workflow.Definition, path string) (Scheduler, string, string) {
	t.Helper()
	workspace, dir := t.TempDir(), t.TempDir()
	db, err := storage.Open(t.Context(), path)
	check(t, err)
	t.Cleanup(func() { db.Close() })
	store, err := artifacts.Open(dir, 1<<20)
	check(t, err)
	t.Cleanup(func() { store.Close() })
	check(t, db.SaveWorkflowVersion(t.Context(), storage.WorkflowVersion{ID: "v", WorkflowID: "w", Definition: d}))
	snap, err := db.CreateRunSnapshot(t.Context(), "run", "v", workspace, workflow.NonsecretInputs{"task": "synthetic"})
	check(t, err)
	snap.Frozen.Inputs["task"] = "edited"
	return Scheduler{Snapshots: db, Artifacts: store}, workspace, dir
}

type scriptedAgent struct {
	executor.Adapter
	run func(context.Context, executor.Attempt, func(executor.Event)) error
}

func (a scriptedAgent) Run(ctx context.Context, attempt executor.Attempt, emit func(executor.Event)) error {
	return a.run(ctx, attempt, emit)
}

func TestSchedulerStops(t *testing.T) {
	for _, tc := range []struct {
		name   string
		stop   int
		agents string
		status Status
	}{
		{"missing file", 0, "plan", Failed},
		{"stale file", 0, "plan", Failed},
		{"blank plan", 0, "plan", Failed},
		{"invalid inline bytes", 1, "plan", Failed},
		{"agent failure", 0, "plan", Failed},
		{"cleanup after success", 0, "plan", Failed},
		{"unmatched terminal", 0, "plan", Failed},
		{"interrupted", 0, "plan", Interrupted},
		{"timeout", 0, "plan", Failed},
		{"cancelled", 0, "plan", Cancelled},
		{"truncated stdout", 2, "plan implement", Failed},
		{"command failure", 2, "plan implement", Failed},
		{"changed plan", 3, "plan implement", Failed},
		{"missing evidence", 4, "plan implement review", Failed},
		{"changed evidence", 4, "plan implement review", Failed},
		{"optional report absent", 4, "plan implement review", Failed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := feature(t)
			d.Steps[2].Executable = "/usr/bin/printf"
			d.Steps[2].Args = []string{"tests"}
			d.Steps[5].Executable = "/usr/bin/touch"
			d.Steps[5].Args = []string{"summary"}
			switch tc.name {
			case "missing file", "stale file":
				d.Steps[0].Outputs["plan"] = workflow.Output{Source: workflow.File, Path: "plan.md", Filename: "plan.md", Required: true}
			case "truncated stdout":
				d.Steps[2].Args = []string{"%01048577d", "1"} // One byte over the store limit.
			case "command failure":
				d.Steps[2].Executable = "/bin/sh"
				d.Steps[2].Args = []string{"-c", "printf tests; exit 2"}
			case "optional report absent":
				d.Steps[3].Outputs["report"] = workflow.Output{Source: workflow.FinalResponse, Filename: "review.md"}
			case "timeout":
				d.Steps[0].Timeout = 20 * time.Millisecond
			}
			s, workspace, dir := setupRun(t, d)
			if tc.name == "stale file" {
				check(t, os.WriteFile(filepath.Join(workspace, "plan.md"), []byte("old"), 0600))
			}
			var calls []string
			s.Adapter = func(agent, profile string) executor.Adapter {
				return scriptedAgent{run: func(ctx context.Context, a executor.Attempt, emit func(executor.Event)) error {
					id := a.Key.StepID
					calls = append(calls, id)
					event := executor.Event{Key: a.Key, Kind: executor.Terminal, Result: executor.Result{Status: executor.Completed, FinalResponse: "draft"}}
					switch id {
					case "plan":
						switch tc.name {
						case "blank plan":
							event.Result.FinalResponse = " \n"
						case "invalid inline bytes":
							event.Result.FinalResponse = "\xff"
						case "agent failure":
							event.Result.Status = executor.Failed
						case "cancelled":
							event.Result.Status = executor.Cancelled
						case "interrupted":
							event.Result.Status = executor.Interrupted
						case "unmatched terminal":
							event.Key.AttemptID = "stale"
						case "timeout":
							<-ctx.Done()
						}
					case "implement":
						if tc.name == "changed plan" {
							alterArtifact(t, dir, "plan.md", false)
						}
					case "review":
						switch tc.name {
						case "missing evidence", "changed evidence":
							alterArtifact(t, dir, "tests.txt", tc.name == "missing evidence")
						case "optional report absent":
							event.Result.FinalResponse = ""
						}
					}
					emit(event)
					if tc.name == "cleanup after success" {
						return executor.ErrCleanup
					}
					return nil
				}}
			}
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			out, err := s.Run(ctx, "run")
			if err == nil || out.Status != tc.status || out.Steps[tc.stop].Status != tc.status || len(out.Accepted) != tc.stop || len(out.Evidence) != 0 {
				t.Fatalf("stop %d: %+v, err %v", tc.stop, out, err)
			}
			persisted, loadErr := s.Snapshots.LoadCheckpoint(t.Context(), "run")
			check(t, loadErr)
			if persisted.Status != tc.status || persisted.NextStep != tc.stop || persisted.Steps[tc.stop].Status != tc.status {
				t.Fatalf("incorrect stop checkpoint %+v", persisted)
			}
			if tc.name == "timeout" && persisted.Steps[0].Attempts[0].Reason != "timeout" {
				t.Fatal(persisted)
			}
			if tc.name == "cleanup after success" && persisted.Steps[0].Attempts[0].Reason != "cleanup failed" {
				t.Fatal(persisted)
			}
			if tc.stop == 0 {
				paths, err := filepath.Glob(filepath.Join(dir, "runs/*/steps/*/*/artifacts/*"))
				check(t, err)
				if len(paths) != 0 {
					t.Fatal("published failed attempt", paths)
				}
			}
			if tc.name == "truncated stdout" && !strings.Contains(err.Error(), "truncated") {
				t.Fatal(err)
			}
			if tc.name == "command failure" && !strings.Contains(err.Error(), "exit code 2") {
				t.Fatal(err)
			}
			if tc.name == "cleanup after success" && !errors.Is(err, executor.ErrCleanup) {
				t.Fatal(err)
			}
			if tc.name == "timeout" && !errors.Is(err, context.DeadlineExceeded) {
				t.Fatal(err)
			}
			if strings.Join(calls, " ") != tc.agents {
				t.Fatal(calls)
			}
			for _, step := range out.Steps[tc.stop+1:] {
				if step.Status != Pending || len(step.Attempts) != 0 {
					t.Fatal(step)
				}
			}
			if _, err := os.Stat(filepath.Join(workspace, "summary")); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("summary dispatched")
			}
		})
	}
}

// Replace with equal-length bytes to exercise digest verification.
func alterArtifact(t *testing.T, dir, name string, remove bool) {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join(dir, "runs/*/steps/*/*/artifacts", name))
	check(t, err)
	if len(paths) != 1 {
		t.Fatal(paths)
	}
	if remove {
		check(t, os.Remove(paths[0]))
		return
	}
	check(t, os.WriteFile(paths[0], []byte("xxxxx"), 0600))
}

func TestSchedulerApprovalCannotBeSkipped(t *testing.T) {
	d := feature(t)
	d.Steps = d.Steps[4:]
	d.Steps[0].Evidence = nil
	d.Steps[1].Executable = "/usr/bin/touch"
	d.Steps[1].Args = []string{"summary"}
	path := filepath.Join(t.TempDir(), "vela.db")
	s, workspace, _ := setupRunAt(t, d, path)
	out, err := s.Run(t.Context(), "run")
	check(t, err)
	if out.Status != AwaitingApproval || out.Steps[0].Status != AwaitingApproval || out.Steps[1].Status != Pending {
		t.Fatal(out)
	}

	// Simulate a snapshot saved before validation rejected disabled gates.
	d.Steps[0].Disabled = true
	legacy, err := yaml.Marshal(d)
	check(t, err)
	db, err := sql.Open("sqlite", path)
	check(t, err)
	defer db.Close()
	_, err = db.Exec("UPDATE workflow_versions SET definition_yaml = ? WHERE id = 'v'", legacy)
	check(t, err)
	out, err = s.Run(t.Context(), "run")
	if err == nil || !strings.Contains(err.Error(), "approval cannot be disabled") {
		t.Errorf("legacy snapshot returned %+v, err %v", out, err)
	}
	if _, err := os.Stat(filepath.Join(workspace, "summary")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("protected command ran")
	}
	if err := s.Snapshots.SaveWorkflowVersion(t.Context(), storage.WorkflowVersion{ID: "bad", WorkflowID: "w", Definition: d}); err == nil {
		t.Fatal("saved a disabled approval")
	}
}

func TestSchedulerCommand(t *testing.T) {
	d := feature(t)
	d.Steps = []workflow.Step{
		{ID: "disabled", Type: workflow.Command, Executable: "missing", Disabled: true},
		{ID: "exit", Type: workflow.Command, Executable: "/usr/bin/false", AcceptedExitCodes: []int{1}},
		{ID: "print", Type: workflow.Command, Executable: "/usr/bin/printf", Args: []string{"[%s]", "", "{{ inputs.task }} with spaces"}, Outputs: d.Steps[2].Outputs},
	}
	s, _, _ := setupRun(t, d)
	out, err := s.Run(t.Context(), "run")
	check(t, err)
	if out.Status != Completed || out.Steps[0].Status != Skipped || len(out.Steps[0].Attempts) != 0 {
		t.Fatal(out)
	}
	c, err := s.Snapshots.LoadCheckpoint(t.Context(), "run")
	check(t, err)
	if c.NextStep != 3 || !reflect.DeepEqual(c.Run, out.Run) {
		t.Fatal(c)
	}
	data, err := s.Artifacts.Read(out.Accepted["print"].Outputs["results"])
	check(t, err)
	if string(data) != "[][synthetic with spaces]" {
		t.Fatalf("arguments %q", data)
	}
}

func TestScheduleFeature(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	path := filepath.Join(t.TempDir(), "vela.db")
	s, workspace, _ := setupRunAt(t, feature(t), path)
	bin := t.TempDir()
	fixture := filepath.Join(bin, "agent")
	t.Setenv("GOPROXY", "off")
	t.Setenv("GOWORK", "off")
	build := exec.CommandContext(ctx, "go", "build", "-o", fixture, "../../testdata/scheduler")
	if data, err := build.CombinedOutput(); err != nil {
		t.Fatalf("fixture: %v %s", err, data)
	}
	check(t, os.Symlink(fixture, filepath.Join(bin, "git")))
	t.Setenv("GOFLAGS", "-count=1")
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	cl, err := claude.NewProcessTransport(fixture)
	check(t, err)
	cx, err := codex.NewProcessTransport(fixture)
	check(t, err)
	s.Adapter = func(agent, profile string) executor.Adapter {
		switch agent {
		case "claude":
			return claude.Adapter{Transport: cl}
		case "codex":
			return codex.Adapter{Transport: cx}
		}
		return nil
	}
	check(t, os.WriteFile(filepath.Join(workspace, "go.mod"), []byte("module example.org/sample\n\ngo 1.24\n"), 0600))
	check(t, os.WriteFile(filepath.Join(workspace, "sample_test.go"), []byte(`package sample
import (
    "os"
    "testing"
)

func TestSynthetic(t *testing.T) {
    f, err := os.OpenFile("dispatch", os.O_APPEND|os.O_WRONLY, 0600)
    if err != nil {
        t.Fatal(err)
    }
    defer f.Close()
    if _, err = f.WriteString("test\n"); err != nil {
        t.Fatal(err)
    }
    t.Log("literal {{ inputs.task }}")
}
`), 0600))
	out, err := s.Run(ctx, "run")
	check(t, err)
	if got := read(t, workspace, "dispatch"); got != "plan\nimplement\ntest\nreview\n" {
		t.Fatalf("dispatch %q", got)
	}
	if out.Status != AwaitingApproval || out.ID != "run" || out.WorkflowVersionID != "v" || len(out.Accepted) != 4 || len(out.Steps) != 6 {
		t.Fatalf("run %+v", out)
	}
	ids := map[string]bool{}
	for i, want := range []Status{Completed, Completed, Completed, Completed, AwaitingApproval, Pending} {
		step := out.Steps[i]
		if step.Status != want {
			t.Fatal(step)
		}
		if i >= 4 {
			if len(step.Attempts) != 0 {
				t.Fatal(step)
			}
			continue
		}
		accepted := out.Accepted[step.StepID]
		if len(step.Attempts) != 1 || step.Attempts[0].Status != Completed || step.Attempts[0].ID != accepted.AttemptID || accepted.AttemptID == "" || ids[accepted.AttemptID] {
			t.Fatal(step)
		}
		ids[accepted.AttemptID] = true
		for _, m := range accepted.Outputs {
			if m.Key.RunID != "run" || m.Key.StepID != step.StepID || m.Key.AttemptID != accepted.AttemptID {
				t.Fatal(m)
			}
		}
	}
	const plan = "\ufeff  Plan π\r\n{{ inputs.task }}\r\n"
	if !strings.HasSuffix(read(t, workspace, "plan.txt"), "\nsynthetic\n") || out.Accepted["plan"].Outputs["plan"].SHA256 != sha256.Sum256([]byte(plan)) {
		t.Fatal("plan or input changed")
	}
	if got := read(t, workspace, "implement.txt"); got != "Implement the following plan with tests. Do not commit or push.\n"+plan+"\n" {
		t.Fatalf("implementation prompt %q", got)
	}
	tests := out.Accepted["test"].Outputs["results"]
	review := out.Accepted["review"].Outputs["report"]
	stdout, err := s.Artifacts.Read(tests)
	check(t, err)
	if !strings.Contains(string(stdout), "literal {{ inputs.task }}") || !strings.Contains(string(stdout), "--- PASS: TestSynthetic") {
		t.Fatalf("test output %q", stdout)
	}
	want := "Review the workspace changes against the plan. Do not edit files.\nIdentify blocking issues and missing tests.\nPlan:\n" + plan + "\nTest output:\n" + string(stdout) + "\n"
	if got := read(t, workspace, "review.txt"); got != want {
		t.Fatalf("review prompt %q", got)
	}
	if !slices.Equal(out.Evidence, []artifacts.Metadata{tests, review}) || review.SHA256 != sha256.Sum256([]byte("Review OK\n")) {
		t.Fatal(out.Evidence)
	}
	check(t, s.Snapshots.Close())
	reopened, err := storage.Open(ctx, path)
	check(t, err)
	defer reopened.Close()
	c, err := reopened.LoadCheckpoint(ctx, "run")
	check(t, err)
	if !reflect.DeepEqual(c.Run, out.Run) || c.NextStep != 4 || c.LastSequence != 11 || len(c.Artifacts) != 3 {
		t.Fatalf("approval checkpoint %+v", c)
	}
	for _, m := range c.Artifacts {
		if m != out.Accepted[m.Key.StepID].Outputs[m.Name] {
			t.Fatal(m)
		}
		_, err := s.Artifacts.Read(m)
		check(t, err)
	}
}
