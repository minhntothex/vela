package workflow

import (
	"bytes"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"unicode/utf8"
)

var (
	ErrUnknownStep     = errors.New("unknown step")
	ErrDisabledStep    = errors.New("disabled step cannot be tested")
	ErrApprovalStep    = errors.New("approval step cannot be tested")
	ErrProtectedStep   = errors.New("approval target cannot be tested")
	ErrDerivedWorkflow = errors.New("workflow is already expanded or derived")
)

// StepReference describes one template reference used by a step, in order of
// first use.
type StepReference struct {
	Expression string
	Root       string // "inputs", "steps", "previous", or "project".
	Name       string
	Producer   string
	Path       bool
	Required   bool
	FinalLine  bool
	Values     []string
}

// SingleStep derives a one-step definition for testing stepID of d.
func SingleStep(d Definition, stepID string) (Definition, error) {
	if d.expanded != nil || d.testSource != nil {
		return Definition{}, ErrDerivedWorkflow
	}
	if err := d.Validate(); err != nil {
		return Definition{}, err
	}
	index := slices.IndexFunc(d.Steps, func(s Step) bool { return s.ID == stepID })
	if index < 0 {
		return Definition{}, ErrUnknownStep
	}
	step := d.Steps[index]
	if step.Disabled {
		return Definition{}, ErrDisabledStep
	}
	if step.Type == Approval {
		return Definition{}, ErrApprovalStep
	}
	for _, other := range d.Steps {
		if other.Type == Approval && other.Target == stepID {
			return Definition{}, ErrProtectedStep
		}
	}
	src := cloneDefinition(d)
	derived := cloneStep(src.Steps[index])
	derived.When = nil
	derived.Retry = nil
	derived.Continue = ""
	out := Definition{
		Version:     src.Version,
		Name:        src.Name,
		Description: src.Description,
		Inputs:      maps.Clone(src.Inputs),
		Steps:       []Step{derived},
		testSource:  &src,
	}
	return out, nil
}

func (d Definition) testSourcePosition(index int) (map[string]int, int, bool) {
	if d.testSource == nil || index < 0 || index >= len(d.Steps) {
		return nil, -1, false
	}
	steps := make(map[string]int, len(d.testSource.Steps))
	for i, step := range d.testSource.Steps {
		steps[step.ID] = i
	}
	srcIndex, ok := steps[d.Steps[index].ID]
	return steps, srcIndex, ok
}

// StepReferences lists the template references used by stepID in source, in
// order of first use and without repeats. For an agent step with prompt_file,
// promptText carries the prompt file contents.
func StepReferences(source Definition, stepID, promptText string) ([]StepReference, error) {
	if _, err := SingleStep(source, stepID); err != nil {
		return nil, err
	}
	positions := make(map[string]int, len(source.Steps))
	for i, step := range source.Steps {
		positions[step.ID] = i
	}
	index := positions[stepID]
	step := source.Steps[index]

	var texts []string
	switch step.Type {
	case Agent:
		if step.PromptFile != "" {
			texts = []string{promptText}
		} else if promptText != "" {
			texts = []string{promptText}
		} else {
			texts = []string{step.Prompt}
		}
	case Command:
		texts = step.Args
	default:
		return nil, ErrApprovalStep
	}

	seen := make(map[string]bool)
	var refs []StepReference
	for _, text := range texts {
		for {
			_, rest, found := strings.Cut(text, "{{")
			if !found {
				break
			}
			raw, next, closed := strings.Cut(rest, "}}")
			if !closed {
				return nil, errors.New("unclosed template reference")
			}
			expr := strings.TrimSpace(raw)
			ref, err := parseReference(expr, false)
			if err != nil {
				return nil, err
			}
			entry := StepReference{
				Expression: expr,
				Root:       ref.root,
				Name:       ref.name,
				Producer:   ref.producer,
				Path:       ref.root == "steps" && strings.HasSuffix(expr, ".path"),
			}
			switch ref.root {
			case "inputs":
				in, ok := source.Inputs[ref.name]
				if !ok {
					return nil, fmt.Errorf("unknown input %q", ref.name)
				}
				entry.Required = in.Required
			case "steps", "previous":
				if err := source.validateProducer(ref, index, positions); err != nil {
					return nil, err
				}
				out := source.Steps[positions[ref.producer]].Outputs[ref.name]
				entry.FinalLine = out.Source == FinalLine
				entry.Values = slices.Clone(out.Values)
			}
			if !seen[expr] {
				seen[expr] = true
				refs = append(refs, entry)
			}
			text = next
		}
	}
	return refs, nil
}

// FreezeTest freezes a single-step test from the Frozen data of the reviewed
// workflow. The given Frozen is never modified.
func FreezeTest(source Definition, frozen Frozen, stepID string, inputs NonsecretInputs, samples map[string]string) (Definition, Frozen, error) {
	derived, err := SingleStep(source, stepID)
	if err != nil {
		return Definition{}, Frozen{}, err
	}
	step := derived.Steps[0]
	var promptText string
	prompts := map[string][]byte{}
	if step.Type == Agent {
		prompt, ok := frozen.Prompts[stepID]
		if !ok {
			return Definition{}, Frozen{}, errors.New("missing frozen prompt")
		}
		promptText = string(prompt)
		prompts[stepID] = bytes.Clone(prompt)
	}
	refs, err := StepReferences(source, stepID, promptText)
	if err != nil {
		return Definition{}, Frozen{}, err
	}

	usedInputs := make(map[string]StepReference)
	usedSamples := make(map[string]StepReference)
	for _, ref := range refs {
		switch ref.Root {
		case "inputs":
			usedInputs[ref.Name] = ref
		case "steps", "previous":
			if ref.Path {
				return Definition{}, Frozen{}, fmt.Errorf("reference %q: consumer has no artifact path access", ref.Expression)
			}
			usedSamples[ref.Expression] = ref
		}
	}

	for _, name := range slices.Sorted(maps.Keys(inputs)) {
		if _, defined := source.Inputs[name]; !defined {
			return Definition{}, Frozen{}, fmt.Errorf("unknown input %q", name)
		}
		if _, used := usedInputs[name]; !used {
			return Definition{}, Frozen{}, fmt.Errorf("unused input %q", name)
		}
		val := inputs[name]
		if !utf8.ValidString(val) || strings.IndexByte(val, 0) >= 0 {
			return Definition{}, Frozen{}, fmt.Errorf("input %q must be UTF-8 text without NUL", name)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(usedInputs)) {
		if usedInputs[name].Required && strings.TrimSpace(inputs[name]) == "" {
			return Definition{}, Frozen{}, fmt.Errorf("required input %q is missing or blank", name)
		}
	}

	for _, expr := range slices.Sorted(maps.Keys(samples)) {
		if _, used := usedSamples[expr]; !used {
			return Definition{}, Frozen{}, fmt.Errorf("unused sample %q", expr)
		}
	}
	clonedSamples := make(map[string]string, len(usedSamples))
	for _, expr := range slices.Sorted(maps.Keys(usedSamples)) {
		val, ok := samples[expr]
		if !ok {
			return Definition{}, Frozen{}, fmt.Errorf("missing sample %q", expr)
		}
		if !utf8.ValidString(val) || strings.IndexByte(val, 0) >= 0 {
			return Definition{}, Frozen{}, fmt.Errorf("sample %q must be UTF-8 text without NUL", expr)
		}
		ref := usedSamples[expr]
		if ref.FinalLine && val != "" && !slices.Contains(ref.Values, val) {
			return Definition{}, Frozen{}, fmt.Errorf("sample %q must be empty or one of its declared values", expr)
		}
		clonedSamples[expr] = val
	}

	outInputs := maps.Clone(inputs)
	if outInputs == nil {
		outInputs = NonsecretInputs{}
	}
	// Build strictly from named fields so unknown fields on Frozen never carry over.
	outFrozen := Frozen{
		Workspace:      frozen.Workspace,
		Inputs:         outInputs,
		Prompts:        prompts,
		UIStart:        frozen.UIStart,
		Managed:        frozen.Managed,
		Context:        maps.Clone(frozen.Context),
		DefaultTimeout: frozen.DefaultTimeout,
		Test: &StepTest{
			Step:    stepID,
			Samples: clonedSamples,
		},
	}
	return derived, outFrozen, nil
}

func restoreTest(d Definition, frozen Frozen) (Definition, error) {
	if frozen.Test == nil || frozen.Test.Step == "" {
		return Definition{}, ErrTestMismatch
	}
	out, err := SingleStep(d, frozen.Test.Step)
	if err != nil {
		return Definition{}, ErrTestMismatch
	}
	var promptText string
	if out.Steps[0].Type == Agent {
		prompt, ok := frozen.Prompts[frozen.Test.Step]
		if !ok {
			return Definition{}, ErrTestMismatch
		}
		promptText = string(prompt)
	}
	refs, err := StepReferences(d, frozen.Test.Step, promptText)
	if err != nil {
		return Definition{}, ErrTestMismatch
	}
	expected := 0
	for _, ref := range refs {
		if ref.Root != "steps" && ref.Root != "previous" {
			continue
		}
		if ref.Path {
			return Definition{}, ErrTestMismatch
		}
		expected++
		val, ok := frozen.Test.Samples[ref.Expression]
		if !ok || !utf8.ValidString(val) || strings.IndexByte(val, 0) >= 0 {
			return Definition{}, ErrTestMismatch
		}
		if ref.FinalLine && val != "" && !slices.Contains(ref.Values, val) {
			return Definition{}, ErrTestMismatch
		}
	}
	if len(frozen.Test.Samples) != expected {
		return Definition{}, ErrTestMismatch
	}
	return out, nil
}

func cloneDefinition(d Definition) Definition {
	out := Definition{
		Version:     d.Version,
		Name:        d.Name,
		Description: d.Description,
		Inputs:      maps.Clone(d.Inputs),
		Steps:       make([]Step, len(d.Steps)),
	}
	for i, s := range d.Steps {
		out.Steps[i] = cloneStep(s)
	}
	if len(d.Loops) > 0 {
		out.Loops = make([]Loop, len(d.Loops))
		for i, l := range d.Loops {
			cp := l
			if l.Until.Equals != nil {
				v := *l.Until.Equals
				cp.Until.Equals = &v
			}
			if l.Until.NotEquals != nil {
				v := *l.Until.NotEquals
				cp.Until.NotEquals = &v
			}
			out.Loops[i] = cp
		}
	}
	return out
}

func cloneStep(s Step) Step {
	out := s
	if s.Retry != nil {
		r := *s.Retry
		out.Retry = &r
	}
	if s.Outputs != nil {
		out.Outputs = make(map[string]Output, len(s.Outputs))
		for k, v := range s.Outputs {
			v.Values = slices.Clone(v.Values)
			out.Outputs[k] = v
		}
	}
	if s.When != nil {
		out.When = make([]Condition, len(s.When))
		for i, c := range s.When {
			if c.Value != nil {
				v := *c.Value
				c.Value = &v
			}
			out.When[i] = c
		}
	}
	out.Args = slices.Clone(s.Args)
	out.AcceptedExitCodes = slices.Clone(s.AcceptedExitCodes)
	out.Evidence = slices.Clone(s.Evidence)
	return out
}
