package app

import (
	"context"
	"database/sql"
	"encoding/hex"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/minhntothex/vela/internal/storage"
	"github.com/minhntothex/vela/internal/workflow"
)

const loopSource = `version: 1
name: loop
steps:
  - id: check
    type: command
    executable: echo
    timeout: 1s
    outputs:
      verdict: {source: final_line, filename: verdict.txt, required: true, values: [PASS, CHANGES]}
loops:
  - id: rounds
    first: check
    last: check
    until: {output: verdict, equals: PASS}
    max_rounds: 2
`

func TestLoopRefusalOnReviewPreviewAndStart(t *testing.T) {
	ctx := t.Context()
	r, req := runFixture(t, markWorkflow, storage.Project{})
	preview, err := r.PreviewRun(ctx, req)
	check(t, err)
	w, err := r.m.GetWorkflow(ctx, req.WorkflowID)
	check(t, err)
	d, err := workflow.Parse(strings.NewReader(loopSource))
	check(t, err)
	check(t, r.m.db.SaveWorkflowVersion(ctx, storage.WorkflowVersion{ID: "legacy-loop", WorkflowID: "legacy", Definition: d}))
	if _, err := r.m.db.CreateRunSnapshot(ctx, "legacy-run", "legacy-loop", t.TempDir(), nil); !errors.Is(err, workflow.ErrLoopsUnavailable) {
		t.Fatalf("legacy snapshot: %v", err)
	}
	w.Definition = d
	w, err = r.m.SaveWorkflow(ctx, w)
	check(t, err)
	if _, err := r.m.ExportWorkflow(ctx, w.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := r.m.ImportWorkflow(ctx, loopSource); err != nil {
		t.Fatal(err)
	}
	if _, err := r.m.ReviewWorkflow(ctx, req.ProjectID, req.WorkflowID); err != nil {
		t.Fatalf("review: %v", err)
	}
	if _, err := r.PreviewRun(ctx, req); err == nil {
		t.Fatalf("preview: %v", err)
	}
	if _, err := PrepareSnapshot(ctx, r.m, "blocked", req.ProjectID, req.WorkflowID, nil); !errors.Is(err, ErrReviewRequired) {
		t.Fatalf("snapshot: %v", err)
	}
	if _, err := r.StartRun(ctx, preview.Token); err == nil {
		t.Fatal("stale preview started")
	}
}

// The literal comes from the release before loops, run on these same values.
// A change here drops every stored review of a workflow without loops.
func TestReviewDigestWithoutLoops(t *testing.T) {
	source := `version: 1
name: Fixed
inputs:
  task: {type: string, required: true}
steps:
  - id: plan
    type: agent
    agent: claude
    profile: Writer
    prompt: "Plan {{ inputs.task }}"
    timeout: 1m
    retry: {max_attempts: 2}
    outputs:
      plan: {source: final_response, filename: plan.md, required: true}
  - id: check
    type: command
    executable: echo
    args: ['{{ steps.plan.outputs.plan.content }}']
    accepted_exit_codes: [0, 1]
    when: [{ref: inputs.task, test: present}]
    outputs:
      out: {source: stdout, filename: out.txt}
  - {id: gate, type: approval, action: review, target: last}
  - {id: last, type: command, executable: echo}
`
	d, err := workflow.Parse(strings.NewReader(source))
	check(t, err)
	expanded, err := workflow.Expand(d)
	check(t, err)
	f, err := workflow.Freeze(expanded, t.TempDir(), workflow.NonsecretInputs{"task": "preview"})
	check(t, err)
	f.DefaultTimeout = time.Minute
	f.Context = map[string]workflow.ContextReference{"rules": {Path: "rules.md", SHA256: [32]byte{1}}}
	project := storage.Project{ID: "project", Name: "Fixed", Root: "/fixed", ContextFiles: map[string]string{"rules": "rules.md"}}
	digest, err := reviewDigest(7, project, Workflow{ID: "workflow", VersionID: "version", Definition: d}, "/fixed", 1, 2, f)
	check(t, err)
	if digest != "0d8fd396a294a3da9859617a41faf44ccf11252e1bd9203e01f91afa536f345b" {
		t.Fatalf("digest: %s", digest)
	}
}

func TestLoopLaunchRounds(t *testing.T) {
	source := `version: 1
name: test
inputs:
  task: {type: string}
steps:
  - id: a
    type: command
    executable: /bin/sh
    args: [-c, 'if [ -f flag ]; then echo PASS; else touch flag; echo CHANGES; fi']
    timeout: 5s
    outputs:
      verdict: {source: final_line, filename: verdict.txt, required: true, values: [PASS, CHANGES]}
  - id: b
    type: command
    executable: /usr/bin/touch
    args: [done]
loops:
  - id: l
    first: a
    last: a
    until: {output: verdict, equals: PASS}
    max_rounds: 3
`
	r, req := runFixture(t, source, storage.Project{})
	preview, err := r.PreviewRun(t.Context(), req)
	check(t, err)
	if len(preview.Steps) != 5 {
		t.Fatalf("rows: %+v", preview.Steps)
	}
	result, err := r.StartRun(t.Context(), preview.Token)
	check(t, err)
	c := waitCheckpointSettled(t, t.Context(), r, result.ID)
	if c.Status != storage.Completed || len(c.Steps[0].Attempts) != 1 || len(c.Steps[1].Attempts) != 1 || c.Steps[2].Status != storage.Skipped || len(c.Steps[4].Attempts) != 1 {
		t.Fatalf("checkpoint: %+v", c)
	}
}

func TestPausedBeforeLimitRecord(t *testing.T) {
	for _, tc := range []struct {
		name, script string
		reached      bool
	}{
		{"last round passed", "if [ -f flag ]; then echo YES; else touch flag; echo NO; fi", false},
		{"last round failed", "echo NO", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			source := `version: 1
name: test
inputs:
  task: {type: string}
steps:
  - id: a
    type: command
    executable: /bin/sh
    args: [-c, 'SCRIPT']
    timeout: 5s
    outputs:
      verdict: {source: final_line, filename: verdict.txt, required: true, values: [YES, NO]}
  - id: b
    type: command
    executable: /usr/bin/true
loops:
  - id: l
    first: a
    last: a
    until: {output: verdict, equals: YES}
    max_rounds: 2
`
			r, req := runFixture(t, strings.Replace(source, "SCRIPT", tc.script, 1), storage.Project{})
			r.m.db.SetEventHook(func(events []storage.RunEvent) {
				for _, e := range events {
					if e.Key.StepID == "a-r2" && e.Status == storage.Completed {
						if err := r.m.db.RequestControl(t.Context(), e.Key.RunID, storage.PauseRequested, true); err != nil {
							t.Error(err)
						}
					}
				}
			})
			result, c := startPreviewed(t, t.Context(), r, req)
			if c.Status != storage.Paused || c.LimitReached != tc.reached || c.Steps[c.NextStep].StepID != "l-limit" {
				t.Fatalf("checkpoint: %+v", c)
			}
			step := StepControlRequest{RunID: result.ID, StepID: "l-limit", Sequence: c.LastSequence}
			resume, err := r.PreviewControl(t.Context(), ControlPreviewRequest{RunID: result.ID, Action: "resume"})
			check(t, err)
			if resume.Allowed == tc.reached {
				t.Fatalf("resume preview: %+v", resume)
			}
			if !tc.reached && resume.Summary != "Resume to finish loop l without repeating completed earlier steps." {
				t.Fatalf("resume summary: %q", resume.Summary)
			}
			if tc.reached {
				if _, err := r.ResumeRun(t.Context(), result.ID); !errors.Is(err, errLimitReached) {
					t.Fatalf("resume: %v", err)
				}
				_, err = r.ContinuePastLimit(t.Context(), step)
			} else {
				skip, skipErr := r.PreviewControl(t.Context(), ControlPreviewRequest{RunID: result.ID, Action: "skip"})
				check(t, skipErr)
				if skip.Allowed || skip.Reason != staleReason {
					t.Fatalf("skip preview: %+v", skip)
				}
				if err := r.SkipStep(t.Context(), step); err == nil || err.Error() != staleReason {
					t.Fatalf("skip: %v", err)
				}
				if _, err := r.ContinuePastLimit(t.Context(), step); !errors.Is(err, errNotAtLimit) {
					t.Fatalf("continue: %v", err)
				}
				_, err = r.ResumeRun(t.Context(), result.ID)
			}
			check(t, err)
			if c = waitCheckpointSettled(t, t.Context(), r, result.ID); c.Status != storage.Completed {
				t.Fatalf("status: %s", c.Status)
			}
		})
	}
}

const (
	staleReason     = "Execution state changed; refresh before repeating this action."
	workspaceReason = "Workspace files or Git state changed since the checkpoint. Review the changes or start a fresh run."
)

func TestLimitControlAfterProjectRemoval(t *testing.T) {
	source := `version: 1
name: test
inputs:
  task: {type: string}
steps:
  - id: a
    type: command
    executable: /bin/echo
    args: [NO]
    timeout: 5s
    outputs:
      verdict: {source: final_line, filename: verdict.txt, required: true, values: [YES, NO]}
loops:
  - id: l
    first: a
    last: a
    until: {output: verdict, equals: YES}
    max_rounds: 2
`
	r, req := runFixture(t, source, storage.Project{})
	result, c := startPreviewed(t, t.Context(), r, req)
	if c.Status != storage.Paused || !c.LimitReached {
		t.Fatalf("checkpoint: %+v", c)
	}
	check(t, r.m.RemoveProject(t.Context(), req.ProjectID))
	r.confirm = func(context.Context, Review, RunPreview, bool) bool {
		t.Error("removed project was confirmed")
		return false
	}
	step := StepControlRequest{RunID: result.ID, StepID: "l-limit", Sequence: c.LastSequence}
	p, err := r.PreviewControl(t.Context(), ControlPreviewRequest{RunID: step.RunID, StepID: step.StepID, Action: "continue_limit"})
	check(t, err)
	if p.Allowed || p.Reason != ErrProjectRemoved.Error() {
		t.Fatalf("preview: %+v", p)
	}
	if _, err := r.ContinuePastLimit(t.Context(), step); !errors.Is(err, ErrProjectRemoved) {
		t.Fatal(err)
	}
}

func TestLimitControl(t *testing.T) {
	source := `version: 1
name: test
inputs:
  task: {type: string}
steps:
  - id: a
    type: command
    executable: /bin/echo
    args: [NO]
    timeout: 5s
    outputs:
      verdict: {source: final_line, filename: verdict.txt, required: true, values: [YES, NO]}
  - id: b
    type: command
    executable: /bin/sh
    args: [-c, 'while [ ! -f "GATE" ]; do sleep 0.02; done']
    timeout: 30s
loops:
  - id: l
    first: a
    last: a
    until: {output: verdict, equals: YES}
    max_rounds: 2
`
	root, gate := t.TempDir(), filepath.Join(t.TempDir(), "go")
	r, req := runFixture(t, strings.Replace(source, "GATE", gate, 1), storage.Project{Root: root})
	result, c := startPreviewed(t, t.Context(), r, req)
	if c.Status != storage.Paused || !c.LimitReached {
		t.Fatalf("checkpoint: %+v", c)
	}
	step := StepControlRequest{RunID: result.ID, StepID: "l-limit", Sequence: c.LastSequence}
	refused := func(name string, err error, reason string) {
		t.Helper()
		if err == nil || err.Error() != reason {
			t.Errorf("%s: %v", name, err)
		}
	}
	preview := func(action string) ControlPreview {
		t.Helper()
		p, err := r.PreviewControl(t.Context(), ControlPreviewRequest{RunID: step.RunID, StepID: step.StepID, Action: action})
		check(t, err)
		return p
	}
	refusedPreview := func(action, reason string) {
		t.Helper()
		if p := preview(action); p.Allowed || p.Reason != reason {
			t.Errorf("%s preview: %+v", action, p)
		}
	}
	for _, action := range []string{"resume", "skip", "retry", "rerun"} {
		refusedPreview(action, errLimitReached.Error())
	}
	_, err := r.ResumeRun(t.Context(), result.ID)
	refused("resume", err, errLimitReached.Error())
	refused("skip", r.SkipStep(t.Context(), step), errLimitReached.Error())
	_, err = r.RetryStep(t.Context(), step)
	refused("retry", err, errLimitReached.Error())
	_, err = r.RerunFromStep(t.Context(), LinkedRerunRequest{ParentRunID: result.ID, StepID: step.StepID, Sequence: step.Sequence})
	refused("rerun", err, errLimitReached.Error())
	old := step
	old.Sequence--
	_, err = r.ContinuePastLimit(t.Context(), old)
	refused("old sequence", err, staleReason)

	// The run's own project counts, not the selected one.
	other, err := r.m.SaveProject(t.Context(), storage.Project{Name: "Other", Root: t.TempDir()})
	check(t, err)
	check(t, r.m.SelectProject(t.Context(), other.ID))
	if p := preview("continue_limit"); !p.Allowed {
		t.Errorf("other selected project: %+v", p)
	}

	// A hand edit leaves the record unfinished.
	edit := filepath.Join(root, "edit")
	check(t, os.WriteFile(edit, []byte("x"), 0600))
	refusedPreview("continue_limit", workspaceReason)
	_, err = r.ContinuePastLimit(t.Context(), step)
	refused("hand edit", err, workspaceReason)
	if c, err = r.m.db.LoadCheckpoint(t.Context(), result.ID); err != nil || c.Status != storage.Paused || !c.LimitReached || c.LastSequence != step.Sequence {
		t.Fatalf("after hand edit: %v %+v", err, c)
	}
	check(t, os.Remove(edit))

	// An edit right after the record is written refuses only the resume.
	r.m.db.SetEventHook(func(events []storage.RunEvent) {
		for _, e := range events {
			if e.Key.StepID == "l-limit" && e.Status == storage.Completed {
				if err := os.WriteFile(edit, []byte("x"), 0600); err != nil {
					t.Error(err)
				}
			}
		}
	})
	if p := preview("continue_limit"); !p.Allowed {
		t.Fatalf("control: %+v", p)
	}
	_, err = r.ContinuePastLimit(t.Context(), step)
	refused("resume after the record", err, workspaceReason)
	r.m.db.SetEventHook(nil)
	if c = waitCheckpointSettled(t, t.Context(), r, result.ID); c.Status != storage.Paused || c.LimitReached || c.Steps[c.NextStep].StepID != "b" {
		t.Fatalf("after refused resume: %+v", c)
	}
	check(t, os.Remove(edit))
	_, err = r.ResumeRun(t.Context(), result.ID)
	check(t, err)

	// Step b waits on the gate. Once its attempt is stored, the sequence stays put.
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		c, err = r.m.db.LoadCheckpoint(t.Context(), result.ID)
		check(t, err)
		if c.Status == storage.Running && len(c.Steps[c.NextStep].Attempts) == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("not running: %+v", c)
		}
	}
	refusedPreview("continue_limit", errNotAtLimit.Error())
	_, err = r.ContinuePastLimit(t.Context(), StepControlRequest{RunID: result.ID, StepID: step.StepID, Sequence: c.LastSequence})
	refused("running", err, errNotAtLimit.Error())
	_, err = r.ContinuePastLimit(t.Context(), step)
	refused("twice", err, staleReason)
	check(t, os.WriteFile(gate, nil, 0600))
	if c = waitCheckpointSettled(t, t.Context(), r, result.ID); c.Status != storage.Completed {
		t.Fatalf("status: %s", c.Status)
	}

	second, c := startPreviewed(t, t.Context(), r, req)
	if !c.LimitReached {
		t.Fatalf("checkpoint: %+v", c)
	}
	check(t, r.CancelActiveRun(t.Context(), second.ID))
	if c = waitCheckpointSettled(t, t.Context(), r, second.ID); c.Status != storage.Cancelled {
		t.Fatalf("cancel: %s", c.Status)
	}
	_, err = r.ContinuePastLimit(t.Context(), StepControlRequest{RunID: second.ID, StepID: step.StepID, Sequence: c.LastSequence})
	refused("after cancel", err, errNotAtLimit.Error())
}

// The loop ends this workflow, so continuing completes the run with nothing
// left to dispatch.
func TestLoopRunAcrossReopen(t *testing.T) {
	a := newExampleApp(t, `version: 1
name: Whole path
steps:
  - id: check
    type: command
    executable: sh
    args: [-c, 'echo checking; echo CHANGES']
    timeout: 10s
    outputs:
      log: {source: stdout, filename: log.txt, required: true}
      verdict: {source: final_line, filename: verdict.txt, required: true, values: [PASS, CHANGES]}
loops:
  - id: rounds
    first: check
    last: check
    until: {output: verdict, equals: PASS}
    max_rounds: 2
`)
	_, paused := a.run()
	id := paused.RunID
	if paused.Status != storage.Paused || !paused.LimitReached {
		t.Fatalf("detail: %+v", paused)
	}
	a.notified(id, "loop_limit")

	a.close()
	a.open()
	control := a.control(id, "continue_limit")
	_, err := a.r.ContinuePastLimit(a.ctx, StepControlRequest{RunID: id, StepID: "rounds-limit", Sequence: control.Sequence})
	check(t, err)
	done := a.settled(id)
	if done.Status != storage.Completed {
		t.Fatalf("detail: %+v", done)
	}
	// The list is every notification of this run, before and after the reopen.
	a.notified(id, "loop_limit", "completed")

	history, err := a.execs.ListRuns(a.ctx, storage.HistoryFilter{})
	check(t, err)
	if len(history.Items) != 1 || history.Items[0].RunID != id || history.Items[0].Status != storage.Completed {
		t.Fatalf("history: %+v", history.Items)
	}
	for i, stepID := range []string{"check", "check-r2"} {
		step := done.Steps[i]
		if step.StepID != stepID || step.SourceID != "check" || step.Loop != "rounds" || step.Round != i+1 || len(step.Attempts) != 1 {
			t.Fatalf("step: %+v", step)
		}
		attempt := step.Attempts[0]
		files := map[string]string{}
		for _, artifact := range attempt.Artifacts {
			if artifact.StepID != stepID || artifact.AttemptID != attempt.ID {
				t.Fatalf("artifact: %+v", artifact)
			}
			shown, err := a.execs.PreviewArtifact(a.ctx, ArtifactPreviewRequest{RunID: id, StepID: stepID, AttemptID: attempt.ID, Name: artifact.Name})
			check(t, err)
			files[shown.Filename] = shown.Content
		}
		if want := (map[string]string{"log.txt": "checking\nCHANGES\n", "verdict.txt": "CHANGES"}); !maps.Equal(files, want) {
			t.Fatalf("%s files: %q", stepID, files)
		}
		export, err := a.execs.ExportAttemptLogs(a.ctx, LogExportRequest{RunID: id, StepID: stepID, AttemptID: attempt.ID})
		check(t, err)
		if export.Filename != id+"-"+stepID+"-"+attempt.ID+".log" || !strings.Contains(export.Content, "checking") {
			t.Fatalf("export: %+v", export)
		}
	}

	// Running again expands the stored version afresh, with its own record.
	again, err := a.r.RunAgain(a.ctx, id)
	check(t, err)
	fresh := a.settled(again.ID)
	if again.ID == id || fresh.Status != storage.Paused || !fresh.LimitReached || len(fresh.Steps) != 3 || len(fresh.Steps[1].Attempts) != 1 || fresh.Steps[2].Status != storage.Pending {
		t.Fatalf("run again: %+v", fresh)
	}
	a.notified(again.ID, "loop_limit")
}

func TestLoopExecutableChange(t *testing.T) {
	binary := filepath.Join(t.TempDir(), "tool")
	check(t, os.WriteFile(binary, []byte("#!/bin/sh\nprintf NO\nprintf '\\n#changed\\n' >> \"$0\"\n"), 0700))
	source := `version: 1
name: test
inputs:
  task: {type: string}
steps:
  - id: a
    type: command
    executable: REPLACE
    timeout: 5s
    outputs:
      verdict: {source: final_line, filename: verdict.txt, required: true, values: [YES, NO]}
loops:
  - id: l
    first: a
    last: a
    until: {output: verdict, equals: YES}
    max_rounds: 2
`
	source = strings.Replace(source, "REPLACE", binary, 1)
	r, req := runFixture(t, source, storage.Project{})
	result, c := startPreviewed(t, t.Context(), r, req)
	// The second round is refused before any attempt, the first one stays accepted.
	if c.Status != storage.Failed || c.Steps[0].Status != storage.Completed || len(c.Steps[0].Attempts) != 1 || c.Steps[1].Status != storage.Failed || len(c.Steps[1].Attempts) != 0 {
		t.Fatalf("checkpoint: %+v", c)
	}
	if len(c.Artifacts) != 1 || c.Artifacts[0].Key.RunID != result.ID {
		t.Fatalf("artifacts: %+v", c.Artifacts)
	}
}

// Each fake numbers its start and returns the number as its output, which ties
// an attempt to the command line that ran it.
func TestLoopRowsMatchDispatch(t *testing.T) {
	trace, bin := t.TempDir(), t.TempDir()
	number := `t='` + trace + `'
n=$(($(cat "$t/n" 2>/dev/null)+1))
echo $n >"$t/n"
printf '%s\n' "$0" "$@" >"$t/argv.$n"
`
	writeScript(t, filepath.Join(bin, "claude"), number+`read -r input
`+fakeInit+`echo '{"type":"result","session_id":"s","subtype":"success","is_error":false,"result":"'$n'"}'
`)
	writeScript(t, filepath.Join(bin, "verify"), number+`echo $n
if [ $n -lt 4 ]; then echo CHANGES; else echo PASS; fi
`)
	source := `version: 1
name: test
inputs:
  task: {type: string}
steps:
  - id: implement
    type: agent
    agent: claude
    profile: Writer
    prompt: work
    timeout: 10s
    outputs:
      note: {source: final_response, filename: note.md, required: true}
  - id: check
    type: command
    executable: VERIFY
    args: [--strict, '{{ inputs.task }}']
    timeout: 10s
    outputs:
      log: {source: stdout, filename: log.txt, required: true}
      verdict: {source: final_line, filename: verdict.txt, required: true, values: [PASS, CHANGES]}
loops:
  - id: rounds
    first: implement
    last: check
    until: {output: verdict, equals: PASS}
    max_rounds: 2
`
	r, req := runFixture(t, strings.Replace(source, "VERIFY", filepath.Join(bin, "verify"), 1), storage.Project{})
	_, err := r.m.SaveProfile(t.Context(), storage.Profile{Name: "Writer", Agent: "claude", Executable: filepath.Join(bin, "claude"), Model: "sample-model", Effort: "low", Permission: "workspace-write"})
	check(t, err)
	v, err := r.m.ReviewWorkflow(t.Context(), req.ProjectID, req.WorkflowID)
	check(t, err)
	req.Digest = v.Digest
	check(t, r.m.ConfirmWorkflow(t.Context(), req.ProjectID, req.WorkflowID, req.VersionID, req.Digest))
	preview, err := r.PreviewRun(t.Context(), req)
	check(t, err)
	result, err := r.StartRun(t.Context(), preview.Token)
	check(t, err)
	if c := waitCheckpointSettled(t, t.Context(), r, result.ID); c.Status != storage.Completed {
		t.Fatalf("checkpoint: %+v", c)
	}
	e := NewExecutions(r.m, r.store, nil)
	defer ShutdownExecutions(e)
	detail, err := e.GetRunSnapshot(t.Context(), result.ID)
	check(t, err)
	var compared []string
	for _, row := range preview.Steps {
		if row.Executable == "" {
			continue
		}
		compared = append(compared, row.ID)
		i := slices.IndexFunc(detail.Steps, func(s storage.StepDetail) bool { return s.StepID == row.ID })
		if i < 0 || len(detail.Steps[i].Attempts) != 1 {
			t.Fatalf("%s: no single attempt", row.ID)
		}
		outputs := detail.Steps[i].Attempts[0].Artifacts
		j := slices.IndexFunc(outputs, func(a storage.ArtifactSummary) bool { return a.Name == "note" || a.Name == "log" })
		shown, err := e.PreviewArtifact(t.Context(), ArtifactPreviewRequest{RunID: result.ID, StepID: row.ID, AttemptID: outputs[j].AttemptID, Name: outputs[j].Name})
		check(t, err)
		data, err := os.ReadFile(filepath.Join(trace, "argv."+strings.Fields(shown.Content)[0]))
		check(t, err)
		argv := strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
		if row.SourceID == "check" {
			if !slices.Equal(argv, append([]string{row.Executable}, row.Args...)) || row.Policy != "Local command · may modify files" || row.Profile != "" {
				t.Errorf("%s: ran %q, row %+v", row.ID, argv, row)
			}
			continue
		}
		flag := func(name string) string {
			if k := slices.Index(argv, name); k >= 0 && k+1 < len(argv) {
				return argv[k+1]
			}
			return ""
		}
		if argv[0] != row.Executable || row.Profile != "Writer" || flag("--model") != "sample-model" || flag("--effort") != "low" || flag("--permission-mode") != "manual" ||
			!strings.Contains(row.Policy, "workspace-write") || !strings.HasSuffix(row.Policy, "Model: sample-model · Effort: low. "+noteDenied) {
			t.Errorf("%s: ran %q, row %+v", row.ID, argv, row)
		}
	}
	if !slices.Equal(compared, []string{"implement", "check", "implement-r2", "check-r2"}) {
		t.Fatalf("rows: %v", compared)
	}
}

func TestTamperedExpansionRefusals(t *testing.T) {
	dir := t.TempDir()
	source := strings.Replace(loopSource, "steps:\n", "inputs:\n  task: {type: string}\nsteps:\n", 1)
	source = strings.Replace(source, "executable: echo", "executable: echo\n    args: [PASS]", 1)
	source = strings.Replace(source, "loops:\n", "  - {id: gate, type: approval, action: review, target: after}\n  - {id: after, type: command, executable: echo}\nloops:\n", 1)
	r, req := runFixtureAt(t, t.Context(), source, storage.Project{}, dir)
	result, c := startPreviewed(t, t.Context(), r, req)
	if c.Status != storage.AwaitingApproval {
		t.Fatalf("checkpoint: %+v", c)
	}
	opened, err := r.m.db.LatestGate(t.Context(), result.ID, "gate")
	check(t, err)
	db, err := sql.Open("sqlite", filepath.Join(dir, "test.db"))
	check(t, err)
	defer db.Close()
	_, err = db.ExecContext(t.Context(), `UPDATE run_snapshots SET frozen_json=CAST(json_set(frozen_json,'$.Expansion.Version',2) AS BLOB) WHERE run_id=?`, result.ID)
	check(t, err)
	step := StepControlRequest{RunID: result.ID, StepID: "rounds-limit", Sequence: c.LastSequence}
	linked := LinkedRerunRequest{ParentRunID: result.ID, StepID: step.StepID, Sequence: c.LastSequence}
	decision := ApprovalDecisionRequest{RunID: result.ID, StepID: "gate", ApprovalID: opened.ID, EvidenceVersion: hex.EncodeToString(opened.EvidenceVersion[:])}
	checkReason := func(name string, err error) {
		t.Helper()
		if err == nil || err.Error() != "The stored loop rounds do not match. Start a fresh run." {
			t.Errorf("%s: %v", name, err)
		}
	}
	_, err = r.PreviewControl(t.Context(), ControlPreviewRequest{RunID: result.ID, Action: "resume"})
	checkReason("preview", err)
	_, err = r.ResumeRun(t.Context(), result.ID)
	checkReason("resume", err)
	checkReason("skip", r.SkipStep(t.Context(), step))
	_, err = r.RetryStep(t.Context(), step)
	checkReason("retry", err)
	_, err = r.RerunFromStep(t.Context(), linked)
	checkReason("rerun", err)
	_, err = r.ContinuePastLimit(t.Context(), step)
	checkReason("continue", err)
	_, err = r.RunAgain(t.Context(), result.ID)
	checkReason("run again", err)
	_, err = r.ReopenApproval(t.Context(), result.ID, "gate")
	checkReason("reopen", err)
	for _, choice := range []string{storage.Approved, storage.Rejected} {
		decision.Decision = choice
		_, err = r.DecideApproval(t.Context(), decision)
		checkReason(choice, err)
	}
	_, err = r.PermissionInteractions(t.Context(), result.ID)
	checkReason("permissions", err)
	e := NewExecutions(r.m, r.store, nil)
	defer ShutdownExecutions(e)
	_, err = e.GetRunSnapshot(t.Context(), result.ID)
	checkReason("detail", err)
	_, err = e.PreviewArtifact(t.Context(), ArtifactPreviewRequest{RunID: result.ID, StepID: "check", AttemptID: "any", Name: "verdict"})
	checkReason("artifact", err)
	// Cancel reads no stored rounds, so it still ends the run.
	check(t, r.CancelActiveRun(t.Context(), result.ID))
}

func TestConfirmationSizeRefusal(t *testing.T) {
	r, req := runFixture(t, markWorkflow, storage.Project{})
	preview, err := r.PreviewRun(t.Context(), req)
	check(t, err)
	r.confirm = func(ctx context.Context, _ Review, _ RunPreview, _ bool) bool {
		ConfirmationTooLong(ctx)
		return false
	}
	_, err = r.StartRun(t.Context(), preview.Token)
	if !errors.Is(err, errConfirmationTooLong) {
		t.Fatalf("reason: %v", err)
	}
}

func TestForecastOmitsGeneratedConditions(t *testing.T) {
	source := `version: 1
name: test
inputs:
  task: {type: string}
steps:
  - {id: start, type: command, executable: echo, timeout: 1s}
  - {id: middle, type: command, executable: echo, timeout: 1s, when: [{ref: inputs.task, test: present}]}
  - id: check
    type: command
    executable: echo
    timeout: 1s
    outputs:
      verdict: {source: final_line, filename: verdict.txt, required: true, values: [PASS, CHANGES]}
loops:
  - id: rounds
    first: start
    last: check
    until: {output: verdict, equals: PASS}
    max_rounds: 3
`
	d, err := workflow.Parse(strings.NewReader(source))
	check(t, err)
	d, err = workflow.Expand(d)
	check(t, err)
	frozen, err := workflow.Freeze(d, t.TempDir(), workflow.NonsecretInputs{"task": "x"})
	check(t, err)
	// Every round shows the condition the user wrote and nothing else.
	var shown []string
	for _, c := range forecast(d, frozen, earlier{}).conditions {
		if len(c.Tests) != 1 || c.Tests[0].Ref != "inputs.task" {
			t.Fatalf("%s: %+v", c.StepID, c.Tests)
		}
		shown = append(shown, c.StepID)
	}
	if !slices.Equal(shown, []string{"middle", "middle-r2", "middle-r3"}) {
		t.Fatalf("conditions on %v", shown)
	}
}

func TestRemainingPreviewTotals(t *testing.T) {
	source := `version: 1
name: test
inputs:
  task: {type: string}
steps:
  - {id: implement, type: agent, agent: claude, profile: Writer, prompt: work, timeout: 1s, retry: {max_attempts: 2}}
  - id: check
    type: command
    executable: echo
    timeout: 1s
    outputs:
      verdict: {source: final_line, filename: verdict.txt, required: true, values: [PASS, CHANGES]}
  - {id: after, type: command, executable: echo, timeout: 1s}
loops:
  - id: rounds
    first: implement
    last: check
    until: {output: verdict, equals: PASS}
    max_rounds: 2
`
	r, req := runFixture(t, source, storage.Project{})
	bin := filepath.Join(t.TempDir(), "claude")
	writeScript(t, bin, "exit 1")
	_, err := r.m.SaveProfile(t.Context(), storage.Profile{Name: "Writer", Agent: "claude", Executable: bin, Permission: "workspace-write", EditWithoutAsking: true})
	check(t, err)
	v, err := r.m.ReviewWorkflow(t.Context(), req.ProjectID, req.WorkflowID)
	check(t, err)
	req.Digest = v.Digest
	check(t, r.m.ConfirmWorkflow(t.Context(), req.ProjectID, req.WorkflowID, req.VersionID, req.Digest))
	// The expanded steps are two rounds of two, the limit record and one more.
	for _, tc := range []struct {
		from, turns int
		seconds     int64
		edits       []string
	}{
		{0, 4, 7, []string{"implement"}},
		{2, 2, 4, []string{"implement"}},
		{5, 0, 1, nil},
	} {
		l, err := r.planFrom(t.Context(), req, earlier{from: tc.from})
		check(t, err)
		if p := l.preview; p.MaxAgentTurns != tc.turns || p.LongestSeconds != tc.seconds || !slices.Equal(p.EditsWithoutAsking, tc.edits) {
			t.Errorf("from %d: %d turns, %d seconds, edits %v", tc.from, p.MaxAgentTurns, p.LongestSeconds, p.EditsWithoutAsking)
		}
	}
}

func TestConditionReadersAcrossRounds(t *testing.T) {
	source := `version: 1
name: test
steps:
  - id: a
    type: command
    executable: echo
    timeout: 1s
    outputs:
      out: {source: stdout, filename: out.txt}
  - id: b
    type: command
    executable: echo
    timeout: 1s
    outputs:
      verdict: {source: final_line, filename: verdict.txt, required: true, values: [YES, NO]}
  - id: c
    type: command
    executable: echo
    when: [{ref: steps.a.outputs.out.content, test: present}]
loops:
  - id: l
    first: a
    last: b
    until: {output: verdict, equals: YES}
    max_rounds: 2
`
	d, err := workflow.Parse(strings.NewReader(source))
	check(t, err)
	d, err = workflow.Expand(d)
	check(t, err)
	for _, id := range []string{"a", "a-r2"} {
		if !conditionReader(d, id) || canSkipDefinitionStep(d, workflow.Frozen{}, id) {
			t.Fatalf("condition reader not guarded: %s", id)
		}
	}
}

func TestRoundSkipUsesSourcePrompt(t *testing.T) {
	d, err := workflow.Parse(strings.NewReader(loopSource))
	check(t, err)
	other, err := workflow.Parse(strings.NewReader(toleranceWorkflow))
	check(t, err)
	step := other.Steps[1]
	step.ID, step.Profile, step.Prompt, step.When = "a", "", "text", nil
	step.Timeout = d.Steps[0].Timeout
	d.Steps = append([]workflow.Step{step}, d.Steps...)
	d.Loops[0].First = step.ID
	d, err = workflow.Expand(d)
	check(t, err)
	frozen, err := workflow.Freeze(d, t.TempDir(), nil)
	check(t, err)
	if !canSkipDefinitionStep(d, frozen, "a-r2") {
		t.Fatal("generated step could not use the source prompt")
	}
}

func TestResolutionProgress(t *testing.T) {
	steps := []storage.StepDetail{
		{StepID: "a", Status: storage.Completed},
		{StepID: "a-r2", Status: storage.Skipped},
		{StepID: "l-limit", Kind: "loop_limit", Status: storage.Pending},
		{StepID: "b", Status: storage.Pending},
	}
	ran, unsettled := resolutionProgress(steps, "b")
	if !unsettled || !ran("a") || ran("a-r2") {
		t.Fatal("unfinished loop or step states were lost")
	}
	steps[2].Status = storage.Skipped
	ran, unsettled = resolutionProgress(steps, "b")
	if unsettled || !ran("a") || ran("a-r2") {
		t.Fatal("finished loop or step states were lost")
	}
}

func TestLoopValidationAdvice(t *testing.T) {
	m := open(t, filepath.Join(t.TempDir(), "advice.db"))
	// The compared value must never reach a message.
	source := strings.ReplaceAll(loopSource, "PASS", "opaque-marker")
	const (
		comparison = "equals: opaque-marker"
		values     = "values: [opaque-marker, CHANGES]"
	)
	check(t, m.ValidateWorkflowYAML(source))
	for _, tc := range []struct{ name, old, new, advice string }{
		{"both comparisons", comparison, comparison + ", not_equals: CHANGES", "Choose exactly one loop stop comparison."},
		{"no comparison", ", " + comparison, "", "Choose exactly one loop stop comparison."},
		{"one value", values, "values: [opaque-marker]", "List at least two final-line values for the loop verdict."},
		{"duplicate value", values, "values: [opaque-marker, opaque-marker]", "List each final-line value only once."},
		{"approval on a loop step", "steps:\n", "steps:\n  - {id: gate, type: approval, action: review, target: check}\n", "Choose an approval target outside the loop."},
		{"null equals", comparison, "equals: null", "Use a string for this field."},
		{"empty equals", comparison, "equals: ''", "Choose a required final-line verdict and a listed value on the unconditional last step."},
		{"null not_equals", comparison, "not_equals: null", "Use a string for this field."},
		{"empty not_equals", comparison, "not_equals: ''", "Choose a required final-line verdict and a listed value on the unconditional last step."},
		{"step using a round ID", "steps:\n", "steps:\n  - {id: check-r2, type: command, executable: echo}\n", "Rename the step whose ID a loop generates, such as one ending in -r2 or -limit."},
		{"step using the limit ID", "steps:\n", "steps:\n  - {id: rounds-limit, type: command, executable: echo}\n", "Rename the step whose ID a loop generates, such as one ending in -r2 or -limit."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			altered := strings.Replace(source, tc.old, tc.new, 1)
			if altered == source {
				t.Fatalf("fixture lacks %q", tc.old)
			}
			err := m.ValidateWorkflowYAML(altered)
			if err == nil || !strings.HasSuffix(err.Error(), tc.advice) || strings.Contains(err.Error(), "opaque-marker") {
				t.Fatalf("advice: %v", err)
			}
		})
	}
}
