package engine

import (
	"slices"
	"strings"

	"github.com/minhntothex/vela/internal/storage"
	"github.com/minhntothex/vela/internal/workflow"
)

// Outlook is what conditions will do to a step, as far as frozen values show.
type Outlook string

const (
	WillRun  Outlook = "run"
	MaySkip  Outlook = "may_skip"
	WillSkip Outlook = "skip"
)

// Bypass is an approval gate that its own condition exempts, or may exempt.
// Certain means the gate's condition is already false; the target may still be
// skipped by its own condition.
type Bypass struct {
	Gate, Target int
	Certain      bool
}

// Forecast reports, per definition step, what conditions will do when a run
// starts or continues at step from. Saved decisions are reused, and earlier
// steps without one are not evaluated. Only frozen inputs, reviewed context and
// outputs of certainly skipped producers are read, so a value that depends on a
// command or agent gives MaySkip.
func Forecast(d workflow.Definition, frozen workflow.Frozen, saved map[string]storage.ConditionDecision, from int) ([]Outlook, []Bypass) {
	// No Accepted outputs and no live context: those references stay unreadable.
	r := StepResolver{steps: map[string]Status{}, conditions: map[string]storage.ConditionDecision{}}
	steps := make([]Outlook, len(d.Steps))
	own := make([]Outlook, len(d.Steps))
	positions := make(map[string]int, len(d.Steps))
	for i, step := range d.Steps {
		positions[step.ID] = i
		steps[i], own[i] = WillRun, WillRun
		if step.Disabled {
			continue
		}
		if prior, ok := saved[step.ID]; ok {
			if prior.Outcome != storage.ConditionRun {
				steps[i] = WillSkip
			}
			if prior.Outcome == storage.ConditionOwnFalse {
				own[i] = WillSkip
			}
		} else if i >= from {
			own[i] = r.outlook(d, frozen, i)
			steps[i] = own[i]
			if step.Type == workflow.Approval && steps[i] != WillSkip {
				// Ordered, as decide does it: an unreadable value keeps the gate.
				if match, _, err := r.conditionsFor(d, frozen, step.Target); err == nil && !match {
					steps[i] = WillSkip
				}
			}
		}
		if steps[i] == WillSkip {
			r.steps[step.ID] = Skipped
			r.conditions[step.ID] = storage.ConditionDecision{Outcome: storage.ConditionOwnFalse}
		}
	}
	var bypasses []Bypass
	for i, step := range d.Steps {
		if step.Disabled || step.Type != workflow.Approval {
			continue
		}
		target, ok := positions[step.Target]
		if !ok {
			continue
		}
		// A gate that would run is still skipped if its target turns out to be
		// ineligible by the time the gate is reached.
		if _, decided := saved[step.ID]; !decided && i >= from && steps[i] == WillRun && steps[target] != WillRun &&
			r.targetOpen(d, frozen, positions, i, target) {
			steps[i] = MaySkip
		}
		if own[i] != WillRun && target >= from && steps[target] != WillSkip {
			bypasses = append(bypasses, Bypass{Gate: i, Target: target, Certain: own[i] == WillSkip})
		}
	}
	return steps, bypasses
}

// outlook tests each condition of step i on its own: one that is certainly
// false skips the step whatever the unreadable ones turn out to hold.
func (r StepResolver) outlook(d workflow.Definition, frozen workflow.Frozen, i int) Outlook {
	result := WillRun
	for _, c := range d.Steps[i].When {
		switch r.test(d, frozen, i, c) {
		case MaySkip:
			result = MaySkip
		case WillSkip:
			return WillSkip
		}
	}
	return result
}

func (r StepResolver) test(d workflow.Definition, frozen workflow.Frozen, i int, c workflow.Condition) Outlook {
	single := d
	single.Steps = slices.Clone(d.Steps)
	single.Steps[i].When = []workflow.Condition{c}
	match, _, err := r.conditionsFor(single, frozen, d.Steps[i].ID)
	switch {
	case err != nil:
		return MaySkip
	case !match:
		return WillSkip
	}
	return WillRun
}

// targetOpen reports that the gate may find its target ineligible. decide reads
// the target's conditions in order and keeps the gate at the first value that
// cannot be read yet, such as the output of a producer after the gate.
func (r StepResolver) targetOpen(d workflow.Definition, frozen workflow.Frozen, positions map[string]int, gate, target int) bool {
	for _, c := range d.Steps[target].When {
		if ref := strings.Split(c.Ref, "."); len(ref) > 1 && ref[0] == "steps" && positions[ref[1]] > gate {
			return false
		}
		if r.test(d, frozen, target, c) != WillRun {
			return true
		}
	}
	return false
}
