package app

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/minhntothex/vela/internal/artifacts"
	"github.com/minhntothex/vela/internal/storage"
	"github.com/minhntothex/vela/internal/workflow"
)

func TestPreviewMayAsk(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	ws, err := filepath.EvalSymlinks(t.TempDir())
	check(t, err)

	m := open(t, filepath.Join(root, "vela.db"))
	artStore, err := artifacts.Open(t.TempDir(), 2<<20)
	check(t, err)
	r := NewRuns(m, artStore, func(context.Context, Review, RunPreview, bool) bool { return true })

	fakeBin := makeFakeClaude(t, t.TempDir(), filepath.Join(root, "out"), false)
	prof, err := m.SaveProfile(ctx, storage.Profile{Name: "claude-ro", Agent: "claude", Executable: fakeBin, Permission: "read-only"})
	check(t, err)
	proj, err := m.SaveProject(ctx, storage.Project{Name: "atlas", Root: ws, DefaultProfileID: prof.ID})
	check(t, err)

	defWith := workflow.Definition{
		Version: 1,
		Name:    "Ask Flow",
		Steps: []workflow.Step{
			{ID: "ask", Type: workflow.Agent, Agent: "claude", Questions: true, Prompt: "Ask the user."},
			{ID: "plain", Type: workflow.Agent, Agent: "claude", Prompt: "Summarize."},
		},
	}
	wf, err := m.SaveWorkflow(ctx, Workflow{Definition: defWith})
	check(t, err)
	rev, err := m.ReviewWorkflow(ctx, proj.ID, wf.ID)
	check(t, err)
	check(t, m.ConfirmWorkflow(ctx, proj.ID, wf.ID, wf.VersionID, rev.Digest))

	prev, err := r.PreviewRun(ctx, RunRequest{
		ProjectID: proj.ID, WorkflowID: wf.ID, VersionID: wf.VersionID, Digest: rev.Digest,
	})
	check(t, err)
	if len(prev.Steps) != 2 {
		t.Fatalf("steps = %d, want 2", len(prev.Steps))
	}
	askStep, plainStep := prev.Steps[0], prev.Steps[1]
	if !askStep.MayAsk {
		t.Fatal("askStep.MayAsk = false, want true")
	}
	if !strings.Contains(askStep.Policy, "may ask you questions") {
		t.Fatalf("askStep.Policy = %q, want 'may ask you questions'", askStep.Policy)
	}
	if askStep.Capabilities == nil || !strings.Contains(strings.Join(askStep.Capabilities.Notes, " "), mayAskNote) {
		t.Fatalf("askStep.Capabilities.Notes = %v, want %q", askStep.Capabilities, mayAskNote)
	}
	if plainStep.MayAsk {
		t.Fatal("plainStep.MayAsk = true, want false")
	}
	if strings.Contains(plainStep.Policy, "may ask you questions") {
		t.Fatalf("plainStep.Policy unexpectedly mentions questions: %q", plainStep.Policy)
	}
	if plainStep.Capabilities != nil && strings.Contains(strings.Join(plainStep.Capabilities.Notes, " "), mayAskNote) {
		t.Fatalf("plainStep.Capabilities.Notes unexpectedly has mayAskNote: %v", plainStep.Capabilities.Notes)
	}
}
