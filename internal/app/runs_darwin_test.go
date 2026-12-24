package app

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/minhntothex/vela/internal/artifacts"
	"github.com/minhntothex/vela/internal/engine"
	"github.com/minhntothex/vela/internal/storage"
	"github.com/minhntothex/vela/internal/workflow"
	"github.com/minhntothex/vela/internal/workspace"
)

const markWorkflow = `version: 1
name: Synthetic
inputs:
  task: {type: string, required: true}
steps:
  - id: mark
    type: command
    executable: /usr/bin/touch
    args: ["{{ inputs.task }}"]
`

func TestPreviewAdvice(t *testing.T) {
	ctx := t.Context()
	r, q := runFixture(t, markWorkflow, storage.Project{})
	for value, want := range map[string]string{
		"  ": "required run input", "bad\x00text": "UTF-8", "\xff": "UTF-8",
		"opaque-private-marker": "credentials", strings.Repeat("x", workflow.MaxInlineBytes+1): "1 MiB",
	} {
		q.Inputs = map[string]string{"task": value}
		if _, err := r.PreviewRun(ctx, q); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("want %s, got %v", want, err)
		}
	}
	q.Inputs = map[string]string{"extra": "opaque"}
	if _, err := r.PreviewRun(ctx, q); err == nil || !strings.Contains(err.Error(), "no longer defined") {
		t.Fatal(err)
	}
	r, q = runFixture(t, strings.Replace(markWorkflow, "required: true", "required: false", 1), storage.Project{})
	q.Inputs = nil
	if _, err := r.PreviewRun(ctx, q); err == nil || !strings.Contains(err.Error(), "template") {
		t.Fatal(err)
	}
	for _, tc := range []struct{ executable, want string }{
		{"./relative", "absolute executable"}, {"missing-executable-vela-demo", "Executable missing"},
	} {
		r, q := runFixture(t, strings.Replace(markWorkflow, "/usr/bin/touch", tc.executable, 1), storage.Project{})
		if _, err := r.PreviewRun(ctx, q); err == nil || !strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error(), tc.executable) {
			t.Fatal(err)
		}
	}
	r, q = runFixture(t, markWorkflow, storage.Project{EnvironmentRefs: []string{"DEMO"}})
	if _, err := r.PreviewRun(ctx, q); err == nil || !strings.Contains(err.Error(), "references from the project") {
		t.Fatal(err)
	}
}

func TestProfileLaunchPreview(t *testing.T) {
	for agent, effort := range map[string]string{"claude": "max", "codex": "xhigh"} {
		t.Run(agent, func(t *testing.T) {
			ctx := t.Context()
			source := `version: 1
name: Profile
inputs:
  task: {type: string, required: true}
steps:
  - id: plan
    type: agent
    agent: ` + agent + `
    profile: reader
    prompt: "{{ inputs.task }}"
`
			r, req := runFixtureAt(t, ctx, source, storage.Project{}, t.TempDir())
			if _, err := r.PreviewRun(ctx, req); err == nil || !strings.Contains(err.Error(), "Profile not found") {
				t.Fatal(err)
			}
			confirm := func() {
				review, err := r.m.ReviewWorkflow(ctx, req.ProjectID, req.WorkflowID)
				check(t, err)
				req.Digest = review.Digest
				check(t, r.m.ConfirmWorkflow(ctx, req.ProjectID, req.WorkflowID, req.VersionID, req.Digest))
			}
			p, err := r.m.SaveProfile(ctx, storage.Profile{Name: "reader", Agent: agent, Executable: "/usr/bin/true"})
			check(t, err)
			confirm()
			plan, err := r.plan(ctx, req)
			check(t, err)
			if !strings.Contains(plan.preview.Steps[0].Policy, "read-only") || !strings.Contains(plan.preview.Steps[0].Policy, "Model: CLI default · Effort: CLI default") {
				t.Fatal(plan.preview)
			}
			p.Model, p.Effort = "synthetic", effort
			p.Permission = "workspace-write"
			_, err = r.m.SaveProfile(ctx, p)
			check(t, err)
			confirm()
			plan, err = r.plan(ctx, req)
			check(t, err)
			if !strings.Contains(plan.preview.Steps[0].Policy, "workspace-write") || !strings.Contains(plan.preview.Steps[0].Policy, "Model: synthetic · Effort: "+effort) {
				t.Fatal(plan.preview)
			}
			p.EnvironmentRefs = []string{"DEMO"}
			if _, err := r.m.SaveProfile(ctx, p); !errors.Is(err, errProfileEnvironment) {
				t.Fatal("profile accepted environment references")
			}
			_, err = r.m.db.PutProfile(ctx, p)
			check(t, err)
			confirm()
			if _, err := r.PreviewRun(ctx, req); !errors.Is(err, errProfileEnvironment) {
				t.Fatal("environment override accepted")
			}
			p.EnvironmentRefs = nil
			p.Model = "--invalid"
			_, err = r.m.db.PutProfile(ctx, p)
			check(t, err)
			confirm()
			if _, err := r.PreviewRun(ctx, req); err == nil || !strings.Contains(err.Error(), "model ID") {
				t.Fatal(err)
			}
			p.Model = "synthetic"
			p.Effort = "unsupported"
			if _, err := r.m.SaveProfile(ctx, p); err == nil {
				t.Fatal("saved unsupported effort")
			}
			_, err = r.m.db.PutProfile(ctx, p)
			check(t, err)
			confirm()
			if _, err := r.PreviewRun(ctx, req); err == nil || !strings.Contains(err.Error(), "Unsupported effort") {
				t.Fatalf("stored effort refusal: %v", err)
			}
		})
	}
}

func waitCheckpointSettled(t *testing.T, ctx context.Context, r *Runs, runID string) storage.Checkpoint {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		r.mu.Lock()
		active := false
		for _, w := range r.active {
			if w.id == runID {
				active = true
				break
			}
		}
		r.mu.Unlock()
		if !active {
			cp, err := r.m.db.LoadCheckpoint(ctx, runID)
			if err == nil && cp.Status != storage.Running {
				return cp
			}
		}
		select {
		case <-ctx.Done():
			t.Fatalf("timed out waiting for run %s to settle: %v", runID, ctx.Err())
		case <-time.After(15 * time.Millisecond):
		}
	}
	t.Fatalf("timed out waiting for run %s to settle", runID)
	return storage.Checkpoint{}
}

func runFixture(t *testing.T, source string, project storage.Project) (*Runs, RunRequest) {
	t.Helper()
	ctx := t.Context()
	return runFixtureAt(t, ctx, source, project, t.TempDir())
}

func runFixtureAt(t *testing.T, ctx context.Context, source string, project storage.Project, dir string) (*Runs, RunRequest) {
	t.Helper()
	m := open(t, filepath.Join(dir, "test.db"))
	store, err := artifacts.Open(dir, 1<<20)
	check(t, err)
	t.Cleanup(func() { store.Close() })
	r := NewRuns(m, store, func(context.Context, Review, RunPreview, bool) bool { return true })
	t.Cleanup(func() { ShutdownRuns(r) })
	project.Name = "Test"
	if project.Root == "" {
		project.Root = t.TempDir()
	}
	p, err := m.SaveProject(ctx, project)
	check(t, err)
	check(t, m.SelectProject(ctx, p.ID))
	w, err := m.ImportWorkflow(ctx, source)
	check(t, err)
	v, err := m.ReviewWorkflow(ctx, p.ID, w.ID)
	check(t, err)
	req := RunRequest{ProjectID: p.ID, WorkflowID: w.ID, VersionID: w.VersionID, Digest: v.Digest, Inputs: map[string]string{"task": "marker"}}
	if _, err := r.PreviewRun(ctx, req); !errors.Is(err, ErrReviewRequired) {
		t.Fatalf("untrusted preview: %v", err)
	}
	check(t, m.ConfirmWorkflow(ctx, p.ID, w.ID, w.VersionID, v.Digest))
	return r, req
}

func TestRunAdmission(t *testing.T) {
	ctx := t.Context()
	for _, tc := range []string{"project", "version", "revoke", "lease", "decline", "expired", "cancel", "superseded", "settings"} {
		t.Run(tc, func(t *testing.T) {
			r, q := runFixture(t, markWorkflow, storage.Project{})
			p, err := r.PreviewRun(ctx, q)
			check(t, err)
			switch tc {
			case "project":
				check(t, r.m.RemoveProject(ctx, q.ProjectID))
			case "version":
				w, err := r.m.GetWorkflow(ctx, q.WorkflowID)
				check(t, err)
				w.Definition.Name = "Changed"
				_, err = r.m.SaveWorkflow(ctx, w)
				check(t, err)
			case "revoke":
				check(t, r.m.RevokeWorkflow(ctx, q.ProjectID, q.VersionID))
			case "lease":
				l, err := workspace.Acquire(p.Workspace, "other", nil, nil)
				check(t, err)
				defer l.Release(true)
			case "decline":
				r.confirm = func(context.Context, Review, RunPreview, bool) bool { return false }
			case "expired":
				r.pending.until = time.Now().Add(-time.Second)
			case "cancel":
				check(t, r.CancelRun(ctx, p.Token))
			case "superseded":
				_, err = r.PreviewRun(ctx, q)
				check(t, err)
			case "settings":
				prefs, err := r.m.Settings(ctx)
				check(t, err)
				prefs.TimeoutSeconds = 15
				check(t, r.m.SaveSettings(ctx, prefs))
			}
			if _, err := r.StartRun(ctx, p.Token); err == nil {
				t.Fatal("stale launch accepted")
			}
			if _, err := os.Stat(filepath.Join(p.Workspace, "marker")); !os.IsNotExist(err) {
				t.Fatal("unexpected dispatch")
			}
		})
	}
}

func TestTwoProjectsRunSideBySide(t *testing.T) {
	ctx := t.Context()
	gate := filepath.Join(t.TempDir(), "go")
	source := `version: 1
name: Wait
inputs:
  task: {type: string}
steps:
  - id: wait
    type: command
    executable: /bin/sh
    args: [-c, 'while [ ! -f "` + gate + `" ]; do sleep 0.02; done']
    timeout: 30s
`
	r, reqA := runFixture(t, source, storage.Project{})
	prefs, err := r.m.Settings(ctx)
	check(t, err)
	prefs.MaxConcurrentRuns = 2
	check(t, r.m.SaveSettings(ctx, prefs))
	projB, err := r.m.SaveProject(ctx, storage.Project{Name: "Other", Root: t.TempDir()})
	check(t, err)
	review, err := r.m.ReviewWorkflow(ctx, projB.ID, reqA.WorkflowID)
	check(t, err)
	reqB := reqA
	reqB.ProjectID, reqB.Digest = projB.ID, review.Digest
	check(t, r.m.ConfirmWorkflow(ctx, projB.ID, reqB.WorkflowID, reqB.VersionID, reqB.Digest))
	start := func(req RunRequest) string {
		t.Helper()
		p, err := r.PreviewRun(ctx, req)
		check(t, err)
		result, err := r.StartRun(ctx, p.Token)
		check(t, err)
		return result.ID
	}
	a, b := start(reqA), start(reqB)
	if r.activeByRunID(a) == nil || r.activeByRunID(b) == nil {
		t.Fatal("both projects should be running")
	}
	// Controlling one leaves the other running.
	check(t, r.CancelActiveRun(ctx, a))
	if c := waitCheckpointSettled(t, ctx, r, a); c.Status != storage.Cancelled {
		t.Fatalf("A: %+v", c)
	}
	if r.activeByRunID(b) == nil {
		t.Fatal("cancelling A stopped B")
	}
	check(t, os.WriteFile(gate, nil, 0600))
	if c := waitCheckpointSettled(t, ctx, r, b); c.Status != storage.Completed {
		t.Fatalf("B: %+v", c)
	}
	for id, project := range map[string]string{a: reqA.ProjectID, b: projB.ID} {
		detail, err := r.m.db.LoadRunDetail(ctx, id)
		check(t, err)
		if detail.ProjectID != project {
			t.Fatalf("run in %q, want %q", detail.ProjectID, project)
		}
	}
}

func TestRunInputsAndSnapshot(t *testing.T) {
	ctx := t.Context()
	r, q := runFixture(t, markWorkflow, storage.Project{})
	for _, invalid := range []string{"", "   ", "opaque-private-marker", "Bearer private-value"} {
		q.Inputs["task"] = invalid
		if p, err := r.PreviewRun(ctx, q); err == nil || p.Token != "" || strings.Contains(err.Error(), "private") {
			t.Fatal("invalid input exposed or accepted")
		}
	}
	q.Inputs["task"] = "one {{ inputs.task }}"
	p, err := r.PreviewRun(ctx, q)
	check(t, err)
	if len(p.Steps) != 1 || len(p.Steps[0].Args) != 1 || p.Steps[0].Args[0] != q.Inputs["task"] {
		t.Fatal("lost argument boundary")
	}
	q.Inputs["task"] = "replacement"
	result, err := r.StartRun(ctx, p.Token)
	check(t, err)
	if result.Status != "running" || result.CleanupUncertain {
		t.Fatal(result)
	}
	cp := waitCheckpointSettled(t, ctx, r, result.ID)
	if cp.Status != storage.Completed || cp.Uncertain {
		t.Fatal(cp.Status, cp.Uncertain)
	}
	snap, err := r.m.db.LoadRunSnapshot(ctx, result.ID)
	check(t, err)
	if snap.Version.ID != q.VersionID || snap.Frozen.Inputs["task"] != "one {{ inputs.task }}" {
		t.Fatal("snapshot identity")
	}
	_, err = os.Stat(filepath.Join(p.Workspace, snap.Frozen.Inputs["task"]))
	check(t, err)
	if _, err = r.StartRun(ctx, p.Token); err == nil {
		t.Fatal("replayed token")
	}
}

func TestStartReservationAndCancellation(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	r, q := runFixture(t, markWorkflow, storage.Project{})
	first, err := r.PreviewRun(ctx, q)
	check(t, err)
	started := make(chan struct{}, 1)
	r.confirm = func(ctx context.Context, _ Review, _ RunPreview, _ bool) bool {
		started <- struct{}{}
		<-ctx.Done()
		return false
	}
	done := make(chan error, 1)
	go func() { _, err := r.StartRun(ctx, first.Token); done <- err }()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if _, err := r.StartRun(ctx, first.Token); err == nil {
		t.Fatal("duplicate launch")
	}
	second, err := r.PreviewRun(ctx, q)
	check(t, err)
	if _, err := r.StartRun(ctx, second.Token); err == nil {
		t.Fatal("exceeded concurrent run limit")
	}
	check(t, r.CancelRun(ctx, first.Token))
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("cancelled confirmation launched")
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if _, err := os.Stat(filepath.Join(first.Workspace, "marker")); !os.IsNotExist(err) {
		t.Fatal("dispatch before confirmation")
	}
}

func TestCancelActiveRun(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	source := markWorkflow + "  - id: wait\n    type: command\n    executable: /bin/sleep\n    args: ['30']\n  - id: after\n    type: command\n    executable: /usr/bin/touch\n    args: [after]\n"
	r, q := runFixture(t, source, storage.Project{})
	p, err := r.PreviewRun(ctx, q)
	check(t, err)
	result, err := r.StartRun(ctx, p.Token)
	check(t, err)
	if result.Status != "running" || result.CleanupUncertain {
		t.Fatal(result)
	}
	for {
		check(t, ctx.Err())
		cp, err := r.m.db.LoadCheckpoint(ctx, result.ID)
		if err == nil && cp.Steps[1].Status == storage.Running {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if lease, err := workspace.Acquire(p.Workspace, "other", nil, nil); err == nil {
		lease.Release(true)
		t.Fatal("lease lost")
	}
	if err := r.CancelRun(ctx, "wrong token"); err == nil {
		t.Fatal("stale cancellation")
	}
	check(t, r.CancelRun(ctx, p.Token))
	cp := waitCheckpointSettled(t, ctx, r, result.ID)
	if cp.Status != storage.Cancelled {
		t.Fatal(cp.Status, cp.Uncertain)
	}
	if _, err := os.Stat(filepath.Join(p.Workspace, "after")); !os.IsNotExist(err) {
		t.Fatal("dispatched after cancellation")
	}
	lease, err := workspace.Acquire(p.Workspace, "next", nil, nil)
	check(t, err)
	check(t, lease.Release(true))
}

func TestContextPreviewAndRevalidation(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	file := filepath.Join(root, "rules.md")
	check(t, os.WriteFile(file, []byte("policy {{ inputs.task }}"), 0600))
	source := strings.Replace(markWorkflow, "{{ inputs.task }}", "{{ inputs.task }} {{ project.context.rules }}", 1)
	r, q := runFixture(t, source, storage.Project{Root: root, ContextFiles: map[string]string{"rules": "rules.md"}})
	p, err := r.PreviewRun(ctx, q)
	check(t, err)
	if p.Steps[0].Args[0] != "marker policy {{ inputs.task }}" {
		t.Fatal("context was not literal")
	}
	check(t, os.WriteFile(file, []byte("changed"), 0600))
	if _, err := r.PreviewRun(ctx, q); !errors.Is(err, ErrReviewRequired) || !strings.Contains(err.Error(), "context") {
		t.Fatal(err)
	}
	if _, err := r.StartRun(ctx, p.Token); err == nil {
		t.Fatal("changed context accepted")
	}
	check(t, os.WriteFile(file, []byte("policy {{ inputs.task }}"), 0600))
	p, err = r.PreviewRun(ctx, q)
	check(t, err)
	result, err := r.StartRun(ctx, p.Token)
	check(t, err)
	if result.Status != "running" {
		t.Fatal(result.Status)
	}
	if cp := waitCheckpointSettled(t, ctx, r, result.ID); cp.Status != storage.Completed {
		t.Fatal(cp.Status)
	}
	_, err = os.Stat(filepath.Join(root, "marker policy {{ inputs.task }}"))
	check(t, err)
}

func TestContextAfterCommand(t *testing.T) {
	for _, op := range []string{"unchanged", "changed", "missing"} {
		t.Run(op, func(t *testing.T) {
			ctx := t.Context()
			root := t.TempDir()
			check(t, os.WriteFile(filepath.Join(root, "rules.md"), []byte("reviewed"), 0600))
			check(t, os.WriteFile(filepath.Join(root, "other.md"), []byte("replacement"), 0600))
			first := map[string]string{
				"unchanged": "executable: /usr/bin/touch\n    args: [marker]",
				"changed":   "executable: /bin/cp\n    args: [other.md, rules.md]",
				"missing":   "executable: /bin/rm\n    args: [rules.md]",
			}[op]
			source := strings.Split(markWorkflow, "executable:")[0] + first + "\n  - id: use_context\n    type: command\n    executable: /usr/bin/touch\n    args: ['{{ project.context.rules }}']\n"
			r, q := runFixture(t, source, storage.Project{Root: root, ContextFiles: map[string]string{"rules": "rules.md"}})
			p, err := r.PreviewRun(ctx, q)
			check(t, err)
			result, err := r.StartRun(ctx, p.Token)
			check(t, err)
			cp := waitCheckpointSettled(t, ctx, r, result.ID)
			if cp.Steps[0].Status != storage.Completed {
				t.Fatal("producer did not finish")
			}
			if op == "unchanged" {
				if cp.Status != storage.Completed {
					t.Fatal(cp.Status)
				}
				_, err = os.Stat(filepath.Join(root, "reviewed"))
				check(t, err)
			} else if cp.Status != storage.Failed || len(cp.Steps[1].Attempts) != 0 {
				t.Fatal("unverified context reached dispatch")
			}
		})
	}
}

func TestFrozenContextReopen(t *testing.T) {
	ctx := t.Context()
	root, dir := t.TempDir(), t.TempDir()
	file := filepath.Join(root, "rules.md")
	const text = "reviewed context only {{ inputs.task }}"
	check(t, os.WriteFile(file, []byte(text), 0600))
	source := strings.Replace(markWorkflow, "{{ inputs.task }}", "{{ project.context.rules }}", 1)
	r, q := runFixtureAt(t, ctx, source, storage.Project{Root: root, ContextFiles: map[string]string{"rules": "rules.md"}}, dir)
	p, err := r.PreviewRun(ctx, q)
	check(t, err)
	result, err := r.StartRun(ctx, p.Token)
	check(t, err)
	_ = waitCheckpointSettled(t, ctx, r, result.ID)
	check(t, r.m.db.Close())
	dbFile := filepath.Join(dir, "test.db")
	onDisk, err := os.ReadFile(dbFile)
	check(t, err)
	if bytes.Contains(onDisk, []byte(text)) || bytes.Contains(onDisk, []byte(base64.StdEncoding.EncodeToString([]byte(text)))) {
		t.Fatal("raw context persisted in SQLite")
	}
	m := open(t, dbFile)
	snap, err := m.db.LoadRunSnapshot(ctx, result.ID)
	check(t, err)
	f := snap.Frozen
	ref := f.Context["rules"]
	raw, err := json.Marshal(f)
	check(t, err)
	if !f.Managed || ref.Path != "rules.md" || ref.SHA256 != sha256.Sum256([]byte(text)) || strings.Contains(string(raw), text) {
		t.Fatal("review metadata did not survive reopen")
	}
	opts := workflow.ResolveOptions{ContextFiles: map[string]string{"rules": "live.md"}}
	check(t, os.WriteFile(filepath.Join(root, "live.md"), []byte("unreviewed"), 0600))
	resolve := func() (workflow.ResolvedStep, error) {
		return workflow.ResolveStep(snap.Version.Definition, f, "mark", opts)
	}
	got, err := resolve()
	check(t, err)
	if got.Args[0] != text {
		t.Fatal("used live path override")
	}
	check(t, os.WriteFile(file, []byte("opaque-private-marker"), 0600))
	if _, err := resolve(); err == nil || strings.Contains(err.Error(), "opaque-private-marker") {
		t.Fatal("accepted or leaked changed bytes")
	}
	if _, err := m.ReviewWorkflow(ctx, q.ProjectID, q.WorkflowID); !errors.Is(err, errInvalid) {
		t.Fatal("sensitive context passed review")
	}
	f.Context = nil
	if _, err := resolve(); err == nil {
		t.Fatal("unreviewed live context fallback")
	}
}

func TestSnapshotAdmissionAtInsert(t *testing.T) {
	for _, reason := range []string{"other project", "removed project", "head", "workflow", "digest", "generation"} {
		t.Run(reason, func(t *testing.T) {
			ctx := t.Context()
			r, q := runFixture(t, markWorkflow, storage.Project{})
			v, err := r.plan(ctx, q)
			check(t, err)
			switch reason {
			case "other project":
				other, err := r.m.SaveProject(ctx, storage.Project{Name: "Other", Root: t.TempDir()})
				check(t, err)
				v.key.ProjectID = other.ID
			case "removed project":
				check(t, r.m.RemoveProject(ctx, q.ProjectID))
			case "head":
				w := v.review.Workflow
				w.Definition.Name = "New version"
				_, err = r.m.SaveWorkflow(ctx, w)
				check(t, err)
			case "workflow":
				v.key.WorkflowID = "another"
			case "digest":
				v.key.Digest = "wrong"
			case "generation":
				v.key.Generation++
			}
			const runID = "guarded"
			if err := r.m.db.SaveReviewedSnapshot(ctx, v.key, runID, v.frozen); err == nil {
				t.Fatal("insert accepted stale scope")
			}
			if _, err := r.m.db.LoadRunSnapshot(ctx, runID); !errors.Is(err, sql.ErrNoRows) {
				t.Fatal("snapshot created", err)
			}
			if _, err := r.m.db.StartRun(ctx, runID); !errors.Is(err, sql.ErrNoRows) {
				t.Fatal("stale snapshot could start", err)
			}
			if _, err := os.Stat(filepath.Join(v.frozen.Workspace, "marker")); !os.IsNotExist(err) {
				t.Fatal("unexpected dispatch")
			}
		})
	}
}

func TestProjectChangeAfterPrepareStart(t *testing.T) {
	ctx := t.Context()
	r, q := runFixture(t, markWorkflow, storage.Project{})
	other, err := r.m.SaveProject(ctx, storage.Project{Name: "Other", Root: t.TempDir()})
	check(t, err)
	v, err := r.plan(ctx, q)
	check(t, err)
	prepare := func(id string) func() (storage.RunSnapshot, error) {
		t.Helper()
		check(t, r.m.db.SaveReviewedSnapshot(ctx, v.key, id, v.frozen))
		claim, err := r.m.db.PrepareStart(ctx, id)
		check(t, err)
		return claim
	}
	// The selection does not decide the claim.
	claim := prepare("selection")
	check(t, r.m.SelectProject(ctx, other.ID))
	_, err = claim()
	check(t, err)

	claim = prepare("removed")
	check(t, r.m.RemoveProject(ctx, q.ProjectID))
	if _, err := claim(); !errors.Is(err, storage.ErrStale) {
		t.Fatal("project removed after scan", err)
	}
	if _, err := r.m.db.LoadCheckpoint(ctx, "removed"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("stale claim created run", err)
	}
}

func TestDispatchLeaseAndSelection(t *testing.T) {
	for _, mode := range []string{"switch project", "replace directory", "missing check"} {
		t.Run(mode, func(t *testing.T) {
			ctx := t.Context()
			root := filepath.Join(t.TempDir(), "root")
			check(t, os.Mkdir(root, 0700))
			source := markWorkflow + "  - id: second\n    type: command\n    executable: /usr/bin/touch\n    args: [second]\n"
			r, q := runFixture(t, source, storage.Project{Root: root})
			other, err := r.m.SaveProject(ctx, storage.Project{Name: "Other", Root: t.TempDir()})
			check(t, err)
			v, err := r.plan(ctx, q)
			check(t, err)
			const id = "dispatch"
			lease, err := workspace.Acquire(root, id, v.review.Workflow.Definition.Steps, nil)
			check(t, err)
			defer func() { check(t, lease.Release(true)) }()
			check(t, r.m.db.SaveReviewedSnapshot(ctx, v.key, id, v.frozen))
			s := engine.Scheduler{Snapshots: r.m.db, Artifacts: r.store, ReviewedExecutable: v.reviewedExecutable}
			checks := 0
			if mode != "missing check" {
				s.RevalidateWorkspace = func(ctx context.Context, runID, path string) error {
					checks++
					if runID != id || path != lease.Path() {
						t.Fatal("wrong lease scope")
					}
					if checks == 1 && mode == "switch project" {
						check(t, r.m.SelectProject(ctx, other.ID))
					}
					if checks == 2 && mode == "replace directory" {
						check(t, os.Rename(root, root+".old"))
						check(t, os.Mkdir(root, 0700))
					}
					return lease.Check()
				}
			}
			_, runErr := s.Run(ctx, id)
			cp, err := r.m.db.LoadCheckpoint(ctx, id)
			check(t, err)
			if mode == "switch project" {
				check(t, runErr)
				if checks != 2 || cp.Status != storage.Completed {
					t.Fatal("selection affected ongoing run")
				}
				_, err = os.Stat(filepath.Join(root, "second"))
				check(t, err)
				return
			}
			if !errors.Is(runErr, workspace.ErrUnverified) || cp.Status != storage.Failed || len(cp.Steps[1].Attempts) != 0 {
				t.Fatal("lost lease allowed dispatch", runErr)
			}
			if mode == "missing check" && len(cp.Steps[0].Attempts) != 0 || mode == "replace directory" && (checks != 2 || cp.Steps[0].Status != storage.Completed) {
				t.Fatal("unexpected first dispatch")
			}
			if _, err := os.Stat(filepath.Join(root, "second")); !os.IsNotExist(err) {
				t.Fatal("unexpected command")
			}
		})
	}
}

func TestReviewedExecutableAtDispatch(t *testing.T) {
	for _, mode := range []string{"absolute", "agent", "shadow"} {
		t.Run(mode, func(t *testing.T) {
			ctx := t.Context()
			root, bin, earlier := t.TempDir(), t.TempDir(), t.TempDir()
			t.Setenv("PATH", earlier+":"+bin+":/usr/bin:/bin")
			name := "fixture"
			if mode == "agent" {
				name = "claude"
			}
			original := filepath.Join(bin, name)
			replacement := filepath.Join(bin, "replacement")
			check(t, os.Symlink("/usr/bin/true", original))
			check(t, os.Symlink("/usr/bin/touch", replacement))
			target, executable := original, original
			if mode == "shadow" {
				target, executable = filepath.Join(earlier, name), name
			}
			source := strings.Split(markWorkflow, "executable:")[0] + "executable: /bin/mv\n    args: ['" + replacement + "', '" + target + "']\n  - id: next\n"
			if mode == "agent" {
				source += "    type: agent\n    agent: claude\n    prompt: synthetic\n"
			} else {
				source += "    type: command\n    executable: '" + executable + "'\n    args: [marker]\n"
			}
			r, q := runFixture(t, source, storage.Project{Root: root})
			p, err := r.PreviewRun(ctx, q)
			check(t, err)
			if p.Steps[1].Executable != original {
				t.Fatal("unexpected preview")
			}
			result, err := r.StartRun(ctx, p.Token)
			check(t, err)
			cp := waitCheckpointSettled(t, ctx, r, result.ID)
			if cp.Steps[0].Status != storage.Completed {
				t.Fatal("replacement step failed")
			}
			if mode == "shadow" {
				if cp.Status != storage.Completed {
					t.Fatal("reviewed path was still valid")
				}
			} else if cp.Status != storage.Failed || len(cp.Steps[1].Attempts) != 0 {
				t.Fatal("replaced binary reached dispatch")
			}
			if _, err := os.Stat(filepath.Join(root, "marker")); !os.IsNotExist(err) {
				t.Fatal("replacement executed")
			}
		})
	}
}

func TestFrozenTimeout(t *testing.T) {
	for _, tc := range []struct {
		name, explicit, seconds string
		defaultSeconds          int
		want                    storage.Status
	}{
		{"default", "", "4", 1, storage.Failed},
		{"override", "5s", "1.2", 1, storage.Completed},
		{"zero", "", "0.05", 0, storage.Completed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			source := strings.Split(markWorkflow, "executable:")[0] + "executable: /bin/sleep\n    args: ['" + tc.seconds + "']\n"
			if tc.explicit != "" {
				source += "    timeout: " + tc.explicit + "\n"
			}
			r, q := runFixture(t, source, storage.Project{})
			prefs, err := r.m.Settings(ctx)
			check(t, err)
			prefs.TimeoutSeconds = tc.defaultSeconds
			check(t, r.m.SaveSettings(ctx, prefs))
			review, err := r.m.ReviewWorkflow(ctx, q.ProjectID, q.WorkflowID)
			check(t, err)
			q.Digest = review.Digest
			check(t, r.m.ConfirmWorkflow(ctx, q.ProjectID, q.WorkflowID, q.VersionID, q.Digest))
			p, err := r.PreviewRun(ctx, q)
			check(t, err)
			result, err := r.StartRun(ctx, p.Token)
			check(t, err)
			cp := waitCheckpointSettled(t, ctx, r, result.ID)
			snap, err := r.m.db.LoadRunSnapshot(ctx, result.ID)
			check(t, err)
			if snap.Frozen.DefaultTimeout != time.Duration(tc.defaultSeconds)*time.Second || cp.Status != tc.want || len(cp.Steps[0].Attempts) != 1 {
				t.Fatal("timeout mismatch", cp.Status)
			}
			if tc.want == storage.Failed && cp.Steps[0].Attempts[0].Reason != "timeout" {
				t.Fatal("wrong failure")
			}
		})
	}
}

func TestTimeoutOverflow(t *testing.T) {
	ctx := t.Context()
	r, q := runFixture(t, markWorkflow, storage.Project{})
	prefs, err := r.m.Settings(ctx)
	check(t, err)
	prefs.TimeoutSeconds = math.MaxInt64 / int(time.Second)
	check(t, r.m.SaveSettings(ctx, prefs))
	prefs.TimeoutSeconds++
	if err := r.m.SaveSettings(ctx, prefs); !errors.Is(err, errInvalid) {
		t.Fatal("overflow accepted by settings")
	}
	check(t, r.m.db.SetPreferences(ctx, prefs))
	if _, err := r.m.ReviewWorkflow(ctx, q.ProjectID, q.WorkflowID); !errors.Is(err, errInvalid) {
		t.Fatal("overflow accepted during freeze")
	}
}

func TestPendingAndFileScope(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	bin := t.TempDir()
	for _, name := range []string{"claude", "codex", "git", "go"} {
		check(t, os.Symlink("/usr/bin/true", filepath.Join(bin, name)))
	}
	t.Setenv("PATH", bin)
	check(t, os.WriteFile(filepath.Join(root, "prompt.md"), []byte("Read {{ inputs.task }}"), 0600))
	source := strings.Replace(sample(t), "    prompt: |\n      Inspect the project and propose a testable plan for this task.\n      Do not change files. Return the plan in Markdown.\n      {{ inputs.task }}", "    prompt_file: prompt.md", 1)
	r, q := runFixture(t, source, storage.Project{Root: root})
	r.confirm = func(context.Context, Review, RunPreview, bool) bool { return false }
	if p, err := r.PreviewRun(ctx, q); err == nil || len(p.Steps) > 0 {
		t.Fatal("revealed file without native confirmation")
	}
	r.confirm = func(context.Context, Review, RunPreview, bool) bool { return true }
	p, err := r.PreviewRun(ctx, q)
	check(t, err)
	if p.Steps[0].Prompt != "Read marker" || len(p.Steps[1].Pending) != 1 || !strings.Contains(p.Steps[1].Prompt, "[Pending output plan.plan]") {
		t.Fatal("incorrect preview")
	}
	check(t, os.WriteFile(filepath.Join(root, "prompt.md"), []byte("changed"), 0600))
	if _, err = r.StartRun(ctx, p.Token); err == nil {
		t.Fatal("changed prompt launched")
	}
}

func TestStartRunAsyncDispatchSurvivesRequestCancel(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	root := t.TempDir()
	startedFile := filepath.Join(root, "started.txt")
	t.Setenv("VELA_M66_STARTED", startedFile)
	source := `version: 1
name: AsyncStart
inputs:
  task: {type: string, required: true}
steps:
  - id: slow
    type: command
    executable: /bin/sh
    args: ["-c", "echo started > \"$VELA_M66_STARTED\"; sleep 5"]
`
	r, q := runFixture(t, source, storage.Project{Root: root})
	p, err := r.PreviewRun(ctx, q)
	check(t, err)

	reqCtx, cancelReq := context.WithCancel(ctx)
	start := time.Now()
	result, err := r.StartRun(reqCtx, p.Token)
	cancelReq()
	check(t, err)
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("StartRun blocked waiting for slow command (%v)", elapsed)
	}
	if result.ID == "" || result.Status != "running" {
		t.Fatalf("expected immediate running result, got %+v", result)
	}

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if _, statErr := os.Stat(startedFile); statErr == nil {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if _, statErr := os.Stat(startedFile); statErr != nil {
		t.Fatalf("slow command did not stay running after request context cancel: %v", statErr)
	}

	check(t, r.CancelRun(ctx, p.Token))
	cp := waitCheckpointSettled(t, ctx, r, result.ID)
	if cp.Status != storage.Cancelled {
		t.Fatalf("expected cancelled after CancelRun, got %s", cp.Status)
	}
}

func TestStartRunUnbornGitRepoAndUnverifiedReason(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	root := t.TempDir()
	cmd := exec.Command("git", "init")
	cmd.Dir = root
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git init failed: %v: %s", err, out)
	}

	r, q := runFixture(t, markWorkflow, storage.Project{Root: root})
	p, err := r.PreviewRun(ctx, q)
	check(t, err)
	result, err := r.StartRun(ctx, p.Token)
	check(t, err)
	if result.Status != "running" {
		t.Fatalf("expected running result in unborn git repo, got %+v", result)
	}
	cp := waitCheckpointSettled(t, ctx, r, result.ID)
	if cp.Status != storage.Completed {
		t.Fatalf("expected completed run in unborn git repo, got %s", cp.Status)
	}

	// Corrupt .git/HEAD: StartRun must fail closed with a fixed safe reason and no path leakage.
	check(t, os.WriteFile(filepath.Join(root, ".git", "HEAD"), []byte("not-a-ref\n"), 0600))
	p2, err := r.PreviewRun(ctx, q)
	check(t, err)
	_, err = r.StartRun(ctx, p2.Token)
	if !errors.Is(err, workspace.ErrUnverified) {
		t.Fatalf("expected ErrUnverified for corrupt git repo, got %v", err)
	}
	if err.Error() != "Workspace state could not be verified. Check the folder and Git repository." {
		t.Fatalf("unexpected safe reason: %q", err.Error())
	}
	if strings.Contains(err.Error(), root) {
		t.Fatalf("error leaked workspace path: %q", err.Error())
	}
}

func TestConfirmDialogCopyPerAction(t *testing.T) {
	cases := []struct {
		action ConfirmAction
		start  bool
		title  string
		button string
	}{
		{ConfirmAction{Kind: "start"}, false, "Show reviewed files?", "Show preview"},
		{ConfirmAction{Kind: "start"}, true, "Start this workflow?", "Start"},
		{ConfirmAction{Kind: "approve", StepID: "approve"}, true, "Approve and continue workflow?", "Approve and continue"},
		{ConfirmAction{Kind: "rerun", StepID: "test"}, true, "Rerun from step test?", "Rerun"},
		{ConfirmAction{Kind: "rerun"}, true, "Rerun this workflow?", "Rerun"},
		{ConfirmAction{Kind: "retry", StepID: "build"}, true, "Retry step build?", "Retry"},
		{ConfirmAction{Kind: "resume"}, true, "Resume this workflow?", "Resume"},
		{ConfirmAction{Kind: "run_again"}, true, "Run this workflow again?", "Run again"},
	}
	for _, tc := range cases {
		title, button := ConfirmDialogCopy(tc.action, tc.start)
		if title != tc.title || button != tc.button {
			t.Fatalf("ConfirmDialogCopy(%+v, %v) = (%q, %q), want (%q, %q)", tc.action, tc.start, title, button, tc.title, tc.button)
		}
	}
}
