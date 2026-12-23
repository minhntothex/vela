package engine

import (
	"fmt"
	"reflect"
	"slices"
	"testing"

	"github.com/minhntothex/vela/internal/storage"
	"github.com/minhntothex/vela/internal/workflow"
)

func compareForecast(t *testing.T, d workflow.Definition, frozen workflow.Frozen, saved map[string]storage.ConditionDecision, from int) ([]Outlook, []Bypass) {
	t.Helper()
	got, bypasses := Forecast(d, frozen, saved, from)
	want, oldBypasses := forecast(d, frozen, saved, from, false)
	if !reflect.DeepEqual(got, want) || !reflect.DeepEqual(bypasses, oldBypasses) {
		t.Fatalf("forecast differs: got %v %v, want %v %v", got, bypasses, want, oldBypasses)
	}
	return got, bypasses
}

func TestForecastMatchesLegacyForRounds(t *testing.T) {
	for _, rounds := range []int{2, 3, 10} {
		d := loopWorkflow(t.TempDir(), 2, false)
		d.Inputs = map[string]workflow.Input{"x": {Type: "string"}}
		d.Steps[0].When = when("inputs.x", "present")
		// After the loop: one value known at the start and one that is not.
		d.Steps[2].When = append(when("inputs.x", "present"), when("steps.check.outputs.verdict.content", "present")...)
		d.Steps = append([]workflow.Step{
			gateStep("exempt", "done", when("inputs.x", "absent")),
			gateStep("gate", "done", nil),
		}, d.Steps...)
		d.Loops[0].MaxRounds = rounds
		expanded, err := workflow.Expand(d)
		check(t, err)
		saved := map[string]storage.ConditionDecision{
			"exempt":   {Outcome: storage.ConditionOwnFalse},
			"work":     {Outcome: storage.ConditionRun},
			"work-r2":  {Outcome: storage.ConditionOwnFalse},
			"check-r2": {Outcome: storage.ConditionRun},
		}
		seen, certain := map[Outlook]bool{}, false
		for _, inputs := range []map[string]string{{"x": "value"}, {}} {
			for _, from := range []int{0, 2, len(expanded.Steps) / 2, len(expanded.Steps) - 2, len(expanded.Steps) - 1} {
				for _, prior := range []map[string]storage.ConditionDecision{nil, saved} {
					steps, bypasses := compareForecast(t, expanded, workflow.Frozen{Inputs: inputs}, prior, from)
					for _, outlook := range steps {
						seen[outlook] = true
					}
					for _, b := range bypasses {
						certain = certain || b.Certain
					}
				}
			}
		}
		if len(seen) != 3 || !certain {
			t.Fatalf("%d rounds compare too little: %v, certain bypass %v", rounds, seen, certain)
		}
	}
}

// Allocations show a return to validating for every condition without
// depending on the clock.
func TestForecastValidatesOnce(t *testing.T) {
	d := loopWorkflow(t.TempDir(), 2, false)
	for i := range 7 {
		d.Steps = slices.Insert(d.Steps, 1, mark(fmt.Sprintf("extra%d", i), t.TempDir(), ":"))
	}
	d.Loops[0].MaxRounds = 10
	expanded, err := workflow.Expand(d)
	check(t, err)
	validate := testing.AllocsPerRun(1, func() { check(t, expanded.Validate()) })
	plan := testing.AllocsPerRun(1, func() { Forecast(expanded, workflow.Frozen{}, nil, 0) })
	// Over 400 conditions: validating for each would cost hundreds of times
	// one validation, against fewer than ten today.
	if plan > 50*validate {
		t.Fatalf("forecast allocates %.0f, one validation %.0f", plan, validate)
	}
}

func TestForecastInvalidDefinitionMatchesLegacy(t *testing.T) {
	d := conditionWorkflow(touchStep("a", falseCondition()), touchStep("b", trueCondition()))
	d.Steps[0].When = []workflow.Condition{{Ref: "inputs.task", Test: "unknown"}}
	compareForecast(t, d, workflow.Frozen{Inputs: map[string]string{"task": "value"}}, nil, 0)
	// A false condition alone on its step passes validation and still skips it.
	d.Steps[0].When = append(d.Steps[0].When, falseCondition()...)
	if steps, _ := compareForecast(t, d, workflow.Frozen{Inputs: map[string]string{"task": "value"}}, nil, 0); steps[0] != WillSkip {
		t.Fatal(steps)
	}
	d.Steps[1].ID = d.Steps[0].ID
	compareForecast(t, d, workflow.Frozen{Inputs: map[string]string{"task": "value"}}, nil, 0)
}

func when(ref, test string) []workflow.Condition {
	return []workflow.Condition{{Ref: ref, Test: test}}
}

// A value that only a command can supply is never certain, even for absent.
func TestForecastUnknownOutput(t *testing.T) {
	unknown := when("steps.made.outputs.out.content", "absent")
	d := conditionWorkflow(printStep("made", "x", nil), gateStep("gate", "target", unknown),
		touchStep("target", nil), touchStep("next", unknown))
	steps, bypasses := compareForecast(t, d, workflow.Frozen{Inputs: map[string]string{"task": "synthetic"}}, nil, 0)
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
	steps, _ := compareForecast(t, d, workflow.Frozen{Inputs: map[string]string{"task": "synthetic"}}, nil, 0)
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
			outlooks, bypasses := compareForecast(t, d, snap.Frozen, nil, 0)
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
	steps, bypasses := compareForecast(t, d, workflow.Frozen{Inputs: map[string]string{"task": "synthetic"}}, saved, 2)
	if want := []Outlook{WillRun, WillSkip, WillSkip, WillRun}; !reflect.DeepEqual(steps, want) {
		t.Fatal(steps)
	}
	if want := []Bypass{{Gate: 1, Target: 3, Certain: true}}; !reflect.DeepEqual(bypasses, want) {
		t.Fatal(bypasses)
	}
}
