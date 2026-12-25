package workflow

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestContinueValidationAndYAML(t *testing.T) {
	// Valid cases: plain earlier, approval in between, self inside loop, after loop.
	validYAML := `version: 1
name: Session Flow
steps:
  - id: implement
    type: agent
    agent: claude
    timeout: 1m
    prompt: Implement
    outputs:
      patch:
        source: final_response
        filename: patch.md
        required: true
  - id: gate
    type: approval
    action: Review
    target: fix
    reason: Check
    evidence:
      - steps.implement.outputs.patch
  - id: fix
    type: agent
    agent: claude
    continue: implement
    prompt: Fix
`
	d, err := Parse(strings.NewReader(validYAML))
	if err != nil {
		t.Fatalf("valid continue YAML failed: %v", err)
	}
	if d.Steps[2].Continue != "implement" {
		t.Fatalf("Continue = %q", d.Steps[2].Continue)
	}
	exported, err := Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(exported), "continue: implement") {
		t.Fatalf("exported YAML missing continue:\n%s", exported)
	}
	reparsed, err := Parse(strings.NewReader(string(exported)))
	if err != nil || reparsed.Steps[2].Continue != "implement" {
		t.Fatalf("reparse failed: %v", err)
	}

	// Workflow without continue keeps exact YAML and JSON without continue key.
	plainYAML := `version: 1
name: Plain
steps:
  - id: one
    type: agent
    agent: claude
    prompt: Hello
`
	plain, err := Parse(strings.NewReader(plainYAML))
	if err != nil {
		t.Fatal(err)
	}
	plainOut, err := Marshal(plain)
	if err != nil {
		t.Fatal(err)
	}
	plainJSON, err := json.Marshal(plain)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(plainOut), "continue") || strings.Contains(string(plainJSON), "Continue") {
		t.Fatalf("plain workflow emitted continue: YAML=%q JSON=%q", plainOut, plainJSON)
	}

	// Strict YAML type check refuses non-string continue.
	badTypeYAML := strings.Replace(validYAML, "continue: implement", "continue: 123", 1)
	if _, err := Parse(strings.NewReader(badTypeYAML)); err == nil || !strings.Contains(err.Error(), "continue requires a string") {
		t.Fatalf("non-string continue err = %v", err)
	}

	// Validation refusal table.
	for name, def := range map[string]Definition{
		"on command": {
			Version: 1, Name: "bad",
			Steps: []Step{
				{ID: "a", Type: Agent, Agent: "claude", Prompt: "hi"},
				{ID: "b", Type: Command, Executable: "true", Continue: "a"},
			},
		},
		"on approval": {
			Version: 1, Name: "bad",
			Steps: []Step{
				{ID: "a", Type: Agent, Agent: "claude", Prompt: "hi"},
				{ID: "g", Type: Approval, Action: "ok", Target: "c", Continue: "a"},
				{ID: "c", Type: Command, Executable: "true"},
			},
		},
		"unknown target": {
			Version: 1, Name: "bad",
			Steps: []Step{
				{ID: "a", Type: Agent, Agent: "claude", Prompt: "hi", Continue: "ghost"},
			},
		},
		"disabled target": {
			Version: 1, Name: "bad",
			Steps: []Step{
				{ID: "a", Type: Agent, Agent: "claude", Disabled: true, Prompt: "hi"},
				{ID: "b", Type: Agent, Agent: "claude", Prompt: "hi", Continue: "a"},
			},
		},
		"command target": {
			Version: 1, Name: "bad",
			Steps: []Step{
				{ID: "a", Type: Command, Executable: "true"},
				{ID: "b", Type: Agent, Agent: "claude", Prompt: "hi", Continue: "a"},
			},
		},
		"different agent": {
			Version: 1, Name: "bad",
			Steps: []Step{
				{ID: "a", Type: Agent, Agent: "codex", Prompt: "hi"},
				{ID: "b", Type: Agent, Agent: "claude", Prompt: "hi", Continue: "a"},
			},
		},
		"forward step": {
			Version: 1, Name: "bad",
			Steps: []Step{
				{ID: "a", Type: Agent, Agent: "claude", Prompt: "hi", Continue: "b"},
				{ID: "b", Type: Agent, Agent: "claude", Prompt: "hi"},
			},
		},
		"self outside loop": {
			Version: 1, Name: "bad",
			Steps: []Step{
				{ID: "a", Type: Agent, Agent: "claude", Prompt: "hi", Continue: "a"},
			},
		},
	} {
		t.Run(name, func(t *testing.T) {
			if err := def.Validate(); err == nil {
				t.Fatalf("%s: expected validation error", name)
			}
		})
	}
}

func TestContinueSourceAndKeepSessions(t *testing.T) {
	pass := "PASS"
	d := Definition{
		Version: 1,
		Name:    "Loop Continue",
		Steps: []Step{
			{ID: "setup", Type: Agent, Agent: "claude", Prompt: "setup"},
			{
				ID: "work", Type: Agent, Agent: "claude", Continue: "work", Timeout: time.Minute, Prompt: "work",
				Outputs: map[string]Output{"patch": {Source: FinalResponse, Filename: "p.md", Required: true}},
			},
			{
				ID: "check", Type: Agent, Agent: "claude", Continue: "work", Timeout: time.Minute, Prompt: "check",
				Outputs: map[string]Output{"verdict": {Source: FinalLine, Filename: "v.txt", Required: true, Values: []string{"CHANGES", "PASS"}}},
			},
			{ID: "wrap", Type: Agent, Agent: "claude", Continue: "work", Prompt: "wrap"},
			{ID: "unused", Type: Agent, Agent: "claude", Disabled: true, Continue: "setup", Prompt: "unused"},
		},
		Loops: []Loop{
			{ID: "lp", First: "work", Last: "check", Until: Until{Output: "verdict", Equals: &pass}, MaxRounds: 3},
		},
	}
	if err := d.Validate(); err != nil {
		t.Fatal(err)
	}
	exp, err := Expand(d)
	if err != nil {
		t.Fatal(err)
	}

	// Round 1 self-continue -> empty (cold start).
	if got, err := exp.ContinueSource("work", nil); err != nil || got != "" {
		t.Fatalf("work r1 = %q, %v", got, err)
	}
	// Round 2 self-continue -> round 1.
	if got, err := exp.ContinueSource("work-r2", nil); err != nil || got != "work" {
		t.Fatalf("work r2 = %q, %v", got, err)
	}
	// Round 3 self-continue -> round 2.
	if got, err := exp.ContinueSource("work-r3", nil); err != nil || got != "work-r2" {
		t.Fatalf("work r3 = %q, %v", got, err)
	}
	// Same round inside loop: check-r2 continues work-r2.
	if got, err := exp.ContinueSource("check-r2", nil); err != nil || got != "work-r2" {
		t.Fatalf("check r2 = %q, %v", got, err)
	}
	// After loop with nil ran -> unknown error.
	if _, err := exp.ContinueSource("wrap", nil); err == nil {
		t.Fatal("expected error for wrap with nil ran")
	}
	// After loop with 1 round ran -> work.
	if got, err := exp.ContinueSource("wrap", func(id string) bool { return id == "check" }); err != nil || got != "work" {
		t.Fatalf("wrap 1 round = %q, %v", got, err)
	}
	// After loop with 2 rounds ran -> work-r2.
	if got, err := exp.ContinueSource("wrap", func(id string) bool { return id == "check" || id == "check-r2" }); err != nil || got != "work-r2" {
		t.Fatalf("wrap 2 rounds = %q, %v", got, err)
	}

	// KeepSessions: work, work-r2, work-r3 kept (because wrap & check & self continue them); setup NOT kept (only disabled consumer).
	keep := exp.KeepSessions()
	if !keep["work"] || !keep["work-r2"] || !keep["work-r3"] || keep["setup"] || keep["check"] {
		t.Fatalf("KeepSessions = %+v", keep)
	}

	// Loop where ONLY self-continue exists: last round is NOT kept.
	selfOnly := Definition{
		Version: 1, Name: "Self Only",
		Steps: []Step{
			{ID: "work", Type: Agent, Agent: "claude", Continue: "work", Timeout: time.Minute, Prompt: "work",
				Outputs: map[string]Output{"verdict": {Source: FinalLine, Filename: "v.txt", Required: true, Values: []string{"CHANGES", "PASS"}}}},
		},
		Loops: []Loop{{ID: "lp", First: "work", Last: "work", Until: Until{Output: "verdict", Equals: &pass}, MaxRounds: 3}},
	}
	expSelf, err := Expand(selfOnly)
	if err != nil {
		t.Fatal(err)
	}
	keepSelf := expSelf.KeepSessions()
	if !keepSelf["work"] || !keepSelf["work-r2"] || keepSelf["work-r3"] {
		t.Fatalf("self-only KeepSessions = %+v (last round must not be kept)", keepSelf)
	}

	// SingleStep clears Continue and KeepSessions is empty.
	derived, err := SingleStep(d, "wrap")
	if err != nil {
		t.Fatal(err)
	}
	if derived.Steps[0].Continue != "" || len(derived.KeepSessions()) != 0 {
		t.Fatalf("SingleStep kept Continue: %+v, keep=%+v", derived.Steps[0], derived.KeepSessions())
	}
}
