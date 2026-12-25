package app

// The published conditions example, run end to end through the app layer with
// synthetic CLIs. Starts are counted by the fakes, outside the repository and
// the database.

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/minhntothex/vela/internal/desktop"
	"github.com/minhntothex/vela/internal/storage"
	"github.com/minhntothex/vela/internal/workspace"
)

const (
	briefAnswer     = "BRIEF-FROM-INTAKE"
	checklistPrompt = "Write a short checklist for reviewing local changes before a commit.\n" +
		"Use the ticket brief below if there is one. If nothing follows, write a general checklist.\n"
)

type exampleApp struct {
	t                  *testing.T
	ctx                context.Context
	trace, repo, state string
	m                  *Management
	r                  *Runs
	execs              *Executions
	close              func()
	req                RunRequest

	mu       sync.Mutex
	notes    []desktop.Notification
	warnings map[string]string
}

func writeScript(t *testing.T, path, body string) {
	t.Helper()
	check(t, os.WriteFile(path, []byte("#!/bin/sh\n"+body), 0700))
}

// newExampleApp builds a disposable home, repository and fake CLIs, then saves
// and reviews the workflow.
func newExampleApp(t *testing.T, source string) *exampleApp {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	t.Cleanup(cancel)
	a := &exampleApp{t: t, ctx: ctx, trace: t.TempDir(), repo: t.TempDir(), state: t.TempDir(), warnings: map[string]string{}}
	bin := t.TempDir()
	writeScript(t, filepath.Join(bin, "claude"), `trace='`+a.trace+`'
case "$1" in
--version) echo '2.1.346 (Claude Code)'; exit 0 ;;
auth) echo '{"loggedIn":true}'; exit 0 ;;
esac
IFS= read -r line
case "$line" in
*'Summarize what this ticket asks for'*) step=intake answer='`+briefAnswer+`' ;;
*'Write a short checklist'*) step=checklist answer='CHECKLIST-ANSWER' ;;
*) step=unknown answer=unknown ;;
esac
echo "$step" >>"$trace/starts"
printf '%s\n' "$line" >"$trace/$step.prompt"
[ "$step" = checklist ] && [ -f "$trace/edit" ] && echo edited >notes.txt
n=0
while [ -f "$trace/hold" ] && [ "$n" -lt 600 ]; do sleep 0.05; n=$((n+1)); done
`+fakeInit+`if [ -f "$trace/limit" ]; then
rm "$trace/limit"
printf '{"type":"rate_limit_event","session_id":"s","rate_limit_info":{"status":"rejected","resetsAt":%s}}\n' "$(($(/bin/date +%s) + 3600))"
echo '{"type":"result","session_id":"s","subtype":"success","is_error":true,"api_error_status":429,"api_error":"usage_limit_reached","stop_reason":"stop_sequence","result":"Weekly limit reached"}'
exit 1
fi
echo '{"type":"result","session_id":"s","subtype":"success","is_error":false,"stop_reason":"end_turn","result":"'"$answer"'"}'
`)
	writeScript(t, filepath.Join(bin, "sh"), `echo scan >>'`+a.trace+`/starts'
exec /bin/sh "$@"
`)
	writeScript(t, filepath.Join(bin, "git"), `[ "$*" = 'diff --stat' ] && echo summary >>'`+a.trace+`/starts'
exec /usr/bin/git "$@"
`)
	t.Setenv("PATH", bin+":/usr/bin:/bin")
	t.Setenv("HOME", t.TempDir())
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	a.git("init", "-q")
	check(t, os.WriteFile(filepath.Join(a.repo, "notes.txt"), []byte("committed\n"), 0600))
	a.git("add", "notes.txt")
	a.git("-c", "user.name=Vela Test", "-c", "user.email=test@example.invalid", "commit", "-qm", "base")

	a.open()
	p, err := a.m.SaveProject(ctx, storage.Project{Name: "Example", Root: a.repo})
	check(t, err)
	w, err := a.m.ImportWorkflow(ctx, source)
	check(t, err)
	v, err := a.m.ReviewWorkflow(ctx, p.ID, w.ID)
	check(t, err)
	check(t, a.m.ConfirmWorkflow(ctx, p.ID, w.ID, w.VersionID, v.Digest))
	a.req = RunRequest{ProjectID: p.ID, WorkflowID: w.ID, VersionID: w.VersionID, Digest: v.Digest, Inputs: map[string]string{}}
	return a
}

func publishedExample(t *testing.T) *exampleApp {
	t.Helper()
	source, err := os.ReadFile("../../docs/examples/conditions.yaml")
	check(t, err)
	return newExampleApp(t, string(source))
}

func (a *exampleApp) git(args ...string) {
	a.t.Helper()
	cmd := exec.CommandContext(a.ctx, "/usr/bin/git", args...)
	cmd.Dir = a.repo
	if out, err := cmd.CombinedOutput(); err != nil {
		a.t.Fatalf("git %v: %v %s", args, err, out)
	}
}

func (a *exampleApp) change() {
	a.t.Helper()
	check(a.t, os.WriteFile(filepath.Join(a.repo, "notes.txt"), []byte("edited\n"), 0600))
}

// open starts the app services, with notifications wired as cmd/desktop does.
func (a *exampleApp) open() {
	a.t.Helper()
	a.m, a.r, a.execs, a.close = openPersistentControlsApp(a.t, a.ctx, a.state, filepath.Join(a.state, "vela.db"))
	a.r.confirm = func(ctx context.Context, _ Review, preview RunPreview, start bool) bool {
		if start {
			a.mu.Lock()
			a.warnings[ConfirmActionFromContext(ctx).Kind] = preview.Warning
			a.mu.Unlock()
		}
		return true
	}
	execs, db := a.execs, a.m.db
	notifier := desktop.NewNotifier(desktop.NotifierConfig{
		Enabled: func(context.Context) bool { return true },
		Describe: func(ctx context.Context, runID string) (desktop.RunDescriptor, bool) {
			snap, err := execs.GetRunSnapshot(ctx, runID)
			if err != nil {
				return desktop.RunDescriptor{}, false
			}
			desc := desktop.RunDescriptor{WorkflowName: snap.WorkflowName, ProjectName: snap.ProjectName, Status: string(snap.Status)}
			if snap.NextStep >= 0 && snap.NextStep < len(snap.Steps) {
				desc.CurrentStepID = snap.Steps[snap.NextStep].StepID
			}
			if snap.Status == storage.Paused && snap.LimitReached {
				previous, err := db.PreviousRunStatus(ctx, runID, snap.LastSequence)
				desc.LimitReached = err == nil && previous != storage.PauseRequested
			}
			return desc, true
		},
		Send: func(n desktop.Notification) error {
			a.mu.Lock()
			defer a.mu.Unlock()
			a.notes = append(a.notes, n)
			return nil
		},
	})
	sub := SubscribeAllRuns(execs)
	go func() {
		for batch := range sub.C() {
			notifier.HandleBatch(context.Background(), batch)
		}
	}()
}

// notified waits for the run's notification kinds and returns them all.
func (a *exampleApp) notified(runID string, want ...string) []desktop.Notification {
	a.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		a.mu.Lock()
		var notes []desktop.Notification
		var kinds []string
		for _, n := range a.notes {
			if n.RunID == runID {
				notes, kinds = append(notes, n), append(kinds, n.Kind)
			}
		}
		a.mu.Unlock()
		if slices.Equal(kinds, want) {
			return notes
		}
		if len(kinds) > len(want) || time.Now().After(deadline) {
			a.t.Fatalf("notifications %v, want %v", kinds, want)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// starts returns every process start the fakes recorded, in order.
func (a *exampleApp) starts() []string {
	a.t.Helper()
	data, err := os.ReadFile(filepath.Join(a.trace, "starts"))
	if os.IsNotExist(err) {
		return nil
	}
	check(a.t, err)
	return strings.Fields(string(data))
}

func (a *exampleApp) wantStarts(want ...string) {
	a.t.Helper()
	if got := a.starts(); !slices.Equal(got, want) {
		a.t.Fatalf("starts %v, want %v", got, want)
	}
}

// prompt returns the exact text the fake Claude received for a step.
func (a *exampleApp) prompt(step string) string {
	a.t.Helper()
	data, err := os.ReadFile(filepath.Join(a.trace, step+".prompt"))
	check(a.t, err)
	var message struct{ Message struct{ Content string } }
	check(a.t, json.Unmarshal(data, &message))
	return message.Message.Content
}

func (a *exampleApp) settled(runID string) storage.RunDetail {
	a.t.Helper()
	waitCheckpointSettled(a.t, a.ctx, a.r, runID)
	detail, err := a.execs.GetRunSnapshot(a.ctx, runID)
	check(a.t, err)
	return detail
}

func (a *exampleApp) run() (RunPreview, storage.RunDetail) {
	a.t.Helper()
	preview, err := a.r.PreviewRun(a.ctx, a.req)
	check(a.t, err)
	res, err := a.r.StartRun(a.ctx, preview.Token)
	check(a.t, err)
	return preview, a.settled(res.ID)
}

func (a *exampleApp) decide(detail storage.RunDetail, decision string) storage.RunDetail {
	a.t.Helper()
	if detail.PendingApproval == nil {
		a.t.Fatalf("no pending approval: %+v", detail)
	}
	_, err := a.r.DecideApproval(a.ctx, ApprovalDecisionRequest{
		RunID: detail.RunID, StepID: detail.PendingApproval.StepID, ApprovalID: detail.PendingApproval.ID,
		EvidenceVersion: detail.PendingApproval.EvidenceVersion, Decision: decision,
	})
	check(a.t, err)
	return a.settled(detail.RunID)
}

func (a *exampleApp) control(runID, action string) ControlPreview {
	a.t.Helper()
	out, err := a.r.PreviewControl(a.ctx, ControlPreviewRequest{RunID: runID, Action: action})
	check(a.t, err)
	if !out.Allowed {
		a.t.Fatalf("%s refused: %s", action, out.Reason)
	}
	return out
}

// steps summarizes each step as status, or status:outcome when a decision was recorded.
func steps(detail storage.RunDetail) map[string]string {
	out := make(map[string]string, len(detail.Steps))
	for _, s := range detail.Steps {
		out[s.StepID] = string(s.Status)
		if s.ConditionDecision != nil {
			out[s.StepID] += ":" + string(s.ConditionDecision.Outcome)
		}
	}
	return out
}

// previewMatches checks the preview against what the run recorded: every
// certain answer held, and no gate was exempted without being announced.
func previewMatches(t *testing.T, preview RunPreview, detail storage.RunDetail) {
	t.Helper()
	recorded := map[string]storage.ConditionOutcome{}
	for _, s := range detail.Steps {
		if s.ConditionDecision != nil {
			recorded[s.StepID] = s.ConditionDecision.Outcome
		}
	}
	listed := map[string]bool{}
	for _, c := range preview.Conditions {
		listed[c.StepID] = true
		outcome, ok := recorded[c.StepID]
		if !ok || c.Outcome == "run" && outcome != storage.ConditionRun || c.Outcome == "skip" && outcome == storage.ConditionRun {
			t.Fatalf("preview %s %q, recorded %q", c.StepID, c.Outcome, outcome)
		}
	}
	announced := map[string]bool{}
	for _, b := range preview.Bypasses {
		announced[b.GateID] = true
		if b.Certain && recorded[b.GateID] != storage.ConditionOwnFalse {
			t.Fatalf("certain bypass of %s was not taken", b.GateID)
		}
	}
	// Every gate in these tests targets summary. A target that did not run is
	// not a bypass.
	targetRan := steps(detail)["summary"] == string(storage.Completed)
	for id, outcome := range recorded {
		if !listed[id] {
			t.Fatalf("%s has a decision the preview did not list", id)
		}
		for _, s := range detail.Steps {
			if s.StepID == id && s.Kind == "approval" && outcome == storage.ConditionOwnFalse && targetRan && !announced[id] {
				t.Fatalf("unannounced bypass of %s", id)
			}
		}
	}
}

// inspect reads every history, detail, log, export, artifact and resolved input
// surface of a completed run. It returns what a user sees about the run itself
// and its conditions, and separately what steps produced or were given.
func (a *exampleApp) inspect(detail storage.RunDetail) (about, content string) {
	t := a.t
	t.Helper()
	dump := func(v any) string {
		data, err := json.Marshal(v)
		check(t, err)
		return string(data) + "\n"
	}
	page, err := a.execs.ListRuns(a.ctx, storage.HistoryFilter{})
	check(t, err)
	i := slices.IndexFunc(page.Items, func(s storage.RunSummary) bool { return s.RunID == detail.RunID })
	if i < 0 {
		t.Fatal("run missing from history")
	}
	item := page.Items[i]
	// History counts a skipped step as done.
	if item.Status != storage.Completed || item.CompletedSteps != len(detail.Steps) || item.TotalSteps != len(detail.Steps) ||
		item.FailureReason != "" || item.Uncertain || item.PendingApprovalID != "" {
		t.Fatalf("history %+v", item)
	}
	// Both exports write through the save dialog the app would open.
	dir := t.TempDir()
	AttachSaveDialog(a.execs, func(_ context.Context, name string) (string, error) { return filepath.Join(dir, name), nil })
	saved := func(result FileSaveResult, err error) string {
		t.Helper()
		check(t, err)
		data, err := os.ReadFile(filepath.Join(dir, result.Filename))
		check(t, err)
		if !result.Saved {
			t.Fatalf("not saved %+v", result)
		}
		return string(data)
	}
	replay, err := a.execs.ReplayRunEvents(a.ctx, detail.RunID, 0, 1000)
	check(t, err)
	decisions := []any{}
	for _, step := range detail.Steps {
		decisions = append(decisions, step.ConditionDecision)
		inputs, err := a.execs.GetResolvedStepInputs(a.ctx, detail.RunID, step.StepID)
		check(t, err)
		if step.ConditionDecision != nil && step.ConditionDecision.Outcome != storage.ConditionRun {
			if !inputs.SkippedByCondition || len(inputs.Pending) != 0 || inputs.Prompt != "" || len(inputs.Args) != 0 || len(step.Attempts) != 0 {
				t.Fatalf("skipped step %s %+v", step.StepID, inputs)
			}
			about += dump(inputs.SkippedByCondition)
		} else if inputs.SkippedByCondition || len(inputs.Pending) != 0 {
			t.Fatalf("run step %s %+v", step.StepID, inputs)
		}
		content += dump(inputs)
		for _, attempt := range step.Attempts {
			req := LogExportRequest{RunID: detail.RunID, StepID: step.StepID, AttemptID: attempt.ID}
			logs, err := a.execs.ReadAttemptLogs(a.ctx, LogReadRequest{RunID: req.RunID, StepID: req.StepID, AttemptID: req.AttemptID})
			check(t, err)
			content += dump(logs)
			for _, format := range []string{"text", "jsonl"} {
				req.Format = format
				exported, err := a.execs.ExportAttemptLogs(a.ctx, req)
				check(t, err)
				content += exported.Content
				if got := saved(a.execs.SaveAttemptLogs(a.ctx, req)); got != exported.Content {
					t.Fatalf("saved log %q, exported %q", got, exported.Content)
				}
			}
			for _, artifact := range attempt.Artifacts {
				preview, err := a.execs.PreviewArtifact(a.ctx, ArtifactPreviewRequest{RunID: detail.RunID, StepID: step.StepID, AttemptID: attempt.ID, Name: artifact.Name})
				check(t, err)
				content += dump(preview.Content)
				if got := saved(a.execs.SaveArtifact(a.ctx, ArtifactPreviewRequest{RunID: detail.RunID, StepID: step.StepID, AttemptID: attempt.ID, Name: artifact.Name})); got != preview.Content {
					t.Fatalf("saved artifact %q, preview %q", got, preview.Content)
				}
			}
		}
	}
	about += dump(item) + dump(detail) + dump(decisions) + dump(replay.Events) + dump(a.notified(detail.RunID, "completed"))
	a.mu.Lock()
	about += dump(a.warnings)
	a.mu.Unlock()
	return about, content
}

// Cases 1, 3, 5 and 8: no ticket and a clean repository, then a linked rerun
// after the repository changes.
func TestConditionExampleWithoutTicket(t *testing.T) {
	a := publishedExample(t)
	preview, detail := a.run()

	tests := []ConditionTest{{"steps.scan.outputs.changes.content", "not_equals"}}
	if !reflect.DeepEqual(preview.Bypasses, []ApprovalBypass{{GateID: "approve_changes", TargetID: "summary", Tests: tests}}) ||
		!reflect.DeepEqual(preview.Conditions, []StepCondition{
			{"intake", "skip", []ConditionTest{{"inputs.ticket", "present"}}},
			{"approve_changes", "may_skip", tests},
		}) {
		t.Fatalf("%+v %+v", preview.Conditions, preview.Bypasses)
	}
	want := map[string]string{
		"intake": "skipped:own_false", "checklist": "completed", "scan": "completed",
		"approve_changes": "skipped:own_false", "summary": "completed",
	}
	if got := steps(detail); detail.Status != storage.Completed || !reflect.DeepEqual(got, want) || len(detail.Approvals) != 0 {
		t.Fatal(detail.Status, got, detail.Approvals)
	}
	a.wantStarts("checklist", "scan", "summary")
	// The template's block scalar ends with the empty brief's line.
	if got := a.prompt("checklist"); got != checklistPrompt+"\n" {
		t.Fatalf("checklist received %q", got)
	}
	previewMatches(t, preview, detail)
	about, content := a.inspect(detail)
	// "clean" is also what the scan prints, so it belongs in step content only.
	if strings.Contains(about, "clean") {
		t.Fatal("compared value exposed", about)
	}
	if !strings.Contains(content, `"clean"`) || !strings.Contains(content, "CHECKLIST-ANSWER") {
		t.Fatal("step content missing", content)
	}

	// Case 8. A repository edited after the run finished refuses a linked rerun,
	// as for any workflow: only a fresh run is offered.
	c, err := a.r.m.db.LoadCheckpoint(a.ctx, detail.RunID)
	check(t, err)
	rerun := LinkedRerunRequest{ParentRunID: detail.RunID, StepID: "checklist", Sequence: c.LastSequence}
	a.change()
	refused, err := a.r.PreviewControl(a.ctx, ControlPreviewRequest{RunID: detail.RunID, Action: "rerun", StepID: "checklist"})
	check(t, err)
	if refused.Allowed || refused.Reason != "Workspace files or Git state changed since the checkpoint. Review the changes or start a fresh run." {
		t.Fatalf("%+v", refused)
	}
	if _, err := a.r.RerunFromStep(a.ctx, rerun); !errors.Is(err, workspace.ErrChanged) {
		t.Fatal(err)
	}
	check(t, os.WriteFile(filepath.Join(a.repo, "notes.txt"), []byte("committed\n"), 0600))
	a.wantStarts("checklist", "scan", "summary")

	// The repository changes during the rerun itself: the exempt gate asks.
	check(t, os.WriteFile(filepath.Join(a.trace, "edit"), nil, 0600))
	out, err := a.r.PreviewControl(a.ctx, ControlPreviewRequest{RunID: detail.RunID, Action: "rerun", StepID: "checklist"})
	check(t, err)
	if len(out.Bypasses) != 1 || out.Bypasses[0].Certain || !reflect.DeepEqual(out.SkippedByCondition, []string{"intake"}) ||
		!reflect.DeepEqual(out.MayBeSkipped, []string{"approve_changes"}) {
		t.Fatalf("%+v", out)
	}
	res, err := a.r.RerunFromStep(a.ctx, rerun)
	check(t, err)
	child := a.settled(res.ID)
	if child.Status != storage.AwaitingApproval || child.PendingApproval == nil || child.PendingApproval.StepID != "approve_changes" {
		t.Fatal(child.Status, steps(child))
	}
	a.wantStarts("checklist", "scan", "summary", "checklist", "scan")
	a.notified(child.RunID, "awaiting_approval")
	child = a.decide(child, storage.Approved)
	if child.Status != storage.Completed || steps(child)["intake"] != "skipped:own_false" {
		t.Fatal(child.Status, steps(child))
	}
	a.wantStarts("checklist", "scan", "summary", "checklist", "scan", "summary")

	// A fresh run is what an edited repository still allows, and it asks too.
	fresh, err := a.r.RunAgain(a.ctx, detail.RunID)
	check(t, err)
	again := a.settled(fresh.ID)
	if again.Status != storage.AwaitingApproval || again.PendingApproval == nil || again.PendingApproval.StepID != "approve_changes" {
		t.Fatal(again.Status, steps(again))
	}
	a.wantStarts("checklist", "scan", "summary", "checklist", "scan", "summary", "checklist", "scan")
}

// Cases 2, 3 and 6: a ticket and a changed repository, approved after the app
// restarts, then a second run that is rejected.
func TestConditionExampleWithTicket(t *testing.T) {
	a := publishedExample(t)
	a.change()
	a.req.Inputs = map[string]string{"ticket": "TICKET-42 add a retry"}
	preview, detail := a.run()

	if detail.Status != storage.AwaitingApproval || detail.PendingApproval == nil || detail.PendingApproval.StepID != "approve_changes" {
		t.Fatal(detail.Status, steps(detail))
	}
	a.wantStarts("intake", "checklist", "scan")
	if got := a.prompt("intake"); !strings.Contains(got, "TICKET-42 add a retry") {
		t.Fatalf("intake received %q", got)
	}
	if got := a.prompt("checklist"); got != checklistPrompt+briefAnswer+"\n" {
		t.Fatalf("checklist received %q", got)
	}
	if len(preview.Bypasses) != 1 || preview.Bypasses[0].Certain {
		t.Fatalf("%+v", preview.Bypasses)
	}
	note := a.notified(detail.RunID, "awaiting_approval")[0]
	if !strings.HasSuffix(note.Body, "Pending decision at approve_changes") {
		t.Fatal(note.Body)
	}

	// Restart while the run waits.
	a.close()
	a.open()
	summary, err := RecoverAbandonedRuns(a.ctx, a.r)
	check(t, err)
	if len(summary.Interrupted) != 0 {
		t.Fatalf("%+v", summary)
	}
	reopened := a.settled(detail.RunID)
	if reopened.Status != storage.AwaitingApproval || !reflect.DeepEqual(steps(reopened), steps(detail)) {
		t.Fatal(reopened.Status, steps(reopened))
	}
	a.wantStarts("intake", "checklist", "scan")
	done := a.decide(reopened, storage.Approved)
	want := map[string]string{
		"intake": "completed:run", "checklist": "completed", "scan": "completed",
		"approve_changes": "completed:run", "summary": "completed",
	}
	if got := steps(done); done.Status != storage.Completed || !reflect.DeepEqual(got, want) {
		t.Fatal(done.Status, got)
	}
	a.wantStarts("intake", "checklist", "scan", "summary")
	// One notification each, none repeated by the restart.
	a.notified(done.RunID, "awaiting_approval", "completed")
	previewMatches(t, preview, done)

	// Reject: the protected step never starts.
	_, second := a.run()
	rejected := a.decide(second, storage.Rejected)
	if rejected.Status != storage.Cancelled || steps(rejected)["summary"] == "completed" {
		t.Fatal(rejected.Status, steps(rejected))
	}
	a.wantStarts("intake", "checklist", "scan", "summary", "intake", "checklist", "scan")
}

// Cases 4 and 5: every step is skipped by an input condition.
func TestConditionExampleAllSkipped(t *testing.T) {
	const compared = "compared-sentinel"
	a := newExampleApp(t, `version: 1
name: Nothing to do
inputs:
  ticket: {type: string, required: false}
steps:
  - id: intake
    type: agent
    agent: claude
    when: [{ref: inputs.ticket, test: equals, value: `+compared+`}]
    prompt: "{{ inputs.ticket }}"
  - id: approve
    type: approval
    action: review
    target: summary
    when: [{ref: inputs.ticket, test: present}]
  - id: summary
    type: command
    executable: git
    args: [diff, --stat]
    when: [{ref: inputs.ticket, test: present}]
`)
	preview, detail := a.run()
	data, err := json.Marshal(preview)
	check(t, err)
	want := map[string]string{"intake": "skipped:own_false", "approve": "skipped:own_false", "summary": "skipped:own_false"}
	if got := steps(detail); detail.Status != storage.Completed || !reflect.DeepEqual(got, want) || len(detail.Approvals) != 0 {
		t.Fatal(detail.Status, got)
	}
	a.wantStarts()
	previewMatches(t, preview, detail)
	about, content := a.inspect(detail)
	if strings.Contains(about+content+string(data), compared) {
		t.Fatal("compared value exposed", about, content, string(data))
	}
}

// Case 7: bypass lists while resuming the published example from a pause.
func TestConditionExamplePausedResume(t *testing.T) {
	a := publishedExample(t)
	hold := filepath.Join(a.trace, "hold")
	check(t, os.WriteFile(hold, nil, 0600))
	preview, err := a.r.PreviewRun(a.ctx, a.req)
	check(t, err)
	res, err := a.r.StartRun(a.ctx, preview.Token)
	check(t, err)
	for len(a.starts()) == 0 {
		if a.ctx.Err() != nil {
			t.Fatal("checklist never started")
		}
		time.Sleep(10 * time.Millisecond)
	}
	check(t, a.r.PauseRun(a.ctx, res.ID))
	check(t, os.Remove(hold))
	detail := a.settled(res.ID)
	if detail.Status != storage.Paused {
		t.Fatal(detail.Status, steps(detail))
	}
	out := a.control(res.ID, "resume")
	if len(out.Bypasses) != 1 || out.Bypasses[0].GateID != "approve_changes" || out.Bypasses[0].Certain ||
		!reflect.DeepEqual(out.SkippedByCondition, []string{"intake"}) ||
		!reflect.DeepEqual(out.MayBeSkipped, []string{"approve_changes"}) ||
		!reflect.DeepEqual(out.ReusedSteps, []string{"checklist"}) ||
		!reflect.DeepEqual(out.StepsToRun, []string{"scan", "approve_changes", "summary"}) {
		t.Fatalf("%+v", out)
	}
	_, err = a.r.ResumeRun(a.ctx, res.ID)
	check(t, err)
	if detail = a.settled(res.ID); detail.Status != storage.Completed {
		t.Fatal(detail.Status, steps(detail))
	}
	a.wantStarts("checklist", "scan", "summary")
	if !strings.Contains(a.warnings["resume"], "Approval approve_changes may be bypassed for step summary") {
		t.Fatalf("%q", a.warnings["resume"])
	}
}

// Case 7: bypass lists before and after a manual skip.
func TestConditionExampleManualSkip(t *testing.T) {
	a := newExampleApp(t, `version: 1
name: Manual skip
inputs:
  ticket: {type: string, required: false}
steps:
  - id: optional
    type: command
    executable: /usr/bin/false
  - id: approve
    type: approval
    action: review
    target: summary
    when: [{ref: inputs.ticket, test: present}]
  - id: summary
    type: command
    executable: git
    args: [diff, --stat]
`)
	_, detail := a.run()
	if detail.Status != storage.Failed {
		t.Fatal(detail.Status, steps(detail))
	}
	bypass := []ApprovalBypass{{GateID: "approve", TargetID: "summary", Certain: true, Tests: []ConditionTest{{"inputs.ticket", "present"}}}}
	skip := a.control(detail.RunID, "skip")
	if !reflect.DeepEqual(skip.Bypasses, bypass) || !reflect.DeepEqual(skip.SkippedByCondition, []string{"approve"}) ||
		!reflect.DeepEqual(skip.StepsToRun, []string{"summary"}) {
		t.Fatalf("%+v", skip)
	}
	check(t, a.r.SkipStep(a.ctx, StepControlRequest{RunID: detail.RunID, StepID: "optional", Sequence: skip.Sequence}))
	a.wantStarts()
	resume := a.control(detail.RunID, "resume")
	if !reflect.DeepEqual(resume.Bypasses, bypass) || !reflect.DeepEqual(resume.SkippedByCondition, []string{"approve"}) ||
		!reflect.DeepEqual(resume.StepsToRun, []string{"summary"}) {
		t.Fatalf("%+v", resume)
	}
	_, err := a.r.ResumeRun(a.ctx, detail.RunID)
	check(t, err)
	want := map[string]string{"optional": "skipped", "approve": "skipped:own_false", "summary": "completed"}
	if detail = a.settled(detail.RunID); detail.Status != storage.Completed || !reflect.DeepEqual(steps(detail), want) {
		t.Fatal(detail.Status, steps(detail))
	}
	a.wantStarts("summary")
}
