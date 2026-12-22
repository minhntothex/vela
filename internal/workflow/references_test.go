package workflow

import (
	"slices"
	"strings"
	"testing"
)

func TestPreviousReferenceChoices(t *testing.T) {
	required := func(name string) map[string]Output { return map[string]Output{name: {Required: true}} }
	d := Definition{
		Steps: []Step{
			{ID: "before", Type: Command, Outputs: required("out")},
			{ID: "implement", Type: Agent, Outputs: map[string]Output{"notes": {}, "report": {Required: true}}},
			{ID: "off", Type: Command, Disabled: true, Outputs: required("out")},
			{ID: "review", Type: Command, Outputs: required("verdict")},
			{ID: "gate", Type: Approval},
			{ID: "scan", Type: Command, Outputs: required("out")},
			{ID: "fix", Type: Agent, Outputs: required("out")},
		},
		Loops: []Loop{{ID: "one", First: "implement", Last: "review"}, {ID: "two", First: "scan", Last: "fix"}},
	}
	previous := func(d Definition, index int) (found []string) {
		for _, ref := range d.ConditionReferences(index, nil) {
			if name, ok := strings.CutPrefix(ref, "previous."); ok {
				found = append(found, name)
			}
		}
		return found
	}
	one := []string{"implement.outputs.report.content", "review.outputs.verdict.content"}
	two := []string{"scan.outputs.out.content", "fix.outputs.out.content"}
	// A consumer also reads its own earlier round and later steps of its loop.
	for index, want := range [][]string{nil, one, one, one, nil, two, two} {
		if got := previous(d, index); !slices.Equal(got, want) {
			t.Errorf("%s: %q, want %q", d.Steps[index].ID, got, want)
		}
	}
	if !slices.Contains(d.PromptReferences(1, nil), "{{ previous.review.outputs.verdict.content }}") {
		t.Error("the prompt menu lacks the previous verdict")
	}

	inside := d
	inside.Loops = []Loop{{ID: "one", First: "implement", Last: "gate"}}
	if got := previous(inside, 4); got != nil {
		t.Errorf("approval: %q", got)
	}
	duplicate := d
	duplicate.Steps = append(slices.Clone(d.Steps), d.Steps[1])
	if got := previous(duplicate, 1); got != nil {
		t.Errorf("duplicate step IDs: %q", got)
	}
}
