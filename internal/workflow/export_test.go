package workflow_test

import (
	"bytes"
	"reflect"
	"strings"
	"testing"

	"github.com/minhntothex/vela/internal/workflow"
)

func TestSemanticYAMLRoundTrip(t *testing.T) {
	sources := []string{
		sample(t),
		`version: 1
name: Literal values
inputs:
  task: {type: string, required: true}
steps:
  - id: agent
    type: agent
    agent: codex
    disabled: true
    prompt_file: notes/prompt.md
    profile: review
    timeout: 1m
    retry: {max_attempts: 2}
    outputs:
      note: {source: file, filename: note.md, path: generated.md}
  - id: command
    type: command
    executable: printf
    args: ['', 'null', 'two words', '$HOME', '{{ inputs.task }}']
    accepted_exit_codes: [0, 42]
`,
	}
	for _, source := range sources {
		def, err := workflow.Parse(strings.NewReader(source))
		if err != nil {
			t.Fatal(err)
		}
		exported, err := workflow.Marshal(def)
		if err != nil {
			t.Fatal(err)
		}
		again, err := workflow.Parse(bytes.NewReader(exported))
		if err != nil || !reflect.DeepEqual(def, again) {
			t.Fatalf("round trip changed the definition: %v", err)
		}
	}
	if _, err := workflow.Marshal(workflow.Definition{Version: 99}); err == nil {
		t.Fatal("cannot export unsupported schema")
	}
}
