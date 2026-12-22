package engine

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/minhntothex/vela/internal/executor"
	"github.com/minhntothex/vela/internal/storage"
	"github.com/minhntothex/vela/internal/workflow"
	"github.com/minhntothex/vela/internal/workspace"
)

func TestEmptyOutputCanRetry(t *testing.T) {
	d := workflow.Definition{Version: 1, Name: "output", Inputs: map[string]workflow.Input{"task": {Type: "string"}}, Steps: []workflow.Step{{
		ID: "command", Type: workflow.Command, Executable: "/usr/bin/printf", Args: []string{""},
		Outputs: map[string]workflow.Output{"result": {Source: workflow.Stdout, Filename: "result", Required: true}},
	}}}
	s, _, _ := setupRun(t, d)
	if _, err := s.Run(t.Context(), "run"); err == nil {
		t.Fatal("empty output accepted")
	}
	c, err := s.Snapshots.LoadCheckpoint(t.Context(), "run")
	check(t, err)
	if c.Uncertain || len(c.Artifacts) != 0 || c.Steps[0].Attempts[0].Reason != "empty output" {
		t.Fatalf("unsafe output failure: %+v", c)
	}
	_, err = s.Retry(t.Context(), "run", "command", c.LastSequence)
	if errors.Is(err, ErrUnknownOutcome) {
		t.Fatalf("clean output failure cannot be retried: %v", err)
	}
	c, err = s.Snapshots.LoadCheckpoint(t.Context(), "run")
	check(t, err)
	if len(c.Steps[0].Attempts) != 2 {
		t.Fatalf("retry did not dispatch: %+v", c)
	}
}

func TestOutputFailureRerunAndFingerprint(t *testing.T) {
	d := workflow.Definition{Version: 1, Name: "output", Inputs: map[string]workflow.Input{"task": {Type: "string"}}, Steps: []workflow.Step{{
		ID: "command", Type: workflow.Command, Executable: "/bin/sh", Args: []string{"-c", "printf changed > marker"},
		Outputs: map[string]workflow.Output{"result": {Source: workflow.Stdout, Filename: "result", Required: true}},
	}}}
	s, root, _ := setupRun(t, d)
	if _, err := s.Run(t.Context(), "run"); err == nil {
		t.Fatal("empty output accepted")
	}
	c, err := s.Snapshots.LoadCheckpoint(t.Context(), "run")
	check(t, err)
	fingerprint, err := workspace.Capture(t.Context(), root)
	check(t, err)
	if c.Uncertain || c.Workspace != fingerprint || len(c.Artifacts) != 0 {
		t.Fatalf("checkpoint: %+v", c)
	}
	child, err := s.Rerun(t.Context(), storage.RerunRequest{ParentID: "run", RunID: "child", StepID: "command", Sequence: c.LastSequence})
	if err == nil || errors.Is(err, ErrUnknownOutcome) || len(child.Steps[0].Attempts) != 1 {
		t.Fatalf("rerun: %+v %v", child, err)
	}
}

func TestOutputFailureAutoRetryRepeatable(t *testing.T) {
	d := workflow.Definition{Version: 1, Name: "output", Inputs: map[string]workflow.Input{"task": {Type: "string"}}, Steps: []workflow.Step{{
		ID: "command", Type: workflow.Command, Executable: "/usr/bin/printf", Args: []string{""}, Retry: &workflow.Retry{MaxAttempts: 2},
		Outputs: map[string]workflow.Output{"result": {Source: workflow.Stdout, Filename: "result", Required: true}},
	}}}
	s, _, _ := setupRun(t, d)
	s.Repeatable = func(string, string) bool { return true }
	out, err := s.Run(t.Context(), "run")
	if err == nil || len(out.Steps[0].Attempts) != 2 {
		t.Fatalf("automatic attempts: %+v %v", out, err)
	}
	for _, attempt := range out.Steps[0].Attempts {
		if attempt.Reason != "empty output" {
			t.Fatal(attempt)
		}
	}
}

func TestOutputFailureWithFailedWorkspaceScanIsUncertain(t *testing.T) {
	d := workflow.Definition{Version: 1, Name: "output", Inputs: map[string]workflow.Input{"task": {Type: "string"}}, Steps: []workflow.Step{{
		ID: "command", Type: workflow.Command, Executable: "/usr/bin/printf", Args: []string{""},
		Outputs: map[string]workflow.Output{"result": {Source: workflow.Stdout, Filename: "result", Required: true}},
	}}}
	s, _, _ := setupRun(t, d)
	s.ScanTimeout = time.Nanosecond
	if _, err := s.Run(t.Context(), "run"); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("scan: %v", err)
	}
	c, err := s.Snapshots.LoadCheckpoint(t.Context(), "run")
	check(t, err)
	if !c.Uncertain || c.Steps[0].Attempts[0].Reason != "timeout" {
		t.Fatalf("scan checkpoint: %+v", c)
	}
}

func TestOutputCancellationBeforeValidation(t *testing.T) {
	d := workflow.Definition{Version: 1, Name: "output", Inputs: map[string]workflow.Input{"task": {Type: "string"}}, Steps: []workflow.Step{{
		ID: "agent", Type: workflow.Agent, Agent: "codex", Prompt: "test",
		Outputs: map[string]workflow.Output{"result": {Source: workflow.FinalResponse, Filename: "result", Required: true}},
	}}}
	s, _, _ := setupRun(t, d)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	s.Adapter = func(string, string) executor.Adapter {
		return scriptedAgent{run: func(_ context.Context, attempt executor.Attempt, emit func(executor.Event)) error {
			cancel()
			emit(executor.Event{Key: attempt.Key, Kind: executor.Terminal, Result: executor.Result{Status: executor.Completed, FinalResponse: ""}})
			return nil
		}}
	}
	_, err := s.Run(ctx, "run")
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("cancellation: %v", err)
	}
	c, err := s.Snapshots.LoadCheckpoint(t.Context(), "run")
	check(t, err)
	if c.Status != Cancelled || c.Steps[0].Attempts[0].Reason != "cancelled" || len(c.Artifacts) != 0 {
		t.Fatalf("checkpoint: %+v", c)
	}
}
