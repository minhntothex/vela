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

func loopValue(s string) *string { return &s }

func loopDefinition() Definition {
	return Definition{Version: 1, Name: "loops", Inputs: map[string]Input{"ticket": {Type: "string"}}, Steps: []Step{
		{ID: "gate", Type: Approval, Action: "approve", Target: "after"},
		{ID: "first", Type: Agent, Agent: "codex", Prompt: "{{ previous.last.outputs.verdict.content }}", Timeout: time.Second, Outputs: map[string]Output{"report": {Source: FinalResponse, Filename: "report", Required: true}}},
		{ID: "middle", Type: Command, Executable: "echo", Timeout: time.Second},
		{ID: "last", Type: Command, Executable: "echo", Timeout: time.Second, Outputs: map[string]Output{"verdict": {Source: FinalLine, Filename: "verdict", Required: true, Values: []string{"PASS", "CHANGES"}}}},
		{ID: "after", Type: Command, Executable: "echo"},
	}, Loops: []Loop{{ID: "rounds", First: "first", Last: "last", Until: Until{Output: "verdict", Equals: loopValue("PASS")}, MaxRounds: 3}}}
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
		{"verdict value", func(d *Definition) { d.Loops[0].Until.Equals = loopValue("secret") }, false},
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
	d.Steps = append(d.Steps, Step{ID: "next", Type: Command, Executable: "echo", Timeout: time.Second, Outputs: map[string]Output{"verdict": {Source: FinalLine, Filename: "v", Required: true, Values: []string{"PASS", "CHANGES"}}}})
	d.Loops = append(d.Loops, Loop{ID: "nextloop", First: "next", Last: "next", Until: Until{Output: "verdict", Equals: loopValue("PASS")}, MaxRounds: 2})
	if err := d.Validate(); err != nil {
		t.Fatal(err)
	}
	d.Steps[5].Args = []string{"{{ previous.last.outputs.verdict.content }}"}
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
	for len(d.Steps) < 72 {
		d.Steps = append(d.Steps, Step{ID: fmt.Sprintf("extra%d", len(d.Steps)), Type: Command, Executable: "echo"})
	}
	// 72 source steps + 27 repeated loop steps + 1 limit = 100.
	if err := d.Validate(); err != nil {
		t.Fatal(err)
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

func TestLoopEnds(t *testing.T) {
	equals := Until{Equals: loopValue("PASS")}
	notEquals := Until{NotEquals: loopValue("CHANGES")}
	for _, tc := range []struct {
		name    string
		until   Until
		verdict string
		ends    bool
	}{
		{"equals listed value", equals, "PASS", true},
		{"equals another value", equals, "CHANGES", false},
		{"not_equals listed value", notEquals, "CHANGES", false},
		{"not_equals another value", notEquals, "MINOR", true},
		{"not_equals third value", notEquals, "PASS", true},
		{"equals skipped round", equals, "", false},
		{"not_equals skipped round", notEquals, "", false},
		{"no comparison", Until{}, "PASS", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.until.Ends(tc.verdict); got != tc.ends {
				t.Fatalf("ends=%v", got)
			}
		})
	}
}

func TestLoopStopRules(t *testing.T) {
	two := []string{"PASS", "CHANGES"}
	for _, tc := range []struct {
		name      string
		equals    *string
		notEquals *string
		values    []string
		problem   string
	}{
		{"equals", loopValue("PASS"), nil, two, ""},
		{"not_equals", nil, loopValue("CHANGES"), []string{"CHANGES", "MINOR", "PASS"}, ""},
		{"neither", nil, nil, two, "exactly one"},
		{"both", loopValue("PASS"), loopValue("CHANGES"), two, "exactly one"},
		{"empty equals", loopValue(""), nil, two, "listed value"},
		{"empty not_equals", nil, loopValue(""), two, "listed value"},
		{"unlisted equals", loopValue("opaque-marker"), nil, two, "listed value"},
		{"unlisted not_equals", nil, loopValue("opaque-marker"), two, "listed value"},
		{"one value equals", loopValue("PASS"), nil, []string{"PASS"}, "at least two values"},
		{"one value not_equals", nil, loopValue("PASS"), []string{"PASS"}, "at least two values"},
		{"duplicate values", loopValue("PASS"), nil, []string{"PASS", "PASS"}, "must be unique"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := loopDefinition()
			d.Loops[0].Until = Until{Output: "verdict", Equals: tc.equals, NotEquals: tc.notEquals}
			verdict := d.Steps[3].Outputs["verdict"]
			verdict.Values = tc.values
			d.Steps[3].Outputs["verdict"] = verdict
			err := d.Validate()
			if tc.problem == "" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.problem) || strings.Contains(err.Error(), "opaque-marker") {
				t.Fatalf("problem: %v", err)
			}
		})
	}
}

func TestLoopApprovalTargets(t *testing.T) {
	target := func(id string) func(*Definition) {
		return func(d *Definition) { d.Steps[0].Target = id }
	}
	for _, tc := range []struct {
		name   string
		change func(*Definition)
		valid  bool
	}{
		// The gate of loopDefinition stands before the loop and targets the step after it.
		{"before the loop for a step after it", func(*Definition) {}, true},
		{"first step", target("first"), false},
		{"middle step", target("middle"), false},
		{"last step", target("last"), false},
		{"disabled approval", func(d *Definition) {
			d.Steps[0].Target = "first"
			d.Steps[0].Disabled = true
		}, false},
		{"disabled middle step", func(d *Definition) {
			d.Steps[0].Target = "middle"
			d.Steps[2].Disabled = true
		}, false},
		{"approval after the loop", func(d *Definition) {
			d.Steps = append(d.Steps, Step{ID: "late", Type: Approval, Action: "approve", Target: "last"})
		}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := loopDefinition()
			tc.change(&d)
			err := d.Validate()
			if tc.valid {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), "approval cannot target a loop step") {
				t.Fatalf("problem: %v", err)
			}
		})
	}
}

func TestLoopStopYAMLAndJSON(t *testing.T) {
	for _, tc := range []struct {
		key, field, value string
		until             Until
	}{
		{"equals", "Equals", "PASS", Until{Output: "verdict", Equals: loopValue("PASS")}},
		{"not_equals", "NotEquals", "CHANGES", Until{Output: "verdict", NotEquals: loopValue("CHANGES")}},
	} {
		t.Run(tc.key, func(t *testing.T) {
			d := loopDefinition()
			d.Loops[0].Until = tc.until
			source, err := Marshal(d)
			if err != nil {
				t.Fatal(err)
			}
			// The whole block, so that the unused comparison cannot hide in it.
			line := tc.key + ": " + tc.value + "\n"
			if !strings.Contains(string(source), "until:\n        output: verdict\n        "+line+"      max_rounds: 3\n") {
				t.Fatalf("YAML: %s", source)
			}
			got, err := Parse(strings.NewReader(string(source)))
			if err != nil || !reflect.DeepEqual(got, d) {
				t.Fatalf("YAML round trip: %v", err)
			}
			data, err := json.Marshal(d)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(data), `"Until":{"Output":"verdict","`+tc.field+`":"`+tc.value+`"}`) {
				t.Fatalf("JSON: %s", data)
			}
			var decoded Definition
			if err := json.Unmarshal(data, &decoded); err != nil || !reflect.DeepEqual(decoded, d) {
				t.Fatalf("JSON round trip: %v", err)
			}
			for _, invalid := range []string{"null", "~", "", "''"} {
				altered := strings.Replace(string(source), line, tc.key+": "+invalid+"\n", 1)
				if _, err := Parse(strings.NewReader(altered)); err == nil {
					t.Fatalf("accepted %s: %q", tc.key, invalid)
				}
			}
		})
	}
}

// The example of docs/design/loops.md. The note leaves out the plan step.
const designExample = `version: 1
name: Implement and review
steps:
  - id: plan
    type: agent
    agent: claude
    prompt: Plan the change.
    outputs:
      plan: { source: final_response, filename: plan.md, required: true }
  - id: implement
    type: agent
    agent: codex
    timeout: 30m
    prompt: |
      Implement this plan. Fix every open Critical and Required finding from the
      previous review, if there is one. Leave smaller findings for later.
      Plan: {{ steps.plan.outputs.plan.content }}
      Previous review: {{ previous.review.outputs.report.content }}
  - id: test
    type: command
    executable: go
    args: [test, ./...]
    timeout: 10m
    accepted_exit_codes: [0, 1] # Let the reviewer see failing tests.
    outputs:
      results: { source: stdout, filename: tests.txt, required: true }
  - id: changes
    type: command
    executable: sh
    args:
      - -c
      - |
        # A copy of the index shows new files without changing yours.
        index=$(mktemp) && cp "$(git rev-parse --git-path index)" "$index" || exit 1
        export GIT_INDEX_FILE="$index"
        git add -N . && echo Changes: && git status --short && git diff HEAD
        result=$?; rm -f "$index"; exit $result
    timeout: 1m
    outputs:
      diff: { source: stdout, filename: changes.diff, required: true }
  - id: review
    type: agent
    agent: claude
    timeout: 15m
    prompt_file: prompts/review.md # Reads the plan, test results, diff and previous review.
    outputs:
      report: { source: final_response, filename: review.md, required: true }
      verdict: { source: final_line, filename: verdict.txt, required: true, values: [CHANGES, MINOR, PASS] }
  - id: polish
    type: agent
    agent: codex
    when: [{ ref: steps.review.outputs.verdict.content, test: equals, value: MINOR }]
    timeout: 15m
    prompt: |
      Fix each Consider and Optional finding, or decline it with a reason.
      {{ steps.review.outputs.report.content }}
    outputs:
      answers: { source: final_response, filename: polish.md, required: true }
  - id: final_test
    type: command
    executable: go
    args: [test, ./...]
    when: [{ ref: steps.review.outputs.verdict.content, test: equals, value: MINOR }]
    timeout: 15m

loops:
  - id: fix_rounds
    first: implement
    last: review
    until: { output: verdict, not_equals: CHANGES }
    max_rounds: 5
`

func TestLoopDesignExample(t *testing.T) {
	d, err := Parse(strings.NewReader(designExample))
	if err != nil {
		t.Fatal(err)
	}
	until := d.Loops[0].Until
	if until.Equals != nil || until.NotEquals == nil || *until.NotEquals != "CHANGES" || d.Loops[0].MaxRounds != 5 {
		t.Fatalf("loop: %+v", d.Loops[0])
	}
	source, err := Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	again, err := Parse(strings.NewReader(string(source)))
	if err != nil || !reflect.DeepEqual(again, d) {
		t.Fatalf("round trip: %v", err)
	}
	stable, err := Marshal(again)
	if err != nil || string(stable) != string(source) {
		t.Fatalf("export changed: %v", err)
	}
	// Plan, five rounds of four steps, the limit record and the two steps after.
	out, err := Expand(d)
	if err != nil || len(out.Steps) != 24 {
		t.Fatalf("expanded: %d %v", len(out.Steps), err)
	}
}
