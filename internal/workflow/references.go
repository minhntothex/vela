package workflow

import (
	"fmt"
	"regexp"
	"strings"
)

var identifier = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_-]*$`)

type reference struct {
	root, name, producer string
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
	if len(parts) >= 4 && parts[0] == "steps" && parts[2] == "outputs" {
		ref := reference{root: "steps", producer: parts[1], name: parts[3]}
		if evidence && len(parts) == 4 {
			return ref, nil
		}
		if !evidence && len(parts) == 5 && (parts[4] == "content" || parts[4] == "path") {
			return ref, nil
		}
	}
	return reference{}, fmt.Errorf("malformed reference %q", expression)
}

func (d Definition) validateText(text string, index int, steps map[string]int) error {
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
		case "steps":
			if err := d.validateProducer(ref, index, steps); err != nil {
				return err
			}
		}
		// Names under project.context are resolved against the project later.
		text = next
	}
}

func (d Definition) validateProducer(ref reference, consumer int, steps map[string]int) error {
	index, exists := steps[ref.producer]
	switch {
	case !exists:
		return fmt.Errorf("unknown producer %q", ref.producer)
	case index >= consumer:
		return fmt.Errorf("producer %q must precede its consumer", ref.producer)
	case d.Steps[index].Disabled:
		return fmt.Errorf("producer %q is disabled", ref.producer)
	}
	if _, exists := d.Steps[index].Outputs[ref.name]; !exists {
		return fmt.Errorf("unknown output %q on producer %q", ref.name, ref.producer)
	}
	return nil
}
