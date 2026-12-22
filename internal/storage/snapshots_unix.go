//go:build unix

package storage

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"

	"github.com/minhntothex/vela/internal/workflow"
)

type RunSnapshot struct {
	RunID    string
	FromStep string `json:",omitempty"`
	Feedback string `json:",omitempty"`
	Version  WorkflowVersion
	Frozen   workflow.Frozen
}

// CreateRunSnapshot captures inputs and prompts from a stored version and
// inserts them together. Reusing a run ID cannot overwrite a snapshot.
func (s *Store) CreateRunSnapshot(ctx context.Context, runID, versionID, workspace string, inputs workflow.NonsecretInputs) (RunSnapshot, error) {
	if strings.TrimSpace(runID) == "" || strings.TrimSpace(versionID) == "" {
		return RunSnapshot{}, errors.New("run and version IDs are required")
	}
	// Editor versions must enter through the project-scoped review path.
	var managed bool
	if err := s.db.QueryRowContext(ctx, "SELECT managed FROM workflow_versions WHERE id=?", versionID).Scan(&managed); err != nil {
		return RunSnapshot{}, err
	}
	if managed {
		return RunSnapshot{}, errors.New("workflow requires project review")
	}
	version, err := s.LoadWorkflowVersion(ctx, versionID)
	if err != nil {
		return RunSnapshot{}, err
	}
	frozen, err := workflow.Freeze(version.Definition, workspace, inputs)
	if err != nil {
		return RunSnapshot{}, err
	}
	data, err := json.Marshal(frozen)
	if err != nil {
		return RunSnapshot{}, err
	}
	_, err = s.db.ExecContext(ctx,
		"INSERT INTO run_snapshots (run_id, workflow_version_id, frozen_json) VALUES (?, ?, ?)",
		runID, version.ID, data)
	if err != nil {
		return RunSnapshot{}, err
	}
	return RunSnapshot{RunID: runID, Version: version, Frozen: frozen}, nil
}

// LoadRunSnapshot reads the frozen data without accessing the workspace.
func (s *Store) LoadRunSnapshot(ctx context.Context, runID string) (RunSnapshot, error) {
	run, err := loadRunSteps(ctx, s.db, runID)
	return run.RunSnapshot, err
}

// runSteps is a run's snapshot and the digest that binds its condition
// decisions to its steps.
type runSteps struct {
	RunSnapshot
	digest [32]byte
}

// loadRunSteps is the only reader of a run's steps. A run with loops gets the
// rounds it was frozen with, not the steps of its reviewed definition.
func loadRunSteps(ctx context.Context, q interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, runID string) (runSteps, error) {
	var run runSteps
	var definition, frozen []byte
	err := q.QueryRowContext(ctx, `
		SELECT r.run_id, v.id, v.workflow_id, v.definition_yaml, r.frozen_json,r.from_step,r.feedback
		FROM run_snapshots AS r JOIN workflow_versions AS v ON v.id = r.workflow_version_id
		WHERE r.run_id = ?`, runID).
		Scan(&run.RunID, &run.Version.ID, &run.Version.WorkflowID, &definition, &frozen, &run.FromStep, &run.Feedback)
	if err != nil {
		return runSteps{}, err
	}
	reviewed, err := workflow.Parse(bytes.NewReader(definition))
	if err != nil {
		return runSteps{}, err
	}
	if err := json.Unmarshal(frozen, &run.Frozen); err != nil {
		return runSteps{}, err
	}
	run.Version.Definition, err = workflow.Restore(reviewed, run.Frozen.Expansion)
	if err != nil {
		return runSteps{}, err
	}
	run.digest = sha256.Sum256(definition)
	if run.Frozen.Expansion != nil {
		data, err := json.Marshal(run.Frozen.Expansion)
		if err != nil {
			return runSteps{}, err
		}
		run.digest = sha256.Sum256(append(run.digest[:], data...))
	}
	return run, nil
}
