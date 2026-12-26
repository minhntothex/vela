package workflow

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"slices"
	"strings"
	"unicode/utf8"
)

// Validate checks the definition without resolving values, opening workspace
// files or consulting providers.
func (d Definition) Validate() error {
	if d.Version != 1 {
		return fmt.Errorf("unsupported workflow version %d", d.Version)
	}
	if strings.TrimSpace(d.Name) == "" || len(d.Steps) == 0 {
		return errors.New("workflow requires a name and at least one step")
	}
	if utf8.RuneCountInString(d.Description) > MaxDescriptionRunes {
		return errors.New("workflow description is too long")
	}
	for _, name := range slices.Sorted(maps.Keys(d.Inputs)) {
		if !identifier.MatchString(name) {
			return fmt.Errorf("invalid input name %q", name)
		}
		if d.Inputs[name].Type != "string" {
			return fmt.Errorf("input %q requires type string", name)
		}
	}

	steps := make(map[string]int, len(d.Steps))
	for i, step := range d.Steps {
		if !identifier.MatchString(step.ID) {
			return fmt.Errorf("step %d has invalid ID %q", i+1, step.ID)
		}
		if _, exists := steps[step.ID]; exists {
			return fmt.Errorf("duplicate step ID %q", step.ID)
		}
		steps[step.ID] = i
	}
	if err := d.validateLoops(steps); err != nil {
		return err
	}
	for i, step := range d.Steps {
		if err := d.validateStep(step, i, steps); err != nil {
			return fmt.Errorf("step %q: %w", step.ID, err)
		}
	}
	return nil
}

func (d Definition) validateLoops(steps map[string]int) error {
	// An expanded definition keeps its loops, which Expand has checked.
	if len(d.Loops) == 0 || d.expanded != nil {
		return nil
	}
	occupied := make([]bool, len(d.Steps))
	ids := map[string]bool{}
	total := len(d.Steps)
	for _, loop := range d.Loops {
		if !identifier.MatchString(loop.ID) || ids[loop.ID] {
			return errors.New("loop IDs must be valid and unique")
		}
		ids[loop.ID] = true
		first, okFirst := steps[loop.First]
		last, okLast := steps[loop.Last]
		if !okFirst || !okLast || first > last {
			return errors.New("loop requires ordered existing first and last steps")
		}
		if loop.MaxRounds < 2 || loop.MaxRounds > 10 {
			return errors.New("loop rounds must be between 2 and 10")
		}
		if d.Steps[first].Disabled || d.Steps[last].Disabled {
			return errors.New("loop endpoints must be enabled")
		}
		for i := first; i <= last; i++ {
			if occupied[i] {
				return errors.New("loops cannot overlap")
			}
			occupied[i] = true
			if d.Steps[i].Type == Approval {
				return errors.New("loop cannot contain an approval")
			}
			if d.Steps[i].Timeout <= 0 {
				return errors.New("loop steps require a positive timeout")
			}
		}
		verdict, ok := d.Steps[last].Outputs[loop.Until.Output]
		if (loop.Until.Equals == nil) == (loop.Until.NotEquals == nil) {
			return errors.New("loop requires exactly one stop comparison")
		}
		value := loop.Until.Equals
		if value == nil {
			value = loop.Until.NotEquals
		}
		if !ok || verdict.Source != FinalLine || !verdict.Required || len(d.Steps[last].When) != 0 || !slices.Contains(verdict.Values, *value) {
			return errors.New("loop requires an unconditional required final_line verdict with a listed value")
		}
		// With distinct values, one then ends the loop and another repeats it.
		if len(verdict.Values) < 2 {
			return errors.New("loop verdict requires at least two values")
		}
		for _, step := range d.Steps {
			if step.Type != Approval {
				continue
			}
			if target, ok := steps[step.Target]; ok && target >= first && target <= last {
				return errors.New("approval cannot target a loop step")
			}
		}
		total += (last-first+1)*(loop.MaxRounds-1) + 1
		if total > 100 {
			return errors.New("expanded workflow cannot exceed 100 steps")
		}
		generated := []string{limitID(loop.ID)}
		for round := 2; round <= loop.MaxRounds; round++ {
			for i := first; i <= last; i++ {
				generated = append(generated, roundID(d.Steps[i].ID, round))
			}
		}
		if slices.ContainsFunc(generated, func(id string) bool { _, used := steps[id]; return used }) {
			return errors.New("generated loop ID is already used by a step")
		}
	}
	return nil
}

func (d Definition) validateStep(step Step, index int, steps map[string]int) error {
	if step.When != nil && len(step.When) == 0 {
		return errors.New("when requires a nonempty sequence")
	}
	for i, condition := range step.When {
		if err := d.validateCondition(condition, index, steps); err != nil {
			return fmt.Errorf("condition %d: %w", i+1, err)
		}
	}
	if step.Type == loopLimit && d.expanded != nil {
		return nil
	}
	agentFields := step.Agent != "" || step.Profile != "" || step.Continue != "" || step.Questions || step.Prompt != "" || step.PromptFile != ""
	commandFields := step.Executable != "" || len(step.Args) != 0 || len(step.AcceptedExitCodes) != 0
	approvalFields := step.Action != "" || step.Target != "" || step.Reason != "" || len(step.Evidence) != 0

	if step.Timeout < 0 || step.Retry != nil && step.Retry.MaxAttempts < 1 {
		return errors.New("timeout cannot be negative and max_attempts must be positive")
	}
	switch step.Type {
	case Agent:
		if commandFields || approvalFields {
			return errors.New("agent step cannot declare command or approval fields")
		}
		if step.Agent != "codex" && step.Agent != "claude" && step.Agent != "agy" {
			return fmt.Errorf("unknown agent %q", step.Agent)
		}
		if step.PromptFile != "" {
			if step.Prompt != "" || !relativeFile(step.PromptFile) {
				return errors.New("prompt_file must be a relative file path and cannot accompany prompt")
			}
		} else if strings.TrimSpace(step.Prompt) == "" {
			return errors.New("agent requires prompt or prompt_file")
		}
		if err := d.validateText(step.Prompt, index, steps); err != nil {
			return fmt.Errorf("prompt: %w", err)
		}
		if step.Continue != "" {
			if err := d.validateContinue(step, index, steps); err != nil {
				return err
			}
		}
	case Command:
		if agentFields || approvalFields {
			return errors.New("command step cannot declare agent or approval fields")
		}
		if strings.TrimSpace(step.Executable) == "" {
			return errors.New("command requires an executable")
		}
		for i, arg := range step.Args {
			if err := d.validateText(arg, index, steps); err != nil {
				return fmt.Errorf("argument %d: %w", i+1, err)
			}
		}
	case Approval:
		if agentFields || commandFields || len(step.Outputs) != 0 || step.Retry != nil || step.Timeout != 0 {
			return errors.New("approval cannot declare execution settings or outputs")
		}
		return d.validateApproval(step, index, steps)
	default:
		return fmt.Errorf("unknown step type %q", step.Type)
	}
	return validateOutputs(step)
}

func (d Definition) validateApproval(step Step, index int, steps map[string]int) error {
	if strings.TrimSpace(step.Action) == "" {
		return errors.New("approval requires an action")
	}
	target, exists := steps[step.Target]
	if !exists || target <= index {
		return fmt.Errorf("approval target %q must identify a later step", step.Target)
	}
	protected := d.Steps[target]
	if protected.Disabled || (protected.Type != Agent && protected.Type != Command) {
		return fmt.Errorf("approval target %q must be an enabled agent or command", step.Target)
	}
	if step.Disabled {
		return errors.New("approval cannot be disabled while its target is enabled")
	}
	for i, expression := range step.Evidence {
		ref, err := parseReference(strings.TrimSpace(expression), true)
		if err == nil {
			err = d.validateProducer(ref, index, steps)
		}
		if err != nil {
			return fmt.Errorf("evidence %d: %w", i+1, err)
		}
	}
	return nil
}

func validateOutputs(step Step) error {
	files := make(map[string]bool, len(step.Outputs))
	for _, name := range slices.Sorted(maps.Keys(step.Outputs)) {
		out := step.Outputs[name]
		if !identifier.MatchString(name) {
			return fmt.Errorf("invalid output name %q", name)
		}
		if !relativeFile(out.Filename) || files[out.Filename] {
			return fmt.Errorf("output %q requires a unique relative filename", name)
		}
		files[out.Filename] = true
		switch out.Source {
		case FinalLine:
			if step.Type != Agent && step.Type != Command {
				return errors.New("final_line requires an agent or command")
			}
			if len(out.Values) == 0 {
				return errors.New("final_line requires values")
			}
			seen := map[string]bool{}
			for _, value := range out.Values {
				if value == "" || strings.TrimSpace(value) != value || strings.ContainsAny(value, "\r\n") {
					return errors.New("final_line values must be nonblank single lines without surrounding whitespace")
				}
				if seen[value] {
					return errors.New("final_line values must be unique")
				}
				seen[value] = true
			}
		case FinalResponse:
			if step.Type != Agent {
				return fmt.Errorf("output %q requires an agent for final_response", name)
			}
		case Stdout:
			if step.Type != Command {
				return fmt.Errorf("output %q requires a command for stdout", name)
			}
		case File:
			if !relativeFile(out.Path) {
				return fmt.Errorf("output %q requires a relative workspace path", name)
			}
		default:
			return fmt.Errorf("output %q has unknown source %q", name, out.Source)
		}
		if out.Source != FinalLine && len(out.Values) != 0 {
			return errors.New("values require final_line output")
		}
		if out.Source != File && out.Path != "" {
			return fmt.Errorf("output %q may specify path only for source file", name)
		}
	}
	return nil
}

func relativeFile(path string) bool {
	return path != "." && fs.ValidPath(path) && !strings.ContainsAny(path, "\\:\x00")
}

func (d Definition) validateContinue(step Step, index int, steps map[string]int) error {
	if d.expanded != nil {
		// Expand has already validated the source definition.
		return nil
	}
	targetIdx, exists := steps[step.Continue]
	if !exists {
		return fmt.Errorf("continue step %q does not exist", step.Continue)
	}
	target := d.Steps[targetIdx]
	if target.Disabled {
		return fmt.Errorf("continue step %q is disabled", step.Continue)
	}
	if target.Type != Agent {
		return fmt.Errorf("continue step %q must be an agent step", step.Continue)
	}
	if target.Agent != step.Agent {
		return fmt.Errorf("continue step %q must use the same agent", step.Continue)
	}
	if targetIdx == index {
		for _, loop := range d.Loops {
			first, okFirst := steps[loop.First]
			last, okLast := steps[loop.Last]
			if okFirst && okLast && index >= first && index <= last {
				return nil
			}
		}
		return fmt.Errorf("continue step %q may name itself only inside a loop", step.Continue)
	}
	if targetIdx > index {
		return fmt.Errorf("continue step %q must precede this step", step.Continue)
	}
	return nil
}
