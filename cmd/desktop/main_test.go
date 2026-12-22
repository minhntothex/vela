package main

import (
	"testing"

	"github.com/minhntothex/vela/internal/app"
	"github.com/minhntothex/vela/internal/workflow"
)

func TestConfirmMessageShowsUncheckedStepWithoutCommand(t *testing.T) {
	review := app.Review{Workflow: app.Workflow{Definition: workflow.Definition{Name: "Deliver"}}, Workspace: "/demo"}
	preview := app.RunPreview{
		Warning: "NOTICE. Conditions can bypass approval.",
		Steps: []app.StepPreview{
			{ID: "intake", Policy: "Skipped by its condition · not checked"},
			{ID: "check", Policy: "Local command · may modify files", Executable: "/bin/go", Args: []string{"test"}},
		},
	}
	want := "Deliver\n/demo\nNOTICE. Conditions can bypass approval.\n" +
		"Commands can change files. Agents may send prompts to their provider.\n" +
		"intake · Skipped by its condition · not checked\n" +
		`check · Local command · may modify files ["/bin/go","test"]`
	if got := confirmMessage(review, preview, true); got != want {
		t.Fatalf("message:\n%s\nwant:\n%s", got, want)
	}
}
