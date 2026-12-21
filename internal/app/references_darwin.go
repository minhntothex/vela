package app

import (
	"context"

	"github.com/minhntothex/vela/internal/workflow"
)

// PromptReferences returns insertable templates for a zero-based step index.
func (m *Management) PromptReferences(ctx context.Context, d workflow.Definition, index int) ([]string, error) {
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
	return result(m, d.PromptReferences(index, files), nil)
}
