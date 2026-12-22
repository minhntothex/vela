package workflow

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestLegacyLoopBaseline(t *testing.T) {
	d := Definition{Version: 1, Name: "legacy", Steps: []Step{{ID: "run", Type: Command, Executable: "echo"}}}
	y, err := Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	j, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	const yaml = "version: 1\nname: legacy\nsteps:\n    - id: run\n      type: command\n      executable: echo\n"
	const snapshot = `{"Version":1,"Name":"legacy","Inputs":null,"Steps":[{"ID":"run","Type":"command","Disabled":false,"Timeout":0,"Retry":null,"Outputs":null,"Agent":"","Profile":"","Prompt":"","PromptFile":"","Executable":"echo","Args":null,"AcceptedExitCodes":null,"Action":"","Target":"","Reason":"","Evidence":null}]}`
	if string(y) != yaml || string(j) != snapshot {
		t.Fatalf("legacy bytes changed: %q %s", y, j)
	}
}

func loopDefinition() Definition {
	return Definition{Version: 1, Name: "loops", Inputs: map[string]Input{"ticket": {Type: "string"}}, Steps: []Step{
		{ID: "gate", Type: Approval, Action: "approve", Target: "first"},
		{ID: "first", Type: Agent, Agent: "codex", Prompt: "{{ previous.last.outputs.verdict.content }}", Timeout: time.Second, Outputs: map[string]Output{"report": {Source: FinalResponse, Filename: "report", Required: true}}},
		{ID: "middle", Type: Command, Executable: "echo", Timeout: time.Second},
		{ID: "last", Type: Command, Executable: "echo", Timeout: time.Second, Outputs: map[string]Output{"verdict": {Source: FinalLine, Filename: "verdict", Required: true, Values: []string{"PASS", "CHANGES"}}}},
	}, Loops: []Loop{{ID: "rounds", First: "first", Last: "last", Until: Until{Output: "verdict", Equals: "PASS"}, MaxRounds: 3}}}
}

func TestLoopRules(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*Definition)
		valid  bool
	}{
		{"valid", func(*Definition) {}, true},
		{"rounds below", func(d *Definition) { d.Loops[0].MaxRounds = 1 }, false},
		{"rounds above", func(d *Definition) { d.Loops[0].MaxRounds = 11 }, false},
		{"first missing", func(d *Definition) { d.Loops[0].First = "missing" }, false},
		{"reverse", func(d *Definition) { d.Loops[0].First = "last"; d.Loops[0].Last = "first" }, false},
		{"duplicate loop", func(d *Definition) { d.Loops = append(d.Loops, d.Loops[0]) }, false},
		{"overlap", func(d *Definition) { l := d.Loops[0]; l.ID = "other"; d.Loops = append(d.Loops, l) }, false},
		{"disabled first", func(d *Definition) { d.Steps[1].Disabled = true }, false},
		{"disabled middle", func(d *Definition) { d.Steps[2].Disabled = true }, true},
		{"disabled last", func(d *Definition) { d.Steps[3].Disabled = true }, false},
		{"timeout", func(d *Definition) { d.Steps[2].Timeout = 0 }, false},
		{"last conditional", func(d *Definition) { d.Steps[3].When = []Condition{{Ref: "inputs.ticket", Test: "present"}} }, false},
		{"verdict value", func(d *Definition) { d.Loops[0].Until.Equals = "secret" }, false},
		{"missing verdict", func(d *Definition) { d.Loops[0].Until.Output = "missing" }, false},
		{"optional verdict", func(d *Definition) {
			o := d.Steps[3].Outputs["verdict"]
			o.Required = false
			d.Steps[3].Outputs["verdict"] = o
		}, false},
		{"wrong verdict source", func(d *Definition) {
			o := d.Steps[3].Outputs["verdict"]
			o.Source = Stdout
			o.Values = nil
			d.Steps[3].Outputs["verdict"] = o
		}, false},
		{"approval inside", func(d *Definition) { d.Steps[2] = Step{ID: "middle", Type: Approval, Action: "review", Target: "last"} }, false},
		{"gate middle", func(d *Definition) { d.Steps[0].Target = "middle" }, false},
		{"previous self", func(d *Definition) { d.Steps[1].Prompt = "{{ previous.first.outputs.report.content }}" }, true},
		{"previous argument", func(d *Definition) { d.Steps[2].Args = []string{"{{ previous.last.outputs.verdict.content }}"} }, true},
		{"previous condition", func(d *Definition) {
			d.Steps[2].When = []Condition{{Ref: "previous.last.outputs.verdict.content", Test: "present"}}
		}, true},
		{"current condition", func(d *Definition) {
			d.Steps[2].When = []Condition{{Ref: "steps.first.outputs.report.content", Test: "present"}}
		}, true},
		{"previous outside", func(d *Definition) {
			d.Steps = append(d.Steps, Step{ID: "outside", Type: Agent, Agent: "codex", Prompt: "{{ previous.last.outputs.verdict.content }}"})
		}, false},
		{"previous path", func(d *Definition) { d.Steps[1].Prompt = "{{ previous.last.outputs.verdict.path }}" }, false},
		{"previous evidence", func(d *Definition) { d.Steps[0].Evidence = []string{"previous.last.outputs.verdict"} }, false},
		{"optional prior", func(d *Definition) {
			o := d.Steps[1].Outputs["report"]
			o.Required = false
			d.Steps[1].Outputs["report"] = o
			d.Steps[2].Args = []string{"{{ steps.first.outputs.report.content }}"}
		}, false},
		{"final line no values", func(d *Definition) {
			o := d.Steps[3].Outputs["verdict"]
			o.Values = nil
			d.Steps[3].Outputs["verdict"] = o
		}, false},
		{"final line agent", func(d *Definition) {
			d.Steps[3].Type = Agent
			d.Steps[3].Agent = "codex"
			d.Steps[3].Prompt = "review"
			d.Steps[3].Executable = ""
		}, true},
		{"values on stdout", func(d *Definition) {
			o := d.Steps[1].Outputs["report"]
			o.Values = []string{"PASS"}
			d.Steps[1].Outputs["report"] = o
		}, false},
		{"generated type", func(d *Definition) { d.Steps[2].Type = StepType("loop_limit") }, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := loopDefinition()
			tc.change(&d)
			err := d.Validate()
			if (err == nil) != tc.valid {
				t.Fatalf("valid=%v error=%v", tc.valid, err)
			}
		})
	}
}

func TestPreviousCannotCrossLoops(t *testing.T) {
	d := loopDefinition()
	d.Steps = append(d.Steps, Step{ID: "next", Type: Command, Executable: "echo", Timeout: time.Second, Outputs: map[string]Output{"verdict": {Source: FinalLine, Filename: "v", Required: true, Values: []string{"PASS"}}}})
	d.Loops = append(d.Loops, Loop{ID: "nextloop", First: "next", Last: "next", Until: Until{Output: "verdict", Equals: "PASS"}, MaxRounds: 2})
	if err := d.Validate(); err != nil {
		t.Fatal(err)
	}
	d.Steps[4].Args = []string{"{{ previous.last.outputs.verdict.content }}"}
	if err := d.Validate(); err == nil {
		t.Fatal("cross-loop reference accepted")
	}
}

func TestPreviousRejectsDisabledProducer(t *testing.T) {
	d := loopDefinition()
	d.Steps[2].Disabled = true
	d.Steps[2].Outputs = map[string]Output{"o": {Source: Stdout, Filename: "o.txt", Required: true}}
	d.Steps[1].Prompt = "{{ previous.middle.outputs.o.content }}"
	if err := d.Validate(); err == nil || !strings.Contains(err.Error(), "disabled") {
		t.Fatalf("disabled producer: %v", err)
	}
	d.Steps[2].Disabled = false
	if err := d.Validate(); err != nil {
		t.Fatal(err)
	}
	d.Steps[1].Prompt = "{{ previous.first.outputs.report.content }}"
	if err := d.Validate(); err != nil {
		t.Fatalf("self reference: %v", err)
	}
	out := d.Steps[1].Outputs["report"]
	out.Required = false
	d.Steps[1].Outputs["report"] = out
	if err := d.Validate(); err == nil {
		t.Fatal("optional previous output accepted")
	}
}

func TestLoopRoundTripAndFreeze(t *testing.T) {
	d := loopDefinition()
	y, err := Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	got, err := Parse(strings.NewReader(string(y)))
	if err != nil || !reflect.DeepEqual(got, d) {
		t.Fatalf("round trip: %v", err)
	}
	data, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	var decoded Definition
	if err := json.Unmarshal(data, &decoded); err != nil || !reflect.DeepEqual(decoded, d) {
		t.Fatalf("JSON round trip: %v", err)
	}
	if _, err = Freeze(d, t.TempDir(), nil); !errors.Is(err, ErrLoopsUnavailable) {
		t.Fatalf("freeze: %v", err)
	}
	for _, ref := range []string{"previous.first.outputs.report.content", "previous.last.outputs.verdict.content"} {
		if err := d.validateText("{{ "+ref+" }}", 1, map[string]int{"gate": 0, "first": 1, "middle": 2, "last": 3}); err != nil {
			t.Fatal(err)
		}
	}
}

func TestLoopFrozenPromptReferenceValidation(t *testing.T) {
	d := loopDefinition()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "prompt.md"), []byte("{{ previous.last.outputs.verdict.content }}"), 0600); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	text, err := readPrompt(root, "prompt.md")
	if err != nil {
		t.Fatal(err)
	}
	positions := map[string]int{"gate": 0, "first": 1, "middle": 2, "last": 3}
	if err := d.validateText(string(text), 1, positions); err != nil {
		t.Fatal(err)
	}
	if err := d.validateText(string(text), 0, positions); err == nil {
		t.Fatal("outside loop accepted")
	}
}

func TestLoopExpandedLimit(t *testing.T) {
	d := loopDefinition()
	d.Loops[0].MaxRounds = 10
	for len(d.Steps) < 61 {
		d.Steps = append(d.Steps, Step{ID: fmt.Sprintf("extra%d", len(d.Steps)), Type: Command, Executable: "echo"})
	}
	// 61 source steps + 27 repeated loop steps + 9 repeated approvals + 1 limit = 98.
	if err := d.Validate(); err != nil {
		t.Fatal(err)
	}
	for len(d.Steps) < 63 {
		d.Steps = append(d.Steps, Step{ID: fmt.Sprintf("extra%d", len(d.Steps)), Type: Command, Executable: "echo"})
	}
	if err := d.Validate(); err != nil {
		t.Fatalf("100: %v", err)
	}
	d.Steps = append(d.Steps, Step{ID: "overflow", Type: Command, Executable: "echo"})
	if err := d.Validate(); err == nil || !strings.Contains(err.Error(), "100") {
		t.Fatalf("101: %v", err)
	}
}

func TestLoopYAMLValidation(t *testing.T) {
	y, err := Marshal(loopDefinition())
	if err != nil {
		t.Fatal(err)
	}
	source := string(y)
	prefix, _, found := strings.Cut(source, "loops:\n")
	if !found {
		t.Fatal("loops missing")
	}
	if _, err := Parse(strings.NewReader(prefix + "loops: null\n")); err == nil {
		t.Fatal("null loops accepted")
	}
	for _, tc := range []struct{ name, old, next string }{
		{"null entry", "loops:\n", "loops:\n    - null\n"},
		{"float rounds", "max_rounds: 3", "max_rounds: 3.5"},
		{"null until", "until:\n", "until: null\n    unknown:\n"},
		{"unknown field", "max_rounds: 3", "max_rounds: 3\n    unknown: yes"},
		{"generated marker", "max_rounds: 3", "max_rounds: 3\n    source_id: internal"},
		{"duplicate field", "max_rounds: 3", "max_rounds: 3\n    max_rounds: 3"},
		{"null value", "- PASS", "- null"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if !strings.Contains(source, tc.old) {
				t.Fatalf("fixture lacks %q", tc.old)
			}
			_, err := Parse(strings.NewReader(strings.Replace(source, tc.old, tc.next, 1)))
			if err == nil {
				t.Fatal("accepted invalid YAML")
			}
		})
	}
}

func TestLoopYAMLAliases(t *testing.T) {
	const source = `version: 1
name: alias
steps:
  - id: verdict
    type: command
    executable: echo
    timeout: 1s
    outputs:
      first: {source: final_line, filename: one, required: true, values: &choices [PASS, CHANGES]}
      second: {source: final_line, filename: two, required: true, values: *choices}
loops:
  - {id: rounds, first: verdict, last: verdict, until: {output: second, equals: PASS}, max_rounds: 2}
`
	if _, err := Parse(strings.NewReader(source)); err != nil {
		t.Fatal(err)
	}
}
