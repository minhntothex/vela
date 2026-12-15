package storage

import (
	"bytes"
	"context"
	"errors"
	"strings"

	"github.com/minhntothex/vela/internal/workflow"
)

type WorkflowVersion struct {
	ID         string
	WorkflowID string
	Definition workflow.Definition
}

// SaveWorkflowVersion inserts an immutable version. An edit uses a fresh ID.
func (s *Store) SaveWorkflowVersion(ctx context.Context, version WorkflowVersion) error {
	if strings.TrimSpace(version.ID) == "" || strings.TrimSpace(version.WorkflowID) == "" {
		return errors.New("workflow and version IDs are required")
	}
	data, err := workflow.Marshal(version.Definition)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx,
		"INSERT INTO workflow_versions (id, workflow_id, definition_yaml) VALUES (?, ?, ?)",
		version.ID, version.WorkflowID, data)
	return err
}

func (s *Store) LoadWorkflowVersion(ctx context.Context, id string) (WorkflowVersion, error) {
	var version WorkflowVersion
	var data []byte
	err := s.db.QueryRowContext(ctx, "SELECT id, workflow_id, definition_yaml FROM workflow_versions WHERE id = ?", id).
		Scan(&version.ID, &version.WorkflowID, &data)
	if err != nil {
		return WorkflowVersion{}, err
	}
	version.Definition, err = workflow.Parse(bytes.NewReader(data))
	if err != nil {
		return WorkflowVersion{}, err
	}
	return version, nil
}
