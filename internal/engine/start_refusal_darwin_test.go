package engine

import (
	"context"
	"strings"
	"testing"

	"github.com/minhntothex/vela/internal/adapters/claude"
	"github.com/minhntothex/vela/internal/executor"
	"github.com/minhntothex/vela/internal/process"
	"github.com/minhntothex/vela/internal/workflow"
)

// startsTwice offers a tool it must not on the first start only.
type startsTwice struct{ starts *int }

func (startsTwice) Probe(context.Context, ...string) (string, []byte, error) { return "", nil, nil }

func (s startsTwice) Run(_ context.Context, _ claude.Request, consume func([]byte) bool) (*int, process.StderrSummary, error) {
	*s.starts++
	tools := `["Bash"]`
	if *s.starts > 1 {
		tools = `[]`
	}
	if consume([]byte(`{"type":"system","subtype":"init","session_id":"s","tools":` + tools + `,"mcp_servers":[],"skills":[]}`)) {
		consume([]byte(`{"type":"result","session_id":"s","subtype":"success","is_error":false,"result":"done"}`))
	}
	if *s.starts == 1 {
		return nil, process.StderrSummary{}, nil // A stopped process reports no code.
	}
	return new(int), process.StderrSummary{}, nil
}

func TestRefusedStartCanRetry(t *testing.T) {
	d := workflow.Definition{Version: 1, Name: "refusal", Inputs: map[string]workflow.Input{"task": {Type: "string"}}, Steps: []workflow.Step{{
		ID: "plan", Type: workflow.Agent, Agent: "claude", Prompt: "plan",
	}}}
	s, _, _ := setupRun(t, d)
	starts := 0
	s.Adapter = func(string, string) executor.Adapter { return claude.Adapter{Transport: startsTwice{&starts}} }
	if _, err := s.Run(t.Context(), "run"); err == nil {
		t.Fatal("refused start succeeded")
	}
	c, err := s.Snapshots.LoadCheckpoint(t.Context(), "run")
	check(t, err)
	if c.Uncertain || !strings.HasPrefix(c.Steps[0].Attempts[0].Reason, "Agent: Claude Code offered tools") {
		t.Fatalf("refusal is not definite: %+v", c)
	}
	_, err = s.Retry(t.Context(), "run", "plan", c.LastSequence)
	check(t, err)
	if c, err = s.Snapshots.LoadCheckpoint(t.Context(), "run"); err != nil || starts != 2 || len(c.Steps[0].Attempts) != 2 {
		t.Fatalf("retry did not run: %d starts, %+v, %v", starts, c, err)
	}
}
