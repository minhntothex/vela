package app

import (
	"errors"
	"strings"
	"testing"

	"github.com/minhntothex/vela/internal/storage"
	"github.com/minhntothex/vela/internal/workflow"
)

const loopSource = `version: 1
name: loop
steps:
  - id: check
    type: command
    executable: echo
    timeout: 1s
    outputs:
      verdict: {source: final_line, filename: verdict.txt, required: true, values: [PASS, CHANGES]}
loops:
  - id: rounds
    first: check
    last: check
    until: {output: verdict, equals: PASS}
    max_rounds: 2
`

func TestLoopRefusalOnReviewPreviewAndStart(t *testing.T) {
	ctx := t.Context()
	r, req := runFixture(t, markWorkflow, storage.Project{})
	preview, err := r.PreviewRun(ctx, req)
	check(t, err)
	w, err := r.m.GetWorkflow(ctx, req.WorkflowID)
	check(t, err)
	d, err := workflow.Parse(strings.NewReader(loopSource))
	check(t, err)
	check(t, r.m.db.SaveWorkflowVersion(ctx, storage.WorkflowVersion{ID: "legacy-loop", WorkflowID: "legacy", Definition: d}))
	if _, err := r.m.db.CreateRunSnapshot(ctx, "legacy-run", "legacy-loop", t.TempDir(), nil); !errors.Is(err, workflow.ErrLoopsUnavailable) {
		t.Fatalf("legacy snapshot: %v", err)
	}
	w.Definition = d
	w, err = r.m.SaveWorkflow(ctx, w)
	check(t, err)
	if _, err := r.m.ExportWorkflow(ctx, w.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := r.m.ImportWorkflow(ctx, loopSource); err != nil {
		t.Fatal(err)
	}
	if _, err := r.m.ReviewWorkflow(ctx, req.ProjectID, req.WorkflowID); !errors.Is(err, workflow.ErrLoopsUnavailable) {
		t.Fatalf("review: %v", err)
	}
	if _, err := r.PreviewRun(ctx, req); !errors.Is(err, workflow.ErrLoopsUnavailable) {
		t.Fatalf("preview: %v", err)
	}
	if _, err := PrepareSnapshot(ctx, r.m, "blocked", req.ProjectID, req.WorkflowID, nil); !errors.Is(err, workflow.ErrLoopsUnavailable) {
		t.Fatalf("snapshot: %v", err)
	}
	if _, err := r.StartRun(ctx, preview.Token); !errors.Is(err, workflow.ErrLoopsUnavailable) {
		t.Fatalf("start: %v", err)
	}
}
