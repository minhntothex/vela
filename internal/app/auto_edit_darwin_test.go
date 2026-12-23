package app

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/minhntothex/vela/internal/events"
	"github.com/minhntothex/vela/internal/storage"
	"github.com/minhntothex/vela/internal/workflow"
)

const unaskedSentence = "Claude edits files without asking. Later command steps run the edited code with your account's access."

func TestEditWithoutAskingNeedsClaudeWorkspaceWrite(t *testing.T) {
	path := filepath.Join(t.TempDir(), "db")
	m := open(t, path)
	for _, p := range []storage.Profile{
		{Agent: "claude"},
		{Agent: "claude", Permission: "read-only"},
		{Agent: "codex", Permission: "workspace-write"},
	} {
		p.Name, p.EditWithoutAsking = "Writer", true
		if _, err := m.SaveProfile(t.Context(), p); !errors.Is(err, errAutoEdit) {
			t.Fatalf("%s %q: %v", p.Agent, p.Permission, err)
		}
	}
	saved, err := m.SaveProfile(t.Context(), storage.Profile{Name: "Writer", Agent: "claude", Permission: "workspace-write"})
	check(t, err)
	data, err := json.Marshal(saved)
	check(t, err)
	if strings.Contains(string(data), "editWithoutAsking") {
		t.Fatalf("an unset option is stored: %s", data)
	}

	// A profile stored without the field keeps the review over a reopen.
	project, err := m.SaveProject(t.Context(), storage.Project{Name: "Demo", Root: t.TempDir()})
	check(t, err)
	check(t, m.SelectProject(t.Context(), project.ID))
	w, err := m.ImportWorkflow(t.Context(), "version: 1\nname: a\nsteps: [{id: plan, type: agent, agent: claude, profile: Writer, prompt: plan}]")
	check(t, err)
	before, err := m.ReviewWorkflow(t.Context(), project.ID, w.ID)
	check(t, err)
	check(t, m.ConfirmWorkflow(t.Context(), project.ID, w.ID, w.VersionID, before.Digest))
	check(t, m.db.Close())
	m = open(t, path)
	after, err := m.ReviewWorkflow(t.Context(), project.ID, w.ID)
	check(t, err)
	if !after.Trusted || after.Digest != before.Digest {
		t.Fatalf("review lost on reopen: trusted %v", after.Trusted)
	}
	profiles, err := m.ListProfiles(t.Context())
	check(t, err)
	if len(profiles) != 1 || profiles[0].EditWithoutAsking {
		t.Fatalf("a missing field is not off: %+v", profiles)
	}

	saved.EditWithoutAsking = true
	_, err = m.SaveProfile(t.Context(), saved)
	check(t, err)
	changed, err := m.ReviewWorkflow(t.Context(), project.ID, w.ID)
	check(t, err)
	if changed.Trusted || changed.Digest == before.Digest {
		t.Fatal("changing the option kept the review")
	}
}

func TestProtectedPaths(t *testing.T) {
	context := func(path string) map[string]workflow.ContextReference {
		return map[string]workflow.ContextReference{"c": {Path: path}}
	}
	got := protectedPaths(workflow.Definition{Steps: []workflow.Step{
		{ID: "a", PromptFile: "a.md"}, {ID: "b"}, {ID: "c", PromptFile: "c.md", Disabled: true},
	}}, workflow.Frozen{Context: context("now.md")}, &workflow.Frozen{Context: context("then.md")})
	if want := []string{"a.md", "c.md", "now.md", "then.md"}; !slices.Equal(got, want) {
		t.Fatalf("protected = %q, want %q", got, want)
	}
}

func TestEditWithoutAskingRun(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
	defer cancel()
	root := t.TempDir()
	for _, name := range []string{"prompt.md", "context.md", "demo"} {
		check(t, os.WriteFile(filepath.Join(root, name), []byte("sample {{ inputs.task }}"), 0600))
	}
	r, req := runFixtureAt(t, ctx, `version: 1
name: Unasked edits
inputs:
  task: {type: string, required: true}
steps:
  - id: implement
    type: agent
    agent: claude
    profile: Writer
    prompt_file: prompt.md
  - id: after
    type: command
    executable: "true"
`, storage.Project{Root: root, ContextFiles: map[string]string{"rules": "context.md"}}, t.TempDir())
	execs := NewExecutions(r.m, r.store, events.NewHub(events.HubConfig{}))
	AttachExecutionHub(r, execs)
	t.Cleanup(func() { ShutdownExecutions(execs) })

	bin := filepath.Join(t.TempDir(), "claude")
	check(t, os.WriteFile(bin, []byte(`#!/bin/sh
set -eu
read -r input
case "$*" in
  *"--permission-mode manual --permission-prompts host --permission-prompt-tool stdio"*) ;;
  *) exit 5;;
esac
`+fakeInit+`write() {
  echo '{"type":"control_request","request_id":"'"$1"'","request":{"subtype":"can_use_tool","tool_name":"Write","input":{"file_path":"'"$2"'","content":"PRIVATE_CONTENT"}}}'
  read -r reply
  case "$reply" in *'"behavior":"'"$3"'"'*) ;; *) exit 3;; esac
}
write one demo allow
write two notes/new.md allow
write three opaque-private-marker.txt allow
write four prompt.md deny
write five context.md deny
echo '{"type":"result","session_id":"s","subtype":"success","is_error":false,"result":"done"}'
`), 0700))
	profile, err := r.m.SaveProfile(ctx, storage.Profile{Name: "Writer", Agent: "claude", Executable: bin, Permission: "workspace-write"})
	check(t, err)

	const model = " · Model: CLI default · Effort: CLI default"
	const off = "Claude Code · workspace-write · read and edit tools, asks before writing" + model + ". " + noteDenied
	const on = "Claude Code · workspace-write · read and edit tools" + model + ". " + unaskedSentence + " " + noteDenied
	review := func() {
		t.Helper()
		v, err := r.m.ReviewWorkflow(ctx, req.ProjectID, req.WorkflowID)
		check(t, err)
		req.Digest = v.Digest
		check(t, r.m.ConfirmWorkflow(ctx, req.ProjectID, req.WorkflowID, req.VersionID, req.Digest))
	}
	set := func(value bool) {
		t.Helper()
		profile.EditWithoutAsking = value
		profile, err = r.m.SaveProfile(ctx, profile)
		check(t, err)
	}
	preview := func(want string) RunPreview {
		t.Helper()
		p, err := r.PreviewRun(ctx, req)
		check(t, err)
		if p.Steps[0].Policy != want || strings.Contains(p.Steps[1].Policy, "without asking") {
			t.Fatalf("policies = %q, %q", p.Steps[0].Policy, p.Steps[1].Policy)
		}
		return p
	}

	review()
	preview(off)
	set(true)
	if _, err := r.PreviewRun(ctx, req); !errors.Is(err, ErrReviewRequired) {
		t.Fatalf("preview after turning the option on: %v", err)
	}
	review()
	var confirmed []string
	accept := true
	r.confirm = func(_ context.Context, _ Review, p RunPreview, start bool) bool {
		if !start {
			return true // reading the prompt and context files
		}
		confirmed = append(confirmed, p.Steps[0].Policy)
		return accept
	}
	run, err := r.StartRun(ctx, preview(on).Token)
	check(t, err)
	if len(confirmed) != 1 || confirmed[0] != on {
		t.Fatalf("confirmation showed %q", confirmed)
	}

	// Only the prompt and context files wait for an answer.
	for _, want := range []struct{ id, reason string }{{"four", "Write prompt.md"}, {"five", "Write context.md"}} {
		for {
			items, err := r.PermissionInteractions(ctx, run.ID)
			check(t, err)
			i := slices.IndexFunc(items, func(v PermissionInteraction) bool { return v.Interactive })
			if i >= 0 {
				if items[i].RequestID != want.id || items[i].Reason != want.reason {
					t.Fatalf("asked for %q %q", items[i].RequestID, items[i].Reason)
				}
				if want.id == "five" {
					check(t, r.PauseRun(ctx, run.ID))
				}
				check(t, r.RespondPermission(ctx, PermissionResponseRequest{RunID: run.ID, PermissionID: items[i].ID}))
				break
			}
			check(t, ctx.Err())
			time.Sleep(15 * time.Millisecond)
		}
	}
	paused := waitRunSettled(t, ctx, r, execs, run.ID)
	if paused.Status != storage.Paused {
		t.Fatalf("status = %s", paused.Status)
	}

	detail, err := r.m.db.LoadRunDetail(ctx, run.ID)
	check(t, err)
	export, err := execs.ExportAttemptLogs(ctx, LogExportRequest{
		RunID: run.ID, StepID: "implement", AttemptID: detail.Steps[0].Attempts[0].ID, Format: "text",
	})
	check(t, err)
	for _, line := range []string{"Write demo", "Write notes/new.md", "Write [REDACTED].txt"} {
		if strings.Count(export.Content, "Allowed without asking: "+line) != 1 {
			t.Errorf("log lacks %q: %q", line, export.Content)
		}
	}
	if strings.Count(export.Content, "Allowed without asking") != 3 ||
		strings.Contains(export.Content, "PRIVATE_CONTENT") || strings.Contains(export.Content, "opaque-private-marker") {
		t.Errorf("unexpected log: %q", export.Content)
	}

	// Rerun and run again show the current option, after a new review. Resume
	// shows what the finished step ran with.
	checkpoint, err := r.m.db.LoadCheckpoint(ctx, run.ID)
	check(t, err)
	continuations := []func() error{
		func() error { _, err := r.ResumeRun(ctx, run.ID); return err },
		func() error {
			_, err := r.RerunFromStep(ctx, LinkedRerunRequest{ParentRunID: run.ID, StepID: "implement", Sequence: checkpoint.LastSequence})
			return err
		},
		func() error { _, err := r.RunAgain(ctx, run.ID); return err },
	}
	accept = false
	for _, value := range []bool{false, true} {
		set(value)
		want := off
		if value {
			want = on
		}
		for _, next := range continuations {
			if err := next(); !errors.Is(err, ErrReviewRequired) {
				t.Fatalf("continuation without review: %v", err)
			}
		}
		review()
		for i, next := range continuations {
			confirmed = nil
			shown := want
			if i == 0 {
				shown = on
			}
			if err := next(); err == nil || len(confirmed) != 1 || confirmed[0] != shown {
				t.Fatalf("continuation %d showed %q: %v", i, confirmed, err)
			}
		}
	}

	// A stored row that keeps the option without write permission ignores it.
	profile.Permission, profile.EditWithoutAsking = "read-only", true
	profile, err = r.m.db.PutProfile(ctx, profile)
	check(t, err)
	review()
	preview("Claude Code · read-only · tools disabled" + model)
}

func TestCodexIgnoresEditWithoutAsking(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "codex")
	check(t, os.WriteFile(bin, []byte("#!/bin/sh\n"), 0700))
	l := &launchPlan{adapters: stepAdapters{}, binaries: map[string]os.FileInfo{}}
	row, err := l.configure(workflow.Step{ID: "a", Type: workflow.Agent, Agent: "codex", Profile: "Writer"}, storage.Profile{
		Name: "Writer", Agent: "codex", Executable: bin, Permission: "workspace-write", EditWithoutAsking: true,
	}, false)
	check(t, err)
	if want := "Codex · workspace-write · Model: CLI default · Effort: CLI default. " + notePersonal; row.Policy != want {
		t.Fatalf("policy = %q", row.Policy)
	}
}
