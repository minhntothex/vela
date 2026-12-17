package engine

import (
	"errors"
	"strings"

	"github.com/minhntothex/vela/internal/artifacts"
	"github.com/minhntothex/vela/internal/executor"
	"github.com/minhntothex/vela/internal/workflow"
)

// AcceptedOutputs comes from the run's committed successful attempt for a
// producer step. Keep AttemptID independent of the artifact metadata.
type AcceptedOutputs struct {
	AttemptID string
	Outputs   map[string]artifacts.Metadata
}

type StepResolver struct {
	sources      map[string]executor.AttemptKey
	RunID        string
	ContextFiles map[string]string
	Accepted     map[string]AcceptedOutputs // Indexed by producer step ID.
	Artifacts    *artifacts.Store
	AllowPath    func(stepID, path string) bool
}

// Resolve prepares a step from its run snapshot and accepted producer outputs.
func (r StepResolver) Resolve(d workflow.Definition, frozen workflow.Frozen, stepID string) (workflow.ResolvedStep, error) {
	if strings.TrimSpace(r.RunID) == "" {
		return workflow.ResolvedStep{}, errors.New("missing run identity")
	}
	return workflow.ResolveStep(d, frozen, stepID, workflow.ResolveOptions{
		ContextFiles: r.ContextFiles,
		ReadOutput:   r.readOutput,
		AllowPath:    r.AllowPath,
	})
}

func (r StepResolver) readOutput(ref workflow.OutputReference) (string, error) {
	accepted, ok := r.Accepted[ref.StepID]
	if !ok || strings.TrimSpace(accepted.AttemptID) == "" || r.Artifacts == nil {
		return "", errors.New("missing accepted attempt")
	}
	meta, ok := accepted.Outputs[ref.Name]
	expected := executor.AttemptKey{RunID: r.RunID, StepID: ref.StepID, AttemptID: accepted.AttemptID}
	if source, linked := r.sources[ref.StepID]; linked {
		expected.RunID = source.RunID
	}
	if !ok || meta.Key != expected || meta.Name != ref.Name ||
		meta.Source != ref.Output.Source || meta.Filename != ref.Output.Filename {
		return "", errors.New("output metadata does not match the accepted attempt and declaration")
	}
	if ref.Path {
		return r.Artifacts.Path(meta)
	}
	data, err := r.Artifacts.Read(meta)
	if err != nil {
		return "", err
	}
	return string(data), nil
}
