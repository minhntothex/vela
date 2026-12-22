package app

import (
	"context"
	"testing"
	"time"

	"github.com/minhntothex/vela/internal/events"
	"github.com/minhntothex/vela/internal/storage"
)

func TestVerdictArtifactPreview(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	r, execs, req := executionFixture(t, `version: 1
name: Verdict
inputs:
  task: {type: string, required: true}
steps:
  - id: review
    type: command
    executable: /usr/bin/printf
    args: ['notes\nPASS\n']
    outputs:
      verdict: {source: final_line, filename: verdict.txt, required: true, values: [CHANGES, PASS]}
`, events.HubConfig{})
	preview, err := r.PreviewRun(ctx, req)
	check(t, err)
	run, err := r.StartRun(ctx, preview.Token)
	check(t, err)
	detail := waitRunSettled(t, ctx, r, execs, run.ID)
	if detail.Status != storage.Completed {
		t.Fatalf("status %s", detail.Status)
	}
	out, err := execs.PreviewArtifact(ctx, ArtifactPreviewRequest{RunID: run.ID, StepID: "review", AttemptID: detail.Steps[0].Attempts[0].ID, Name: "verdict"})
	check(t, err)
	if out.Source != "final_line" || out.Content != "PASS" || out.Binary {
		t.Fatalf("preview %+v", out)
	}
}
