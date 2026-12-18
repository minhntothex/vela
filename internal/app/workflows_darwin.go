package app

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/minhntothex/vela/internal/workflow"
)

type Workflow struct {
	ID         string              `json:"id"`
	VersionID  string              `json:"versionId"`
	Definition workflow.Definition `json:"definition"`
}
type WorkflowSummary struct {
	ID        string `json:"id"`
	VersionID string `json:"versionId"`
	Name      string `json:"name"`
}

var stepError = regexp.MustCompile(`^step "([a-zA-Z0-9_-]+)":`)

// Avoid echoing invalid YAML, template expressions or arguments in errors.
func (m *Management) ValidateWorkflow(d workflow.Definition) error {
	if !m.public(d) {
		return errInvalid
	}
	if err := d.Validate(); err != nil {
		if matches := stepError.FindStringSubmatch(err.Error()); matches != nil {
			return fmt.Errorf("step %s: check its configuration and references to earlier enabled steps", matches[1])
		}
		return errors.New("check workflow name, version, inputs and unique step IDs")
	}
	for _, step := range d.Steps {
		// Wails transfers durations as integer nanoseconds through JS numbers.
		if step.Timeout > 1<<53-1 || step.Retry != nil && step.Retry.MaxAttempts > 1<<53-1 {
			return errInvalid
		}
		for _, code := range step.AcceptedExitCodes {
			if code < 0 || code > 255 {
				return errInvalid
			}
		}
	}
	return nil
}

func (m *Management) SaveWorkflow(ctx context.Context, w Workflow) (Workflow, error) {
	if err := m.ValidateWorkflow(w.Definition); err != nil {
		return Workflow{}, err
	}
	v, err := m.db.PutWorkflow(ctx, w.ID, w.VersionID, w.Definition)
	return result(m, Workflow{ID: v.WorkflowID, VersionID: v.ID, Definition: v.Definition}, err)
}

func (m *Management) ImportWorkflow(ctx context.Context, source string) (Workflow, error) {
	if len(source) > 8<<20 || !utf8.ValidString(source) {
		return Workflow{}, errInvalid
	}
	d, err := workflow.Parse(strings.NewReader(source))
	if err != nil {
		return Workflow{}, errors.New("invalid V1 workflow YAML")
	}
	return m.SaveWorkflow(ctx, Workflow{Definition: d})
}

func (m *Management) GetWorkflow(ctx context.Context, id string) (Workflow, error) {
	v, err := m.db.CurrentWorkflow(ctx, id)
	return result(m, Workflow{ID: v.WorkflowID, VersionID: v.ID, Definition: v.Definition}, err)
}

func (m *Management) ExportWorkflow(ctx context.Context, id string) (string, error) {
	w, err := m.GetWorkflow(ctx, id)
	if err != nil {
		return "", err
	}
	data, err := workflow.Marshal(w.Definition)
	return result(m, string(data), err)
}

func (m *Management) DuplicateWorkflow(ctx context.Context, id, name string) (Workflow, error) {
	w, err := m.GetWorkflow(ctx, id)
	if err != nil {
		return Workflow{}, err
	}
	w.Definition.Name = name
	return m.SaveWorkflow(ctx, Workflow{Definition: w.Definition})
}

func (m *Management) RemoveWorkflow(ctx context.Context, id, versionID string) error {
	return stored(m.db.RemoveWorkflow(ctx, id, versionID))
}

func (m *Management) ListWorkflows(ctx context.Context) ([]WorkflowSummary, error) {
	ids, err := m.db.WorkflowHeads(ctx)
	if err != nil {
		return nil, errStore
	}
	list := make([]WorkflowSummary, 0, len(ids))
	for _, id := range ids {
		v, err := m.db.LoadWorkflowVersion(ctx, id)
		if err != nil {
			return nil, errStore
		}
		list = append(list, WorkflowSummary{ID: v.WorkflowID, VersionID: v.ID, Name: v.Definition.Name})
	}
	return result(m, list, nil)
}
