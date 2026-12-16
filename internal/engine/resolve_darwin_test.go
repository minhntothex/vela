package engine

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/minhntothex/vela/internal/artifacts"
	"github.com/minhntothex/vela/internal/executor"
	"github.com/minhntothex/vela/internal/workflow"
)

func sampleResolver(t *testing.T) (StepResolver, workflow.Definition, workflow.Frozen) {
	t.Helper()
	file, err := os.Open("../../docs/examples/feature.yaml")
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	d, err := workflow.Parse(file)
	if err != nil {
		t.Fatal(err)
	}
	frozen, err := workflow.Freeze(d, t.TempDir(), workflow.NonsecretInputs{"task": "fix {{ inputs.task }}"})
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "private artifacts")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	store, err := artifacts.Open(dir, 2*workflow.MaxInlineBytes)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	return StepResolver{RunID: "run", Artifacts: store, Accepted: make(map[string]AcceptedOutputs)}, d, frozen
}

func publishOutput(t *testing.T, r StepResolver, workspace string, step workflow.Step, id string, input artifacts.Input) artifacts.Metadata {
	t.Helper()
	capture, err := r.Artifacts.Begin(executor.Attempt{
		Key:       executor.AttemptKey{RunID: r.RunID, StepID: step.ID, AttemptID: id},
		Workspace: workspace,
	}, step.Outputs)
	if err != nil {
		t.Fatal(err)
	}
	defer capture.Close()
	all, err := capture.Publish(input)
	if err != nil || len(all) != 1 {
		t.Fatalf("expected one artifact, got %d: %v", len(all), err)
	}
	return all[0]
}

func TestResolveFeatureSample(t *testing.T) {
	r, d, f := sampleResolver(t)
	resolve := func(id string) workflow.ResolvedStep {
		t.Helper()
		got, err := r.Resolve(d, f, id)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	if !strings.HasSuffix(resolve("plan").Prompt, "fix {{ inputs.task }}\n") {
		t.Fatal("plan input was not literal")
	}
	const plan = "Plan {{ inputs.task }} $(literal)"
	meta := publishOutput(t, r, f.Workspace, d.Steps[0], "accepted", artifacts.Input{FinalResponse: artifacts.Text{Value: plan}})
	if _, err := r.Resolve(d, f, "implement"); err == nil {
		t.Fatal("used an unaccepted output")
	}
	r.Accepted["plan"] = AcceptedOutputs{"accepted", map[string]artifacts.Metadata{"plan": meta}}
	if !strings.HasSuffix(resolve("implement").Prompt, plan+"\n") {
		t.Fatal("implementation prompt lost the literal plan")
	}
	if !slices.Equal(resolve("test").Args, []string{"test", "-v", "./..."}) {
		t.Fatal("test arguments changed")
	}
	if got, err := r.Resolve(d, f, "review"); err == nil || got.Prompt != "" {
		t.Fatal("returned a partial review without test results")
	}
	const results = "PASS\n{{ project.context.other }}"
	tests := publishOutput(t, r, f.Workspace, d.Steps[2], "tested", artifacts.Input{Stdout: artifacts.Text{Value: results}})
	r.Accepted["test"] = AcceptedOutputs{"tested", map[string]artifacts.Metadata{"results": tests}}
	if !strings.HasSuffix(resolve("review").Prompt, "Plan:\n"+plan+"\nTest output:\n"+results+"\n") {
		t.Fatal("review did not receive exact plan and test results")
	}
}

func TestResolveAcceptedIdentity(t *testing.T) {
	r, d, f := sampleResolver(t)
	input := artifacts.Input{FinalResponse: artifacts.Text{Value: "private result"}}
	old := publishOutput(t, r, f.Workspace, d.Steps[0], "old", input)
	current := publishOutput(t, r, f.Workspace, d.Steps[0], "current", input)
	for _, tc := range []struct {
		name   string
		change func(*artifacts.Metadata)
	}{
		{"previous valid attempt", func(m *artifacts.Metadata) { *m = old }},
		{"wrong run", func(m *artifacts.Metadata) { m.Key.RunID = "private" }},
		{"wrong producer", func(m *artifacts.Metadata) { m.Key.StepID = "private" }},
		{"wrong name", func(m *artifacts.Metadata) { m.Name = "private" }},
		{"wrong source", func(m *artifacts.Metadata) { m.Source = workflow.Stdout }},
		{"wrong filename", func(m *artifacts.Metadata) { m.Filename = "private" }},
		{"wrong digest", func(m *artifacts.Metadata) { m.SHA256[0] ^= 1 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			meta := current
			tc.change(&meta)
			r.Accepted["plan"] = AcceptedOutputs{"current", map[string]artifacts.Metadata{"plan": meta}}
			got, err := r.Resolve(d, f, "implement")
			if err == nil || strings.Contains(err.Error(), "private") || got.Prompt != "" {
				t.Fatalf("invalid metadata did not fail safely: %v", err)
			}
		})
	}
}

func TestResolveVerifiedConsumerPath(t *testing.T) {
	r, d, f := sampleResolver(t)
	d.Steps[2].Args = []string{"first", "--file={{ steps.plan.outputs.plan.path }}", "{{ steps.plan.outputs.plan.content }}"}
	meta := publishOutput(t, r, f.Workspace, d.Steps[0], "accepted", artifacts.Input{FinalResponse: artifacts.Text{Value: "private plan"}})
	r.Accepted["plan"] = AcceptedOutputs{"accepted", map[string]artifacts.Metadata{"plan": meta}}
	path, err := r.Artifacts.Path(meta)
	if err != nil {
		t.Fatal(err)
	}
	reject := func(id string) {
		t.Helper()
		got, err := r.Resolve(d, f, id)
		if err == nil || strings.Contains(err.Error(), "private") || got.Args != nil || got.Prompt != "" {
			t.Fatalf("expected sanitized failure for %s: %v", id, err)
		}
	}
	reject("test")
	allowed := false
	calls := 0
	r.AllowPath = func(consumer, verified string) bool {
		calls++
		if consumer != "test" || verified != path || !filepath.IsAbs(verified) {
			t.Fatal("unexpected consumer or artifact path")
		}
		return allowed
	}
	reject("test")
	allowed = true
	got, err := r.Resolve(d, f, "test")
	if err != nil || calls != 2 || !slices.Equal(got.Args, []string{"first", "--file=" + path, "private plan"}) {
		t.Fatalf("wrong path access or argument boundaries: %v", err)
	}
	if err := os.WriteFile(path, []byte("changed plan"), 0600); err != nil {
		t.Fatal(err)
	}
	reject("test")
	reject("implement")
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	reject("test")
	reject("implement")
	if calls != 2 {
		t.Fatal("unverified path reached access policy")
	}
}
