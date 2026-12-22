package app

import (
	"errors"
	"path/filepath"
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

func TestLoopValidationAdvice(t *testing.T) {
	m := open(t, filepath.Join(t.TempDir(), "advice.db"))
	// The compared value must never reach a message.
	source := strings.ReplaceAll(loopSource, "PASS", "opaque-marker")
	const (
		comparison = "equals: opaque-marker"
		values     = "values: [opaque-marker, CHANGES]"
	)
	check(t, m.ValidateWorkflowYAML(source))
	for _, tc := range []struct{ name, old, new, advice string }{
		{"both comparisons", comparison, comparison + ", not_equals: CHANGES", "Choose exactly one loop stop comparison."},
		{"no comparison", ", " + comparison, "", "Choose exactly one loop stop comparison."},
		{"one value", values, "values: [opaque-marker]", "List at least two final-line values for the loop verdict."},
		{"duplicate value", values, "values: [opaque-marker, opaque-marker]", "List each final-line value only once."},
		{"approval on a loop step", "steps:\n", "steps:\n  - {id: gate, type: approval, action: review, target: check}\n", "Choose an approval target outside the loop."},
		{"null equals", comparison, "equals: null", "Use a string for this field."},
		{"empty equals", comparison, "equals: ''", "Choose a required final-line verdict and a listed value on the unconditional last step."},
		{"null not_equals", comparison, "not_equals: null", "Use a string for this field."},
		{"empty not_equals", comparison, "not_equals: ''", "Choose a required final-line verdict and a listed value on the unconditional last step."},
		{"step using a round ID", "steps:\n", "steps:\n  - {id: check-r2, type: command, executable: echo}\n", "Rename the step whose ID a loop generates, such as one ending in -r2 or -limit."},
		{"step using the limit ID", "steps:\n", "steps:\n  - {id: rounds-limit, type: command, executable: echo}\n", "Rename the step whose ID a loop generates, such as one ending in -r2 or -limit."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			altered := strings.Replace(source, tc.old, tc.new, 1)
			if altered == source {
				t.Fatalf("fixture lacks %q", tc.old)
			}
			err := m.ValidateWorkflowYAML(altered)
			if err == nil || !strings.HasSuffix(err.Error(), tc.advice) || strings.Contains(err.Error(), "opaque-marker") {
				t.Fatalf("advice: %v", err)
			}
		})
	}
}
