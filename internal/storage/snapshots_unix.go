//go:build unix

package storage

import (
	"bytes"
	"context"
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
	var snapshot RunSnapshot
	var definition, frozen []byte
	err := s.db.QueryRowContext(ctx, `
		SELECT r.run_id, v.id, v.workflow_id, v.definition_yaml, r.frozen_json,r.from_step,r.feedback
		FROM run_snapshots AS r JOIN workflow_versions AS v ON v.id = r.workflow_version_id
		WHERE r.run_id = ?`, runID).
		Scan(&snapshot.RunID, &snapshot.Version.ID, &snapshot.Version.WorkflowID, &definition, &frozen, &snapshot.FromStep, &snapshot.Feedback)
	if err != nil {
		return RunSnapshot{}, err
	}
	snapshot.Version.Definition, err = workflow.Parse(bytes.NewReader(definition))
	if err != nil {
		return RunSnapshot{}, err
	}
	if err := json.Unmarshal(frozen, &snapshot.Frozen); err != nil {
		return RunSnapshot{}, err
	}
	return snapshot, nil
}
