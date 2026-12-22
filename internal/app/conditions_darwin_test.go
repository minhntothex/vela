package app

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/minhntothex/vela/internal/engine"
	"github.com/minhntothex/vela/internal/executor"
	"github.com/minhntothex/vela/internal/storage"
	"github.com/minhntothex/vela/internal/workflow"
)

const toleranceWorkflow = `version: 1
name: Tolerance
inputs:
  task: {type: string, required: true}
  ticket: {type: string}
steps:
  - id: intake
    type: command
    executable: missing-executable-vela-demo
    args: ["{{ inputs.ticket }}"]
    when: [{ref: inputs.ticket, test: present}]
    outputs:
      out: {source: stdout, filename: intake.txt}
  - id: ask
    type: agent
    agent: claude
    profile: nobody
    prompt: "{{ inputs.ticket }}"
    when: [{ref: inputs.ticket, test: present}]
  - id: chained
    type: command
    executable: missing-executable-vela-demo
    when: [{ref: steps.intake.outputs.out.content, test: present}]
  - id: unresolved
    type: command
    executable: /usr/bin/touch
    args: ["{{ inputs.ticket }}"]
    when: [{ref: inputs.ticket, test: present}]
  - id: mark
    type: command
    executable: /usr/bin/touch
    args: ["{{ inputs.task }}"]
`

func conditionByStep(conditions []StepCondition) map[string]string {
	out := make(map[string]string, len(conditions))
	for _, c := range conditions {
		out[c.StepID] = c.Outcome
	}
	return out
}

func startPreviewed(t *testing.T, ctx context.Context, r *Runs, q RunRequest) (RunResult, storage.Checkpoint) {
	t.Helper()
	preview, err := r.PreviewRun(ctx, q)
	check(t, err)
	res, err := r.StartRun(ctx, preview.Token)
	check(t, err)
	return res, waitCheckpointSettled(t, ctx, r, res.ID)
}

// A certainly skipped step may be unusable. It keeps a row without an
// executable, so it can never be dispatched.
func TestConditionPreviewToleratesSkippedSteps(t *testing.T) {
	ctx := t.Context()
	r, q := runFixture(t, toleranceWorkflow, storage.Project{})
	preview, err := r.PreviewRun(ctx, q)
	check(t, err)
	want := map[string]string{"intake": "skip", "ask": "skip", "chained": "skip", "unresolved": "skip"}
	if got := conditionByStep(preview.Conditions); !reflect.DeepEqual(got, want) {
		t.Fatal(got)
	}
	plan := r.pending.plan
	for i, id := range []string{"intake", "ask", "chained", "unresolved"} {
		row := preview.Steps[i]
		if row.ID != id || row.Executable != "" || row.Prompt != "" || len(row.Args) != 0 || row.Policy != policySkippedUnverified {
			t.Fatalf("row %s: %+v", id, row)
		}
		if _, err := plan.reviewedExecutable(id); !errors.Is(err, errPolicy) {
			t.Fatalf("dispatch of %s: %v", id, err)
		}
	}
	res, err := r.StartRun(ctx, preview.Token)
	check(t, err)
	c := waitCheckpointSettled(t, ctx, r, res.ID)
	if c.Status != storage.Completed || c.Steps[0].Status != storage.Skipped || c.Steps[4].Status != storage.Completed {
		t.Fatalf("%+v", c)
	}
	// The same steps are strict once their conditions hold.
	q.Inputs = map[string]string{"task": "marker", "ticket": "T-1"}
	if _, err := r.PreviewRun(ctx, q); err == nil || !strings.Contains(err.Error(), "Executable missing") {
		t.Fatal(err)
	}
}

// A value only a command can supply is never certain, so the step stays strict.
func TestConditionPreviewStaysStrictForOutputs(t *testing.T) {
	ctx := t.Context()
	for _, test := range []string{"present", "absent"} {
		r, q := runFixture(t, `version: 1
name: Strict
inputs:
  task: {type: string, required: true}
steps:
  - id: made
    type: command
    executable: /usr/bin/printf
    args: ["x"]
    outputs:
      out: {source: stdout, filename: made.txt}
  - id: next
    type: command
    executable: missing-executable-vela-demo
    when: [{ref: steps.made.outputs.out.content, test: `+test+`}]
`, storage.Project{})
		if _, err := r.PreviewRun(ctx, q); err == nil || !strings.Contains(err.Error(), "Executable missing") {
			t.Fatal(test, err)
		}
	}
}

func readerProfile(t *testing.T, ctx context.Context, r *Runs, q *RunRequest) {
	t.Helper()
	_, err := r.m.SaveProfile(ctx, storage.Profile{Name: "reader", Agent: "claude", Executable: "/usr/bin/true"})
	check(t, err)
	review, err := r.m.ReviewWorkflow(ctx, q.ProjectID, q.WorkflowID)
	check(t, err)
	q.Digest = review.Digest
	check(t, r.m.ConfirmWorkflow(ctx, q.ProjectID, q.WorkflowID, q.VersionID, q.Digest))
}

func TestConditionBlankPromptAdvisory(t *testing.T) {
	ctx := t.Context()
	source := `version: 1
name: Blank
inputs:
  task: {type: string, required: true}
  flag: {type: string}
steps:
  - id: producer
    type: command
    executable: /usr/bin/printf
    args: ["text"]
    when: [{ref: inputs.flag, test: present}]
    outputs:
      out: {source: stdout, filename: out.txt}
  - id: use
    type: agent
    agent: claude
    profile: reader
    prompt: "{{ steps.producer.outputs.out.content }}"
`
	r, q := runFixture(t, source, storage.Project{})
	readerProfile(t, ctx, r, &q)

	// The producer will run: nothing to advise.
	q.Inputs = map[string]string{"task": "marker", "flag": "yes"}
	preview, err := r.PreviewRun(ctx, q)
	check(t, err)
	if preview.Steps[1].Advisory != "" {
		t.Fatal(preview.Steps[1])
	}

	// The producer is certainly skipped: advise, keep the reviewed executable,
	// and fail the step safely at run time.
	q.Inputs = map[string]string{"task": "marker"}
	preview, err = r.PreviewRun(ctx, q)
	check(t, err)
	row := preview.Steps[1]
	if row.Advisory != advisoryEmptyPrompt || row.Prompt != "" || row.Executable != "/usr/bin/true" || len(row.Pending) != 0 {
		t.Fatalf("%+v", row)
	}
	// The run starts, then the step fails. No failure reason is stored; the safe
	// message comes from the resolved inputs below.
	res, err := r.StartRun(ctx, preview.Token)
	check(t, err)
	waitCheckpointSettled(t, ctx, r, res.ID)
	runs, err := r.m.db.ListRuns(ctx, storage.HistoryFilter{})
	check(t, err)
	if len(runs.Items) != 1 {
		t.Fatal(runs)
	}
	execs := NewExecutions(r.m, r.store, nil)
	t.Cleanup(func() { ShutdownExecutions(execs) })
	detail, err := execs.GetRunSnapshot(ctx, runs.Items[0].RunID)
	check(t, err)
	if detail.Status != storage.Failed || detail.Steps[0].Status != storage.Skipped || detail.Steps[1].Status != storage.Failed {
		t.Fatalf("%+v", detail)
	}
	producer, err := execs.GetResolvedStepInputs(ctx, detail.RunID, "producer")
	check(t, err)
	if !producer.SkippedByCondition || len(producer.Pending) != 0 || len(producer.Args) != 0 {
		t.Fatalf("%+v", producer)
	}
	use, err := execs.GetResolvedStepInputs(ctx, detail.RunID, "use")
	check(t, err)
	if use.SkippedByCondition || len(use.Pending) != 0 || use.Note != "The resolved prompt is blank. Add text or fill in its inputs." {
		t.Fatalf("%+v", use)
	}

}

func TestConditionMaySkipAdvisory(t *testing.T) {
	ctx := t.Context()
	r, q := runFixture(t, `version: 1
name: May
inputs:
  task: {type: string, required: true}
steps:
  - id: first
    type: command
    executable: /usr/bin/printf
    args: ["x"]
    outputs:
      out: {source: stdout, filename: first.txt}
  - id: producer
    type: command
    executable: /usr/bin/printf
    args: ["text"]
    when: [{ref: steps.first.outputs.out.content, test: present}]
    outputs:
      out: {source: stdout, filename: out.txt}
  - id: use
    type: agent
    agent: claude
    profile: reader
    prompt: "{{ steps.producer.outputs.out.content }}"
`, storage.Project{})
	readerProfile(t, ctx, r, &q)
	preview, err := r.PreviewRun(ctx, q)
	check(t, err)
	if row := preview.Steps[2]; row.Advisory != advisoryEmptyPrompt || !strings.Contains(row.Prompt, "[Pending output producer.out]") {
		t.Fatalf("%+v", row)
	}

	// A prompt that is blank whatever the producer does still blocks.
	r, q = runFixture(t, `version: 1
name: AlwaysBlank
inputs:
  task: {type: string, required: true}
  flag: {type: string}
steps:
  - id: use
    type: agent
    agent: claude
    profile: reader
    prompt: "{{ inputs.flag }}"
`, storage.Project{})
	readerProfile(t, ctx, r, &q)
	q.Inputs = map[string]string{"task": "marker", "flag": " "}
	if _, err := r.PreviewRun(ctx, q); err == nil || !strings.Contains(err.Error(), "prompt is blank") {
		t.Fatal(err)
	}
}

const bypassWorkflow = `version: 1
name: Bypass
inputs:
  task: {type: string, required: true}
  risk: {type: string}
steps:
  - id: scan
    type: command
    executable: /bin/sh
    args: ["-c", "test -f \"$VELA_TEST_SCAN_OK\" && printf clean"]
    outputs:
      out: {source: stdout, filename: scan.txt, required: true}
  - id: approve_first
    type: approval
    action: review
    target: mid
  - id: mid
    type: command
    executable: /usr/bin/true
  - id: approve_input
    type: approval
    action: review
    target: ship
    when: [{ref: inputs.risk, test: present}]
  - id: approve_scan
    type: approval
    action: review
    target: ship
    when: [{ref: steps.scan.outputs.out.content, test: not_equals, value: clean}]
  - id: ship
    type: command
    executable: /usr/bin/true
`

// Every confirmation that can continue a run names the possible bypasses.
func TestConditionBypassNoticeOnEveryConfirmation(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	flag := filepath.Join(t.TempDir(), "ok") // outside the workspace, so retry stays valid
	t.Setenv("VELA_TEST_SCAN_OK", flag)
	r, q := runFixture(t, bypassWorkflow, storage.Project{})
	warnings := map[string]string{}
	r.confirm = func(c context.Context, _ Review, preview RunPreview, start bool) bool {
		if start {
			warnings[ConfirmActionFromContext(c).Kind] = preview.Warning
		}
		return true
	}
	execs := NewExecutions(r.m, r.store, nil)
	t.Cleanup(func() { ShutdownExecutions(execs) })

	preview, err := r.PreviewRun(ctx, q)
	check(t, err)
	tests := []ConditionTest{{"inputs.risk", "present"}}
	want := []ApprovalBypass{
		{GateID: "approve_input", TargetID: "ship", Certain: true, Tests: tests},
		{GateID: "approve_scan", TargetID: "ship", Tests: []ConditionTest{{"steps.scan.outputs.out.content", "not_equals"}}},
	}
	if !reflect.DeepEqual(preview.Bypasses, want) {
		t.Fatalf("%+v", preview.Bypasses)
	}
	// The compared value also appears in the reviewed command, so look only at
	// what conditions add.
	data, err := json.Marshal([]any{preview.Conditions, preview.Bypasses})
	check(t, err)
	if strings.Contains(string(data), "clean") {
		t.Fatal(string(data))
	}

	// Start: the scan fails until the marker exists.
	start, err := r.StartRun(ctx, preview.Token)
	check(t, err)
	c := waitCheckpointSettled(t, ctx, r, start.ID)
	if c.Status != storage.Failed {
		t.Fatalf("%+v", c)
	}
	control := func(runID, action string) ControlPreview {
		t.Helper()
		out, err := r.PreviewControl(ctx, ControlPreviewRequest{RunID: runID, Action: action})
		check(t, err)
		if !out.Allowed {
			t.Fatal(action, out.Reason)
		}
		return out
	}
	retry := control(start.ID, "retry")
	if !reflect.DeepEqual(retry.SkippedByCondition, []string{"approve_input"}) ||
		!reflect.DeepEqual(retry.MayBeSkipped, []string{"approve_scan"}) ||
		slices.Contains(retry.StepsToRun, "approve_input") || !reflect.DeepEqual(retry.Bypasses, want) {
		t.Fatalf("%+v", retry)
	}
	check(t, os.WriteFile(flag, nil, 0600))
	_, err = r.RetryStep(ctx, StepControlRequest{RunID: start.ID, StepID: "scan", Sequence: c.LastSequence})
	check(t, err)
	c = waitCheckpointSettled(t, ctx, r, start.ID)
	if c.Status != storage.AwaitingApproval {
		t.Fatalf("%+v", c)
	}

	// Approve.
	detail, err := execs.GetRunSnapshot(ctx, start.ID)
	check(t, err)
	_, err = r.DecideApproval(ctx, ApprovalDecisionRequest{
		RunID: start.ID, StepID: "approve_first", ApprovalID: detail.PendingApproval.ID,
		EvidenceVersion: detail.PendingApproval.EvidenceVersion, Decision: storage.Approved,
	})
	check(t, err)
	if c = waitCheckpointSettled(t, ctx, r, start.ID); c.Status != storage.Completed {
		t.Fatalf("%+v", c)
	}

	// Run again.
	again := control(start.ID, "run_again")
	if !reflect.DeepEqual(again.SkippedByCondition, []string{"approve_input"}) {
		t.Fatalf("%+v", again)
	}
	fresh, err := r.RunAgain(ctx, start.ID)
	check(t, err)
	waitCheckpointSettled(t, ctx, r, fresh.ID)

	// Rerun, then resume from the approved boundary.
	c, err = r.m.db.LoadCheckpoint(ctx, fresh.ID)
	check(t, err)
	if c.Status != storage.AwaitingApproval {
		t.Fatalf("%+v", c)
	}
	err = r.CancelActiveRun(ctx, fresh.ID)
	check(t, err)
	c = waitCheckpointSettled(t, ctx, r, fresh.ID)
	rerun := control(fresh.ID, "rerun")
	if len(rerun.Bypasses) != 2 || slices.Contains(rerun.StepsToRun, "approve_input") ||
		slices.Contains(rerun.InvalidatedSteps, "approve_input") || slices.Contains(rerun.ReusedSteps, "approve_input") {
		t.Fatalf("%+v", rerun)
	}
	child, err := r.RerunFromStep(ctx, LinkedRerunRequest{ParentRunID: fresh.ID, StepID: "scan", Sequence: c.LastSequence})
	check(t, err)
	if c = waitCheckpointSettled(t, ctx, r, child.ID); c.Status != storage.AwaitingApproval {
		t.Fatalf("%+v", c)
	}
	gate, err := r.m.db.LatestGate(ctx, child.ID, "approve_first")
	check(t, err)
	check(t, engine.Decisions{Store: r.m.db, Artifacts: r.store}.DecideGate(ctx, gate, storage.Approved, ""))
	boundary := control(child.ID, "resume")
	if !reflect.DeepEqual(boundary.SkippedByCondition, []string{"approve_input"}) || len(boundary.Bypasses) != 2 {
		t.Fatalf("%+v", boundary)
	}
	_, err = r.ResumeRun(ctx, child.ID)
	check(t, err)
	if c = waitCheckpointSettled(t, ctx, r, child.ID); c.Status != storage.Completed {
		t.Fatalf("%+v", c)
	}

	notice := "NOTICE. Conditions can bypass approval.\n" +
		"Approval approve_input will be bypassed for step ship\n" +
		"Approval approve_scan may be bypassed for step ship"
	for _, kind := range []string{"start", "retry", "approve", "run_again", "rerun", "resume"} {
		if warnings[kind] != notice {
			t.Errorf("%s warning %q", kind, warnings[kind])
		}
	}

	// A survivor warning is added to the notice, not written over it.
	plan, err := r.plan(ctx, q)
	check(t, err)
	const crashed = "crashed-run"
	check(t, r.m.db.SaveReviewedSnapshot(ctx, plan.key, crashed, plan.frozen))
	_, err = r.m.db.StartRun(ctx, crashed)
	check(t, err)
	check(t, r.m.db.BeginAttempt(ctx, executor.AttemptKey{RunID: crashed, StepID: "scan", AttemptID: "lost"}))
	_, err = RecoverAbandonedRuns(ctx, r)
	check(t, err)
	startPreviewed(t, ctx, r, q)
	if warnings["start"] != notice+"\n"+survivorWarning {
		t.Fatalf("combined warning %q", warnings["start"])
	}
}

// Notices are part of the reviewed plan.
func TestConditionNoticesBindStartToken(t *testing.T) {
	ctx := t.Context()
	r, q := runFixture(t, bypassWorkflow, storage.Project{})
	a, err := r.plan(ctx, q)
	check(t, err)
	b, err := r.plan(ctx, q)
	check(t, err)
	if !samePlan(a, b) {
		t.Fatal("unstable plan")
	}
	preview, err := r.PreviewRun(ctx, q)
	check(t, err)
	// Same digest and rows, different notices.
	r.pending.request.Inputs = map[string]string{"task": "marker", "risk": "high"}
	changed, err := r.plan(ctx, r.pending.request)
	check(t, err)
	if samePlan(a, changed) || changed.key != a.key || !reflect.DeepEqual(changed.preview.Steps, a.preview.Steps) {
		t.Fatal("notice change not isolated")
	}
	if _, err := r.StartRun(ctx, preview.Token); !errors.Is(err, errStart) {
		t.Fatal("stale notices accepted", err)
	}
}

// Changing only a condition changes the review digest.
func TestConditionChangeChangesDigest(t *testing.T) {
	ctx := t.Context()
	r, q := runFixture(t, bypassWorkflow, storage.Project{})
	before, err := r.m.prepare(ctx, q.ProjectID, q.WorkflowID, q.Inputs, false)
	check(t, err)
	w := before.review.Workflow
	w.Definition.Steps = slices.Clone(w.Definition.Steps)
	w.Definition.Steps[3].When = []workflow.Condition{{Ref: "inputs.risk", Test: "absent"}}
	digest := func(v any) string {
		data, err := json.Marshal(v)
		check(t, err)
		return string(data)
	}
	// The digest hashes the whole workflow record, so identical identities with
	// another condition still differ.
	if digest(before.review.Workflow) == digest(w) {
		t.Fatal("condition is not digested")
	}
	_, err = r.m.SaveWorkflow(ctx, w)
	check(t, err)
	after, err := r.m.ReviewWorkflow(ctx, q.ProjectID, q.WorkflowID)
	check(t, err)
	if after.Digest == before.review.Digest || after.Trusted {
		t.Fatal("review kept after a condition change")
	}
	if _, err := r.PreviewRun(ctx, q); !errors.Is(err, ErrReviewRequired) {
		t.Fatal(err)
	}
}

func TestConditionControlReasons(t *testing.T) {
	ctx := t.Context()
	source := `version: 1
name: Reasons
inputs:
  task: {type: string, required: true}
steps:
  - id: made
    type: command
    executable: /usr/bin/false
    outputs:
      out: {source: stdout, filename: made.txt}
  - id: next
    type: command
    executable: /usr/bin/true
    when: [{ref: steps.made.outputs.out.content, test: present}]
`
	r, q := runFixture(t, source, storage.Project{})
	res, _ := startPreviewed(t, ctx, r, q)
	skip, err := r.PreviewControl(ctx, ControlPreviewRequest{RunID: res.ID, Action: "skip"})
	check(t, err)
	if err := r.SkipStep(ctx, StepControlRequest{RunID: res.ID, StepID: "made", Sequence: skip.Sequence}); err == nil || err.Error() != reasonConditionReader {
		t.Fatal(err)
	}
	if skip.Allowed || skip.Reason != reasonConditionReader {
		t.Fatalf("%+v", skip)
	}

	r, q = runFixture(t, `version: 1
name: Exempt
inputs:
  task: {type: string, required: true}
  risk: {type: string}
steps:
  - id: approve
    type: approval
    action: review
    target: ship
    when: [{ref: inputs.risk, test: present}]
  - id: ship
    type: command
    executable: /usr/bin/false
`, storage.Project{})
	res, _ = startPreviewed(t, ctx, r, q)
	retry, err := r.PreviewControl(ctx, ControlPreviewRequest{RunID: res.ID, Action: "retry"})
	check(t, err)
	if _, err := r.RetryStep(ctx, StepControlRequest{RunID: res.ID, StepID: "ship", Sequence: retry.Sequence}); err == nil || err.Error() != reasonExemptRetry {
		t.Fatal(err)
	}
	if retry.Allowed || retry.Reason != reasonExemptRetry {
		t.Fatalf("%+v", retry)
	}
}

// Compared values never reach a preview, even when one looks like a credential.
func TestConditionLiteralStaysPrivate(t *testing.T) {
	ctx := t.Context()
	const literal = "opaque-private-marker"
	r, q := runFixture(t, bypassWorkflow, storage.Project{})

	review, err := r.m.ReviewWorkflow(ctx, q.ProjectID, q.WorkflowID)
	check(t, err)
	def := review.Workflow.Definition
	def.Steps = slices.Clone(def.Steps)
	value := "token=" + literal
	def.Steps[3].When = []workflow.Condition{{Ref: "inputs.risk", Test: "equals", Value: &value}}
	if err := r.m.ValidateWorkflow(def); err == nil {
		t.Fatal("saved a credential-like literal")
	}
	// An accepted literal appears nowhere in the preview.
	value = "opaque-later-secret"
	w, err := r.m.SaveWorkflow(ctx, Workflow{q.WorkflowID, q.VersionID, def})
	check(t, err)
	q.VersionID = w.VersionID
	review, err = r.m.ReviewWorkflow(ctx, q.ProjectID, q.WorkflowID)
	check(t, err)
	q.Digest = review.Digest
	check(t, r.m.ConfirmWorkflow(ctx, q.ProjectID, q.WorkflowID, q.VersionID, q.Digest))
	l, err := r.plan(ctx, q)
	check(t, err)
	data, err := json.Marshal(l.preview)
	check(t, err)
	if strings.Contains(string(data), value) || strings.Contains(l.preview.Warning, value) {
		t.Fatal("literal exposed")
	}
	// Once the literal is a known secret, the existing filter refuses the whole
	// saved workflow, without repeating it.
	r.m.secrets = append(r.m.secrets, value)
	if _, err := r.PreviewRun(ctx, q); err == nil || strings.Contains(err.Error(), value) {
		t.Fatal("secret literal accepted or exposed", err)
	}
}
