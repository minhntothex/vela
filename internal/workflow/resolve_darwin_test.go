package workflow

import (
	"crypto/sha256"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestResolveConditionsFrozenSources(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "rules.md"), []byte("reviewed"), 0600); err != nil {
		t.Fatal(err)
	}
	d := Definition{Version: 1, Name: "conditions", Inputs: map[string]Input{
		"optional": {Type: "string"}, "required": {Type: "string", Required: true},
	}, Steps: []Step{{ID: "run", Type: Command, Executable: "echo", When: []Condition{
		{Ref: "inputs.optional", Test: "absent"}, {Ref: "inputs.required", Test: "present"},
		{Ref: "project.context.rules", Test: "present"},
	}}}}
	frozen := Frozen{Workspace: root, Inputs: NonsecretInputs{"required": "yes"}, Managed: true,
		Context: map[string]ContextReference{"rules": {Path: "rules.md", SHA256: sha256.Sum256([]byte("reviewed"))}}}
	ok, results, err := ResolveConditions(d, frozen, "run", ResolveOptions{})
	if err != nil || !ok || len(results) != 3 {
		t.Fatalf("resolution: %v %#v %v", ok, results, err)
	}
	delete(frozen.Inputs, "required")
	if _, _, err := ResolveConditions(d, frozen, "run", ResolveOptions{}); err == nil {
		t.Fatal("missing required input accepted")
	}
	frozen.Inputs["required"] = "yes"
	if err := os.WriteFile(filepath.Join(root, "rules.md"), []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := ResolveConditions(d, frozen, "run", ResolveOptions{}); err == nil || strings.Contains(err.Error(), "changed") {
		t.Fatalf("changed context accepted or leaked: %v", err)
	}
}

func TestResolveFrozenPromptAndArguments(t *testing.T) {
	const inserted = " {{ inputs.other }} $(never-run) \r\nΔ "
	const contextText = "context {{ inputs.other }}"
	root := t.TempDir()
	for _, file := range []struct{ name, text string }{
		{"prompt.md", "prompt {{ inputs.task }}\n{{ project.context.rules }}"},
		{"rules.md", contextText},
	} {
		if err := os.WriteFile(filepath.Join(root, file.name), []byte(file.text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	d := Definition{Version: 1, Name: "example", Inputs: map[string]Input{
		"task": {Type: "string", Required: true},
	}, Steps: []Step{
		{ID: "plan", Type: Agent, Agent: "claude", PromptFile: "prompt.md"},
		{ID: "run", Type: Command, Executable: "example", Args: []string{"--label={{ inputs.task }}", "", "{{ project.context.rules }}"}},
	}}
	frozen, err := Freeze(d, root, NonsecretInputs{"task": inserted})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "prompt.md"), []byte("replacement"), 0600); err != nil {
		t.Fatal(err)
	}
	opts := ResolveOptions{ContextFiles: map[string]string{"rules": "rules.md"}}
	agent, err := ResolveStep(d, frozen, "plan", opts)
	if err != nil || agent.Prompt != "prompt "+inserted+"\n"+contextText {
		t.Fatalf("wrong resolved frozen prompt: %q, %v", agent.Prompt, err)
	}
	command, err := ResolveStep(d, frozen, "run", opts)
	want := []string{"--label=" + inserted, "", contextText}
	if err != nil || !reflect.DeepEqual(command.Args, want) {
		t.Fatalf("wrong arguments: %q, %v", command.Args, err)
	}
}

func TestResolveErrorsHideValues(t *testing.T) {
	const private = "PRIVATE_VALUE"
	for _, tc := range []struct {
		name, prompt string
		inputs       NonsecretInputs
		options      ResolveOptions
		want         string
	}{
		{"missing input", "{{ inputs.task }}", nil, ResolveOptions{}, "missing template input"},
		{"undeclared input", "{{ inputs.other }}", NonsecretInputs{"other": private}, ResolveOptions{}, "missing template input"},
		{"missing context", "{{ project.context.rules }}", nil, ResolveOptions{}, "unavailable configured project context"},
		{"traversal", "{{ project.context.rules }}", nil, ResolveOptions{ContextFiles: map[string]string{"rules": "../" + private}}, "unavailable configured project context"},
		{"missing file", "{{ project.context.rules }}", nil, ResolveOptions{ContextFiles: map[string]string{"rules": private}}, "could not read project context"},
		{"malformed template", "{{ " + private, nil, ResolveOptions{}, "invalid template reference"},
		{"oversized value", "x{{ inputs.task }}", NonsecretInputs{"task": strings.Repeat("a", MaxInlineBytes)}, ResolveOptions{}, "inline content exceeds"},
		{"binary value", "{{ inputs.task }}", NonsecretInputs{"task": private + "\x00"}, ResolveOptions{}, "UTF-8 without NUL"},
		{"invalid UTF-8", "{{ inputs.task }}", NonsecretInputs{"task": private + "\xff"}, ResolveOptions{}, "UTF-8 without NUL"},
		{"reader failure", "{{ steps.source.outputs.note.content }}", nil, ResolveOptions{
			ReadOutput: func(OutputReference) (string, error) { return "", errors.New(private) },
		}, "could not verify accepted producer output"},
		{"oversized artifact", "{{ steps.source.outputs.note.content }}", nil, ResolveOptions{
			ReadOutput: func(OutputReference) (string, error) { return strings.Repeat("a", MaxInlineBytes+1), nil },
			AllowPath:  func(string, string) bool { return false },
		}, "use .path if the consumer can read the artifact"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := resolutionDefinition()
			frozen := Frozen{Workspace: t.TempDir(), Inputs: tc.inputs, Prompts: map[string][]byte{"use": []byte(tc.prompt)}}
			got, err := ResolveStep(d, frozen, "use", tc.options)
			if err == nil || !strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error(), private) ||
				got.Prompt != "" || got.Args != nil {
				t.Fatalf("unexpected resolution failure: %v", err)
			}
		})
	}
}

func TestResolveProjectContextContainment(t *testing.T) {
	root := t.TempDir()
	outside := filepath.Join(t.TempDir(), "private.md")
	if err := os.WriteFile(outside, []byte("outside"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "rules.md")); err != nil {
		t.Fatal(err)
	}
	frozen := Frozen{Workspace: root, Prompts: map[string][]byte{"use": []byte("{{ project.context.rules }}")}}
	opts := ResolveOptions{ContextFiles: map[string]string{"rules": "rules.md"}}
	if got, err := ResolveStep(resolutionDefinition(), frozen, "use", opts); err == nil || got.Prompt != "" {
		t.Fatal("context symlink escaped workspace")
	}
}

func TestResolveReadsRepeatOnceAndLimitsArgv(t *testing.T) {
	d := resolutionDefinition()
	frozen := Frozen{Prompts: map[string][]byte{
		"use": []byte("{{ steps.source.outputs.note.content }} {{steps.source.outputs.note.content}}"),
	}}
	calls := 0
	opts := ResolveOptions{ReadOutput: func(OutputReference) (string, error) {
		calls++
		return "{{ inputs.task }}", nil
	}}
	if got, err := ResolveStep(d, frozen, "use", opts); err != nil || calls != 1 ||
		got.Prompt != "{{ inputs.task }} {{ inputs.task }}" {
		t.Fatalf("repeated reference read %d times or expanded twice: %v", calls, err)
	}
	d.Steps[1] = Step{ID: "use", Type: Command, Args: []string{strings.Repeat("a", MaxInlineBytes), ""}}
	if got, err := ResolveStep(d, frozen, "use", opts); err != nil || len(got.Args) != 2 {
		t.Fatalf("exact argument byte limit should pass: %v", err)
	}
	d.Steps[1].Args[1] = "x"
	if got, err := ResolveStep(d, frozen, "use", opts); err == nil || got.Args != nil {
		t.Fatal("aggregate argument limit was bypassed")
	}
}

func TestResolveDirectShellArguments(t *testing.T) {
	const ref = "{{ inputs.task }}"
	const value = "printf hello"
	const script = "printf '%s' \"$1\""
	root := t.TempDir()
	for _, tc := range []struct {
		name, executable string
		args, want       []string // nil want means reject the invocation.
	}{
		{"script", "/bin/sh", []string{"-c", ref}, nil},
		{"embedded script", "sh", []string{"-c", "echo " + ref}, nil},
		{"combined flags", "/bin/bash", []string{"-lec", ref}, nil},
		{"trailing flags", "zsh", []string{"-ce", ref}, nil},
		{"option", "sh", []string{ref, script}, nil},
		{"partial option", "bash", []string{"-" + ref, script}, nil},
		{"after option terminator", "sh", []string{"-c", "--", ref}, nil},
		{"option operand", "bash", []string{"-o", "pipefail", "-c", ref}, nil},
		{"filename", "dash", []string{ref}, nil},
		{"other shell", "fish", []string{"-c", ref}, nil},
		{"fixed script", "/bin/sh", []string{"-c", script, "sh", ref, ""}, []string{"-c", script, "sh", value, ""}},
		{"fixed options", "bash", []string{"-o", "pipefail", "-c", script}, []string{"-o", "pipefail", "-c", script}},
		{"fixed combined", "bash", []string{"-ec", script, "bash", ref}, []string{"-ec", script, "bash", value}},
		{"fixed file", "zsh", []string{"-e", "run.sh", ref}, []string{"-e", "run.sh", value}},
		{"ordinary argv", "example", []string{"-c", ref, ""}, []string{"-c", value, ""}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := Definition{Version: 1, Name: "arguments", Inputs: map[string]Input{"task": {Type: "string"}},
				Steps: []Step{{ID: "run", Type: Command, Executable: tc.executable, Args: tc.args}}}
			f, err := Freeze(d, root, NonsecretInputs{"task": value})
			if err != nil {
				t.Fatal(err)
			}
			got, err := ResolveStep(d, f, "run", ResolveOptions{})
			if (err != nil) != (tc.want == nil) || !reflect.DeepEqual(got.Args, tc.want) ||
				(err != nil && strings.Contains(err.Error(), value)) {
				t.Fatalf("unexpected arguments %q or error %v", got.Args, err)
			}
		})
	}
}

func TestResolveBlankAgentPrompt(t *testing.T) {
	for _, tc := range []struct {
		name, prompt, value string
		valid               bool
	}{
		{"optional input", "{{ inputs.task }}", " \t\n", false},
		{"BOM", "{{ inputs.task }}", "\uFEFF \r\n", false},
		{"context", " \n{{ project.context.rules }}", "\uFEFF\u2003", false},
		{"preserve bytes", "{{ inputs.task }}", "\uFEFF  text\r\n", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			if err := os.WriteFile(filepath.Join(root, "rules.md"), []byte(tc.value), 0600); err != nil {
				t.Fatal(err)
			}
			d := Definition{Version: 1, Name: "prompt", Inputs: map[string]Input{"task": {Type: "string"}},
				Steps: []Step{{ID: "use", Type: Agent, Agent: "claude", Prompt: tc.prompt}}}
			f, err := Freeze(d, root, NonsecretInputs{"task": tc.value})
			if err != nil {
				t.Fatal(err)
			}
			got, err := ResolveStep(d, f, "use", ResolveOptions{ContextFiles: map[string]string{"rules": "rules.md"}})
			if tc.valid {
				if err != nil || got.Prompt != tc.value {
					t.Fatalf("valid prompt changed: %q, %v", got.Prompt, err)
				}
			} else if err == nil || !strings.Contains(err.Error(), "blank") || got.Prompt != "" {
				t.Fatalf("expected blank prompt rejection, got %q, %v", got.Prompt, err)
			}
		})
	}
}

func resolutionDefinition() Definition {
	return Definition{
		Inputs: map[string]Input{"task": {Type: "string"}},
		Steps: []Step{
			{ID: "source", Type: Agent, Outputs: map[string]Output{"note": {Source: FinalResponse, Filename: "note.md"}}},
			{ID: "use", Type: Agent},
		},
	}
}
