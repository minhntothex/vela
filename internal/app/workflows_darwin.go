package app

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/minhntothex/vela/internal/storage"
	"github.com/minhntothex/vela/internal/workflow"
)

type Workflow struct {
	ID         string              `json:"id"`
	VersionID  string              `json:"versionId"`
	Definition workflow.Definition `json:"definition"`
}
type WorkflowSummary struct {
	ID          string `json:"id"`
	VersionID   string `json:"versionId"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

var stepError = regexp.MustCompile(`^step "([a-zA-Z0-9_-]+)":`)
var yamlLine = regexp.MustCompile(`^(?:yaml: )?line ([0-9]+):`)

// Parser errors may contain the rejected YAML value. Only return fixed advice.
func workflowProblem(err error, editing bool) error {
	first := strings.TrimPrefix(err.Error(), "decode workflow: ")
	first = strings.TrimPrefix(first, "decode trailing YAML: ")
	first = strings.TrimPrefix(first, "yaml: unmarshal errors:\n")
	first, _, _ = strings.Cut(strings.TrimSpace(first), "\n")
	if first == "EOF" {
		return errors.New("Enter a YAML workflow before importing.")
	}
	prefix := ""
	if line := yamlLine.FindStringSubmatch(first); line != nil {
		prefix = "YAML line " + line[1] + ": "
	} else if step := stepError.FindStringSubmatch(first); editing && step != nil {
		prefix = "step " + step[1] + ": "
	}
	if strings.Contains(first, "continue step ") {
		for _, rule := range []struct{ match, advice string }{
			{"does not exist", "Choose an existing step to continue a session."},
			{"is disabled", "Enable the continued step, or start a new session."},
			{"must be an agent step", "Choose an agent step to continue a session."},
			{"must use the same agent", "Choose a step that uses the same agent to continue its session."},
			{"may name itself only inside a loop", "A step can continue its own session only inside a loop."},
			{"must precede this step", "Choose an earlier step to continue a session."},
		} {
			if strings.Contains(first, rule.match) {
				return errors.New(prefix + rule.advice)
			}
		}
	}
	for _, rule := range []struct{ match, advice string }{
		{"loop IDs must", "Give each loop a unique valid ID."},
		{"loop requires ordered", "Choose existing loop endpoints in workflow order."},
		{"loop rounds must", "Set loop rounds from 2 to 10."},
		{"loop endpoints must", "Enable the first and last loop steps."},
		{"loops cannot overlap", "Choose nonoverlapping loops."},
		{"loop cannot contain", "Move approvals outside the loop."},
		{"loop steps require", "Set a positive timeout for every loop step."},
		{"loop requires an unconditional", "Choose a required final-line verdict and a listed value on the unconditional last step."},
		{"loop requires exactly one", "Choose exactly one loop stop comparison."},
		{"loop verdict requires at least two", "List at least two final-line values for the loop verdict."},
		{"approval cannot target a loop", "Choose an approval target outside the loop."},
		{"final_line values must be unique", "List each final-line value only once."},
		{"expanded workflow cannot", "Reduce loops to at most 100 expanded steps."},
		{"generated loop ID", "Rename the step whose ID a loop generates, such as one ending in -r2 or -limit."},
		{"final_line requires an agent", "Use final-line output only on an agent or command."},
		{"final_line requires values", "Add allowed values to the final-line output."},
		{"final_line values must", "Use nonblank single-line values without surrounding whitespace."},
		{"values require final_line", "Use values only with final-line output."},
		{"loop references require", "Use a declared required output for references within a loop."},
		{"previous reference", "Use previous output content from the same loop."},
		{"loops require a sequence", "Use a sequence for loops."},
		{"loop requires a mapping", "Use a mapping for each loop."},
		{"until requires a mapping", "Use a mapping for the loop verdict."},
		{"values require a sequence", "Use a sequence for final-line values."},
		{"requires a string", "Use a string for this field."},
		{"unsupported workflow version", "Use workflow version 1."},
		{"workflow version must", "Set version to the integer 1."},
		{"workflow requires", "Add a workflow name and at least one step."},
		{"workflow description is too long", "Shorten the description to 500 characters or fewer."},
		{"invalid input name", "Use letters, digits, underscores or non-leading hyphens for input names."},
		{"requires type string", "Set the input type to string."},
		{"invalid ID", "Use letters, digits, underscores or non-leading hyphens for step IDs."},
		{"duplicate step ID", "Give each step a unique ID."},
		{"timeout cannot", "Use a nonnegative timeout and at least one attempt."},
		{"agent step cannot", "Remove command and approval fields from the agent step."},
		{"unknown agent", "Choose Claude Code, Codex or Antigravity."},
		{"prompt_file must", "Use a relative prompt file path and remove the inline prompt."},
		{"agent requires", "Add a prompt or prompt file."},
		{"command step cannot", "Remove agent and approval fields from the command step."},
		{"command requires", "Enter a command executable."},
		{"approval cannot declare", "Remove execution settings and outputs from the approval."},
		{"unknown step type", "Choose agent, command or approval as the step type."},
		{"approval requires", "Enter an approval action."},
		{"must identify a later", "Choose a later step as the approval target."},
		{"must be an enabled", "Choose an enabled agent or command as the approval target."},
		{"approval cannot be disabled", "Enable the approval or disable its target."},
		{"invalid output name", "Use a valid identifier for each output."},
		{"unique relative filename", "Give each output a unique relative filename."},
		{"requires an agent", "Use final_response only on an agent."},
		{"requires a command", "Use stdout only on a command."},
		{"relative workspace path", "Set a workspace-relative path for the file output."},
		{"unknown source", "Choose stdout, final_response, final_line or file as the output source."},
		{"specify path only", "Remove the path from non-file outputs."},
		{"malformed reference", "Check the template reference syntax."},
		{"unclosed template", "Close the template reference with }}."},
		{"unknown input", "Reference a declared workflow input."},
		{"unknown producer", "Reference an existing producer step."},
		{"must precede", "Move the producer before the step that uses its output."},
		{"is disabled", "Enable the referenced producer step."},
		{"unknown output", "Reference an output declared by the producer."},
		{"expected one workflow", "Import one YAML document at a time."},
		{"cannot be null", "Replace the null list entry with a value."},
		{"requires a YAML integer", "Use an integer instead of a quoted or fractional number."},
		{"already defined", "Remove the duplicate YAML key."},
		{"not found in type", "Remove or correct the unknown YAML field."},
		{"cannot unmarshal", "Use the expected YAML value type."},
		{"expected key", "Check YAML indentation and mapping keys."},
		{"expected ':'", "Add the missing colon after the YAML key."},
		{"mapping values", "Check YAML indentation and quote values containing colons."},
		{"expected node", "Supply a YAML value and close any open lists or mappings."},
	} {
		if strings.Contains(first, rule.match) {
			return errors.New(prefix + rule.advice)
		}
	}
	return errors.New(prefix + "Check YAML syntax and indentation.")
}

// Avoid echoing invalid YAML, template expressions or arguments in errors.
func (m *Management) ValidateWorkflow(d workflow.Definition) error {
	if !m.public(d) {
		return errInvalid
	}
	if strings.TrimSpace(d.Name) == "" {
		return errors.New("Enter a workflow name.")
	}
	if len(d.Steps) == 0 {
		return errors.New("Add at least one workflow step.")
	}
	if err := d.Validate(); err != nil {
		return workflowProblem(err, true)
	}
	for _, step := range d.Steps {
		// Wails transfers durations as integer nanoseconds through JS numbers.
		if step.Timeout > 1<<53-1 {
			return fmt.Errorf("step %s: Reduce the step timeout.", step.ID)
		}
		if step.Retry != nil && step.Retry.MaxAttempts > 1<<53-1 {
			return fmt.Errorf("step %s: Reduce the number of attempts.", step.ID)
		}
		for _, code := range step.AcceptedExitCodes {
			if code < 0 || code > 255 {
				return fmt.Errorf("step %s: Use exit codes from 0 to 255.", step.ID)
			}
		}
	}
	return nil
}

var errStaleWorkflow = errors.New("This version is out of date. Reopen the saved workflow.")

func (m *Management) SaveWorkflow(ctx context.Context, w Workflow) (Workflow, error) {
	if err := m.ValidateWorkflow(w.Definition); err != nil {
		return Workflow{}, err
	}
	v, err := m.db.PutWorkflow(ctx, w.ID, w.VersionID, w.Definition)
	if errors.Is(err, storage.ErrStale) {
		return Workflow{}, errStaleWorkflow
	}
	return result(m, Workflow{ID: v.WorkflowID, VersionID: v.ID, Definition: v.Definition}, err)
}

func parseWorkflowYAML(source string) (workflow.Definition, error) {
	if len(source) > 8<<20 {
		return workflow.Definition{}, errors.New("Choose a YAML file up to 8 MiB.")
	}
	if !utf8.ValidString(source) {
		return workflow.Definition{}, errors.New("Save the YAML file as UTF-8.")
	}
	d, err := workflow.Parse(strings.NewReader(source))
	if err != nil {
		return workflow.Definition{}, workflowProblem(err, false)
	}
	return d, nil
}

func (m *Management) ValidateWorkflowYAML(source string) error {
	d, err := parseWorkflowYAML(source)
	if err != nil {
		return err
	}
	return m.ValidateWorkflow(d)
}

// WorkflowWarning describes an advisory without including compared values.
type WorkflowWarning struct {
	Kind     string `json:"kind"`
	Consumer string `json:"consumer"`
	Producer string `json:"producer"`
	Output   string `json:"output"`
	Message  string `json:"message"`
}

// WorkflowWarnings validates a structured definition and returns nonblocking advisories.
func (m *Management) WorkflowWarnings(d workflow.Definition) ([]WorkflowWarning, error) {
	if err := m.ValidateWorkflow(d); err != nil {
		return nil, err
	}
	warnings := []WorkflowWarning{}
	for _, w := range d.ConditionalOutputWarnings(nil) {
		warnings = append(warnings, WorkflowWarning{Kind: "conditionally_empty", Consumer: w.Consumer, Producer: w.Producer, Output: w.Output, Message: "This output may be empty when its producer is skipped by a condition."})
	}
	producers := make(map[string]workflow.Step, len(d.Steps))
	for _, step := range d.Steps {
		for _, condition := range step.When {
			parts := strings.Split(condition.Ref, ".")
			if len(parts) != 5 || parts[0] != "steps" || parts[2] != "outputs" || parts[4] != "content" || condition.Value == nil || *condition.Value != "" || (condition.Test != "equals" && condition.Test != "not_equals") {
				continue
			}
			producer := producers[parts[1]]
			if len(producer.When) == 0 && producer.Outputs[parts[3]].Required {
				warnings = append(warnings, WorkflowWarning{Kind: "required_output_nonempty", Consumer: step.ID, Producer: parts[1], Output: parts[3], Message: "A required output from an unconditional producer cannot be empty on success; check this comparison."})
			}
		}
		producers[step.ID] = step
	}
	return result(m, warnings, nil)
}

// WorkflowYAMLWarnings validates YAML and returns nonblocking advisories.
func (m *Management) WorkflowYAMLWarnings(source string) ([]WorkflowWarning, error) {
	d, err := parseWorkflowYAML(source)
	if err != nil {
		return nil, err
	}
	return m.WorkflowWarnings(d)
}

func (m *Management) ImportWorkflow(ctx context.Context, source string) (Workflow, error) {
	return m.saveYAML(ctx, Workflow{}, source)
}

func (m *Management) SaveWorkflowYAML(ctx context.Context, id, versionID, source string) (Workflow, error) {
	if id == "" || versionID == "" {
		return Workflow{}, errStaleWorkflow
	}
	return m.saveYAML(ctx, Workflow{ID: id, VersionID: versionID}, source)
}

func (m *Management) saveYAML(ctx context.Context, w Workflow, source string) (Workflow, error) {
	d, err := parseWorkflowYAML(source)
	if err != nil {
		return Workflow{}, err
	}
	w.Definition = d
	return m.SaveWorkflow(ctx, w)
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
		list = append(list, WorkflowSummary{ID: v.WorkflowID, VersionID: v.ID, Name: v.Definition.Name, Description: v.Definition.Description})
	}
	return result(m, list, nil)
}
