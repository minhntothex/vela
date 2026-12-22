package app

import (
	"context"

	"github.com/minhntothex/vela/internal/workflow"
)

// PromptReferences returns insertable templates for a zero-based step index.
func (m *Management) PromptReferences(ctx context.Context, d workflow.Definition, index int) ([]string, error) {
	files, err := m.referenceContext(ctx)
	if err != nil {
		return nil, err
	}
	return result(m, d.PromptReferences(index, files), nil)
}

// ConditionReferences returns bare choices for a zero-based step index.
func (m *Management) ConditionReferences(ctx context.Context, d workflow.Definition, index int) ([]string, error) {
	files, err := m.referenceContext(ctx)
	if err != nil {
		return nil, err
	}
	return result(m, d.ConditionReferences(index, files), nil)
}

func (m *Management) referenceContext(ctx context.Context) (map[string]string, error) {
	id, err := m.ActiveProject(ctx)
	if err != nil {
		return nil, err
	}
	var files map[string]string
	if id != "" {
		project, err := m.db.Project(ctx, id)
		if err != nil {
			return nil, errStore
		}
		files = project.ContextFiles
	}
	return files, nil
}
