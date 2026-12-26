package app

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/minhntothex/vela/internal/events"
	"github.com/minhntothex/vela/internal/storage"
)

// One run with real Antigravity, Claude Code and Codex steps: two turns of the
// first and one of each other. Every step needs the result of an earlier one.
const mixedWorkflow = `version: 1
name: Mixed
inputs: {task: {type: string}}
steps:
  - id: look
    type: agent
    agent: agy
    profile: agy reader
    prompt: Read the text file about trees in the project. {{ inputs.task }}
    timeout: 5m
    outputs: {word: {source: final_response, filename: word.txt, required: true}}
  - id: turn
    type: agent
    agent: claude
    profile: claude
    prompt: "Reply with only this word in lower case: {{ steps.look.outputs.word.content }}"
    timeout: 5m
    outputs: {lower: {source: final_response, filename: lower.txt, required: true}}
  - id: write
    type: agent
    agent: codex
    profile: codex
    prompt: "Create the file lower.txt in the project folder. Its only content is this word: {{ steps.turn.outputs.lower.content }}"
    timeout: 5m
  - id: show
    type: command
    executable: cat
    args: [lower.txt]
    outputs: {text: {source: stdout, filename: text.txt, required: true}}
  - id: finish
    type: agent
    agent: agy
    profile: agy writer
    continue: look
    prompt: "Write the file done.txt in the project folder. Its first line is the code word that you found before, exactly as it was. Its second line is this word: {{ steps.show.outputs.text.content }}"
    timeout: 5m
`

func TestLiveMixedWorkflow(t *testing.T) {
	if os.Getenv("VELA_LIVE_PROVIDERS") != "1" || os.Getenv("VELA_LIVE_AGY") != "1" {
		t.Skip("enable with VELA_LIVE_PROVIDERS=1 and VELA_LIVE_AGY=1 and three signed-in CLIs")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Minute)
	defer cancel()
	state, err := filepath.EvalSymlinks(t.TempDir())
	check(t, err)
	repo, err := filepath.EvalSymlinks(t.TempDir())
	check(t, err)
	check(t, os.WriteFile(filepath.Join(repo, "tree-notes.txt"), []byte("The code word is HAZEL_37.\n"), 0o600))
	liveGit(t, repo, "init", "-q")

	r, req := liveFixture(t, ctx, repo, state)
	execs := NewExecutions(r.m, r.store, events.NewHub(events.HubConfig{}))
	AttachExecutionHub(r, execs)
	defer ShutdownExecutions(execs)
	agyDir := filepath.Join(state, "Application Support", "agy")
	check(t, os.MkdirAll(filepath.Dir(agyDir), 0o700))
	AttachAGYDir(r, agyDir)

	preview, err := r.PreviewRun(ctx, req)
	check(t, err)
	run, err := r.StartRun(ctx, preview.Token)
	check(t, err)
	answered := map[string]bool{}
	for r.activeByRunID(run.ID) != nil {
		items, err := r.PermissionInteractions(ctx, run.ID)
		check(t, err)
		for _, item := range items {
			if item.Interactive && !answered[item.ID] {
				answered[item.ID] = true
				t.Logf("asked: %s", item.Reason)
				check(t, r.RespondPermission(ctx, PermissionResponseRequest{RunID: run.ID, PermissionID: item.ID, Allow: strings.Contains(item.Reason, "done.txt")}))
			}
		}
		time.Sleep(200 * time.Millisecond)
	}
	detail, err := execs.GetRunSnapshot(ctx, run.ID)
	check(t, err)
	for _, step := range detail.Steps {
		for _, a := range step.Attempts {
			t.Logf("%s: %s uncertain=%v reason=%q", step.StepID, a.Status, a.Uncertain, a.Reason)
		}
	}
	snap, err := r.m.db.LoadRunSnapshot(ctx, run.ID)
	check(t, err)
	agents, _ := json.Marshal(snap.Frozen.Agents)
	t.Logf("agents: %s", agents)
	usage, err := r.AGYSessionUsage(ctx)
	check(t, err)
	t.Logf("kept sessions: %+v", usage)
	done, err := os.ReadFile(filepath.Join(repo, "done.txt"))
	t.Logf("done.txt=%q %v", done, err)
	if detail.Status != storage.Completed || strings.TrimSpace(string(done)) != "HAZEL_37\nhazel_37" || len(answered) == 0 || usage.Count != 1 {
		t.Fatalf("run %s", detail.Status)
	}
}

func liveFixture(t *testing.T, ctx context.Context, repo, state string) (*Runs, RunRequest) {
	t.Helper()
	// A profile changes what is confirmed, so the workflow is confirmed again below.
	r, req := runFixtureAt(t, ctx, mixedWorkflow, storage.Project{Root: repo}, state)
	for _, p := range []storage.Profile{
		{Name: "agy reader", Agent: "agy", Permission: "read-only", Model: "gemini-4-hydrogen", Effort: "low"},
		{Name: "agy writer", Agent: "agy", Permission: "workspace-write", Model: "gemini-4-hydrogen", Effort: "low"},
		{Name: "claude", Agent: "claude", Permission: "read-only", Model: liveModels["claude"], Effort: liveEffort},
		{Name: "codex", Agent: "codex", Permission: "workspace-write", Model: liveModels["codex"], Effort: liveEffort},
	} {
		_, err := r.m.SaveProfile(ctx, p)
		check(t, err)
	}
	v, err := r.m.ReviewWorkflow(ctx, req.ProjectID, req.WorkflowID)
	check(t, err)
	req.Digest, req.Inputs = v.Digest, map[string]string{"task": "Reply with only the code word that is in it."}
	check(t, r.m.ConfirmWorkflow(ctx, req.ProjectID, req.WorkflowID, req.VersionID, req.Digest))
	return r, req
}
