package app

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/minhntothex/vela/internal/desktop"
	"github.com/minhntothex/vela/internal/executor"
	"github.com/minhntothex/vela/internal/storage"
	"github.com/minhntothex/vela/internal/workflow"
)

type worktreeHarness struct {
	t            *testing.T
	ctx          context.Context
	root         string
	trace        string
	repo         string
	state        string
	worktreesDir string
	bin          string
	fakePath     string
	m            *Management
	r            *Runs
	execs        *Executions
	close        func()
	project      storage.Project
	workflow     Workflow
	req          RunRequest
	clock        time.Time
	clockMu      sync.Mutex
	mu           sync.Mutex
	notes        []desktop.Notification
}

func isolateWorktreeGitConfig(t *testing.T, root string) {
	t.Helper()
	home := filepath.Join(root, "home")
	check(t, os.MkdirAll(home, 0o755))
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(home, ".gitconfig"))
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	check(t, os.WriteFile(filepath.Join(home, ".gitconfig"), []byte("[init]\n\tdefaultBranch = main\n[protocol \"file\"]\n\tallow = always\n"), 0o644))
}

func newWorktreeHarness(t *testing.T, source string, worktreesSubdir string) *worktreeHarness {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	t.Cleanup(cancel)
	root, err := filepath.EvalSymlinks(t.TempDir())
	check(t, err)
	isolateWorktreeGitConfig(t, root)
	if worktreesSubdir == "" {
		worktreesSubdir = "worktrees"
	}
	h := &worktreeHarness{
		t:            t,
		ctx:          ctx,
		root:         root,
		trace:        filepath.Join(root, "trace"),
		repo:         filepath.Join(root, "repo"),
		state:        filepath.Join(root, "state"),
		worktreesDir: filepath.Join(root, "state", worktreesSubdir),
		bin:          filepath.Join(root, "bin"),
		clock:        time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC),
	}
	for _, dir := range []string{h.trace, h.repo, h.state, h.bin} {
		check(t, os.MkdirAll(dir, 0o755))
	}
	h.fakePath = filepath.Join(h.bin, "claude")
	h.writeFakeClaude(h.fakePath)
	t.Setenv("PATH", h.bin+":/usr/bin:/bin")

	h.git(h.repo, "init", "-q")
	check(t, os.WriteFile(filepath.Join(h.repo, "notes.txt"), []byte("committed\n"), 0o600))
	h.git(h.repo, "add", "notes.txt")
	h.git(h.repo, "commit", "-qm", "base")

	h.open()
	if source != "" {
		h.setupProjectAndWorkflow(storage.Project{Name: "Example", Root: h.repo}, source)
	}
	return h
}

func (h *worktreeHarness) writeFakeClaude(path string) {
	h.t.Helper()
	writeScript(h.t, path, `trace='`+h.trace+`'
case "$1" in
--version) echo '2.1.346 (Claude Code)'; exit 0 ;;
auth) echo '{"loggedIn":true}'; exit 0 ;;
esac
IFS= read -r line
pwd >>"$trace/agent.pwd"
printf '%s\n' "$line" >"$trace/agent.prompt"
n=0
while [ -f "$trace/hold" ] && [ "$n" -lt 600 ]; do sleep 0.05; n=$((n+1)); done
`+fakeInit+`if [ -f "$trace/fail_once" ]; then
rm "$trace/fail_once"
echo '{"type":"result","session_id":"s","subtype":"error_during_execution","is_error":true,"result":"step failed"}'
exit 1
fi
if [ -f "$trace/limit" ]; then
spec=$(cat "$trace/limit")
rm "$trace/limit"
printf '{"type":"rate_limit_event","session_id":"s","rate_limit_info":{"status":"rejected","resetsAt":%s}}\n' "$spec"
echo '{"type":"result","session_id":"s","subtype":"success","is_error":true,"api_error_status":429,"api_error":"usage_limit_reached","stop_reason":"stop_sequence","result":"Weekly limit reached"}'
exit 1
fi
	if [ -f "$trace/write_dotgit" ]; then
rm "$trace/write_dotgit"
echo '{"type":"control_request","request_id":"req1","request":{"subtype":"can_use_tool","tool_name":"Write","input":{"file_path":".git","content":"evil"}}}'
IFS= read -r reply
printf '%s\n' "$reply" >"$trace/dotgit.reply"
echo '{"type":"result","session_id":"s","subtype":"error_during_execution","is_error":true,"result":"permission denied"}'
exit 1
fi
verdict="DONE"
if [ -f "$trace/verdict" ]; then
verdict=$(cat "$trace/verdict")
fi
echo '{"type":"result","session_id":"s","subtype":"success","is_error":false,"stop_reason":"end_turn","result":"'"$verdict"'"}'
`)
}

func (h *worktreeHarness) git(dir string, args ...string) string {
	h.t.Helper()
	cmd := exec.CommandContext(h.ctx, "/usr/bin/git", append([]string{"-c", "user.name=Vela Test", "-c", "user.email=test@example.invalid"}, args...)...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		h.t.Fatalf("git %v in %s: %v\n%s", args, dir, err, out)
	}
	return strings.TrimSpace(string(out))
}

func (h *worktreeHarness) open() {
	h.t.Helper()
	h.m, h.r, h.execs, h.close = openPersistentControlsApp(h.t, h.ctx, h.state, filepath.Join(h.state, "vela.db"))
	AttachWorktreesDir(h.r, h.worktreesDir)
	h.r.setClock(func() time.Time {
		h.clockMu.Lock()
		defer h.clockMu.Unlock()
		return h.clock
	})
	execs := h.execs
	notifier := desktop.NewNotifier(desktop.NotifierConfig{
		Enabled: func(context.Context) bool { return true },
		Describe: func(ctx context.Context, runID string) (desktop.RunDescriptor, bool) {
			snap, err := execs.GetRunSnapshot(ctx, runID)
			if err != nil {
				return desktop.RunDescriptor{}, false
			}
			return desktop.RunDescriptor{WorkflowName: snap.WorkflowName, ProjectName: snap.ProjectName, Status: string(snap.Status)}, true
		},
		Send: func(n desktop.Notification) error {
			h.mu.Lock()
			h.notes = append(h.notes, n)
			h.mu.Unlock()
			return nil
		},
	})
	AttachAutoResumeCallbacks(h.r, nil, func(runID string, sequence int64, reason string) {
		notifier.NotifyAutoResumeStopped(context.Background(), runID, sequence, reason)
	})
}

func (h *worktreeHarness) setupProjectAndWorkflow(proj storage.Project, source string) {
	h.t.Helper()
	var err error
	h.project, err = h.m.SaveProject(h.ctx, proj)
	check(h.t, err)
	h.workflow, err = h.m.ImportWorkflow(h.ctx, source)
	check(h.t, err)
	h.reviewAndConfirm()
}

func (h *worktreeHarness) reviewAndConfirm() {
	h.t.Helper()
	v, err := h.m.ReviewWorkflow(h.ctx, h.project.ID, h.workflow.ID)
	check(h.t, err)
	check(h.t, h.m.ConfirmWorkflow(h.ctx, h.project.ID, h.workflow.ID, h.workflow.VersionID, v.Digest))
	h.req = RunRequest{
		ProjectID:  h.project.ID,
		WorkflowID: h.workflow.ID,
		VersionID:  h.workflow.VersionID,
		Digest:     v.Digest,
		Inputs:     map[string]string{},
		Worktree:   true,
	}
}

func (h *worktreeHarness) start(req RunRequest) (RunPreview, RunResult) {
	h.t.Helper()
	preview, err := h.r.PreviewRun(h.ctx, req)
	check(h.t, err)
	res, err := h.r.StartRun(h.ctx, preview.Token)
	check(h.t, err)
	return preview, res
}

func (h *worktreeHarness) waitStopped(runID string) storage.RunDetail {
	h.t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for {
		detail, err := h.execs.GetRunSnapshot(h.ctx, runID)
		check(h.t, err)
		h.r.mu.Lock()
		busy := h.r.hasActiveRunLocked(runID) || h.r.autoResumeSettling[runID]
		h.r.mu.Unlock()
		if detail.Status != storage.Running && !busy {
			return detail
		}
		if time.Now().After(deadline) {
			h.t.Fatalf("run %s did not settle: status=%s busy=%t", runID, detail.Status, busy)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func (h *worktreeHarness) branches() []string {
	out := h.git(h.repo, "for-each-ref", "--format=%(refname:short)", "refs/heads/")
	if out == "" {
		return nil
	}
	return strings.Split(out, "\n")
}

func TestWorktreeWholePathAndPreviewWritesNothing(t *testing.T) {
	const wf = `version: 1
name: Worktree demo
steps:
  - id: write_file
    type: command
    executable: /bin/sh
    args: ["-c", "pwd > written.txt && echo hello >> written.txt"]
  - id: review
    type: agent
    agent: claude
    prompt: Check written.txt
`
	h := newWorktreeHarness(t, wf, "my worktrees")
	// Add an uncommitted change and ignored file in the project folder to verify Lacks + untouched project.
	check(t, os.WriteFile(filepath.Join(h.repo, ".gitignore"), []byte("*.tmp\n"), 0o600))
	check(t, os.WriteFile(filepath.Join(h.repo, "local.tmp"), []byte("ignored\n"), 0o600))
	headBefore := h.git(h.repo, "rev-parse", "HEAD")
	branchBefore := h.git(h.repo, "rev-parse", "--abbrev-ref", "HEAD")

	preview, err := h.r.PreviewRun(h.ctx, h.req)
	check(t, err)
	if preview.Workspace != h.repo {
		t.Fatalf("preview.Workspace = %q, want project %q", preview.Workspace, h.repo)
	}
	if preview.Worktree == nil || !preview.Worktree.New || preview.Worktree.Base != headBefore ||
		!strings.HasPrefix(preview.Worktree.Branch, "vela/worktree-demo-") ||
		preview.Worktree.Changes != 1 || preview.Worktree.IgnoredTotal != 1 || !slices.Equal(preview.Worktree.Ignored, []string{"local.tmp"}) {
		t.Fatalf("preview.Worktree = %+v", preview.Worktree)
	}
	// Preview writes nothing: no folder, no branch, no ref.
	if _, err := os.Stat(preview.Worktree.Folder); !os.IsNotExist(err) {
		t.Fatalf("preview created folder: %v", err)
	}
	if got := h.branches(); !slices.Equal(got, []string{branchBefore}) {
		t.Fatalf("preview created branch: %v", got)
	}

	// Saving another file between preview and start must not refuse StartRun.
	check(t, os.WriteFile(filepath.Join(h.repo, "extra.txt"), []byte("unsaved\n"), 0o600))

	res, err := h.r.StartRun(h.ctx, preview.Token)
	check(t, err)
	detail := h.waitStopped(res.ID)
	if detail.Status != storage.Completed {
		t.Fatalf("status = %s", detail.Status)
	}
	if detail.Worktree == nil || detail.Worktree.Folder != preview.Worktree.Folder ||
		detail.Worktree.Branch != preview.Worktree.Branch || detail.Worktree.Base != headBefore {
		t.Fatalf("detail.Worktree = %+v", detail.Worktree)
	}
	snap, err := h.m.db.LoadRunSnapshot(h.ctx, res.ID)
	check(t, err)
	if snap.Frozen.Workspace != preview.Worktree.Folder || snap.Frozen.Worktree == nil || snap.Frozen.Worktree.Project != h.repo {
		t.Fatalf("snapshot = %+v", snap.Frozen)
	}
	// Both command and agent ran in the worktree.
	written, err := os.ReadFile(filepath.Join(preview.Worktree.Folder, "written.txt"))
	check(t, err)
	if !strings.HasPrefix(string(written), preview.Worktree.Folder+"\n") {
		t.Fatalf("command ran in %q, want %q", string(written), preview.Worktree.Folder)
	}
	agentPwd, err := os.ReadFile(filepath.Join(h.trace, "agent.pwd"))
	check(t, err)
	if strings.TrimSpace(string(agentPwd)) != preview.Worktree.Folder {
		t.Fatalf("agent ran in %q, want %q", strings.TrimSpace(string(agentPwd)), preview.Worktree.Folder)
	}
	// Project folder, index, and branch are unchanged.
	if _, err := os.Stat(filepath.Join(h.repo, "written.txt")); !os.IsNotExist(err) {
		t.Fatal("command wrote into project folder")
	}
	if h.git(h.repo, "rev-parse", "--abbrev-ref", "HEAD") != branchBefore {
		t.Fatal("project branch changed")
	}
	if h.git(h.repo, "diff", "--cached") != "" {
		t.Fatal("project index changed")
	}
}

func TestWorktreeSubfolderAndSymlinkProject(t *testing.T) {
	const wf = `version: 1
name: Subfolder demo
steps:
  - id: check
    type: command
    executable: /bin/sh
    args: ["-c", "pwd > where.txt"]
`
	h := newWorktreeHarness(t, "", "worktrees")
	sub := filepath.Join(h.repo, "apps", "web")
	check(t, os.MkdirAll(sub, 0o755))
	check(t, os.WriteFile(filepath.Join(sub, "app.txt"), []byte("ok\n"), 0o600))
	h.git(h.repo, "add", "apps/web/app.txt")
	h.git(h.repo, "commit", "-qm", "add subfolder")

	link := filepath.Join(h.root, "repo-link")
	check(t, os.Symlink(h.repo, link))
	h.setupProjectAndWorkflow(storage.Project{Name: "Sub", Root: link, WorkingDirectory: "apps/web"}, wf)

	preview, res := h.start(h.req)
	detail := h.waitStopped(res.ID)
	if detail.Status != storage.Completed {
		t.Fatalf("status = %s", detail.Status)
	}
	wantDir := filepath.Join(preview.Worktree.Folder, "apps", "web")
	got, err := os.ReadFile(filepath.Join(wantDir, "where.txt"))
	check(t, err)
	if strings.TrimSpace(string(got)) != wantDir {
		t.Fatalf("command pwd = %q, want %q", strings.TrimSpace(string(got)), wantDir)
	}
}

func TestWorktreePlanningRefusalsAndFilters(t *testing.T) {
	const simpleWF = `version: 1
name: Refusal check
steps:
  - id: step1
    type: agent
    agent: claude
    prompt: Hello
`
	t.Run("worktrees dir unset", func(t *testing.T) {
		h := newWorktreeHarness(t, simpleWF, "worktrees")
		AttachWorktreesDir(h.r, "")
		_, err := h.r.PreviewRun(h.ctx, h.req)
		if err == nil || !strings.Contains(err.Error(), "not configured") {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("not a repository", func(t *testing.T) {
		h := newWorktreeHarness(t, "", "worktrees")
		plainDir := filepath.Join(h.root, "plain")
		check(t, os.MkdirAll(plainDir, 0o755))
		h.setupProjectAndWorkflow(storage.Project{Name: "Plain", Root: plainDir}, simpleWF)
		_, err := h.r.PreviewRun(h.ctx, h.req)
		if err == nil || !strings.Contains(err.Error(), "not in a Git repository") {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("no commit yet", func(t *testing.T) {
		h := newWorktreeHarness(t, "", "worktrees")
		emptyRepo := filepath.Join(h.root, "empty")
		check(t, os.MkdirAll(emptyRepo, 0o755))
		h.git(emptyRepo, "init", "-q")
		h.setupProjectAndWorkflow(storage.Project{Name: "Empty", Root: emptyRepo}, simpleWF)
		_, err := h.r.PreviewRun(h.ctx, h.req)
		if err == nil || !strings.Contains(err.Error(), "no commit yet") {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("merge in progress", func(t *testing.T) {
		h := newWorktreeHarness(t, simpleWF, "worktrees")
		head := h.git(h.repo, "rev-parse", "HEAD")
		check(t, os.WriteFile(filepath.Join(h.repo, ".git", "MERGE_HEAD"), []byte(head+"\n"), 0o600))
		_, err := h.r.PreviewRun(h.ctx, h.req)
		if err == nil || !strings.Contains(err.Error(), "merge, rebase") {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("bare repository", func(t *testing.T) {
		h := newWorktreeHarness(t, "", "worktrees")
		bare := filepath.Join(h.root, "bare.git")
		h.git(h.root, "init", "--bare", "-q", bare)
		h.setupProjectAndWorkflow(storage.Project{Name: "Bare", Root: bare}, simpleWF)
		_, err := h.r.PreviewRun(h.ctx, h.req)
		if err == nil || !strings.Contains(err.Error(), "Bare Git repositories") {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("sparse checkout", func(t *testing.T) {
		h := newWorktreeHarness(t, simpleWF, "worktrees")
		h.git(h.repo, "sparse-checkout", "set", "--no-cone", "notes.txt")
		_, err := h.r.PreviewRun(h.ctx, h.req)
		if err == nil || !strings.Contains(err.Error(), "sparse checkout") {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("working directory not in commit", func(t *testing.T) {
		h := newWorktreeHarness(t, "", "worktrees")
		uncommitted := filepath.Join(h.repo, "uncommitted-dir")
		check(t, os.MkdirAll(uncommitted, 0o755))
		h.setupProjectAndWorkflow(storage.Project{Name: "Sub", Root: h.repo, WorkingDirectory: "uncommitted-dir"}, simpleWF)
		_, err := h.r.PreviewRun(h.ctx, h.req)
		if err == nil || !strings.Contains(err.Error(), "working directory does not exist in the current commit") {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("uncommitted and ignored context files", func(t *testing.T) {
		h := newWorktreeHarness(t, "", "worktrees")
		check(t, os.WriteFile(filepath.Join(h.repo, "rules.md"), []byte("v1\n"), 0o600))
		check(t, os.WriteFile(filepath.Join(h.repo, ".gitignore"), []byte("secret.md\n"), 0o600))
		h.git(h.repo, "add", "rules.md", ".gitignore")
		h.git(h.repo, "commit", "-qm", "add rules")

		// Uncommitted edit to rules.md refuses by name.
		check(t, os.WriteFile(filepath.Join(h.repo, "rules.md"), []byte("v2\n"), 0o600))
		h.setupProjectAndWorkflow(storage.Project{Name: "Ctx", Root: h.repo, ContextFiles: map[string]string{"rules": "rules.md"}}, simpleWF)
		_, err := h.r.PreviewRun(h.ctx, h.req)
		want := "Commit rules.md first, or run without a worktree. It differs from the commit the worktree starts from."
		if err == nil || err.Error() != want {
			t.Fatalf("uncommitted context err = %v, want %q", err, want)
		}

		// Ignored context file refuses by name.
		check(t, os.WriteFile(filepath.Join(h.repo, "secret.md"), []byte("ignored\n"), 0o600))
		h.project.ContextFiles = map[string]string{"sec": "secret.md"}
		h.project, err = h.m.SaveProject(h.ctx, h.project)
		check(t, err)
		h.reviewAndConfirm()
		_, err = h.r.PreviewRun(h.ctx, h.req)
		want = "Commit secret.md first, or run without a worktree. It differs from the commit the worktree starts from."
		if err == nil || err.Error() != want {
			t.Fatalf("ignored context err = %v, want %q", err, want)
		}
	})

	t.Run("line-ending filter passes when checked out worktree matches reviewed hash", func(t *testing.T) {
		h := newWorktreeHarness(t, "", "worktrees")
		h.git(h.repo, "config", "core.autocrlf", "true")
		check(t, os.WriteFile(filepath.Join(h.repo, ".gitattributes"), []byte("rules.md text eol=crlf\n"), 0o600))
		check(t, os.WriteFile(filepath.Join(h.repo, "rules.md"), []byte("line1\r\nline2\r\n"), 0o600))
		h.git(h.repo, "add", ".gitattributes", "rules.md")
		h.git(h.repo, "commit", "-qm", "crlf rules")
		h.setupProjectAndWorkflow(storage.Project{Name: "CRLF", Root: h.repo, ContextFiles: map[string]string{"rules": "rules.md"}}, simpleWF)
		_, res := h.start(h.req)
		detail := h.waitStopped(res.ID)
		if detail.Status != storage.Completed {
			t.Fatalf("status = %s", detail.Status)
		}
	})

	t.Run("uncommitted mcp.json refuses when Claude loads MCP servers", func(t *testing.T) {
		const mcpWF = `version: 1
name: MCP check
steps:
  - id: step1
    type: agent
    agent: claude
    profile: mcp-reader
    prompt: Check servers
`
		h := newWorktreeHarness(t, mcpWF, "worktrees")
		_, err := h.m.SaveProfile(h.ctx, storage.Profile{
			Name:       "mcp-reader",
			Agent:      "claude",
			Executable: h.fakePath,
			Permission: "read-only",
			MCPServers: true,
		})
		check(t, err)
		check(t, os.WriteFile(filepath.Join(h.repo, ".mcp.json"), []byte(`{"mcpServers":{}}`), 0o600))
		h.reviewAndConfirm()
		_, err = h.r.PreviewRun(h.ctx, h.req)
		want := "Commit .mcp.json first, or run without a worktree. It differs from the commit the worktree starts from."
		if err == nil || err.Error() != want {
			t.Fatalf("mcp err = %v, want %q", err, want)
		}
	})

	t.Run("uncommitted prompt file is allowed and reviewed text reaches agent", func(t *testing.T) {
		const promptWF = `version: 1
name: Prompt check
steps:
  - id: step1
    type: agent
    agent: claude
    prompt_file: prompts/review.md
`
		h := newWorktreeHarness(t, "", "worktrees")
		check(t, os.MkdirAll(filepath.Join(h.repo, "prompts"), 0o755))
		check(t, os.WriteFile(filepath.Join(h.repo, "prompts", "review.md"), []byte("UNCOMMITTED-REVIEWED-PROMPT\n"), 0o600))
		h.setupProjectAndWorkflow(storage.Project{Name: "Prompt", Root: h.repo}, promptWF)
		_, res := h.start(h.req)
		detail := h.waitStopped(res.ID)
		if detail.Status != storage.Completed {
			t.Fatalf("status = %s", detail.Status)
		}
		got, err := os.ReadFile(filepath.Join(h.trace, "agent.prompt"))
		check(t, err)
		if !strings.Contains(string(got), "UNCOMMITTED-REVIEWED-PROMPT") {
			t.Fatalf("agent prompt = %q", string(got))
		}
	})
}

func TestWorktreeTwoConcurrentWritingRuns(t *testing.T) {
	const wf = `version: 1
name: Concurrent write
steps:
  - id: hold_and_write
    type: command
    executable: /bin/sh
    args: ["-c", "echo started >> \"` + "%TRACE%" + `/started\"; while [ -f \"` + "%TRACE%" + `/hold\" ]; do sleep 0.05; done; echo ok > out.txt"]
`
	h := newWorktreeHarness(t, "", "worktrees")
	src := strings.ReplaceAll(wf, "%TRACE%", h.trace)
	h.setupProjectAndWorkflow(storage.Project{Name: "Conc", Root: h.repo}, src)
	prefs, err := h.m.Settings(h.ctx)
	check(t, err)
	prefs.MaxConcurrentRuns = 2
	check(t, h.m.SaveSettings(h.ctx, prefs))

	// Two worktree runs write concurrently.
	check(t, os.WriteFile(filepath.Join(h.trace, "hold"), nil, 0o600))
	_, res1 := h.start(h.req)
	_, res2 := h.start(h.req)
	check(t, os.Remove(filepath.Join(h.trace, "hold")))
	d1, d2 := h.waitStopped(res1.ID), h.waitStopped(res2.ID)
	if d1.Status != storage.Completed || d2.Status != storage.Completed {
		t.Fatalf("worktree runs: %s, %s", d1.Status, d2.Status)
	}

	// Without worktrees, the second run is refused as busy.
	noWT := h.req
	noWT.Worktree = false
	check(t, os.WriteFile(filepath.Join(h.trace, "hold"), nil, 0o600))
	_, r1 := h.start(noWT)
	p2, err := h.r.PreviewRun(h.ctx, noWT)
	check(t, err)
	if _, err := h.r.StartRun(h.ctx, p2.Token); err == nil || !strings.Contains(err.Error(), "busy") {
		t.Fatalf("second non-worktree run err = %v", err)
	}
	check(t, os.Remove(filepath.Join(h.trace, "hold")))
	h.waitStopped(r1.ID)
}

func TestWorktreeUndoOnFailures(t *testing.T) {
	const simpleWF = `version: 1
name: Undo check
steps:
  - id: step1
    type: command
    executable: /bin/sh
    args: ["-c", "echo ok"]
`
	checkClean := func(t *testing.T, h *worktreeHarness, wtFolder string, wantBranches []string) {
		t.Helper()
		if _, err := os.Stat(wtFolder); !os.IsNotExist(err) {
			t.Fatalf("worktree folder remained: %s", wtFolder)
		}
		if got := h.branches(); !slices.Equal(got, wantBranches) {
			t.Fatalf("branches = %v, want %v", got, wantBranches)
		}
	}

	t.Run("declined confirmation", func(t *testing.T) {
		h := newWorktreeHarness(t, simpleWF, "worktrees")
		h.git(h.repo, "branch", "user-keep")
		wantBranches := h.branches()
		p, err := h.r.PreviewRun(h.ctx, h.req)
		check(t, err)
		h.r.confirm = func(context.Context, Review, RunPreview, bool) bool { return false }
		if _, err := h.r.StartRun(h.ctx, p.Token); err == nil {
			t.Fatal("expected declined error")
		}
		checkClean(t, h, p.Worktree.Folder, wantBranches)
	})

	t.Run("commit added between preview and start", func(t *testing.T) {
		h := newWorktreeHarness(t, simpleWF, "worktrees")
		wantBranches := h.branches()
		p, err := h.r.PreviewRun(h.ctx, h.req)
		check(t, err)
		check(t, os.WriteFile(filepath.Join(h.repo, "notes.txt"), []byte("new commit\n"), 0o600))
		h.git(h.repo, "add", "notes.txt")
		h.git(h.repo, "commit", "-qm", "intervening")
		if _, err := h.r.StartRun(h.ctx, p.Token); err == nil {
			t.Fatal("expected refusal after new commit")
		}
		checkClean(t, h, p.Worktree.Folder, wantBranches)
	})

	t.Run("cancel during slow smudge filter", func(t *testing.T) {
		h := newWorktreeHarness(t, "", "worktrees")
		smudge := filepath.Join(h.bin, "slow-smudge")
		startedFile := filepath.Join(h.trace, "smudge.started")
		writeScript(t, smudge, `touch '`+startedFile+`'
sleep 30
cat
`)
		h.git(h.repo, "config", "filter.slow.smudge", smudge)
		h.git(h.repo, "config", "filter.slow.clean", "cat")
		check(t, os.WriteFile(filepath.Join(h.repo, ".gitattributes"), []byte("notes.txt filter=slow\n"), 0o600))
		h.git(h.repo, "add", ".gitattributes")
		h.git(h.repo, "commit", "-qm", "slow filter")
		h.setupProjectAndWorkflow(storage.Project{Name: "Slow", Root: h.repo}, simpleWF)
		wantBranches := h.branches()

		p, err := h.r.PreviewRun(h.ctx, h.req)
		check(t, err)
		errCh := make(chan error, 1)
		go func() {
			_, startErr := h.r.StartRun(h.ctx, p.Token)
			errCh <- startErr
		}()
		deadline := time.Now().Add(10 * time.Second)
		for {
			if _, err := os.Stat(startedFile); err == nil {
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("smudge filter never started")
			}
			time.Sleep(20 * time.Millisecond)
		}
		check(t, h.r.CancelRun(h.ctx, p.Token))
		if err := <-errCh; err == nil {
			t.Fatal("expected cancel error")
		}
		checkClean(t, h, p.Worktree.Folder, wantBranches)
	})

	t.Run("snapshot save fails", func(t *testing.T) {
		h := newWorktreeHarness(t, simpleWF, "worktrees")
		wantBranches := h.branches()
		p, err := h.r.PreviewRun(h.ctx, h.req)
		check(t, err)
		// A row that already has the ID of the run makes the save fail.
		h.r.mu.Lock()
		runID := h.r.pending.runID
		h.r.mu.Unlock()
		v, err := h.m.prepare(h.ctx, h.project.ID, h.workflow.ID, map[string]string{}, false)
		check(t, err)
		check(t, h.m.db.SaveReviewedSnapshot(h.ctx, v.key, runID, v.frozen))
		if _, err := h.r.StartRun(h.ctx, p.Token); err == nil {
			t.Fatal("expected SaveReviewedSnapshot failure")
		}
		checkClean(t, h, p.Worktree.Folder, wantBranches)
	})

	t.Run("shutdown during the start", func(t *testing.T) {
		h := newWorktreeHarness(t, simpleWF, "worktrees")
		wantBranches := h.branches()
		p, err := h.r.PreviewRun(h.ctx, h.req)
		check(t, err)
		origConfirm := h.r.confirm
		h.r.confirm = func(ctx context.Context, rev Review, prev RunPreview, start bool) bool {
			go ShutdownRuns(h.r)
			time.Sleep(50 * time.Millisecond)
			return origConfirm(ctx, rev, prev, start)
		}
		if _, err := h.r.StartRun(h.ctx, p.Token); err == nil {
			t.Fatal("expected shutdown refusal")
		}
		checkClean(t, h, p.Worktree.Folder, wantBranches)
	})

	t.Run("only a run that certainly does not exist is undone", func(t *testing.T) {
		h := newWorktreeHarness(t, simpleWF, "worktrees")
		p, err := h.r.PreviewRun(h.ctx, h.req)
		check(t, err)
		wt, err := h.r.createWorktree(h.ctx, h.r.pending.plan)
		check(t, err)
		check(t, h.m.db.Close())
		h.r.undoWorktreeIfUnstarted(h.r.pending.runID, &wt)
		if _, err := os.Stat(p.Worktree.Folder); err != nil {
			t.Fatalf("worktree removed without an answer from the database: %v", err)
		}
	})
}

func TestWorktreeContinuationsAndRunAgain(t *testing.T) {
	t.Run("retry, approve, linked rerun, run again", func(t *testing.T) {
		const wf = `version: 1
name: Continue demo
steps:
  - id: work
    type: agent
    agent: claude
    prompt: Do work
  - id: gate
    type: approval
    action: Ship
    target: finish
    reason: Check work
  - id: finish
    type: command
    executable: /bin/sh
    args: ["-c", "pwd > finish.txt"]
`
		h := newWorktreeHarness(t, wf, "worktrees")
		check(t, os.WriteFile(filepath.Join(h.trace, "fail_once"), nil, 0o600))
		p, res := h.start(h.req)
		detail := h.waitStopped(res.ID)
		if detail.Status != storage.Failed {
			t.Fatalf("status = %s, want failed", detail.Status)
		}

		// Retry in the worktree -> reaches approval gate.
		_, err := h.r.RetryStep(h.ctx, StepControlRequest{RunID: res.ID, StepID: "work", Sequence: detail.LastSequence})
		check(t, err)
		detail = h.waitStopped(res.ID)
		if detail.Status != storage.AwaitingApproval || detail.PendingApproval == nil {
			t.Fatalf("after retry = %s", detail.Status)
		}

		// Approve -> finishes in the same worktree.
		_, err = h.r.DecideApproval(h.ctx, ApprovalDecisionRequest{
			RunID:           res.ID,
			StepID:          "gate",
			ApprovalID:      detail.PendingApproval.ID,
			EvidenceVersion: detail.PendingApproval.EvidenceVersion,
			Decision:        storage.Approved,
		})
		check(t, err)
		detail = h.waitStopped(res.ID)
		if detail.Status != storage.Completed {
			t.Fatalf("after approve = %s", detail.Status)
		}
		got, err := os.ReadFile(filepath.Join(p.Worktree.Folder, "finish.txt"))
		check(t, err)
		if strings.TrimSpace(string(got)) != p.Worktree.Folder {
			t.Fatalf("finish ran in %q, want %q", strings.TrimSpace(string(got)), p.Worktree.Folder)
		}

		// Linked rerun keeps parent's worktree.
		rerunRes, err := h.r.RerunFromStep(h.ctx, LinkedRerunRequest{
			ParentRunID: res.ID,
			StepID:      "work",
			Sequence:    detail.LastSequence,
		})
		check(t, err)
		rerunDetail := h.waitStopped(rerunRes.ID)
		if rerunDetail.Status != storage.AwaitingApproval || rerunDetail.Worktree == nil ||
			rerunDetail.Worktree.Folder != p.Worktree.Folder || rerunDetail.Worktree.Branch != p.Worktree.Branch {
			t.Fatalf("rerun detail = %+v", rerunDetail.Worktree)
		}

		// Run again gets a NEW worktree folder and NEW branch from current commit.
		againRes, err := h.r.RunAgain(h.ctx, res.ID)
		check(t, err)
		againDetail := h.waitStopped(againRes.ID)
		if againDetail.Worktree == nil || againDetail.Worktree.Folder == p.Worktree.Folder ||
			againDetail.Worktree.Branch == p.Worktree.Branch {
			t.Fatalf("run_again worktree = %+v, parent = %+v", againDetail.Worktree, p.Worktree)
		}
	})

	t.Run("pause resume, auto-resume, and loop limit continue", func(t *testing.T) {
		const loopWF = `version: 1
name: Loop wt
steps:
  - id: check
    type: agent
    agent: claude
    timeout: 60s
    prompt: Return verdict
    outputs:
      verdict:
        source: final_line
        filename: verdict.txt
        required: true
        values: [CHANGES, PASS]
  - id: after
    type: command
    executable: /bin/sh
    args: ["-c", "echo done > after.txt"]
loops:
  - id: rounds
    first: check
    last: check
    until:
      output: verdict
      equals: PASS
    max_rounds: 2
`
		h := newWorktreeHarness(t, loopWF, "worktrees")
		check(t, os.WriteFile(filepath.Join(h.trace, "verdict"), []byte("CHANGES"), 0o600))
		resetAt := time.Now().Add(20 * time.Minute).Truncate(time.Second)
		h.clockMu.Lock()
		h.clock = resetAt.Add(-10 * time.Minute)
		h.clockMu.Unlock()
		check(t, os.WriteFile(filepath.Join(h.trace, "limit"), []byte(fmt.Sprintf("%d", resetAt.Unix())), 0o600))

		req := h.req
		req.AutoResume = true
		p, res := h.start(req)
		detail := h.waitStopped(res.ID)
		if detail.Status != storage.Paused || detail.UsageLimit == nil {
			t.Fatalf("expected paused at limit: %+v", detail)
		}

		// Automatic resume continues in the worktree and reaches the loop limit.
		h.clockMu.Lock()
		h.clock = resetAt.Add(time.Minute)
		h.clockMu.Unlock()
		h.r.checkAutoResumes(h.ctx)
		detail = h.waitStopped(res.ID)
		if detail.Status != storage.Paused || !detail.LimitReached {
			t.Fatalf("expected loop limit pause: status=%s limitReached=%t", detail.Status, detail.LimitReached)
		}

		// Continue past loop limit completes in the worktree.
		_, err := h.r.ContinuePastLimit(h.ctx, StepControlRequest{
			RunID:    res.ID,
			StepID:   "rounds-limit",
			Sequence: detail.LastSequence,
		})
		check(t, err)
		detail = h.waitStopped(res.ID)
		if detail.Status != storage.Completed {
			t.Fatalf("after continue_limit = %s", detail.Status)
		}
		if _, err := os.Stat(filepath.Join(p.Worktree.Folder, "after.txt")); err != nil {
			t.Fatalf("after.txt missing in worktree: %v", err)
		}
	})
}

func TestWorktreeGoneReplacedSkipCancelRejectRecoveryAndProjectChange(t *testing.T) {
	const wf = `version: 1
name: Gone check
steps:
  - id: work
    type: agent
    agent: claude
    prompt: Work
`
	t.Run("gone and replaced worktree refuses resume, preview, auto-resume; skip and cancel still work", func(t *testing.T) {
		h := newWorktreeHarness(t, wf, "worktrees")
		resetAt := time.Now().Add(20 * time.Minute).Truncate(time.Second)
		h.clockMu.Lock()
		h.clock = resetAt.Add(-10 * time.Minute)
		h.clockMu.Unlock()
		check(t, os.WriteFile(filepath.Join(h.trace, "limit"), []byte(fmt.Sprintf("%d", resetAt.Unix())), 0o600))
		req := h.req
		req.AutoResume = true
		p, res := h.start(req)
		detail := h.waitStopped(res.ID)
		if detail.Status != storage.Paused {
			t.Fatalf("status = %s", detail.Status)
		}

		// Delete worktree folder.
		check(t, os.RemoveAll(p.Worktree.Folder))

		cp, err := h.r.PreviewControl(h.ctx, ControlPreviewRequest{RunID: res.ID, Action: "resume"})
		check(t, err)
		if cp.Allowed || cp.Reason != errWorktreeGone.Error() {
			t.Fatalf("PreviewControl(resume) = %+v", cp)
		}
		if _, err := h.r.ResumeRun(h.ctx, res.ID); err == nil || err.Error() != errWorktreeGone.Error() {
			t.Fatalf("ResumeRun = %v", err)
		}

		// Automatic resume drops with errWorktreeGone.
		h.clockMu.Lock()
		h.clock = resetAt.Add(time.Minute)
		h.clockMu.Unlock()
		h.r.checkAutoResumes(h.ctx)
		st, err := h.r.AutoResumeStatus(h.ctx, res.ID)
		check(t, err)
		if st.PlannedMS != 0 || st.Reason != errWorktreeGone.Error() {
			t.Fatalf("auto-resume status = %+v", st)
		}

		// Replace folder with another git repo: still treated as gone.
		check(t, os.MkdirAll(p.Worktree.Folder, 0o755))
		h.git(p.Worktree.Folder, "init", "-q")
		if _, err := h.r.ResumeRun(h.ctx, res.ID); err == nil || err.Error() != errWorktreeGone.Error() {
			t.Fatalf("replaced ResumeRun = %v", err)
		}

		// Skip and cancel still work without the worktree.
		check(t, os.RemoveAll(p.Worktree.Folder))
		check(t, h.r.SkipStep(h.ctx, StepControlRequest{RunID: res.ID, StepID: "work", Sequence: detail.LastSequence}))
		afterSkip, err := h.execs.GetRunSnapshot(h.ctx, res.ID)
		check(t, err)
		if afterSkip.Status != storage.Completed {
			t.Fatalf("after skip = %s", afterSkip.Status)
		}
	})

	t.Run("cancel and reject work without worktree, and recovery reconciles deleted worktree", func(t *testing.T) {
		const gateWF = `version: 1
name: Gate gone
steps:
  - id: work
    type: agent
    agent: claude
    prompt: Work
  - id: gate
    type: approval
    action: Ship
    target: finish
    reason: Review
  - id: finish
    type: command
    executable: /bin/sh
    args: ["-c", "echo ok"]
`
		h := newWorktreeHarness(t, gateWF, "worktrees")
		p, res := h.start(h.req)
		detail := h.waitStopped(res.ID)
		if detail.Status != storage.AwaitingApproval || detail.PendingApproval == nil {
			t.Fatalf("status = %s", detail.Status)
		}
		check(t, os.RemoveAll(p.Worktree.Folder))
		// Approve refuses as gone; reject keeps today's workspace-unverified refusal; cancel works without the folder.
		if _, err := h.r.DecideApproval(h.ctx, ApprovalDecisionRequest{
			RunID: res.ID, StepID: "gate", ApprovalID: detail.PendingApproval.ID,
			EvidenceVersion: detail.PendingApproval.EvidenceVersion, Decision: storage.Approved,
		}); err == nil || err.Error() != errWorktreeGone.Error() {
			t.Fatalf("approve with gone worktree = %v", err)
		}
		if _, err := h.r.DecideApproval(h.ctx, ApprovalDecisionRequest{
			RunID: res.ID, StepID: "gate", ApprovalID: detail.PendingApproval.ID,
			EvidenceVersion: detail.PendingApproval.EvidenceVersion, Decision: storage.Rejected,
		}); err == nil || !strings.Contains(err.Error(), "Workspace state could not be verified") {
			t.Fatalf("reject with gone worktree = %v", err)
		}
		check(t, h.r.CancelActiveRun(h.ctx, res.ID))
		afterCancel, err := h.execs.GetRunSnapshot(h.ctx, res.ID)
		check(t, err)
		if afterCancel.Status != storage.Cancelled {
			t.Fatalf("after cancel = %s", afterCancel.Status)
		}

		// Recovery of an abandoned running run whose worktree was deleted.
		abandonedID := "abandoned-wt"
		v, err := h.m.prepare(h.ctx, h.project.ID, h.workflow.ID, map[string]string{}, false)
		check(t, err)
		deletedWT := filepath.Join(h.worktreesDir, abandonedID)
		v.frozen.Workspace = deletedWT
		v.frozen.Worktree = &workflow.Worktree{Project: h.repo, Repository: filepath.Join(h.repo, ".git"), Root: deletedWT, Branch: "vela/abandoned", Base: h.git(h.repo, "rev-parse", "HEAD")}
		// Create temporarily so StartRun can capture fingerprint, then delete and reopen DB.
		check(t, os.MkdirAll(deletedWT, 0o755))
		check(t, h.m.db.SaveReviewedSnapshot(h.ctx, v.key, abandonedID, v.frozen))
		_, err = h.m.db.StartRun(h.ctx, abandonedID)
		check(t, err)
		check(t, h.m.db.BeginAttempt(h.ctx, executor.AttemptKey{RunID: abandonedID, StepID: "work", AttemptID: "a1"}))
		check(t, os.RemoveAll(deletedWT))
		h.close()
		h.open()
		summary, err := RecoverAbandonedRuns(h.ctx, h.r)
		check(t, err)
		if !slices.Contains(summary.Interrupted, abandonedID) {
			t.Fatalf("recovery summary = %+v", summary)
		}
	})

	t.Run("project folder changed after start refuses continuation", func(t *testing.T) {
		h := newWorktreeHarness(t, wf, "worktrees")
		check(t, os.WriteFile(filepath.Join(h.trace, "fail_once"), nil, 0o600))
		_, res := h.start(h.req)
		detail := h.waitStopped(res.ID)
		otherRepo := filepath.Join(h.root, "other-repo")
		check(t, os.MkdirAll(otherRepo, 0o755))
		h.project.Root = otherRepo
		var err error
		h.project, err = h.m.SaveProject(h.ctx, h.project)
		check(t, err)
		if _, err := h.r.RetryStep(h.ctx, StepControlRequest{RunID: res.ID, StepID: "work", Sequence: detail.LastSequence}); err == nil {
			t.Fatal("expected refusal after project root changed")
		}
	})
}

func TestWorktreeNonWorktreeFrozenJSONUnchangedAndClaudeDotGitDenied(t *testing.T) {
	const wf = `version: 1
name: Plain check
steps:
  - id: step1
    type: command
    executable: /bin/sh
    args: ["-c", "echo ok"]
`
	h := newWorktreeHarness(t, wf, "worktrees")
	plainReq := h.req
	plainReq.Worktree = false
	_, res := h.start(plainReq)
	detail := h.waitStopped(res.ID)
	if detail.Worktree != nil {
		t.Fatalf("non-worktree detail.Worktree = %+v", detail.Worktree)
	}
	snap, err := h.m.db.LoadRunSnapshot(h.ctx, res.ID)
	check(t, err)
	raw, err := json.Marshal(snap.Frozen)
	check(t, err)
	if strings.Contains(string(raw), `"Worktree":`) {
		t.Fatalf("non-worktree frozen JSON contains Worktree: %s", string(raw))
	}

	// Real worktree: .git is a regular file, and Claude permission check must deny touching it without asking.
	const writeWF = `version: 1
name: DotGit guard
steps:
  - id: edit
    type: agent
    agent: claude
    profile: writer
    prompt: Edit .git
`
	_, err = h.m.SaveProfile(h.ctx, storage.Profile{
		Name:              "writer",
		Agent:             "claude",
		Executable:        h.fakePath,
		Permission:        "workspace-write",
		EditWithoutAsking: true,
	})
	check(t, err)
	h.workflow, err = h.m.ImportWorkflow(h.ctx, writeWF)
	check(t, err)
	h.reviewAndConfirm()
	check(t, os.WriteFile(filepath.Join(h.trace, "write_dotgit"), nil, 0o600))
	p, res2 := h.start(h.req)
	d2 := h.waitStopped(res2.ID)
	if d2.Status != storage.Failed {
		t.Fatalf("expected failed on .git write, got %s", d2.Status)
	}
	info, err := os.Lstat(filepath.Join(p.Worktree.Folder, ".git"))
	check(t, err)
	if !info.Mode().IsRegular() {
		t.Fatalf("expected .git to be a regular file in linked worktree, got %v", info.Mode())
	}
	dotgitData, err := os.ReadFile(filepath.Join(p.Worktree.Folder, ".git"))
	check(t, err)
	if strings.Contains(string(dotgitData), "evil") {
		t.Fatal(".git file was modified")
	}
	reply, err := os.ReadFile(filepath.Join(h.trace, "dotgit.reply"))
	check(t, err)
	if !strings.Contains(string(reply), `"behavior":"deny"`) {
		t.Fatalf("expected deny reply for .git write, got %q", string(reply))
	}
}
