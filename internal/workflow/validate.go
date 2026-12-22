package workflow

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"slices"
	"strings"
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
	for i, step := range d.Steps {
		if err := d.validateStep(step, i, steps); err != nil {
			return fmt.Errorf("step %q: %w", step.ID, err)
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
	agentFields := step.Agent != "" || step.Profile != "" || step.Prompt != "" || step.PromptFile != ""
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
		if step.Agent != "codex" && step.Agent != "claude" {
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
		if out.Source != File && out.Path != "" {
			return fmt.Errorf("output %q may specify path only for source file", name)
		}
	}
	return nil
}

func relativeFile(path string) bool {
	return path != "." && fs.ValidPath(path) && !strings.ContainsAny(path, "\\:\x00")
}
