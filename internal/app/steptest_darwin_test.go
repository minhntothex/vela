package app

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/minhntothex/vela/internal/artifacts"
	"github.com/minhntothex/vela/internal/events"
	"github.com/minhntothex/vela/internal/executor"
	"github.com/minhntothex/vela/internal/storage"
	"github.com/minhntothex/vela/internal/workflow"
)

// makeFakeClaude writes a shell script that acts like Claude Code stream-json,
// recording the received prompt to promptOut and optionally asking a question.
func makeFakeClaude(t *testing.T, dir, promptOut string, askQuestion bool) string {
	t.Helper()
	name := "fake-claude"
	if askQuestion {
		name = "fake-claude-ask"
	}
	path := filepath.Join(dir, name)
	var body string
	if askQuestion {
		body = `#!/bin/sh
IFS= read -r line
printf '%s' "$line" > ` + promptOut + `
printf '{"type":"system","subtype":"init","session_id":"s-test-1","tools":["AskUserQuestion"],"mcp_servers":[],"skills":[],"slash_commands":[]}\n'
printf '{"type":"control_request","request_id":"req-q1","request":{"subtype":"can_use_tool","tool_name":"AskUserQuestion","input":{"questions":[{"question":"Proceed?","options":[{"label":"yes"}]}]}}}\n'
IFS= read -r reply
printf '%s' "$reply" > ` + promptOut + `.reply
printf '{"type":"result","subtype":"success","session_id":"s-test-1","is_error":false,"result":"question answered","stop_reason":"end_turn"}\n'
`
	} else {
		body = `#!/bin/sh
IFS= read -r line
printf '%s' "$line" > ` + promptOut + `
printf '{"type":"system","subtype":"init","session_id":"s-test-1","tools":[],"mcp_servers":[],"skills":[],"slash_commands":[]}\n'
printf '{"type":"result","subtype":"success","session_id":"s-test-1","is_error":false,"result":"PASS","stop_reason":"end_turn"}\n'
`
	}
	check(t, os.WriteFile(path, []byte(body), 0o755))
	return path
}

func waitRunDone(t *testing.T, db *storage.Store, runID string) storage.RunDetail {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		d, err := db.LoadRunDetail(t.Context(), runID)
		check(t, err)
		if d.Status == storage.Completed || d.Status == storage.Failed || d.Status == storage.Cancelled || d.Status == storage.Interrupted {
			return d
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("run %s did not finish", runID)
	return storage.RunDetail{}
}

func TestStepTestPreviewStartWorktreeQuestionsAndRefusals(t *testing.T) {
	ctx := t.Context()
	root := isolateGitConfig(t)
	repoDir := filepath.Join(root, "repo")
	check(t, os.MkdirAll(filepath.Join(repoDir, "prompts"), 0o755))
	check(t, os.WriteFile(filepath.Join(repoDir, "rules.md"), []byte("be concise"), 0o600))
	check(t, os.WriteFile(filepath.Join(repoDir, "prompts/fix.md"), []byte("Fix {{ inputs.used }} with {{ project.context.rules }} and {{ steps.plan.outputs.plan.content }} prev={{ previous.fix.outputs.verdict.content }}"), 0o600))
	runGit(t, repoDir, "init", "-q")
	runGit(t, repoDir, "config", "user.name", "Test")
	runGit(t, repoDir, "config", "user.email", "test@example.com")
	runGit(t, repoDir, "add", "-A")
	runGit(t, repoDir, "commit", "-qm", "init")

	binDir := t.TempDir()
	promptFile := filepath.Join(binDir, "prompt.json")
	claudePath := makeFakeClaude(t, binDir, promptFile, false)
	claudeAskPath := makeFakeClaude(t, binDir, filepath.Join(binDir, "ask-prompt.json"), true)

	m := open(t, filepath.Join(root, "vela.db"))
	artStore, err := artifacts.Open(t.TempDir(), 1<<20)
	check(t, err)
	hub := events.NewHub(events.HubConfig{})
	defer hub.Close()
	execs := NewExecutions(m, artStore, hub)

	var lastAction ConfirmAction
	var confirmCount int
	r := NewRuns(m, artStore, func(c context.Context, _ Review, _ RunPreview, start bool) bool {
		if start {
			lastAction = ConfirmActionFromContext(c)
			confirmCount++
		}
		return true
	})
	r.hub = hub
	AttachWorktreesDir(r, filepath.Join(root, "worktrees"))

	profPlain, err := m.SaveProfile(ctx, storage.Profile{Name: "plain-claude", Agent: "claude", Executable: claudePath})
	check(t, err)
	profAsk, err := m.SaveProfile(ctx, storage.Profile{Name: "ask-claude", Agent: "claude", Executable: claudeAskPath})
	check(t, err)
	proj, err := m.SaveProject(ctx, storage.Project{
		Name:             "atlas",
		Root:             repoDir,
		ContextFiles:     map[string]string{"rules": "rules.md"},
		DefaultProfileID: profPlain.ID,
	})
	check(t, err)

	pass := "PASS"
	def := workflow.Definition{
		Version: 1,
		Name:    "Step Test Workflow",
		Inputs: map[string]workflow.Input{
			"unrelated_required": {Type: "string", Required: true},
			"used":               {Type: "string", Required: true},
		},
		Steps: []workflow.Step{
			{
				ID: "plan", Type: workflow.Agent, Agent: "claude", Prompt: "Plan {{ inputs.unrelated_required }}",
				Outputs: map[string]workflow.Output{"plan": {Source: workflow.FinalResponse, Filename: "plan.md", Required: true}},
			},
			{
				ID: "gate", Type: workflow.Approval, Action: "Approve", Target: "protected", Reason: "Check",
				Evidence: []string{"steps.plan.outputs.plan"},
			},
			{
				ID: "fix", Type: workflow.Agent, Agent: "claude", PromptFile: "prompts/fix.md",
				Continue: "plan",
				When:     []workflow.Condition{{Ref: "inputs.used", Test: "present"}},
				Timeout:  time.Minute,
				Outputs: map[string]workflow.Output{
					"verdict": {Source: workflow.FinalLine, Filename: "v.txt", Required: true, Values: []string{"CHANGES", "PASS"}},
				},
			},
			{
				ID: "verify", Type: workflow.Agent, Agent: "claude", Prompt: "Verify {{ steps.fix.outputs.verdict.content }}",
				Timeout: time.Minute,
				Outputs: map[string]workflow.Output{
					"verdict": {Source: workflow.FinalLine, Filename: "v.txt", Required: true, Values: []string{"CHANGES", "PASS"}},
				},
			},
			{
				ID: "cmd", Type: workflow.Command, Executable: "/bin/echo",
				Args:    []string{"got", "{{ steps.fix.outputs.verdict.content }}"},
				Outputs: map[string]workflow.Output{"out": {Source: workflow.Stdout, Filename: "out.txt", Required: true}},
			},
			{
				ID: "ask_step", Type: workflow.Agent, Agent: "claude", Profile: profAsk.Name, Questions: true, Prompt: "Ask {{ inputs.used }}",
			},
			{ID: "protected", Type: workflow.Command, Executable: "/usr/bin/true"},
			{ID: "disabled_step", Type: workflow.Command, Disabled: true, Executable: "/usr/bin/true"},
		},
		Loops: []workflow.Loop{{ID: "fix_loop", First: "fix", Last: "verify", Until: workflow.Until{Output: "verdict", Equals: &pass}, MaxRounds: 2}},
	}
	wf, err := m.SaveWorkflow(ctx, Workflow{Definition: def})
	check(t, err)
	rev, err := m.ReviewWorkflow(ctx, proj.ID, wf.ID)
	check(t, err)

	// 1. DescribeStepTest requires trusted review.
	if _, err := r.DescribeStepTest(ctx, DescribeStepTestRequest{
		ProjectID: proj.ID, WorkflowID: wf.ID, VersionID: wf.VersionID, Digest: rev.Digest, StepID: "fix",
	}); !errors.Is(err, ErrReviewRequired) {
		t.Fatalf("untrusted DescribeStepTest = %v, want ErrReviewRequired", err)
	}
	check(t, m.ConfirmWorkflow(ctx, proj.ID, wf.ID, wf.VersionID, rev.Digest))

	// DescribeStepTest refusals for protected, disabled, approval, unknown.
	for stepID, wantSub := range map[string]string{
		"protected":     "protected by an approval",
		"disabled_step": "Enable the step",
		"gate":          "Approval steps cannot be tested",
		"missing":       "not in this workflow",
	} {
		if _, err := r.DescribeStepTest(ctx, DescribeStepTestRequest{
			ProjectID: proj.ID, WorkflowID: wf.ID, VersionID: wf.VersionID, Digest: rev.Digest, StepID: stepID,
		}); err == nil || !strings.Contains(err.Error(), wantSub) {
			t.Errorf("DescribeStepTest(%s) = %v, want %q", stepID, err, wantSub)
		}
	}

	// DescribeStepTest for "fix" returns only used input, both samples, and all 4 notices (no prompt/context text).
	desc, err := r.DescribeStepTest(ctx, DescribeStepTestRequest{
		ProjectID: proj.ID, WorkflowID: wf.ID, VersionID: wf.VersionID, Digest: rev.Digest, StepID: "fix",
	})
	check(t, err)
	descJSON, _ := json.Marshal(desc)
	if strings.Contains(string(descJSON), "be concise") || strings.Contains(string(descJSON), "Fix {{") {
		t.Fatalf("DescribeStepTest leaked file content: %s", descJSON)
	}
	if len(desc.Inputs) != 1 || desc.Inputs[0].Name != "used" || !desc.Inputs[0].Required {
		t.Fatalf("desc.Inputs = %+v", desc.Inputs)
	}
	if len(desc.Samples) != 2 || desc.Test.Step != "fix" || desc.Test.Loop != "fix_loop" ||
		len(desc.Test.Conditions) != 1 || !reflect.DeepEqual(desc.Test.EarlierApprovals, []string{"gate"}) || !desc.Test.StartsNewSession {
		t.Fatalf("desc = %+v", desc)
	}

	// 2. AutoResume with Test is refused; credential in sample is refused with exact sentence.
	baseReq := RunRequest{
		ProjectID: proj.ID, WorkflowID: wf.ID, VersionID: wf.VersionID, Digest: rev.Digest,
		Inputs: map[string]string{"used": "bug-42"},
		Test: &StepTestRequest{
			StepID: "fix",
			Samples: map[string]string{
				"steps.plan.outputs.plan.content":      "the plan",
				"previous.fix.outputs.verdict.content": "CHANGES",
			},
		},
	}
	badAuto := baseReq
	badAuto.AutoResume = true
	if _, err := r.PreviewRun(ctx, badAuto); !errors.Is(err, errTestAutoResume) {
		t.Fatalf("AutoResume with test = %v", err)
	}
	badCred := baseReq
	badCred.Test = &StepTestRequest{StepID: "fix", Samples: map[string]string{
		"steps.plan.outputs.plan.content":      "opaque-private-marker",
		"previous.fix.outputs.verdict.content": "CHANGES",
	}}
	if _, err := r.PreviewRun(ctx, badCred); err == nil || err.Error() != "Remove credentials from the samples." {
		t.Fatalf("credential in sample = %v", err)
	}

	// 3. Plain run preview without Test stays unchanged (Test == nil, Loops populated).
	plainPrev, err := r.PreviewRun(ctx, RunRequest{
		ProjectID: proj.ID, WorkflowID: wf.ID, VersionID: wf.VersionID, Digest: rev.Digest,
		Inputs: map[string]string{"unrelated_required": "u", "used": "bug-42"},
	})
	check(t, err)
	if plainPrev.Test != nil || len(plainPrev.Loops) != 1 {
		t.Fatalf("plain preview = %+v", plainPrev)
	}

	// Test in a new worktree: runs agent step with prompt file, context, inputs & samples; keeps Worktree & Agents.
	wtReq := baseReq
	wtReq.Worktree = true
	prev, err := r.PreviewRun(ctx, wtReq)
	check(t, err)
	if prev.Test == nil || prev.Test.Step != "fix" || len(prev.Loops) != 0 || prev.Worktree == nil || !prev.Worktree.New {
		t.Fatalf("test preview = %+v", prev)
	}
	res, err := r.StartRun(ctx, prev.Token)
	check(t, err)
	if lastAction.Kind != "test" || lastAction.StepID != "fix" {
		t.Fatalf("confirm action = %+v", lastAction)
	}
	detail := waitRunDone(t, m.db, res.ID)
	if detail.Status != storage.Completed || detail.TestStep != "fix" || len(detail.Steps) != 1 {
		t.Fatalf("test run detail = %+v", detail)
	}
	snap, err := m.db.LoadRunSnapshot(ctx, res.ID)
	check(t, err)
	if snap.Frozen.Worktree == nil || len(snap.Frozen.Agents) != 1 || snap.Frozen.Test == nil {
		t.Fatalf("frozen lost Worktree/Agents/Test: %+v", snap.Frozen)
	}
	gotPromptRaw, err := os.ReadFile(promptFile)
	check(t, err)
	if !strings.Contains(string(gotPromptRaw), "Fix bug-42 with be concise and the plan prev=CHANGES") {
		t.Fatalf("adapter got prompt = %s", gotPromptRaw)
	}
	// Step preview on run page (GetResolvedStepInputs) rebuilds the prompt with its samples.
	resolvedView, err := execs.GetResolvedStepInputs(ctx, res.ID, "fix")
	check(t, err)
	if resolvedView.Prompt != "Fix bug-42 with be concise and the plan prev=CHANGES" {
		t.Fatalf("GetResolvedStepInputs prompt = %q", resolvedView.Prompt)
	}

	// 4. Command step test gets its resolved arguments.
	cmdReq := RunRequest{
		ProjectID: proj.ID, WorkflowID: wf.ID, VersionID: wf.VersionID, Digest: rev.Digest,
		Test: &StepTestRequest{
			StepID:  "cmd",
			Samples: map[string]string{"steps.fix.outputs.verdict.content": "PASS"},
		},
	}
	cmdPrev, err := r.PreviewRun(ctx, cmdReq)
	check(t, err)
	cmdRes, err := r.StartRun(ctx, cmdPrev.Token)
	check(t, err)
	cmdDetail := waitRunDone(t, m.db, cmdRes.ID)
	if cmdDetail.Status != storage.Completed || cmdDetail.TestStep != "cmd" {
		t.Fatalf("cmd test detail = %+v", cmdDetail)
	}
	cmdResolved, err := execs.GetResolvedStepInputs(ctx, cmdRes.ID, "cmd")
	check(t, err)
	if !reflect.DeepEqual(cmdResolved.Args, []string{"got", "PASS"}) {
		t.Fatalf("cmd resolved args = %v", cmdResolved.Args)
	}

	// 5. Test with questions: true runs and answers a question.
	askReq := RunRequest{
		ProjectID: proj.ID, WorkflowID: wf.ID, VersionID: wf.VersionID, Digest: rev.Digest,
		Inputs: map[string]string{"used": "q-1"},
		Test:   &StepTestRequest{StepID: "ask_step", Samples: map[string]string{}},
	}
	askPrev, err := r.PreviewRun(ctx, askReq)
	check(t, err)
	askRes, err := r.StartRun(ctx, askPrev.Token)
	check(t, err)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		qs, err := r.QuestionInteractions(ctx, askRes.ID)
		check(t, err)
		if len(qs) == 1 && qs[0].Interactive {
			check(t, r.AnswerQuestion(ctx, AnswerQuestionRequest{RunID: askRes.ID, QuestionID: qs[0].ID, Answers: []string{"yes"}}))
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	askDetail := waitRunDone(t, m.db, askRes.ID)
	if askDetail.Status != storage.Completed || askDetail.TestStep != "ask_step" {
		t.Fatalf("ask test detail = %+v", askDetail)
	}

	// 6. Prompt file changing between PreviewRun and StartRun is refused.
	prevChanged, err := r.PreviewRun(ctx, baseReq)
	check(t, err)
	check(t, os.WriteFile(filepath.Join(repoDir, "prompts/fix.md"), []byte("Changed {{ inputs.used }} {{ steps.plan.outputs.plan.content }} {{ previous.fix.outputs.verdict.content }}"), 0o600))
	if _, err := r.StartRun(ctx, prevChanged.Token); err == nil {
		t.Fatal("StartRun accepted changed prompt file")
	}

	// 7. Every refusal in Point 5 with DB unchanged and no confirmation dialog shown.
	beforeCount := confirmCount
	beforeCP, err := m.db.LoadCheckpoint(ctx, res.ID)
	check(t, err)
	for _, action := range []string{"pause", "resume", "retry", "skip", "rerun", "continue_limit", "run_again", "approve"} {
		cp, err := r.PreviewControl(ctx, ControlPreviewRequest{RunID: res.ID, Action: action, StepID: "fix"})
		check(t, err)
		if cp.Allowed || cp.Reason != errStepTestRefusal.Error() {
			t.Errorf("PreviewControl(%s) = %+v", action, cp)
		}
	}
	for name, err := range map[string]error{
		"PauseRun":         r.PauseRun(ctx, res.ID),
		"SkipStep":         r.SkipStep(ctx, StepControlRequest{RunID: res.ID, StepID: "fix", Sequence: beforeCP.LastSequence}),
		"AutoResumeStatus": func() error { _, e := r.AutoResumeStatus(ctx, res.ID); return e }(),
		"CancelAutoResume": r.CancelAutoResume(ctx, res.ID),
		"ResumeRun":        func() error { _, e := r.ResumeRun(ctx, res.ID); return e }(),
		"ContinuePastLimit": func() error {
			_, e := r.ContinuePastLimit(ctx, StepControlRequest{RunID: res.ID, StepID: "fix", Sequence: beforeCP.LastSequence})
			return e
		}(),
		"RetryStep": func() error {
			_, e := r.RetryStep(ctx, StepControlRequest{RunID: res.ID, StepID: "fix", Sequence: beforeCP.LastSequence})
			return e
		}(),
		"RerunFromStep": func() error {
			_, e := r.RerunFromStep(ctx, LinkedRerunRequest{ParentRunID: res.ID, StepID: "fix", Sequence: beforeCP.LastSequence})
			return e
		}(),
		"RunAgain":       func() error { _, e := r.RunAgain(ctx, res.ID); return e }(),
		"ReopenApproval": func() error { _, e := r.ReopenApproval(ctx, res.ID, "fix"); return e }(),
		"DecideApproval": func() error {
			_, e := r.DecideApproval(ctx, ApprovalDecisionRequest{RunID: res.ID, StepID: "fix", ApprovalID: "g", EvidenceVersion: "e", Decision: "approved"})
			return e
		}(),
	} {
		if !errors.Is(err, errStepTestRefusal) {
			t.Errorf("%s = %v, want errStepTestRefusal", name, err)
		}
	}
	if confirmCount != beforeCount {
		t.Fatal("a refusal opened a confirmation dialog")
	}
	afterCP, err := m.db.LoadCheckpoint(ctx, res.ID)
	check(t, err)
	if afterCP.LastSequence != beforeCP.LastSequence || afterCP.Status != beforeCP.Status {
		t.Fatal("refusals modified database")
	}
	if _, err := execs.CompareRuns(ctx, res.ID, cmdRes.ID); !errors.Is(err, errCompareTest) {
		t.Fatalf("CompareRuns on test = %v", err)
	}
	if _, err := execs.CompareStep(ctx, CompareStepRequest{EarlierRunID: res.ID, LaterRunID: cmdRes.ID, EarlierStepID: "fix", LaterStepID: "cmd"}); !errors.Is(err, errCompareTest) {
		t.Fatalf("CompareStep on test = %v", err)
	}

	// 8. Native dialog copy for test vs start.
	if title, btn := ConfirmDialogCopy(ConfirmAction{Kind: "test", StepID: "fix"}, true); title != "Test step fix?" || btn != "Test" {
		t.Fatalf("ConfirmDialogCopy(test) = (%q, %q)", title, btn)
	}
	if title, btn := ConfirmDialogCopy(ConfirmAction{Kind: "test", StepID: "fix"}, false); title != "Show reviewed files?" || btn != "Show preview" {
		t.Fatalf("ConfirmDialogCopy(test, false) = (%q, %q)", title, btn)
	}
	_ = exec.Command
}

func TestCopySamplesAllCases(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	ws, err := filepath.EvalSymlinks(t.TempDir())
	check(t, err)

	m := open(t, filepath.Join(root, "vela.db"))
	artStore, err := artifacts.Open(t.TempDir(), 2<<20)
	check(t, err)
	r := NewRuns(m, artStore, func(context.Context, Review, RunPreview, bool) bool { return true })
	proj, err := m.SaveProject(ctx, storage.Project{Name: "atlas", Root: ws})
	check(t, err)

	pass := "PASS"
	def := workflow.Definition{
		Version: 1, Name: "Copy Flow",
		Inputs: map[string]workflow.Input{"opt": {Type: "string"}},
		Steps: []workflow.Step{
			{
				ID: "s_ok", Type: workflow.Command, Executable: "/usr/bin/true",
				Outputs: map[string]workflow.Output{
					"txt":  {Source: workflow.File, Path: "txt.txt", Filename: "txt.txt", Required: true},
					"bin":  {Source: workflow.File, Path: "bin.txt", Filename: "bin.txt"},
					"big":  {Source: workflow.File, Path: "big.txt", Filename: "big.txt"},
					"cred": {Source: workflow.File, Path: "cred.txt", Filename: "cred.txt"},
					"miss": {Source: workflow.File, Path: "miss.txt", Filename: "miss.txt"},
					"gone": {Source: workflow.File, Path: "gone.txt", Filename: "gone.txt"},
				},
			},
			{
				ID: "s_skip", Type: workflow.Command, Executable: "/usr/bin/true",
				When:    []workflow.Condition{{Ref: "inputs.opt", Test: "present"}},
				Outputs: map[string]workflow.Output{"out": {Source: workflow.Stdout, Filename: "skip.txt"}},
			},
			{
				ID: "s_fail", Type: workflow.Command, Executable: "/usr/bin/true",
				Outputs: map[string]workflow.Output{"out": {Source: workflow.Stdout, Filename: "fail.txt"}},
			},
			{
				ID: "lp_step", Type: workflow.Agent, Agent: "claude", Timeout: time.Minute,
				Prompt: "Loop {{ previous.lp_step.outputs.verdict.content }}",
				Outputs: map[string]workflow.Output{
					"verdict": {Source: workflow.FinalLine, Filename: "v.txt", Required: true, Values: []string{"CHANGES", "PASS"}},
				},
			},
			{
				ID: "consumer", Type: workflow.Agent, Agent: "claude",
				Prompt: strings.Join([]string{
					"{{ steps.s_ok.outputs.txt.content }}",
					"{{ steps.s_ok.outputs.bin.content }}",
					"{{ steps.s_ok.outputs.big.content }}",
					"{{ steps.s_ok.outputs.cred.content }}",
					"{{ steps.s_ok.outputs.miss.content }}",
					"{{ steps.s_ok.outputs.gone.content }}",
					"{{ steps.s_skip.outputs.out.content }}",
					"{{ steps.s_fail.outputs.out.content }}",
					"{{ steps.lp_step.outputs.verdict.content }}",
				}, " "),
			},
		},
		Loops: []workflow.Loop{{ID: "lp", First: "lp_step", Last: "lp_step", Until: workflow.Until{Output: "verdict", Equals: &pass}, MaxRounds: 2}},
	}
	wf, err := m.SaveWorkflow(ctx, Workflow{Definition: def})
	check(t, err)
	rev, err := m.ReviewWorkflow(ctx, proj.ID, wf.ID)
	check(t, err)
	check(t, m.ConfirmWorkflow(ctx, proj.ID, wf.ID, wf.VersionID, rev.Digest))

	// Create a real run with crafted artifacts for every case.
	vReal, err := m.prepare(ctx, proj.ID, wf.ID, nil, true)
	check(t, err)
	exp, err := workflow.Expand(def)
	check(t, err)
	frozen, err := workflow.Freeze(exp, ws, nil)
	check(t, err)
	check(t, m.db.SaveReviewedSnapshot(ctx, vReal.key, "real-1", frozen))
	_, err = m.db.StartRun(ctx, "real-1")
	check(t, err)

	publishFiles := func(runID, stepID, attID string, files map[string][]byte) []artifacts.Metadata {
		k := executor.AttemptKey{RunID: runID, StepID: stepID, AttemptID: attID}
		spec := make(map[string]workflow.Output, len(files))
		for name := range files {
			rel := name + ".txt"
			spec[name] = workflow.Output{Source: workflow.File, Path: rel, Filename: rel, Required: true}
		}
		cap, err := artStore.Begin(executor.Attempt{Key: k, Workspace: ws}, spec)
		check(t, err)
		defer cap.Close()
		for name, data := range files {
			check(t, os.WriteFile(filepath.Join(ws, name+".txt"), data, 0o600))
		}
		outs, err := cap.Publish(artifacts.Input{StepType: workflow.Command})
		check(t, err)
		return outs
	}

	kOk := executor.AttemptKey{RunID: "real-1", StepID: "s_ok", AttemptID: "a1"}
	check(t, m.db.BeginAttempt(ctx, kOk))
	okMetas := publishFiles("real-1", "s_ok", "a1", map[string][]byte{
		"txt":  []byte("good sample"),
		"bin":  {0xff, 0x00, 0xfe},
		"big":  []byte(strings.Repeat("x", workflow.MaxInlineBytes+1)),
		"cred": []byte("secret opaque-private-marker"),
		"gone": []byte("deleted"),
	})
	// Remove the file for gone so Read fails.
	for _, meta := range okMetas {
		if meta.Name == "gone" {
			gonePath, err := artStore.Path(meta)
			check(t, err)
			check(t, os.Remove(gonePath))
		}
	}
	check(t, m.db.FinishAttempt(ctx, kOk, storage.Completed, nil, okMetas))

	// Skip s_skip by condition.
	cp, err := m.db.LoadCheckpoint(ctx, "real-1")
	check(t, err)
	check(t, m.db.FinishConditionalPending(ctx, "real-1", "s_skip", storage.Skipped, cp.LastSequence, storage.ConditionDecision{
		Outcome: storage.ConditionOwnFalse,
		Results: []workflow.ConditionResult{{Ref: "inputs.opt", Test: "present", Match: false}},
	}))

	// Fail s_fail.
	kFail := executor.AttemptKey{RunID: "real-1", StepID: "s_fail", AttemptID: "a2"}
	check(t, m.db.BeginAttempt(ctx, kFail))
	check(t, m.db.FinishAttempt(ctx, kFail, storage.Failed, errors.New("boom"), nil))

	samples, err := r.CopySamples(ctx, CopySamplesRequest{
		ProjectID: proj.ID, WorkflowID: wf.ID, VersionID: wf.VersionID, Digest: rev.Digest, StepID: "consumer", RunID: "real-1",
	})
	check(t, err)
	byExpr := map[string]CopiedSample{}
	for _, s := range samples {
		byExpr[s.Expression] = s
	}
	if !byExpr["steps.s_ok.outputs.txt.content"].Found || byExpr["steps.s_ok.outputs.txt.content"].Text != "good sample" {
		t.Fatalf("txt = %+v", byExpr["steps.s_ok.outputs.txt.content"])
	}
	if byExpr["steps.s_ok.outputs.bin.content"].Found || !strings.Contains(byExpr["steps.s_ok.outputs.bin.content"].Reason, "not text") {
		t.Fatalf("bin = %+v", byExpr["steps.s_ok.outputs.bin.content"])
	}
	if byExpr["steps.s_ok.outputs.big.content"].Found || !strings.Contains(byExpr["steps.s_ok.outputs.big.content"].Reason, "size limit") {
		t.Fatalf("big = %+v", byExpr["steps.s_ok.outputs.big.content"])
	}
	if byExpr["steps.s_ok.outputs.cred.content"].Found || byExpr["steps.s_ok.outputs.cred.content"].Text != "" || !strings.Contains(byExpr["steps.s_ok.outputs.cred.content"].Reason, "credential") {
		t.Fatalf("cred = %+v", byExpr["steps.s_ok.outputs.cred.content"])
	}
	if byExpr["steps.s_ok.outputs.miss.content"].Found || !strings.Contains(byExpr["steps.s_ok.outputs.miss.content"].Reason, "not in this run") {
		t.Fatalf("miss = %+v", byExpr["steps.s_ok.outputs.miss.content"])
	}
	if byExpr["steps.s_ok.outputs.gone.content"].Found || !strings.Contains(byExpr["steps.s_ok.outputs.gone.content"].Reason, "missing or changed") {
		t.Fatalf("gone = %+v", byExpr["steps.s_ok.outputs.gone.content"])
	}
	if !byExpr["steps.s_skip.outputs.out.content"].Found || byExpr["steps.s_skip.outputs.out.content"].Text != "" {
		t.Fatalf("skip = %+v", byExpr["steps.s_skip.outputs.out.content"])
	}
	if byExpr["steps.s_fail.outputs.out.content"].Found || !strings.Contains(byExpr["steps.s_fail.outputs.out.content"].Reason, "did not finish") {
		t.Fatalf("fail = %+v", byExpr["steps.s_fail.outputs.out.content"])
	}

	// CopySamples refuses a test run as source.
	_, tf, err := workflow.FreezeTest(def, frozen, "s_ok", nil, nil)
	check(t, err)
	check(t, m.db.SaveReviewedSnapshot(ctx, vReal.key, "test-src", tf))
	_, err = m.db.StartRun(ctx, "test-src")
	check(t, err)
	if _, err := r.CopySamples(ctx, CopySamplesRequest{
		ProjectID: proj.ID, WorkflowID: wf.ID, VersionID: wf.VersionID, Digest: rev.Digest, StepID: "consumer", RunID: "test-src",
	}); err == nil {
		t.Fatal("CopySamples accepted a test run as source")
	}

	// Loop anchors with previous on round 1 -> Found with empty text; and final_line unlisted value refused.
	// Build a second real run where lp_step ran round 1 with CHANGES and round 2 with PASS.
	defLoop := workflow.Definition{
		Version: 1, Name: "Loop Copy",
		Steps: []workflow.Step{
			{
				ID: "lp_step", Type: workflow.Agent, Agent: "claude", Timeout: time.Minute,
				Prompt: "Loop {{ previous.lp_step.outputs.verdict.content }}",
				Outputs: map[string]workflow.Output{
					"verdict": {Source: workflow.FinalLine, Filename: "v.txt", Required: true, Values: []string{"CHANGES", "PASS"}},
				},
			},
			{
				ID: "after", Type: workflow.Agent, Agent: "claude",
				Prompt: "After {{ steps.lp_step.outputs.verdict.content }}",
			},
		},
		Loops: []workflow.Loop{{ID: "lp", First: "lp_step", Last: "lp_step", Until: workflow.Until{Output: "verdict", Equals: &pass}, MaxRounds: 2}},
	}
	wfL, err := m.SaveWorkflow(ctx, Workflow{Definition: defLoop})
	check(t, err)
	revL, err := m.ReviewWorkflow(ctx, proj.ID, wfL.ID)
	check(t, err)
	check(t, m.ConfirmWorkflow(ctx, proj.ID, wfL.ID, wfL.VersionID, revL.Digest))
	vLoop, err := m.prepare(ctx, proj.ID, wfL.ID, nil, true)
	check(t, err)
	expL, err := workflow.Expand(defLoop)
	check(t, err)
	fL, err := workflow.Freeze(expL, ws, nil)
	check(t, err)
	check(t, m.db.SaveReviewedSnapshot(ctx, vLoop.key, "loop-run", fL))
	_, err = m.db.StartRun(ctx, "loop-run")
	check(t, err)

	publishFL := func(runID, stepID, attID, val string) artifacts.Metadata {
		k := executor.AttemptKey{RunID: runID, StepID: stepID, AttemptID: attID}
		cap, err := artStore.Begin(executor.Attempt{Key: k, Workspace: ws}, map[string]workflow.Output{
			"verdict": {Source: workflow.FinalLine, Filename: "v.txt", Required: true, Values: []string{"CHANGES", "PASS"}},
		})
		check(t, err)
		defer cap.Close()
		outs, err := cap.Publish(artifacts.Input{StepType: workflow.Agent, FinalResponse: artifacts.Text{Value: val}})
		check(t, err)
		return outs[0]
	}
	kL1 := executor.AttemptKey{RunID: "loop-run", StepID: "lp_step", AttemptID: "a1"}
	check(t, m.db.BeginAttempt(ctx, kL1))
	check(t, m.db.FinishAttempt(ctx, kL1, storage.Completed, nil, []artifacts.Metadata{publishFL("loop-run", "lp_step", "a1", "CHANGES")}))

	// After round 1 only: previous on lp_step -> anchor=1 -> Found:true, Text:""!
	prevR1, err := r.CopySamples(ctx, CopySamplesRequest{
		ProjectID: proj.ID, WorkflowID: wfL.ID, VersionID: wfL.VersionID, Digest: revL.Digest, StepID: "lp_step", RunID: "loop-run",
	})
	check(t, err)
	if len(prevR1) != 1 || !prevR1[0].Found || prevR1[0].Text != "" {
		t.Fatalf("round 1 previous = %+v", prevR1)
	}
	// Now finish round 2 with PASS.
	cpL, err := m.db.LoadCheckpoint(ctx, "loop-run")
	check(t, err)
	kL2 := executor.AttemptKey{RunID: "loop-run", StepID: "lp_step-r2", AttemptID: "a2"}
	check(t, m.db.BeginConditionalAttempt(ctx, kL2, cpL.LastSequence, storage.ConditionDecision{
		Outcome: storage.ConditionRun,
		Results: []workflow.ConditionResult{
			{Ref: "steps.lp_step.outputs.verdict.content", Test: "present", Match: true},
			{Ref: "steps.lp_step.outputs.verdict.content", Test: "not_equals", Match: true},
		},
	}))
	check(t, m.db.FinishAttempt(ctx, kL2, storage.Completed, nil, []artifacts.Metadata{publishFL("loop-run", "lp_step-r2", "a2", "PASS")}))

	// Now anchor=2: previous reads round 1 ("CHANGES"), and after-loop steps reads round 2 ("PASS")!
	prevR2, err := r.CopySamples(ctx, CopySamplesRequest{
		ProjectID: proj.ID, WorkflowID: wfL.ID, VersionID: wfL.VersionID, Digest: revL.Digest, StepID: "lp_step", RunID: "loop-run",
	})
	check(t, err)
	if len(prevR2) != 1 || !prevR2[0].Found || prevR2[0].Text != "CHANGES" || prevR2[0].Round != 1 {
		t.Fatalf("round 2 previous = %+v", prevR2)
	}
	afterLoop, err := r.CopySamples(ctx, CopySamplesRequest{
		ProjectID: proj.ID, WorkflowID: wfL.ID, VersionID: wfL.VersionID, Digest: revL.Digest, StepID: "after", RunID: "loop-run",
	})
	check(t, err)
	if len(afterLoop) != 1 || !afterLoop[0].Found || afterLoop[0].Text != "PASS" || afterLoop[0].Round != 2 {
		t.Fatalf("after loop = %+v", afterLoop)
	}

	// Unlisted final_line value in a newer workflow version is refused with Found:false.
	defLoopV2 := defLoop
	defLoopV2.Steps = append([]workflow.Step(nil), defLoop.Steps...)
	defLoopV2.Steps[0].Outputs = map[string]workflow.Output{
		"verdict": {Source: workflow.FinalLine, Filename: "v.txt", Required: true, Values: []string{"CHANGES", "OK"}},
	}
	okVal := "OK"
	defLoopV2.Loops = []workflow.Loop{{ID: "lp", First: "lp_step", Last: "lp_step", Until: workflow.Until{Output: "verdict", Equals: &okVal}, MaxRounds: 2}}
	wfL2, err := m.SaveWorkflow(ctx, Workflow{ID: wfL.ID, VersionID: wfL.VersionID, Definition: defLoopV2})
	check(t, err)
	revL2, err := m.ReviewWorkflow(ctx, proj.ID, wfL2.ID)
	check(t, err)
	check(t, m.ConfirmWorkflow(ctx, proj.ID, wfL2.ID, wfL2.VersionID, revL2.Digest))
	unlisted, err := r.CopySamples(ctx, CopySamplesRequest{
		ProjectID: proj.ID, WorkflowID: wfL2.ID, VersionID: wfL2.VersionID, Digest: revL2.Digest, StepID: "after", RunID: "loop-run",
	})
	check(t, err)
	if len(unlisted) != 1 || unlisted[0].Found || !strings.Contains(unlisted[0].Reason, "no longer listed") {
		t.Fatalf("unlisted final_line = %+v", unlisted)
	}

	// CopySamples works even when the source run's project was deleted (different project on current review).
	ws2, err := filepath.EvalSymlinks(t.TempDir())
	check(t, err)
	proj2, err := m.SaveProject(ctx, storage.Project{Name: "other", Root: ws2})
	check(t, err)
	revLOther, err := m.ReviewWorkflow(ctx, proj2.ID, wfL.ID)
	check(t, err)
	check(t, m.ConfirmWorkflow(ctx, proj2.ID, wfL.ID, wfL2.VersionID, revLOther.Digest))
	check(t, m.RemoveProject(ctx, proj.ID))
	afterDelete, err := r.CopySamples(ctx, CopySamplesRequest{
		ProjectID: proj2.ID, WorkflowID: wfL2.ID, VersionID: wfL2.VersionID, Digest: revLOther.Digest, StepID: "lp_step", RunID: "loop-run",
	})
	check(t, err)
	if len(afterDelete) != 1 || !afterDelete[0].Found || afterDelete[0].Text != "CHANGES" {
		t.Fatalf("after deleted source project = %+v", afterDelete)
	}

	// 4 MiB total cap across multiple copied samples (MaxInlineBytes is 1 MiB, so 4 fit and the 5th exceeds 4 MiB).
	outsCap := map[string]workflow.Output{}
	var refsCap []string
	for i := 0; i < 5; i++ {
		name := fmt.Sprintf("o%02d", i)
		outsCap[name] = workflow.Output{Source: workflow.File, Path: name + ".txt", Filename: name + ".txt"}
		refsCap = append(refsCap, fmt.Sprintf("{{ steps.gen.outputs.%s.content }}", name))
	}
	defCap := workflow.Definition{
		Version: 1, Name: "Cap Flow",
		Steps: []workflow.Step{
			{ID: "gen", Type: workflow.Command, Executable: "/usr/bin/true", Outputs: outsCap},
			{ID: "use", Type: workflow.Agent, Agent: "claude", Prompt: strings.Join(refsCap, " ")},
		},
	}
	wfCap, err := m.SaveWorkflow(ctx, Workflow{Definition: defCap})
	check(t, err)
	revCap, err := m.ReviewWorkflow(ctx, proj2.ID, wfCap.ID)
	check(t, err)
	check(t, m.ConfirmWorkflow(ctx, proj2.ID, wfCap.ID, wfCap.VersionID, revCap.Digest))
	vCap, err := m.prepare(ctx, proj2.ID, wfCap.ID, nil, true)
	check(t, err)
	expCap, err := workflow.Expand(defCap)
	check(t, err)
	fCap, err := workflow.Freeze(expCap, ws, nil)
	check(t, err)
	check(t, m.db.SaveReviewedSnapshot(ctx, vCap.key, "cap-run", fCap))
	_, err = m.db.StartRun(ctx, "cap-run")
	check(t, err)
	kCap := executor.AttemptKey{RunID: "cap-run", StepID: "gen", AttemptID: "a1"}
	check(t, m.db.BeginAttempt(ctx, kCap))
	chunk := []byte(strings.Repeat("a", workflow.MaxInlineBytes))
	capFiles := make(map[string][]byte, 5)
	for i := 0; i < 5; i++ {
		capFiles[fmt.Sprintf("o%02d", i)] = chunk
	}
	metas := publishFiles("cap-run", "gen", "a1", capFiles)
	check(t, m.db.FinishAttempt(ctx, kCap, storage.Completed, nil, metas))
	copiedCap, err := r.CopySamples(ctx, CopySamplesRequest{
		ProjectID: proj2.ID, WorkflowID: wfCap.ID, VersionID: wfCap.VersionID, Digest: revCap.Digest, StepID: "use", RunID: "cap-run",
	})
	check(t, err)
	foundCount, capRefused := 0, 0
	for _, s := range copiedCap {
		if s.Found {
			foundCount++
		} else if strings.Contains(s.Reason, "size limit") {
			capRefused++
		}
	}
	if foundCount != 4 || capRefused != 1 {
		t.Fatalf("4 MiB cap: found=%d capRefused=%d", foundCount, capRefused)
	}
	_ = sha256.Sum256
}
