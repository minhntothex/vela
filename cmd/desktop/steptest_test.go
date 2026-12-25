package main

import (
	"strings"
	"testing"

	"github.com/minhntothex/vela/internal/app"
	"github.com/minhntothex/vela/internal/storage"
	"github.com/minhntothex/vela/internal/workflow"
)

func TestConfirmMessageStepTest(t *testing.T) {
	review := app.Review{
		Project:   storage.Project{Name: "atlas", ContextFiles: map[string]string{"rules": "rules.md"}},
		Workflow:  app.Workflow{Definition: workflow.Definition{Name: "Feature Flow", Steps: []workflow.Step{{ID: "fix", Type: workflow.Agent, PromptFile: "prompts/fix.md"}}}},
		Workspace: "/tmp/atlas",
	}
	plainPreview := app.RunPreview{
		Steps: []app.StepPreview{{ID: "fix", Executable: "/usr/bin/claude", Policy: "Claude Code · read-only"}},
	}
	plainStart := confirmMessage(review, plainPreview, true)
	if strings.HasPrefix(plainStart, "Test of step") {
		t.Fatalf("plain run unexpectedly got test header:\n%s", plainStart)
	}

	testPreview := plainPreview
	testPreview.Test = &app.TestPreview{
		Step:             "fix",
		Conditions:       []app.ConditionTest{{Ref: "inputs.task", Test: "present"}},
		Loop:             "fix_loop",
		EarlierApprovals: []string{"gate_1"},
		StartsNewSession: true,
	}
	startMsg := confirmMessage(review, testPreview, true)
	lines := strings.Split(startMsg, "\n")
	if lines[0] != "Test of step fix" {
		t.Fatalf("first line = %q, want Test of step fix", lines[0])
	}
	for _, want := range []string{
		"Conditions not evaluated: inputs.task present",
		"Belongs to loop fix_loop · runs once",
		"Earlier approvals not asked: gate_1",
		"Starts a new session",
	} {
		if !strings.Contains(startMsg, want) {
			t.Errorf("start message missing %q:\n%s", want, startMsg)
		}
	}

	filesMsg := confirmMessage(review, testPreview, false)
	if !strings.HasPrefix(filesMsg, "Test of step fix\n") {
		t.Fatalf("reviewed-files dialog missing first line:\n%s", filesMsg)
	}
}
