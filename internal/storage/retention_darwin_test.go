package storage

import (
	"database/sql"
	"errors"
	"testing"

	"github.com/minhntothex/vela/internal/artifacts"
	"github.com/minhntothex/vela/internal/executor"
)

func TestRetentionProtectsHistoryAndRechecksPreview(t *testing.T) {
	ctx := t.Context()
	s, _, key, meta := runFixture(t)
	snap, err := s.StartRun(ctx, key.RunID)
	requireOK(t, err)
	requireOK(t, s.BeginAttempt(ctx, key))
	root := t.TempDir()
	store, err := artifacts.Open(root, 1024)
	requireOK(t, err)
	defer store.Close()
	capture, err := store.Begin(executor.Attempt{Key: key, Workspace: snap.Frozen.Workspace}, snap.Version.Definition.Steps[0].Outputs)
	requireOK(t, err)
	defer capture.Close()
	outputs, err := capture.Publish(artifacts.Input{Stdout: artifacts.Text{Value: "x"}})
	requireOK(t, err)
	requireOK(t, s.FinishAttempt(ctx, key, Completed, nil, outputs))
	usage, err := s.Usage(ctx)
	requireOK(t, err)
	if usage.ArtifactBytes != 1 || usage.ArtifactCount != 1 {
		t.Fatal(usage)
	}
	makeOld := func() string {
		v, err := s.PutWorkflow(ctx, "", "", snap.Version.Definition)
		requireOK(t, err)
		requireOK(t, s.RemoveWorkflow(ctx, v.WorkflowID, v.ID))
		return v.ID
	}
	one, two := makeOld(), makeOld()
	p, err := s.Preferences(ctx)
	requireOK(t, err)
	p.RetentionDays = 3
	requireOK(t, s.SetPreferences(ctx, p))
	plan, err := s.Cleanup(ctx, nil)
	requireOK(t, err)
	if plan.Count != 0 {
		t.Fatal("deleted too soon")
	}
	_, err = s.db.Exec("UPDATE retired_versions SET retired_at=0")
	requireOK(t, err)
	plan, err = s.Cleanup(ctx, nil)
	requireOK(t, err)
	if plan.Count != 2 {
		t.Fatal(plan)
	}
	_, err = s.db.Exec("INSERT INTO run_snapshots(run_id,workflow_version_id,frozen_json) SELECT 'held',?,frozen_json FROM run_snapshots WHERE run_id='run'", one)
	requireOK(t, err)
	if _, err = s.Cleanup(ctx, &plan); err == nil {
		t.Fatal("stale plan accepted")
	}
	if _, err = s.LoadWorkflowVersion(ctx, two); err != nil {
		t.Fatal("partial cleanup")
	}
	plan, err = s.Cleanup(ctx, nil)
	requireOK(t, err)
	if plan.Count != 1 {
		t.Fatal(plan)
	}
	_, err = s.Cleanup(ctx, &plan)
	requireOK(t, err)
	if _, err = s.LoadWorkflowVersion(ctx, two); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
	if _, err = s.LoadRunSnapshot(ctx, "held"); err != nil {
		t.Fatal("snapshot lost", err)
	}
	c, err := s.LoadCheckpoint(ctx, "run")
	requireOK(t, err)
	if len(c.Artifacts) != 1 || c.Artifacts[0] != meta {
		t.Fatal("reference changed")
	}
	b, err := store.Read(c.Artifacts[0])
	requireOK(t, err)
	if string(b) != "x" {
		t.Fatal("referenced artifact changed")
	}
}
