package app

import (
	"maps"
	"slices"
	"strings"

	"github.com/minhntothex/vela/internal/engine"
	"github.com/minhntothex/vela/internal/storage"
	"github.com/minhntothex/vela/internal/workflow"
)

const (
	advisoryEmptyPrompt      = "The prompt is empty if its conditional producer is skipped, and the step would fail."
	reasonConditionReader    = "Another step's condition reads this step's output, so it cannot be skipped."
	reasonExemptRetry        = "Steps protected by an approval cannot be retried, even when a condition skipped that approval. Start a linked rerun."
	policySkippedUnverified  = "Skipped by its condition · not checked"
	policyFinishedUnverified = "Already finished · not checked"
)

// ConditionTest names a condition without the value it compares against.
type ConditionTest struct {
	Ref  string `json:"ref"`
	Test string `json:"test"`
}

// StepCondition is "run", "may_skip" or "skip" for one step or approval gate.
// A step that is not listed runs.
type StepCondition struct {
	StepID  string          `json:"stepId"`
	Outcome string          `json:"outcome"`
	Tests   []ConditionTest `json:"tests"`
}

// ApprovalBypass is a gate its own condition exempts. Certain means that
// condition is already false, though the target may still be skipped. Otherwise
// it depends on a value that does not exist yet.
type ApprovalBypass struct {
	GateID   string          `json:"gateId"`
	TargetID string          `json:"targetId"`
	Certain  bool            `json:"certain"`
	Tests    []ConditionTest `json:"tests"`
}

// earlier is what a continued run has already fixed. The zero value is a new run.
type earlier struct {
	from       int
	recorded   map[string]storage.ConditionDecision
	frozen     *workflow.Frozen
	definition *workflow.Definition
	steps      []storage.StepRun
	// records holds a continued run's steps to the level, switches, model and
	// effort it was reviewed with. A new run has none.
	records map[string]workflow.AgentRecord
	// chosen is the record of the run that a rerun or a run again starts from.
	// Only the models and efforts chosen for that run carry over.
	chosen map[string]workflow.AgentRecord
}

// continuation returns what the action keeps of its source run. The step named
// by a rerun action is where the rerun starts.
func continuation(snap storage.RunSnapshot, c storage.Checkpoint, action ConfirmAction) earlier {
	prior := earlier{from: c.NextStep, recorded: c.Conditions, frozen: &snap.Frozen, definition: &snap.Version.Definition, steps: c.Steps}
	steps := snap.Version.Definition.Steps
	switch action.Kind {
	case "run_again":
		return earlier{chosen: snap.Frozen.Agents}
	case "rerun":
		prior.chosen = snap.Frozen.Agents
		prior.from = slices.IndexFunc(steps, func(s workflow.Step) bool { return s.ID == action.StepID })
		prior.recorded = make(map[string]storage.ConditionDecision)
		for _, s := range steps[:max(prior.from, 0)] {
			if decision, ok := c.Conditions[s.ID]; ok {
				prior.recorded[s.ID] = decision
			}
		}
	default:
		prior.records = snap.Frozen.Agents
		// The gate being approved was already decided.
		if c.Status == storage.AwaitingApproval {
			prior.from++
		}
	}
	return prior
}

func conditionTests(when []workflow.Condition) []ConditionTest {
	tests := make([]ConditionTest, 0, len(when))
	for _, c := range when {
		tests = append(tests, ConditionTest{c.Ref, c.Test})
	}
	return tests
}

type runForecast struct {
	outlooks   []engine.Outlook
	conditions []StepCondition
	bypasses   []ApprovalBypass
}

func forecast(d workflow.Definition, frozen workflow.Frozen, prior earlier) runForecast {
	if prior.frozen != nil {
		frozen = *prior.frozen
	}
	outlooks, bypasses := engine.Forecast(d, frozen, prior.recorded, prior.from)
	out := runForecast{outlooks: outlooks}
	exempt := make(map[int]bool, len(bypasses))
	for _, b := range bypasses {
		exempt[b.Gate] = true
		out.bypasses = append(out.bypasses, ApprovalBypass{
			GateID: d.Steps[b.Gate].ID, TargetID: d.Steps[b.Target].ID, Certain: b.Certain,
			Tests: conditionTests(d.Steps[b.Gate].When),
		})
	}
	origins := d.Origins()
	userConditions := func(i int) []workflow.Condition {
		generated := 0
		if len(origins) > i {
			generated = min(origins[i].Generated, len(d.Steps[i].When))
		}
		return d.Steps[i].When[generated:]
	}
	for i, step := range d.Steps {
		_, decided := prior.recorded[step.ID]
		conditional := len(userConditions(i)) > 0 && (decided || i >= prior.from)
		if step.Disabled || !conditional && outlooks[i] == engine.WillRun {
			continue
		}
		tests := conditionTests(userConditions(i))
		if len(tests) == 0 && step.Type != workflow.Approval {
			continue
		}
		// A gate that is not exempt is skipped because of its target.
		if step.Type == workflow.Approval && outlooks[i] != engine.WillRun && !exempt[i] {
			for targetIndex, target := range d.Steps {
				if target.ID == step.Target {
					tests = append(tests, conditionTests(userConditions(targetIndex))...)
				}
			}
		}
		out.conditions = append(out.conditions, StepCondition{step.ID, string(outlooks[i]), tests})
	}
	return out
}

// bypassNotice is the native confirmation text. No colon or equals sign follows
// a step ID, so an ID such as "token" cannot read as a credential.
func bypassNotice(bypasses []ApprovalBypass) string {
	if len(bypasses) == 0 {
		return ""
	}
	lines := []string{"NOTICE. Conditions can bypass approval."}
	for _, b := range bypasses {
		state := "may be bypassed"
		if b.Certain {
			state = "will be bypassed"
		}
		lines = append(lines, "Approval "+b.GateID+" "+state+" for step "+b.TargetID)
	}
	return strings.Join(lines, "\n")
}

// addWarning appends a native confirmation notice without dropping another.
func addWarning(preview *RunPreview, warning string) {
	preview.Warning = strings.TrimPrefix(preview.Warning+"\n"+warning, "\n")
}

// applyForecast moves conditionally skipped steps out of the control lists.
func applyForecast(out *ControlPreview, d workflow.Definition, f runForecast, from int) {
	skipped := make(map[string]bool)
	for i, step := range d.Steps {
		switch {
		case step.Disabled:
		case f.outlooks[i] == engine.WillSkip:
			skipped[step.ID] = true
			out.SkippedByCondition = append(out.SkippedByCondition, step.ID)
		case f.outlooks[i] == engine.MaySkip && i >= from:
			out.MayBeSkipped = append(out.MayBeSkipped, step.ID)
		}
	}
	isSkipped := func(id string) bool { return skipped[id] }
	out.ReusedSteps = slices.DeleteFunc(out.ReusedSteps, isSkipped)
	out.StepsToRun = slices.DeleteFunc(out.StepsToRun, isSkipped)
	out.InvalidatedSteps = slices.DeleteFunc(out.InvalidatedSteps, isSkipped)
	out.Bypasses = f.bypasses
}

// exemptedTarget reports that conditions skipped every approval gate of target.
func exemptedTarget(d workflow.Definition, c storage.Checkpoint, target string) bool {
	for _, step := range d.Steps {
		if step.Type == workflow.Approval && !step.Disabled && step.Target == target &&
			c.Conditions[step.ID].Outcome != storage.ConditionOwnFalse {
			return false
		}
	}
	return protectedStep(d, target)
}

// conditionReader reports that a skippable step feeds another step's condition.
func conditionReader(d workflow.Definition, stepID string) bool {
	for _, step := range d.Steps {
		if step.ID == stepID && (step.Type == workflow.Approval || slices.ContainsFunc(slices.Collect(maps.Values(step.Outputs)),
			func(o workflow.Output) bool { return o.Required })) {
			return false
		}
	}
	return slices.ContainsFunc(d.Steps, func(s workflow.Step) bool {
		return !s.Disabled && slices.ContainsFunc(s.When, func(c workflow.Condition) bool {
			parts := strings.Split(c.Ref, ".")
			if len(parts) < 2 || parts[0] != "steps" && parts[0] != "previous" {
				return false
			}
			// Any completed verdict can select its round after a loop.
			return slices.ContainsFunc(d.Steps, func(completed workflow.Step) bool {
				id, err := d.Producer(s.ID, parts[1], parts[0] == "previous", func(id string) bool { return id == completed.ID })
				return err == nil && id == stepID
			})
		})
	})
}
