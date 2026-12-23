package workflow

import (
	"errors"
	"strings"
)

func (d Definition) validateCondition(c Condition, index int, steps map[string]int) error {
	switch c.Test {
	case "present", "absent":
		if c.Value != nil {
			return errors.New("present and absent forbid a value")
		}
	case "equals", "not_equals", "contains":
		if c.Value == nil {
			return errors.New("comparison requires a string value")
		}
	default:
		return errors.New("unknown condition test")
	}
	ref, err := parseReference(c.Ref, false)
	if err != nil {
		return errors.New("invalid condition reference")
	}
	switch ref.root {
	case "inputs":
		if _, ok := d.Inputs[ref.name]; !ok {
			return errors.New("unknown condition input")
		}
	case "steps", "previous":
		if !strings.HasSuffix(c.Ref, ".content") {
			return errors.New("condition requires output content")
		}
		if err := d.validateProducer(ref, index, steps); err != nil {
			return err
		}
		if d.Steps[index].Type == Approval && d.Steps[steps[ref.producer]].Type == Agent {
			return errors.New("approval condition cannot reference agent output")
		}
	}
	return nil
}

// ConditionResult contains no resolved or compared values.
type ConditionResult struct {
	Ref   string
	Test  string
	Match bool
}

// EvaluateConditions validates the whole definition before evaluating in order.
// The resolver supplies trustworthy frozen values, returning empty text for a
// missing optional input and an error for missing required or unreadable data.
func (d Definition) EvaluateConditions(stepID string, resolve func(string) (string, error)) (bool, []ConditionResult, error) {
	if err := d.Validate(); err != nil {
		return false, nil, errors.New("invalid workflow definition")
	}
	for _, step := range d.Steps {
		if step.ID == stepID {
			return matchConditions(step.When, resolve)
		}
	}
	return false, nil, errors.New("unknown condition step")
}

// matchConditions expects conditions of a validated definition.
func matchConditions(conditions []Condition, resolve func(string) (string, error)) (bool, []ConditionResult, error) {
	var results []ConditionResult
	for _, c := range conditions {
		if resolve == nil {
			return false, results, errors.New("condition resolver unavailable")
		}
		value, err := resolve(c.Ref)
		if err != nil {
			return false, results, errors.New("condition reference could not be resolved")
		}
		var match bool
		switch c.Test {
		case "present":
			match = strings.TrimSpace(value) != ""
		case "absent":
			match = strings.TrimSpace(value) == ""
		case "equals":
			match = value == *c.Value
		case "not_equals":
			match = value != *c.Value
		case "contains":
			match = strings.Contains(value, *c.Value)
		}
		results = append(results, ConditionResult{Ref: c.Ref, Test: c.Test, Match: match})
		if !match {
			return false, results, nil
		}
	}
	return true, results, nil
}

// ConditionalOutputWarning identifies a text reference that may resolve empty.
type ConditionalOutputWarning struct {
	Consumer string
	Producer string
	Output   string
}

// ConditionalOutputWarnings inspects inline text and optional frozen prompts
// keyed by step ID. It never reads files. An expanded definition reports its
// source, because generated conditions would flag every later round.
func (d Definition) ConditionalOutputWarnings(frozenPrompts map[string][]byte) []ConditionalOutputWarning {
	if d.expanded != nil {
		return d.expanded.source.ConditionalOutputWarnings(frozenPrompts)
	}
	positions := make(map[string]int, len(d.Steps))
	for i, step := range d.Steps {
		positions[step.ID] = i
	}
	var warnings []ConditionalOutputWarning
	for i, step := range d.Steps {
		add := func(expression string) {
			ref, err := parseReference(expression, false)
			if err != nil || ref.root != "steps" || !strings.HasSuffix(expression, ".content") || d.validateProducer(ref, i, positions) != nil || len(d.Steps[positions[ref.producer]].When) == 0 {
				return
			}
			warning := ConditionalOutputWarning{Consumer: step.ID, Producer: ref.producer, Output: ref.name}
			for _, existing := range warnings {
				if existing == warning {
					return
				}
			}
			warnings = append(warnings, warning)
		}
		text := func(source string) {
			for {
				_, rest, found := strings.Cut(source, "{{")
				if !found {
					return
				}
				expression, next, closed := strings.Cut(rest, "}}")
				if !closed {
					return
				}
				add(strings.TrimSpace(expression))
				source = next
			}
		}
		text(step.Prompt)
		if step.PromptFile != "" {
			text(string(frozenPrompts[step.ID]))
		}
		for _, arg := range step.Args {
			text(arg)
		}
		for _, c := range step.When {
			add(c.Ref)
		}
	}
	return warnings
}
