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

func TestConfirmMessageShowsThatEditsAreNotAsked(t *testing.T) {
	review := app.Review{Workflow: app.Workflow{Definition: workflow.Definition{Name: "Deliver"}}, Workspace: "/demo"}
	const asks = "Claude Code · workspace-write · read and edit tools, asks before writing"
	const unasked = "Claude Code · workspace-write · read and edit tools. " +
		"Claude edits files without asking. Later command steps run the edited code with your account's access."
	preview := app.RunPreview{Steps: []app.StepPreview{
		{ID: "plan", Policy: asks, Executable: "/bin/claude"},
		{ID: "build", Policy: unasked, Executable: "/bin/claude"},
	}}
	want := "Deliver\n/demo\nCommands can change files. Agents may send prompts to their provider.\n" +
		"plan · " + asks + ` ["/bin/claude"]` + "\n" +
		"build · " + unasked + ` ["/bin/claude"]`
	if got := confirmMessage(review, preview, true); got != want {
		t.Fatalf("message:\n%s\nwant:\n%s", got, want)
	}
}
