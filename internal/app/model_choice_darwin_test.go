package app

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/minhntothex/vela/internal/storage"
	"github.com/minhntothex/vela/internal/workflow"
)

const chosenWords = " · chosen for this run"

// ran returns the model and effort each Claude start got, as "model/effort"
// with an empty part for the CLI default.
func (c *capabilityRun) ran(from int) []string {
	var got []string
	for _, args := range c.starts()[from:] {
		fields := strings.Fields(args)
		value := func(flag string) string {
			for i, f := range fields {
				if f == flag && i+1 < len(fields) {
					return fields[i+1]
				}
			}
			return ""
		}
		got = append(got, value("--model")+"/"+value("--effort"))
	}
	return got
}

func (c *capabilityRun) expectRan(from int, want ...string) {
	c.t.Helper()
	if got := c.ran(from); !reflect.DeepEqual(got, want) {
		c.t.Fatalf("started with %q, want %q", got, want)
	}
}

func TestModelChoiceForOneOfTwoSteps(t *testing.T) {
	c := newCapabilityRun(t, capabilitySteps, "workspace-write")
	plain, err := c.r.PreviewRun(c.ctx, c.req)
	check(t, err)
	plainRecords, err := json.Marshal(c.r.pending.plan.frozen.Agents)
	check(t, err)

	// An entry equal to the profile is no choice.
	c.req.ModelChoices = map[string]ModelChoice{"first": {Model: "m1"}}
	same, err := c.r.PreviewRun(c.ctx, c.req)
	check(t, err)
	sameRecords, err := json.Marshal(c.r.pending.plan.frozen.Agents)
	check(t, err)
	if same.Token = plain.Token; !reflect.DeepEqual(same, plain) || string(sameRecords) != string(plainRecords) ||
		strings.Contains(string(plainRecords), "Chosen") {
		t.Fatalf("equal values changed the run: %+v %s", same, sameRecords)
	}

	c.req.ModelChoices = map[string]ModelChoice{"first": {Model: "m2", Effort: "high"}}
	digest := c.req.Digest
	var confirmed []string
	c.r.confirm = func(_ context.Context, _ Review, p RunPreview, start bool) bool {
		if start {
			confirmed = []string{p.Steps[0].Policy, p.Steps[1].Policy}
		}
		return true
	}
	p, err := c.r.PreviewRun(c.ctx, c.req)
	check(t, err)
	first, second := p.Steps[0], p.Steps[1]
	if !first.Capabilities.ChangedForRun || first.Capabilities.Model != "m2" || first.Capabilities.Effort != "high" ||
		!strings.HasSuffix(first.Policy, " · Model: m2 · Effort: high"+chosenWords+". "+noteDenied) {
		t.Fatalf("first: %q %+v", first.Policy, first.Capabilities)
	}
	if second.Capabilities.ChangedForRun || second.Capabilities.Model != "m1" || second.Policy != plain.Steps[1].Policy {
		t.Fatalf("second: %q %+v", second.Policy, second.Capabilities)
	}
	run, err := c.r.StartRun(c.ctx, p.Token)
	check(t, err)
	c.settled(run.ID, storage.Completed)
	c.expectRan(0, "m2/high", "m1/")
	if len(confirmed) != 2 || confirmed[0] != first.Policy || confirmed[1] != second.Policy {
		t.Fatalf("confirmation showed %q", confirmed)
	}
	records := c.records(run.ID)
	if !records["first"].Chosen || records["first"].Model != "m2" || records["second"].Chosen {
		t.Fatalf("records %+v", records)
	}
	// Neither the profile nor the review changed.
	profiles, err := c.r.m.ListProfiles(c.ctx)
	check(t, err)
	v, err := c.r.m.ReviewWorkflow(c.ctx, c.req.ProjectID, c.req.WorkflowID)
	check(t, err)
	if len(profiles) != 1 || profiles[0].Model != "m1" || profiles[0].Effort != "" || v.Digest != digest || !v.Trusted {
		t.Fatalf("profile %+v, review %v %v", profiles, v.Digest == digest, v.Trusted)
	}
}

func TestModelChoiceRefusals(t *testing.T) {
	c := newCapabilityRun(t, `version: 1
name: Refusals
inputs: {task: {type: string}}
steps:
  - {id: first, type: agent, agent: claude, profile: Writer, prompt: go}
  - {id: note, type: command, executable: "true"}
  - {id: off, type: agent, agent: claude, profile: Writer, prompt: go, disabled: true}
  - {id: gate, type: approval, action: review, target: last}
  - {id: last, type: agent, agent: claude, profile: Writer, prompt: go}
  - {id: skipped, type: agent, agent: claude, profile: Writer, prompt: go, when: [{ref: inputs.task, test: equals, value: other}]}
`, "workspace-write")
	refused := func(id string, choice ModelChoice, want string) {
		t.Helper()
		c.req.ModelChoices = map[string]ModelChoice{id: choice}
		if _, err := c.r.PreviewRun(c.ctx, c.req); err == nil || err.Error() != want {
			t.Fatalf("%s %+v: %v", id, choice, err)
		}
	}
	for _, id := range []string{"missing", "note", "off", "gate", "first-r2", ""} {
		refused(id, ModelChoice{Model: "m2"}, errChoiceStep.Error())
	}
	_, model := c.r.m.SaveProfile(c.ctx, storage.Profile{Name: "x", Agent: "claude", Model: "-x"})
	_, effort := c.r.m.SaveProfile(c.ctx, storage.Profile{Name: "x", Agent: "claude", Effort: "huge"})
	// The same refusals as the profile form, also for a step that is skipped.
	for _, id := range []string{"first", "skipped"} {
		refused(id, ModelChoice{Model: "-x"}, model.Error())
		refused(id, ModelChoice{Effort: "huge"}, effort.Error())
	}
	refused("first", ModelChoice{Model: "sk-abc123"}, errInvalid.Error())

	c.req.ModelChoices = map[string]ModelChoice{"skipped": {Model: "m2", Effort: "max"}}
	p, err := c.r.PreviewRun(c.ctx, c.req)
	check(t, err)
	row := p.Steps[len(p.Steps)-1]
	if row.ID != "skipped" || !row.Capabilities.ChangedForRun || row.Capabilities.Model != "m2" {
		t.Fatalf("skipped row %+v", row)
	}
}

func TestModelChoiceAppliesToEveryRound(t *testing.T) {
	c := newCapabilityRun(t, capabilityLoop, "workspace-write")
	for _, id := range []string{"review-r2", "rounds-limit"} {
		c.req.ModelChoices = map[string]ModelChoice{id: {Model: "m2"}}
		if _, err := c.r.PreviewRun(c.ctx, c.req); !errors.Is(err, errChoiceStep) {
			t.Fatalf("%s: %v", id, err)
		}
	}
	c.req.ModelChoices = map[string]ModelChoice{"review": {Model: "m2"}}
	p, err := c.r.PreviewRun(c.ctx, c.req)
	check(t, err)
	for _, row := range p.Steps {
		if row.Capabilities != nil && row.Capabilities.ChangedForRun != (row.SourceID == "review") {
			t.Fatalf("row %+v", row)
		}
	}
	run, err := c.r.StartRun(c.ctx, p.Token)
	check(t, err)
	c.settled(run.ID, storage.Paused)
	c.expectRan(0, "m2/", "m2/")
	records := c.records(run.ID)
	if len(records) != 2 || !records["review"].Chosen || records["after"].Chosen {
		t.Fatalf("records %+v", records)
	}
}

// An empty choice over a profile's model is the CLI default, and it stays one
// through the controls of its run and the runs started from it.
func TestEmptyModelChoiceIsKept(t *testing.T) {
	c := newCapabilityRun(t, capabilitySteps, "workspace-write")
	c.req.ModelChoices = map[string]ModelChoice{"first": {}}
	c.flag("fail", true)
	runID := c.start()
	c.settled(runID, storage.Failed)
	c.flag("fail", false)
	c.expectRan(0, "/")
	if got := c.records(runID)["first"]; !got.Chosen || got.Model != "" {
		t.Fatalf("record %+v", got)
	}

	next := func() error {
		_, err := c.r.RetryStep(c.ctx, StepControlRequest{RunID: runID, StepID: "first", Sequence: c.checkpoint(runID).LastSequence})
		return err
	}
	changed := c.profile
	changed.Permission = "read-only"
	c.save(changed)
	c.refused("retry", runID, next, errProfileChanged)
	profile := c.profile
	profile.Model = "m3"
	c.save(profile)
	var shown []StepPreview
	c.r.confirm = func(_ context.Context, _ Review, p RunPreview, start bool) bool {
		if start {
			shown = p.Steps
		}
		return true
	}
	check(t, next())
	c.settled(runID, storage.Completed)
	// The same run keeps both records: the choice and the old profile model.
	c.expectRan(1, "/", "m1/")
	if len(shown) != 2 || !shown[0].Capabilities.ChangedForRun || shown[1].Capabilities.ChangedForRun {
		t.Fatalf("retry showed %+v", shown)
	}

	want := map[string]ModelChoice{"first": {}}
	controlShows := func(source, action string) {
		t.Helper()
		p, err := c.r.PreviewControl(c.ctx, ControlPreviewRequest{RunID: source, Action: action, StepID: "first"})
		check(t, err)
		if !p.Allowed || !reflect.DeepEqual(p.ModelChoices, want) {
			t.Fatalf("%s preview: %+v", action, p)
		}
	}
	from := runID
	for _, name := range []string{"rerun", "rerun of a rerun"} {
		controlShows(from, "rerun")
		starts := len(c.starts())
		child, err := c.r.RerunFromStep(c.ctx, LinkedRerunRequest{ParentRunID: from, StepID: "first", Sequence: c.checkpoint(from).LastSequence})
		check(t, err)
		c.settled(child.ID, storage.Completed)
		c.expectRan(starts, "/", "m3/")
		if got := c.records(child.ID); !got["first"].Chosen || got["first"].Model != "" || got["second"].Chosen {
			t.Fatalf("%s records %+v", name, got)
		}
		if len(shown) != 2 || !shown[0].Capabilities.ChangedForRun || !strings.HasSuffix(shown[0].Policy, chosenWords+". "+noteDenied) {
			t.Fatalf("%s showed %+v", name, shown)
		}
		from = child.ID
	}
	// A rerun from a later step runs no chosen step, and its child keeps the choice.
	p, err := c.r.PreviewControl(c.ctx, ControlPreviewRequest{RunID: from, Action: "rerun", StepID: "second"})
	check(t, err)
	if !p.Allowed || p.ModelChoices != nil {
		t.Fatalf("later rerun preview: %+v", p)
	}
	later, err := c.r.RerunFromStep(c.ctx, LinkedRerunRequest{ParentRunID: from, StepID: "second", Sequence: c.checkpoint(from).LastSequence})
	check(t, err)
	c.settled(later.ID, storage.Completed)
	if got := c.records(later.ID)["first"]; !got.Chosen {
		t.Fatalf("later rerun record %+v", got)
	}

	controlShows(later.ID, "run_again")
	starts := len(c.starts())
	again, err := c.r.RunAgain(c.ctx, later.ID)
	check(t, err)
	c.settled(again.ID, storage.Completed)
	c.expectRan(starts, "/", "m3/")
	if got := c.records(again.ID)["first"]; !got.Chosen {
		t.Fatalf("run again record %+v", got)
	}
}

func TestStartRunsWhatWasPreviewed(t *testing.T) {
	c := newCapabilityRun(t, capabilitySteps, "workspace-write")
	choices := map[string]ModelChoice{"first": {Model: "m2"}}
	c.req.ModelChoices = choices
	old, err := c.r.PreviewRun(c.ctx, c.req)
	check(t, err)
	p, err := c.r.PreviewRun(c.ctx, c.req)
	check(t, err)
	if _, err := c.r.StartRun(c.ctx, old.Token); err == nil || len(c.starts()) != 0 {
		t.Fatalf("an earlier preview started: %v %q", err, c.starts())
	}
	// The caller changes its choice after the preview.
	choices["first"] = ModelChoice{Model: "m9"}
	run, err := c.r.StartRun(c.ctx, p.Token)
	check(t, err)
	c.settled(run.ID, storage.Completed)
	c.expectRan(0, "m2/", "m1/")
}

func TestTwoRunsWithDifferentModels(t *testing.T) {
	c := newCapabilityRun(t, capabilitySteps, "workspace-write")
	settings, err := c.r.m.Settings(c.ctx)
	check(t, err)
	settings.MaxConcurrentRuns = 2
	check(t, c.r.m.SaveSettings(c.ctx, settings))
	c.review()
	c.flag("hold", true)
	wait := func(n int) {
		t.Helper()
		for len(c.starts()) < n {
			check(t, c.ctx.Err())
			time.Sleep(10 * time.Millisecond)
		}
	}
	c.req.ModelChoices = map[string]ModelChoice{"first": {Model: "m2"}}
	first := c.start()
	wait(1)

	other, err := c.r.m.SaveProject(c.ctx, storage.Project{Name: "Other", Root: t.TempDir()})
	check(t, err)
	check(t, c.r.m.SelectProject(c.ctx, other.ID))
	c.req.ProjectID = other.ID
	c.review()
	c.req.ModelChoices = map[string]ModelChoice{"first": {Model: "m3"}}
	second := c.start()
	wait(2)
	c.flag("hold", false)
	c.settled(first, storage.Completed)
	c.settled(second, storage.Completed)
	count := map[string]int{}
	for _, value := range c.ran(0) {
		count[value]++
	}
	if !reflect.DeepEqual(count, map[string]int{"m2/": 1, "m3/": 1, "m1/": 2}) {
		t.Fatalf("started with %v", count)
	}
	if c.records(first)["first"].Model != "m2" || c.records(second)["first"].Model != "m3" {
		t.Fatal(c.records(first), c.records(second))
	}
}

// Run again needs the run's own version and a rerun keeps its definition, so
// these cases cannot be reached through the app today.
func TestKeptChoiceThatNoLongerFits(t *testing.T) {
	chosen := func(agent, effort string) map[string]workflow.AgentRecord {
		return map[string]workflow.AgentRecord{"first": {Agent: agent, Model: "m2", Effort: effort, Chosen: true}}
	}
	c := newCapabilityRun(t, capabilitySteps, "workspace-write")
	gone := map[string]workflow.AgentRecord{"gone": {Agent: "claude", Model: "m2", Chosen: true}}
	plan, err := c.r.planFrom(c.ctx, c.req, earlier{chosen: gone})
	check(t, err)
	if plan.frozen.Agents["first"].Chosen || len(plan.frozen.Agents) != 2 {
		t.Fatalf("records %+v", plan.frozen.Agents)
	}
	kept, err := keptChoices(plan.definition, plan.frozen, earlier{chosen: gone})
	check(t, err)
	if kept != nil {
		t.Fatalf("kept %+v", kept)
	}
	for name, records := range map[string]map[string]workflow.AgentRecord{
		"another agent": chosen("codex", ""), "an effort the agent lacks": chosen("claude", "huge"),
	} {
		if _, err := c.r.planFrom(c.ctx, c.req, earlier{chosen: records}); !errors.Is(err, errKeptChoice) {
			t.Fatalf("%s: %v", name, err)
		}
		if _, err := keptChoices(plan.definition, plan.frozen, earlier{chosen: records}); !errors.Is(err, errKeptChoice) {
			t.Fatalf("%s preview: %v", name, err)
		}
	}
	if got := mapSafeError(errKeptChoice, errControlStale); got.Error() != errKeptChoice.Error() {
		t.Fatal(got)
	}

	// An inherited choice stays one when the profile now says the same.
	profile := storage.Profile{Model: "m2"}
	mark, err := chooseModel(&profile, workflow.Step{Agent: "claude"}, "first", nil, earlier{chosen: chosen("claude", "")})
	check(t, err)
	if !mark || profile.Model != "m2" {
		t.Fatalf("%v %+v", mark, profile)
	}
}
