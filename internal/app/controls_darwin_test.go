package app

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/minhntothex/vela/internal/artifacts"
	"github.com/minhntothex/vela/internal/engine"
	"github.com/minhntothex/vela/internal/events"
	"github.com/minhntothex/vela/internal/executor"
	"github.com/minhntothex/vela/internal/storage"
	"github.com/minhntothex/vela/internal/workflow"
	"github.com/minhntothex/vela/internal/workspace"
)

func TestWorkspaceWritePreviewAndClaudePermission(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	defer cancel()
	r, execs, req := executionFixture(t, `version: 1
name: Permissions
inputs:
  task: {type: string, required: true}
steps:
  - id: implement
    type: agent
    agent: claude
    profile: Writer
    prompt: "{{ inputs.task }}"
`, events.HubConfig{})
	bin := filepath.Join(t.TempDir(), "claude")
	check(t, os.WriteFile(bin, []byte(`#!/bin/sh
set -eu
read -r input
case "$*" in
  *"--safe-mode --restricted --strict-mcp-config --disable-slash-commands --no-session-persistence"*"--permission-mode manual --permission-prompts host --permission-prompt-tool stdio"*) ;;
  *) exit 5;;
esac
`+fakeInit+`case "$*" in
  *"--tools Read,Edit,Write,Glob,Grep") ;;
  *"--tools ")
    echo '{"type":"control_request","request_id":"blocked","request":{"subtype":"can_use_tool","tool_name":"Write","input":{"file_path":"demo"}}}'
    if read -r response; then exit 1; fi
    echo '{"type":"result","session_id":"s","subtype":"success","is_error":false,"result":"blocked"}'
    exit 0;;
  *) exit 2;;
esac
echo '{"type":"control_request","request_id":"unsafe","request":{"subtype":"can_use_tool","tool_name":"Write","input":{"file_path":".git/config"}}}'
read -r reply
case "$reply" in *'"behavior":"deny"'*) ;; *) exit 6;; esac
for id in deny allow; do
  echo '{"type":"control_request","request_id":"'"$id"'","request":{"subtype":"can_use_tool","tool_name":"Write","input":{"file_path":"demo","content":"sample"}}}'
  read -r reply
  case "$reply" in *'"behavior":"'"$id"'"'*) ;; *) exit 3;; esac
  case "$reply" in *'"request_id":"'"$id"'"'*) ;; *) exit 4;; esac
done
echo '{"type":"result","session_id":"s","subtype":"success","is_error":false,"result":"done"}'
`), 0700))
	profile, err := r.m.SaveProfile(ctx, storage.Profile{Name: "Writer", Agent: "claude", Executable: bin})
	check(t, err)
	start := func(policy string) RunResult {
		t.Helper()
		review, err := r.m.ReviewWorkflow(ctx, req.ProjectID, req.WorkflowID)
		check(t, err)
		req.Digest = review.Digest
		check(t, r.m.ConfirmWorkflow(ctx, req.ProjectID, req.WorkflowID, req.VersionID, req.Digest))
		p, err := r.PreviewRun(ctx, req)
		check(t, err)
		if !strings.Contains(p.Steps[0].Policy, policy) {
			t.Fatal(p.Steps[0].Policy)
		}
		run, err := r.StartRun(ctx, p.Token)
		check(t, err)
		return run
	}
	ro := start("read-only")
	if waitRunSettled(t, ctx, r, execs, ro.ID).Status != storage.Failed {
		t.Fatal("read-only write accepted")
	}
	profile.Permission = "workspace-write"
	_, err = r.m.SaveProfile(ctx, profile)
	check(t, err)
	run := start("workspace-write")
	for _, id := range []string{"deny", "allow"} {
		for {
			items, err := r.PermissionInteractions(ctx, run.ID)
			check(t, err)
			if len(items) == 1 && items[0].Interactive && items[0].RequestID == id {
				snap, err := r.m.db.LoadRunSnapshot(ctx, run.ID)
				check(t, err)
				if l, err := workspace.Acquire(snap.Frozen.Workspace, "reader", snap.Version.Definition.Steps, map[string]bool{"implement": true}); !errors.Is(err, workspace.ErrBusy) {
					if l != nil {
						_ = l.Release(true)
					}
					t.Fatal("workspace write overlapped a reader")
				}
				if items[0].Reason != "Write demo" {
					t.Fatal("missing target")
				}
				check(t, r.RespondPermission(ctx, PermissionResponseRequest{RunID: run.ID, PermissionID: items[0].ID, Allow: id == "allow"}))
				break
			}
			time.Sleep(15 * time.Millisecond)
		}
	}
	if waitRunSettled(t, ctx, r, execs, run.ID).Status != storage.Completed {
		t.Fatal("permission replies failed")
	}
}

func waitRunSettled(t *testing.T, ctx context.Context, r *Runs, execs *Executions, runID string) storage.RunDetail {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if r.activeByRunID(runID) == nil {
			snap, err := execs.GetRunSnapshot(ctx, runID)
			if err == nil && snap.Status != storage.Running {
				return snap
			}
		}
		time.Sleep(15 * time.Millisecond)
	}
	snap, _ := execs.GetRunSnapshot(ctx, runID)
	t.Fatalf("run %s did not settle in time (active=%v status=%s)", runID, r.activeByRunID(runID) != nil, snap.Status)
	return storage.RunDetail{}
}

func TestExecutionControlsFailureFeedbackLinkedRerunAndApproval(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()

	// Build the scheduler fixture CLI used as fake claude/codex/go/git.
	bin := t.TempDir()
	fixture := filepath.Join(bin, "fixture")
	t.Setenv("GOPROXY", "off")
	t.Setenv("GOWORK", "off")
	if out, err := exec.CommandContext(ctx, "go", "build", "-buildvcs=false", "-mod=readonly", "-o", fixture, "../../testdata/scheduler").CombinedOutput(); err != nil {
		t.Fatalf("build scheduler fixture: %v %s", err, out)
	}
	for _, name := range []string{"claude", "codex"} {
		check(t, os.Symlink(fixture, filepath.Join(bin, name)))
	}
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))

	workspace := t.TempDir()
	summaryMarker := filepath.Join(t.TempDir(), "summary-count.txt")
	failFlag := filepath.Join(t.TempDir(), "fail-test")
	check(t, os.WriteFile(failFlag, []byte("1"), 0600))
	t.Setenv("VELA_TEST_FAIL_FLAG", failFlag)
	t.Setenv("VELA_TEST_SUMMARY_MARKER", summaryMarker)

	source := `version: 1
name: ControlFlow
inputs:
  task: {type: string, required: true}
steps:
  - id: plan
    type: agent
    agent: claude
    prompt: "Plan {{ inputs.task }}"
    outputs:
      plan: {source: final_response, filename: plan.md, required: true}
  - id: implement
    type: agent
    agent: codex
    prompt: "Implement:\n{{ steps.plan.outputs.plan.content }}"
  - id: test
    type: command
    executable: /bin/sh
    args: ["-c", "if [ -f \"$VELA_TEST_FAIL_FLAG\" ]; then echo test failed >&2; exit 1; fi; echo all tests passed"]
    outputs:
      results: {source: stdout, filename: tests.txt, required: true}
  - id: approve
    type: approval
    action: "Run final summary"
    target: summary
    reason: "Inspect test evidence before running summary."
    evidence: [steps.test.outputs.results]
  - id: summary
    type: command
    executable: /bin/sh
    args: ["-c", "echo ran >> \"$VELA_TEST_SUMMARY_MARKER\"; echo summary done"]
`

	dir := t.TempDir()
	m := open(t, filepath.Join(dir, "controls.db"))
	store, err := artifacts.Open(dir, 1<<20)
	check(t, err)
	t.Cleanup(func() { store.Close() })
	hub := events.NewHub(events.HubConfig{FlushInterval: 5 * time.Millisecond})
	execs := NewExecutions(m, store, hub)
	t.Cleanup(func() { ShutdownExecutions(execs) })
	r := NewRuns(m, store, func(context.Context, Review, RunPreview, bool) bool { return true })
	AttachExecutionHub(r, execs)
	t.Cleanup(func() { ShutdownRuns(r) })

	proj, err := m.SaveProject(ctx, storage.Project{Name: "ControlProj", Root: workspace})
	check(t, err)
	check(t, m.SelectProject(ctx, proj.ID))
	wf, err := m.ImportWorkflow(ctx, source)
	check(t, err)
	rev, err := m.ReviewWorkflow(ctx, proj.ID, wf.ID)
	check(t, err)
	check(t, m.ConfirmWorkflow(ctx, proj.ID, wf.ID, wf.VersionID, rev.Digest))

	preview, err := r.PreviewRun(ctx, RunRequest{
		ProjectID:  proj.ID,
		WorkflowID: wf.ID,
		VersionID:  wf.VersionID,
		Digest:     rev.Digest,
		Inputs:     map[string]string{"task": "control-check"},
	})
	check(t, err)

	// 1. Initial run starts asynchronously and fails at "test" because fail-test marker exists.
	res, err := r.StartRun(ctx, preview.Token)
	check(t, err)
	if res.Status != "running" {
		t.Fatalf("expected running start result, got %+v", res)
	}
	failedSnap := waitRunSettled(t, ctx, r, execs, res.ID)
	if failedSnap.Status != storage.Failed || failedSnap.NextStep != 2 {
		t.Fatalf("expected initial failure at test, got %+v", failedSnap)
	}

	// Preview retry explains reused & remaining steps; skip is blocked because test has required output.
	retryPrev, err := r.PreviewControl(ctx, ControlPreviewRequest{RunID: res.ID, Action: "retry", StepID: "test"})
	check(t, err)
	if !retryPrev.Allowed || len(retryPrev.ReusedSteps) != 2 || len(retryPrev.StepsToRun) != 3 {
		t.Fatalf("unexpected retry preview: %+v", retryPrev)
	}
	skipPrev, err := r.PreviewControl(ctx, ControlPreviewRequest{RunID: res.ID, Action: "skip", StepID: "test"})
	check(t, err)
	if skipPrev.Allowed {
		t.Fatalf("expected skip to be disallowed on required-output step, got %+v", skipPrev)
	}

	// Fix the cause and retry "test" in place -> starts running asynchronously, then reaches approval gate with preserved failed attempt 1.
	check(t, os.Remove(failFlag))
	retried, err := r.RetryStep(ctx, StepControlRequest{
		RunID:    res.ID,
		StepID:   "test",
		Sequence: failedSnap.LastSequence,
	})
	check(t, err)
	if retried.Status != "running" || retried.ID != res.ID {
		t.Fatalf("expected running status on async RetryStep start, got %+v", retried)
	}

	awaitSnap := waitRunSettled(t, ctx, r, execs, res.ID)
	if awaitSnap.Status != storage.AwaitingApproval || awaitSnap.PendingApproval == nil || len(awaitSnap.Steps[2].Attempts) != 2 {
		t.Fatalf("expected awaiting_approval with open gate and 2 preserved test attempts, got %+v", awaitSnap)
	}

	// Reject stale evidence version before real rejection.
	if _, err := r.DecideApproval(ctx, ApprovalDecisionRequest{
		RunID:           res.ID,
		StepID:          "approve",
		ApprovalID:      awaitSnap.PendingApproval.ID,
		EvidenceVersion: strings.Repeat("0", 64),
		Decision:        "approved",
	}); !errors.Is(err, errControlStale) {
		t.Fatalf("expected stale evidence error, got %v", err)
	}

	// 2. Reject approval with literal feedback; protected summary must not run.
	const feedback = "Tighten edge case handling for {{ inputs.task }}"
	rejected, err := r.DecideApproval(ctx, ApprovalDecisionRequest{
		RunID:           res.ID,
		StepID:          "approve",
		ApprovalID:      awaitSnap.PendingApproval.ID,
		EvidenceVersion: awaitSnap.PendingApproval.EvidenceVersion,
		Decision:        "rejected",
		Feedback:        feedback,
	})
	check(t, err)
	if rejected.Status != "cancelled" {
		t.Fatalf("expected cancelled after rejection, got %+v", rejected)
	}
	if _, err := os.Stat(summaryMarker); !os.IsNotExist(err) {
		t.Fatal("summary ran despite rejection")
	}

	// 3. Preview and execute linked rerun from "implement" with feedback.
	rejectedSnap, err := execs.GetRunSnapshot(ctx, res.ID)
	check(t, err)
	rerunPrev, err := r.PreviewControl(ctx, ControlPreviewRequest{RunID: res.ID, Action: "rerun", StepID: "implement"})
	check(t, err)
	if !rerunPrev.Allowed || !rerunPrev.NeedsFeedback || len(rerunPrev.ReusedSteps) != 1 || rerunPrev.ReusedSteps[0] != "plan" {
		t.Fatalf("unexpected rerun preview: %+v", rerunPrev)
	}

	child, err := r.RerunFromStep(ctx, LinkedRerunRequest{
		ParentRunID: res.ID,
		StepID:      "implement",
		Sequence:    rejectedSnap.LastSequence,
		Feedback:    feedback,
	})
	check(t, err)
	if child.ID == "" || child.ID == res.ID || child.Status != "running" {
		t.Fatalf("expected child linked rerun to start running immediately, got %+v", child)
	}

	childSnap := waitRunSettled(t, ctx, r, execs, child.ID)
	if childSnap.Status != storage.AwaitingApproval || childSnap.ParentRunID != res.ID || childSnap.PendingApproval == nil || childSnap.PendingApproval.ID == awaitSnap.PendingApproval.ID {
		t.Fatalf("expected fresh approval gate on child linked rerun, got %+v", childSnap)
	}
	if childSnap.Steps[0].ReusedFrom == nil || childSnap.Steps[0].ReusedFrom.RunID != res.ID {
		t.Fatalf("expected step plan to be reused from parent run, got %+v", childSnap.Steps[0])
	}

	// 4. Approve the fresh gate on the linked rerun -> protected summary executes exactly once.
	approved, err := r.DecideApproval(ctx, ApprovalDecisionRequest{
		RunID:           child.ID,
		StepID:          "approve",
		ApprovalID:      childSnap.PendingApproval.ID,
		EvidenceVersion: childSnap.PendingApproval.EvidenceVersion,
		Decision:        "approved",
		Feedback:        "Looks good",
	})
	check(t, err)
	if approved.Status != "running" {
		t.Fatalf("expected running status on async approval dispatch, got %+v", approved)
	}
	completedChild := waitRunSettled(t, ctx, r, execs, child.ID)
	if completedChild.Status != storage.Completed {
		t.Fatalf("expected completed child run after approval, got %+v", completedChild)
	}
	rawMarker, err := os.ReadFile(summaryMarker)
	check(t, err)
	if strings.Count(string(rawMarker), "ran") != 1 {
		t.Fatalf("expected summary to run exactly once, got %q", string(rawMarker))
	}

	// 5. RunAgain creates a fresh independent run with no parent link.
	again, err := r.RunAgain(ctx, child.ID)
	check(t, err)
	if again.ID == "" || again.ID == child.ID || again.Status != "running" {
		t.Fatalf("unexpected RunAgain start result: %+v", again)
	}
	againSnap := waitRunSettled(t, ctx, r, execs, again.ID)
	if againSnap.Status != storage.AwaitingApproval || againSnap.ParentRunID != "" {
		t.Fatalf("expected awaiting_approval fresh run with empty parentRunId, got %+v", againSnap)
	}
}

func TestPauseCancelSkipAndSupportedPermissionInteractions(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()

	source := `version: 1
name: PauseSkipFlow
inputs:
  task: {type: string, required: true}
steps:
  - id: first
    type: command
    executable: /bin/sh
    args: ["-c", "sleep 0.25; echo step1"]
  - id: optional
    type: command
    executable: /usr/bin/false
  - id: final
    type: command
    executable: /bin/echo
    args: ["done"]
`
	r, execs, req := executionFixture(t, source, events.HubConfig{FlushInterval: 5 * time.Millisecond})
	preview, err := r.PreviewRun(ctx, req)
	check(t, err)

	// Start run asynchronously and request pause while step "first" is running.
	res, err := r.StartRun(ctx, preview.Token)
	check(t, err)
	if res.Status != "running" || res.ID == "" {
		t.Fatalf("expected running start result, got %+v", res)
	}
	runID := res.ID
	paused := false
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		snapNow, snapErr := execs.GetRunSnapshot(ctx, runID)
		if snapErr == nil && len(snapNow.Steps) > 0 && snapNow.Steps[0].Status == storage.Running {
			if err := r.PauseRun(ctx, runID); err == nil {
				paused = true
				break
			}
		}
		time.Sleep(15 * time.Millisecond)
	}
	if !paused {
		t.Fatal("run never became active for pause")
	}

	snap := waitRunSettled(t, ctx, r, execs, runID)
	if snap.Status != storage.Paused {
		t.Fatalf("expected paused at boundary, got %+v", snap)
	}

	// Skip "optional" while paused, then resume to complete "final".
	skipPrev, err := r.PreviewControl(ctx, ControlPreviewRequest{RunID: runID, Action: "skip", StepID: "optional"})
	check(t, err)
	if !skipPrev.Allowed {
		t.Fatalf("expected optional step to be skippable, got %+v", skipPrev)
	}
	check(t, r.SkipStep(ctx, StepControlRequest{RunID: runID, StepID: "optional", Sequence: snap.LastSequence}))

	resumed, err := r.ResumeRun(ctx, runID)
	check(t, err)
	if resumed.Status != "running" {
		t.Fatalf("expected running on async ResumeRun start, got %+v", resumed)
	}
	finalSnap := waitRunSettled(t, ctx, r, execs, runID)
	if finalSnap.Status != storage.Completed {
		t.Fatalf("expected completed after skip+resume, got %+v", finalSnap)
	}

	// Verify CancelActiveRun works on a stopped paused run too.
	dir := t.TempDir()
	db, err := storage.Open(ctx, filepath.Join(dir, "perm.db"))
	check(t, err)
	t.Cleanup(func() { db.Close() })
	m := New(db)
	store, err := artifacts.Open(dir, 1<<20)
	check(t, err)
	t.Cleanup(func() { store.Close() })
	r2 := NewRuns(m, store, func(context.Context, Review, RunPreview, bool) bool { return true })
	t.Cleanup(func() { ShutdownRuns(r2) })

	def := workflow.Definition{
		Version: 1,
		Name:    "PermFlow",
		Steps:   []workflow.Step{{ID: "agent_step", Type: workflow.Agent, Agent: "claude", Prompt: "hello"}},
	}
	ver := storage.WorkflowVersion{ID: "v-perm", WorkflowID: "wf-perm", Definition: def}
	check(t, db.SaveWorkflowVersion(ctx, ver))
	_, err = db.CreateRunSnapshot(ctx, "run-perm", ver.ID, t.TempDir(), nil)
	check(t, err)
	_, err = db.StartRun(ctx, "run-perm")
	check(t, err)
	key := executor.AttemptKey{RunID: "run-perm", StepID: "agent_step", AttemptID: "att-1"}
	check(t, db.BeginAttempt(ctx, key))

	session := engine.NewRuntimePermissions(ctx, db, key, "claude")
	permReq, err := session.Open("req-1", time.Now().Add(time.Minute))
	check(t, err)

	// Without live registration, adapter interactive capability is false and replies are rejected.
	list, err := r2.PermissionInteractions(ctx, "run-perm")
	check(t, err)
	if len(list) != 1 || list[0].Interactive {
		t.Fatalf("expected non-interactive permission interaction, got %+v", list)
	}
	if err := r2.RespondPermission(ctx, PermissionResponseRequest{
		RunID: "run-perm", PermissionID: permReq.ID, Allow: true,
	}); !errors.Is(err, errUnsupportedInteraction) {
		t.Fatalf("expected errUnsupportedInteraction, got %v", err)
	}

	// With live registration, adapter interactive capability is true and answer is delivered once.
	delivered := false
	unregister := RegisterLivePermission(r2, session, permReq, "Edit sample.txt", func(allow bool) error {
		delivered = allow
		return nil
	})
	defer unregister()

	list, err = r2.PermissionInteractions(ctx, "run-perm")
	check(t, err)
	if len(list) != 1 || !list[0].Interactive {
		t.Fatalf("expected interactive permission interaction, got %+v", list)
	}
	check(t, r2.RespondPermission(ctx, PermissionResponseRequest{
		RunID: "run-perm", PermissionID: permReq.ID, Allow: true,
	}))
	if !delivered {
		t.Fatal("expected live permission responder to receive allow=true")
	}
	// Duplicate reply is rejected.
	if err := r2.RespondPermission(ctx, PermissionResponseRequest{
		RunID: "run-perm", PermissionID: permReq.ID, Allow: false,
	}); err == nil {
		t.Fatal("expected duplicate permission response to fail")
	}

	// Unmanaged run cannot be launched via RunAgain.
	if _, err := r2.RunAgain(ctx, "run-perm"); !errors.Is(err, ErrReviewRequired) {
		t.Fatalf("expected ErrReviewRequired for unmanaged RunAgain, got %v", err)
	}
}

func TestControlTrustGuardsDeclinedConfirmBusyWorkspaceAndReopenGate(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()

	// Build a fake claude binary and a second swapped binary that writes a marker if ever invoked.
	bin := t.TempDir()
	fixture := filepath.Join(bin, "fixture")
	t.Setenv("GOPROXY", "off")
	t.Setenv("GOWORK", "off")
	if out, err := exec.CommandContext(ctx, "go", "build", "-buildvcs=false", "-mod=readonly", "-o", fixture, "../../testdata/scheduler").CombinedOutput(); err != nil {
		t.Fatalf("build scheduler fixture: %v %s", err, out)
	}
	claudeBin := filepath.Join(bin, "claude")
	check(t, os.Symlink(fixture, claudeBin))
	swappedMarker := filepath.Join(t.TempDir(), "swapped-ran")
	swappedBin := filepath.Join(bin, "swapped-claude")
	check(t, os.WriteFile(swappedBin, []byte("#!/bin/sh\necho ran > \""+swappedMarker+"\"\nexit 0\n"), 0700))

	summaryMarker := filepath.Join(t.TempDir(), "summary-ran")
	t.Setenv("VELA_GUARD_SUMMARY", summaryMarker)

	source := `version: 1
name: GuardFlow
inputs:
  task: {type: string, required: true}
steps:
  - id: plan
    type: agent
    agent: claude
    profile: Reader
    prompt: "Plan {{ inputs.task }}"
    outputs:
      plan: {source: final_response, filename: plan.md, required: true}
  - id: approve
    type: approval
    action: "Run protected summary"
    target: summary
    reason: "Check plan before running summary."
    evidence: [steps.plan.outputs.plan]
  - id: summary
    type: command
    executable: /bin/sh
    args: ["-c", "echo ran >> \"$VELA_GUARD_SUMMARY\""]
`
	dir := t.TempDir()
	ws := t.TempDir()
	m := open(t, filepath.Join(dir, "guard.db"))
	store, err := artifacts.Open(dir, 1<<20)
	check(t, err)
	t.Cleanup(func() { store.Close() })
	execs := NewExecutions(m, store, events.NewHub(events.HubConfig{}))
	t.Cleanup(func() { ShutdownExecutions(execs) })

	allowConfirm := true
	r := NewRuns(m, store, func(context.Context, Review, RunPreview, bool) bool { return allowConfirm })
	AttachExecutionHub(r, execs)
	t.Cleanup(func() { ShutdownRuns(r) })

	prof, err := m.SaveProfile(ctx, storage.Profile{
		Name:       "Reader",
		Agent:      "claude",
		Executable: claudeBin,
		Permission: "read-only",
	})
	check(t, err)
	proj, err := m.SaveProject(ctx, storage.Project{Name: "GuardProj", Root: ws})
	check(t, err)
	check(t, m.SelectProject(ctx, proj.ID))
	wf, err := m.ImportWorkflow(ctx, source)
	check(t, err)
	rev, err := m.ReviewWorkflow(ctx, proj.ID, wf.ID)
	check(t, err)
	check(t, m.ConfirmWorkflow(ctx, proj.ID, wf.ID, wf.VersionID, rev.Digest))

	preview, err := r.PreviewRun(ctx, RunRequest{
		ProjectID: proj.ID, WorkflowID: wf.ID, VersionID: wf.VersionID, Digest: rev.Digest,
		Inputs: map[string]string{"task": "guard-check"},
	})
	check(t, err)
	res, err := r.StartRun(ctx, preview.Token)
	check(t, err)
	if res.Status != "running" {
		t.Fatalf("expected running start result, got %+v", res)
	}
	snap := waitRunSettled(t, ctx, r, execs, res.ID)
	if snap.Status != storage.AwaitingApproval {
		t.Fatalf("expected awaiting_approval, got %+v", snap)
	}
	if snap.PendingApproval == nil {
		t.Fatal("expected open pending approval")
	}

	approveReq := ApprovalDecisionRequest{
		RunID:           res.ID,
		StepID:          "approve",
		ApprovalID:      snap.PendingApproval.ID,
		EvidenceVersion: snap.PendingApproval.EvidenceVersion,
		Decision:        "approved",
	}

	// 1. Revoked trust blocks approval dispatch and leaves the gate pending.
	check(t, m.RevokeWorkflow(ctx, proj.ID, wf.VersionID))
	if _, err := r.DecideApproval(ctx, approveReq); !errors.Is(err, ErrReviewRequired) {
		t.Fatalf("expected ErrReviewRequired after trust revoke, got %v", err)
	}
	afterRevoke, err := execs.GetRunSnapshot(ctx, res.ID)
	check(t, err)
	if afterRevoke.Status != storage.AwaitingApproval || afterRevoke.PendingApproval == nil {
		t.Fatalf("revoked approval corrupted run state: %+v", afterRevoke)
	}

	// Re-trust workflow, then change profile executable -> must require fresh review and never run swapped binary.
	rev2, err := m.ReviewWorkflow(ctx, proj.ID, wf.ID)
	check(t, err)
	check(t, m.ConfirmWorkflow(ctx, proj.ID, wf.ID, wf.VersionID, rev2.Digest))
	prof.Executable = swappedBin
	_, err = m.SaveProfile(ctx, prof)
	check(t, err)
	if _, err := r.DecideApproval(ctx, approveReq); !errors.Is(err, ErrReviewRequired) {
		t.Fatalf("expected ErrReviewRequired after profile executable change, got %v", err)
	}
	if _, err := os.Stat(swappedMarker); !os.IsNotExist(err) {
		t.Fatal("swapped profile executable ran without review")
	}
	// Restore original executable and re-confirm workflow.
	prof.Executable = claudeBin
	_, err = m.SaveProfile(ctx, prof)
	check(t, err)
	rev3, err := m.ReviewWorkflow(ctx, proj.ID, wf.ID)
	check(t, err)
	check(t, m.ConfirmWorkflow(ctx, proj.ID, wf.ID, wf.VersionID, rev3.Digest))

	// 2. Declined confirmation blocks approval and leaves gate pending.
	allowConfirm = false
	if _, err := r.DecideApproval(ctx, approveReq); !errors.Is(err, errStart) {
		t.Fatalf("expected errStart on declined confirmation, got %v", err)
	}
	afterDecline, err := execs.GetRunSnapshot(ctx, res.ID)
	check(t, err)
	if afterDecline.Status != storage.AwaitingApproval || afterDecline.PendingApproval == nil {
		t.Fatalf("declined confirmation corrupted run state: %+v", afterDecline)
	}
	allowConfirm = true

	// 3. Busy workspace fails BEFORE committing approval, leaving gate pending (not orphaned Running).
	blocker, err := workspace.Acquire(ws, "other-owner", nil, nil)
	check(t, err)
	if _, err := r.DecideApproval(ctx, approveReq); !errors.Is(err, workspace.ErrBusy) {
		blocker.Release(true)
		t.Fatalf("expected workspace.ErrBusy, got %v", err)
	}
	check(t, blocker.Release(true))
	afterBusy, err := execs.GetRunSnapshot(ctx, res.ID)
	check(t, err)
	if afterBusy.Status != storage.AwaitingApproval || afterBusy.PendingApproval == nil {
		t.Fatalf("busy workspace left run stuck instead of awaiting_approval: %+v", afterBusy)
	}
	if _, err := os.Stat(summaryMarker); !os.IsNotExist(err) {
		t.Fatal("summary ran while workspace was busy")
	}

	// 4. Expired gate can be reopened cleanly and then approved to completion.
	rawDB, err := sql.Open("sqlite", filepath.Join(dir, "guard.db"))
	check(t, err)
	_, err = rawDB.ExecContext(ctx, "UPDATE approvals SET expires_ms=1 WHERE id=?", snap.PendingApproval.ID)
	check(t, err)
	check(t, rawDB.Close())
	expiredSnap, err := execs.GetRunSnapshot(ctx, res.ID)
	check(t, err)
	if expiredSnap.PendingApproval != nil {
		t.Fatalf("expected nil pendingApproval after expiry, got %+v", expiredSnap.PendingApproval)
	}
	reopened, err := r.ReopenApproval(ctx, res.ID, "approve")
	check(t, err)
	if reopened.ID == "" || reopened.ID == snap.PendingApproval.ID || reopened.Decision != "pending" {
		t.Fatalf("unexpected reopened gate: %+v", reopened)
	}

	completed, err := r.DecideApproval(ctx, ApprovalDecisionRequest{
		RunID:           res.ID,
		StepID:          "approve",
		ApprovalID:      reopened.ID,
		EvidenceVersion: reopened.EvidenceVersion,
		Decision:        "approved",
	})
	check(t, err)
	if completed.Status != "running" {
		t.Fatalf("expected running on async approval dispatch, got %+v", completed)
	}
	doneSnap := waitRunSettled(t, ctx, r, execs, res.ID)
	if doneSnap.Status != storage.Completed {
		t.Fatalf("expected completed after approving reopened gate, got %+v", doneSnap)
	}
	rawSummary, err := os.ReadFile(summaryMarker)
	check(t, err)
	if strings.Count(string(rawSummary), "ran") != 1 {
		t.Fatalf("expected summary to run once, got %q", string(rawSummary))
	}
}

func TestConcurrentRetryPreservesLiveWorkerForCancellation(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()

	flagFile := filepath.Join(t.TempDir(), "fail-once")
	startedFile := filepath.Join(t.TempDir(), "retry-started")
	check(t, os.WriteFile(flagFile, []byte("1"), 0600))
	t.Setenv("VELA_CONC_FAIL", flagFile)
	t.Setenv("VELA_CONC_STARTED", startedFile)

	source := `version: 1
name: ConcurrentRetryFlow
inputs:
  task: {type: string, required: true}
steps:
  - id: work
    type: command
    executable: /bin/sh
    args: ["-c", "if [ -f \"$VELA_CONC_FAIL\" ]; then exit 1; fi; echo started > \"$VELA_CONC_STARTED\"; sleep 5"]
`
	r, execs, req := executionFixture(t, source, events.HubConfig{FlushInterval: 5 * time.Millisecond})
	// Allow multiple concurrent runs so the test specifically exercises the per-run duplicate worker guard.
	prefs, err := r.m.Settings(ctx)
	check(t, err)
	prefs.MaxConcurrentRuns = 2
	check(t, r.m.SaveSettings(ctx, prefs))
	preview, err := r.PreviewRun(ctx, req)
	check(t, err)
	failed, err := r.StartRun(ctx, preview.Token)
	check(t, err)
	if failed.Status != "running" {
		t.Fatalf("expected running start result, got %+v", failed)
	}
	snap := waitRunSettled(t, ctx, r, execs, failed.ID)
	if snap.Status != storage.Failed {
		t.Fatalf("expected failed run, got %+v", snap)
	}
	check(t, os.Remove(flagFile))

	retryReq := StepControlRequest{RunID: failed.ID, StepID: "work", Sequence: snap.LastSequence}

	// Synchronize two concurrent RetryStep calls inside r.confirm so both pass
	// checkpoint pre-checks and race directly on runReviewed's r.active reservation.
	var confirmMu sync.Mutex
	confirmCalls := 0
	secondEntered := make(chan struct{})
	releaseSecond := make(chan struct{})
	r.confirm = func(context.Context, Review, RunPreview, bool) bool {
		confirmMu.Lock()
		confirmCalls++
		callNum := confirmCalls
		confirmMu.Unlock()
		if callNum == 2 {
			close(secondEntered)
			<-releaseSecond
		}
		return true
	}

	type retryOutcome struct {
		res RunResult
		err error
	}
	results := make(chan retryOutcome, 2)
	for range 2 {
		go func() {
			res, err := r.RetryStep(ctx, retryReq)
			results <- retryOutcome{res, err}
		}()
	}

	// Wait until the winning retry is actively running and the second has entered r.confirm.
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(startedFile); err == nil {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if _, err := os.Stat(startedFile); err != nil {
		t.Fatal("winning retry did not start running")
	}
	select {
	case <-secondEntered:
	case <-time.After(3 * time.Second):
		// If the second goroutine already failed fast at LoadCheckpoint, verify below.
	}
	close(releaseSecond)

	// Collect both immediate responses: one starts running, the second is rejected as stale.
	var gotStarted, gotStale bool
	for range 2 {
		out := <-results
		if out.err == nil && out.res.Status == "running" {
			gotStarted = true
		} else if errors.Is(out.err, errControlStale) {
			gotStale = true
		} else {
			t.Fatalf("unexpected concurrent retry outcome: res=%+v err=%v", out.res, out.err)
		}
	}
	if !gotStarted || !gotStale {
		t.Fatalf("expected one started and one stale retry, got started=%v stale=%v", gotStarted, gotStale)
	}
	if r.activeByRunID(failed.ID) == nil {
		t.Fatal("concurrent retry removed the live first worker from r.active")
	}

	// CancelActiveRun must still reach and stop the live winning worker quickly.
	check(t, r.CancelActiveRun(ctx, failed.ID))
	cancelledSnap := waitRunSettled(t, ctx, r, execs, failed.ID)
	if cancelledSnap.Status != storage.Cancelled {
		t.Fatalf("expected cancelled winning retry, got %+v", cancelledSnap)
	}
}

func TestAsyncDispatchReturnsWhileRunningSurvivesRequestCancelAndHonorsShutdown(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()

	startedFile := filepath.Join(t.TempDir(), "child-started")
	t.Setenv("VELA_ASYNC_STARTED", startedFile)

	fastFlag := filepath.Join(t.TempDir(), "fast-parent")
	check(t, os.WriteFile(fastFlag, []byte("1"), 0600))
	t.Setenv("VELA_ASYNC_FAST", fastFlag)
	source := `version: 1
name: AsyncFlow
inputs:
  task: {type: string, required: true}
steps:
  - id: first
    type: command
    executable: /bin/sh
    args: ["-c", "echo done"]
  - id: slow
    type: command
    executable: /bin/sh
    args: ["-c", "if [ -f \"$VELA_ASYNC_FAST\" ]; then echo fast; exit 0; fi; echo started > \"$VELA_ASYNC_STARTED\"; sleep 5"]
`
	r, execs, req := executionFixture(t, source, events.HubConfig{FlushInterval: 5 * time.Millisecond})
	preview, err := r.PreviewRun(ctx, req)
	check(t, err)
	parent, err := r.StartRun(ctx, preview.Token)
	check(t, err)
	if parent.Status != "running" {
		t.Fatalf("expected running start result, got %+v", parent)
	}
	parentSnap := waitRunSettled(t, ctx, r, execs, parent.ID)
	if parentSnap.Status != storage.Completed {
		t.Fatalf("expected fast completed parent, got %+v", parentSnap)
	}
	check(t, os.Remove(fastFlag))

	// Start linked rerun with a short-lived request context and cancel it right after RerunFromStep returns.
	reqCtx, cancelReq := context.WithCancel(ctx)
	start := time.Now()
	child, err := r.RerunFromStep(reqCtx, LinkedRerunRequest{
		ParentRunID: parent.ID,
		StepID:      "slow",
		Sequence:    parentSnap.LastSequence,
	})
	cancelReq()
	check(t, err)
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("RerunFromStep blocked waiting for slow command (%v)", elapsed)
	}
	if child.ID == "" || child.Status != "running" {
		t.Fatalf("expected immediate running child run, got %+v", child)
	}

	// Child run snapshot is immediately readable while still running and survives request context cancel.
	liveSnap, err := execs.GetRunSnapshot(ctx, child.ID)
	check(t, err)
	if liveSnap.Status != storage.Running {
		t.Fatalf("expected child run to still be running, got %+v", liveSnap)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(startedFile); err == nil {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if _, err := os.Stat(startedFile); err != nil {
		t.Fatal("child background execution died after request context cancel")
	}
	if r.activeByRunID(child.ID) == nil {
		t.Fatal("expected active worker for running child")
	}

	// ShutdownRuns must cancel and wait for the background goroutine cleanly.
	shutdownStart := time.Now()
	ShutdownRuns(r)
	if time.Since(shutdownStart) > 4*time.Second {
		t.Fatalf("ShutdownRuns did not cancel slow background run promptly")
	}
	if r.activeByRunID(child.ID) != nil {
		t.Fatal("ShutdownRuns returned while child worker was still active")
	}
	finalChild, err := execs.GetRunSnapshot(ctx, child.ID)
	check(t, err)
	if finalChild.Status != storage.Cancelled {
		t.Fatalf("expected child run cancelled by ShutdownRuns, got %+v", finalChild)
	}
}

func TestM66SafeRefusalReasonsAndActionSpecificConfirmations(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()

	source := `version: 1
name: ConfirmAndWorkspaceGuard
inputs:
  task: {type: string, required: true}
steps:
  - id: produce
    type: command
    executable: /bin/sh
    args: ["-c", "echo plan-data"]
    outputs:
      plan: {source: stdout, filename: plan.txt, required: true}
  - id: approve
    type: approval
    action: apply
    target: apply
    reason: Approve applying plan
    evidence: [steps.produce.outputs.plan]
  - id: apply
    type: command
    executable: /bin/echo
    args: ["applied"]
`
	r, execs, req := executionFixture(t, source, events.HubConfig{FlushInterval: 5 * time.Millisecond})
	var mu sync.Mutex
	var actions []ConfirmAction
	r.confirm = func(c context.Context, _ Review, _ RunPreview, start bool) bool {
		if start {
			mu.Lock()
			actions = append(actions, ConfirmActionFromContext(c))
			mu.Unlock()
		}
		return true
	}

	preview, err := r.PreviewRun(ctx, req)
	check(t, err)
	started, err := r.StartRun(ctx, preview.Token)
	check(t, err)
	awaitSnap := waitRunSettled(t, ctx, r, execs, started.ID)
	if awaitSnap.Status != storage.AwaitingApproval || awaitSnap.PendingApproval == nil {
		t.Fatalf("expected awaiting approval with open gate, got %+v", awaitSnap)
	}

	// Approve -> should pass ConfirmAction{Kind: "approve", StepID: "approve"}.
	_, err = r.DecideApproval(ctx, ApprovalDecisionRequest{
		RunID:           started.ID,
		StepID:          "approve",
		ApprovalID:      awaitSnap.PendingApproval.ID,
		EvidenceVersion: awaitSnap.PendingApproval.EvidenceVersion,
		Decision:        "approved",
	})
	check(t, err)
	doneSnap := waitRunSettled(t, ctx, r, execs, started.ID)
	if doneSnap.Status != storage.Completed {
		t.Fatalf("expected completed run after approval, got %+v", doneSnap)
	}

	// Modify a workspace file -> PreviewControl("rerun") and RerunFromStep must return fixed safe reason without leaking path.
	ws := preview.Workspace
	extraFile := filepath.Join(ws, "dirty-edit.txt")
	check(t, os.WriteFile(extraFile, []byte("uncommitted edit"), 0600))

	rerunPreview, err := r.PreviewControl(ctx, ControlPreviewRequest{RunID: started.ID, Action: "rerun", StepID: "produce"})
	check(t, err)
	const wantChanged = "Workspace files or Git state changed since the checkpoint. Review the changes or start a fresh run."
	if rerunPreview.Allowed || rerunPreview.Reason != wantChanged {
		t.Fatalf("expected changed workspace refusal in preview, got %+v", rerunPreview)
	}
	if strings.Contains(rerunPreview.Reason, ws) {
		t.Fatalf("preview reason leaked workspace path: %q", rerunPreview.Reason)
	}
	_, err = r.RerunFromStep(ctx, LinkedRerunRequest{
		ParentRunID: started.ID,
		StepID:      "produce",
		Sequence:    doneSnap.LastSequence,
	})
	if !errors.Is(err, workspace.ErrChanged) || err.Error() != wantChanged {
		t.Fatalf("expected changed workspace safe error from RerunFromStep, got %v", err)
	}

	// Restore workspace and execute linked rerun + run_again to verify their confirmation actions.
	check(t, os.Remove(extraFile))
	rerunRes, err := r.RerunFromStep(ctx, LinkedRerunRequest{
		ParentRunID: started.ID,
		StepID:      "produce",
		Sequence:    doneSnap.LastSequence,
	})
	check(t, err)
	_ = waitRunSettled(t, ctx, r, execs, rerunRes.ID)

	againRes, err := r.RunAgain(ctx, started.ID)
	check(t, err)
	_ = waitRunSettled(t, ctx, r, execs, againRes.ID)

	mu.Lock()
	got := append([]ConfirmAction(nil), actions...)
	mu.Unlock()
	if len(got) != 5 {
		t.Fatalf("expected 5 confirmation actions, got %+v", got)
	}
	if got[0].Kind != "start" || got[1].Kind != "approve" || got[2].Kind != "rerun" || got[2].StepID != "produce" || got[3].Kind != "rerun" || got[4].Kind != "run_again" {
		t.Fatalf("unexpected confirmation action sequence: %+v", got)
	}
	for _, act := range got[1:] {
		title, _ := ConfirmDialogCopy(act, true)
		if title == "Start this workflow?" {
			t.Fatalf("action %+v unexpectedly used generic Start title", act)
		}
	}
}

func TestM66ApprovalGateAvailableImmediatelyOnNotificationAndErrorsNotIgnored(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()

	slowMarker := filepath.Join(t.TempDir(), "slow.txt")
	t.Setenv("VELA_M66_PAUSE", slowMarker)
	source := `version: 1
name: ImmediateGate
inputs:
  task: {type: string, required: true}
steps:
  - id: produce
    type: command
    executable: /bin/sh
    args: ["-c", "if [ -f \"$VELA_M66_PAUSE\" ]; then sleep 0.35; fi; echo plan-ready"]
    outputs:
      plan: {source: stdout, filename: plan.txt, required: true}
  - id: approve
    type: approval
    action: apply
    target: apply
    reason: Review plan
    evidence: [steps.produce.outputs.plan]
  - id: apply
    type: command
    executable: /bin/echo
    args: ["applied"]
`
	r, execs, req := executionFixture(t, source, events.HubConfig{FlushInterval: 5 * time.Millisecond})

	// Helper: assert the VERY FIRST awaiting_approval event already has PendingApproval in GetRunSnapshot.
	waitFirstApprovalBatchHasGate := func(sub *events.Subscription, runID string) storage.RunDetail {
		t.Helper()
		deadline := time.After(8 * time.Second)
		for {
			select {
			case batch, ok := <-sub.C():
				if !ok {
					t.Fatalf("subscription closed before awaiting_approval for %s", runID)
				}
				for _, ev := range batch.Events {
					if ev.RunID == runID && ev.Status == string(storage.AwaitingApproval) {
						snap, err := execs.GetRunSnapshot(ctx, runID)
						check(t, err)
						if snap.PendingApproval == nil {
							t.Fatalf("run %s notified awaiting_approval before PendingApproval was stored", runID)
						}
						if snap.PendingApproval.StepID != "approve" {
							t.Fatalf("unexpected pending approval step: %+v", snap.PendingApproval)
						}
						return snap
					}
				}
			case <-deadline:
				t.Fatalf("timed out waiting for awaiting_approval batch on %s", runID)
			}
		}
	}

	// 1. StartRun -> immediate gate on first awaiting_approval notification.
	preview, err := r.PreviewRun(ctx, req)
	check(t, err)
	sub1 := SubscribeAllRuns(execs)
	started, err := r.StartRun(ctx, preview.Token)
	check(t, err)
	_ = waitFirstApprovalBatchHasGate(sub1, started.ID)
	sub1.Close()
	snap1 := waitRunSettled(t, ctx, r, execs, started.ID)

	// Reject to allow linked rerun.
	_, err = r.DecideApproval(ctx, ApprovalDecisionRequest{
		RunID:           started.ID,
		StepID:          "approve",
		ApprovalID:      snap1.PendingApproval.ID,
		EvidenceVersion: snap1.PendingApproval.EvidenceVersion,
		Decision:        "rejected",
		Feedback:        "revise",
	})
	check(t, err)
	rejectedSnap := waitRunSettled(t, ctx, r, execs, started.ID)

	// 2. Linked rerun -> pause before approve, then ResumeRun -> subscribe BEFORE resuming and verify
	// first awaiting_approval batch already has PendingApproval open!
	check(t, os.WriteFile(slowMarker, []byte("1"), 0600))
	child, err := r.RerunFromStep(ctx, LinkedRerunRequest{
		ParentRunID: started.ID,
		StepID:      "produce",
		Sequence:    rejectedSnap.LastSequence,
	})
	check(t, err)
	paused := false
	pauseDeadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(pauseDeadline) {
		snapNow, snapErr := execs.GetRunSnapshot(ctx, child.ID)
		if snapErr == nil && len(snapNow.Steps) > 0 && snapNow.Steps[0].Status == storage.Running {
			if err := r.PauseRun(ctx, child.ID); err == nil {
				paused = true
				break
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !paused {
		t.Fatal("failed to pause child rerun before approval step")
	}
	pausedSnap := waitRunSettled(t, ctx, r, execs, child.ID)
	if pausedSnap.Status != storage.Paused {
		t.Fatalf("expected paused child before approve, got %+v", pausedSnap)
	}

	subResume := SubscribeRun(execs, child.ID)
	defer subResume.Close()
	_, err = r.ResumeRun(ctx, child.ID)
	check(t, err)
	_ = waitFirstApprovalBatchHasGate(subResume, child.ID)
	_ = waitRunSettled(t, ctx, r, execs, child.ID)

	// 3. Linked rerun straight to approval -> subscribe on global hub BEFORE RerunFromStep and verify
	// the very first awaiting_approval event already has PendingApproval open.
	check(t, os.Remove(slowMarker))
	subAll := SubscribeAllRuns(execs)
	defer subAll.Close()
	child2, err := r.RerunFromStep(ctx, LinkedRerunRequest{
		ParentRunID: started.ID,
		StepID:      "produce",
		Sequence:    rejectedSnap.LastSequence,
	})
	check(t, err)
	_ = waitFirstApprovalBatchHasGate(subAll, child2.ID)
	_ = waitRunSettled(t, ctx, r, execs, child2.ID)

	// 4. Verify openPendingGate errors are NOT ignored during runReviewed:
	// corrupt workspace git state right as awaiting_approval commits so openPendingGate fails,
	// and verify LastGateError records it and a system log chunk is published.
	subErr := SubscribeAllRuns(execs)
	defer subErr.Close()
	r.m.db.SetEventHook(func(committed []storage.RunEvent) {
		if _, _, ok := awaitingApprovalStep(committed); ok {
			gitDir := filepath.Join(preview.Workspace, ".git")
			_ = os.MkdirAll(gitDir, 0700)
			_ = os.WriteFile(filepath.Join(gitDir, "HEAD"), []byte("corrupt\n"), 0600)
		}
	})
	child3, err := r.RerunFromStep(ctx, LinkedRerunRequest{
		ParentRunID: started.ID,
		StepID:      "produce",
		Sequence:    rejectedSnap.LastSequence,
	})
	check(t, err)
	_ = waitRunSettled(t, ctx, r, execs, child3.ID)
	if !errors.Is(LastGateError(r, child3.ID), workspace.ErrUnverified) {
		t.Fatalf("expected recorded ErrUnverified gate error for %s, got %v", child3.ID, LastGateError(r, child3.ID))
	}
	sawSystemLog := false
	logDeadline := time.After(2 * time.Second)
	for !sawSystemLog {
		select {
		case batch := <-subErr.C():
			for _, chunk := range batch.Logs {
				if chunk.RunID == child3.ID && chunk.Stream == "system" && strings.Contains(chunk.Text, "Approval gate could not be opened") {
					sawSystemLog = true
					break
				}
			}
		case <-logDeadline:
			t.Fatal("expected system log chunk when openPendingGate fails")
		}
	}
}

func openPersistentControlsApp(t *testing.T, ctx context.Context, stateDir, dbPath string) (*Management, *Runs, *Executions, func()) {
	t.Helper()
	db, err := storage.Open(ctx, dbPath)
	check(t, err)
	m := New(db)
	store, err := artifacts.Open(stateDir, 1<<20)
	check(t, err)
	hub := events.NewHub(events.HubConfig{FlushInterval: 5 * time.Millisecond})
	execs := NewExecutions(m, store, hub)
	r := NewRuns(m, store, func(context.Context, Review, RunPreview, bool) bool { return true })
	AttachExecutionHub(r, execs)
	var closeOnce sync.Once
	closeAll := func() {
		closeOnce.Do(func() {
			ShutdownRuns(r)
			ShutdownExecutions(execs)
			_ = store.Close()
			_ = db.Close()
		})
	}
	t.Cleanup(closeAll)
	return m, r, execs, closeAll
}

func TestM68ReopenedQuiescentApproveResumeRetryAndLinkedRerun(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()

	stateDir := t.TempDir()
	dbPath := filepath.Join(stateDir, "reopen.db")
	ws := t.TempDir()
	failFlag := filepath.Join(t.TempDir(), "fail-flag")
	slowFlag := filepath.Join(t.TempDir(), "slow-flag")
	appliedMarker := filepath.Join(t.TempDir(), "applied.txt")
	check(t, os.WriteFile(failFlag, []byte("1"), 0600))
	t.Setenv("VELA_M68_FAIL", failFlag)
	t.Setenv("VELA_M68_SLOW", slowFlag)
	t.Setenv("VELA_M68_APPLIED", appliedMarker)

	source := `version: 1
name: ReopenQuiescent
inputs:
  task: {type: string, required: true}
steps:
  - id: prepare
    type: command
    executable: /bin/sh
    args: ["-c", "if [ -f \"$VELA_M68_SLOW\" ]; then sleep 0.35; fi; if [ -f \"$VELA_M68_FAIL\" ]; then echo fail >&2; exit 1; fi; echo plan-ready"]
    outputs:
      plan: {source: stdout, filename: plan.txt, required: true}
  - id: approve
    type: approval
    action: "Apply plan"
    target: apply
    reason: "Review plan before applying."
    evidence: [steps.prepare.outputs.plan]
  - id: apply
    type: command
    executable: /bin/sh
    args: ["-c", "echo applied >> \"$VELA_M68_APPLIED\""]
`
	// Session 1: setup project & workflow, start a run that fails definitely at "prepare".
	m1, r1, execs1, close1 := openPersistentControlsApp(t, ctx, stateDir, dbPath)
	proj, err := m1.SaveProject(ctx, storage.Project{Name: "ReopenProj", Root: ws})
	check(t, err)
	check(t, m1.SelectProject(ctx, proj.ID))
	wf, err := m1.ImportWorkflow(ctx, source)
	check(t, err)
	rev, err := m1.ReviewWorkflow(ctx, proj.ID, wf.ID)
	check(t, err)
	check(t, m1.ConfirmWorkflow(ctx, proj.ID, wf.ID, wf.VersionID, rev.Digest))
	req := RunRequest{
		ProjectID: proj.ID, WorkflowID: wf.ID, VersionID: wf.VersionID, Digest: rev.Digest,
		Inputs: map[string]string{"task": "reopen-check"},
	}

	preview, err := r1.PreviewRun(ctx, req)
	check(t, err)
	started, err := r1.StartRun(ctx, preview.Token)
	check(t, err)
	failedSnap := waitRunSettled(t, ctx, r1, execs1, started.ID)
	if failedSnap.Status != storage.Failed || failedSnap.Uncertain {
		t.Fatalf("expected definite failed checkpoint, got %+v", failedSnap)
	}
	close1()

	// Session 2 (reopened): PreviewControl("retry") agrees and RetryStep succeeds.
	m2, r2, execs2, close2 := openPersistentControlsApp(t, ctx, stateDir, dbPath)
	cp2, err := m2.db.LoadCheckpoint(ctx, started.ID)
	check(t, err)
	if !m2.db.Reopened(cp2) {
		t.Fatal("expected reopened checkpoint in session 2")
	}
	check(t, os.Remove(failFlag))
	retryPreview, err := r2.PreviewControl(ctx, ControlPreviewRequest{RunID: started.ID, Action: "retry", StepID: "prepare"})
	check(t, err)
	if !retryPreview.Allowed {
		t.Fatalf("expected retry allowed on reopened quiescent checkpoint, got %+v", retryPreview)
	}
	_, err = r2.RetryStep(ctx, StepControlRequest{RunID: started.ID, StepID: "prepare", Sequence: retryPreview.Sequence})
	check(t, err)
	awaitSnap := waitRunSettled(t, ctx, r2, execs2, started.ID)
	if awaitSnap.Status != storage.AwaitingApproval || awaitSnap.PendingApproval == nil {
		t.Fatalf("expected awaiting_approval with open gate after reopened retry, got %+v", awaitSnap)
	}
	close2()

	// Session 3 (reopened): DecideApproval(approved) succeeds and completes downstream protected step.
	m3, r3, execs3, close3 := openPersistentControlsApp(t, ctx, stateDir, dbPath)
	cp3, err := m3.db.LoadCheckpoint(ctx, started.ID)
	check(t, err)
	if !m3.db.Reopened(cp3) {
		t.Fatal("expected reopened checkpoint in session 3")
	}
	_, err = r3.DecideApproval(ctx, ApprovalDecisionRequest{
		RunID:           started.ID,
		StepID:          "approve",
		ApprovalID:      awaitSnap.PendingApproval.ID,
		EvidenceVersion: awaitSnap.PendingApproval.EvidenceVersion,
		Decision:        storage.Approved,
	})
	check(t, err)
	completedSnap := waitRunSettled(t, ctx, r3, execs3, started.ID)
	if completedSnap.Status != storage.Completed {
		t.Fatalf("expected completed run after reopened approval, got %+v", completedSnap)
	}
	appliedBytes, err := os.ReadFile(appliedMarker)
	check(t, err)
	if strings.Count(string(appliedBytes), "applied") != 1 {
		t.Fatalf("expected apply to run once after reopened approval, got %q", string(appliedBytes))
	}
	close3()

	// Session 4 (reopened): PreviewControl("rerun") agrees and RerunFromStep succeeds.
	m4, r4, execs4, close4 := openPersistentControlsApp(t, ctx, stateDir, dbPath)
	cp4, err := m4.db.LoadCheckpoint(ctx, started.ID)
	check(t, err)
	if !m4.db.Reopened(cp4) {
		t.Fatal("expected reopened checkpoint in session 4")
	}
	rerunPreview, err := r4.PreviewControl(ctx, ControlPreviewRequest{RunID: started.ID, Action: "rerun", StepID: "prepare"})
	check(t, err)
	if !rerunPreview.Allowed {
		t.Fatalf("expected linked rerun allowed on reopened quiescent checkpoint, got %+v", rerunPreview)
	}
	child, err := r4.RerunFromStep(ctx, LinkedRerunRequest{
		ParentRunID: started.ID,
		StepID:      "prepare",
		Sequence:    rerunPreview.Sequence,
	})
	check(t, err)
	childSnap := waitRunSettled(t, ctx, r4, execs4, child.ID)
	if childSnap.Status != storage.AwaitingApproval || childSnap.PendingApproval == nil {
		t.Fatalf("expected linked rerun to reach awaiting_approval, got %+v", childSnap)
	}

	// Also pause a run cleanly in session 4, then reopen in session 5 and verify ResumeRun succeeds.
	check(t, os.WriteFile(slowFlag, []byte("1"), 0600))
	prevPause, err := r4.PreviewRun(ctx, req)
	check(t, err)
	pausedStart, err := r4.StartRun(ctx, prevPause.Token)
	check(t, err)
	paused := false
	pauseDeadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(pauseDeadline) {
		snapNow, snapErr := execs4.GetRunSnapshot(ctx, pausedStart.ID)
		if snapErr == nil && len(snapNow.Steps) > 0 && snapNow.Steps[0].Status == storage.Running {
			if err := r4.PauseRun(ctx, pausedStart.ID); err == nil {
				paused = true
				break
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !paused {
		t.Fatal("failed to pause run before reopen")
	}
	pausedSnap := waitRunSettled(t, ctx, r4, execs4, pausedStart.ID)
	if pausedSnap.Status != storage.Paused {
		t.Fatalf("expected paused run before reopen, got %+v", pausedSnap)
	}
	close4()

	// Session 5 (reopened): PreviewControl("resume") agrees and ResumeRun succeeds.
	m5, r5, execs5, close5 := openPersistentControlsApp(t, ctx, stateDir, dbPath)
	cp5, err := m5.db.LoadCheckpoint(ctx, pausedStart.ID)
	check(t, err)
	if !m5.db.Reopened(cp5) {
		t.Fatal("expected reopened paused checkpoint in session 5")
	}
	resumePreview, err := r5.PreviewControl(ctx, ControlPreviewRequest{RunID: pausedStart.ID, Action: "resume"})
	check(t, err)
	if !resumePreview.Allowed {
		t.Fatalf("expected resume allowed on reopened quiescent paused checkpoint, got %+v", resumePreview)
	}
	_, err = r5.ResumeRun(ctx, pausedStart.ID)
	check(t, err)
	resumedSnap := waitRunSettled(t, ctx, r5, execs5, pausedStart.ID)
	if resumedSnap.Status != storage.AwaitingApproval || resumedSnap.PendingApproval == nil {
		t.Fatalf("expected awaiting_approval after reopened resume, got %+v", resumedSnap)
	}
	close5()
}

func TestM68ReopenedRefusesRunningAndUncertainAttempts(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()

	stateDir := t.TempDir()
	dbPath := filepath.Join(stateDir, "reopen-refused.db")
	ws := t.TempDir()
	hangFlag := filepath.Join(t.TempDir(), "hang-flag")
	check(t, os.WriteFile(hangFlag, []byte("1"), 0600))
	t.Setenv("VELA_M68_HANG", hangFlag)

	source := `version: 1
name: ReopenRefused
inputs:
  task: {type: string, required: true}
steps:
  - id: work
    type: command
    executable: /bin/sh
    args: ["-c", "if [ -f \"$VELA_M68_HANG\" ]; then sleep 1; fi; echo ok"]
    timeout: 80ms
    outputs:
      out: {source: stdout, filename: out.txt, required: true}
  - id: approve
    type: approval
    action: "Run final"
    target: final
    reason: "Check work output."
    evidence: [steps.work.outputs.out]
  - id: final
    type: command
    executable: /bin/echo
    args: ["final-done"]
`
	// Session 1: produce an uncertain failed attempt via step timeout (uncertain=1, status='failed').
	m1, r1, execs1, close1 := openPersistentControlsApp(t, ctx, stateDir, dbPath)
	proj, err := m1.SaveProject(ctx, storage.Project{Name: "RefuseProj", Root: ws})
	check(t, err)
	check(t, m1.SelectProject(ctx, proj.ID))
	wf, err := m1.ImportWorkflow(ctx, source)
	check(t, err)
	rev, err := m1.ReviewWorkflow(ctx, proj.ID, wf.ID)
	check(t, err)
	check(t, m1.ConfirmWorkflow(ctx, proj.ID, wf.ID, wf.VersionID, rev.Digest))
	req := RunRequest{
		ProjectID: proj.ID, WorkflowID: wf.ID, VersionID: wf.VersionID, Digest: rev.Digest,
		Inputs: map[string]string{"task": "refuse-check"},
	}

	preview, err := r1.PreviewRun(ctx, req)
	check(t, err)
	uncertainStart, err := r1.StartRun(ctx, preview.Token)
	check(t, err)
	uncertainSnap := waitRunSettled(t, ctx, r1, execs1, uncertainStart.ID)
	if uncertainSnap.Status != storage.Failed || !uncertainSnap.Uncertain {
		t.Fatalf("expected failed uncertain run after timeout, got %+v", uncertainSnap)
	}
	check(t, os.Remove(hangFlag))

	// Create a quiescent awaiting_approval run BEFORE creating the crashed running run in the same workspace.
	prevGate, err := r1.PreviewRun(ctx, req)
	check(t, err)
	gateStart, err := r1.StartRun(ctx, prevGate.Token)
	check(t, err)
	gateSnap := waitRunSettled(t, ctx, r1, execs1, gateStart.ID)
	if gateSnap.Status != storage.AwaitingApproval || gateSnap.PendingApproval == nil {
		t.Fatalf("expected awaiting_approval run, got %+v", gateSnap)
	}

	// Also create a real crashed-mid-attempt run: StartRun + BeginAttempt without CommitOutcome.
	plan, err := r1.plan(ctx, req)
	check(t, err)
	runningRunID := "run-crashed-mid-attempt"
	check(t, m1.db.SaveReviewedSnapshot(ctx, plan.key, runningRunID, plan.frozen))
	_, err = m1.db.StartRun(ctx, runningRunID)
	check(t, err)
	check(t, m1.db.BeginAttempt(ctx, executor.AttemptKey{RunID: runningRunID, StepID: "work", AttemptID: "att-live"}))
	close1()

	// Session 2 (reopened): verify uncertain and running attempts are refused in BOTH PreviewControl and execution.
	m2, r2, execs2, close2 := openPersistentControlsApp(t, ctx, stateDir, dbPath)

	// 1. Uncertain attempt (failed due to timeout, not running): PreviewControl & execution both refuse.
	cpUncertain, err := m2.db.LoadCheckpoint(ctx, uncertainStart.ID)
	check(t, err)
	if !m2.db.Reopened(cpUncertain) || !cpUncertain.Uncertain {
		t.Fatalf("expected reopened uncertain checkpoint, got %+v", cpUncertain)
	}
	if err := r2.verifyQuiescentCheckpoint(ctx, uncertainStart.ID, preview.Workspace); !errors.Is(err, engine.ErrUnknownOutcome) {
		t.Fatalf("expected ErrUnknownOutcome from survivor check on uncertain checkpoint, got %v", err)
	}
	for _, action := range []string{"retry", "rerun", "skip", "resume"} {
		prev, err := r2.PreviewControl(ctx, ControlPreviewRequest{RunID: uncertainStart.ID, Action: action, StepID: "work"})
		check(t, err)
		if prev.Allowed {
			t.Fatalf("PreviewControl(%q) unexpectedly allowed uncertain reopened run: %+v", action, prev)
		}
	}
	if _, err := r2.RetryStep(ctx, StepControlRequest{RunID: uncertainStart.ID, StepID: "work", Sequence: cpUncertain.LastSequence}); err == nil {
		t.Fatal("RetryStep unexpectedly allowed uncertain reopened run")
	}
	if _, err := r2.RerunFromStep(ctx, LinkedRerunRequest{ParentRunID: uncertainStart.ID, StepID: "work", Sequence: cpUncertain.LastSequence}); err == nil {
		t.Fatal("RerunFromStep unexpectedly allowed uncertain reopened run")
	}
	if err := r2.SkipStep(ctx, StepControlRequest{RunID: uncertainStart.ID, StepID: "work", Sequence: cpUncertain.LastSequence}); err == nil {
		t.Fatal("SkipStep unexpectedly allowed uncertain reopened run")
	}
	if _, err := r2.ResumeRun(ctx, uncertainStart.ID); err == nil {
		t.Fatal("ResumeRun unexpectedly allowed uncertain reopened run")
	}

	// 2. Running attempt (abandoned mid-attempt by crashed app): PreviewControl & execution both refuse.
	cpRunning, err := m2.db.LoadCheckpoint(ctx, runningRunID)
	check(t, err)
	if !m2.db.Reopened(cpRunning) || cpRunning.Status != storage.Running || len(cpRunning.Steps[0].Attempts) != 1 || cpRunning.Steps[0].Attempts[0].Status != storage.Running {
		t.Fatalf("expected reopened running attempt checkpoint, got %+v", cpRunning)
	}
	if err := r2.verifyQuiescentCheckpoint(ctx, runningRunID, preview.Workspace); !errors.Is(err, workspace.ErrUnverified) {
		t.Fatalf("expected ErrUnverified from survivor check on running attempt, got %v", err)
	}
	for _, action := range []string{"resume", "retry", "rerun", "skip"} {
		prev, err := r2.PreviewControl(ctx, ControlPreviewRequest{RunID: runningRunID, Action: action, StepID: "work"})
		check(t, err)
		if prev.Allowed {
			t.Fatalf("PreviewControl(%q) unexpectedly allowed running reopened attempt: %+v", action, prev)
		}
	}
	if _, err := r2.ResumeRun(ctx, runningRunID); err == nil {
		t.Fatal("ResumeRun unexpectedly allowed running reopened attempt")
	}
	if _, err := r2.RetryStep(ctx, StepControlRequest{RunID: runningRunID, StepID: "work", Sequence: cpRunning.LastSequence}); err == nil {
		t.Fatal("RetryStep unexpectedly allowed running reopened attempt")
	}
	if _, err := r2.RerunFromStep(ctx, LinkedRerunRequest{ParentRunID: runningRunID, StepID: "work", Sequence: cpRunning.LastSequence}); err == nil {
		t.Fatal("RerunFromStep unexpectedly allowed running reopened attempt")
	}
	if err := r2.SkipStep(ctx, StepControlRequest{RunID: runningRunID, StepID: "work", Sequence: cpRunning.LastSequence}); err == nil {
		t.Fatal("SkipStep unexpectedly allowed running reopened attempt")
	}
	close2()

	// 3. Reopened awaiting_approval run with an uncertain attempt AND paused run with a running (uncertain=0) attempt:
	// verify DecideApproval refuses without mutating the gate, and PreviewControl agrees with ResumeRun.
	rawDB, err := sql.Open("sqlite", dbPath)
	check(t, err)
	_, err = rawDB.ExecContext(ctx, `UPDATE step_attempts SET uncertain=1 WHERE run_id=?`, gateStart.ID)
	check(t, err)
	// Also put runningRunID's run status to 'paused' with uncertain=0 while keeping step_attempts.status='running'
	// to prove the survivor check refuses a running attempt even independently of the uncertain flag.
	_, err = rawDB.ExecContext(ctx, `UPDATE workflow_runs SET status='paused' WHERE run_id=?`, runningRunID)
	check(t, err)
	_, err = rawDB.ExecContext(ctx, `UPDATE step_runs SET status='pending' WHERE run_id=? AND step_id='work'`, runningRunID)
	check(t, err)
	_, err = rawDB.ExecContext(ctx, `UPDATE step_attempts SET uncertain=0 WHERE run_id=?`, runningRunID)
	check(t, err)
	check(t, rawDB.Close())

	_, r3, execs3, close3 := openPersistentControlsApp(t, ctx, stateDir, dbPath)
	// Paused run with running attempt (uncertain=0): PreviewControl and ResumeRun must both refuse with ErrUnverified reason.
	const wantUnverified = "Workspace state could not be verified. Check the folder and Git repository."
	resumePrev, err := r3.PreviewControl(ctx, ControlPreviewRequest{RunID: runningRunID, Action: "resume"})
	check(t, err)
	if resumePrev.Allowed || resumePrev.Reason != wantUnverified {
		t.Fatalf("expected PreviewControl(resume) to refuse running attempt with %q, got %+v", wantUnverified, resumePrev)
	}
	_, err = r3.ResumeRun(ctx, runningRunID)
	if !errors.Is(err, workspace.ErrUnverified) || err.Error() != wantUnverified {
		t.Fatalf("expected ResumeRun to refuse running attempt with ErrUnverified, got %v", err)
	}
	close3()

	// Mark runningRunID's attempt completed so we isolate gateStart's own uncertain=1 refusal.
	rawDB2, err := sql.Open("sqlite", dbPath)
	check(t, err)
	_, err = rawDB2.ExecContext(ctx, `UPDATE step_attempts SET status='completed', uncertain=0 WHERE run_id=?`, runningRunID)
	check(t, err)
	check(t, rawDB2.Close())

	m4, r4, execs4, close4 := openPersistentControlsApp(t, ctx, stateDir, dbPath)
	cpGate, err := m4.db.LoadCheckpoint(ctx, gateStart.ID)
	check(t, err)
	if !m4.db.Reopened(cpGate) || !cpGate.Uncertain {
		t.Fatalf("expected reopened uncertain gate checkpoint, got %+v", cpGate)
	}
	_, err = r4.DecideApproval(ctx, ApprovalDecisionRequest{
		RunID:           gateStart.ID,
		StepID:          "approve",
		ApprovalID:      gateSnap.PendingApproval.ID,
		EvidenceVersion: gateSnap.PendingApproval.EvidenceVersion,
		Decision:        storage.Approved,
	})
	if !errors.Is(err, engine.ErrUnknownOutcome) {
		t.Fatalf("expected ErrUnknownOutcome refusing approval on uncertain reopened run, got %v", err)
	}
	afterRefusal, err := execs4.GetRunSnapshot(ctx, gateStart.ID)
	check(t, err)
	if afterRefusal.Status != storage.AwaitingApproval || afterRefusal.PendingApproval == nil {
		t.Fatalf("refused approval mutated gate state: %+v", afterRefusal)
	}
	_ = execs2
	_ = execs3
	close4()
}

func TestRunsBelongToTheirOwnProject(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
	defer cancel()

	failMarker := filepath.Join(t.TempDir(), "fail.flag")
	slowMarker := filepath.Join(t.TempDir(), "slow.flag")
	t.Setenv("VELA_M69_FAIL", failMarker)
	t.Setenv("VELA_M69_SLOW", slowMarker)

	source := `version: 1
name: TwoProjects
inputs:
  task: {type: string, required: true}
steps:
  - id: first
    type: command
    executable: /bin/sh
    args: ["-c", "if [ -f \"$VELA_M69_SLOW\" ]; then sleep 0.4; fi; if [ -f \"$VELA_M69_FAIL\" ]; then exit 1; fi; echo plan-ready"]
    outputs:
      plan: {source: stdout, filename: plan.txt, required: true}
  - id: approve
    type: approval
    action: apply
    target: apply
    reason: Approve applying plan
    evidence: [steps.first.outputs.plan]
  - id: apply
    type: command
    executable: /bin/echo
    args: ["applied"]
`
	r, execs, reqA := executionFixture(t, source, events.HubConfig{FlushInterval: 5 * time.Millisecond})
	projA := reqA.ProjectID
	projB, err := r.m.SaveProject(ctx, storage.Project{Name: "Project B", Root: t.TempDir()})
	check(t, err)

	// Trust given for project A does not count for project B.
	reqB := reqA
	reqB.ProjectID = projB.ID
	if _, err := r.PreviewRun(ctx, reqB); !errors.Is(err, ErrReviewRequired) {
		t.Fatalf("A's digest accepted for B: %v", err)
	}
	review, err := r.m.ReviewWorkflow(ctx, projB.ID, reqB.WorkflowID)
	check(t, err)
	if review.Trusted {
		t.Fatal("B trusted by A's review")
	}
	reqB.Digest = review.Digest
	if _, err := r.PreviewRun(ctx, reqB); !errors.Is(err, ErrReviewRequired) {
		t.Fatalf("unreviewed B: %v", err)
	}
	check(t, r.m.ConfirmWorkflow(ctx, projB.ID, reqB.WorkflowID, reqB.VersionID, reqB.Digest))
	planA, err := r.plan(ctx, reqA)
	check(t, err)
	planA.key.ProjectID = projB.ID
	if err := r.m.db.SaveReviewedSnapshot(ctx, planA.key, "crossed", planA.frozen); err == nil {
		t.Fatal("A's review saved for B")
	}

	var mu sync.Mutex
	var confirmed []string
	r.confirm = func(_ context.Context, review Review, _ RunPreview, _ bool) bool {
		mu.Lock()
		defer mu.Unlock()
		confirmed = append(confirmed, review.Project.ID)
		return true
	}
	confirmations := func() []string {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(confirmed)
	}
	// ran checks that a settled run stayed in project, in what was confirmed
	// and in what was recorded.
	ran := func(label, runID, project string) storage.RunDetail {
		t.Helper()
		detail := waitRunSettled(t, ctx, r, execs, runID)
		if calls := confirmations(); detail.ProjectID != project || len(calls) == 0 || calls[len(calls)-1] != project {
			t.Fatalf("%s: run in %q, confirmed %q, want %q", label, detail.ProjectID, calls, project)
		}
		return detail
	}
	preview := func(req RunRequest) string {
		t.Helper()
		p, err := r.PreviewRun(ctx, req)
		check(t, err)
		return p.Token
	}
	start := func(label, token, project string) storage.RunDetail {
		t.Helper()
		result, err := r.StartRun(ctx, token)
		check(t, err)
		return ran(label, result.ID, project)
	}
	failed := func(req RunRequest) storage.RunDetail {
		t.Helper()
		check(t, os.WriteFile(failMarker, []byte("fail"), 0600))
		detail := start("failed", preview(req), req.ProjectID)
		check(t, os.Remove(failMarker))
		if detail.Status != storage.Failed {
			t.Fatalf("expected failed run, got %+v", detail)
		}
		return detail
	}
	paused := func() storage.RunDetail {
		t.Helper()
		check(t, os.WriteFile(slowMarker, []byte("slow"), 0600))
		result, err := r.StartRun(ctx, preview(reqA))
		check(t, err)
		for deadline := time.Now().Add(5 * time.Second); r.PauseRun(ctx, result.ID) != nil; time.Sleep(15 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatal("failed to pause run at boundary")
			}
		}
		detail := ran("paused", result.ID, projA)
		check(t, os.Remove(slowMarker))
		if detail.Status != storage.Paused {
			t.Fatalf("expected paused run, got %+v", detail)
		}
		return detail
	}

	// Both projects run, one selected or not.
	failedA := failed(reqA)
	failedB := failed(reqB)
	pausedA, keptPaused := paused(), paused()

	// A ticket previewed for A starts in A, whatever is selected by then. A
	// later preview for B replaces it.
	replaced := preview(reqA)
	tokenB := preview(reqB)
	if _, err := r.StartRun(ctx, replaced); !errors.Is(err, errStart) {
		t.Fatalf("replaced ticket started: %v", err)
	}
	if b := start("ticket B", tokenB, projB.ID); b.Status != storage.AwaitingApproval {
		t.Fatalf("expected gate in B, got %+v", b)
	}
	tokenA := preview(reqA)
	check(t, r.m.SelectProject(ctx, projB.ID))
	gateA := start("ticket A", tokenA, projA)
	if gateA.Status != storage.AwaitingApproval || gateA.PendingApproval == nil {
		t.Fatalf("expected awaiting_approval run with gate, got %+v", gateA)
	}
	snap, err := r.m.db.LoadRunSnapshot(ctx, gateA.RunID)
	check(t, err)
	if snap.Frozen.Workspace != planA.frozen.Workspace {
		t.Fatalf("A's ticket ran in %q", snap.Frozen.Workspace)
	}

	for _, selected := range []string{projB.ID, ""} {
		check(t, r.m.SelectProject(ctx, selected))
		for _, tc := range []struct{ runID, action, stepID string }{
			{pausedA.RunID, "resume", ""},
			{failedA.RunID, "retry", "first"},
			{failedA.RunID, "rerun", "first"},
			{failedA.RunID, "run_again", ""},
		} {
			p, err := r.PreviewControl(ctx, ControlPreviewRequest{RunID: tc.runID, Action: tc.action, StepID: tc.stepID})
			check(t, err)
			if !p.Allowed {
				t.Fatalf("selected=%q PreviewControl(%s): %+v", selected, tc.action, p)
			}
		}
		preview(reqA)
		preview(reqB)
		if now, err := r.m.ActiveProject(ctx); err != nil || now != selected {
			t.Fatalf("selection changed from %q to %q: %v", selected, now, err)
		}
	}

	// Every control works on a run of either project, with nothing or the other
	// project selected.
	resumed, err := r.ResumeRun(ctx, pausedA.RunID)
	check(t, err)
	ran("resume", resumed.ID, projA)
	check(t, r.m.SelectProject(ctx, projB.ID))
	child, err := r.RerunFromStep(ctx, LinkedRerunRequest{ParentRunID: failedA.RunID, StepID: "first", Sequence: failedA.LastSequence})
	check(t, err)
	childGate := ran("rerun", child.ID, projA)
	if childGate.Status != storage.AwaitingApproval || childGate.PendingApproval == nil {
		t.Fatalf("expected rerun to reach approval, got %+v", childGate)
	}
	again, err := r.RunAgain(ctx, failedA.RunID)
	check(t, err)
	ran("run again", again.ID, projA)
	decision := func(run storage.RunDetail) ApprovalDecisionRequest {
		return ApprovalDecisionRequest{
			RunID: run.RunID, StepID: "approve", ApprovalID: run.PendingApproval.ID,
			EvidenceVersion: run.PendingApproval.EvidenceVersion, Decision: storage.Approved,
		}
	}
	_, err = r.DecideApproval(ctx, decision(gateA))
	check(t, err)
	if done := ran("approve", gateA.RunID, projA); done.Status != storage.Completed {
		t.Fatalf("expected completed run, got %+v", done)
	}
	check(t, r.m.SelectProject(ctx, projA))
	retried, err := r.RetryStep(ctx, StepControlRequest{RunID: failedB.RunID, StepID: "first", Sequence: failedB.LastSequence})
	check(t, err)
	ran("retry", retried.ID, projB.ID)

	// A removed project is refused everywhere, before anything is confirmed
	// apart from a ticket that was previewed while the project existed.
	ticket := preview(reqA)
	check(t, r.m.RemoveProject(ctx, projA))
	if _, err := r.StartRun(ctx, ticket); !errors.Is(err, ErrProjectRemoved) {
		t.Fatalf("StartRun: %v", err)
	}
	before := len(confirmations())
	refused := func(label string, err error) {
		t.Helper()
		if !errors.Is(err, ErrProjectRemoved) || errors.Is(err, ErrReviewRequired) || err.Error() != ErrProjectRemoved.Error() {
			t.Fatalf("%s: %v", label, err)
		}
	}
	for _, tc := range []struct{ runID, action, stepID string }{
		{keptPaused.RunID, "resume", ""},
		{failedA.RunID, "retry", "first"},
		{failedA.RunID, "rerun", "first"},
		{failedA.RunID, "run_again", ""},
	} {
		p, err := r.PreviewControl(ctx, ControlPreviewRequest{RunID: tc.runID, Action: tc.action, StepID: tc.stepID})
		check(t, err)
		if p.Allowed || p.Reason != ErrProjectRemoved.Error() {
			t.Fatalf("PreviewControl(%s): %+v", tc.action, p)
		}
	}
	_, err = r.ResumeRun(ctx, keptPaused.RunID)
	refused("ResumeRun", err)
	_, err = r.RetryStep(ctx, StepControlRequest{RunID: failedA.RunID, StepID: "first", Sequence: failedA.LastSequence})
	refused("RetryStep", err)
	_, err = r.RerunFromStep(ctx, LinkedRerunRequest{ParentRunID: failedA.RunID, StepID: "first", Sequence: failedA.LastSequence})
	refused("RerunFromStep", err)
	_, err = r.RunAgain(ctx, failedA.RunID)
	refused("RunAgain", err)
	_, err = r.DecideApproval(ctx, decision(childGate))
	refused("DecideApproval", err)
	_, err = r.PreviewRun(ctx, reqA)
	refused("PreviewRun", err)
	_, err = r.m.ReviewWorkflow(ctx, projA, reqA.WorkflowID)
	refused("ReviewWorkflow", err)
	if calls := confirmations(); len(calls) != before {
		t.Fatalf("removed project was confirmed: %q", calls[before:])
	}
	gate, err := execs.GetRunSnapshot(ctx, childGate.RunID)
	check(t, err)
	if gate.Status != storage.AwaitingApproval || gate.PendingApproval == nil {
		t.Fatalf("refused approval altered gate state: %+v", gate)
	}
	// The other project is unaffected.
	if after := start("B after removal", preview(reqB), projB.ID); after.Status != storage.AwaitingApproval {
		t.Fatalf("B stopped working: %+v", after)
	}
}

func TestM69RerunConfirmationNamesRealStartingStep(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()

	source := `version: 1
name: RerunStartStepTitle
inputs:
  task: {type: string, required: true}
steps:
  - id: produce
    type: command
    executable: /bin/echo
    args: ["plan-data"]
    outputs:
      plan: {source: stdout, filename: plan.txt, required: true}
  - id: approve
    type: approval
    action: apply
    target: apply
    reason: Approve applying plan
    evidence: [steps.produce.outputs.plan]
  - id: apply
    type: command
    executable: /bin/echo
    args: ["applied"]
`
	r, execs, req := executionFixture(t, source, events.HubConfig{FlushInterval: 5 * time.Millisecond})

	var mu sync.Mutex
	var actions []ConfirmAction
	r.confirm = func(c context.Context, _ Review, _ RunPreview, start bool) bool {
		if start {
			mu.Lock()
			actions = append(actions, ConfirmActionFromContext(c))
			mu.Unlock()
		}
		return true
	}

	preview, err := r.PreviewRun(ctx, req)
	check(t, err)
	started, err := r.StartRun(ctx, preview.Token)
	check(t, err)
	awaitSnap := waitRunSettled(t, ctx, r, execs, started.ID)
	if awaitSnap.Status != storage.AwaitingApproval || awaitSnap.PendingApproval == nil {
		t.Fatalf("expected awaiting approval, got %+v", awaitSnap)
	}
	_, err = r.DecideApproval(ctx, ApprovalDecisionRequest{
		RunID:           started.ID,
		StepID:          "approve",
		ApprovalID:      awaitSnap.PendingApproval.ID,
		EvidenceVersion: awaitSnap.PendingApproval.EvidenceVersion,
		Decision:        storage.Approved,
	})
	check(t, err)
	doneSnap := waitRunSettled(t, ctx, r, execs, started.ID)
	if doneSnap.Status != storage.Completed {
		t.Fatalf("expected completed run, got %+v", doneSnap)
	}

	// Requesting a rerun of "apply" rewinds to the preceding approval gate "approve".
	rerunPrev, err := r.PreviewControl(ctx, ControlPreviewRequest{RunID: started.ID, Action: "rerun", StepID: "apply"})
	check(t, err)
	if !rerunPrev.Allowed || len(rerunPrev.StepsToRun) != 2 || rerunPrev.StepsToRun[0] != "approve" || rerunPrev.StepsToRun[1] != "apply" {
		t.Fatalf("unexpected rerun preview for approval-protected step: %+v", rerunPrev)
	}
	if !strings.Contains(rerunPrev.Summary, "starting from approve.") {
		t.Fatalf("expected preview summary to name approve, got %q", rerunPrev.Summary)
	}

	child, err := r.RerunFromStep(ctx, LinkedRerunRequest{
		ParentRunID: started.ID,
		StepID:      "apply",
		Sequence:    doneSnap.LastSequence,
	})
	check(t, err)
	childSnap := waitRunSettled(t, ctx, r, execs, child.ID)
	if childSnap.Status != storage.AwaitingApproval {
		t.Fatalf("expected linked rerun to stop at approve gate, got %+v", childSnap)
	}

	mu.Lock()
	lastAction := actions[len(actions)-1]
	mu.Unlock()
	if lastAction != (ConfirmAction{Kind: "rerun", StepID: "approve"}) {
		t.Fatalf("expected rerun confirmation action to name real starting step approve, got %+v", lastAction)
	}
	title, button := ConfirmDialogCopy(lastAction, true)
	if title != "Rerun from step approve?" || button != "Rerun" {
		t.Fatalf("unexpected confirmation copy: title=%q button=%q", title, button)
	}
}
