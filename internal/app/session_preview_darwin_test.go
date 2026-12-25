package app

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/minhntothex/vela/internal/artifacts"
	"github.com/minhntothex/vela/internal/storage"
	"github.com/minhntothex/vela/internal/workflow"
)

func TestSessionContinuityPreviewAndSamePlan(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	m := open(t, filepath.Join(root, "vela.db"))
	artStore, err := artifacts.Open(t.TempDir(), 1<<20)
	check(t, err)
	t.Cleanup(func() { _ = artStore.Close() })
	r := NewRuns(m, artStore, func(context.Context, Review, RunPreview, bool) bool { return true })
	t.Cleanup(func() { ShutdownRuns(r) })

	ws := filepath.Join(root, "ws")
	check(t, os.MkdirAll(ws, 0o755))
	fakeClaude := makeFakeClaude(t, root, filepath.Join(root, "prompt.out"), false)
	fakeCodex := makeFakeClaude(t, root, filepath.Join(root, "codex.out"), false)

	_, err = m.SaveProfile(ctx, storage.Profile{Name: "ClaudeP", Agent: "claude", Executable: fakeClaude, Permission: "read-only"})
	check(t, err)
	_, err = m.SaveProfile(ctx, storage.Profile{Name: "CodexP", Agent: "codex", Executable: fakeCodex, Permission: "read-only"})
	check(t, err)
	proj, err := m.SaveProject(ctx, storage.Project{Name: "Demo", Root: ws, WorkingDirectory: "."})
	check(t, err)

	pass := "PASS"
	def := workflow.Definition{
		Version: 1,
		Name:    "Session preview",
		Inputs:  map[string]workflow.Input{"run_extra": {Type: "string"}},
		Steps: []workflow.Step{
			{ID: "plan", Type: workflow.Agent, Agent: "claude", Profile: "ClaudeP", Prompt: "Plan it"},
			{
				ID: "work", Type: workflow.Agent, Agent: "codex", Profile: "CodexP", Continue: "work",
				Timeout: time.Minute, Prompt: "Do work",
			},
			{
				ID: "review", Type: workflow.Agent, Agent: "claude", Profile: "ClaudeP", Continue: "plan",
				Timeout: time.Minute, Prompt: "Review it",
				Outputs: map[string]workflow.Output{
					"verdict": {Source: workflow.FinalLine, Filename: "verdict.txt", Required: true, Values: []string{"CHANGES", "PASS"}},
				},
			},
			{
				ID: "extra", Type: workflow.Agent, Agent: "claude", Profile: "ClaudeP", Continue: "plan",
				When:   []workflow.Condition{{Ref: "inputs.run_extra", Test: "present"}},
				Prompt: "Extra",
			},
		},
		Loops: []workflow.Loop{{
			ID: "fix", First: "work", Last: "review",
			Until: workflow.Until{Output: "verdict", Equals: &pass}, MaxRounds: 2,
		}},
	}
	wf, err := m.SaveWorkflow(ctx, Workflow{Definition: def})
	check(t, err)
	rev, err := m.ReviewWorkflow(ctx, proj.ID, wf.ID)
	check(t, err)
	check(t, m.ConfirmWorkflow(ctx, proj.ID, wf.ID, wf.VersionID, rev.Digest))

	// 1. Normal preview: plan keeps session, work continues work in both rounds (keeps in r1),
	// review continues plan in both rounds, extra is certainly skipped so it has neither.
	prev, err := r.PreviewRun(ctx, RunRequest{
		ProjectID: proj.ID, WorkflowID: wf.ID, VersionID: wf.VersionID, Digest: rev.Digest,
		Inputs: map[string]string{"run_extra": ""},
	})
	check(t, err)
	byID := map[string]StepPreview{}
	for _, s := range prev.Steps {
		byID[s.ID] = s
	}
	if !byID["plan"].KeepsSession || byID["plan"].Continues != "" {
		t.Fatalf("plan preview = %+v", byID["plan"])
	}
	if byID["work"].Continues != "work" || !byID["work"].KeepsSession {
		t.Fatalf("work r1 preview = %+v", byID["work"])
	}
	if byID["work-r2"].Continues != "work" || byID["work-r2"].KeepsSession {
		t.Fatalf("work r2 preview = %+v", byID["work-r2"])
	}
	if byID["review"].Continues != "plan" || byID["review-r2"].Continues != "plan" {
		t.Fatalf("review previews = %+v, %+v", byID["review"], byID["review-r2"])
	}
	if byID["extra"].Continues != "" || byID["extra"].KeepsSession {
		t.Fatalf("skipped extra should have neither continues nor keepsSession: %+v", byID["extra"])
	}

	// 2. Test of one step drops continue and keepsSession.
	testPrev, err := r.PreviewRun(ctx, RunRequest{
		ProjectID: proj.ID, WorkflowID: wf.ID, VersionID: wf.VersionID, Digest: rev.Digest,
		Inputs: map[string]string{},
		Test:   &StepTestRequest{StepID: "review"},
	})
	check(t, err)
	if len(testPrev.Steps) != 1 || testPrev.Steps[0].Continues != "" || testPrev.Steps[0].KeepsSession {
		t.Fatalf("single-step test preview should have neither: %+v", testPrev.Steps)
	}

	// 3. Linked rerun (prior.from = 1): finished step 0 (plan) has neither Continues nor KeepsSession.
	planA, err := r.planFrom(ctx, RunRequest{
		ProjectID: proj.ID, WorkflowID: wf.ID, VersionID: wf.VersionID, Digest: rev.Digest,
		Inputs: map[string]string{},
	}, earlier{from: 1})
	check(t, err)
	if planA.preview.Steps[0].KeepsSession || planA.preview.Steps[0].Continues != "" {
		t.Fatalf("finished step in linked rerun should have neither: %+v", planA.preview.Steps[0])
	}

	// 4. samePlan detects a changed Continues / KeepsSession on the preview.
	planB := *planA
	planB.preview.Steps = append([]StepPreview(nil), planA.preview.Steps...)
	planB.preview.Steps[1].Continues = ""
	if samePlan(planA, &planB) {
		t.Fatal("samePlan accepted a preview with changed Continues")
	}
}

func TestValidateWorkflowContinueErrorMapping(t *testing.T) {
	m := open(t, filepath.Join(t.TempDir(), "val.db"))

	cases := []struct {
		name string
		def  workflow.Definition
		want string
	}{
		{
			name: "missing",
			def: workflow.Definition{Version: 1, Name: "Missing", Steps: []workflow.Step{
				{ID: "a", Type: workflow.Agent, Agent: "claude", Continue: "ghost", Prompt: "go"},
			}},
			want: "Choose an existing step to continue a session.",
		},
		{
			name: "disabled",
			def: workflow.Definition{Version: 1, Name: "Disabled", Steps: []workflow.Step{
				{ID: "a", Type: workflow.Agent, Agent: "claude", Disabled: true, Prompt: "go"},
				{ID: "b", Type: workflow.Agent, Agent: "claude", Continue: "a", Prompt: "go"},
			}},
			want: "Enable the continued step, or start a new session.",
		},
		{
			name: "non-agent",
			def: workflow.Definition{Version: 1, Name: "Cmd", Steps: []workflow.Step{
				{ID: "a", Type: workflow.Command, Executable: "true"},
				{ID: "b", Type: workflow.Agent, Agent: "claude", Continue: "a", Prompt: "go"},
			}},
			want: "Choose an agent step to continue a session.",
		},
		{
			name: "different-agent",
			def: workflow.Definition{Version: 1, Name: "DiffAgent", Steps: []workflow.Step{
				{ID: "a", Type: workflow.Agent, Agent: "codex", Prompt: "go"},
				{ID: "b", Type: workflow.Agent, Agent: "claude", Continue: "a", Prompt: "go"},
			}},
			want: "Choose a step that uses the same agent to continue its session.",
		},
		{
			name: "self-outside-loop",
			def: workflow.Definition{Version: 1, Name: "Self", Steps: []workflow.Step{
				{ID: "a", Type: workflow.Agent, Agent: "claude", Continue: "a", Prompt: "go"},
			}},
			want: "A step can continue its own session only inside a loop.",
		},
		{
			name: "later-step",
			def: workflow.Definition{Version: 1, Name: "Later", Steps: []workflow.Step{
				{ID: "a", Type: workflow.Agent, Agent: "claude", Continue: "b", Prompt: "go"},
				{ID: "b", Type: workflow.Agent, Agent: "claude", Prompt: "go"},
			}},
			want: "Choose an earlier step to continue a session.",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := m.ValidateWorkflow(tc.def)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("ValidateWorkflow() = %v, want substring %q", err, tc.want)
			}
		})
	}
}
