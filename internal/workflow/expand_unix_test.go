//go:build unix

package workflow

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

func verdictStep(id string) Step {
	return Step{ID: id, Type: Command, Executable: "echo", Timeout: time.Second, Outputs: map[string]Output{
		"verdict": {Source: FinalLine, Filename: id + ".txt", Required: true, Values: []string{"PASS", "CHANGES", "MINOR"}},
	}}
}

func textStep(id string) Step {
	return Step{ID: id, Type: Command, Executable: "echo", Timeout: time.Second, Outputs: map[string]Output{
		"text": {Source: Stdout, Filename: id + ".txt", Required: true},
	}}
}

func when(ref, test string, value ...string) []Condition {
	c := Condition{Ref: ref, Test: test}
	if len(value) > 0 {
		c.Value = &value[0]
	}
	return []Condition{c}
}

// roundsDefinition is prep, then a loop of work and check, then done.
func roundsDefinition(rounds int, until Until) Definition {
	until.Output = "verdict"
	work := textStep("work")
	work.When = when("inputs.work", "present")
	return Definition{Version: 1, Name: "rounds", Inputs: map[string]Input{"work": {Type: "string"}},
		Steps: []Step{textStep("prep"), work, verdictStep("check"), textStep("done")},
		Loops: []Loop{{ID: "fix", First: "work", Last: "check", Until: until, MaxRounds: rounds}},
	}
}

func expand(t *testing.T, d Definition) Definition {
	t.Helper()
	out, err := Expand(d)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// simulation holds step states the way the engine keeps them.
type simulation struct {
	outputs map[string]string // Completed steps.
	skipped map[string]bool   // Skipped by a condition.
}

func (s simulation) options() ResolveOptions {
	return ResolveOptions{
		Ran: func(id string) bool { _, ok := s.outputs[id]; return ok },
		ReadOutput: func(ref OutputReference) (string, error) {
			if s.skipped[ref.StepID] {
				return "", nil
			}
			if text, ok := s.outputs[ref.StepID]; ok {
				return text, nil
			}
			return "", errors.New("step has not run")
		},
	}
}

// play runs an expanded definition. verdict gives the verdict of one round of a
// loop. It reports the states and the limit records that the run reached.
func play(t *testing.T, d Definition, inputs NonsecretInputs, verdict func(loop string, round int) string) (simulation, []string) {
	t.Helper()
	s := simulation{outputs: map[string]string{}, skipped: map[string]bool{}}
	var limits []string
	verdicts := map[string]string{}
	for _, l := range d.Loops {
		verdicts[l.ID] = l.Last
	}
	for i, origin := range d.Origins() {
		step := d.Steps[i]
		run := true
		if len(step.When) > 0 {
			var err error
			run, _, err = ResolveConditions(d, Frozen{Inputs: inputs}, step.ID, s.options())
			if err != nil {
				t.Fatalf("%s: %v", step.ID, err)
			}
		}
		switch {
		case !run:
			s.skipped[step.ID] = true
		case origin.Limit:
			limits = append(limits, step.ID)
			return s, limits
		case origin.Loop != "" && origin.SourceID == verdicts[origin.Loop]:
			s.outputs[step.ID] = verdict(origin.Loop, origin.Round)
		default:
			s.outputs[step.ID] = "text of " + step.ID
		}
	}
	return s, limits
}

// checkRounds asserts which rounds ran. last is 0 when no round ended the loop.
func checkRounds(t *testing.T, d Definition, s simulation, limits []string, max, last int, workRuns bool) {
	t.Helper()
	ran := last
	if last == 0 {
		ran = max
	}
	for round := 1; round <= max; round++ {
		check, work := roundID("check", round), roundID("work", round)
		_, checkRan := s.outputs[check]
		_, workRan := s.outputs[work]
		if checkRan != (round <= ran) || workRan != (round <= ran && workRuns) {
			t.Fatalf("round %d of %d, last %d: check %v work %v", round, max, last, checkRan, workRan)
		}
	}
	if (len(limits) == 1) != (last == 0) {
		t.Fatalf("limit %v with last round %d", limits, last)
	}
	if last != 0 && (!s.skipped["fix-limit"] || s.outputs["done"] == "") {
		t.Fatalf("after a pass: limit skipped %v", s.skipped["fix-limit"])
	}
}

func TestExpandedRoundsEveryVerdict(t *testing.T) {
	forms := map[string]Until{"equals": {Equals: loopValue("PASS")}, "not_equals": {NotEquals: loopValue("CHANGES")}}
	// The empty verdict is what a skipped step reads as.
	alphabet := []string{"PASS", "CHANGES", "MINOR", ""}
	for name, until := range forms {
		d := expand(t, roundsDefinition(3, until))
		for n := range 64 {
			verdicts := []string{alphabet[n%4], alphabet[n/4%4], alphabet[n/16]}
			for _, work := range []string{"yes", ""} {
				s, limits := play(t, d, NonsecretInputs{"work": work}, func(_ string, round int) string { return verdicts[round-1] })
				stop := slices.IndexFunc(verdicts, func(v string) bool { return v == "" || until.Ends(v) })
				if stop < 0 {
					checkRounds(t, d, s, limits, 3, 0, work != "")
					continue
				}
				// A round ran, and nothing after it may run. An empty verdict
				// neither ends the loop nor reaches the limit.
				for round := stop + 2; round <= 3; round++ {
					if _, ran := s.outputs[roundID("check", round)]; ran {
						t.Fatalf("%s %q work %q: round %d started", name, verdicts, work, round)
					}
				}
				if len(limits) != 0 || !s.skipped["fix-limit"] {
					t.Fatalf("%s %q: limit reached", name, verdicts)
				}
			}
		}
	}
}

func TestExpandedRoundCounts(t *testing.T) {
	forms := []struct {
		name  string
		until Until
		pass  string
	}{
		{"equals", Until{Equals: loopValue("PASS")}, "PASS"},
		{"not_equals", Until{NotEquals: loopValue("CHANGES")}, "MINOR"},
	}
	for _, form := range forms {
		for _, rounds := range []int{2, 3, 10} {
			for _, pass := range []int{1, 2, 0} {
				t.Run(fmt.Sprintf("%s %d rounds pass %d", form.name, rounds, pass), func(t *testing.T) {
					d := expand(t, roundsDefinition(rounds, form.until))
					s, limits := play(t, d, NonsecretInputs{"work": "yes"}, func(_ string, round int) string {
						if round == pass {
							return form.pass
						}
						return "CHANGES"
					})
					checkRounds(t, d, s, limits, rounds, pass, true)
					// Round 3 stays skipped when round 1 passed and round 2 was skipped.
					if rounds >= 3 && pass == 1 && (!s.skipped["check-r2"] || !s.skipped["check-r3"]) {
						t.Fatal("later rounds not skipped")
					}
				})
			}
		}
	}
}

func TestExpandShape(t *testing.T) {
	d := roundsDefinition(3, Until{Equals: loopValue("PASS")})
	before, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	out := expand(t, d)
	after, err := json.Marshal(d)
	if err != nil || string(before) != string(after) || d.Origins() != nil {
		t.Fatalf("input changed: %s", after)
	}
	if again := expand(t, d); !reflect.DeepEqual(out, again) {
		t.Fatal("expansion is not deterministic")
	}
	var ids []string
	for _, o := range out.Origins() {
		ids = append(ids, o.ID)
	}
	want := []string{"prep", "work", "check", "work-r2", "check-r2", "work-r3", "check-r3", "fix-limit", "done"}
	if !slices.Equal(ids, want) {
		t.Fatalf("IDs: %v", ids)
	}
	origins := out.Origins()
	if origins[5] != (Origin{ID: "work-r3", SourceID: "work", Loop: "fix", Round: 3, Generated: 4}) ||
		origins[7] != (Origin{ID: "fix-limit", Loop: "fix", Generated: 6, Limit: true}) ||
		origins[8] != (Origin{ID: "done", SourceID: "done"}) {
		t.Fatalf("origins: %+v", origins)
	}
	// Generated tests come first, one pair per earlier round in order, and the
	// user's own condition follows them unchanged.
	var refs []string
	for _, c := range out.Steps[5].When {
		refs = append(refs, c.Ref+" "+c.Test)
	}
	if want := []string{
		"steps.check.outputs.verdict.content present", "steps.check.outputs.verdict.content not_equals",
		"steps.check-r2.outputs.verdict.content present", "steps.check-r2.outputs.verdict.content not_equals",
		"inputs.work present",
	}; !slices.Equal(refs, want) {
		t.Fatalf("conditions: %v", refs)
	}
	stop := expand(t, roundsDefinition(2, Until{NotEquals: loopValue("CHANGES")}))
	if c := stop.Steps[3].When[0]; c.Test != "equals" || *c.Value != "CHANGES" || stop.Origins()[3].Generated != 1 {
		t.Fatalf("not_equals condition: %+v", c)
	}
	origins[0].SourceID = "changed"
	if out.Origins()[0].SourceID != "prep" {
		t.Fatal("origins can be changed from outside")
	}
}

func TestExpandWithoutLoops(t *testing.T) {
	d := Definition{Version: 1, Name: "plain", Steps: []Step{textStep("check-r2"), textStep("fix-limit")}}
	out := expand(t, d)
	if !reflect.DeepEqual(out, d) || out.Origins() != nil {
		t.Fatalf("changed: %+v", out)
	}
	if id, err := out.Producer("fix-limit", "check-r2", false, nil); err != nil || id != "check-r2" {
		t.Fatalf("producer %q %v", id, err)
	}
	if _, err := out.Producer("fix-limit", "check-r2", true, nil); err == nil {
		t.Fatal("previous accepted outside a loop")
	}
}

func TestExpandHundredSteps(t *testing.T) {
	d := loopDefinition()
	d.Loops[0].MaxRounds = 10
	for len(d.Steps) < 72 {
		d.Steps = append(d.Steps, Step{ID: fmt.Sprintf("extra%d", len(d.Steps)), Type: Command, Executable: "echo"})
	}
	if out := expand(t, d); len(out.Steps) != 100 || len(out.Origins()) != 100 {
		t.Fatalf("steps: %d", len(out.Steps))
	}
}

func TestExpandedIDCollision(t *testing.T) {
	for _, tc := range []struct {
		id    string
		valid bool
	}{
		{"work-r2", false}, {"check-r3", false}, {"fix-limit", false},
		{"work-r4", true}, {"prep-r2", true}, {"work-r1", true},
	} {
		d := roundsDefinition(3, Until{Equals: loopValue("PASS")})
		d.Steps = append(d.Steps, Step{ID: tc.id, Type: Command, Executable: "echo", Disabled: true})
		err := d.Validate()
		if (err == nil) != tc.valid {
			t.Fatalf("%s: %v", tc.id, err)
		}
		if _, err := Expand(d); (err == nil) != tc.valid {
			t.Fatalf("expand %s: %v", tc.id, err)
		}
	}
}

// referencesDefinition reads every kind of loop reference from prompts and arguments.
func referencesDefinition() Definition {
	output := map[string]Output{"report": {Source: FinalResponse, Filename: "report.md", Required: true}}
	note := textStep("note")
	note.When = when("previous.check.outputs.verdict.content", "absent")
	check := verdictStep("check")
	check.Args = []string{"{{ steps.work.outputs.report.content }}", "{{ previous.check.outputs.verdict.content }}", "{{ steps.note.outputs.text.content }}"}
	return Definition{Version: 1, Name: "references", Steps: []Step{
		textStep("prep"),
		{ID: "work", Type: Agent, Agent: "codex", Timeout: time.Second, Outputs: output,
			Prompt: "[{{ steps.prep.outputs.text.content }}|{{ previous.work.outputs.report.content }}|{{ previous.check.outputs.verdict.content }}]"},
		note, check,
		{ID: "done", Type: Command, Executable: "echo", Args: []string{
			"{{ steps.work.outputs.report.content }}", "{{ steps.note.outputs.text.content }}", "{{ steps.check.outputs.verdict.content }}",
		}},
	}, Loops: []Loop{{ID: "fix", First: "work", Last: "check", Until: Until{Output: "verdict", Equals: loopValue("PASS")}, MaxRounds: 3}}}
}

func frozenPrompts(d Definition) Frozen {
	frozen := Frozen{Prompts: map[string][]byte{}}
	for _, step := range d.Steps {
		if step.Type == Agent {
			frozen.Prompts[step.ID] = []byte(step.Prompt)
		}
	}
	return frozen
}

func TestExpandedReferences(t *testing.T) {
	source := referencesDefinition()
	d := expand(t, source)
	frozen := frozenPrompts(source) // Keyed by source ID, as the run stores them.
	states := simulation{outputs: map[string]string{"prep": "plan"}, skipped: map[string]bool{}}
	prompt := func(id, want string) {
		t.Helper()
		got, err := ResolveStep(d, frozen, id, states.options())
		if err != nil || got.Prompt != want {
			t.Fatalf("%s: %q %v", id, got.Prompt, err)
		}
	}
	args := func(id string, want ...string) {
		t.Helper()
		got, err := ResolveStep(d, frozen, id, states.options())
		if err != nil || !slices.Equal(got.Args, want) {
			t.Fatalf("%s: %q %v", id, got.Args, err)
		}
	}
	allowed := func(id string, want bool) {
		t.Helper()
		match, _, err := ResolveConditions(d, frozen, id, states.options())
		if err != nil || match != want {
			t.Fatalf("%s: %v %v", id, match, err)
		}
	}

	// Before any round ran, a reference after the loop names round 1, which is
	// unreadable like any step that has not run. It never reads as empty.
	if id, err := d.Producer("done", "work", false, states.options().Ran); err != nil || id != "work" {
		t.Fatalf("producer before any round: %q %v", id, err)
	}
	if _, err := ResolveStep(d, frozen, "done", states.options()); err == nil {
		t.Fatal("resolved before any round")
	}

	prompt("work", "[plan||]")
	allowed("note", true)
	states.outputs["work"], states.outputs["note"] = "report 1", "note 1"
	args("check", "report 1", "", "note 1")
	states.outputs["check"] = "CHANGES"

	prompt("work-r2", "[plan|report 1|CHANGES]")
	// note reads the previous verdict, so its own condition skips it from round 2.
	allowed("note-r2", false)
	states.outputs["work-r2"], states.skipped["note-r2"] = "report 2", true
	args("check-r2", "report 2", "CHANGES", "")
	states.outputs["check-r2"] = "CHANGES"

	prompt("work-r3", "[plan|report 2|CHANGES]")
	states.outputs["work-r3"], states.skipped["note-r3"] = "report 3", true
	args("check-r3", "report 3", "CHANGES", "")
	states.outputs["check-r3"] = "PASS"
	// The step skipped in the last round reads as empty, not as round 1's text.
	args("done", "report 3", "", "PASS")

	// The last round whose verdict step ran decides, even if a later round's
	// earlier step has already completed.
	delete(states.outputs, "check-r3")
	args("done", "report 2", "", "CHANGES")

	options := states.options()
	options.Ran = nil
	if _, err := ResolveStep(d, frozen, "done", options); err == nil {
		t.Fatal("resolved without step states")
	}
	if _, err := ResolveStep(d, frozen, "fix-limit", states.options()); err == nil {
		t.Fatal("limit record resolved")
	}
}

func TestExpandedPathUsesSourcePolicy(t *testing.T) {
	d := referencesDefinition()
	d.Steps[4].Args = []string{"{{ steps.prep.outputs.text.path }}"}
	d.Steps[3].Args = []string{"{{ steps.work.outputs.report.path }}"}
	out := expand(t, d)
	var consumer, producer string
	_, err := ResolveStep(out, Frozen{}, "check-r2", ResolveOptions{
		ReadOutput: func(ref OutputReference) (string, error) { producer = ref.StepID; return "/tmp/report", nil },
		AllowPath:  func(id, _ string) bool { consumer = id; return true },
	})
	if err != nil || consumer != "check" || producer != "work-r2" {
		t.Fatalf("consumer %q producer %q: %v", consumer, producer, err)
	}
}

// sequenceDefinition has one loop at the start and one at the end.
func sequenceDefinition() Definition {
	first := verdictStep("alpha")
	second := verdictStep("beta")
	second.Args = []string{"{{ steps.alpha.outputs.verdict.content }}", "{{ previous.beta.outputs.verdict.content }}"}
	until := Until{Output: "verdict", Equals: loopValue("PASS")}
	return Definition{Version: 1, Name: "sequence", Steps: []Step{first, textStep("middle"), second}, Loops: []Loop{
		// Listed out of step order, which must not matter.
		{ID: "two", First: "beta", Last: "beta", Until: until, MaxRounds: 2},
		{ID: "one", First: "alpha", Last: "alpha", Until: until, MaxRounds: 3},
	}}
}

func TestExpandedLoopsInSequence(t *testing.T) {
	d := expand(t, sequenceDefinition())
	var ids []string
	for _, step := range d.Steps {
		ids = append(ids, step.ID)
	}
	want := []string{"alpha", "alpha-r2", "alpha-r3", "one-limit", "middle", "beta", "beta-r2", "two-limit"}
	if !slices.Equal(ids, want) {
		t.Fatalf("IDs: %v", ids)
	}
	s, limits := play(t, d, nil, func(loop string, round int) string {
		if loop == "one" && round == 2 || loop == "two" && round == 2 {
			return "PASS"
		}
		return "CHANGES"
	})
	if len(limits) != 0 {
		t.Fatalf("limits: %v", limits)
	}
	got, err := ResolveStep(d, Frozen{}, "beta", s.options())
	if err != nil || !slices.Equal(got.Args, []string{"PASS", ""}) {
		t.Fatalf("round 1 of the second loop: %q %v", got.Args, err)
	}
	got, err = ResolveStep(d, Frozen{}, "beta-r2", s.options())
	if err != nil || !slices.Equal(got.Args, []string{"PASS", "CHANGES"}) {
		t.Fatalf("round 2 of the second loop: %q %v", got.Args, err)
	}
	// The first loop's limit stops the run before anything later.
	if _, limits := play(t, d, nil, func(string, int) string { return "CHANGES" }); !slices.Equal(limits, []string{"one-limit"}) {
		t.Fatalf("first limit: %v", limits)
	}
}

func TestExpandedApprovalAndEvidence(t *testing.T) {
	d := referencesDefinition()
	protected := textStep("protected")
	protected.When = when("steps.check.outputs.verdict.content", "equals", "MINOR")
	d.Steps = append([]Step{{ID: "gate", Type: Approval, Action: "approve", Target: "protected"}}, d.Steps...)
	d.Steps = append(d.Steps, Step{ID: "late", Type: Approval, Action: "approve", Target: "protected",
		Evidence: []string{"steps.check.outputs.verdict", "steps.prep.outputs.text"}}, protected)
	out := expand(t, d)
	states := simulation{outputs: map[string]string{}, skipped: map[string]bool{}}
	// A gate before the loop reads its target's condition early. That must fail,
	// which keeps the gate, and not answer false, which would skip it.
	if match, _, err := ResolveConditions(out, Frozen{}, "protected", states.options()); err == nil {
		t.Fatalf("condition before the loop: %v", match)
	}
	states.outputs["check"], states.outputs["check-r2"] = "CHANGES", "MINOR"
	for source, want := range map[string]string{"check": "check-r2", "work": "work-r2", "prep": "prep"} {
		if id, err := out.Producer("late", source, false, states.options().Ran); err != nil || id != want {
			t.Fatalf("evidence %s: %q %v", source, id, err)
		}
	}
	if match, _, err := ResolveConditions(out, Frozen{}, "protected", states.options()); err != nil || !match {
		t.Fatalf("condition after the loop: %v %v", match, err)
	}
	for _, bad := range []struct {
		consumer, producer string
		previous           bool
	}{
		{"late", "check", true}, {"late", "check-r2", false}, {"late", "fix-limit", false},
		{"late", "missing", false}, {"missing", "check", false},
	} {
		if id, err := out.Producer(bad.consumer, bad.producer, bad.previous, states.options().Ran); err == nil {
			t.Fatalf("%+v: %q", bad, id)
		}
	}
}

// A check that skips a step by hand validates a copy with that step disabled.
func TestExpandedSkipValidation(t *testing.T) {
	d := referencesDefinition()
	d.Steps = append(d.Steps, textStep("unread"))
	out := expand(t, d)
	for id, want := range map[string]bool{
		// done may read any round's note, and check reads its own round's.
		"note": false, "note-r2": false, "note-r3": false,
		// Round 2 reads round 1 as previous.
		"work": false, "unread": true,
	} {
		copied := out
		copied.Steps = slices.Clone(out.Steps)
		i := slices.IndexFunc(copied.Steps, func(s Step) bool { return s.ID == id })
		copied.Steps[i].Disabled = true
		if err := copied.Validate(); (err == nil) != want {
			t.Fatalf("disable %s: %v", id, err)
		}
	}
}

func TestExpandedIsNotUserInput(t *testing.T) {
	source := referencesDefinition()
	out := expand(t, source)
	if err := out.Validate(); err != nil {
		t.Fatal(err)
	}
	if _, err := Marshal(out); err == nil {
		t.Fatal("exported")
	}
	if _, err := Expand(out); err == nil {
		t.Fatal("expanded twice")
	}
	if _, err := Freeze(out, t.TempDir(), nil); !errors.Is(err, ErrLoopsUnavailable) {
		t.Fatalf("freeze: %v", err)
	}
	// A copy from structured input has the generated steps but not the expansion.
	data, err := json.Marshal(out)
	if err != nil {
		t.Fatal(err)
	}
	var decoded Definition
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatal(err)
	}
	if err := decoded.Validate(); err == nil {
		t.Fatal("generated steps accepted")
	}
	for _, d := range []Definition{decoded, source} {
		if _, err := ResolveStep(d, frozenPrompts(source), "done", ResolveOptions{}); !errors.Is(err, errUnexpanded) {
			t.Fatalf("resolve: %v", err)
		}
		if _, _, err := ResolveConditions(d, Frozen{}, "note", ResolveOptions{}); !errors.Is(err, errUnexpanded) {
			t.Fatalf("conditions: %v", err)
		}
		if _, err := d.Producer("done", "work", false, nil); err == nil {
			t.Fatal("producer without expansion")
		}
	}
	for _, marker := range []string{"type: loop_limit", "type: command\n    executable: echo\n    generated: 1"} {
		yaml := "version: 1\nname: marker\nsteps:\n  - id: a\n    " + marker + "\n"
		if _, err := Parse(strings.NewReader(yaml)); err == nil {
			t.Fatalf("accepted %q", marker)
		}
	}
}

func TestExpandedWarningsComeFromSource(t *testing.T) {
	source := referencesDefinition()
	want := source.ConditionalOutputWarnings(nil)
	if len(want) == 0 {
		t.Fatal("fixture has no warning")
	}
	if got := expand(t, source).ConditionalOutputWarnings(nil); !reflect.DeepEqual(got, want) {
		t.Fatalf("warnings: %+v", got)
	}
}
