package engine

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/minhntothex/vela/internal/storage"
	"github.com/minhntothex/vela/internal/workflow"
)

func conditionWorkflow(steps ...workflow.Step) workflow.Definition {
	return workflow.Definition{Version: 1, Name: "conditional", Inputs: map[string]workflow.Input{"task": {Type: "string"}}, Steps: steps}
}

func falseCondition() []workflow.Condition {
	return []workflow.Condition{{Ref: "inputs.task", Test: "absent"}}
}

func TestConditionsAllSkippedAndEmptyOutput(t *testing.T) {
	producer := workflow.Step{ID: "produce", Type: workflow.Command, Executable: "/usr/bin/printf", Args: []string{"unexpected"}, When: falseCondition(), Outputs: map[string]workflow.Output{"out": {Source: workflow.Stdout, Filename: "out"}}}
	t.Run("all skipped", func(t *testing.T) {
		s, root, _ := setupRun(t, conditionWorkflow(producer, workflow.Step{ID: "last", Type: workflow.Command, Executable: "/usr/bin/touch", Args: []string{"marker"}, When: falseCondition()}))
		out, err := s.Run(t.Context(), "run")
		check(t, err)
		c, err := s.Snapshots.LoadCheckpoint(t.Context(), "run")
		check(t, err)
		if out.Status != Completed || c.Status != Completed || c.NextStep != 2 || len(c.Steps[0].Attempts) != 0 || len(c.Steps[1].Attempts) != 0 || c.Conditions["last"].Outcome != storage.ConditionOwnFalse {
			t.Fatalf("checkpoint: %+v", c)
		}
		if _, err := os.Stat(filepath.Join(root, "marker")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("marker: %v", err)
		}
	})
	t.Run("consumer receives empty content", func(t *testing.T) {
		consumer := workflow.Step{ID: "use", Type: workflow.Command, Executable: "/usr/bin/printf", Args: []string{"[%s]", "{{ steps.produce.outputs.out.content }}"}, Outputs: map[string]workflow.Output{"out": {Source: workflow.Stdout, Filename: "out", Required: true}}}
		s, _, _ := setupRun(t, conditionWorkflow(producer, consumer))
		out, err := s.Run(t.Context(), "run")
		check(t, err)
		if out.Status != Completed {
			t.Fatal(out.Status)
		}
		data, err := s.Artifacts.Read(out.Accepted["use"].Outputs["out"])
		check(t, err)
		if string(data) != "[]" {
			t.Fatalf("output %q", data)
		}
	})
}

func TestConditionGateProtection(t *testing.T) {
	for _, tc := range []struct {
		name                 string
		gateWhen, targetWhen []workflow.Condition
		outcome              storage.ConditionOutcome
		dispatch             bool
	}{
		{"own false", falseCondition(), nil, storage.ConditionOwnFalse, true},
		{"target false", nil, falseCondition(), storage.ConditionTargetFalse, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			gate := workflow.Step{ID: "gate", Type: workflow.Approval, Action: "review", Target: "target", When: tc.gateWhen}
			target := workflow.Step{ID: "target", Type: workflow.Command, Executable: "/usr/bin/touch", Args: []string{"marker"}, When: tc.targetWhen}
			s, root, _ := setupRun(t, conditionWorkflow(gate, target))
			calls := 0
			s.Revalidate = func(context.Context, string, string) error { calls++; return errors.New("unexpected review") }
			out, err := s.Run(t.Context(), "run")
			check(t, err)
			c, err := s.Snapshots.LoadCheckpoint(t.Context(), "run")
			check(t, err)
			if out.Status != Completed || c.Conditions["gate"].Outcome != tc.outcome || calls != 0 {
				t.Fatalf("out=%+v checkpoint=%+v calls=%d", out, c, calls)
			}
			_, err = os.Stat(filepath.Join(root, "marker"))
			if tc.dispatch && err != nil || !tc.dispatch && !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("dispatch marker: %v", err)
			}
		})
	}
}

func TestConditionMixedGates(t *testing.T) {
	ctx := t.Context()
	d := conditionWorkflow(
		workflow.Step{ID: "exempt", Type: workflow.Approval, Action: "review", Target: "target", When: falseCondition()},
		workflow.Step{ID: "gate", Type: workflow.Approval, Action: "review", Target: "target"},
		workflow.Step{ID: "target", Type: workflow.Command, Executable: "/usr/bin/touch", Args: []string{"marker"}},
	)
	s, root, _ := setupRun(t, d)
	decisions := Decisions{Store: s.Snapshots, Artifacts: s.Artifacts}
	s.Revalidate = decisions.Revalidate
	out, err := s.Run(ctx, "run")
	check(t, err)
	if out.Status != AwaitingApproval {
		t.Fatal(out.Status)
	}
	if _, err := os.Stat(filepath.Join(root, "marker")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("early dispatch: %v", err)
	}
	gate, err := decisions.OpenGate(ctx, "run", "gate", time.Now().Add(time.Hour))
	check(t, err)
	check(t, decisions.DecideGate(ctx, gate, storage.Approved, ""))
	out, err = s.ContinueAfterGate(ctx, "run")
	check(t, err)
	if out.Status != Completed {
		t.Fatal(out.Status)
	}
	if _, err := os.Stat(filepath.Join(root, "marker")); err != nil {
		t.Fatal(err)
	}
}

func TestConditionResumeBeforeTemplateResolution(t *testing.T) {
	ctx := t.Context()
	producer := workflow.Step{ID: "produce", Type: workflow.Command, Executable: "/usr/bin/printf", Args: []string{"x"}, When: falseCondition(), Outputs: map[string]workflow.Output{"out": {Source: workflow.Stdout, Filename: "out"}}}
	consumer := workflow.Step{ID: "use", Type: workflow.Agent, Agent: "codex", Prompt: "{{ steps.produce.outputs.out.path }}", When: falseCondition()}
	s, _, _ := setupRun(t, conditionWorkflow(producer, consumer))
	_, err := s.Snapshots.StartRun(ctx, "run")
	check(t, err)
	c, err := s.Snapshots.LoadCheckpoint(ctx, "run")
	check(t, err)
	decision := storage.ConditionDecision{Outcome: storage.ConditionOwnFalse, Results: []workflow.ConditionResult{{Ref: "inputs.task", Test: "absent", Match: false}}}
	check(t, s.Snapshots.FinishConditionalPending(ctx, "run", "produce", Skipped, c.LastSequence, decision))
	c, err = s.Snapshots.LoadCheckpoint(ctx, "run")
	check(t, err)
	check(t, s.Snapshots.RequestControl(ctx, "run", storage.PauseRequested, true))
	if err := s.Snapshots.FinishConditionalPending(ctx, "run", "use", Skipped, c.LastSequence, decision); !errors.Is(err, storage.ErrPaused) {
		t.Fatalf("pause: %v", err)
	}
	out, err := s.Resume(ctx, "run")
	check(t, err)
	if out.Status != Completed || len(out.Steps[1].Attempts) != 0 {
		t.Fatal(out)
	}
}

func TestConditionTargetFalseNeverExemptsGate(t *testing.T) {
	ctx := t.Context()
	gate := workflow.Step{ID: "gate", Type: workflow.Approval, Action: "review", Target: "target"}
	target := workflow.Step{ID: "target", Type: workflow.Command, Executable: "/usr/bin/touch", Args: []string{"marker"}, When: []workflow.Condition{{Ref: "inputs.task", Test: "present"}}}
	s, root, _ := setupRun(t, conditionWorkflow(gate, target))
	_, err := s.Snapshots.StartRun(ctx, "run")
	check(t, err)
	c, err := s.Snapshots.LoadCheckpoint(ctx, "run")
	check(t, err)
	decision := storage.ConditionDecision{Outcome: storage.ConditionTargetFalse, Results: []workflow.ConditionResult{{Ref: "inputs.task", Test: "present", Match: false}}}
	check(t, s.Snapshots.FinishConditionalPending(ctx, "run", "gate", Skipped, c.LastSequence, decision))
	check(t, s.Snapshots.FinishPending(ctx, "run", "target", Paused))
	out, err := s.Resume(ctx, "run")
	if !errors.Is(err, ErrReviewRequired) || out.Status != Paused {
		t.Fatalf("target bypassed gate: %v %+v", err, out)
	}
	if _, err := os.Stat(filepath.Join(root, "marker")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("marker: %v", err)
	}
}

func TestConditionMissingOutputIsNotEmpty(t *testing.T) {
	producer := workflow.Step{ID: "produce", Type: workflow.Command, Executable: "/usr/bin/printf", Args: []string{""}, Outputs: map[string]workflow.Output{"out": {Source: workflow.Stdout, Filename: "out"}}}
	consumer := workflow.Step{ID: "use", Type: workflow.Command, Executable: "/usr/bin/touch", Args: []string{"marker"}, When: []workflow.Condition{{Ref: "steps.produce.outputs.out.content", Test: "absent"}}}
	s, root, _ := setupRun(t, conditionWorkflow(producer, consumer))
	out, err := s.Run(t.Context(), "run")
	if err == nil || out.Status != Failed {
		t.Fatalf("missing artifact accepted: %v %+v", err, out)
	}
	if _, err := os.Stat(filepath.Join(root, "marker")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("marker: %v", err)
	}
}
