package app

import (
	"slices"
	"testing"

	"github.com/minhntothex/vela/internal/storage"
)

func TestPreviewNamesStepsWithoutATimeout(t *testing.T) {
	source := `version: 1
name: test
inputs:
  task: {type: string}
steps:
  - {id: first, type: command, executable: echo}
  - id: check
    type: command
    executable: echo
    timeout: 1s
    outputs:
      verdict: {source: final_line, filename: verdict.txt, required: true, values: [PASS, CHANGES]}
  - {id: after, type: command, executable: echo}
loops:
  - {id: rounds, first: check, last: check, until: {output: verdict, equals: PASS}, max_rounds: 2}
`
	r, req := runFixture(t, source, storage.Project{})
	settings, err := r.m.Settings(t.Context())
	check(t, err)
	for _, tc := range []struct {
		defaultSeconds int
		seconds        int64
		untimed        []string
	}{
		{0, 2, []string{"first", "after"}},
		{10, 22, nil},
	} {
		settings.TimeoutSeconds = tc.defaultSeconds
		check(t, r.m.SaveSettings(t.Context(), settings))
		v, err := r.m.ReviewWorkflow(t.Context(), req.ProjectID, req.WorkflowID)
		check(t, err)
		req.Digest = v.Digest
		check(t, r.m.ConfirmWorkflow(t.Context(), req.ProjectID, req.WorkflowID, req.VersionID, req.Digest))
		l, err := r.plan(t.Context(), req)
		check(t, err)
		if p := l.preview; p.LongestSeconds != tc.seconds || !slices.Equal(p.UntimedSteps, tc.untimed) {
			t.Errorf("default %d: %d seconds, untimed %v", tc.defaultSeconds, p.LongestSeconds, p.UntimedSteps)
		}
	}
}
