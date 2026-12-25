package app

import (
	"context"
	"database/sql"
	"errors"

	"github.com/minhntothex/vela/internal/workflow"
)

// PromptReferences returns insertable templates for a zero-based step index.
// Context references come from the project that workflowID last ran in.
func (m *Management) PromptReferences(ctx context.Context, d workflow.Definition, index int, workflowID string) ([]string, error) {
	files, err := m.referenceContext(ctx, workflowID)
	if err != nil {
		return nil, err
	}
	return result(m, d.PromptReferences(index, files), nil)
}

// ConditionReferences returns bare choices for a zero-based step index.
// Context choices come from the project that workflowID last ran in.
func (m *Management) ConditionReferences(ctx context.Context, d workflow.Definition, index int, workflowID string) ([]string, error) {
	files, err := m.referenceContext(ctx, workflowID)
	if err != nil {
		return nil, err
	}
	return result(m, d.ConditionReferences(index, files), nil)
}

// A workflow that is new, has not run, or last ran in a removed project offers
// no context.
func (m *Management) referenceContext(ctx context.Context, workflowID string) (map[string]string, error) {
	project, err := m.db.LastRunProject(ctx, workflowID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, errStore
	}
	return project.ContextFiles, nil
}
