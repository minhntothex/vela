package app

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/minhntothex/vela/internal/workflow"
)

func TestWorkflowDescription(t *testing.T) {
	ctx := t.Context()
	m := open(t, filepath.Join(t.TempDir(), "description.db"))
	d := workflow.Definition{Version: 1, Name: "Review", Description: "Plan, then check.",
		Steps: []workflow.Step{{ID: "plan", Type: workflow.Command, Executable: "true"}}}
	saved, err := m.SaveWorkflow(ctx, Workflow{Definition: d})
	check(t, err)
	list, err := m.ListWorkflows(ctx)
	check(t, err)
	if len(list) != 1 || list[0].Description != d.Description {
		t.Fatal("description missing from the list", list)
	}
	copied, err := m.DuplicateWorkflow(ctx, saved.ID, "Copy")
	check(t, err)
	if copied.Definition.Description != d.Description {
		t.Fatal("duplicate lost the description")
	}
	// The same checks as other text.
	for _, refused := range []string{"token=abc123", "a\x00b"} {
		d.Description = refused
		if _, err := m.SaveWorkflow(ctx, Workflow{Definition: d}); err == nil {
			t.Fatalf("saved %q", refused)
		}
	}
	d.Description = strings.Repeat("a", workflow.MaxDescriptionRunes+1)
	if _, err := m.SaveWorkflow(ctx, Workflow{Definition: d}); err == nil || err.Error() != "Shorten the description to 500 characters or fewer." {
		t.Fatal(err)
	}
}
