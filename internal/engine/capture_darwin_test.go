package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/minhntothex/vela/internal/executor"
	"github.com/minhntothex/vela/internal/workflow"
)

func TestStdoutLimitOnlyForPublishedStdout(t *testing.T) {
	for _, tc := range []struct {
		sources []workflow.OutputSource
		want    int
	}{
		{[]workflow.OutputSource{workflow.Stdout}, 1 << 20},
		{[]workflow.OutputSource{workflow.File, workflow.FinalLine}, 1 << 20},
		{[]workflow.OutputSource{workflow.File}, 0},
		{nil, 0},
	} {
		step := workflow.Step{Outputs: map[string]workflow.Output{}}
		for i, source := range tc.sources {
			step.Outputs[strconv.Itoa(i)] = workflow.Output{Source: source}
		}
		if got := stdoutLimit(step, 1<<20); got != tc.want {
			t.Errorf("%v: limit %d, want %d", tc.sources, got, tc.want)
		}
	}
}

// setupRun opens its artifact store with a 1 MiB limit.
func TestCommandArtifactAtStoreLimit(t *testing.T) {
	for _, size := range []int{64<<10 + 1, 1<<20 - 1, 1 << 20, 1<<20 + 1} {
		t.Run(strconv.Itoa(size), func(t *testing.T) {
			s, _, _ := setupRun(t, workflow.Definition{Version: 1, Name: "capture", Inputs: map[string]workflow.Input{"task": {Type: "string"}},
				Steps: []workflow.Step{{ID: "diff", Type: workflow.Command, Executable: "/bin/sh",
					Args:    []string{"-c", fmt.Sprintf(`head -c %d /dev/zero | tr '\0' x`, size)},
					Outputs: map[string]workflow.Output{"diff": {Source: workflow.Stdout, Filename: "diff", Required: true}}}}})
			out, runErr := s.Run(t.Context(), "run")
			c, err := s.Snapshots.LoadCheckpoint(t.Context(), "run")
			check(t, err)
			if size > 1<<20 {
				if runErr == nil || c.Uncertain || c.Steps[0].Attempts[0].Reason != "truncated output" || len(c.Artifacts) != 0 {
					t.Fatalf("over the limit: %v %+v", runErr, c)
				}
				return
			}
			check(t, runErr)
			data, err := s.Artifacts.Read(out.Accepted["diff"].Outputs["diff"])
			check(t, err)
			if len(data) != size {
				t.Fatalf("stored %d bytes, want %d", len(data), size)
			}
		})
	}
}

// diffFixture returns about size bytes of text that JSON has to escape.
func diffFixture(size int) string {
	var b strings.Builder
	b.WriteString("diff --git a/PRIVATE_DIFF_MARKER b/PRIVATE_DIFF_MARKER\n")
	for i := 0; b.Len() < size; i++ {
		fmt.Fprintf(&b, "+\tif a < b && c > d { say(\"é λ\", `%d`) } // \\n stays literal\n", i)
	}
	return b.String()
}

// diffFlow prints the fixture from outside the workspace, then feeds it to next.
func diffFlow(t *testing.T, diff string, next workflow.Step) workflow.Definition {
	t.Helper()
	file := filepath.Join(t.TempDir(), "changes.diff")
	check(t, os.WriteFile(file, []byte(diff), 0600))
	return workflow.Definition{Version: 1, Name: "capture", Inputs: map[string]workflow.Input{"task": {Type: "string"}}, Steps: []workflow.Step{
		{ID: "diff", Type: workflow.Command, Executable: "/bin/cat", Args: []string{file},
			Outputs: map[string]workflow.Output{"diff": {Source: workflow.Stdout, Filename: "changes.diff", Required: true}}},
		next,
	}}
}

func TestLargeDiffReachesPromptUnchanged(t *testing.T) {
	diff := diffFixture(200 << 10)
	s, _, _ := setupRun(t, diffFlow(t, diff, workflow.Step{ID: "review", Type: workflow.Agent, Agent: "claude",
		Prompt: "Review:\n{{ steps.diff.outputs.diff.content }}"}))
	var prompt string
	s.Adapter = func(string, string) executor.Adapter {
		return scriptedAgent{run: func(_ context.Context, a executor.Attempt, emit func(executor.Event)) error {
			prompt = a.Prompt
			emit(executor.Event{Key: a.Key, Kind: executor.Terminal, Result: executor.Result{Status: executor.Completed, FinalResponse: "done"}})
			return nil
		}}
	}
	out, err := s.Run(t.Context(), "run")
	check(t, err)
	if prompt != "Review:\n"+diff {
		t.Fatalf("prompt has %d bytes, diff %d", len(prompt), len(diff))
	}
	encoded, err := json.Marshal(prompt)
	check(t, err)
	t.Logf("diff %d bytes, prompt as a JSON string %d bytes", len(diff), len(encoded))

	c, err := s.Snapshots.LoadCheckpoint(t.Context(), "run")
	check(t, err)
	detail, err := s.Snapshots.LoadRunDetail(t.Context(), "run")
	check(t, err)
	events, err := s.Snapshots.EventsAfter(t.Context(), "run", 0)
	check(t, err)
	records, err := json.Marshal([]any{out, c, detail, events})
	check(t, err)
	if strings.Contains(string(records), "PRIVATE_DIFF_MARKER") || len(records) > 16<<10 {
		t.Fatalf("run records carry the output: %d bytes", len(records))
	}
}

func TestLargeDiffAsCommandArgument(t *testing.T) {
	consume := workflow.Step{ID: "consume", Type: workflow.Command, Executable: "/bin/sh",
		Args: []string{"-c", `printf %s "$1" > got`, "sh", "{{ steps.diff.outputs.diff.content }}"}}

	t.Run("200 KiB arrives unchanged", func(t *testing.T) {
		diff := diffFixture(200 << 10)
		s, root, _ := setupRun(t, diffFlow(t, diff, consume))
		_, err := s.Run(t.Context(), "run")
		check(t, err)
		got, err := os.ReadFile(filepath.Join(root, "got"))
		check(t, err)
		if string(got) != diff {
			t.Fatalf("argument has %d bytes, diff %d", len(got), len(diff))
		}
	})

	// Within Vela's limit on resolved arguments, but macOS counts the arguments
	// and the environment together, so the process never starts.
	t.Run("too long to start", func(t *testing.T) {
		// The child inherits this, so the total is over the limit in any environment.
		t.Setenv("VELA_TEST_PADDING", strings.Repeat("x", 8<<10))
		diff := strings.Repeat("x", 1<<20-1024)
		s, root, _ := setupRun(t, diffFlow(t, diff, consume))
		_, runErr := s.Run(t.Context(), "run")
		if runErr == nil || !strings.Contains(runErr.Error(), "argument list too long") || strings.Contains(runErr.Error(), "xxxx") {
			t.Fatalf("start: %.200v", runErr)
		}
		c, err := s.Snapshots.LoadCheckpoint(t.Context(), "run")
		check(t, err)
		if !c.Uncertain || c.Steps[1].Attempts[0].Reason != "failed" {
			t.Fatalf("checkpoint: %+v", c.Steps)
		}
		if _, err := os.Stat(filepath.Join(root, "got")); !os.IsNotExist(err) {
			t.Fatalf("command ran: %v", err)
		}
	})
}
