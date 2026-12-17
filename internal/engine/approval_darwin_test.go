package engine

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/minhntothex/vela/internal/artifacts"
	"github.com/minhntothex/vela/internal/executor"
	"github.com/minhntothex/vela/internal/storage"
	"github.com/minhntothex/vela/internal/workflow"
)

func gateFixture(t *testing.T) (Decisions, storage.Gate, string, string) {
	t.Helper()
	ctx := t.Context()
	d := feature(t)
	d.Steps = []workflow.Step{d.Steps[0], {ID: "gate", Type: workflow.Approval, Action: "show diff", Target: "summary", Evidence: []string{"steps.plan.outputs.plan"}}, d.Steps[5]}
	path := filepath.Join(t.TempDir(), "gate.db")
	s, root, _ := setupRunAt(t, d, path)
	db := s.Snapshots
	_, err := db.StartRun(ctx, "run")
	check(t, err)
	key := executor.AttemptKey{RunID: "run", StepID: "plan", AttemptID: "first"}
	check(t, db.BeginAttempt(ctx, key))
	m := publishOutput(t, StepResolver{RunID: "run", Artifacts: s.Artifacts}, root, d.Steps[0], "first", artifacts.Input{FinalResponse: artifacts.Text{Value: "first"}})
	check(t, db.FinishAttempt(ctx, key, Completed, nil, []artifacts.Metadata{m}))
	check(t, db.FinishPending(ctx, "run", "gate", AwaitingApproval))
	a := Decisions{db, s.Artifacts}
	g, err := a.OpenGate(ctx, "run", "gate", time.Now().Add(time.Hour))
	check(t, err)
	if len(g.Scope.Evidence) != 1 || g.Scope.Evidence[0] != m || g.Scope.Action != "show diff" || g.Scope.Target != "summary" {
		t.Fatal("incorrect gate scope")
	}
	return a, g, root, path
}

func TestGateRestartAndDispatch(t *testing.T) {
	ctx := t.Context()
	d, g, root, path := gateFixture(t)
	reopen := func() {
		check(t, d.Store.Close())
		db, err := storage.Open(ctx, path)
		check(t, err)
		d.Store = db
		t.Cleanup(func() { db.Close() })
	}
	reopen()
	saved, err := d.Store.LatestGate(ctx, "run", "gate")
	check(t, err)
	if saved.ID != g.ID || saved.EvidenceVersion != g.EvidenceVersion || !sameScope(saved.Scope, g.Scope) || saved.Decision != "pending" {
		t.Fatal("missing durable request")
	}
	if d.Revalidate(ctx, "run", "summary") == nil {
		t.Fatal("pending gate authorized dispatch")
	}
	if _, err := d.OpenGate(ctx, "run", "gate", time.Now().Add(time.Hour)); !errors.Is(err, storage.ErrStale) {
		t.Fatal("duplicate request")
	}
	for _, mutate := range []func(*storage.Gate){
		func(v *storage.Gate) { v.ID = "old" },
		func(v *storage.Gate) { v.EvidenceVersion[0] ^= 1 },
		func(v *storage.Gate) { v.ExpiresMS++ },
		func(v *storage.Gate) { v.Scope.Target = "other" },
		func(v *storage.Gate) { v.Scope.Action = "other" },
		func(v *storage.Gate) { v.Scope.StepID = "plan" },
		func(v *storage.Gate) { v.Scope.Evidence[0].Key.AttemptID = "old" },
		func(v *storage.Gate) { v.Scope.Evidence[0].SHA256[0] ^= 1 },
		func(v *storage.Gate) { v.Scope.Workspace[0] ^= 1 },
	} {
		bad := saved
		bad.Scope.Evidence = []artifacts.Metadata{saved.Scope.Evidence[0]}
		mutate(&bad)
		if d.DecideGate(ctx, bad, storage.Approved, "") == nil {
			t.Fatal("accepted mismatched review")
		}
	}
	check(t, d.DecideGate(ctx, saved, storage.Approved, "reviewed"))
	reopen()
	if d.DecideGate(ctx, saved, storage.Rejected, "") == nil {
		t.Fatal("second decision")
	}
	approved, err := d.Store.LatestGate(ctx, "run", "gate")
	check(t, err)
	if approved.Decision != storage.Approved || approved.Feedback != "reviewed" || approved.DecidedMS < approved.CreatedMS {
		t.Fatal("decision lost")
	}
	check(t, d.Revalidate(ctx, "run", "summary"))
	if d.Revalidate(ctx, "run", "plan") == nil {
		t.Fatal("wrong target")
	}
	check(t, os.WriteFile(filepath.Join(root, "dirty"), []byte("changed"), 0600))
	if d.Revalidate(ctx, "run", "summary") == nil {
		t.Fatal("workspace changed after approval")
	}
	check(t, os.Remove(filepath.Join(root, "dirty")))
	check(t, d.Revalidate(ctx, "run", "summary"))
	check(t, d.Store.BeginAttempt(ctx, executor.AttemptKey{RunID: "run", StepID: "summary", AttemptID: "next"}))
	if d.Revalidate(ctx, "run", "summary") == nil {
		t.Fatal("replayed after dispatch")
	}
}

func TestGateEvidenceChanges(t *testing.T) {
	for _, phase := range []string{"before", "after"} {
		t.Run(phase, func(t *testing.T) {
			ctx := t.Context()
			d, g, _, _ := gateFixture(t)
			if phase == "after" {
				check(t, d.DecideGate(ctx, g, storage.Approved, ""))
			}
			file, err := d.Artifacts.Path(g.Scope.Evidence[0])
			check(t, err)
			check(t, os.WriteFile(file, []byte("later"), 0600))
			for range 2 {
				if phase == "before" {
					err = d.DecideGate(ctx, g, storage.Approved, "")
				} else {
					err = d.Revalidate(ctx, "run", "summary")
				}
				if err == nil {
					t.Fatal("accepted corrupt or missing evidence")
				}
				os.Remove(file)
			}
		})
	}
}

func TestGateRefreshAndReject(t *testing.T) {
	ctx := t.Context()
	d, g, root, _ := gateFixture(t)
	check(t, os.WriteFile(filepath.Join(root, "new"), []byte("data"), 0600))
	if d.DecideGate(ctx, g, storage.Approved, "") == nil {
		t.Fatal("stale workspace")
	}
	fresh, err := d.OpenGate(ctx, "run", "gate", time.Now().Add(time.Hour))
	check(t, err)
	if g.ID == fresh.ID || g.EvidenceVersion == fresh.EvidenceVersion {
		t.Fatal("request not refreshed")
	}
	oldID := g.ID
	g = fresh
	g.ID = oldID
	if d.DecideGate(ctx, g, storage.Approved, "") == nil {
		t.Fatal("superseded ID")
	}
	check(t, d.DecideGate(ctx, fresh, storage.Rejected, "revise"))
	cp, err := d.Store.LoadCheckpoint(ctx, "run")
	check(t, err)
	record, err := d.Store.LatestGate(ctx, "run", "gate")
	check(t, err)
	if cp.Status != Cancelled || cp.Steps[1].Status != Cancelled || cp.Steps[2].Status != Pending || record.Decision != storage.Rejected || record.Feedback != "revise" {
		t.Fatal("missing rejection outcome")
	}
	if d.DecideGate(ctx, fresh, storage.Approved, "") == nil || d.Revalidate(ctx, "run", "summary") == nil {
		t.Fatal("cancelled gate reopened")
	}
}

func TestGateInvalidatedBeforeDispatch(t *testing.T) {
	for _, tc := range []string{"changed target", "expired", "unverifiable", "replaced evidence", "cancel requested"} {
		t.Run(tc, func(t *testing.T) {
			ctx := t.Context()
			d, g, root, path := gateFixture(t)
			check(t, d.DecideGate(ctx, g, storage.Approved, ""))
			db, err := sql.Open("sqlite", path)
			check(t, err)
			defer db.Close()
			switch tc {
			case "changed target":
				snap, err := d.Store.LoadRunSnapshot(ctx, "run")
				check(t, err)
				snap.Version.Definition.Steps[2].Args = []string{"status"}
				data, err := workflow.Marshal(snap.Version.Definition)
				check(t, err)
				_, err = db.Exec("UPDATE workflow_versions SET definition_yaml=?", data)
				check(t, err)
			case "cancel requested":
				_, err = db.Exec(`UPDATE workflow_runs SET last_sequence=last_sequence+1 WHERE run_id='run';
 INSERT INTO run_events(run_id,sequence,status) SELECT run_id,last_sequence,'cancel_requested' FROM workflow_runs WHERE run_id='run'`)
				check(t, err)
				saved, err := d.Store.LatestGate(ctx, "run", "gate")
				check(t, err)
				if saved.Decision != storage.Approved {
					t.Fatal("cancellation rewrote approval history")
				}
			case "expired":
				_, err = db.Exec("UPDATE approvals SET expires_ms=0")
				check(t, err)
			case "unverifiable":
				check(t, os.Symlink("../outside", filepath.Join(root, "escape")))
			case "replaced evidence":
				snap, err := d.Store.LoadRunSnapshot(ctx, "run")
				check(t, err)
				meta := publishOutput(t, StepResolver{RunID: "run", Artifacts: d.Artifacts}, root, snap.Version.Definition.Steps[0], "replacement", artifacts.Input{FinalResponse: artifacts.Text{Value: "first"}})
				_, err = db.Exec(`INSERT INTO step_attempts(run_id,step_id,attempt_id,status) VALUES('run','plan','replacement','completed')`)
				check(t, err)
				_, err = db.Exec(`INSERT INTO artifacts(run_id,step_id,attempt_id,name,source,filename,size,sha256)
 VALUES('run','plan','replacement',?,?,?,?,?)`, meta.Name, meta.Source, meta.Filename, meta.Size, meta.SHA256[:])
				check(t, err)
			}
			if d.Revalidate(ctx, "run", "summary") == nil {
				t.Fatal("stale approval passed")
			}
		})
	}
}

func TestMultipleGatesForTarget(t *testing.T) {
	for _, scenario := range []string{"missing first", "missing second", "first workspace stale"} {
		t.Run(scenario, func(t *testing.T) {
			ctx := t.Context()
			path := filepath.Join(t.TempDir(), "gates.db")
			def := feature(t)
			def.Steps = []workflow.Step{
				{ID: "first", Type: workflow.Approval, Action: "inspect", Target: "summary"},
				{ID: "middle", Type: workflow.Command, Executable: "true"},
				{ID: "second", Type: workflow.Approval, Action: "confirm", Target: "summary"},
				def.Steps[5],
			}
			s, root, _ := setupRunAt(t, def, path)
			d := Decisions{s.Snapshots, s.Artifacts}
			_, err := d.Store.StartRun(ctx, "run")
			check(t, err)
			approve := func(id string, next int) {
				t.Helper()
				until := time.Now().Add(time.Hour)
				if _, err := d.OpenGate(ctx, "run", id, until); err == nil {
					t.Fatal("opened gate before awaiting approval")
				}
				check(t, d.Store.FinishPending(ctx, "run", id, AwaitingApproval))
				request, err := d.OpenGate(ctx, "run", id, until)
				check(t, err)
				check(t, d.DecideGate(ctx, request, storage.Approved, ""))
				cp, err := d.Store.LoadCheckpoint(ctx, "run")
				check(t, err)
				if cp.Status != Running || cp.NextStep != next || cp.Steps[next].Status != Pending || len(cp.Steps[next].Attempts) != 0 {
					t.Fatal("decision jumped over a step or dispatched work")
				}
			}
			approve("first", 1)
			if d.Revalidate(ctx, "run", "summary") == nil {
				t.Fatal("wrong cursor")
			}
			k := executor.AttemptKey{RunID: "run", StepID: "middle", AttemptID: "middle-attempt"}
			check(t, d.Store.BeginAttempt(ctx, k))
			if scenario == "first workspace stale" {
				check(t, os.WriteFile(filepath.Join(root, "intervening"), []byte("new"), 0600))
			}
			check(t, d.Store.FinishAttempt(ctx, k, Completed, nil, nil))
			approve("second", 3)
			if scenario == "first workspace stale" {
				if d.Revalidate(ctx, "run", "summary") == nil {
					t.Fatal("fresh second gate masked stale first gate")
				}
				return
			}
			check(t, d.Revalidate(ctx, "run", "summary"))
			db, err := sql.Open("sqlite", path)
			check(t, err)
			defer db.Close()
			_, err = db.Exec("DELETE FROM approvals WHERE step_id=?", strings.TrimPrefix(scenario, "missing "))
			check(t, err)
			if d.Revalidate(ctx, "run", "summary") == nil {
				t.Fatal("one approval authorized a two-gate target")
			}
		})
	}
}

func TestGateConcurrentDecision(t *testing.T) {
	d, g, _, _ := gateFixture(t)
	results := make(chan error, 2)
	for _, choice := range []string{storage.Approved, storage.Rejected} {
		go func() { results <- d.DecideGate(context.Background(), g, choice, "") }()
	}
	if a, b := <-results, <-results; (a == nil) == (b == nil) {
		t.Fatalf("expected one winner: %v %v", a, b)
	}
}
