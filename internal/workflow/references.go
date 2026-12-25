package workflow

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
)

var identifier = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_-]*$`)

type reference struct {
	root, name, producer string
}

// PromptReferences works on incomplete drafts without reading or resolving files.
func (d Definition) PromptReferences(index int, contextFiles map[string]string) []string {
	if index < 0 || index >= len(d.Steps) || d.Steps[index].Type != Agent {
		return []string{}
	}
	refs := d.ConditionReferences(index, contextFiles)
	for i := range refs {
		refs[i] = "{{ " + refs[i] + " }}"
	}
	return refs
}

// ConditionReferences returns bare references for incomplete drafts.
func (d Definition) ConditionReferences(index int, contextFiles map[string]string) []string {
	refs := []string{}
	if index < 0 || index >= len(d.Steps) {
		return refs
	}
	positions := make(map[string]int, len(d.Steps))
	for i, step := range d.Steps {
		if _, duplicate := positions[step.ID]; duplicate {
			return refs
		}
		positions[step.ID] = i
	}
	add := func(expression string) {
		ref, err := parseReference(expression, false)
		if err != nil || (ref.root == "steps" || ref.root == "previous") && d.validateProducer(ref, index, positions) != nil {
			return
		}
		refs = append(refs, expression)
	}
	for _, name := range slices.Sorted(maps.Keys(d.Inputs)) {
		add("inputs." + name)
	}
	for _, step := range d.Steps[:index] {
		if step.Type != Agent && step.Type != Command {
			continue
		}
		if d.Steps[index].Type == Approval && step.Type == Agent {
			continue
		}
		for _, name := range slices.Sorted(maps.Keys(step.Outputs)) {
			// Desktop preview and execution supply no AllowPath policy.
			add("steps." + step.ID + ".outputs." + name + ".content")
		}
	}
	if d.Steps[index].Type != Approval {
		for _, step := range d.Steps {
			if step.Type != Agent && step.Type != Command {
				continue
			}
			for _, name := range slices.Sorted(maps.Keys(step.Outputs)) {
				add("previous." + step.ID + ".outputs." + name + ".content")
			}
		}
	}
	for _, name := range slices.Sorted(maps.Keys(contextFiles)) {
		add("project.context." + name)
	}
	return refs
}

// parseReference checks a bare expression. Evidence uses an output reference
// without a field. Text references must select content or path.
func parseReference(expression string, evidence bool) (reference, error) {
	parts := strings.Split(expression, ".")
	for _, part := range parts {
		if !identifier.MatchString(part) {
			return reference{}, fmt.Errorf("malformed reference %q", expression)
		}
	}
	if !evidence {
		switch {
		case len(parts) == 2 && parts[0] == "inputs":
			return reference{root: "inputs", name: parts[1]}, nil
		case len(parts) == 3 && parts[0] == "project" && parts[1] == "context":
			return reference{root: "project", name: parts[2]}, nil
		}
	}
	if len(parts) >= 4 && (parts[0] == "steps" || parts[0] == "previous") && parts[2] == "outputs" {
		ref := reference{root: parts[0], producer: parts[1], name: parts[3]}
		if evidence && parts[0] == "steps" && len(parts) == 4 {
			return ref, nil
		}
		if !evidence && len(parts) == 5 && (parts[4] == "content" || parts[0] == "steps" && parts[4] == "path") {
			return ref, nil
		}
	}
	return reference{}, fmt.Errorf("malformed reference %q", expression)
}

func (d Definition) validateText(text string, index int, steps map[string]int) error {
	if d.testSource != nil {
		srcSteps, srcIndex, ok := d.testSourcePosition(index)
		if !ok {
			return errProducer
		}
		return d.testSource.validateText(text, srcIndex, srcSteps)
	}
	for {
		_, rest, found := strings.Cut(text, "{{")
		if !found {
			return nil
		}
		expression, next, closed := strings.Cut(rest, "}}")
		if !closed {
			return fmt.Errorf("unclosed template reference after %q", expression)
		}
		ref, err := parseReference(strings.TrimSpace(expression), false)
		if err != nil {
			return err
		}
		switch ref.root {
		case "inputs":
			if _, ok := d.Inputs[ref.name]; !ok {
				return fmt.Errorf("unknown input %q", ref.name)
			}
		case "steps", "previous":
			if err := d.validateProducer(ref, index, steps); err != nil {
				return err
			}
		}
		// Names under project.context are resolved against the project later.
		text = next
	}
}

func (d Definition) validateProducer(ref reference, consumer int, steps map[string]int) error {
	if d.testSource != nil {
		srcSteps, srcConsumer, ok := d.testSourcePosition(consumer)
		if !ok {
			return errProducer
		}
		return d.testSource.validateProducer(ref, srcConsumer, srcSteps)
	}
	if d.expanded != nil {
		// Check every round that could be read, so that skipping one copy by
		// hand is refused when a later reference might land on it.
		ids, err := d.expanded.reads(d.Steps[consumer].ID, ref.producer, ref.root == "previous")
		for _, id := range ids {
			if err == nil {
				err = d.validateEarlier(id, ref.name, consumer, steps)
			}
		}
		return err
	}
	index, exists := steps[ref.producer]
	if ref.root == "previous" {
		if !exists {
			return fmt.Errorf("invalid previous reference")
		}
		for _, loop := range d.Loops {
			first, a := steps[loop.First]
			last, b := steps[loop.Last]
			if a && b && consumer >= first && consumer <= last && index >= first && index <= last {
				if d.Steps[index].Disabled {
					return fmt.Errorf("producer %q is disabled", ref.producer)
				}
				if output, ok := d.Steps[index].Outputs[ref.name]; ok && output.Required {
					return nil
				}
				return fmt.Errorf("loop references require declared required output")
			}
		}
		return fmt.Errorf("previous reference requires the same loop")
	}
	if err := d.validateEarlier(ref.producer, ref.name, consumer, steps); err != nil {
		return err
	}
	for _, loop := range d.Loops {
		first, a := steps[loop.First]
		last, b := steps[loop.Last]
		if a && b && consumer >= first && consumer <= last && index >= first && index <= last && !d.Steps[index].Outputs[ref.name].Required {
			return fmt.Errorf("loop references require declared required output")
		}
	}
	return nil
}

// validateEarlier checks that an enabled step before the consumer declares the output.
func (d Definition) validateEarlier(producer, output string, consumer int, steps map[string]int) error {
	index, exists := steps[producer]
	switch {
	case !exists:
		return fmt.Errorf("unknown producer %q", producer)
	case index >= consumer:
		return fmt.Errorf("producer %q must precede its consumer", producer)
	case d.Steps[index].Disabled:
		return fmt.Errorf("producer %q is disabled", producer)
	}
	if _, exists := d.Steps[index].Outputs[output]; !exists {
		return fmt.Errorf("unknown output %q on producer %q", output, producer)
	}
	return nil
}
