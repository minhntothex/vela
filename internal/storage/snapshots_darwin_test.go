package storage

import (
	"bytes"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/minhntothex/vela/internal/workflow"
)

func TestRunSnapshotSurvivesSourceEditsAndReopen(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	database := filepath.Join(t.TempDir(), "vela.db")
	sourcePath := filepath.Join(root, "workflow.yaml")
	promptPath := filepath.Join(root, "prompt.md")
	filePrompt := []byte("\xef\xbb\xbf  Δ {{ inputs.task }}\r\n{{ steps.plan.outputs.plan.content }} \t\r\n{{ project.context.conventions }}\r\n\r\n")
	const inlinePrompt = "inline {{ inputs.task }}\n"
	write := func(path string, data []byte) {
		t.Helper()
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	parseSource := func() workflow.Definition {
		t.Helper()
		data, err := os.ReadFile(sourcePath)
		if err != nil {
			t.Fatal(err)
		}
		def, err := workflow.Parse(bytes.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		return def
	}
	const source = `version: 1
name: Original
inputs:
  task: {type: string, required: true}
steps:
  - id: plan
    type: agent
    agent: claude
    prompt: |
      inline {{ inputs.task }}
    outputs:
      plan: {source: final_response, filename: plan.md}
  - id: implement
    type: agent
    agent: codex
    prompt_file: linked.md
  - id: disabled
    type: agent
    agent: codex
    disabled: true
    prompt_file: missing.md
`
	write(sourcePath, []byte(source))
	write(promptPath, filePrompt)
	if err := os.Symlink("prompt.md", filepath.Join(root, "linked.md")); err != nil {
		t.Fatal(err)
	}

	store := openTestStore(t, database)
	original := WorkflowVersion{ID: "v1", WorkflowID: "feature", Definition: parseSource()}
	if err := store.SaveWorkflowVersion(ctx, original); err != nil {
		t.Fatal(err)
	}
	original.Definition.Steps[0].Prompt = "temporary editor state"
	inputs := workflow.NonsecretInputs{"task": "  first {{ literal }}\r\n"}
	created, err := store.CreateRunSnapshot(ctx, "run1", "v1", root, inputs)
	if err != nil {
		t.Fatal(err)
	}
	inputs["task"] = "edited in the caller"
	created.Frozen.Inputs["task"] = "edited return value"
	created.Frozen.Prompts["implement"][0] = 0
	created.Version.Definition.Steps[0].ID = "edited-return"

	write(sourcePath, []byte(strings.Replace(source, "Original", "Edited", 1)))
	write(promptPath, []byte("edited file"))
	edited := WorkflowVersion{ID: "v2", WorkflowID: "feature", Definition: parseSource()}
	if err := store.SaveWorkflowVersion(ctx, edited); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveWorkflowVersion(ctx, WorkflowVersion{ID: "v1", WorkflowID: "feature", Definition: edited.Definition}); err == nil {
		t.Fatal("version overwrite accepted")
	}
	second, err := store.CreateRunSnapshot(ctx, "run2", "v2", root, inputs)
	if err != nil || second.Version.Definition.Name != "Edited" || string(second.Frozen.Prompts["implement"]) != "edited file" {
		t.Fatalf("second version or prompt missing: %v", err)
	}
	if _, err := store.CreateRunSnapshot(ctx, "run1", "v2", root, inputs); err == nil {
		t.Fatal("run snapshot overwrite accepted")
	}
	if _, err := store.db.ExecContext(ctx, "DELETE FROM workflow_versions WHERE id='v1'"); err == nil {
		t.Fatal("deleted a version still referenced by a snapshot")
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(root); err != nil {
		t.Fatal(err)
	}
	reopened := openTestStore(t, database)
	got, err := reopened.LoadRunSnapshot(ctx, "run1")
	if err != nil {
		t.Fatal(err)
	}
	if got.RunID != "run1" || got.Version.ID != "v1" || got.Version.WorkflowID != "feature" ||
		got.Version.Definition.Name != "Original" || got.Version.Definition.Steps[0].ID != "plan" ||
		got.Version.Definition.Steps[0].Prompt != inlinePrompt ||
		got.Frozen.Inputs["task"] != "  first {{ literal }}\r\n" ||
		string(got.Frozen.Prompts["plan"]) != inlinePrompt ||
		!bytes.Equal(got.Frozen.Prompts["implement"], filePrompt) || len(got.Frozen.Prompts) != 2 {
		t.Fatal("snapshot changed after edits or reopen")
	}
}

func TestInvalidPromptDoesNotCreateSnapshot(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	store := openTestStore(t, filepath.Join(t.TempDir(), "vela.db"))
	def, err := workflow.Parse(strings.NewReader(`version: 1
name: Run
steps:
  - id: before
    type: agent
    agent: claude
    prompt: Plan
    outputs:
      plan: {source: final_response, filename: plan.md}
  - id: one
    type: agent
    agent: claude
    prompt_file: prompt.md
    outputs:
      mine: {source: final_response, filename: mine.md}
  - id: two
    type: agent
    agent: codex
    prompt: Plan again
    outputs:
      later: {source: final_response, filename: later.md}
`))
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SaveWorkflowVersion(ctx, WorkflowVersion{ID: "v1", WorkflowID: "plan", Definition: def}); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name, content, want string
	}{
		{"empty", "", "blank"},
		{"whitespace", " \t\r\n", "blank"},
		{"BOM and whitespace", "\uFEFF \t\r\n", "blank"},
		{"NUL", "synthetic-canary\x00\n", "UTF-8 text"},
		{"invalid UTF-8", "synthetic-canary\xff", "UTF-8 text"},
		{"self reference", "synthetic-canary {{ steps.one.outputs.mine.content }}", "invalid reference"},
		{"forward reference", "synthetic-canary {{ steps.two.outputs.later.path }}", "invalid reference"},
		{"unknown output", "synthetic-canary {{ steps.before.outputs.unknown.content }}", "invalid reference"},
		{"unknown input", "synthetic-canary {{ inputs.unknown }}", "invalid reference"},
		{"malformed reference", "prompt {{ synthetic-canary", "invalid reference"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := os.WriteFile(filepath.Join(root, "prompt.md"), []byte(tc.content), 0600); err != nil {
				t.Fatal(err)
			}
			if _, err := store.CreateRunSnapshot(ctx, "rejected", "v1", root, nil); err == nil ||
				!strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error(), "synthetic-canary") {
				t.Fatalf("unexpected prompt error: %v", err)
			}
			if _, err := store.LoadRunSnapshot(ctx, "rejected"); !errors.Is(err, sql.ErrNoRows) {
				t.Fatalf("snapshot persisted after validation error: %v", err)
			}
		})
	}
}

func TestInvalidInputsDoNotCreateSnapshot(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	store := openTestStore(t, filepath.Join(root, "vela.db"))
	version := WorkflowVersion{
		ID: "v1", WorkflowID: "feature",
		Definition: workflow.Definition{
			Version: 1, Name: "Run", Inputs: map[string]workflow.Input{"task": {Type: "string", Required: true}},
			Steps: []workflow.Step{{ID: "test", Type: workflow.Command, Executable: "true"}},
		},
	}
	if err := store.SaveWorkflowVersion(ctx, version); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		inputs workflow.NonsecretInputs
		want   string
	}{
		{nil, "required input"},
		{workflow.NonsecretInputs{"task": " \t"}, "required input"},
		{workflow.NonsecretInputs{"task": "yes", "extra": "unlisted"}, "unknown input"},
		{workflow.NonsecretInputs{"task": "\xff"}, "UTF-8"},
	} {
		if _, err := store.CreateRunSnapshot(ctx, "failed", "v1", root, tc.inputs); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("create: got %v, want %q", err, tc.want)
		}
		if _, err := store.LoadRunSnapshot(ctx, "failed"); !errors.Is(err, sql.ErrNoRows) {
			t.Errorf("snapshot exists after validation error: %v", err)
		}
	}
}
