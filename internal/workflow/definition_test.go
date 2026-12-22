package workflow_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/minhntothex/vela/internal/workflow"
)

func sample(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile("../../docs/examples/feature.yaml")
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestSample(t *testing.T) {
	def, err := workflow.Parse(strings.NewReader(sample(t)))
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, step := range def.Steps {
		ids = append(ids, step.ID)
	}
	if def.Version != 1 || def.Inputs["task"] != (workflow.Input{Type: "string", Required: true}) ||
		!slices.Equal(ids, []string{"plan", "implement", "test", "review", "approve", "summary"}) {
		t.Fatalf("unexpected sample version, inputs or steps: %d, %+v, %v", def.Version, def.Inputs, ids)
	}
	wantPrompt := "Inspect the project and propose a testable plan for this task.\nDo not change files. Return the plan in Markdown.\n{{ inputs.task }}\n"
	if step := def.Steps[0]; step.Prompt != wantPrompt || step.Outputs["plan"].Source != workflow.FinalResponse {
		t.Fatalf("plan definition changed: %+v", step)
	}
	if step := def.Steps[1]; step.Agent != "codex" || step.Timeout != 30*time.Minute ||
		step.Retry == nil || step.Retry.MaxAttempts != 1 {
		t.Fatalf("implementation definition changed: %+v", step)
	}
	if !slices.Equal(def.Steps[2].Args, []string{"test", "-v", "./..."}) ||
		!slices.Equal(def.Steps[5].Args, []string{"diff", "--stat"}) {
		t.Fatal("command arguments changed")
	}
	if gate := def.Steps[4]; gate.Target != "summary" ||
		!slices.Equal(gate.Evidence, []string{"steps.test.outputs.results", "steps.review.outputs.report"}) {
		t.Fatalf("approval references changed: %+v", gate)
	}
}

func TestPreserveLiteralValues(t *testing.T) {
	const source = `
version: 1
name: Preserve bytes
inputs:
  work-item: {type: string}
steps:
  - id: plan
    type: agent
    agent: claude
    prompt: |+
        λ {{ inputs.work-item }}X
        {{ project.context.conventions }}

    outputs:
      result:
        source: file
        path: out/draft.md
        filename: draft.md
  - id: command
    type: command
    executable: printf
    args: ['', 'two words', '; echo hi', '$HOME', '{{ steps.plan.outputs.result.path }}']
`
	def, err := workflow.Parse(strings.NewReader(strings.Replace(source, "work-item }}X", "work-item }}  ", 1)))
	if err != nil {
		t.Fatal(err)
	}
	if got := def.Steps[0].Prompt; got != "λ {{ inputs.work-item }}  \n{{ project.context.conventions }}\n\n" {
		t.Fatalf("prompt = %q", got)
	}
	if got := def.Steps[1].Args; !slices.Equal(got, []string{"", "two words", "; echo hi", "$HOME", "{{ steps.plan.outputs.result.path }}"}) {
		t.Fatalf("args = %q", got)
	}
}

func TestRejectLossyYAMLDecoding(t *testing.T) {
	base := sample(t)
	for _, tc := range []struct {
		name, old, replacement, want string
	}{
		{"null argument", "args: [diff, --stat]", "args: [diff, null, --stat]", "args element 2 cannot be null"},
		{"null evidence", "- steps.review.outputs.report", "- null", "evidence element 2 cannot be null"},
		{"null step", "steps:\n", "steps:\n  - null\n", "steps element 1 cannot be null"},
		{"float attempts", "max_attempts: 1", "max_attempts: 1.75", "max_attempts requires a YAML integer"},
		{"float exit code", "args: [diff, --stat]", "args: [diff, --stat]\n    accepted_exit_codes: [0.75]", "accepted_exit_codes requires a YAML integer"},
		{"quoted exit code", "args: [diff, --stat]", "args: [diff, --stat]\n    accepted_exit_codes: ['0']", "accepted_exit_codes requires a YAML integer"},
		{"null exit code", "args: [diff, --stat]", "args: [diff, --stat]\n    accepted_exit_codes: [0, null]", "accepted_exit_codes element 2 cannot be null"},
		{"aliased null evidence",
			"reason: Inspect the test result and review before finishing.\n    evidence:\n      - steps.test.outputs.results\n      - steps.review.outputs.report",
			"reason: &missing null\n    evidence:\n      - steps.test.outputs.results\n      - *missing",
			"evidence element 2 cannot be null"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			source := strings.Replace(base, tc.old, tc.replacement, 1)
			if source == base {
				t.Fatal("mutation did not change sample")
			}
			if _, err := workflow.Parse(strings.NewReader(source)); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want error containing %q", err, tc.want)
			}
		})
	}
}

func TestLossyAliasesAndMerges(t *testing.T) {
	for _, tc := range []struct {
		name, title, extra, want string
	}{
		{"null argument alias", "&value null", "args: [diff, *value, --stat]", "args element 2 cannot be null"},
		{"null step alias", "&value null", "", "steps element 2 cannot be null"},
		{"float exit alias", "&value 0.75", "accepted_exit_codes: [*value]", "accepted_exit_codes requires a YAML integer"},
		{"float retries alias", "&value 1.75", "retry: {max_attempts: *value}", "max_attempts requires a YAML integer"},
		{"merged options", "sample", "<<: [{accepted_exit_codes: [0.75]}]", "accepted_exit_codes requires a YAML integer"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			source := "version: 1\nname: " + tc.title + "\nsteps:\n  - id: command\n    type: command\n    executable: git\n"
			if tc.extra == "" {
				source += "  - *value\n"
			} else {
				source += "    " + tc.extra + "\n"
			}
			if _, err := workflow.Parse(strings.NewReader(source)); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want error containing %q", err, tc.want)
			}
		})
	}
}

func TestExplicitArgvValuesAndIntegerAliases(t *testing.T) {
	const source = `
version: 1
name: Preserve explicit argv
steps:
  - id: command
    type: command
    executable: printf
    args: ['', 'null', &literal 'null', *literal]
    retry: {max_attempts: &one 1}
    accepted_exit_codes: [0, *one]
`
	def, err := workflow.Parse(strings.NewReader(source))
	if err != nil {
		t.Fatal(err)
	}
	step := def.Steps[0]
	if !slices.Equal(step.Args, []string{"", "null", "null", "null"}) ||
		!slices.Equal(step.AcceptedExitCodes, []int{0, 1}) || step.Retry == nil || step.Retry.MaxAttempts != 1 {
		t.Fatalf("explicit values changed: %+v", step)
	}
}

func TestRejectInvalidWorkflow(t *testing.T) {
	base := sample(t)
	for _, tc := range []struct {
		name, old, replacement, want string
	}{
		{"unsupported version", "version: 1", "version: 2", "unsupported workflow version"},
		{"fractional version", "version: 1", "version: 1.5", "version must be an integer"},
		{"multiple documents", base, base + "\n---\nversion: 1\n", "one workflow document"},
		{"unknown field", "agent: claude", "agnent: claude", "field agnent not found"},
		{"duplicate input key", "    required: true", "    required: true\n  task: {type: string}", "already defined"},
		{"duplicate output key", "        filename: plan.md\n        required: true", "        filename: plan.md\n        required: true\n      plan: {source: final_response, filename: other.md}", "already defined"},
		{"duplicate step", "id: implement", "id: plan", "duplicate step ID"},
		{"bad step id", "id: implement", "id: a.b", "invalid ID"},
		{"unknown agent", "agent: codex", "agent: other", "unknown agent"},
		{"unknown input", "{{ inputs.task }}", "{{ inputs.missing }}", "unknown input"},
		{"unknown producer", "steps.plan.outputs.plan.content", "steps.unknown.outputs.plan.content", "unknown producer"},
		{"unknown output", "steps.plan.outputs.plan.content", "steps.plan.outputs.missing.content", "unknown output"},
		{"malformed reference", "steps.plan.outputs.plan.content", "steps.plan.outputs.plan.value", "malformed reference"},
		{"unclosed reference", "{{ inputs.task }}", "{{ inputs.task", "unclosed template"},
		{"bare output in text", "steps.plan.outputs.plan.content", "steps.plan.outputs.plan", "malformed reference"},
		{"forward ref", "steps.plan.outputs.plan.content", "steps.review.outputs.report.content", "must precede"},
		{"self reference", "{{ inputs.task }}", "{{ steps.plan.outputs.plan.content }}", "must precede"},
		{"disabled producer", "id: plan", "id: plan\n    disabled: true", "producer \"plan\" is disabled"},
		{"bad arg reference", "args: [diff, --stat]", "args: [diff, '{{ inputs.missing }}']", "argument 2: unknown input"},
		{"bad template namespace", "{{ inputs.task }}", "{{ env.secret }}", "malformed reference"},
		{"bad output source", "source: final_response", "source: stderr", "unknown source"},
		{"unsafe output filename", "filename: plan.md", "filename: ../plan.md", "relative filename"},
		{"missing source path", "source: final_response", "source: file", "relative workspace path"},
		{"approval to earlier step", "target: summary", "target: review", "later step"},
		{"approval to itself", "target: summary", "target: approve", "later step"},
		{"unknown target", "target: summary", "target: missing", "later step"},
		{"disabled approval", "id: approve", "id: approve\n    disabled: true", "approval cannot be disabled"},
		{"disabled target", "id: summary", "id: summary\n    disabled: true", "enabled agent or command"},
		{"forward evidence", "steps.review.outputs.report\n", "steps.summary.outputs.diff\n", "must precede"},
		{"disabled evidence", "id: review", "id: review\n    disabled: true", "producer \"review\" is disabled"},
		{"unknown evidence output", "steps.review.outputs.report\n", "steps.review.outputs.unknown\n", "unknown output"},
		{"text selector in evidence", "steps.review.outputs.report\n", "steps.review.outputs.report.content\n", "malformed reference"},
		{"input in evidence", "steps.review.outputs.report\n", "inputs.task\n", "malformed reference"},
		{"agent command fields", "agent: codex", "agent: codex\n    executable: git", "agent step cannot"},
		{"no attempts", "max_attempts: 1", "max_attempts: 0", "max_attempts must be positive"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			source := strings.Replace(base, tc.old, tc.replacement, 1)
			if source == base {
				t.Fatal("mutation did not change sample")
			}
			if _, err := workflow.Parse(strings.NewReader(source)); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want error containing %q", err, tc.want)
			}
		})
	}
}

func TestConditionsSample(t *testing.T) {
	data, err := os.ReadFile("../../docs/examples/conditions.yaml")
	if err != nil {
		t.Fatal(err)
	}
	def, err := workflow.Parse(strings.NewReader(string(data)))
	if err != nil {
		t.Fatal(err)
	}
	if def.Inputs["ticket"] != (workflow.Input{Type: "string"}) || len(def.Steps) != 5 {
		t.Fatalf("unexpected sample inputs or steps: %+v", def)
	}
	warnings := def.ConditionalOutputWarnings(nil)
	if !slices.Equal(warnings, []workflow.ConditionalOutputWarning{{Consumer: "checklist", Producer: "intake", Output: "brief"}}) {
		t.Fatalf("warnings: %+v", warnings)
	}
	for _, tc := range []struct {
		step, ref, value string
		run              bool
	}{
		{"intake", "inputs.ticket", "", false},
		{"intake", "inputs.ticket", "  ", false},
		{"intake", "inputs.ticket", "ABC-1", true},
		{"approve_changes", "steps.scan.outputs.changes.content", "clean", false},
		{"approve_changes", "steps.scan.outputs.changes.content", "changed", true},
		{"approve_changes", "steps.scan.outputs.changes.content", "clean\n", true},
	} {
		run, _, err := def.EvaluateConditions(tc.step, func(ref string) (string, error) {
			if ref != tc.ref {
				t.Fatalf("%s reads %s", tc.step, ref)
			}
			return tc.value, nil
		})
		if err != nil || run != tc.run {
			t.Fatalf("%s with %q: run=%v err=%v", tc.step, tc.value, run, err)
		}
	}
}

// The sample's approval depends on the scan printing exactly clean or changed,
// and on failing rather than printing clean when Git fails.
func TestConditionsSampleScan(t *testing.T) {
	for _, name := range []string{"sh", "git"} {
		if _, err := exec.LookPath(name); err != nil {
			t.Skip(name + " is unavailable")
		}
	}
	data, err := os.ReadFile("../../docs/examples/conditions.yaml")
	if err != nil {
		t.Fatal(err)
	}
	def, err := workflow.Parse(strings.NewReader(string(data)))
	if err != nil {
		t.Fatal(err)
	}
	scan := def.Steps[2]
	dir := t.TempDir()
	run := func(executable string, args ...string) (string, error) {
		cmd := exec.Command(executable, args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GIT_CEILING_DIRECTORIES="+filepath.Dir(dir), "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_NOSYSTEM=1")
		out, err := cmd.Output()
		return string(out), err
	}
	if out, err := run(scan.Executable, scan.Args...); err == nil || out != "" {
		t.Fatalf("outside a repository: %q, %v", out, err)
	}
	if _, err := run("git", "init", "--quiet"); err != nil {
		t.Fatal(err)
	}
	if out, err := run(scan.Executable, scan.Args...); err != nil || out != "clean" {
		t.Fatalf("clean repository: %q, %v", out, err)
	}
	if err := os.WriteFile(filepath.Join(dir, "untracked.txt"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := run(scan.Executable, scan.Args...); err != nil || out != "changed" {
		t.Fatalf("changed repository: %q, %v", out, err)
	}
}
