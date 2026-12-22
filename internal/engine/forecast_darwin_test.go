package engine

import (
	"reflect"
	"testing"

	"github.com/minhntothex/vela/internal/storage"
	"github.com/minhntothex/vela/internal/workflow"
)

func when(ref, test string) []workflow.Condition {
	return []workflow.Condition{{Ref: ref, Test: test}}
}

// A value that only a command can supply is never certain, even for absent.
func TestForecastUnknownOutput(t *testing.T) {
	unknown := when("steps.made.outputs.out.content", "absent")
	d := conditionWorkflow(printStep("made", "x", nil), gateStep("gate", "target", unknown),
		touchStep("target", nil), touchStep("next", unknown))
	steps, bypasses := Forecast(d, workflow.Frozen{Inputs: map[string]string{"task": "synthetic"}}, nil, 0)
	if want := []Outlook{WillRun, MaySkip, WillRun, MaySkip}; !reflect.DeepEqual(steps, want) {
		t.Fatal(steps)
	}
	if want := []Bypass{{Gate: 1, Target: 2}}; !reflect.DeepEqual(bypasses, want) {
		t.Fatal(bypasses)
	}
}

// A target value that does not exist when the gate is reached keeps the gate.
func TestForecastGateKeptForLaterProducer(t *testing.T) {
	d := conditionWorkflow(gateStep("gate", "target", nil), printStep("made", "x", nil),
		touchStep("target", when("steps.made.outputs.out.content", "present")))
	s, _, _ := setupRun(t, d)
	steps, _ := Forecast(d, workflow.Frozen{Inputs: map[string]string{"task": "synthetic"}}, nil, 0)
	if want := []Outlook{WillRun, WillRun, MaySkip}; !reflect.DeepEqual(steps, want) {
		t.Fatal(steps)
	}
	out, err := s.Run(t.Context(), "run")
	check(t, err)
	if out.Status != AwaitingApproval {
		t.Fatal(out.Status)
	}
}

// Every certain answer must match what a real run records and does.
func TestForecastMatchesRun(t *testing.T) {
	skippedOutput := "steps.skipped.outputs.out.content"
	unknownThenFalse := []workflow.Condition{{Ref: "steps.made.outputs.out.content", Test: "present"}, {Ref: "inputs.task", Test: "absent"}}
	for name, steps := range map[string][]workflow.Step{
		"inputs": {touchStep("a", trueCondition()), touchStep("b", falseCondition()),
			gateStep("gate", "c", falseCondition()), touchStep("c", nil)},
		"skipped producer": {printStep("skipped", "x", falseCondition()), touchStep("a", when(skippedOutput, "absent")),
			touchStep("b", when(skippedOutput, "present"))},
		"gate for skipped target": {printStep("skipped", "x", falseCondition()), gateStep("gate", "a", nil),
			touchStep("a", when(skippedOutput, "present"))},
		"false after unknown": {printStep("made", "x", nil), touchStep("a", unknownThenFalse)},
		"unknown":             {printStep("made", "x", nil), touchStep("a", when("steps.made.outputs.out.content", "absent"))},
	} {
		t.Run(name, func(t *testing.T) {
			d := conditionWorkflow(steps...)
			s, root, _ := setupRun(t, d)
			snap, err := s.Snapshots.LoadRunSnapshot(t.Context(), "run")
			check(t, err)
			outlooks, bypasses := Forecast(d, snap.Frozen, nil, 0)
			out, err := s.Run(t.Context(), "run")
			check(t, err)
			if out.Status != Completed {
				t.Fatal(out.Status)
			}
			c := checkpoint(t, &s)
			for i, outlook := range outlooks {
				step := d.Steps[i]
				if outlook == MaySkip {
					continue
				}
				if (c.Steps[i].Status == Skipped) != (outlook == WillSkip) {
					t.Fatalf("%s: forecast %s, run %s", step.ID, outlook, c.Steps[i].Status)
				}
				if outlook == WillRun && step.Type == workflow.Command && step.Outputs == nil && !ran(t, root, step.ID) {
					t.Fatalf("%s did not run", step.ID)
				}
			}
			for _, bypass := range bypasses {
				if gate := d.Steps[bypass.Gate].ID; bypass.Certain && c.Conditions[gate].Outcome != storage.ConditionOwnFalse {
					t.Fatalf("%s was not exempt", gate)
				}
			}
		})
	}
}

// Saved decisions win, and earlier steps without one are not evaluated.
func TestForecastSavedDecisions(t *testing.T) {
	d := conditionWorkflow(touchStep("a", falseCondition()), gateStep("gate", "c", trueCondition()),
		touchStep("b", falseCondition()), touchStep("c", nil))
	saved := map[string]storage.ConditionDecision{"gate": {Outcome: storage.ConditionOwnFalse}}
	steps, bypasses := Forecast(d, workflow.Frozen{Inputs: map[string]string{"task": "synthetic"}}, saved, 2)
	if want := []Outlook{WillRun, WillSkip, WillSkip, WillRun}; !reflect.DeepEqual(steps, want) {
		t.Fatal(steps)
	}
	if want := []Bypass{{Gate: 1, Target: 3, Certain: true}}; !reflect.DeepEqual(bypasses, want) {
		t.Fatal(bypasses)
	}
}
