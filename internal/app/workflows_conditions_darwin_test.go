package app

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/minhntothex/vela/internal/workflow"
)

func TestOutputSourceAdvice(t *testing.T) {
	got := workflowProblem(errors.New("unknown source"), true)
	if got.Error() != "Choose stdout, final_response, final_line or file as the output source." {
		t.Fatal(got)
	}
}

func TestWorkflowWarnings(t *testing.T) {
	m := open(t, filepath.Join(t.TempDir(), "warnings.db"))
	const source = `version: 1
name: test
inputs:
  ticket: {type: string}
steps:
  - id: conditional
    type: command
    executable: echo
    when: [{ref: inputs.ticket, test: present}]
    outputs:
      text: {source: stdout, filename: conditional.txt, required: true}
  - id: required
    type: command
    executable: echo
    outputs:
      text: {source: stdout, filename: required.txt, required: true}
  - id: consumer
    type: command
    executable: echo
    args: ['{{ steps.conditional.outputs.text.content }}']
    when:
      - {ref: steps.conditional.outputs.text.content, test: equals, value: ''}
      - {ref: steps.required.outputs.text.content, test: equals, value: ''}
`
	d, err := workflow.Parse(strings.NewReader(source))
	check(t, err)
	check(t, m.ValidateWorkflow(d))
	check(t, m.ValidateWorkflowYAML(source))
	got, err := m.WorkflowWarnings(d)
	check(t, err)
	yamlWarnings, err := m.WorkflowYAMLWarnings(source)
	check(t, err)
	if !reflect.DeepEqual(got, yamlWarnings) || len(got) != 2 || got[0].Kind != "conditionally_empty" || got[1].Kind != "required_output_nonempty" || got[1].Producer != "required" || got[1].Message == "" {
		t.Fatalf("warnings: %#v / %#v", got, yamlWarnings)
	}
	d.Steps[2].When[1].Test = "not_equals"
	got, err = m.WorkflowWarnings(d)
	check(t, err)
	if len(got) != 2 || got[1].Kind != "required_output_nonempty" {
		t.Fatalf("not_equals warnings: %#v", got)
	}
	out := d.Steps[1].Outputs["text"]
	out.Required = false
	d.Steps[1].Outputs["text"] = out
	got, err = m.WorkflowWarnings(d)
	check(t, err)
	if len(got) != 1 {
		t.Fatalf("optional output warnings: %#v", got)
	}
	value := "private comparison literal"
	d.Steps[2].When[1].Value = &value
	got, err = m.WorkflowWarnings(d)
	check(t, err)
	data, err := json.Marshal(got)
	check(t, err)
	if strings.Contains(string(data), value) {
		t.Fatal("warning exposed compared value")
	}
	value = "Bearer private-value"
	d.Steps[2].When[1].Value = &value
	if _, err := m.WorkflowWarnings(d); err == nil || strings.Contains(err.Error(), value) {
		t.Fatalf("sensitive value: %v", err)
	}
	if _, err := m.WorkflowYAMLWarnings("bad: [Bearer private-value"); err == nil || strings.Contains(err.Error(), "private-value") {
		t.Fatalf("unsafe YAML error: %v", err)
	}
	empty := ""
	d.Steps[2].When[1].Value = &empty
	d.Steps[2].When[1].Ref = "inputs.missing"
	if _, err := m.WorkflowWarnings(d); err == nil {
		t.Fatal("invalid definition accepted")
	}
}
