package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/minhntothex/vela/internal/artifacts"
	"github.com/minhntothex/vela/internal/executor"
	"github.com/minhntothex/vela/internal/storage"
	"github.com/minhntothex/vela/internal/workflow"
)

// verdictFlow runs "after" on PASS and "repeat" on CHANGES, each leaving a
// marker file with its own name.
func verdictFlow(review workflow.Step) workflow.Definition {
	when := func(id, value string) workflow.Step {
		return workflow.Step{ID: id, Type: workflow.Command, Executable: "/usr/bin/touch", Args: []string{id},
			When: []workflow.Condition{{Ref: "steps.review.outputs.verdict.content", Test: "equals", Value: &value}}}
	}
	return workflow.Definition{Version: 1, Name: "verdict", Inputs: map[string]workflow.Input{"task": {Type: "string"}},
		Steps: []workflow.Step{review, when("after", "PASS"), when("repeat", "CHANGES")}}
}

var verdictOutput = workflow.Output{Source: workflow.FinalLine, Filename: "verdict.txt", Required: true, Values: []string{"CHANGES", "PASS"}}

func markers(t *testing.T, root string) string {
	t.Helper()
	var found []string
	for _, name := range []string{"after", "repeat"} {
		if _, err := os.Stat(filepath.Join(root, name)); err == nil {
			found = append(found, name)
		}
	}
	return strings.Join(found, " ")
}

func TestAgentVerdictRetryConditionAndRerun(t *testing.T) {
	const rejected = "PRIVATE_REJECTED_VERDICT"
	s, root, _ := setupRun(t, verdictFlow(workflow.Step{ID: "review", Type: workflow.Agent, Agent: "codex", Prompt: "review",
		Outputs: map[string]workflow.Output{
			"report":  {Source: workflow.FinalResponse, Filename: "review.md", Required: true},
			"verdict": verdictOutput,
		}}))
	calls := 0
	s.Adapter = func(string, string) executor.Adapter {
		return scriptedAgent{run: func(_ context.Context, a executor.Attempt, emit func(executor.Event)) error {
			calls++
			response := "notes\n" + rejected
			if calls > 1 {
				response = "review\r\n PASS \r\n\r\n"
			}
			emit(executor.Event{Key: a.Key, Kind: executor.Terminal, Result: executor.Result{Status: executor.Completed, FinalResponse: response}})
			return nil
		}}
	}
	var logged []artifacts.LogEntry
	s.OnLog = func(_ executor.AttemptKey, entry artifacts.LogEntry) { logged = append(logged, entry) }

	out, runErr := s.Run(t.Context(), "run")
	if runErr == nil {
		t.Fatal("unknown verdict accepted")
	}
	c, err := s.Snapshots.LoadCheckpoint(t.Context(), "run")
	check(t, err)
	if c.Uncertain || c.Steps[0].Attempts[0].Reason != "invalid verdict" || len(c.Artifacts) != 0 || markers(t, root) != "" {
		t.Fatalf("checkpoint %+v, markers %q", c, markers(t, root))
	}
	detail, err := s.Snapshots.LoadRunDetail(t.Context(), "run")
	check(t, err)
	events, err := s.Snapshots.EventsAfter(t.Context(), "run", 0)
	check(t, err)
	page, err := s.Artifacts.ReadLogs(executor.AttemptKey{RunID: "run", StepID: "review", AttemptID: c.Steps[0].Attempts[0].ID}, artifacts.LogReadOptions{})
	check(t, err)
	written, err := json.Marshal([]any{out, c, detail, events, page, logged, runErr.Error()})
	check(t, err)
	if strings.Contains(string(written), rejected) {
		t.Fatalf("rejected line was written: %s", written)
	}

	out, err = s.Retry(t.Context(), "run", "review", c.LastSequence)
	check(t, err)
	if out.Status != Completed || calls != 2 || markers(t, root) != "after" {
		t.Fatalf("retry %+v, calls %d, markers %q", out, calls, markers(t, root))
	}
	data, err := s.Artifacts.Read(out.Accepted["review"].Outputs["verdict"])
	check(t, err)
	if string(data) != "PASS" {
		t.Fatalf("stored verdict %q", data)
	}

	// A linked rerun reads the verdict copied from the parent.
	c, err = s.Snapshots.LoadCheckpoint(t.Context(), "run")
	check(t, err)
	child, err := s.Rerun(t.Context(), storage.RerunRequest{ParentID: "run", RunID: "child", StepID: "after", Sequence: c.LastSequence})
	check(t, err)
	if child.Status != Completed || child.Steps[1].Status != Completed || child.Steps[2].Status != Skipped || calls != 2 {
		t.Fatalf("rerun %+v, calls %d", child, calls)
	}
}

func TestCommandVerdictSelectsBranch(t *testing.T) {
	for _, tc := range []struct{ verdict, marker string }{{"PASS", "after"}, {"CHANGES", "repeat"}} {
		t.Run(tc.verdict, func(t *testing.T) {
			// Stderr ends with another listed value, which must not count.
			script := `printf 'review\n` + tc.verdict + `\n\n'; echo CHANGES >&2; echo PASS >&2`
			s, root, _ := setupRun(t, verdictFlow(workflow.Step{ID: "review", Type: workflow.Command, Executable: "/bin/sh", Args: []string{"-c", script},
				Outputs: map[string]workflow.Output{"verdict": verdictOutput}}))
			out, err := s.Run(t.Context(), "run")
			check(t, err)
			data, err := s.Artifacts.Read(out.Accepted["review"].Outputs["verdict"])
			check(t, err)
			if out.Status != Completed || string(data) != tc.verdict || markers(t, root) != tc.marker {
				t.Fatalf("status %s, verdict %q, markers %q", out.Status, data, markers(t, root))
			}
		})
	}
}

// printedBefore prints size bytes, then a line with a passing verdict.
func printedBefore(size int) workflow.Definition {
	script := fmt.Sprintf(`head -c %d /dev/zero | tr '\0' x; printf '\nPASS\n'`, size)
	return verdictFlow(workflow.Step{ID: "review", Type: workflow.Command, Executable: "/bin/sh", Args: []string{"-c", script},
		Outputs: map[string]workflow.Output{"verdict": verdictOutput}})
}

func TestLongCommandVerdict(t *testing.T) {
	s, root, _ := setupRun(t, printedBefore(200<<10))
	out, err := s.Run(t.Context(), "run")
	check(t, err)
	if out.Status != Completed || markers(t, root) != "after" {
		t.Fatalf("status %s, markers %q", out.Status, markers(t, root))
	}
}

func TestTruncatedCommandVerdict(t *testing.T) {
	s, root, _ := setupRun(t, printedBefore(1<<20))
	_, err := s.Run(t.Context(), "run")
	if !errors.Is(err, artifacts.OutputTruncated) {
		t.Fatalf("truncated verdict: %v", err)
	}
	c, err := s.Snapshots.LoadCheckpoint(t.Context(), "run")
	check(t, err)
	if c.Uncertain || c.Steps[0].Attempts[0].Reason != "truncated output" || len(c.Artifacts) != 0 || markers(t, root) != "" {
		t.Fatalf("checkpoint %+v, markers %q", c, markers(t, root))
	}
}
