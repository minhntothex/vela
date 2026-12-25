//go:build unix

package workflow

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func strPtr(s string) *string { return &s }

func richWorkflow() Definition {
	return Definition{
		Version:     1,
		Name:        "Rich Workflow",
		Description: "Covers loops, approvals, inputs, and prompt files.",
		Inputs: map[string]Input{
			"task":  {Type: "string", Required: true},
			"notes": {Type: "string", Required: false},
			"extra": {Type: "string", Required: false},
		},
		Steps: []Step{
			{
				ID:     "plan",
				Type:   Agent,
				Agent:  "claude",
				Prompt: "Plan {{ inputs.task }} with {{ project.context.rules }}",
				Outputs: map[string]Output{
					"plan": {Source: FinalResponse, Filename: "plan.md", Required: true},
				},
			},
			{
				ID:      "edit",
				Type:    Agent,
				Agent:   "codex",
				Timeout: time.Minute,
				Retry:   &Retry{MaxAttempts: 3},
				When:    []Condition{{Ref: "inputs.task", Test: "present"}},
				Prompt:  "Edit for {{ inputs.task }} using {{ steps.plan.outputs.plan.content }} and {{ previous.review.outputs.verdict.content }} ({{ inputs.notes }}) again {{ inputs.task }}",
				Outputs: map[string]Output{
					"patch": {Source: FinalResponse, Filename: "patch.md", Required: true},
				},
			},
			{
				ID:      "review",
				Type:    Agent,
				Agent:   "claude",
				Timeout: time.Minute,
				Prompt:  "Review {{ steps.edit.outputs.patch.content }}",
				Outputs: map[string]Output{
					"verdict": {Source: FinalLine, Filename: "verdict.txt", Required: true, Values: []string{"CHANGES", "PASS"}},
				},
			},
			{
				ID:         "after_loop",
				Type:       Command,
				Executable: "echo",
				Args:       []string{"{{ steps.review.outputs.verdict.content }}", "{{ steps.edit.outputs.patch.content }}"},
				When:       []Condition{{Ref: "steps.review.outputs.verdict.content", Test: "equals", Value: strPtr("PASS")}},
				Retry:      &Retry{MaxAttempts: 2},
				Outputs: map[string]Output{
					"out": {Source: Stdout, Filename: "out.txt", Required: true},
				},
			},
			{
				ID:         "from_file",
				Type:       Agent,
				Agent:      "claude",
				PromptFile: "prompts/from_file.md",
			},
			{
				ID:         "disabled_step",
				Type:       Command,
				Disabled:   true,
				Executable: "true",
			},
			{
				ID:       "gate",
				Type:     Approval,
				Action:   "Approve deploy",
				Target:   "protected",
				Reason:   "Must approve",
				When:     []Condition{{Ref: "inputs.notes", Test: "present"}},
				Evidence: []string{"steps.plan.outputs.plan"},
			},
			{
				ID:         "protected",
				Type:       Command,
				Executable: "true",
			},
		},
		Loops: []Loop{
			{ID: "work", First: "edit", Last: "review", Until: Until{Output: "verdict", Equals: strPtr("PASS")}, MaxRounds: 3},
		},
	}
}

func TestSingleStep(t *testing.T) {
	src := richWorkflow()
	if err := src.Validate(); err != nil {
		t.Fatalf("richWorkflow invalid: %v", err)
	}
	expanded, err := Expand(src)
	if err != nil {
		t.Fatal(err)
	}
	derivedPlan, err := SingleStep(src, "plan")
	if err != nil {
		t.Fatal(err)
	}

	// Refusal cases.
	for name, tc := range map[string]struct {
		def  Definition
		step string
		want error
	}{
		"unknown step":     {src, "missing", ErrUnknownStep},
		"disabled step":    {src, "disabled_step", ErrDisabledStep},
		"approval step":    {src, "gate", ErrApprovalStep},
		"protected target": {src, "protected", ErrProtectedStep},
		"expanded def":     {expanded, "plan", ErrDerivedWorkflow},
		"already derived":  {derivedPlan, "plan", ErrDerivedWorkflow},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := SingleStep(tc.def, tc.step); !errors.Is(err, tc.want) {
				t.Fatalf("SingleStep(%s) = %v, want %v", name, err, tc.want)
			}
		})
	}

	// Valid derivations: inside loop with conditions/retry, after loop, command.
	for _, stepID := range []string{"plan", "edit", "after_loop", "from_file"} {
		t.Run("valid_"+stepID, func(t *testing.T) {
			d, err := SingleStep(src, stepID)
			if err != nil {
				t.Fatal(err)
			}
			if d.Version != src.Version || d.Name != src.Name || d.Description != src.Description || len(d.Loops) != 0 {
				t.Fatalf("unexpected header: %+v", d)
			}
			if len(d.Steps) != 1 || d.Steps[0].ID != stepID || d.Steps[0].When != nil || d.Steps[0].Retry != nil {
				t.Fatalf("unexpected derived step: %+v", d.Steps)
			}
			if err := d.Validate(); err != nil {
				t.Fatalf("Validate derived %s: %v", stepID, err)
			}
			if d.SourceID(stepID) != stepID || d.Origins() != nil {
				t.Fatalf("SourceID=%q Origins=%v", d.SourceID(stepID), d.Origins())
			}
			ok, results, err := ResolveConditions(d, Frozen{}, stepID, ResolveOptions{})
			if err != nil || !ok || len(results) != 0 {
				t.Fatalf("ResolveConditions: ok=%v results=%v err=%v", ok, results, err)
			}
		})
	}

	// Mutating derived definition must not affect source.
	d, err := SingleStep(src, "after_loop")
	if err != nil {
		t.Fatal(err)
	}
	d.Inputs["mutated"] = Input{Type: "string"}
	d.Steps[0].Args[0] = "changed"
	if _, leaked := src.Inputs["mutated"]; leaked || src.Steps[3].Args[0] == "changed" {
		t.Fatal("derived definition shared mutable memory with source")
	}
}

func TestStepReferences(t *testing.T) {
	src := richWorkflow()

	// Order of first use, no repeats, loop previous + final_line values + optional/required inputs.
	refs, err := StepReferences(src, "edit", "")
	if err != nil {
		t.Fatal(err)
	}
	wantEdit := []StepReference{
		{Expression: "inputs.task", Root: "inputs", Name: "task", Required: true},
		{Expression: "steps.plan.outputs.plan.content", Root: "steps", Producer: "plan", Name: "plan"},
		{Expression: "previous.review.outputs.verdict.content", Root: "previous", Producer: "review", Name: "verdict", FinalLine: true, Values: []string{"CHANGES", "PASS"}},
		{Expression: "inputs.notes", Root: "inputs", Name: "notes", Required: false},
	}
	if !reflect.DeepEqual(refs, wantEdit) {
		t.Fatalf("edit refs:\ngot  %+v\nwant %+v", refs, wantEdit)
	}

	// Step after loop (command args).
	refs, err = StepReferences(src, "after_loop", "")
	if err != nil {
		t.Fatal(err)
	}
	wantAfter := []StepReference{
		{Expression: "steps.review.outputs.verdict.content", Root: "steps", Producer: "review", Name: "verdict", FinalLine: true, Values: []string{"CHANGES", "PASS"}},
		{Expression: "steps.edit.outputs.patch.content", Root: "steps", Producer: "edit", Name: "patch"},
	}
	if !reflect.DeepEqual(refs, wantAfter) {
		t.Fatalf("after_loop refs:\ngot  %+v\nwant %+v", refs, wantAfter)
	}

	// Prompt file with project context and inputs.
	refs, err = StepReferences(src, "from_file", "Use {{ project.context.rules }} and {{ steps.after_loop.outputs.out.content }}")
	if err != nil {
		t.Fatal(err)
	}
	wantFile := []StepReference{
		{Expression: "project.context.rules", Root: "project", Name: "rules"},
		{Expression: "steps.after_loop.outputs.out.content", Root: "steps", Producer: "after_loop", Name: "out"},
	}
	if !reflect.DeepEqual(refs, wantFile) {
		t.Fatalf("from_file refs:\ngot  %+v\nwant %+v", refs, wantFile)
	}

	// Malformed or unknown references return error and nil slice (never partial).
	for name, prompt := range map[string]string{
		"unclosed":         "{{ inputs.task }} and {{ inputs.notes",
		"malformed":        "{{ inputs.task }} and {{ bad ref }}",
		"unknown input":    "{{ inputs.task }} and {{ inputs.nope }}",
		"unknown producer": "{{ inputs.task }} and {{ steps.nope.outputs.x.content }}",
		"forward producer": "{{ steps.protected.outputs.x.content }}",
	} {
		t.Run(name, func(t *testing.T) {
			got, err := StepReferences(src, "from_file", prompt)
			if err == nil || got != nil {
				t.Fatalf("%s: got (%v, %v), want (nil, error)", name, got, err)
			}
		})
	}
}

func TestFreezeTestResolveAndRestore(t *testing.T) {
	ws := t.TempDir()
	ws, err := filepath.EvalSymlinks(ws)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(ws, "prompts"), 0o755); err != nil {
		t.Fatal(err)
	}
	filePrompt := "File prompt: {{ steps.plan.outputs.plan.content }} / {{ inputs.notes }}"
	if err := os.WriteFile(filepath.Join(ws, "prompts/from_file.md"), []byte(filePrompt), 0o600); err != nil {
		t.Fatal(err)
	}

	src := richWorkflow()
	expanded, err := Expand(src)
	if err != nil {
		t.Fatal(err)
	}
	baseFrozen, err := Freeze(expanded, ws, NonsecretInputs{"task": "full run", "notes": "note"})
	if err != nil {
		t.Fatal(err)
	}
	baseFrozen.UIStart = true
	baseFrozen.Managed = true
	baseFrozen.DefaultTimeout = 5 * time.Minute
	baseFrozen.AutoResumeMax = 3
	baseFrozen.Agents = map[string]AgentRecord{"edit": {Agent: "codex", Level: "read-only"}}
	baseFrozen.Context = map[string]ContextReference{"rules": {Path: "rules.md"}}
	baseSnapshot, err := json.Marshal(baseFrozen)
	if err != nil {
		t.Fatal(err)
	}

	// Plain and loop runs keep JSON without Test.
	if strings.Contains(string(baseSnapshot), `"Test"`) {
		t.Fatalf("unexpected Test field in regular loop run JSON: %s", baseSnapshot)
	}

	// FreezeTest for loop step with literal template text in sample and empty final_line sample.
	derived, testFrozen, err := FreezeTest(
		src,
		baseFrozen,
		"edit",
		NonsecretInputs{"task": "fix bug", "notes": ""},
		map[string]string{
			"steps.plan.outputs.plan.content":         "literal {{ inputs.extra }} value",
			"previous.review.outputs.verdict.content": "",
		},
	)
	if err != nil {
		t.Fatal(err)
	}
	// Original baseFrozen must remain unchanged.
	afterBase, _ := json.Marshal(baseFrozen)
	if string(afterBase) != string(baseSnapshot) {
		t.Fatal("FreezeTest mutated input Frozen")
	}
	// Check copied and cleared fields.
	if testFrozen.Workspace != ws || !testFrozen.UIStart || !testFrozen.Managed || testFrozen.DefaultTimeout != 5*time.Minute {
		t.Fatalf("missing copied fields: %+v", testFrozen)
	}
	if testFrozen.Expansion != nil || testFrozen.AutoResumeMax != 0 || testFrozen.Agents != nil {
		t.Fatalf("unexpected non-test fields copied: %+v", testFrozen)
	}
	if len(testFrozen.Prompts) != 1 || string(testFrozen.Prompts["edit"]) != src.Steps[1].Prompt {
		t.Fatalf("unexpected prompts: %+v", testFrozen.Prompts)
	}
	if testFrozen.Test == nil || testFrozen.Test.Step != "edit" {
		t.Fatalf("unexpected Test: %+v", testFrozen.Test)
	}

	// ResolveStep reads samples without calling ReadOutput and keeps template text literal.
	readCalled := false
	resolved, err := ResolveStep(derived, testFrozen, "edit", ResolveOptions{
		ReadOutput: func(OutputReference) (string, error) {
			readCalled = true
			return "", errors.New("must not be called")
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if readCalled {
		t.Fatal("ReadOutput was called for a step test")
	}
	wantPrompt := "Edit for fix bug using literal {{ inputs.extra }} value and  () again fix bug"
	if resolved.Prompt != wantPrompt {
		t.Fatalf("resolved prompt:\ngot  %q\nwant %q", resolved.Prompt, wantPrompt)
	}

	// Optional input used but omitted resolves as in a regular run (missing template input).
	derivedOpt, frozenOpt, err := FreezeTest(src, baseFrozen, "from_file", nil, map[string]string{
		"steps.plan.outputs.plan.content": "ok",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ResolveStep(derivedOpt, frozenOpt, "from_file", ResolveOptions{}); err == nil || !strings.Contains(err.Error(), "missing template input") {
		t.Fatalf("omitted optional input: got %v", err)
	}

	// Missing sample at resolve time is an error, not empty text.
	missingSample := testFrozen
	missingSample.Test = &StepTest{Step: "edit", Samples: map[string]string{}}
	if _, err := ResolveStep(derived, missingSample, "edit", ResolveOptions{}); err == nil {
		t.Fatal("expected error for missing sample at resolve time")
	}

	// .path reference is refused in FreezeTest and in ResolveStep even when AllowPath != nil.
	pathDef := Definition{
		Version: 1,
		Name:    "path",
		Steps: []Step{
			{ID: "a", Type: Command, Executable: "true", Outputs: map[string]Output{"out": {Source: Stdout, Filename: "a.txt", Required: true}}},
			{ID: "b", Type: Command, Executable: "echo", Args: []string{"{{ steps.a.outputs.out.path }}"}},
		},
	}
	pathFrozen, err := Freeze(pathDef, ws, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := FreezeTest(pathDef, pathFrozen, "b", nil, nil); err == nil {
		t.Fatal("expected FreezeTest to refuse .path reference")
	}
	derivedPath, err := SingleStep(pathDef, "b")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ResolveStep(derivedPath, Frozen{Workspace: ws, Test: &StepTest{Step: "b", Samples: map[string]string{}}}, "b", ResolveOptions{
		AllowPath: func(string, string) bool { return true },
	}); err == nil || !strings.Contains(err.Error(), "consumer has no artifact path access") {
		t.Fatalf("expected path refusal with AllowPath != nil, got %v", err)
	}

	// FreezeTest refusal table: verify each refusal names the reference and never the secret value.
	const secretVal = "do-not-echo-secret-value"
	validInputs := NonsecretInputs{"task": "ok"}
	validSamples := map[string]string{
		"steps.plan.outputs.plan.content":         "p",
		"previous.review.outputs.verdict.content": "PASS",
	}
	for name, tc := range map[string]struct {
		inputs  NonsecretInputs
		samples map[string]string
		wantRef string
	}{
		"undefined input":      {NonsecretInputs{"task": "ok", "ghost": secretVal}, validSamples, "ghost"},
		"unused input":         {NonsecretInputs{"task": "ok", "extra": secretVal}, validSamples, "extra"},
		"missing req input":    {NonsecretInputs{}, validSamples, "task"},
		"blank req input":      {NonsecretInputs{"task": "   "}, validSamples, "task"},
		"non-utf8 input":       {NonsecretInputs{"task": "ok\xff" + secretVal}, validSamples, "task"},
		"nul input":            {NonsecretInputs{"task": "ok\x00" + secretVal}, validSamples, "task"},
		"missing sample":       {validInputs, map[string]string{"steps.plan.outputs.plan.content": "p"}, "previous.review.outputs.verdict.content"},
		"extra sample":         {validInputs, map[string]string{"steps.plan.outputs.plan.content": "p", "previous.review.outputs.verdict.content": "PASS", "steps.other.outputs.x.content": secretVal}, "steps.other.outputs.x.content"},
		"non-utf8 sample":      {validInputs, map[string]string{"steps.plan.outputs.plan.content": "\xff" + secretVal, "previous.review.outputs.verdict.content": "PASS"}, "steps.plan.outputs.plan.content"},
		"nul sample":           {validInputs, map[string]string{"steps.plan.outputs.plan.content": "a\x00" + secretVal, "previous.review.outputs.verdict.content": "PASS"}, "steps.plan.outputs.plan.content"},
		"bad final_line value": {validInputs, map[string]string{"steps.plan.outputs.plan.content": "p", "previous.review.outputs.verdict.content": secretVal}, "previous.review.outputs.verdict.content"},
	} {
		t.Run("freeze_refuse_"+name, func(t *testing.T) {
			_, _, err := FreezeTest(src, baseFrozen, "edit", tc.inputs, tc.samples)
			if err == nil {
				t.Fatalf("%s: expected error", name)
			}
			if !strings.Contains(err.Error(), tc.wantRef) {
				t.Errorf("%s: error %q does not name reference %q", name, err.Error(), tc.wantRef)
			}
			if strings.Contains(err.Error(), secretVal) {
				t.Errorf("%s: error leaked value: %q", name, err.Error())
			}
		})
	}

	// Restore round-trip (inline and prompt_file).
	raw, err := json.Marshal(testFrozen)
	if err != nil {
		t.Fatal(err)
	}
	var roundTripped Frozen
	if err := json.Unmarshal(raw, &roundTripped); err != nil {
		t.Fatal(err)
	}
	restored, err := Restore(src, roundTripped)
	if err != nil || len(restored.Steps) != 1 || restored.Steps[0].ID != "edit" {
		t.Fatalf("Restore valid test: %v, %+v", err, restored.Steps)
	}
	restoredFile, err := Restore(src, frozenOpt)
	if err != nil || len(restoredFile.Steps) != 1 || restoredFile.Steps[0].ID != "from_file" {
		t.Fatalf("Restore prompt_file test: %v", err)
	}

	// Tampered stored tests: each returns ErrTestMismatch and never quotes stored content.
	tamper := func(fn func(*Frozen)) Frozen {
		var cp Frozen
		_ = json.Unmarshal(raw, &cp)
		fn(&cp)
		return cp
	}
	for name, bad := range map[string]Frozen{
		"wrong step":      tamper(func(f *Frozen) { f.Test.Step = "secret-bad-step" }),
		"protected step":  tamper(func(f *Frozen) { f.Test.Step = "protected" }),
		"missing sample":  tamper(func(f *Frozen) { delete(f.Test.Samples, "steps.plan.outputs.plan.content") }),
		"extra sample":    tamper(func(f *Frozen) { f.Test.Samples["steps.secret.outputs.x.content"] = secretVal }),
		"bad final_line":  tamper(func(f *Frozen) { f.Test.Samples["previous.review.outputs.verdict.content"] = secretVal }),
		"expansion added": tamper(func(f *Frozen) { f.Expansion = baseFrozen.Expansion }),
		"missing prompt":  tamper(func(f *Frozen) { f.Prompts = nil }),
	} {
		t.Run("restore_tamper_"+name, func(t *testing.T) {
			_, err := Restore(src, bad)
			if !errors.Is(err, ErrTestMismatch) {
				t.Fatalf("%s: got %v, want ErrTestMismatch", name, err)
			}
			if strings.Contains(err.Error(), secretVal) || strings.Contains(err.Error(), "secret-bad-step") {
				t.Fatalf("%s: error quoted stored content: %q", name, err.Error())
			}
		})
	}
}
