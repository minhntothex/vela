package app

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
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
	unregister := RegisterLivePermission(r2, session, permReq, func(allow bool) error {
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
