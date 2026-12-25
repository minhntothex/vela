package main

import (
	"strings"
	"testing"

	"github.com/minhntothex/vela/internal/app"
	"github.com/minhntothex/vela/internal/storage"
	"github.com/minhntothex/vela/internal/workflow"
)

func TestConfirmMessageMayAsk(t *testing.T) {
	review := app.Review{
		Project:   storage.Project{Name: "atlas"},
		Workspace: "/repo/atlas",
		Workflow:  app.Workflow{Definition: workflow.Definition{Name: "Feature review"}},
	}
	const note = "A step that may ask waits up to 30 minutes for an answer, and its timeout goes on meanwhile."

	withAsk := app.RunPreview{
		Steps: []app.StepPreview{
			{
				ID:         "plan",
				Executable: "/usr/local/bin/claude",
				Policy:     "Claude Code · Read-only · Model: CLI default · Effort: CLI default · may ask you questions. " + note,
				MayAsk:     true,
				Capabilities: &app.StepCapabilities{
					Agent: "claude",
					Level: "read-only",
					Notes: []string{note},
				},
			},
			{
				ID:         "review",
				Executable: "/usr/local/bin/claude",
				Policy:     "Claude Code · Read-only · Model: CLI default · Effort: CLI default · may ask you questions. " + note,
				MayAsk:     true,
				Capabilities: &app.StepCapabilities{
					Agent: "claude",
					Level: "read-only",
					Notes: []string{note},
				},
			},
		},
	}
	got := confirmMessage(review, withAsk, true)
	if !strings.Contains(got, "plan · Claude Code · Read-only · Model: CLI default · Effort: CLI default · may ask you questions.") {
		t.Fatalf("confirmMessage missing per-step may ask text:\n%s", got)
	}
	if strings.Count(got, note) != 1 {
		t.Fatalf("expected 30-minute note once, got %d in:\n%s", strings.Count(got, note), got)
	}

	withoutAsk := app.RunPreview{
		Steps: []app.StepPreview{
			{
				ID:         "plan",
				Executable: "/usr/local/bin/claude",
				Policy:     "Claude Code · Read-only · Model: CLI default · Effort: CLI default",
				Capabilities: &app.StepCapabilities{
					Agent: "claude",
					Level: "read-only",
				},
			},
		},
	}
	plain := confirmMessage(review, withoutAsk, true)
	if strings.Contains(plain, "may ask") || strings.Contains(plain, note) {
		t.Fatalf("plain confirmMessage unexpectedly mentions questions:\n%s", plain)
	}
}
