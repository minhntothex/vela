package app

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/minhntothex/vela/internal/storage"
	"github.com/minhntothex/vela/internal/workflow"
)

func TestPromptReferenceSurvivesInvalidation(t *testing.T) {
	m := open(t, filepath.Join(t.TempDir(), "refs.db"))
	d := workflow.Definition{Version: 1, Name: "Review", Steps: []workflow.Step{
		{ID: "plan", Type: workflow.Agent, Agent: "claude", Prompt: "Plan", Outputs: map[string]workflow.Output{
			"spec": {Source: workflow.FinalResponse, Filename: "plan.md"},
		}},
		{ID: "review", Type: workflow.Agent, Agent: "codex"},
	}}
	refs, err := m.PromptReferences(t.Context(), d, 1, "")
	check(t, err)
	if len(refs) != 1 {
		t.Fatal(refs)
	}
	d.Steps[1].Prompt = refs[0]
	check(t, m.ValidateWorkflow(d))
	d.Steps[0].Disabled = true
	for _, index := range []int{1, 0} {
		if index == 0 {
			d.Steps[0].Disabled = false
			d.Steps[0], d.Steps[1] = d.Steps[1], d.Steps[0]
		}
		items, err := m.PromptReferences(t.Context(), d, index, "")
		check(t, err)
		if len(items) != 0 || m.ValidateWorkflow(d) == nil || d.Steps[index].Prompt != refs[0] {
			t.Fatal("invalid producer should lose its menu entry but leave the draft for validation")
		}
	}
}

func TestPromptReferences(t *testing.T) {
	ctx := t.Context()
	m := open(t, filepath.Join(t.TempDir(), "refs.db"))
	outputs := map[string]workflow.Output{"z": {}, "a": {}, "bad.name": {}}
	d := workflow.Definition{
		Inputs: map[string]workflow.Input{"task": {}, "area": {}, "bad name": {}},
		Steps: []workflow.Step{
			{ID: "plan", Type: workflow.Agent, Outputs: outputs},
			{ID: "skip", Type: workflow.Agent, Disabled: true, Outputs: outputs},
			{ID: "build", Type: workflow.Command, Outputs: map[string]workflow.Output{"log": {}}},
			{ID: "review", Type: workflow.Agent, Outputs: outputs},
			{ID: "later", Type: workflow.Agent, Outputs: outputs},
		},
	}
	workflowID := ""
	expect := func(index int, want ...string) {
		t.Helper()
		got, err := m.PromptReferences(ctx, d, index, workflowID)
		check(t, err)
		if !slices.Equal(got, want) {
			t.Fatalf("step %d: got %q, want %q", index, got, want)
		}
	}
	inputs := []string{"{{ inputs.area }}", "{{ inputs.task }}"}
	expect(0, inputs...)
	expect(-1)
	expect(len(d.Steps))
	expect(2)
	// No desktop prompt has AllowPath. Only content may be offered.
	want := append(inputs, "{{ steps.plan.outputs.a.content }}", "{{ steps.plan.outputs.z.content }}", "{{ steps.build.outputs.log.content }}")
	expect(3, want...)
	root := t.TempDir()
	path := filepath.Join(root, "private.md")
	check(t, os.WriteFile(path, []byte("private text"), 0600))
	project, err := m.SaveProject(ctx, storage.Project{Name: "Demo", Root: root, ContextFiles: map[string]string{
		"rules": "private.md", "about": "private.md", "bad.name": "private.md",
	}})
	check(t, err)
	ran := importEcho(t, m)
	runIn(t, m, ran, project.ID, "prompt-run")
	check(t, os.Remove(path))
	// A selected project alone offers nothing.
	check(t, m.SelectProject(ctx, project.ID))
	expect(3, want...)
	check(t, m.SelectProject(ctx, ""))
	workflowID = ran
	expect(3, append(want, "{{ project.context.about }}", "{{ project.context.rules }}")...)
	workflowID = ""
	d.Steps[0].Disabled = true
	expect(3, append(inputs, "{{ steps.build.outputs.log.content }}")...)
	d.Steps[2], d.Steps[3] = d.Steps[3], d.Steps[2]
	expect(2, inputs...)
	d.Inputs = nil
	expect(2)
	d.Steps = nil
	expect(0)
}

func TestConditionReferences(t *testing.T) {
	m := open(t, filepath.Join(t.TempDir(), "refs.db"))
	ctx := t.Context()
	root := t.TempDir()
	path := filepath.Join(root, "notes.txt")
	check(t, os.WriteFile(path, []byte("private text"), 0600))
	project, err := m.SaveProject(ctx, storage.Project{Name: "Demo", Root: root, ContextFiles: map[string]string{"notes": "notes.txt"}})
	check(t, err)
	ran := importEcho(t, m)
	runIn(t, m, ran, project.ID, "condition-run")
	check(t, os.Remove(path))
	d := workflow.Definition{Inputs: map[string]workflow.Input{"ticket": {}}, Steps: []workflow.Step{
		{ID: "agent", Type: workflow.Agent, Outputs: map[string]workflow.Output{"file": {Source: workflow.File}}},
		{ID: "disabled", Type: workflow.Command, Disabled: true, Outputs: map[string]workflow.Output{"out": {}}},
		{ID: "command", Type: workflow.Command, Outputs: map[string]workflow.Output{"out": {}}},
		{ID: "gate", Type: workflow.Approval},
		{ID: "target", Type: workflow.Command},
		{ID: "normal", Type: workflow.Agent},
	}}
	for _, tc := range []struct {
		index int
		want  []string
	}{
		{3, []string{"inputs.ticket", "steps.command.outputs.out.content", "project.context.notes"}},
		{4, []string{"inputs.ticket", "steps.agent.outputs.file.content", "steps.command.outputs.out.content", "project.context.notes"}},
		{5, []string{"inputs.ticket", "steps.agent.outputs.file.content", "steps.command.outputs.out.content", "project.context.notes"}},
		{-1, []string{}},
	} {
		got, err := m.ConditionReferences(ctx, d, tc.index, ran)
		check(t, err)
		if !slices.Equal(got, tc.want) {
			t.Fatalf("index %d: %q", tc.index, got)
		}
	}
	d.Steps[1].ID = "agent"
	got, err := m.ConditionReferences(ctx, d, 3, ran)
	check(t, err)
	if len(got) != 0 {
		t.Fatal(got)
	}
}

func TestContextReferencesFollowTheLastRun(t *testing.T) {
	ctx := t.Context()
	m := open(t, filepath.Join(t.TempDir(), "refs.db"))
	ran, never := importEcho(t, m), importEcho(t, m)
	save := func(name string) storage.Project {
		t.Helper()
		root := t.TempDir()
		check(t, os.WriteFile(filepath.Join(root, "notes"), []byte(name), 0600))
		p, err := m.SaveProject(ctx, storage.Project{Name: name, Root: root, ContextFiles: map[string]string{name: "notes"}})
		check(t, err)
		return p
	}
	first, second := save("first"), save("second")
	d := workflow.Definition{Steps: []workflow.Step{{ID: "a", Type: workflow.Command}}}
	expect := func(workflowID string, want ...string) {
		t.Helper()
		got, err := m.ConditionReferences(ctx, d, 0, workflowID)
		check(t, err)
		if !slices.Equal(got, want) {
			t.Fatalf("got %q, want %q", got, want)
		}
	}
	expect(ran)
	runIn(t, m, ran, first.ID, "one")
	expect(ran, "project.context.first")
	runIn(t, m, ran, second.ID, "two")
	expect(ran, "project.context.second")
	expect(never)
	// A removed project offers nothing, not an older project's context.
	check(t, m.RemoveProject(ctx, second.ID))
	expect(ran)
}

func importEcho(t *testing.T, m *Management) string {
	t.Helper()
	w, err := m.ImportWorkflow(t.Context(), "version: 1\nname: Echo\nsteps:\n  - id: a\n    type: command\n    executable: /bin/echo\n")
	check(t, err)
	return w.ID
}

// runIn records a run of a saved workflow in a project, without executing it.
func runIn(t *testing.T, m *Management, workflowID, projectID, runID string) {
	t.Helper()
	ctx := t.Context()
	v, err := m.ReviewWorkflow(ctx, projectID, workflowID)
	check(t, err)
	check(t, m.ConfirmWorkflow(ctx, projectID, workflowID, v.Workflow.VersionID, v.Digest))
	_, err = PrepareSnapshot(ctx, m, runID, projectID, workflowID, nil)
	check(t, err)
	_, err = m.db.StartRun(ctx, runID)
	check(t, err)
}
