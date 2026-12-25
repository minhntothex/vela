package app

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/minhntothex/vela/internal/desktop"
	"github.com/minhntothex/vela/internal/executor"
	"github.com/minhntothex/vela/internal/storage"
	"github.com/minhntothex/vela/internal/workflow"
	"github.com/minhntothex/vela/internal/workspace"
)

type autoResumeHarness struct {
	t         *testing.T
	ctx       context.Context
	trace     string
	repo      string
	state     string
	bin       string
	m         *Management
	r         *Runs
	execs     *Executions
	close     func()
	project   storage.Project
	workflow  Workflow
	req       RunRequest
	clock     time.Time
	clockMu   sync.Mutex
	mu        sync.Mutex
	confirms  int
	warnings  map[string]string
	changes   []string
	notes     []desktop.Notification
	notesOn   atomic.Bool
	notifier  *desktop.Notifier
	fakePath  string
	secondary string
}

func newAutoResumeHarness(t *testing.T, source string) *autoResumeHarness {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	t.Cleanup(cancel)
	h := &autoResumeHarness{
		t:        t,
		ctx:      ctx,
		trace:    t.TempDir(),
		repo:     t.TempDir(),
		state:    t.TempDir(),
		bin:      t.TempDir(),
		clock:    time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC),
		warnings: make(map[string]string),
	}
	h.notesOn.Store(true)
	h.fakePath = filepath.Join(h.bin, "claude")
	h.writeFakeClaude(h.fakePath)
	t.Setenv("PATH", h.bin+":/usr/bin:/bin")
	t.Setenv("HOME", t.TempDir())
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")

	gitInit := &exampleApp{t: t, ctx: ctx, repo: h.repo}
	gitInit.git("init", "-q")
	check(t, os.WriteFile(filepath.Join(h.repo, "notes.txt"), []byte("committed\n"), 0600))
	gitInit.git("add", "notes.txt")
	gitInit.git("-c", "user.name=Vela Test", "-c", "user.email=test@example.invalid", "commit", "-qm", "base")

	h.open()
	var err error
	h.project, err = h.m.SaveProject(ctx, storage.Project{Name: "Example", Root: h.repo})
	check(t, err)
	h.workflow, err = h.m.ImportWorkflow(ctx, source)
	check(t, err)
	v, err := h.m.ReviewWorkflow(ctx, h.project.ID, h.workflow.ID)
	check(t, err)
	check(t, h.m.ConfirmWorkflow(ctx, h.project.ID, h.workflow.ID, h.workflow.VersionID, v.Digest))
	h.req = RunRequest{
		ProjectID:  h.project.ID,
		WorkflowID: h.workflow.ID,
		VersionID:  h.workflow.VersionID,
		Digest:     v.Digest,
		Inputs:     map[string]string{},
		AutoResume: true,
	}
	return h
}

func (h *autoResumeHarness) writeFakeClaude(path string) {
	h.t.Helper()
	writeScript(h.t, path, `trace='`+h.trace+`'
case "$1" in
--version) echo '2.1.346 (Claude Code)'; exit 0 ;;
auth) echo '{"loggedIn":true}'; exit 0 ;;
esac
IFS= read -r line
echo start >>"$trace/starts"
[ -f "$trace/edit" ] && echo edited >>notes.txt
n=0
while [ -f "$trace/hold" ] && [ "$n" -lt 600 ]; do sleep 0.05; n=$((n+1)); done
`+fakeInit+`if [ -f "$trace/limits" ] && [ -s "$trace/limits" ]; then
IFS= read -r spec <"$trace/limits"
tail -n +2 "$trace/limits" >"$trace/limits.next"
mv "$trace/limits.next" "$trace/limits"
set -- $spec
kind="$1"
resets="$2"
if [ "$kind" = "credits" ]; then
  if [ -n "$resets" ] && [ "$resets" != "0" ]; then
    printf '{"type":"rate_limit_event","session_id":"s","rate_limit_info":{"status":"rejected","resetsAt":%s}}\n' "$resets"
  fi
  echo '{"type":"result","session_id":"s","subtype":"success","is_error":true,"api_error_status":402,"api_error":"credits_required","stop_reason":"stop_sequence","result":"Credits required"}'
  exit 1
fi
if [ -n "$resets" ] && [ "$resets" != "0" ]; then
  printf '{"type":"rate_limit_event","session_id":"s","rate_limit_info":{"status":"rejected","resetsAt":%s}}\n' "$resets"
fi
echo '{"type":"result","session_id":"s","subtype":"success","is_error":true,"api_error_status":429,"api_error":"usage_limit_reached","stop_reason":"stop_sequence","result":"Weekly limit reached"}'
exit 1
fi
echo '{"type":"result","session_id":"s","subtype":"success","is_error":false,"stop_reason":"end_turn","result":"DONE"}'
`)
}

func (h *autoResumeHarness) now() time.Time {
	h.clockMu.Lock()
	defer h.clockMu.Unlock()
	return h.clock
}

func (h *autoResumeHarness) setNow(tm time.Time) {
	h.clockMu.Lock()
	h.clock = tm
	h.clockMu.Unlock()
}

func (h *autoResumeHarness) advance(d time.Duration) {
	h.clockMu.Lock()
	h.clock = h.clock.Add(d)
	h.clockMu.Unlock()
}

func (h *autoResumeHarness) queueLimits(specs ...string) {
	h.t.Helper()
	check(h.t, os.WriteFile(filepath.Join(h.trace, "limits"), []byte(strings.Join(specs, "\n")+"\n"), 0600))
}

func (h *autoResumeHarness) open() {
	h.t.Helper()
	h.m, h.r, h.execs, h.close = openPersistentControlsApp(h.t, h.ctx, h.state, filepath.Join(h.state, "vela.db"))
	h.r.setClock(h.now)
	h.r.confirm = func(ctx context.Context, _ Review, preview RunPreview, start bool) bool {
		if start {
			h.mu.Lock()
			h.confirms++
			h.warnings[ConfirmActionFromContext(ctx).Kind] = preview.Warning
			h.mu.Unlock()
		}
		return true
	}
	execs := h.execs
	h.notifier = desktop.NewNotifier(desktop.NotifierConfig{
		Enabled: func(context.Context) bool { return h.notesOn.Load() },
		Describe: func(ctx context.Context, runID string) (desktop.RunDescriptor, bool) {
			snap, err := execs.GetRunSnapshot(ctx, runID)
			if err != nil {
				return desktop.RunDescriptor{}, false
			}
			return desktop.RunDescriptor{
				WorkflowName: snap.WorkflowName,
				ProjectName:  snap.ProjectName,
				Status:       string(snap.Status),
			}, true
		},
		Send: func(n desktop.Notification) error {
			h.mu.Lock()
			h.notes = append(h.notes, n)
			h.mu.Unlock()
			return nil
		},
	})
	AttachAutoResumeCallbacks(
		h.r,
		func(runID string) {
			h.mu.Lock()
			h.changes = append(h.changes, runID)
			h.mu.Unlock()
		},
		func(runID string, sequence int64, reason string) {
			h.notifier.NotifyAutoResumeStopped(context.Background(), runID, sequence, reason)
		},
	)
}

func (h *autoResumeHarness) start(req RunRequest) (RunPreview, RunResult) {
	h.t.Helper()
	preview, err := h.r.PreviewRun(h.ctx, req)
	check(h.t, err)
	res, err := h.r.StartRun(h.ctx, preview.Token)
	check(h.t, err)
	return preview, res
}

func (h *autoResumeHarness) waitStopped(runID string) storage.RunDetail {
	h.t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for {
		detail, err := h.execs.GetRunSnapshot(h.ctx, runID)
		check(h.t, err)
		h.r.mu.Lock()
		busy := h.r.hasActiveRunLocked(runID) || h.r.autoResumeSettling[runID]
		h.r.mu.Unlock()
		if detail.Status != storage.Running && !busy {
			return detail
		}
		if time.Now().After(deadline) {
			h.t.Fatalf("run %s did not settle: status=%s busy=%t", runID, detail.Status, busy)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func (h *autoResumeHarness) status(runID string) AutoResumeStatus {
	h.t.Helper()
	st, err := h.r.AutoResumeStatus(h.ctx, runID)
	check(h.t, err)
	return st
}

func (h *autoResumeHarness) confirmCount() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.confirms
}

func (h *autoResumeHarness) stoppedNotes(runID string) []desktop.Notification {
	h.mu.Lock()
	defer h.mu.Unlock()
	var out []desktop.Notification
	for _, n := range h.notes {
		if n.RunID == runID && n.Kind == "auto_resume_stopped" {
			out = append(out, n)
		}
	}
	return out
}

func (h *autoResumeHarness) startsCount() int {
	data, err := os.ReadFile(filepath.Join(h.trace, "starts"))
	if err != nil {
		return 0
	}
	return len(strings.Fields(string(data)))
}

const simpleAutoResumeYAML = `version: 1
name: Auto resume check
steps:
  - id: checklist
    type: agent
    agent: claude
    prompt: Write a short checklist
`

func TestAutoResumeFullPathAndConfirmation(t *testing.T) {
	h := newAutoResumeHarness(t, simpleAutoResumeYAML)
	resetAt := time.Now().Add(20 * time.Minute).Truncate(time.Second)
	h.setNow(resetAt.Add(-10 * time.Minute))
	h.queueLimits(fmt.Sprintf("usage %d", resetAt.Unix()))

	preview, res := h.start(h.req)
	if !preview.AutoResume {
		t.Fatal("preview.AutoResume = false")
	}
	if !strings.Contains(h.warnings["start"], autoResumeNotice) {
		t.Fatalf("confirmation warning = %q", h.warnings["start"])
	}
	detail := h.waitStopped(res.ID)
	if detail.Status != storage.Paused || detail.UsageLimit == nil {
		t.Fatalf("expected paused at limit: %+v", detail)
	}

	wantDue := resetAt.Add(time.Minute)
	st := h.status(res.ID)
	if !st.Enabled || st.Used != 0 || st.Max != 3 || st.PlannedMS != wantDue.UnixMilli() || st.Waiting || st.Reason != "" {
		t.Fatalf("unexpected planned status: %+v", st)
	}

	// One second before due: nothing happens.
	h.setNow(wantDue.Add(-time.Second))
	h.r.checkAutoResumes(h.ctx)
	if h.startsCount() != 1 {
		t.Fatalf("resumed too early: starts=%d", h.startsCount())
	}

	// At due time: resumes without any call to confirm.
	confirmsBefore := h.confirmCount()
	h.setNow(wantDue)
	h.r.checkAutoResumes(h.ctx)
	detail = h.waitStopped(res.ID)
	if detail.Status != storage.Completed {
		t.Fatalf("expected completed after auto-resume: %+v", detail)
	}
	if h.confirmCount() != confirmsBefore {
		t.Fatalf("confirm called during auto-resume: before=%d after=%d", confirmsBefore, h.confirmCount())
	}
	st = h.status(res.ID)
	if !st.Enabled || st.Used != 1 || st.Max != 3 || st.PlannedMS != 0 || st.Waiting || st.Reason != "" {
		t.Fatalf("unexpected final status: %+v", st)
	}
	if len(h.stoppedNotes(res.ID)) != 0 {
		t.Fatalf("unexpected stopped notification: %+v", h.stoppedNotes(res.ID))
	}
	h.mu.Lock()
	changes := slices.Clone(h.changes)
	h.mu.Unlock()
	if !slices.Contains(changes, res.ID) {
		t.Fatal("expected auto-resume change callback")
	}
}

func TestAutoResumeDisabledDoesNothing(t *testing.T) {
	h := newAutoResumeHarness(t, simpleAutoResumeYAML)
	resetAt := time.Now().Add(20 * time.Minute).Truncate(time.Second)
	h.setNow(resetAt.Add(-10 * time.Minute))
	h.queueLimits(fmt.Sprintf("usage %d", resetAt.Unix()))

	req := h.req
	req.AutoResume = false
	preview, res := h.start(req)
	if preview.AutoResume || strings.Contains(h.warnings["start"], autoResumeNotice) {
		t.Fatalf("auto-resume leaked when disabled: %+v %q", preview.AutoResume, h.warnings["start"])
	}
	detail := h.waitStopped(res.ID)
	if detail.Status != storage.Paused {
		t.Fatalf("status = %s", detail.Status)
	}
	st := h.status(res.ID)
	if st != (AutoResumeStatus{}) {
		t.Fatalf("disabled status = %+v", st)
	}
	h.setNow(resetAt.Add(time.Hour))
	h.r.checkAutoResumes(h.ctx)
	if h.startsCount() != 1 {
		t.Fatalf("resumed when disabled: starts=%d", h.startsCount())
	}
}

func TestAutoResumeSamePlanIncludesChoice(t *testing.T) {
	h := newAutoResumeHarness(t, simpleAutoResumeYAML)
	reqOff := h.req
	reqOff.AutoResume = false
	a, err := h.r.plan(h.ctx, h.req)
	check(t, err)
	b, err := h.r.plan(h.ctx, reqOff)
	check(t, err)
	if samePlan(a, b) {
		t.Fatal("samePlan ignored AutoResume choice")
	}
}

func TestAutoResumeReasonsAtoF(t *testing.T) {
	resetAt := time.Now().Add(30 * time.Minute).Truncate(time.Second)

	t.Run("a credit limit", func(t *testing.T) {
		h := newAutoResumeHarness(t, simpleAutoResumeYAML)
		h.setNow(resetAt.Add(-10 * time.Minute))
		h.queueLimits(fmt.Sprintf("credits %d", resetAt.Unix()))
		_, res := h.start(h.req)
		h.waitStopped(res.ID)
		st := h.status(res.ID)
		if st.PlannedMS != 0 || st.Reason != reasonAutoResumeCredit {
			t.Fatalf("status = %+v", st)
		}
		if len(h.stoppedNotes(res.ID)) != 0 {
			t.Fatalf("plan never made should not notify: %+v", h.stoppedNotes(res.ID))
		}
	})

	t.Run("b unknown reset time", func(t *testing.T) {
		h := newAutoResumeHarness(t, simpleAutoResumeYAML)
		h.setNow(resetAt.Add(-10 * time.Minute))
		h.queueLimits("usage 0")
		_, res := h.start(h.req)
		h.waitStopped(res.ID)
		st := h.status(res.ID)
		if st.PlannedMS != 0 || st.Reason != reasonAutoResumeNoReset {
			t.Fatalf("status = %+v", st)
		}
	})

	t.Run("c workspace-write level", func(t *testing.T) {
		h := newAutoResumeHarness(t, `version: 1
name: Write step
steps:
  - id: checklist
    type: agent
    agent: claude
    profile: writer
    prompt: Write a short checklist
`)
		_, err := h.m.SaveProfile(h.ctx, storage.Profile{
			Name:       "writer",
			Agent:      "claude",
			Executable: h.fakePath,
			Permission: "workspace-write",
		})
		check(t, err)
		v, err := h.m.ReviewWorkflow(h.ctx, h.project.ID, h.workflow.ID)
		check(t, err)
		check(t, h.m.ConfirmWorkflow(h.ctx, h.project.ID, h.workflow.ID, h.workflow.VersionID, v.Digest))
		h.req.Digest = v.Digest
		h.setNow(resetAt.Add(-10 * time.Minute))
		h.queueLimits(fmt.Sprintf("usage %d", resetAt.Unix()))
		_, res := h.start(h.req)
		h.waitStopped(res.ID)
		st := h.status(res.ID)
		if st.PlannedMS != 0 || st.Reason != reasonAutoResumeStepPolicy {
			t.Fatalf("status = %+v", st)
		}
	})

	t.Run("c read-only with MCP servers", func(t *testing.T) {
		h := newAutoResumeHarness(t, `version: 1
name: MCP step
steps:
  - id: checklist
    type: agent
    agent: claude
    profile: mcp-reader
    prompt: Write a short checklist
`)
		_, err := h.m.SaveProfile(h.ctx, storage.Profile{
			Name:       "mcp-reader",
			Agent:      "claude",
			Executable: h.fakePath,
			Permission: "read-only",
			MCPServers: true,
		})
		check(t, err)
		v, err := h.m.ReviewWorkflow(h.ctx, h.project.ID, h.workflow.ID)
		check(t, err)
		check(t, h.m.ConfirmWorkflow(h.ctx, h.project.ID, h.workflow.ID, h.workflow.VersionID, v.Digest))
		h.req.Digest = v.Digest
		h.setNow(resetAt.Add(-10 * time.Minute))
		h.queueLimits(fmt.Sprintf("usage %d", resetAt.Unix()))
		_, res := h.start(h.req)
		h.waitStopped(res.ID)
		st := h.status(res.ID)
		if st.PlannedMS != 0 || st.Reason != reasonAutoResumeStepPolicy {
			t.Fatalf("status = %+v", st)
		}
	})

	t.Run("d changed workspace files", func(t *testing.T) {
		h := newAutoResumeHarness(t, simpleAutoResumeYAML)
		h.setNow(resetAt.Add(-10 * time.Minute))
		check(t, os.WriteFile(filepath.Join(h.trace, "edit"), nil, 0600))
		h.queueLimits(fmt.Sprintf("usage %d", resetAt.Unix()))
		_, res := h.start(h.req)
		h.waitStopped(res.ID)
		st := h.status(res.ID)
		if st.PlannedMS != 0 || st.Reason != reasonAutoResumeChangedFiles {
			t.Fatalf("status = %+v", st)
		}
	})

	t.Run("e three resumes used and second limit", func(t *testing.T) {
		h := newAutoResumeHarness(t, simpleAutoResumeYAML)
		base := time.Now().Add(20 * time.Minute).Truncate(time.Second)
		h.setNow(base.Add(-10 * time.Minute))
		h.queueLimits(
			fmt.Sprintf("usage %d", base.Unix()),
			fmt.Sprintf("usage %d", base.Add(10*time.Minute).Unix()),
			fmt.Sprintf("usage %d", base.Add(20*time.Minute).Unix()),
			fmt.Sprintf("usage %d", base.Add(30*time.Minute).Unix()),
		)
		_, res := h.start(h.req)
		h.waitStopped(res.ID)
		for i := 1; i <= 3; i++ {
			st := h.status(res.ID)
			if st.PlannedMS == 0 || st.Used != i-1 {
				t.Fatalf("round %d planned status = %+v", i, st)
			}
			h.setNow(time.UnixMilli(st.PlannedMS))
			h.r.checkAutoResumes(h.ctx)
			h.waitStopped(res.ID)
		}
		st := h.status(res.ID)
		if st.Used != 3 || st.Max != 3 || st.PlannedMS != 0 || !strings.Contains(st.Reason, "3") {
			t.Fatalf("after 3 resumes: %+v", st)
		}
		if h.startsCount() != 4 {
			t.Fatalf("starts = %d, want 4", h.startsCount())
		}
	})

	t.Run("f restart then manual resume re-enables auto-resume", func(t *testing.T) {
		h := newAutoResumeHarness(t, simpleAutoResumeYAML)
		base := time.Now().Add(20 * time.Minute).Truncate(time.Second)
		h.setNow(base.Add(-10 * time.Minute))
		h.queueLimits(
			fmt.Sprintf("usage %d", base.Unix()),
			fmt.Sprintf("usage %d", base.Add(10*time.Minute).Unix()),
			fmt.Sprintf("usage %d", base.Add(20*time.Minute).Unix()),
		)
		_, res := h.start(h.req)
		h.waitStopped(res.ID)

		// First auto-resume brings stored count to 1, then hits a second limit.
		st := h.status(res.ID)
		h.setNow(time.UnixMilli(st.PlannedMS))
		h.r.checkAutoResumes(h.ctx)
		h.waitStopped(res.ID)

		// Restart Vela: nothing in memory, status gives reason f.
		h.close()
		h.open()
		st = h.status(res.ID)
		if st.Used != 1 || st.PlannedMS != 0 || st.Reason != reasonAutoResumeRestarted {
			t.Fatalf("after restart: %+v", st)
		}
		h.setNow(base.Add(time.Hour))
		h.r.checkAutoResumes(h.ctx)
		if h.startsCount() != 2 {
			t.Fatalf("resumed after restart: starts=%d", h.startsCount())
		}

		// Manual resume is confirmed, hits third limit, and auto-resume works again with stored count 1 -> 2.
		_, err := h.r.ResumeRun(h.ctx, res.ID)
		check(t, err)
		h.waitStopped(res.ID)
		st = h.status(res.ID)
		if st.Used != 1 || st.PlannedMS == 0 || st.Reason != "" {
			t.Fatalf("after manual resume: %+v", st)
		}
		h.setNow(time.UnixMilli(st.PlannedMS))
		h.r.checkAutoResumes(h.ctx)
		detail := h.waitStopped(res.ID)
		if detail.Status != storage.Completed {
			t.Fatalf("final status = %s", detail.Status)
		}
		st = h.status(res.ID)
		if st.Used != 2 {
			t.Fatalf("final used = %d, want 2", st.Used)
		}
	})
}

func TestAutoResumePastResetPlansOneMinuteFromNow(t *testing.T) {
	h := newAutoResumeHarness(t, simpleAutoResumeYAML)
	resetAt := time.Now().Add(5 * time.Minute).Truncate(time.Second)
	// Fake clock is already past resetAt when the worker ends.
	now := resetAt.Add(10 * time.Minute)
	h.setNow(now)
	h.queueLimits(fmt.Sprintf("usage %d", resetAt.Unix()))
	_, res := h.start(h.req)
	h.waitStopped(res.ID)
	st := h.status(res.ID)
	if st.PlannedMS != now.Add(time.Minute).UnixMilli() {
		t.Fatalf("planned = %d, want %d", st.PlannedMS, now.Add(time.Minute).UnixMilli())
	}
}

func TestAutoResumeDueTimeDropsAndNotifiesOnce(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(t *testing.T, h *autoResumeHarness, runID string)
	}{
		{
			name: "changed profile level",
			mutate: func(t *testing.T, h *autoResumeHarness, _ string) {
				profiles, err := h.m.ListProfiles(h.ctx)
				check(t, err)
				p := profiles[0]
				p.Permission = "workspace-write"
				_, err = h.m.SaveProfile(h.ctx, p)
				check(t, err)
			},
		},
		{
			name: "replaced executable",
			mutate: func(t *testing.T, h *autoResumeHarness, _ string) {
				tmp := h.fakePath + ".new"
				h.writeFakeClaude(tmp)
				check(t, os.Rename(tmp, h.fakePath))
			},
		},
		{
			name: "new workflow version",
			mutate: func(t *testing.T, h *autoResumeHarness, _ string) {
				w := h.workflow
				w.Definition.Name = "Auto resume check v2"
				saved, err := h.m.SaveWorkflow(h.ctx, w)
				check(t, err)
				v, err := h.m.ReviewWorkflow(h.ctx, h.project.ID, saved.ID)
				check(t, err)
				check(t, h.m.ConfirmWorkflow(h.ctx, h.project.ID, saved.ID, saved.VersionID, v.Digest))
			},
		},
		{
			name: "changed prompt file",
			mutate: func(t *testing.T, h *autoResumeHarness, _ string) {
				check(t, os.WriteFile(filepath.Join(h.repo, "prompt.md"), []byte("Updated prompt text\n"), 0600))
			},
		},
		{
			name: "changed project setting",
			mutate: func(t *testing.T, h *autoResumeHarness, _ string) {
				p := h.project
				p.ContextFiles = map[string]string{"notes": "notes.txt"}
				_, err := h.m.SaveProject(h.ctx, p)
				check(t, err)
			},
		},
		{
			name: "trust removed",
			mutate: func(t *testing.T, h *autoResumeHarness, _ string) {
				check(t, h.m.db.RevokeReview(h.ctx, h.project.ID, h.workflow.VersionID))
			},
		},
		{
			name: "workspace file changed",
			mutate: func(t *testing.T, h *autoResumeHarness, _ string) {
				check(t, os.WriteFile(filepath.Join(h.repo, "notes.txt"), []byte("modified outside\n"), 0600))
			},
		},
		{
			name: "survivor warning",
			mutate: func(t *testing.T, h *autoResumeHarness, _ string) {
				// Record another interrupted run in the same workspace.
				otherID := "survivor-run"
				v, err := h.m.prepare(h.ctx, h.project.ID, h.workflow.ID, map[string]string{}, false)
				check(t, err)
				check(t, h.m.db.SaveReviewedSnapshot(h.ctx, v.key, otherID, v.frozen))
				_, err = h.m.db.StartRun(h.ctx, otherID)
				check(t, err)
				key := executor.AttemptKey{RunID: otherID, StepID: "checklist", AttemptID: "a1"}
				check(t, h.m.db.BeginAttempt(h.ctx, key))
				_, err = h.m.db.CommitOutcome(h.ctx, key, storage.Interrupted, nil, nil, storage.OutcomeOptions{Uncertain: true})
				check(t, err)
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			source := simpleAutoResumeYAML
			if tc.name == "changed profile level" {
				source = `version: 1
name: Auto resume check
steps:
  - id: checklist
    type: agent
    agent: claude
    profile: reader
    prompt: Write a short checklist
`
			} else if tc.name == "changed prompt file" {
				source = `version: 1
name: Auto resume check
steps:
  - id: checklist
    type: agent
    agent: claude
    prompt_file: prompt.md
`
			}
			h := newAutoResumeHarness(t, simpleAutoResumeYAML)
			if tc.name == "changed profile level" {
				_, err := h.m.SaveProfile(h.ctx, storage.Profile{
					Name:       "reader",
					Agent:      "claude",
					Executable: h.fakePath,
					Permission: "read-only",
				})
				check(t, err)
			}
			if tc.name == "changed prompt file" {
				check(t, os.WriteFile(filepath.Join(h.repo, "prompt.md"), []byte("Write a short checklist\n"), 0600))
				gitAdd := &exampleApp{t: t, ctx: h.ctx, repo: h.repo}
				gitAdd.git("add", "prompt.md")
				gitAdd.git("-c", "user.name=Vela Test", "-c", "user.email=test@example.invalid", "commit", "-qm", "prompt")
			}
			if source != simpleAutoResumeYAML {
				var err error
				h.workflow, err = h.m.ImportWorkflow(h.ctx, source)
				check(t, err)
				v, err := h.m.ReviewWorkflow(h.ctx, h.project.ID, h.workflow.ID)
				check(t, err)
				check(t, h.m.ConfirmWorkflow(h.ctx, h.project.ID, h.workflow.ID, h.workflow.VersionID, v.Digest))
				h.req.WorkflowID = h.workflow.ID
				h.req.VersionID = h.workflow.VersionID
				h.req.Digest = v.Digest
			}

			resetAt := time.Now().Add(20 * time.Minute).Truncate(time.Second)
			h.setNow(resetAt.Add(-10 * time.Minute))
			h.queueLimits(fmt.Sprintf("usage %d", resetAt.Unix()))
			_, res := h.start(h.req)
			h.waitStopped(res.ID)

			tc.mutate(t, h, res.ID)

			due := resetAt.Add(time.Minute)
			h.setNow(due)
			h.r.checkAutoResumes(h.ctx)
			// Second check must not retry or re-notify.
			h.setNow(due.Add(time.Minute))
			h.r.checkAutoResumes(h.ctx)

			if h.startsCount() != 1 {
				t.Fatalf("started despite %s: starts=%d", tc.name, h.startsCount())
			}
			st := h.status(res.ID)
			if st.PlannedMS != 0 || st.Used != 0 || st.Reason == "" {
				t.Fatalf("status after drop = %+v", st)
			}
			notes := h.stoppedNotes(res.ID)
			if len(notes) != 1 || notes[0].Title != "Automatic resume stopped" ||
				!strings.Contains(notes[0].Body, h.project.Name) || !strings.Contains(notes[0].Body, st.Reason) {
				t.Fatalf("stopped notes = %+v", notes)
			}
		})
	}
}

func TestAutoResumeBusySlotAndBusyLease(t *testing.T) {
	t.Run("no free slot", func(t *testing.T) {
		h := newAutoResumeHarness(t, simpleAutoResumeYAML)
		resetAt := time.Now().Add(20 * time.Minute).Truncate(time.Second)
		h.setNow(resetAt.Add(-10 * time.Minute))
		h.queueLimits(fmt.Sprintf("usage %d", resetAt.Unix()))
		_, res := h.start(h.req)
		h.waitStopped(res.ID)

		// Occupy the single concurrent slot.
		h.r.mu.Lock()
		h.r.active["other"] = &worker{id: "other"}
		h.r.mu.Unlock()

		due := resetAt.Add(time.Minute)
		h.setNow(due)
		h.r.checkAutoResumes(h.ctx)
		st := h.status(res.ID)
		if st.PlannedMS != due.UnixMilli() || !st.Waiting || st.Used != 0 || st.Reason != reasonAutoResumeWaitSlot {
			t.Fatalf("waiting status = %+v", st)
		}
		if len(h.stoppedNotes(res.ID)) != 0 {
			t.Fatalf("busy should not notify: %+v", h.stoppedNotes(res.ID))
		}

		// Free the slot and check again: resumes with count 1.
		h.r.mu.Lock()
		delete(h.r.active, "other")
		h.r.mu.Unlock()
		h.setNow(due.Add(30 * time.Second))
		h.r.checkAutoResumes(h.ctx)
		detail := h.waitStopped(res.ID)
		if detail.Status != storage.Completed || h.status(res.ID).Used != 1 {
			t.Fatalf("after slot freed: status=%s auto=%+v", detail.Status, h.status(res.ID))
		}
	})

	t.Run("workspace lease held", func(t *testing.T) {
		h := newAutoResumeHarness(t, simpleAutoResumeYAML)
		resetAt := time.Now().Add(20 * time.Minute).Truncate(time.Second)
		h.setNow(resetAt.Add(-10 * time.Minute))
		h.queueLimits(fmt.Sprintf("usage %d", resetAt.Unix()))
		_, res := h.start(h.req)
		h.waitStopped(res.ID)

		// Hold an exclusive workspace lease from another run.
		lease, err := workspace.Acquire(h.repo, "other-run", []workflow.Step{{ID: "w", Type: workflow.Command}}, nil)
		check(t, err)
		defer lease.Release(true)

		due := resetAt.Add(time.Minute)
		h.setNow(due)
		h.r.checkAutoResumes(h.ctx)
		st := h.status(res.ID)
		if st.PlannedMS != due.UnixMilli() || !st.Waiting || st.Used != 0 || st.Reason != reasonAutoResumeWaitWorkspace {
			t.Fatalf("waiting status = %+v", st)
		}

		check(t, lease.Release(true))
		h.setNow(due.Add(30 * time.Second))
		h.r.checkAutoResumes(h.ctx)
		detail := h.waitStopped(res.ID)
		if detail.Status != storage.Completed || h.status(res.ID).Used != 1 {
			t.Fatalf("after lease released: status=%s auto=%+v", detail.Status, h.status(res.ID))
		}
	})
}

func TestAutoResumeClockJumpCancelManualActionsAndShutdown(t *testing.T) {
	t.Run("clock jump after sleep", func(t *testing.T) {
		h := newAutoResumeHarness(t, simpleAutoResumeYAML)
		resetAt := time.Now().Add(20 * time.Minute).Truncate(time.Second)
		h.setNow(resetAt.Add(-10 * time.Minute))
		h.queueLimits(fmt.Sprintf("usage %d", resetAt.Unix()))
		_, res := h.start(h.req)
		h.waitStopped(res.ID)
		// Jump 3 hours ahead as if the Mac slept.
		h.advance(3 * time.Hour)
		h.r.checkAutoResumes(h.ctx)
		detail := h.waitStopped(res.ID)
		if detail.Status != storage.Completed || h.status(res.ID).Used != 1 {
			t.Fatalf("after clock jump: status=%s auto=%+v", detail.Status, h.status(res.ID))
		}
	})

	t.Run("cancel plan", func(t *testing.T) {
		h := newAutoResumeHarness(t, simpleAutoResumeYAML)
		resetAt := time.Now().Add(20 * time.Minute).Truncate(time.Second)
		h.setNow(resetAt.Add(-10 * time.Minute))
		h.queueLimits(fmt.Sprintf("usage %d", resetAt.Unix()))
		_, res := h.start(h.req)
		h.waitStopped(res.ID)

		check(t, h.r.CancelAutoResume(h.ctx, res.ID))
		st := h.status(res.ID)
		if st.PlannedMS != 0 || st.Reason != reasonAutoResumeCancelled {
			t.Fatalf("cancelled status = %+v", st)
		}
		h.setNow(resetAt.Add(time.Hour))
		h.r.checkAutoResumes(h.ctx)
		if h.startsCount() != 1 {
			t.Fatalf("resumed after cancel: starts=%d", h.startsCount())
		}
		// User can still resume manually.
		_, err := h.r.ResumeRun(h.ctx, res.ID)
		check(t, err)
		detail := h.waitStopped(res.ID)
		if detail.Status != storage.Completed {
			t.Fatalf("manual resume after cancel = %s", detail.Status)
		}
	})

	t.Run("manual resume before due", func(t *testing.T) {
		h := newAutoResumeHarness(t, simpleAutoResumeYAML)
		resetAt := time.Now().Add(20 * time.Minute).Truncate(time.Second)
		h.setNow(resetAt.Add(-10 * time.Minute))
		h.queueLimits(fmt.Sprintf("usage %d", resetAt.Unix()))
		_, res := h.start(h.req)
		h.waitStopped(res.ID)

		_, err := h.r.ResumeRun(h.ctx, res.ID)
		check(t, err)
		h.waitStopped(res.ID)
		h.setNow(resetAt.Add(time.Hour))
		h.r.checkAutoResumes(h.ctx)
		if h.startsCount() != 2 || len(h.stoppedNotes(res.ID)) != 0 {
			t.Fatalf("manual resume before due: starts=%d notes=%+v", h.startsCount(), h.stoppedNotes(res.ID))
		}
	})

	t.Run("skip before due", func(t *testing.T) {
		h := newAutoResumeHarness(t, simpleAutoResumeYAML)
		resetAt := time.Now().Add(20 * time.Minute).Truncate(time.Second)
		h.setNow(resetAt.Add(-10 * time.Minute))
		h.queueLimits(fmt.Sprintf("usage %d", resetAt.Unix()))
		_, res := h.start(h.req)
		detail := h.waitStopped(res.ID)

		check(t, h.r.SkipStep(h.ctx, StepControlRequest{RunID: res.ID, StepID: "checklist", Sequence: detail.LastSequence}))
		h.setNow(resetAt.Add(time.Hour))
		h.r.checkAutoResumes(h.ctx)
		if h.startsCount() != 1 || len(h.stoppedNotes(res.ID)) != 0 {
			t.Fatalf("skip before due: starts=%d notes=%+v", h.startsCount(), h.stoppedNotes(res.ID))
		}
	})

	t.Run("cancel run before due", func(t *testing.T) {
		h := newAutoResumeHarness(t, simpleAutoResumeYAML)
		resetAt := time.Now().Add(20 * time.Minute).Truncate(time.Second)
		h.setNow(resetAt.Add(-10 * time.Minute))
		h.queueLimits(fmt.Sprintf("usage %d", resetAt.Unix()))
		_, res := h.start(h.req)
		h.waitStopped(res.ID)

		check(t, h.r.CancelActiveRun(h.ctx, res.ID))
		h.setNow(resetAt.Add(time.Hour))
		h.r.checkAutoResumes(h.ctx)
		if h.startsCount() != 1 || len(h.stoppedNotes(res.ID)) != 0 {
			t.Fatalf("cancel run before due: starts=%d notes=%+v", h.startsCount(), h.stoppedNotes(res.ID))
		}
	})

	t.Run("shutdown while due", func(t *testing.T) {
		h := newAutoResumeHarness(t, simpleAutoResumeYAML)
		resetAt := time.Now().Add(20 * time.Minute).Truncate(time.Second)
		h.setNow(resetAt.Add(-10 * time.Minute))
		h.queueLimits(fmt.Sprintf("usage %d", resetAt.Unix()))
		_, res := h.start(h.req)
		h.waitStopped(res.ID)

		ShutdownRuns(h.r)
		h.setNow(resetAt.Add(time.Hour))
		h.r.checkAutoResumes(h.ctx)
		if h.startsCount() != 1 || len(h.stoppedNotes(res.ID)) != 0 {
			t.Fatalf("shutdown while due: starts=%d notes=%+v", h.startsCount(), h.stoppedNotes(res.ID))
		}
	})
}

func TestAutoResumeKeptByRunAgainAndLinkedRerun(t *testing.T) {
	h := newAutoResumeHarness(t, simpleAutoResumeYAML)
	resetAt := time.Now().Add(20 * time.Minute).Truncate(time.Second)
	h.setNow(resetAt.Add(-10 * time.Minute))
	h.queueLimits(fmt.Sprintf("usage %d", resetAt.Unix()))
	_, res := h.start(h.req)
	h.waitStopped(res.ID)
	h.setNow(resetAt.Add(time.Minute))
	h.r.checkAutoResumes(h.ctx)
	detail := h.waitStopped(res.ID)
	if detail.Status != storage.Completed || h.status(res.ID).Used != 1 {
		t.Fatalf("parent run: status=%s auto=%+v", detail.Status, h.status(res.ID))
	}

	// Linked rerun keeps AutoResume choice, shows confirmation notice, starts count at 0.
	h.queueLimits(fmt.Sprintf("usage %d", resetAt.Add(10*time.Minute).Unix()))
	rerunRes, err := h.r.RerunFromStep(h.ctx, LinkedRerunRequest{
		ParentRunID: res.ID,
		StepID:      "checklist",
		Sequence:    detail.LastSequence,
	})
	check(t, err)
	if !strings.Contains(h.warnings["rerun"], autoResumeNotice) {
		t.Fatalf("rerun confirmation = %q", h.warnings["rerun"])
	}
	h.waitStopped(rerunRes.ID)
	st := h.status(rerunRes.ID)
	if !st.Enabled || st.Used != 0 || st.Max != 3 || st.PlannedMS == 0 {
		t.Fatalf("rerun status = %+v", st)
	}
	h.setNow(time.UnixMilli(st.PlannedMS))
	h.r.checkAutoResumes(h.ctx)
	h.waitStopped(rerunRes.ID)
	if h.status(rerunRes.ID).Used != 1 {
		t.Fatalf("rerun final used = %d", h.status(rerunRes.ID).Used)
	}

	// Run again keeps AutoResume choice, shows confirmation notice, starts count at 0.
	h.queueLimits(fmt.Sprintf("usage %d", resetAt.Add(20*time.Minute).Unix()))
	againRes, err := h.r.RunAgain(h.ctx, res.ID)
	check(t, err)
	if !strings.Contains(h.warnings["run_again"], autoResumeNotice) {
		t.Fatalf("run_again confirmation = %q", h.warnings["run_again"])
	}
	h.waitStopped(againRes.ID)
	st = h.status(againRes.ID)
	if !st.Enabled || st.Used != 0 || st.Max != 3 || st.PlannedMS == 0 {
		t.Fatalf("run_again status = %+v", st)
	}
	h.setNow(time.UnixMilli(st.PlannedMS))
	h.r.checkAutoResumes(h.ctx)
	h.waitStopped(againRes.ID)
	if h.status(againRes.ID).Used != 1 {
		t.Fatalf("run_again final used = %d", h.status(againRes.ID).Used)
	}
}

// The rows of finished steps differ from the confirmed ones after a pause.
func TestAutoResumeAtALaterStep(t *testing.T) {
	const source = `version: 1
name: Later limit
steps:
  - id: first
    type: command
    executable: /bin/echo
    args: ["one"]
    outputs:
      text: {source: stdout, filename: text.txt}
  - id: ask
    type: agent
    agent: claude
    prompt: "Explain {{ steps.first.outputs.text.content }}"
    outputs:
      answer: {source: final_response, filename: answer.md}
  - id: last
    type: command
    executable: {{LAST}}
    args: ["{{ steps.ask.outputs.answer.content }}"]
`
	for _, replaced := range []bool{false, true} {
		t.Run(fmt.Sprintf("last executable replaced %t", replaced), func(t *testing.T) {
			last := filepath.Join(t.TempDir(), "last")
			writeScript(t, last, "exit 0\n")
			h := newAutoResumeHarness(t, strings.Replace(source, "{{LAST}}", last, 1))
			resetAt := time.Now().Add(20 * time.Minute).Truncate(time.Second)
			h.setNow(resetAt.Add(-10 * time.Minute))
			h.queueLimits(fmt.Sprintf("usage %d", resetAt.Unix()))
			_, res := h.start(h.req)
			h.waitStopped(res.ID)
			if replaced {
				writeScript(t, last+".new", "exit 0\n")
				check(t, os.Rename(last+".new", last))
			}
			h.setNow(resetAt.Add(time.Minute))
			h.r.checkAutoResumes(h.ctx)
			detail, st := h.waitStopped(res.ID), h.status(res.ID)
			if replaced {
				if detail.Status != storage.Paused || st.Reason != reasonAutoResumePlanChanged || h.startsCount() != 1 {
					t.Fatalf("status %s, %+v", detail.Status, st)
				}
			} else if detail.Status != storage.Completed || st.Used != 1 {
				t.Fatalf("status %s, %+v", detail.Status, st)
			}
		})
	}
}
