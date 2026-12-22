package app

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/minhntothex/vela/internal/storage"
	"github.com/minhntothex/vela/internal/workflow"
)

func TestLegacyReviewDigestBytes(t *testing.T) {
	d := workflow.Definition{Version: 1, Name: "legacy", Steps: []workflow.Step{{ID: "run", Type: workflow.Command, Executable: "echo"}}}
	w := Workflow{ID: "workflow", VersionID: "version", Definition: d}
	data, err := json.Marshal([]any{int64(1), storage.Project{ID: "project"}, w, "/workspace", uint64(1), uint64(2), map[string][]byte{}, map[string]workflow.ContextReference{}, time.Duration(0)})
	if err != nil {
		t.Fatal(err)
	}
	if got := fmt.Sprintf("%x", sha256.Sum256(data)); got != "c56a2ab564b221d48f95915a9bb20c6de4a9a1ffd4f9986792c3f899407fd893" {
		t.Fatalf("legacy review digest changed: %s", got)
	}
}

func TestLegacyExampleCanonicalBytes(t *testing.T) {
	d, err := workflow.Parse(strings.NewReader(sample(t)))
	if err != nil {
		t.Fatal(err)
	}
	data, err := workflow.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	const expected = `version: 1
name: Plan, implement, and review a Go change
inputs:
    task:
        type: string
        required: true
steps:
    - id: plan
      type: agent
      outputs:
        plan:
            source: final_response
            filename: plan.md
            required: true
      agent: claude
      prompt: |
        Inspect the project and propose a testable plan for this task.
        Do not change files. Return the plan in Markdown.
        {{ inputs.task }}
    - id: implement
      type: agent
      timeout: 30m0s
      retry:
        max_attempts: 1
      agent: codex
      prompt: |
        Implement the following plan with tests. Do not commit or push.
        {{ steps.plan.outputs.plan.content }}
    - id: test
      type: command
      outputs:
        results:
            source: stdout
            filename: tests.txt
            required: true
      executable: go
      args:
        - test
        - -v
        - ./...
    - id: review
      type: agent
      outputs:
        report:
            source: final_response
            filename: review.md
            required: true
      agent: claude
      prompt: |
        Review the workspace changes against the plan. Do not edit files.
        Identify blocking issues and missing tests.
        Plan:
        {{ steps.plan.outputs.plan.content }}
        Test output:
        {{ steps.test.outputs.results.content }}
    - id: approve
      type: approval
      action: Show the local diff summary
      target: summary
      reason: Inspect the test result and review before finishing.
      evidence:
        - steps.test.outputs.results
        - steps.review.outputs.report
    - id: summary
      type: command
      executable: git
      args:
        - diff
        - --stat
`
	if string(data) != expected {
		t.Fatalf("legacy YAML changed: %q", data)
	}
}

func TestLegacyConditionsExampleCanonicalBytes(t *testing.T) {
	source, err := os.ReadFile("../../docs/examples/conditions.yaml")
	if err != nil {
		t.Fatal(err)
	}
	d, err := workflow.Parse(strings.NewReader(string(source)))
	if err != nil {
		t.Fatal(err)
	}
	data, err := workflow.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	const expected = `version: 1
name: Optional ticket and change review
inputs:
    ticket:
        type: string
steps:
    - id: intake
      type: agent
      outputs:
        brief:
            source: final_response
            filename: brief.md
            required: true
      when:
        - ref: inputs.ticket
          test: present
      agent: claude
      prompt: |
        Summarize what this ticket asks for. Return the summary in Markdown.
        {{ inputs.ticket }}
    - id: checklist
      type: agent
      outputs:
        checklist:
            source: final_response
            filename: checklist.md
            required: true
      agent: claude
      prompt: |
        Write a short checklist for reviewing local changes before a commit.
        Use the ticket brief below if there is one. If nothing follows, write a general checklist.
        {{ steps.intake.outputs.brief.content }}
    - id: scan
      type: command
      outputs:
        changes:
            source: stdout
            filename: changes.txt
            required: true
      executable: sh
      args:
        - -c
        - |
          found=$(git --no-optional-locks status --porcelain --untracked-files=normal) || exit 1
          if [ -z "$found" ]; then printf clean; else printf changed; fi
    - id: approve_changes
      type: approval
      when:
        - ref: steps.scan.outputs.changes.content
          test: not_equals
          value: clean
      action: Show the local diff summary
      target: summary
      reason: The workspace has local changes.
      evidence:
        - steps.checklist.outputs.checklist
    - id: summary
      type: command
      executable: git
      args:
        - diff
        - --stat
`
	if string(data) != expected {
		t.Fatalf("legacy conditions YAML changed: %q", data)
	}
}

func TestLegacySnapshotBytes(t *testing.T) {
	d := workflow.Definition{Version: 1, Name: "legacy", Steps: []workflow.Step{{ID: "run", Type: workflow.Command, Executable: "echo"}}}
	snapshot := storage.RunSnapshot{RunID: "run", Version: storage.WorkflowVersion{ID: "version", WorkflowID: "workflow", Definition: d}}
	data, err := json.Marshal(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	const expected = `{"RunID":"run","Version":{"ID":"version","WorkflowID":"workflow","Definition":{"Version":1,"Name":"legacy","Inputs":null,"Steps":[{"ID":"run","Type":"command","Disabled":false,"Timeout":0,"Retry":null,"Outputs":null,"Agent":"","Profile":"","Prompt":"","PromptFile":"","Executable":"echo","Args":null,"AcceptedExitCodes":null,"Action":"","Target":"","Reason":"","Evidence":null}]}},"Frozen":{"Workspace":"","Inputs":null,"Prompts":null}}`
	if string(data) != expected {
		t.Fatalf("legacy snapshot changed: %s", data)
	}
}

func TestLegacyOutputJSONBytes(t *testing.T) {
	out := workflow.Output{Source: workflow.Stdout, Filename: "result.txt", Required: true}
	data, err := json.Marshal(out)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != `{"Source":"stdout","Filename":"result.txt","Path":"","Required":true}` {
		t.Fatalf("legacy output changed: %s", data)
	}
}

func TestLegacyDecisionDigestBytes(t *testing.T) {
	d := workflow.Definition{Version: 1, Name: "legacy", Steps: []workflow.Step{{ID: "run", Type: workflow.Command, Executable: "echo"}}}
	definition, err := workflow.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	binding := struct {
		RunID, StepID, VersionID string
		DefinitionDigest         [32]byte
		Sequence                 int64
		Outcome                  storage.ConditionOutcome
		Results                  []byte
		SourceRun                string
		SourceDigest             []byte
	}{RunID: "run", StepID: "step", VersionID: "version", DefinitionDigest: sha256.Sum256(definition), Sequence: 1}
	data, err := json.Marshal(binding)
	if err != nil {
		t.Fatal(err)
	}
	if got := fmt.Sprintf("%x", sha256.Sum256(data)); got != "da1b36cb202a0526e3f5adee37f74dfdaed15e1c8ef7ddb1f00c25e983e0dd58" {
		t.Fatalf("legacy decision digest changed: %s", got)
	}
}
