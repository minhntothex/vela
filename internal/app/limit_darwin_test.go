package app

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/minhntothex/vela/internal/executor"
	"github.com/minhntothex/vela/internal/storage"
)

// A limit reported by the fake Claude pauses the run, and Resume finishes it in
// a reopened app.
func TestUsageLimitPauseAndResume(t *testing.T) {
	for _, edit := range []bool{true, false} {
		t.Run("changed "+strconv.FormatBool(edit), func(t *testing.T) {
			a := newExampleApp(t, `version: 1
name: Usage limit
steps:
  - id: checklist
    type: agent
    agent: claude
    prompt: Write a short checklist
`)
			check(t, os.WriteFile(filepath.Join(a.trace, "limit"), nil, 0600))
			if edit {
				check(t, os.WriteFile(filepath.Join(a.trace, "edit"), nil, 0600))
			}
			listed := func() bool {
				t.Helper()
				page, err := a.execs.ListRuns(a.ctx, storage.HistoryFilter{})
				check(t, err)
				if len(page.Items) != 1 {
					t.Fatalf("list: %+v", page.Items)
				}
				return page.Items[0].UsageLimit
			}

			_, detail := a.run()
			limit := detail.UsageLimit
			if detail.Status != storage.Paused || limit == nil || limit.StepID != "checklist" || limit.Agent != "claude" ||
				limit.Kind != executor.LimitUsage || limit.ResetsMS <= time.Now().UnixMilli() || limit.ChangedWorkspace != edit || !listed() {
				t.Fatalf("paused run: %s %+v", detail.Status, limit)
			}
			if got := detail.Steps[0].Attempts[0].Reason; got != "Agent: Weekly limit reached" {
				t.Fatalf("reason = %q", got)
			}
			preview := a.control(detail.RunID, "resume")
			if preview.UsageLimit == nil || *preview.UsageLimit != *limit || strings.Contains(preview.Summary, "changed files") != edit {
				t.Fatalf("preview: %+v", preview)
			}

			a.close()
			a.open()
			_, err := a.r.ResumeRun(a.ctx, detail.RunID)
			check(t, err)
			detail = a.settled(detail.RunID)
			if detail.Status != storage.Completed || detail.UsageLimit != nil || listed() || len(detail.Steps[0].Attempts) != 2 {
				t.Fatalf("resumed run: %+v", detail)
			}
			a.wantStarts("checklist", "checklist")
			// The native dialog of the resume says it too.
			if warning := a.warnings["resume"]; strings.Contains(warning, "changed files") != edit {
				t.Fatalf("confirmation: %q", warning)
			}
		})
	}
}
