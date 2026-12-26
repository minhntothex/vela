package app

import (
	"errors"
	"maps"
	"slices"

	"github.com/minhntothex/vela/internal/adapters"
	"github.com/minhntothex/vela/internal/engine"
	"github.com/minhntothex/vela/internal/storage"
	"github.com/minhntothex/vela/internal/workflow"
)

// ModelChoice replaces both the model and the effort of a profile for one run.
// An empty value is the CLI default.
type ModelChoice struct {
	Model  string `json:"model"`
	Effort string `json:"effort"`
}

var (
	errChoiceStep = errors.New("A model or effort choice must name an enabled agent step.")
	errKeptChoice = errors.New("A model or effort chosen for the earlier run no longer fits its step. Start from the run dialog.")
)

// checkChoices refuses a choice for anything but an enabled agent step, named
// by its source ID, and values that the profile form would refuse.
func (m *Management) checkChoices(d workflow.Definition, choices map[string]ModelChoice) error {
	if !m.public(choices) {
		return errInvalid
	}
	agents := make(map[string]string)
	for _, s := range d.Steps {
		if s.Type == workflow.Agent && !s.Disabled {
			agents[d.SourceID(s.ID)] = s.Agent
		}
	}
	for _, id := range slices.Sorted(maps.Keys(choices)) {
		agent, ok := agents[id]
		if !ok {
			return errChoiceStep
		}
		if err := adapters.ValidateOptions(agent, choices[id].Model, choices[id].Effort); err != nil {
			return err
		}
	}
	return nil
}

// keptChoice returns the choice that a rerun or a run again takes from the
// earlier run for a step, or nil when that run chose nothing for it. A choice
// that no longer fits the step is refused, not replaced.
func keptChoice(s workflow.Step, source string, earlierRun map[string]workflow.AgentRecord) (*ModelChoice, error) {
	record := earlierRun[source]
	if !record.Chosen {
		return nil, nil
	}
	if record.Agent != s.Agent || adapters.ValidateOptions(s.Agent, record.Model, record.Effort) != nil {
		return nil, errKeptChoice
	}
	return &ModelChoice{record.Model, record.Effort}, nil
}

// chooseModel puts the model and effort chosen for this run on the profile and
// reports whether the step has such a choice.
func chooseModel(p *storage.Profile, s workflow.Step, source string, requested map[string]ModelChoice, prior earlier) (bool, error) {
	// A continued run already has its recorded values on the profile.
	if prior.records != nil {
		return prior.records[source].Chosen, nil
	}
	kept, err := keptChoice(s, source, prior.chosen)
	if err != nil {
		return false, err
	}
	if kept != nil {
		p.Model, p.Effort = kept.Model, kept.Effort
		return true, nil
	}
	c, ok := requested[source]
	if !ok || c.Model == p.Model && c.Effort == p.Effort {
		return false, nil
	}
	p.Model, p.Effort = c.Model, c.Effort
	return true, nil
}

// keptChoices lists the choices that a rerun or a run again keeps for the steps
// it will run, so the control preview shows them.
func keptChoices(d workflow.Definition, frozen workflow.Frozen, prior earlier) (map[string]ModelChoice, error) {
	outlooks := forecast(d, frozen, prior).outlooks
	var kept map[string]ModelChoice
	for i, s := range d.Steps {
		if s.Type != workflow.Agent || s.Disabled || outlooks[i] == engine.WillSkip {
			continue
		}
		source := d.SourceID(s.ID)
		choice, err := keptChoice(s, source, prior.chosen)
		if err != nil {
			return nil, err
		}
		if choice != nil && i >= prior.from {
			if kept == nil {
				kept = make(map[string]ModelChoice)
			}
			kept[source] = *choice
		}
	}
	return kept, nil
}
