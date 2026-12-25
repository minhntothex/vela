package workflow

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestQuestionsValidationAndRoundTrip(t *testing.T) {
	pass := "PASS"
	validYAML := `version: 1
name: Question Flow
steps:
  - id: ask
    type: agent
    agent: claude
    questions: true
    timeout: 1m
    prompt: Ask the user
    outputs:
      verdict:
        source: final_line
        filename: v.txt
        required: true
        values:
          - CHANGES
          - PASS
loops:
  - id: lp
    first: ask
    last: ask
    until:
      output: verdict
      equals: PASS
    max_rounds: 2
`
	d, err := Parse(strings.NewReader(validYAML))
	if err != nil {
		t.Fatalf("parse valid questions YAML: %v", err)
	}
	if !d.Steps[0].Questions {
		t.Fatal("expected Questions=true")
	}
	exported, err := Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(exported), "questions: true") {
		t.Fatalf("exported YAML missing questions:\n%s", exported)
	}
	exp, err := Expand(d)
	if err != nil {
		t.Fatal(err)
	}
	if !exp.Steps[0].Questions || !exp.Steps[1].Questions {
		t.Fatal("Expand lost Questions flag")
	}
	single, err := SingleStep(d, "ask")
	if err != nil {
		t.Fatal(err)
	}
	if !single.Steps[0].Questions {
		t.Fatal("SingleStep lost Questions flag")
	}

	// Workflow without questions keeps exact YAML and JSON without questions key.
	plain := Definition{
		Version: 1, Name: "Plain",
		Steps: []Step{{ID: "s", Type: Agent, Agent: "claude", Prompt: "hi", Timeout: time.Minute}},
	}
	y, err := Marshal(plain)
	if err != nil {
		t.Fatal(err)
	}
	j, err := json.Marshal(plain)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(y), "questions") || strings.Contains(string(j), "Questions") {
		t.Fatalf("plain workflow emitted questions: YAML=%q JSON=%q", y, j)
	}

	// Refused YAML types and non-agent steps.
	for name, bad := range map[string]string{
		"quoted bool":  strings.Replace(validYAML, "questions: true", `questions: "true"`, 1),
		"numeric bool": strings.Replace(validYAML, "questions: true", "questions: 1", 1),
		"on command": `version: 1
name: Bad
steps:
  - id: cmd
    type: command
    questions: true
    executable: true
`,
		"on approval": `version: 1
name: Bad
steps:
  - id: gate
    type: approval
    questions: true
    action: ok
    target: cmd
  - id: cmd
    type: command
    executable: true
`,
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := Parse(strings.NewReader(bad)); err == nil {
				t.Fatalf("%s: expected error", name)
			}
		})
	}
	_ = pass
}
