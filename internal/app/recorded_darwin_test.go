package app

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/minhntothex/vela/internal/artifacts"
	"github.com/minhntothex/vela/internal/engine"
	"github.com/minhntothex/vela/internal/events"
	"github.com/minhntothex/vela/internal/executor"
	"github.com/minhntothex/vela/internal/storage"
	"github.com/minhntothex/vela/internal/workflow"
)

// recordedApp runs workflows against the real stores without the review flow.
type recordedApp struct {
	db    *storage.Store
	store *artifacts.Store
	execs *Executions
	dir   string
	// answer is the final response of every agent attempt.
	answer func(executor.Attempt) string
	// context names the project context files of the next runs.
	context map[string]string
}

func (a *recordedApp) noSurvivors(context.Context, string, string) error { return nil }

type answeringAgent struct {
	executor.Adapter
	answer func(executor.Attempt) string
}

func (a answeringAgent) Run(_ context.Context, attempt executor.Attempt, emit func(executor.Event)) error {
	emit(executor.Event{Key: attempt.Key, Kind: executor.Terminal, Result: executor.Result{Status: executor.Completed, FinalResponse: a.answer(attempt)}})
	return nil
}

func newRecordedApp(t *testing.T, secrets ...string) *recordedApp {
	t.Helper()
	dir := t.TempDir()
	db, err := storage.Open(t.Context(), filepath.Join(dir, "recorded.db"))
	check(t, err)
	t.Cleanup(func() { db.Close() })
	store, err := artifacts.Open(dir, 2<<20)
	check(t, err)
	t.Cleanup(func() { store.Close() })
	execs := NewExecutions(New(db, secrets...), store, events.NewHub(events.HubConfig{}))
	t.Cleanup(func() { ShutdownExecutions(execs) })
	return &recordedApp{db: db, store: store, execs: execs, dir: dir, answer: func(executor.Attempt) string { return "done" }}
}

func (a *recordedApp) version(t *testing.T, id, workflowID string, steps ...workflow.Step) {
	t.Helper()
	check(t, a.db.SaveWorkflowVersion(t.Context(), storage.WorkflowVersion{ID: id, WorkflowID: workflowID, Definition: workflow.Definition{
		Version: 1, Name: "Recorded", Inputs: map[string]workflow.Input{"task": {Type: "string"}}, Steps: steps,
	}}))
}

// create freezes a run without starting it.
func (a *recordedApp) create(t *testing.T, runID, versionID, task string) {
	t.Helper()
	workspace := t.TempDir()
	for name, file := range a.context {
		check(t, os.WriteFile(filepath.Join(workspace, file), []byte(name), 0600))
	}
	_, err := a.db.CreateRunSnapshot(t.Context(), runID, versionID, workspace, workflow.NonsecretInputs{"task": task})
	check(t, err)
}

func (a *recordedApp) run(t *testing.T, runID, versionID, task string) storage.RunDetail {
	t.Helper()
	a.create(t, runID, versionID, task)
	scheduler := engine.Scheduler{
		Snapshots: a.db, Artifacts: a.store,
		Adapter:      func(_, _ string) executor.Adapter { return answeringAgent{answer: a.answer} },
		AllowPath:    func(string, string) bool { return true },
		ContextFiles: a.context,
	}
	// A failed step is a result some tests want, so callers judge the detail.
	_, _ = scheduler.Run(t.Context(), runID)
	return a.detail(t, runID)
}

func (a *recordedApp) detail(t *testing.T, runID string) storage.RunDetail {
	t.Helper()
	detail, err := a.db.LoadRunDetail(t.Context(), runID)
	check(t, err)
	return detail
}

// file is the stored path of an output of a step's last attempt.
func (a *recordedApp) file(t *testing.T, runID, stepID, name string) string {
	t.Helper()
	meta, err := artifactMetaFromSummary(acceptedArtifactsByStep(a.detail(t, runID))[stepID][name])
	check(t, err)
	path, err := a.store.Path(meta)
	check(t, err)
	return path
}

func shellStep(id, script string, outputs map[string]workflow.Output, args ...string) workflow.Step {
	return workflow.Step{ID: id, Type: workflow.Command, Executable: "/bin/sh", Args: append([]string{"-c", script, "sh"}, args...), Outputs: outputs}
}

func stdoutOutput(names ...string) map[string]workflow.Output {
	out := map[string]workflow.Output{}
	for _, name := range names {
		out[name] = workflow.Output{Source: workflow.Stdout, Filename: name + ".txt"}
	}
	return out
}

func fileOutput(name string) workflow.Output {
	return workflow.Output{Source: workflow.File, Path: name, Filename: name, Required: true}
}

func TestResolvedStepInputsPlaceholders(t *testing.T) {
	ctx := t.Context()
	a := newRecordedApp(t)
	never := "never"
	skipped := shellStep("skipped", "echo no", stdoutOutput("out"))
	skipped.When = []workflow.Condition{{Ref: "inputs.task", Test: "equals", Value: &never}}
	echo := func(id string, args ...string) workflow.Step { return shellStep(id, "true", nil, args...) }
	a.version(t, "v", "wf",
		skipped,
		shellStep("made", "echo made; printf '\\000\\001' > blob.bin", map[string]workflow.Output{
			"out": {Source: workflow.Stdout, Filename: "out.txt"}, "bin": fileOutput("blob.bin"),
		}),
		echo("use", "a={{ steps.skipped.outputs.out.content }}", "b={{ steps.made.outputs.out.content }}"),
		echo("use_path", "{{ steps.made.outputs.out.path }}"),
		echo("use_skipped_path", "{{ steps.skipped.outputs.out.path }}"),
		echo("use_bin", "{{ steps.made.outputs.bin.content }}"),
		shellStep("big", "head -c 400000 /dev/zero | tr '\\000' a > one; cp one two; cp one three", map[string]workflow.Output{
			"one": fileOutput("one"), "two": fileOutput("two"), "three": fileOutput("three"),
		}),
		echo("use_big", "{{ steps.big.outputs.one.content }}", "{{ steps.big.outputs.two.content }}", "{{ steps.big.outputs.three.content }}"),
	)
	resolved := func(runID, stepID string) ResolvedStepInputs {
		t.Helper()
		got, err := a.execs.GetResolvedStepInputs(ctx, runID, stepID)
		check(t, err)
		return got
	}
	expect := func(got ResolvedStepInputs, args, pending []string) {
		t.Helper()
		var shown []string
		if len(got.Args) > 3 {
			shown = got.Args[3:]
		}
		if !slices.Equal(shown, args) || !slices.Equal(got.Pending, pending) || got.Note != "" || got.Truncated {
			t.Fatalf("args %q pending %q note %q truncated %v", shown, got.Pending, got.Note, got.Truncated)
		}
	}

	a.create(t, "waiting", "v", "go")
	_, err := a.db.StartRun(ctx, "waiting")
	check(t, err)
	expect(resolved("waiting", "use"), []string{"a=[Pending output skipped.out]", "b=[Pending output made.out]"}, []string{"skipped.out", "made.out"})
	// A placeholder is not a path, so resolution fails and nothing is listed.
	expect(resolved("waiting", "use_path"), nil, nil)

	a.run(t, "ran", "v", "go")
	expect(resolved("ran", "use"), []string{"a=", "b=made\n"}, nil)
	expect(resolved("ran", "use_skipped_path"), nil, nil)
	expect(resolved("ran", "use_bin"), []string{"[Binary output made.bin]"}, nil)
	path := resolved("ran", "use_path")
	expect(path, []string{a.file(t, "ran", "made", "out")}, nil)

	check(t, os.WriteFile(a.file(t, "ran", "made", "out"), []byte("altered"), 0600))
	expect(resolved("ran", "use"), []string{"a=", "b=[Unavailable output made.out]"}, []string{"made.out"})
	expect(resolved("ran", "use_path"), nil, nil)

	// The run stops at use_bin, so give the large outputs a run of their own.
	a.version(t, "v-big", "wf-big",
		shellStep("big", "head -c 400000 /dev/zero | tr '\\000' a > one; cp one two; cp one three", map[string]workflow.Output{
			"one": fileOutput("one"), "two": fileOutput("two"), "three": fileOutput("three"),
		}),
		echo("use_big", "{{ steps.big.outputs.one.content }}", "{{ steps.big.outputs.two.content }}", "{{ steps.big.outputs.three.content }}"),
	)
	a.run(t, "big", "v-big", "go")
	big := resolved("big", "use_big")
	total := 0
	for _, arg := range big.Args {
		total += len(arg)
	}
	// Each output is cut before the 1 MiB limit applies, so all three resolve.
	if !big.Truncated || len(big.Args) != 6 || total > defaultArtifactPreviewMaxBytes || total < defaultArtifactPreviewMaxBytes-64 {
		t.Fatalf("truncated %v, %d args, %d bytes", big.Truncated, len(big.Args), total)
	}
}
