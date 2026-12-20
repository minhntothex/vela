package app

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/minhntothex/vela/internal/executor"
	"github.com/minhntothex/vela/internal/storage"
	"github.com/minhntothex/vela/internal/workspace"
)

func TestM71DeferredRecovery(t *testing.T) {
	for _, scenario := range []string{"peer", "workspace", "shutdown", "transient"} {
		t.Run(scenario, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			dir, ws := t.TempDir(), t.TempDir()
			peer, req := runFixtureAt(t, ctx, markWorkflow, storage.Project{Root: ws}, dir)
			plan, err := peer.plan(ctx, req)
			check(t, err)
			const id = "deferred"
			check(t, peer.m.db.SaveReviewedSnapshot(ctx, plan.key, id, plan.frozen))
			_, err = peer.m.db.StartRun(ctx, id)
			check(t, err)
			m, r, _, _ := openPersistentControlsApp(t, ctx, dir, filepath.Join(dir, "test.db"))
			var lease *workspace.Lease
			gate := filepath.Join(dir, "test.db.lock.upgrade")
			if scenario == "transient" {
				check(t, peer.m.db.Close())
				check(t, os.Mkdir(gate, 0700))
			}
			if scenario == "workspace" {
				check(t, peer.m.db.Close())
				lease, err = workspace.Acquire(ws, "writer", nil, nil)
				check(t, err)
				t.Cleanup(func() {
					if lease != nil {
						_ = lease.Release(true)
					}
				})
			}
			const live = "current-session"
			check(t, m.db.SaveReviewedSnapshot(ctx, plan.key, live, plan.frozen))
			_, err = m.db.StartRun(ctx, live)
			check(t, err)
			committed := make(chan struct{}, 1)
			m.db.SetEventHook(func([]storage.RunEvent) {
				select {
				case committed <- struct{}{}:
				default:
				}
			})
			stop := StartRunRecovery(r)
			defer stop()
			before, err := m.db.LoadCheckpoint(ctx, id)
			check(t, err)
			if before.Status != storage.Running {
				t.Fatal(before.Status)
			}
			if scenario == "shutdown" {
				stop()
			}
			if scenario == "transient" {
				check(t, os.Remove(gate))
			} else if lease != nil {
				check(t, lease.Release(true))
				lease = nil
			} else {
				check(t, peer.m.db.Close())
			}
			want := storage.Running
			if scenario != "shutdown" {
				select {
				case <-committed:
				case <-ctx.Done():
					t.Fatal("no deferred recovery commit")
				}
				want = storage.Paused
			}
			stop()
			current, err := m.db.LoadCheckpoint(ctx, live)
			check(t, err)
			if current.Status != storage.Running {
				t.Fatal("recovered a current-session run")
			}
			after, err := m.db.LoadCheckpoint(ctx, id)
			check(t, err)
			if after.Status != want {
				t.Fatalf("got %s, want %s", after.Status, want)
			}
		})
	}
}

func TestM71StartupRecoveryAndMultiInstanceSafety(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()

	stateDir := t.TempDir()
	dbPath := filepath.Join(stateDir, "m71-recovery.db")
	wsA := t.TempDir()
	wsB := t.TempDir()
	sideEffectMarker := filepath.Join(t.TempDir(), "side-effects.txt")
	t.Setenv("VELA_M71_EFFECTS", sideEffectMarker)

	source := `version: 1
name: CrashRecoveryFlow
inputs:
  task: {type: string, required: true}
steps:
  - id: first
    type: command
    executable: /bin/sh
    args: ["-c", "echo ran >> \"$VELA_M71_EFFECTS\"; echo ok"]
    outputs:
      plan: {source: stdout, filename: plan.txt, required: true}
  - id: second
    type: command
    executable: /bin/echo
    args: ["done"]
`

	// Session 1: create two projects (wsA and wsB) and simulate:
	// - runMidAttempt: crashed after BeginAttempt in wsA
	// - runBeforeBegin: crashed after StartRun before BeginAttempt in wsB
	m1, r1, _, close1 := openPersistentControlsApp(t, ctx, stateDir, dbPath)
	projA, err := m1.SaveProject(ctx, storage.Project{Name: "ProjA", Root: wsA})
	check(t, err)
	check(t, m1.SelectProject(ctx, projA.ID))
	wf, err := m1.ImportWorkflow(ctx, source)
	check(t, err)
	revA, err := m1.ReviewWorkflow(ctx, projA.ID, wf.ID)
	check(t, err)
	check(t, m1.ConfirmWorkflow(ctx, projA.ID, wf.ID, wf.VersionID, revA.Digest))
	planA, err := r1.plan(ctx, RunRequest{
		ProjectID: projA.ID, WorkflowID: wf.ID, VersionID: wf.VersionID, Digest: revA.Digest,
		Inputs: map[string]string{"task": "mid"},
	})
	check(t, err)
	const runMidAttempt = "run-crashed-mid"
	check(t, m1.db.SaveReviewedSnapshot(ctx, planA.key, runMidAttempt, planA.frozen))
	_, err = m1.db.StartRun(ctx, runMidAttempt)
	check(t, err)
	check(t, m1.db.BeginAttempt(ctx, executor.AttemptKey{RunID: runMidAttempt, StepID: "first", AttemptID: "att-1"}))

	projB, err := m1.SaveProject(ctx, storage.Project{Name: "ProjB", Root: wsB})
	check(t, err)
	check(t, m1.SelectProject(ctx, projB.ID))
	revB, err := m1.ReviewWorkflow(ctx, projB.ID, wf.ID)
	check(t, err)
	check(t, m1.ConfirmWorkflow(ctx, projB.ID, wf.ID, wf.VersionID, revB.Digest))
	planB, err := r1.plan(ctx, RunRequest{
		ProjectID: projB.ID, WorkflowID: wf.ID, VersionID: wf.VersionID, Digest: revB.Digest,
		Inputs: map[string]string{"task": "pre"},
	})
	check(t, err)
	const runBeforeBegin = "run-crashed-pre"
	check(t, m1.db.SaveReviewedSnapshot(ctx, planB.key, runBeforeBegin, planB.frozen))
	_, err = m1.db.StartRun(ctx, runBeforeBegin)
	check(t, err)

	// Even a missing workspace must wait for exclusive store ownership.
	check(t, os.Remove(wsA))

	// While Session 1 is STILL OPEN, Session 2 opens the same store and calls RecoverAbandonedRuns:
	// it MUST detect the shared store and leave BOTH runs untouched!
	_, r2, execs2, close2 := openPersistentControlsApp(t, ctx, stateDir, dbPath)
	sharedSummary, err := RecoverAbandonedRuns(ctx, r2)
	check(t, err)
	if !sharedSummary.SharedStore || len(sharedSummary.Interrupted) != 0 || len(sharedSummary.Paused) != 0 {
		t.Fatalf("expected shared-store recovery skip, got %+v", sharedSummary)
	}
	stillMid, err := execs2.GetRunSnapshot(ctx, runMidAttempt)
	check(t, err)
	if stillMid.Status != storage.Running {
		t.Fatalf("second instance mutated live session's running run: %+v", stillMid)
	}
	close2()
	close1()

	// Session 3: sole owner restarts after crash -> RecoverAbandonedRuns recovers both abandoned runs.
	_, r3, execs3, close3 := openPersistentControlsApp(t, ctx, stateDir, dbPath)
	summary, err := RecoverAbandonedRuns(ctx, r3)
	check(t, err)
	if summary.SharedStore {
		t.Fatal("sole instance unexpectedly saw SharedStore")
	}
	if len(summary.Interrupted) != 1 || summary.Interrupted[0] != runMidAttempt {
		t.Fatalf("expected runMidAttempt interrupted, got %+v", summary)
	}
	if len(summary.Paused) != 1 || summary.Paused[0] != runBeforeBegin {
		t.Fatalf("expected runBeforeBegin paused, got %+v", summary)
	}

	// Zero runs stay Running, no side effects were executed during recovery.
	runningPage, err := execs3.ListRuns(ctx, storage.HistoryFilter{Statuses: []storage.Status{storage.Running}, Limit: 20})
	check(t, err)
	if len(runningPage.Items) != 0 {
		t.Fatalf("expected zero Running runs after startup recovery, got %+v", runningPage.Items)
	}
	if _, err := os.Stat(sideEffectMarker); !os.IsNotExist(err) {
		t.Fatalf("startup recovery unexpectedly dispatched side effects")
	}
	if _, err := os.Stat(wsA); !os.IsNotExist(err) {
		t.Fatal("recovery recreated the deleted workspace")
	}

	midSnap, err := execs3.GetRunSnapshot(ctx, runMidAttempt)
	check(t, err)
	if midSnap.Status != storage.Interrupted || !midSnap.Uncertain || midSnap.Steps[0].Attempts[0].Reason != "outcome unknown" {
		t.Fatalf("expected interrupted uncertain snapshot, got %+v", midSnap)
	}

	// Pre-BeginAttempt crashed run is now cleanly Paused and resumable in wsB (different workspace from wsA).
	preSnap, err := execs3.GetRunSnapshot(ctx, runBeforeBegin)
	check(t, err)
	if preSnap.Status != storage.Paused || preSnap.Uncertain {
		t.Fatalf("expected clean paused snapshot for pre-BeginAttempt crash, got %+v", preSnap)
	}
	resumePrev, err := r3.PreviewControl(ctx, ControlPreviewRequest{RunID: runBeforeBegin, Action: "resume"})
	check(t, err)
	if !resumePrev.Allowed {
		t.Fatalf("expected pre-BeginAttempt recovered run in wsB to be resumable, got %+v", resumePrev)
	}
	_, err = r3.ResumeRun(ctx, runBeforeBegin)
	check(t, err)
	donePre := waitRunSettled(t, ctx, r3, execs3, runBeforeBegin)
	if donePre.Status != storage.Completed {
		t.Fatalf("expected resumed pre-BeginAttempt run to complete, got %+v", donePre)
	}
	effectsData, err := os.ReadFile(sideEffectMarker)
	check(t, err)
	if strings.Count(string(effectsData), "ran") != 1 {
		t.Fatalf("expected exactly one execution after explicit resume, got %q", string(effectsData))
	}
	close3()
}

func TestM71CrossRunWorkspaceSurvivorWarnsOnce(t *testing.T) {
	const crashedID = "run-ws-crashed"
	const crashExit = 73
	if path := os.Getenv("VELA_TEST_M71_CRASH_DB"); path != "" {
		db, err := storage.Open(t.Context(), path)
		check(t, err)
		_, err = db.StartRun(t.Context(), crashedID)
		check(t, err)
		check(t, db.BeginAttempt(t.Context(), executor.AttemptKey{RunID: crashedID, StepID: "prepare", AttemptID: "att-crash"}))
		// Leave the database and instance lock open. The OS must release them.
		os.Exit(crashExit)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()

	stateDir := t.TempDir()
	dbPath := filepath.Join(stateDir, "m71-survivors.db")
	ws := t.TempDir()
	wsClean := t.TempDir()
	failFlag := filepath.Join(t.TempDir(), "fail-flag")
	t.Setenv("VELA_M71_FAIL", failFlag)

	source := `version: 1
name: SurvivorCheckFlow
inputs:
  task: {type: string, required: true}
steps:
  - id: prepare
    type: command
    executable: /bin/sh
    args: ["-c", "if [ -f \"$VELA_M71_FAIL\" ]; then exit 1; fi; echo ready"]
    outputs:
      plan: {source: stdout, filename: plan.txt, required: true}
  - id: approve
    type: approval
    action: "Apply"
    target: apply
    reason: "Approve apply"
    evidence: [steps.prepare.outputs.plan]
  - id: apply
    type: command
    executable: /bin/echo
    args: ["applied"]
`
	m1, r1, execs1, close1 := openPersistentControlsApp(t, ctx, stateDir, dbPath)
	proj, err := m1.SaveProject(ctx, storage.Project{Name: "SharedWS", Root: ws})
	check(t, err)
	check(t, m1.SelectProject(ctx, proj.ID))
	wf, err := m1.ImportWorkflow(ctx, source)
	check(t, err)
	rev, err := m1.ReviewWorkflow(ctx, proj.ID, wf.ID)
	check(t, err)
	check(t, m1.ConfirmWorkflow(ctx, proj.ID, wf.ID, wf.VersionID, rev.Digest))
	req := RunRequest{
		ProjectID: proj.ID, WorkflowID: wf.ID, VersionID: wf.VersionID, Digest: rev.Digest,
		Inputs: map[string]string{"task": "shared"},
	}

	// Create 3 quiescent runs in ws:
	// 1) failedRun (definite failure -> retryable & rerunnable if workspace clean)
	check(t, os.WriteFile(failFlag, []byte("1"), 0600))
	pFail, err := r1.PreviewRun(ctx, req)
	check(t, err)
	failRes, err := r1.StartRun(ctx, pFail.Token)
	check(t, err)
	failedSnap := waitRunSettled(t, ctx, r1, execs1, failRes.ID)
	if failedSnap.Status != storage.Failed || failedSnap.Uncertain {
		t.Fatalf("expected definite failed run, got %+v", failedSnap)
	}
	check(t, os.Remove(failFlag))

	// 2) gateRun (awaiting_approval with open gate)
	pGate, err := r1.PreviewRun(ctx, req)
	check(t, err)
	gateRes, err := r1.StartRun(ctx, pGate.Token)
	check(t, err)
	gateSnap := waitRunSettled(t, ctx, r1, execs1, gateRes.ID)
	if gateSnap.Status != storage.AwaitingApproval || gateSnap.PendingApproval == nil {
		t.Fatalf("expected awaiting_approval run, got %+v", gateSnap)
	}

	// 3) Create a second project on wsClean to prove other workspaces stay unaffected.
	projClean, err := m1.SaveProject(ctx, storage.Project{Name: "CleanWS", Root: wsClean})
	check(t, err)
	check(t, m1.SelectProject(ctx, projClean.ID))
	revClean, err := m1.ReviewWorkflow(ctx, projClean.ID, wf.ID)
	check(t, err)
	check(t, m1.ConfirmWorkflow(ctx, projClean.ID, wf.ID, wf.VersionID, revClean.Digest))
	reqClean := RunRequest{
		ProjectID: projClean.ID, WorkflowID: wf.ID, VersionID: wf.VersionID, Digest: revClean.Digest,
		Inputs: map[string]string{"task": "clean"},
	}
	check(t, m1.SelectProject(ctx, proj.ID))

	// Now create an abandoned crashed run in ws (StartRun + BeginAttempt without CommitOutcome).
	plan, err := r1.plan(ctx, req)
	check(t, err)
	check(t, m1.db.SaveReviewedSnapshot(ctx, plan.key, crashedID, plan.frozen))
	close1()
	child := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestM71CrossRunWorkspaceSurvivorWarnsOnce$")
	child.Env = append(os.Environ(), "VELA_TEST_M71_CRASH_DB="+dbPath)
	output, err := child.CombinedOutput()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != crashExit {
		t.Fatalf("expected abrupt exit after BeginAttempt, got %v: %s", err, output)
	}

	// Reopen and run startup recovery -> crashedID transitions to Interrupted (uncertain=1).
	m2, r2, execs2, close2 := openPersistentControlsApp(t, ctx, stateDir, dbPath)
	summary, err := RecoverAbandonedRuns(ctx, r2)
	check(t, err)
	if len(summary.Interrupted) != 1 || summary.Interrupted[0] != crashedID {
		t.Fatalf("expected crashedID interrupted on startup, got %+v", summary)
	}

	// The workspace still starts, but only after a confirmation that shows the warning.
	var warnings []string
	accept := false
	r2.confirm = func(_ context.Context, _ Review, preview RunPreview, _ bool) bool {
		warnings = append(warnings, preview.Warning)
		return accept
	}
	start := func(request RunRequest) (RunResult, error) {
		preview, err := r2.PreviewRun(ctx, request)
		check(t, err)
		return r2.StartRun(ctx, preview.Token)
	}
	if _, err := start(req); !errors.Is(err, errDeclined) {
		t.Fatalf("declined warning must not start, got %v", err)
	}
	// Declining records nothing; an approval in the same folder warns too.
	_, err = r2.DecideApproval(ctx, ApprovalDecisionRequest{
		RunID: gateRes.ID, StepID: "approve", ApprovalID: gateSnap.PendingApproval.ID,
		EvidenceVersion: gateSnap.PendingApproval.EvidenceVersion, Decision: storage.Approved,
	})
	if !errors.Is(err, errDeclined) {
		t.Fatalf("declined approval, got %v", err)
	}
	gateAfter, err := execs2.GetRunSnapshot(ctx, gateRes.ID)
	check(t, err)
	if gateAfter.Status != storage.AwaitingApproval || gateAfter.PendingApproval == nil {
		t.Fatalf("declined warning mutated gate state: %+v", gateAfter)
	}

	// Another folder is not affected.
	accept = true
	check(t, m2.SelectProject(ctx, projClean.ID))
	cleanRes, err := start(reqClean)
	check(t, err)
	waitRunSettled(t, ctx, r2, execs2, cleanRes.ID)

	// Confirming once clears the warning.
	check(t, m2.SelectProject(ctx, proj.ID))
	for range 2 {
		res, err := start(req)
		check(t, err)
		waitRunSettled(t, ctx, r2, execs2, res.ID)
	}
	want := []string{survivorWarning, survivorWarning, "", survivorWarning, ""}
	if !slices.Equal(warnings, want) {
		t.Fatalf("warnings = %q, want %q", warnings, want)
	}
	close2()
}
