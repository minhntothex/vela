package workflow

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
)

func TestConditionJSONCompatibility(t *testing.T) {
	d := Definition{Version: 1, Name: "legacy", Steps: []Step{{ID: "run", Type: Command, Executable: "echo"}}}
	const legacy = `{"Version":1,"Name":"legacy","Inputs":null,"Steps":[{"ID":"run","Type":"command","Disabled":false,"Timeout":0,"Retry":null,"Outputs":null,"Agent":"","Profile":"","Prompt":"","PromptFile":"","Executable":"echo","Args":null,"AcceptedExitCodes":null,"Action":"","Target":"","Reason":"","Evidence":null}]}`
	data, err := json.Marshal(d)
	if err != nil || string(data) != legacy {
		t.Fatalf("legacy JSON changed: %s (%v)", data, err)
	}
	empty := ""
	d.Steps[0].When = []Condition{{Ref: "inputs.ticket", Test: "equals", Value: &empty}, {Ref: "inputs.ticket", Test: "present"}}
	data, err = json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	want := strings.Replace(legacy, `"Outputs":null,`, `"Outputs":null,"When":[{"Ref":"inputs.ticket","Test":"equals","Value":""},{"Ref":"inputs.ticket","Test":"present","Value":null}],`, 1)
	if string(data) != want {
		t.Fatalf("conditional JSON: %s", data)
	}
	var decoded Definition
	if err := json.Unmarshal(data, &decoded); err != nil || !reflect.DeepEqual(decoded, d) {
		t.Fatalf("JSON round trip: %v", err)
	}
}

const conditionYAML = `version: 1
name: conditions
inputs:
  ticket: {type: string}
steps:
  - id: scan
    type: command
    executable: echo
    when: [{ref: inputs.ticket, test: present}]
    outputs:
      text: {source: stdout, filename: text.txt}
  - id: gate
    type: approval
    action: review
    target: run
    when: [{ref: steps.scan.outputs.text.content, test: not_equals, value: ""}]
  - id: run
    type: agent
    agent: codex
    prompt: '{{ steps.scan.outputs.text.content }}'
    when: [{ref: inputs.ticket, test: equals, value: '  {{雪}}  '}]
`

func TestConditionsRoundTripAndWarnings(t *testing.T) {
	d, err := Parse(strings.NewReader(conditionYAML))
	if err != nil {
		t.Fatal(err)
	}
	data, err := Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	again, err := Parse(strings.NewReader(string(data)))
	if err != nil || !reflect.DeepEqual(d, again) {
		t.Fatalf("round trip: %v", err)
	}
	want := []ConditionalOutputWarning{{Consumer: "gate", Producer: "scan", Output: "text"}, {Consumer: "run", Producer: "scan", Output: "text"}}
	if got := d.ConditionalOutputWarnings(nil); !reflect.DeepEqual(got, want) {
		t.Fatalf("warnings: %#v", got)
	}
	d.Steps[2].Prompt = ""
	d.Steps[2].PromptFile = "prompt.txt"
	if got := d.ConditionalOutputWarnings(map[string][]byte{"run": []byte("{{ steps.scan.outputs.text.content }}")}); !reflect.DeepEqual(got, want) {
		t.Fatalf("frozen warnings: %#v", got)
	}
}

func TestConditionsRejectInvalid(t *testing.T) {
	cases := []string{
		"when: null", "when: []", "when: [null]", "when: [42]",
		"when: [{ref: inputs.ticket, test: present, value: null}]",
		"when: [{ref: inputs.ticket, test: present, value: 5}]",
		"when: [{ref: inputs.ticket, test: 1}]",
		"when: [{ref: inputs.ticket, test: present, extra: x}]",
		"when: [{ref: inputs.ticket, test: present, test: absent}]",
		"when: [{ref: inputs.ticket, test: equals}]",
		"when: [{ref: inputs.ticket, test: present, value: ''}]",
		"when: [{ref: inputs.unknown, test: present}]",
		"when: [{ref: steps.scan.outputs.text.content, test: present}]",
		"when: [{ref: steps.scan.outputs.text.path, test: present}]",
		"when: [{ref: '{{ inputs.ticket }}', test: present}]",
	}
	for _, c := range cases {
		t.Run(c, func(t *testing.T) {
			input := strings.Replace(conditionYAML, "when: [{ref: inputs.ticket, test: present}]", c, 1)
			if _, err := Parse(strings.NewReader(input)); err == nil {
				t.Fatal("accepted invalid condition")
			}
		})
	}
	for _, c := range []string{"when: &bad [{ref: inputs.ticket, test: present, value: null}]", "<<: {when: [{ref: inputs.ticket, test: present, value: null}]}"} {
		if _, err := Parse(strings.NewReader(strings.Replace(conditionYAML, "when: [{ref: inputs.ticket, test: present}]", c, 1))); err == nil {
			t.Fatalf("accepted %s", c)
		}
	}
	d, err := Parse(strings.NewReader(conditionYAML))
	if err != nil {
		t.Fatal(err)
	}
	d.Steps[0].When = []Condition{}
	if d.Validate() == nil {
		t.Fatal("accepted empty structured list")
	}
}

func TestEvaluateConditions(t *testing.T) {
	d, err := Parse(strings.NewReader(conditionYAML))
	if err != nil {
		t.Fatal(err)
	}
	str := func(s string) *string { return &s }
	for _, tc := range []struct {
		test, input string
		expected    *string
		match       bool
	}{
		{"present", " \t雪 ", nil, true}, {"present", " \n", nil, false},
		{"absent", " \t", nil, true}, {"absent", "x", nil, false},
		{"equals", " x ", str(" x "), true}, {"equals", "x", str(" x "), false},
		{"not_equals", "x", str(""), true}, {"not_equals", "", str(""), false},
		{"contains", "a{{雪}}b", str("{{雪}}"), true}, {"contains", "abc", str("B"), false},
	} {
		d.Steps[0].When = []Condition{{Ref: "inputs.ticket", Test: tc.test, Value: tc.expected}}
		ok, result, err := d.EvaluateConditions("scan", func(string) (string, error) { return tc.input, nil })
		if err != nil || ok != tc.match || len(result) != 1 || result[0].Match != tc.match {
			t.Fatalf("%+v: %v %#v %v", tc, ok, result, err)
		}
	}
	d.Steps[0].When = []Condition{{Ref: "inputs.ticket", Test: "present"}, {Ref: "inputs.ticket", Test: "absent"}}
	calls := 0
	ok, result, err := d.EvaluateConditions("scan", func(string) (string, error) { calls++; return "", nil })
	if err != nil || ok || calls != 1 || len(result) != 1 {
		t.Fatalf("short circuit: %v %v %v", ok, calls, err)
	}
	d.Steps[0].When[1].Ref = "inputs.missing"
	if _, _, err := d.EvaluateConditions("scan", func(string) (string, error) { t.Fatal("resolved invalid definition"); return "", nil }); err == nil {
		t.Fatal("invalid later reference")
	}
	d.Steps[0].When[1].Ref = "inputs.ticket"
	_, _, err = d.EvaluateConditions("scan", func(string) (string, error) { return "", errors.New("secret-value") })
	if err == nil || strings.Contains(err.Error(), "secret-value") {
		t.Fatalf("unsafe error: %v", err)
	}
}

func TestConditionReferencesAndYAMLAliases(t *testing.T) {
	valid := strings.Replace(conditionYAML, "when: [{ref: inputs.ticket, test: present}]", "when: &shared [{ref: inputs.ticket, test: present}]", 1)
	valid = strings.Replace(valid, "when: [{ref: inputs.ticket, test: equals, value: '  {{雪}}  '}]", "when: *shared", 1)
	if _, err := Parse(strings.NewReader(valid)); err != nil {
		t.Fatalf("valid alias: %v", err)
	}
	valid = strings.Replace(conditionYAML, "when: [{ref: inputs.ticket, test: present}]", "<<: {when: [{ref: project.context.notes, test: present}]}", 1)
	if _, err := Parse(strings.NewReader(valid)); err != nil {
		t.Fatalf("valid merge: %v", err)
	}
	for _, ref := range []string{"steps.missing.outputs.text.content", "steps.run.outputs.text.content", "steps.scan.outputs.missing.content", "steps.scan.outputs.text.path"} {
		input := strings.Replace(conditionYAML, "steps.scan.outputs.text.content, test: not_equals", ref+", test: not_equals", 1)
		if _, err := Parse(strings.NewReader(input)); err == nil {
			t.Fatalf("accepted %s", ref)
		}
	}
	input := strings.Replace(conditionYAML, "id: scan\n    type: command", "id: scan\n    disabled: true\n    type: command", 1)
	if _, err := Parse(strings.NewReader(input)); err == nil {
		t.Fatal("accepted disabled producer")
	}
	input = strings.Replace(conditionYAML, "id: scan\n    type: command", "id: scan\n    disabled: true\n    type: command", 1)
	input = strings.ReplaceAll(input, "steps.scan.outputs.text.content", "inputs.ticket")
	if _, err := Parse(strings.NewReader(input)); err != nil {
		t.Fatalf("valid disabled consumer: %v", err)
	}
}

func TestConditionalWarningsArgumentsAndLegacyExport(t *testing.T) {
	d, err := Parse(strings.NewReader(conditionYAML))
	if err != nil {
		t.Fatal(err)
	}
	d.Steps[2] = Step{ID: "run", Type: Command, Executable: "echo", Args: []string{"{{ steps.scan.outputs.text.content }}", "{{ steps.scan.outputs.text.path }}"}}
	want := []ConditionalOutputWarning{{Consumer: "gate", Producer: "scan", Output: "text"}, {Consumer: "run", Producer: "scan", Output: "text"}}
	if got := d.ConditionalOutputWarnings(nil); !reflect.DeepEqual(got, want) {
		t.Fatalf("arguments: %#v", got)
	}
	for i := range d.Steps {
		d.Steps[i].When = nil
	}
	first, err := Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	again, err := Parse(strings.NewReader(string(first)))
	if err != nil {
		t.Fatal(err)
	}
	second, err := Marshal(again)
	if err != nil || string(first) != string(second) || strings.Contains(string(first), "when:") {
		t.Fatalf("legacy canonical output: %v", err)
	}
}

func TestApprovalConditionProducerRestrictions(t *testing.T) {
	const source = `version: 1
name: gate
inputs:
  ticket: {type: string}
steps:
  - id: agent
    type: agent
    agent: codex
    prompt: scan
    outputs:
      response: {source: final_response, filename: response.txt}
      file: {source: file, path: agent.txt, filename: agent.txt}
  - id: command
    type: command
    executable: echo
    outputs:
      stdout: {source: stdout, filename: stdout.txt}
      file: {source: file, path: command.txt, filename: command.txt}
  - id: gate
    type: approval
    action: review
    target: target
    evidence: [steps.agent.outputs.response, steps.agent.outputs.file]
    when: [{ref: inputs.ticket, test: present}, {ref: REFERENCE, test: equals, value: secret-value}]
  - id: target
    type: command
    executable: echo
    when: [{ref: steps.agent.outputs.response.content, test: present}, {ref: steps.agent.outputs.file.content, test: present}]
  - id: consumer
    type: agent
    agent: codex
    prompt: scan
    when: [{ref: steps.agent.outputs.response.content, test: present}, {ref: steps.agent.outputs.file.content, test: present}]
`
	for _, tc := range []struct {
		ref     string
		blocked bool
	}{
		{"inputs.ticket", false},
		{"project.context.notes", false},
		{"steps.command.outputs.stdout.content", false},
		{"steps.command.outputs.file.content", false},
		{"steps.agent.outputs.response.content", true},
		{"steps.agent.outputs.file.content", true},
	} {
		t.Run(tc.ref, func(t *testing.T) {
			check := func(err error) {
				t.Helper()
				if tc.blocked {
					if err == nil || !strings.Contains(err.Error(), "condition 2: approval condition cannot reference agent output") || strings.Contains(err.Error(), "secret-value") {
						t.Fatalf("expected safe agent output rejection, got %v", err)
					}
				} else if err != nil {
					t.Fatalf("unexpected rejection: %v", err)
				}
			}
			_, err := Parse(strings.NewReader(strings.Replace(source, "REFERENCE", tc.ref, 1)))
			check(err)
			d, err := Parse(strings.NewReader(strings.Replace(source, "REFERENCE", "inputs.ticket", 1)))
			if err != nil {
				t.Fatal(err)
			}
			d.Steps[2].When[1].Ref = tc.ref
			check(d.Validate())
		})
	}
	invalidEvidence := strings.Replace(source, "steps.agent.outputs.response, steps.agent.outputs.file", "steps.target.outputs.missing", 1)
	invalidEvidence = strings.Replace(invalidEvidence, "REFERENCE", "inputs.ticket", 1)
	if _, err := Parse(strings.NewReader(invalidEvidence)); err == nil || !strings.Contains(err.Error(), "evidence 1:") {
		t.Fatalf("invalid evidence accepted: %v", err)
	}
}
